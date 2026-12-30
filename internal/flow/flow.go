// Package flow takes one task through two blinded builders and two blinded reviewers, four
// different models.
//
//	build    each builder works alone in a copy of main with no history and no remote
//	check    the machine goes first: a candidate that fails the quick checks is not reviewed
//	review   each reviewer gets the candidates as X and Y, in an order of its own
//	repro    a finding blocks only if its repro fails here, twice, in a clean copy
//	choose   the better clean candidate becomes one signed commit on submit/<task>
//
// A builder is never told there is another one. A reviewer never learns who built what, or that
// someone else is reviewing. After the last round an unsettled task goes to the coordinator.
package flow

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/jaykv/sluice/internal/attest"
	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/gate"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
)

const neutral = "candidate <candidate@sluice.invalid>"

var (
	// Signature finds a line in which an author names itself.
	Signature = regexp.MustCompile(`(?i)co-authored-by:|(generated|written|made|built) (by|with) \W*[a-z]`)
	taskID    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
)

// Task is one file in tasks/.
type Task struct {
	ID       string   `toml:"-"`
	Title    string   `toml:"title"`
	Project  string   `toml:"project"`
	Goal     string   `toml:"goal"`
	DoneWhen []string `toml:"done_when"`
	Priority int      `toml:"priority"`
}

// LoadTask reads a task file. Its name is the task's id.
func LoadTask(path string) (Task, error) {
	task := Task{ID: strings.TrimSuffix(filepath.Base(path), ".toml"), Priority: 1}
	if !taskID.MatchString(task.ID) {
		return task, fmt.Errorf("%s: task file names are lowercase words and dashes", path)
	}
	meta, err := toml.DecodeFile(path, &task)
	if err != nil {
		return task, fmt.Errorf("%s: %w", path, err)
	}
	if extra := meta.Undecoded(); len(extra) > 0 {
		return task, fmt.Errorf("%s: unknown key %s", path, extra[0])
	}
	if task.Title == "" || task.Project == "" || task.Goal == "" || len(task.DoneWhen) == 0 || task.Priority < 0 {
		return task, fmt.Errorf("%s: needs a title, project, goal and done_when, and priority from 0", path)
	}
	return task, nil
}

func (t Task) bars() string { return "- " + strings.Join(t.DoneWhen, "\n- ") }

type candidate struct {
	role     string
	commit   string
	problems []string
}

// CallStats records how one agent invocation behaved, for cost and reliability telemetry.
type CallStats struct {
	Code       int   `json:"code"`
	TimedOut   bool  `json:"timed_out,omitempty"`
	DurationMs int64 `json:"duration_ms"`
	OutBytes   int   `json:"out_bytes"`
}

func statsOf(r proc.Result) CallStats {
	return CallStats{Code: r.Code, TimedOut: r.TimedOut, DurationMs: r.Duration.Milliseconds(), OutBytes: len(r.Out)}
}

// Round is what happened in one round, for the record.
type Round struct {
	Candidates  map[string]string    `json:"candidates"` // role to commit
	Claimed     int                  `json:"claimed"`
	Live        []string             `json:"live"`                   // titles of findings that reproduced
	BaseFailing []string             `json:"base_failing,omitempty"` // live findings that also fail on base
	Blocked     map[string][]string  `json:"blocked"`
	Stats       map[string]CallStats `json:"stats,omitempty"`
	Winner      string               `json:"winner,omitempty"`
}

const (
	Submitted = "submitted"
	Escalated = "escalated"
)

// Outcome of one task. It is also the record kept under .sluice/runs.
type Outcome struct {
	Task   string  `json:"task"`
	Base   string  `json:"base"`
	Seed   uint64  `json:"seed"`
	Status string  `json:"status"`
	Reason string  `json:"reason,omitempty"`
	Commit string  `json:"commit,omitempty"`
	Rounds []Round `json:"rounds"`
}

// Factory runs tasks. Make one with New.
type Factory struct {
	config *config.Config
	git    git.Repo
	secret []byte
	dice   *rand.Rand
	seed   uint64
}

func New(config *config.Config, secret []byte, seed uint64) (*Factory, error) {
	return &Factory{config, git.Repo{Root: config.Root}, secret, rand.New(rand.NewPCG(seed, 2)), seed},
		config.Independent()
}

