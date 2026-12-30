package queue

// The real queue, against a simulated remote, under crashes, flaky gates and rival writers.

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/sim"
	"github.com/jaykv/sluice/internal/testkit"
)

// world is a remote and a gate in one. A commit is the list of changes on it, like "a+b".
type world struct {
	red       []string // changes, or pairs of changes, that break main
	conflicts []string // pairs that conflict
	unsigned  string
	queue     []Submission
	history   []string
	landings  [][2]string
	bounced   map[string]string
	events    []Event
	silent    []bool // whether the gate stays silent, run by run
}

func newWorld(ids string) *world {
	w := &world{history: []string{"root"}, bounced: map[string]string{}}
	for _, id := range ids {
		w.queue = append(w.queue, sub(string(id), 1, false))
	}
	return w
}

func parts(commit string) []string {
	if commit == "root" {
		return nil
	}
	return strings.Split(commit, "+")
}

func holds(have []string, group string) bool {
	for _, id := range group {
		if !slices.Contains(have, string(id)) {
			return false
		}
	}
	return true
}

func (w *world) isRed(commit string) bool {
	return slices.ContainsFunc(w.red, func(group string) bool { return holds(parts(commit), group) })
}

func (w *world) head() string                   { return w.history[len(w.history)-1] }
func (w *world) Main() (string, error)          { return w.head(), nil }
func (w *world) Waiting() ([]Submission, error) { return slices.Clone(w.queue), nil }

func (w *world) Admit(s Submission) (string, error) {
	if strings.Contains(w.unsigned, s.ID) {
		return "unsigned", nil
	}
	return "", nil
}

func (w *world) Chain(base string, batch []Submission) (Chain, error) {
	var chain Chain
	tip := parts(base)
	for _, s := range batch {
		next := append(slices.Clone(tip), s.ID)
		if slices.ContainsFunc(w.conflicts, func(pair string) bool { return holds(next, pair) }) {
			if len(chain.Commits) == 0 {
				chain.Rejected = &Bounce{s, "conflict"}
			}
			return chain, nil
		}
		tip = next
		chain.Submissions = append(chain.Submissions, s)
		chain.Commits = append(chain.Commits, strings.Join(tip, "+"))
	}
	return chain, nil
}

func (w *world) Commit(expected, new string, landed []Submission, bounced []Bounce, events []Event) (bool, error) {
	if w.head() != expected {
		return false, nil
	}
	if new != expected {
		w.landings = append(w.landings, [2]string{expected, new})
		w.history = append(w.history, new)
	}
	gone := map[string]bool{}
	for _, s := range landed {
		gone[s.ID] = true
	}
	for _, b := range bounced {
		gone[b.Submission.ID] = true
		w.bounced[b.Submission.ID] = b.Reason
	}
	w.queue = slices.DeleteFunc(w.queue, func(s Submission) bool { return gone[s.ID] })
	w.events = append(w.events, events...)
	return true, nil
}

func (w *world) Verdict(sha string) Verdict {
	if len(w.silent) > 0 {
		silent := w.silent[0]
		w.silent = w.silent[1:]
		if silent {
			return Unknown
		}
	}
	return verdict(w.isRed(sha))
}

func (w *world) drain(t *testing.T) (*Queue, error) {
	t.Helper()
	q := New(w, w, core, 3, 1)
	_, err := q.Drain(100)
	return q, err
}

func (w *world) mustDrain(t *testing.T) *Queue {
	t.Helper()
	q, err := w.drain(t)
	testkit.Must(t, err)
	return q
}

func TestAGreenBatchLandsWithOneGateRun(t *testing.T) {
	w := newWorld("abc")
	q := w.mustDrain(t)
	testkit.Same(t, "main", w.head(), "a+b+c")
	testkit.Same(t, "gate runs", q.GateRuns, 1)
	testkit.Same(t, "first event", w.events[0],
		Event{Event: "landed", ID: "a", Submission: "sha-a", Base: "root", Main: "a+b+c"})
	testkit.Same(t, "events", len(w.events), 3)
}

