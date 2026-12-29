// Package remote is the queue's view of a git remote.
//
//	submit/<id>     one reviewed commit, waiting
//	candidate/<sha> a batch being gated
//	bounced/<id>    refused or faulty, kept for its builder
//	sluice/ledger   append-only history of every landing and bounce
//
// Landing is one atomic push: main moves, submissions retire and the ledger grows together, or
// nothing changes. A crash therefore has no half-done state to recover from.
package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jaykv/sluice/internal/attest"
	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/queue"
)

const (
	ledgerBranch = "sluice/ledger"
	ledgerFile   = "ledger.jsonl"
	// Seen is where this machine keeps the remote's branches as it last saw them.
	Seen = "refs/sluice/seen/"
)

// Remote is a queue.Remote on a real repository.
type Remote struct {
	Git    git.Repo
	Config *config.Config
	Secret []byte
	// WeakToken means the login cannot push changes to workflows, so those bounce.
	WeakToken bool
}

func New(config *config.Config, secret []byte) *Remote {
	return &Remote{Git: git.Repo{Root: config.Root}, Config: config, Secret: secret}
}

func (r *Remote) fetch() error {
	_, err := r.Git.Run("fetch", "--quiet", "--prune", "--no-tags", r.Config.Queue.Remote,
		"+refs/heads/*:"+Seen+"*")
	return err
}

// seen is the commit a branch was at when last fetched, or "".
func (r *Remote) seen(branch string) string {
	sha, err := r.Git.Run("rev-parse", "--verify", "--quiet", Seen+branch)
	if err != nil {
		return ""
	}
	return sha
}

func (r *Remote) Main() (string, error) {
	if err := r.fetch(); err != nil {
		return "", err
	}
	if sha := r.seen(r.Config.Queue.Main); sha != "" {
		return sha, nil
	}
	return "", fmt.Errorf("%s has no branch %s", r.Config.Queue.Remote, r.Config.Queue.Main)
}

func (r *Remote) Waiting() ([]queue.Submission, error) {
	if err := r.fetch(); err != nil {
		return nil, err
	}
	refs, err := r.Git.Lines("for-each-ref", "--sort=refname", "--sort=committerdate",
		"--format=%(objectname) %(refname)", Seen+"submit/")
	if err != nil {
		return nil, err
	}
	var found []queue.Submission
	for _, line := range refs {
		sha, ref, _ := strings.Cut(line, " ")
		trailers, err := r.Git.Trailers(sha)
		if err != nil {
			return nil, err
		}
		paths, err := r.Git.Lines("-c", "core.quotePath=false", "diff-tree", "--no-commit-id",
			"--name-only", "-r", sha)
		if err != nil {
			return nil, err
		}
		priority, err := strconv.Atoi(trailers["Sluice-Priority"])
		if err != nil || priority < 0 {
			priority = 1
		}
		found = append(found, queue.Submission{ID: strings.TrimPrefix(ref, Seen+"submit/"), SHA: sha,
			Project: trailers["Sluice-Project"], Paths: paths, Priority: priority})
	}
	return found, nil
}

func (r *Remote) Admit(s queue.Submission) (string, error) {
	line, err := r.Git.Run("log", "-1", "--format=%P", s.SHA)
	if err != nil {
		return "", err
	}
	parents := strings.Fields(line)
	if len(parents) != 1 {
		return "must be exactly one commit with one parent", nil
	}
	if !r.Git.OK("merge-base", "--is-ancestor", parents[0], Seen+r.Config.Queue.Main) {
		return "is not based on main", nil
	}
	tree, err := r.Git.Tree(s.SHA)
	if err != nil {
		return "", err
	}
	trailers, err := r.Git.Trailers(s.SHA)
	if err != nil {
		return "", err
	}
	if !attest.Verify(r.Secret, tree, parents[0], trailers) {
		return "has no valid review attestation", nil
	}
	project, known := r.Config.Projects[s.Project]
	if !known {
		return fmt.Sprintf("names no known project: %q", s.Project), nil
	}
	var outside []string
	for _, path := range s.Paths {
		if !queue.Touches([]string{path}, project.MayTouch) {
			outside = append(outside, path)
		}
	}
	if len(outside) > 0 {
		return s.Project + " may not touch " + strings.Join(outside, ", "), nil
	}
	if r.WeakToken && queue.Touches(s.Paths, []string{".github/workflows/*"}) {
		return "changes workflows, which this queue's token may not push", nil
	}
	return "", nil
}