func (f *Factory) ask(role, prompt, dir string) proc.Result {
	agent := f.config.Agents[role]
	limit := time.Duration(f.config.Flow.AgentTimeoutMinutes) * time.Minute
	cmd := proc.Fill(agent.Cmd, "model", agent.Model, "prompt", prompt)
	wrapped, err := proc.WrapSandbox(f.config.Flow.Sandbox, cmd, dir)
	if err != nil {
		return proc.Result{Code: 127, Out: err.Error()}
	}
	return proc.Run(wrapped, dir, proc.AgentEnv(), limit, prompt)
}

// both runs work for two roles at once.
func both(work func(i int) error) error {
	var errs [2]error
	var group sync.WaitGroup
	for i := range errs {
		group.Go(func() { errs[i] = work(i) })
	}
	group.Wait()
	if errs[0] != nil {
		return errs[0]
	}
	return errs[1]
}

// build lets a builder edit a copy of start. The result is one neutral commit on base, or a
// blocked candidate with no commit if the builder crashed or timed out, or nil if nothing changed.
func (f *Factory) build(role, base, start, prompt string) (*candidate, CallStats, error) {
	var tree string
	var res proc.Result
	err := git.Scratch(func(space string) error {
		work := filepath.Join(space, "project")
		if err := f.git.Export(start, work); err != nil {
			return err
		}
		own := git.Repo{Root: work}
		for _, args := range [][]string{
			{"init", "--quiet"},
			{"add", "--all"},
			{"-c", "user.name=base", "-c", "user.email=base@sluice.invalid",
				"commit", "--quiet", "--no-gpg-sign", "-m", "start"},
		} {
			if _, err := own.Run(args...); err != nil {
				return err
			}
		}
		res = f.ask(role, prompt, work)
		if res.TimedOut || res.Code != 0 {
			return nil
		}
		if err := git.Remove(filepath.Join(work, ".git")); err != nil {
			return err
		}
		home, err := f.git.Run("rev-parse", "--absolute-git-dir")
		if err != nil {
			return err
		}
		own.Env = []string{"GIT_DIR=" + home, "GIT_INDEX_FILE=" + filepath.Join(space, "index")}
		if _, err := own.Run("add", "--all"); err != nil {
			return err
		}
		tree, err = own.Run("write-tree")
		return err
	})
	stats := statsOf(res)
	if err != nil {
		return nil, stats, err
	}
	if res.TimedOut {
		return &candidate{role: role, problems: []string{"builder timed out before finishing"}}, stats, nil
	}
	if res.Code != 0 {
		return &candidate{role: role, problems: []string{fmt.Sprintf("builder exited %d", res.Code)}}, stats, nil
	}
	if same, err := f.git.Tree(base); err != nil || same == tree {
		return nil, stats, err
	}
	date, err := f.git.Date(base)
	if err != nil {
		return nil, stats, err
	}
	commit, err := f.git.CommitTree(tree, base, "candidate", neutral, date)
	return &candidate{role: role, commit: commit}, stats, err
}

func (f *Factory) precheck(c *candidate, base string) error {
	diff, err := f.git.Lines("diff", base, c.commit)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(diff, func(line string) bool {
		return strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") && Signature.MatchString(line)
	}) {
		c.problems = append(c.problems, "The change signs its author's name. Remove that line.")
	}
	return f.git.Checkout(c.commit, func(dir string) error {
		return gate.Run(f.config, dir, base, f.config.Flow.Quick, func(o gate.Outcome) {
			if !o.OK {
				lines := strings.Split(strings.TrimSpace(o.Out), "\n")
				tail := strings.Join(lines[max(0, len(lines)-40):], "\n")
				c.problems = append(c.problems, fmt.Sprintf("Check `%s`: %s\n%s", o.Name, o.Note, tail))
			}
		})
	})
}

type shown struct {
	label string
	*candidate
}

// review gives one reviewer's findings, or nil if it gave none that can be read. Labels are the
// reviewer's own, so the caller translates them back.
func (f *Factory) review(role string, task Task, base string, candidates []shown) (*Review, CallStats, error) {
	var review *Review
	var stats CallStats
	err := git.Scratch(func(packet string) error {
		var labels []string
		shape := Review{Findings: map[string][]Repro{}}
		for _, c := range candidates {
			if err := f.git.Export(c.commit, filepath.Join(packet, c.label)); err != nil {
				return err
			}
			diff, err := f.git.Run("diff", base, c.commit)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(packet, c.label+".diff"), []byte(diff+"\n"), 0o644); err != nil {
				return err
			}
			labels = append(labels, c.label)
			shape.Prefer = labels[0]
			shape.Findings[c.label] = []Repro{{Title: "...", Files: map[string]string{"repro.sh": "..."},
				Run: []string{"sh", "repro.sh"}}}
		}
		example, err := json.Marshal(shape)
		if err != nil {
			return err
		}
		prompt := fmt.Sprintf(reviewPrompt, strings.Join(labels, " and "), task.Goal, task.bars(), example)
		for range 2 {
			res := f.ask(role, prompt, packet)
			stats = statsOf(res)
			if res.TimedOut || res.Code != 0 {
				continue
			}
			if review = ParseReview(res.Out, labels); review != nil {
				break
			}
		}
		return nil
	})
	return review, stats, err
}