func TestTheFaultBouncesAndTheRestLand(t *testing.T) {
	for fault, rest := range map[string]string{"a": "b+c", "b": "a+c", "c": "a+b"} {
		w := newWorld("abc")
		w.red = []string{fault}
		w.mustDrain(t)
		testkit.Same(t, "main without "+fault, w.head(), rest)
		testkit.Same(t, "bounced", slices.Collect(maps.Keys(w.bounced)), []string{fault})
	}
}

func TestTwoChangesThatOnlyBreakTogether(t *testing.T) {
	w := newWorld("abc")
	w.red = []string{"ac"}
	w.mustDrain(t)
	testkit.Same(t, "main", w.head(), "a+b")
	testkit.Same(t, "bounced", w.bounced, map[string]string{"c": "gate red at a+b+c"})
	last := w.events[len(w.events)-1]
	testkit.Same(t, "event", last, Event{Event: "bounced", ID: "c", Submission: "sha-c", Base: "root",
		Reason: "gate red at a+b+c"})
}

func TestAConflictInsideABatchWaitsForItsTurn(t *testing.T) {
	w := newWorld("ab")
	w.red, w.conflicts = []string{"a"}, []string{"ab"}
	w.mustDrain(t)
	testkit.Same(t, "main, since a never landed", w.head(), "b")
}

func TestAConflictWithMainBounces(t *testing.T) {
	w := newWorld("ab")
	w.conflicts = []string{"ab"}
	w.mustDrain(t)
	testkit.Same(t, "main", w.head(), "a")
	testkit.Same(t, "bounced", w.bounced, map[string]string{"b": "conflict"})
}

func TestUnsignedWorkNeverReachesTheGate(t *testing.T) {
	w := newWorld("a")
	w.unsigned = "a"
	q := w.mustDrain(t)
	testkit.Same(t, "main", w.head(), "root")
	testkit.Same(t, "gate runs", q.GateRuns, 0)
	testkit.Same(t, "bounced", w.bounced, map[string]string{"a": "unsigned"})
}

func TestASilentGateLandsNothingAndBlamesNobody(t *testing.T) {
	for _, silent := range [][]bool{{true, true}, {false, true, true}} { // at first, and while bisecting
		w := newWorld("ab")
		w.red, w.silent = []string{"b"}, silent
		_, err := w.drain(t)
		testkit.Same(t, "says so", errors.Is(err, ErrNoVerdict), true)
		testkit.Same(t, "main", w.head(), "root")
		testkit.Same(t, "bounced", len(w.bounced), 0)
		testkit.Same(t, "still waiting", len(w.queue), 2)
	}
}

func TestASilentGateIsAskedTwiceAndNoMore(t *testing.T) {
	w := newWorld("")
	w.silent = []bool{true, true, true}
	q := New(w, w, core, 3, 1)
	testkit.Same(t, "verdict", q.Check("a"), Unknown)
	testkit.Same(t, "gate runs", q.GateRuns, 2)
	testkit.Same(t, "then", q.Check("a"), Green)
}

func TestAVerdictIsRemembered(t *testing.T) {
	w := newWorld("")
	w.red = []string{"b"}
	q := New(w, w, core, 3, 1)
	for range 2 {
		testkit.Same(t, "a", q.Check("a"), Green)
		testkit.Same(t, "b", q.Check("b"), Red)
	}
	testkit.Same(t, "gate runs", q.GateRuns, 2)
}

func TestDrainCountsCyclesAndGivesUpInTheEnd(t *testing.T) {
	for most, fails := range map[int]bool{3: false, 1: true} {
		w := newWorld("")
		w.queue = []Submission{sub("a", 1, true), sub("b", 1, true)}
		cycles, err := New(w, w, core, 3, 1).Drain(most)
		testkit.Same(t, "gives up", err != nil, fails)
		testkit.Same(t, "cycles", cycles, min(most, 2))
	}
}

// tired fails to list what waits after a few times.
type tired struct {
	*world
	calls *int
}

