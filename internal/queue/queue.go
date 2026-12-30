// Package queue is the merge queue: the only thing that writes to main.
//
// One cycle: plan a batch, chain it onto main, gate that exact commit, then either move main to
// the commit that was tested or bisect, bounce the fault and land the green prefix.
package queue

import (
	"errors"
	"fmt"
	"iter"
)

// Event is one line of the ledger.
type Event struct {
	Event      string `json:"event"` // "landed", "bounced", or "flaky"
	ID         string `json:"id"`
	Submission string `json:"submission"`
	Base       string `json:"base"`
	Main       string `json:"main,omitempty"`
	Reason     string `json:"reason,omitempty"`
	At         string `json:"at,omitempty"`
}

// Bounce sends a submission back, saying why.
type Bounce struct {
	Submission Submission
	Reason     string
}

// Chain is a batch replayed one by one onto base. Commits[i] holds Submissions[0..i].
//
// The chain stops early at a submission that conflicts with an earlier one in the batch: that one
// simply waits, since the earlier one may never land. Only a submission that conflicts with base
// itself is rejected.
type Chain struct {
	Submissions []Submission
	Commits     []string
	Rejected    *Bounce
}

// Remote is the repository, as the queue needs it.
type Remote interface {
	Main() (string, error)
	Waiting() ([]Submission, error)
	// Admit gives a reason to refuse a submission, or "".
	Admit(Submission) (string, error)
	Chain(base string, batch []Submission) (Chain, error)
	// Commit moves main, retires and bounces submissions and appends to the ledger, all or
	// nothing. It returns false, having changed nothing, if main is no longer expected.
	Commit(expected, new string, landed []Submission, bounced []Bounce, events []Event) (bool, error)
}

// Gate tests one exact commit.
type Gate interface {
	Verdict(sha string) Verdict
}

// ErrLineStopped means main itself is red. Nothing may land until somebody gets it green again.
var ErrLineStopped = errors.New("main is red")

// Queue lands submissions. Make one with New.
type Queue struct {
	Remote       Remote
	Gate         Gate
	Core         []string
	MaxBatch     int
	Retries      int           // how often to ask again when the gate gives no verdict
	FlakeRetries int           // how often to re-run a red verdict to catch a flaky gate
	Now          func() string // optional UTC clock for ledger event timestamps
	GateRuns     int
	known        map[string]Verdict
	flaked       []string
}

func New(remote Remote, gate Gate, core []string, maxBatch, retries int) *Queue {
	return &Queue{Remote: remote, Gate: gate, Core: core, MaxBatch: maxBatch, Retries: retries,
		known: map[string]Verdict{}}
}

// Check gives the verdict for one exact commit. Green and red are remembered, no answer never is.
func (q *Queue) Check(sha string) Verdict {
	if verdict, seen := q.known[sha]; seen {
		return verdict
	}
	var verdict Verdict
	for range q.Retries + 1 {
		q.GateRuns++
		verdict = q.Gate.Verdict(sha)
		if verdict == Green {
			q.known[sha] = Green
			return Green
		}
		if verdict == Red {
			break
		}
	}
	if verdict != Red {
		return Unknown
	}
	for range q.FlakeRetries {
		q.GateRuns++
		if q.Gate.Verdict(sha) == Green {
			q.flaked = append(q.flaked, sha)
			q.known[sha] = Green
			return Green
		}
	}
	q.known[sha] = Red
	return Red
}

// Steps is one cycle. It yields before every outside effect, and leaves its error in fail.
//
// Production drains it. The simulator interleaves it with other actors and kills it at any yield,
// so what is tested under faults is this code and not a model of it.
func (q *Queue) Steps(fail *error) iter.Seq[string] {
	return func(yield func(string) bool) { *fail = q.cycle(yield) }
}