// shows says whether a repro holds for a commit, in a clean copy of it.
func (f *Factory) shows(repro Repro, commit string) (bool, error) {
	holds := false
	err := git.Scratch(func(space string) error {
		dir := filepath.Join(space, "tree")
		if err := f.git.Export(commit, dir); err != nil {
			return err
		}
		holds = ConfirmedIn(repro, dir, time.Duration(f.config.Flow.ReproTimeoutSeconds)*time.Second, f.config.Flow.Sandbox)
		return nil
	})
	return holds, err
}

// Run takes a task from base to a signed commit on submit/<task>, or gives up and says why.
func (f *Factory) Run(task Task, base string) (Outcome, error) {
	outcome := Outcome{Task: task.ID, Base: base, Seed: f.seed, Status: Escalated}
	if _, known := f.config.Projects[task.Project]; !known {
		return outcome, fmt.Errorf("%s names no known project: %q", task.ID, task.Project)
	}
	type start struct{ commit, prompt string }
	fresh := start{base, fmt.Sprintf(buildPrompt, task.Goal, task.bars())}
	starts := [2]start{fresh, fresh}

	for range f.config.Flow.MaxRounds {
		var built [2]*candidate
		var buildStats [2]CallStats
		if err := both(func(i int) (err error) {
			built[i], buildStats[i], err = f.build(config.Roles[i], base, starts[i].commit, starts[i].prompt)
			return err
		}); err != nil {
			return outcome, err
		}
		round := Round{
			Candidates: map[string]string{},
			Blocked:    map[string][]string{},
			Live:       []string{},
			Stats:      map[string]CallStats{config.Roles[0]: buildStats[0], config.Roles[1]: buildStats[1]},
		}
		var ready []*candidate
		for _, c := range built {
			if c == nil || c.commit == "" {
				continue
			}
			round.Candidates[c.role] = c.commit
			if err := f.precheck(c, base); err != nil {
				return outcome, err
			}
			if len(c.problems) == 0 {
				ready = append(ready, c)
			}
		}
		var twin *candidate
		if len(ready) == 2 && ready[0].commit == ready[1].commit {
			ready, twin = ready[:1], ready[1] // both wrote the very same change: review it once
		}

		var votes []string
		if len(ready) > 0 {
			reviews, revStats, err := f.reviewBoth(task, base, ready)
			if err != nil {
				return outcome, err
			}
			round.Stats[config.Roles[2]] = revStats[0]
			round.Stats[config.Roles[3]] = revStats[1]
			if reviews == nil {
				outcome.Rounds = append(outcome.Rounds, round)
				outcome.Reason = "a reviewer gave no readable review"
				return outcome, nil
			}
			if votes, err = f.weigh(reviews, ready, base, &round); err != nil {
				return outcome, err
			}
		}
		if twin != nil {
			twin.problems = ready[0].problems // what is found counts for both
		}

		var clean []*candidate
		for _, c := range ready {
			if len(c.problems) == 0 {
				clean = append(clean, c)
			}
		}
		for i, c := range built {
			starts[i] = fresh
			if c != nil && len(c.problems) > 0 {
				round.Blocked[c.role] = c.problems
				if c.commit != "" {
					starts[i] = start{c.commit, fmt.Sprintf(fixPrompt, task.Goal, task.bars(), strings.Join(c.problems, "\n\n"))}
				}
			}
		}
		if len(clean) > 0 {
			winner, err := f.choose(clean, votes, base)
			if err != nil {
				return outcome, err
			}
			round.Winner = winner.role
			outcome.Rounds = append(outcome.Rounds, round)
			outcome.Commit, err = f.submit(task, winner, base, len(outcome.Rounds))
			if err == nil {
				outcome.Status, outcome.Reason = Submitted, ""
			}
			return outcome, err
		}
		outcome.Rounds = append(outcome.Rounds, round)
		outcome.Reason = "no clean candidate"
		if built[0] == nil && built[1] == nil {
			outcome.Reason = "both builders changed nothing"
		}
	}
	return outcome, nil
}

// byCommit is a review with its labels translated back.
type byCommit struct {
	findings map[string][]Repro
	prefer   string
}