func (r tired) Waiting() ([]Submission, error) {
	if *r.calls--; *r.calls < 0 {
		return nil, errBroken
	}
	return r.world.Waiting()
}

func TestDrainCountsTheCyclesBeforeAFailure(t *testing.T) {
	two := []Submission{sub("a", 1, true), sub("b", 1, true)}
	w := newWorld("")
	w.queue, w.silent = slices.Clone(two), []bool{false, true, true}
	cycles, err := New(w, w, core, 3, 1).Drain(9)
	testkit.Same(t, "a silent gate in the second", [2]any{cycles, err != nil}, [2]any{1, true})
	w = newWorld("")
	w.queue = slices.Clone(two)
	calls := 2 // Drain looks once and the cycle looks once
	cycles, err = New(tired{w, &calls}, w, core, 3, 1).Drain(9)
	testkit.Same(t, "a lost remote in the second", [2]any{cycles, err != nil}, [2]any{1, true})
}

func TestARedMainStopsTheLine(t *testing.T) {
	w := newWorld("a")
	w.red, w.history = []string{"x"}, []string{"x"}
	_, err := w.drain(t)
	testkit.Same(t, "says so", errors.Is(err, ErrLineStopped), true)
	testkit.Same(t, "a is innocent", len(w.bounced), 0)
}

func TestAMainNobodyCanJudgeBlamesNobody(t *testing.T) {
	w := newWorld("a")
	w.red, w.silent = []string{"a"}, []bool{false, true, true}
	_, err := w.drain(t)
	testkit.Same(t, "says so", errors.Is(err, ErrNoVerdict), true)
	testkit.Same(t, "bounced", len(w.bounced), 0)
}

func TestRefusesToLandACommitNobodySawGreen(t *testing.T) {
	w := newWorld("")
	if New(w, w, core, 3, 1).finish("root", "a", []Submission{sub("a", 1, false)}, nil) == nil {
		t.Error("landed it")
	}
	testkit.Same(t, "main", w.head(), "root")
}

type broken struct {
	*world
	at string
}

var errBroken = errors.New("broken")

func (b broken) fail(at string) error {
	if b.at == at {
		return errBroken
	}
	return nil
}
func (b broken) Main() (string, error)              { return b.head(), b.fail("main") }
func (b broken) Admit(s Submission) (string, error) { return "", b.fail("admit") }
func (b broken) Waiting() ([]Submission, error)     { return b.queue, b.fail("waiting") }
func (b broken) Chain(base string, batch []Submission) (Chain, error) {
	chain, _ := b.world.Chain(base, batch)
	return chain, b.fail("chain")
}
func (b broken) Commit(string, string, []Submission, []Bounce, []Event) (bool, error) {
	return false, b.fail("commit")
}

func TestABrokenRemoteStopsTheQueue(t *testing.T) {
	for _, at := range []string{"main", "admit", "waiting", "chain", "commit"} {
		w := newWorld("a")
		q := New(broken{w, at}, w, core, 3, 1)
		testkit.Same(t, at, errors.Is(q.Cycle(), errBroken), true)
		if _, err := q.Drain(1); !errors.Is(err, errBroken) {
			t.Errorf("%s: drain went on", at)
		}
	}
}

func TestAnEmptyQueueDoesNothing(t *testing.T) {
	w := newWorld("")
	var err error
	testkit.Same(t, "steps", slices.Collect(New(w, w, core, 3, 1).Steps(&err)), []string{"read"})
	testkit.Must(t, err)
}