func (q *Queue) cycle(yield func(string) bool) error {
	if !yield("read") {
		return nil
	}
	base, err := q.Remote.Main()
	if err != nil {
		return err
	}
	waiting, err := q.Remote.Waiting()
	if err != nil {
		return err
	}

	var refused []Bounce
	var admitted []Submission
	for _, submission := range waiting {
		reason, err := q.Remote.Admit(submission)
		if err != nil {
			return err
		}
		if reason == "" {
			admitted = append(admitted, submission)
		} else {
			refused = append(refused, Bounce{submission, reason})
		}
	}
	if len(refused) > 0 {
		if !yield("refuse") {
			return nil
		}
		return q.finish(base, base, nil, refused)
	}

	batch := Plan(admitted, q.Core, q.MaxBatch)
	if len(batch) == 0 {
		return nil
	}
	chain, err := q.Remote.Chain(base, batch)
	if err != nil {
		return err
	}
	if chain.Rejected != nil {
		if !yield("conflict") {
			return nil
		}
		return q.finish(base, base, nil, []Bounce{*chain.Rejected})
	}

	if !yield("gate") {
		return nil
	}
	tip := chain.Commits[len(chain.Commits)-1]
	switch q.Check(tip) {
	case Green:
		if !yield("land") {
			return nil
		}
		return q.finish(base, tip, chain.Submissions, nil)
	case Unknown:
		return fmt.Errorf("%w for %s", ErrNoVerdict, tip)
	}

	if !yield("bisect") {
		return nil
	}
	bad, err := FirstRed(len(chain.Commits), func(k int) Verdict { return q.Check(chain.Commits[k-1]) })
	if err != nil {
		return err
	}
	green := base
	if bad > 1 {
		green = chain.Commits[bad-2]
	} else {
		// Nothing green sits below the suspect except main, so make sure main is green.
		switch q.Check(base) {
		case Red:
			return fmt.Errorf("%w at %s", ErrLineStopped, base)
		case Unknown:
			return fmt.Errorf("%w for main at %s", ErrNoVerdict, base)
		}
	}
	fault := Bounce{chain.Submissions[bad-1], "gate red at " + chain.Commits[bad-1]}
	if !yield("land") {
		return nil
	}
	return q.finish(base, green, chain.Submissions[:bad-1], []Bounce{fault})
}

func (q *Queue) finish(base, new string, landed []Submission, bounced []Bounce) error {
	if new != base && q.known[new] != Green {
		return fmt.Errorf("refusing to land %s: this exact commit was not seen green", new)
	}
	now := ""
	if q.Now != nil {
		now = q.Now()
	}
	var events []Event
	for _, sha := range q.flaked {
		events = append(events, Event{Event: "flaky", Submission: sha, Base: base,
			Reason: "red turned green on retry", At: now})
	}
	q.flaked = nil
	for _, s := range landed {
		events = append(events, Event{Event: "landed", ID: s.ID, Submission: s.SHA, Base: base, Main: new, At: now})
	}
	for _, b := range bounced {
		events = append(events, Event{Event: "bounced", ID: b.Submission.ID, Submission: b.Submission.SHA,
			Base: base, Reason: b.Reason, At: now})
	}
	_, err := q.Remote.Commit(base, new, landed, bounced, events)
	return err // losing a race for main is no error: the next cycle starts over
}

// Cycle runs one cycle to its end.
func (q *Queue) Cycle() error {
	var err error
	for range q.Steps(&err) {
	}
	return err
}

// Drain runs until nothing waits. It returns the number of cycles used.
func (q *Queue) Drain(maxCycles int) (int, error) {
	for cycle := range maxCycles {
		waiting, err := q.Remote.Waiting()
		if err != nil {
			return cycle, err
		}
		if len(waiting) == 0 {
			return cycle, nil
		}
		if err := q.Cycle(); err != nil {
			return cycle, err
		}
	}
	return maxCycles, fmt.Errorf("still not empty after %d cycles", maxCycles)
}