// reviewBoth asks two reviewers at once, each with the candidates in its own order. It gives nil
// unless both can be read.
func (f *Factory) reviewBoth(task Task, base string, ready []*candidate) ([]byCommit, [2]CallStats, error) {
	var orders [2][]shown
	for i := range orders {
		for n, at := range f.dice.Perm(len(ready)) {
			orders[i] = append(orders[i], shown{[]string{"X", "Y"}[n], ready[at]})
		}
	}
	var said [2]*Review
	var stats [2]CallStats
	if err := both(func(i int) (err error) {
		said[i], stats[i], err = f.review(config.Roles[2+i], task, base, orders[i])
		return err
	}); err != nil {
		return nil, stats, err
	}
	var reviews []byCommit
	for i, review := range said {
		if review == nil {
			return nil, stats, nil
		}
		translated := byCommit{findings: map[string][]Repro{}}
		for _, c := range orders[i] {
			translated.findings[c.commit] = review.Findings[c.label]
			if review.Prefer == c.label {
				translated.prefer = c.commit
			}
		}
		reviews = append(reviews, translated)
	}
	return reviews, stats, nil
}

// weigh keeps only live repros, tries one that holds for one candidate on all of them, and
// checks whether each live repro also fails on base so regressions and spec checks stay distinct.
func (f *Factory) weigh(reviews []byCommit, ready []*candidate, base string, round *Round) ([]string, error) {
	var live []Repro
	var baseFail []bool
	var votes []string
	for _, review := range reviews {
		votes = append(votes, review.prefer)
		for _, c := range ready {
			for _, repro := range review.findings[c.commit] {
				round.Claimed++
				if slices.ContainsFunc(live, repro.same) {
					continue
				}
				holds, err := f.shows(repro, c.commit)
				if err != nil {
					return nil, err
				}
				if holds {
					onBase, err := f.shows(repro, base)
					if err != nil {
						return nil, err
					}
					live = append(live, repro)
					baseFail = append(baseFail, onBase)
					round.Live = append(round.Live, repro.Title)
					if onBase {
						round.BaseFailing = append(round.BaseFailing, repro.Title)
					}
				}
			}
		}
	}
	for _, c := range ready {
		for i, repro := range live {
			holds, err := f.shows(repro, c.commit)
			if err != nil {
				return nil, err
			}
			if holds {
				text := repro.Title + "\nThis fails: " + strings.Join(repro.Run, " ")
				if baseFail[i] {
					text += "\n(note: this repro also exits 1 on base)"
				}
				for name, content := range repro.Files {
					text += "\n--- " + name + "\n" + content
				}
				c.problems = append(c.problems, text)
			}
		}
	}
	return votes, nil
}

// choose prefers the most votes, then the smaller diff, then a seeded coin.
func (f *Factory) choose(clean []*candidate, votes []string, base string) (*candidate, error) {
	var best *candidate
	var bestVotes, bestSize int
	for _, at := range f.dice.Perm(len(clean)) { // the coin: the first one keeps a draw
		c, count := clean[at], 0
		for _, vote := range votes {
			if vote == c.commit {
				count++
			}
		}
		diff, err := f.git.Lines("diff", "--unified=0", base, c.commit)
		if err != nil {
			return nil, err
		}
		if best == nil || count > bestVotes || count == bestVotes && len(diff) < bestSize {
			best, bestVotes, bestSize = c, count, len(diff)
		}
	}
	return best, nil
}

func (f *Factory) submit(task Task, winner *candidate, base string, rounds int) (string, error) {
	tree, err := f.git.Tree(winner.commit)
	if err != nil {
		return "", err
	}
	trailers := map[string]string{
		"Sluice-Task": task.ID, "Sluice-Project": task.Project,
		"Sluice-Priority": strconv.Itoa(task.Priority), "Sluice-Rounds": strconv.Itoa(rounds),
	}
	message := task.Title + "\n\n" + strings.TrimSpace(task.Goal) + "\n\n"
	for _, name := range attest.Signed {
		message += name + ": " + trailers[name] + "\n"
	}
	message += attest.Seal + ": " + attest.Sign(f.secret, tree, base, trailers) + "\n"
	now := time.Now().UTC().Format(time.RFC3339) // the queue lands oldest first
	commit, err := f.git.CommitTree(tree, base, message, neutral, now)
	if err != nil {
		return "", err
	}
	_, err = f.git.Run("push", "--quiet", "--force", f.config.Queue.Remote, commit+":refs/heads/submit/"+task.ID)
	return commit, err
}