// Killed at any yield, the queue does nothing more.
func TestACrashHasNoLastWords(t *testing.T) {
	for _, c := range []struct {
		name  string
		world func() *world
	}{
		{"landing", func() *world { return newWorld("ab") }},
		{"bisecting", func() *world { w := newWorld("ab"); w.red = []string{"b"}; return w }},
		{"refusing", func() *world { w := newWorld("ab"); w.unsigned = "a"; return w }},
		{"conflicting", func() *world {
			w := newWorld("b")
			w.history, w.conflicts = []string{"a"}, []string{"ab"}
			return w
		}},
	} {
		w := c.world()
		var err error
		steps := len(slices.Collect(New(w, w, core, 3, 1).Steps(&err)))
		for stop := 1; stop <= steps; stop++ {
			w, taken := c.world(), 0
			before := w.head()
			for range New(w, w, core, 3, 1).Steps(&err) {
				if taken++; taken == stop {
					break
				}
			}
			if w.head() != before || len(w.bounced) > 0 || len(w.events) > 0 {
				t.Errorf("%s: killed at step %d, and it still acted", c.name, stop)
			}
		}
	}
}

// factory has agents submit while the queue lands, crashes, restarts and races a rival writer.
func factory(seed uint64) *sim.Sim {
	s := sim.New(seed)
	dice := s.Dice
	const names = "abcdefgh"
	pick := func(count int) (group string) {
		for _, at := range dice.Perm(len(names))[:count] {
			group += names[at : at+1]
		}
		return group
	}
	pair := pick(2)
	w := newWorld("")
	w.red, w.conflicts, w.unsigned = []string{pick(1), pair}, []string{pick(2)}, pick(1)
	for range 60 {
		w.silent = append(w.silent, dice.Float64() < 0.15)
	}
	sent, cores := map[string]bool{}, map[string]bool{}

	agent := func(mine string) sim.Actor {
		return func(yield func(string) bool) {
			for _, id := range mine {
				if !yield("submit " + string(id)) {
					return
				}
				isCore := dice.Float64() < 0.25
				w.queue = append(w.queue, sub(string(id), 1, isCore))
				sent[string(id)], cores[string(id)] = true, isCore
			}
		}
	}
	rival := func(yield func(string) bool) { // breaks the rules and pushes to main by hand
		if yield("push to main") {
			w.history = append(w.history, strings.Join(append(parts(w.head()), "R"), "+"))
		}
	}
	keeper := func(yield func(string) bool) { // runs the queue, whose process dies now and then
		for len(sent) < len(names) || len(w.queue) > 0 {
			q := New(w, w, core, 3, 1) // a restart forgets every verdict
			for range 1 + dice.IntN(3) {
				var err error
				for step := range q.Steps(&err) {
					if !yield(step) {
						return
					}
					if dice.Float64() < 0.1 {
						if !yield("crash") {
							return
						}
						break
					}
				}
				if err != nil && !yield("stopped: "+err.Error()) {
					return
				}
			}
		}
	}

	s.Invariants = []func() string{
		func() string {
			if w.isRed(w.head()) {
				return "red commit on main: " + w.head()
			}
			return ""
		},
		func() string {
			for _, landing := range w.landings {
				before, after := parts(landing[0]), parts(landing[1])
				if len(after) <= len(before) || !slices.Equal(after[:len(before)], before) {
					return "history was rewritten"
				}
				added := after[len(before):]
				if len(added) > 3 {
					return "batch too large"
				}
				if len(added) > 1 && slices.ContainsFunc(added, func(id string) bool { return cores[id] }) {
					return fmt.Sprintf("core shared %v", added)
				}
			}
			return ""
		},
		func() string {
			landed := parts(w.head())
			for id := range sent {
				_, bounced := w.bounced[id]
				waits := slices.ContainsFunc(w.queue, func(s Submission) bool { return s.ID == id })
				count := 0
				for _, one := range landed {
					if one == id {
						count++
					}
				}
				if count > 1 {
					return id + " landed twice"
				}
				if !bounced && !waits && count == 0 {
					return "lost " + id
				}
			}
			if slices.Contains(landed, w.unsigned) {
				return "unsigned work landed"
			}
			return ""
		},
	}
	s.Spawn("agent-1", agent(names[:4]))
	s.Spawn("agent-2", agent(names[4:]))
	s.Spawn("rival", rival)
	s.Spawn("queue", keeper)
	return s
}

func TestEveryInvariantHoldsForEverySeed(t *testing.T) {
	steps, err := sim.Explore(1000, factory)
	testkit.Must(t, err)
	if steps < 1000*10 {
		t.Errorf("only %d steps: the simulation does too little", steps)
	}
}