func (r *Remote) Chain(base string, batch []queue.Submission) (queue.Chain, error) {
	var chain queue.Chain
	tip := base
	for _, submission := range batch {
		commit, reason, err := r.replay(submission.SHA, tip)
		if err != nil {
			return chain, err
		}
		if reason != "" {
			if len(chain.Commits) == 0 {
				chain.Rejected = &queue.Bounce{Submission: submission, Reason: reason}
			}
			return chain, nil
		}
		chain.Submissions = append(chain.Submissions, submission)
		chain.Commits = append(chain.Commits, commit)
		tip = commit
	}
	return chain, nil
}

func (r *Remote) replay(sha, tip string) (commit, reason string, err error) {
	commit, err = r.Git.Replay(sha, tip)
	if err != nil {
		return "", "", err
	}
	if commit == "" {
		return "", "conflicts with main", nil
	}
	after, err := r.Git.Tree(commit)
	if err != nil {
		return "", "", err
	}
	before, err := r.Git.Tree(tip)
	if err != nil {
		return "", "", err
	}
	if after == before {
		return "", "changes nothing that is not already on main", nil
	}
	return commit, "", nil
}

// Ledger is every landing and bounce so far, as last fetched.
func (r *Remote) Ledger() ([]queue.Event, error) {
	if r.seen(ledgerBranch) == "" {
		return nil, nil
	}
	lines, err := r.Git.Lines("show", Seen+ledgerBranch+":"+ledgerFile)
	if err != nil {
		return nil, err
	}
	events := make([]queue.Event, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &events[i]); err != nil {
			return nil, fmt.Errorf("ledger line %d: %w", i+1, err)
		}
	}
	return events, nil
}

func (r *Remote) ledgerCommit(parent string, events []queue.Event) (string, error) {
	past, err := r.Ledger()
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, event := range append(past, events...) {
		line, err := json.Marshal(event)
		if err != nil {
			return "", err
		}
		text.Write(append(line, '\n'))
	}
	blob, err := r.Git.Object(text.String())
	if err != nil {
		return "", err
	}
	tree, err := r.Git.OneFileTree(ledgerFile, blob)
	if err != nil {
		return "", err
	}
	return r.Git.CommitTree(tree, parent, "ledger", git.QueueIdentity, "")
}

func (r *Remote) Commit(
	expected, new string, landed []queue.Submission, bounced []queue.Bounce, events []queue.Event,
) (bool, error) {
	main, before := r.Config.Queue.Main, r.seen(ledgerBranch)
	if !r.Git.OK("merge-base", "--is-ancestor", expected, new) {
		return false, fmt.Errorf("%s is not a fast-forward of %s", new, expected)
	}
	ledger, err := r.ledgerCommit(before, events)
	if err != nil {
		return false, err
	}
	leases := []string{"push", "--quiet", "--atomic",
		"--force-with-lease=refs/heads/" + main + ":" + expected,
		"--force-with-lease=refs/heads/" + ledgerBranch + ":" + before}
	specs := []string{r.Config.Queue.Remote, ledger + ":refs/heads/" + ledgerBranch}
	if new != expected {
		specs = append(specs, new+":refs/heads/"+main)
	}
	gone := map[string]string{}
	retire := func(s queue.Submission) {
		ref := "refs/heads/submit/" + s.ID
		leases = append(leases, "--force-with-lease="+ref+":"+s.SHA)
		specs = append(specs, ":"+ref)
		gone[s.ID] = s.SHA
	}
	for _, s := range landed {
		retire(s)
	}
	for _, b := range bounced {
		retire(b.Submission)
		specs = append(specs, "+"+b.Submission.SHA+":refs/heads/bounced/"+b.Submission.ID)
	}
	code, _, why := r.Git.Raw("", append(leases, specs...)...)
	if err := r.fetch(); err != nil {
		return false, err
	}
	if code != 0 && r.seen(main) == expected && r.seen(ledgerBranch) == before {
		moved := false
		for id, sha := range gone {
			moved = moved || r.seen("submit/"+id) != sha
		}
		if !moved {
			return false, errors.New("the remote refused the push though nothing had moved: " + why)
		}
	}
	return code == 0, nil
}