func TestASeedReplaysByteForByte(t *testing.T) {
	digest := func(seed uint64) string {
		s := factory(seed)
		_, err := s.Run(10_000)
		testkit.Must(t, err)
		return s.Digest()
	}
	testkit.Same(t, "seed 7 twice", digest(7), digest(7))
	if digest(7) == digest(8) {
		t.Error("two seeds gave the same run")
	}
}

// The first implementation ran these same worlds. The port has to end them the same way: what
// landed, what bounced and why, what still waits, every ledger entry and every gate run.
func TestQueuesAsRecorded(t *testing.T) {
	for i, row := range testkit.Recorded[struct {
		IDs                            string
		Red, Conflicts, Unsigned, Core []string
		Start, Left                    []string
		Priority                       map[string]int
		Silent                         []bool
		Max, Cycles, Runs              int
		End, Main                      string
		Bounced                        map[string]string
		Events                         []Event
	}](t, "queue") {
		w := newWorld("")
		w.red, w.conflicts, w.unsigned, w.silent = row.Red, row.Conflicts, strings.Join(row.Unsigned, ""), row.Silent
		if len(row.Start) > 0 {
			w.history = []string{strings.Join(row.Start, "+")}
		}
		for _, id := range row.IDs {
			w.queue = append(w.queue, sub(string(id), row.Priority[string(id)], slices.Contains(row.Core, string(id))))
		}
		q := New(w, w, core, row.Max, 1)
		cycles, err := q.Drain(1000)
		end := "drained"
		if errors.Is(err, ErrNoVerdict) {
			end, cycles = "silent", -1
		} else if errors.Is(err, ErrLineStopped) {
			end, cycles = "stopped", -1
		}
		left := []string{}
		for _, s := range w.queue {
			left = append(left, s.ID)
		}
		if w.events == nil {
			w.events = []Event{}
		}
		testkit.Same(t, fmt.Sprintf("case %d", i),
			[]any{end, cycles, w.head(), w.bounced, left, q.GateRuns, w.events},
			[]any{row.End, row.Cycles, row.Main, row.Bounced, row.Left, row.Runs, row.Events})
		if t.Failed() {
			return
		}
	}
}

type scriptedGate struct {
	verdicts []Verdict
}

func (g *scriptedGate) Verdict(sha string) Verdict {
	v := g.verdicts[0]
	if len(g.verdicts) > 1 {
		g.verdicts = g.verdicts[1:]
	}
	return v
}

func TestFlakeRetriesAndTimestamps(t *testing.T) {
	w := newWorld("a")
	g := &scriptedGate{verdicts: []Verdict{Red, Green}}
	q := New(w, g, core, 3, 1)
	q.FlakeRetries = 1
	q.Now = func() string { return "2026-12-29T00:00:00Z" }
	_, err := q.Drain(10)
	testkit.Must(t, err)
	testkit.Same(t, "main", w.head(), "a")
	testkit.Same(t, "gate runs", q.GateRuns, 2)
	testkit.Same(t, "events", w.events, []Event{
		{Event: "flaky", Submission: "a", Base: "root", Reason: "red turned green on retry", At: "2026-12-29T00:00:00Z"},
		{Event: "landed", ID: "a", Submission: "sha-a", Base: "root", Main: "a", At: "2026-12-29T00:00:00Z"},
	})

	// Persistent red still bounces with no flaky event.
	w2 := newWorld("a")
	g2 := &scriptedGate{verdicts: []Verdict{Red, Red, Green}}
	q2 := New(w2, g2, core, 3, 1)
	q2.FlakeRetries = 1
	_, err = q2.Drain(10)
	testkit.Must(t, err)
	testkit.Same(t, "main stayed root", w2.head(), "root")
	testkit.Same(t, "bounced", w2.bounced, map[string]string{"a": "gate red at a"})
	testkit.Same(t, "events", len(w2.events), 1)
}
