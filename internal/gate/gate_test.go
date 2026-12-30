package gate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/proc"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/testkit"
)

var (
	sha     = strings.Repeat("a", 40)
	systems = []string{"linux", "macos", "windows"}
)

func jobs(ends ...string) (found []Job) {
	for i, end := range ends {
		found = append(found, Job{Name: "gate (" + systems[i] + ")", Conclusion: end, HeadSHA: sha})
	}
	return found
}

func TestGreenNeedsAllThreeSystems(t *testing.T) {
	good := jobs("success", "success", "success")
	testkit.Same(t, "three", JudgeJobs(good, sha, systems), queue.Green)
	testkit.Same(t, "two", JudgeJobs(good[:2], sha, systems), queue.Unknown)
	testkit.Same(t, "none", JudgeJobs(nil, sha, systems), queue.Unknown)
	testkit.Same(t, "one failed", JudgeJobs(jobs("success", "", "failure"), sha, systems), queue.Red)
	for _, end := range []string{"skipped", "neutral", "cancelled", "timed_out", "action_required", ""} {
		testkit.Same(t, end, JudgeJobs(jobs("success", "success", end), sha, systems), queue.Unknown)
	}
	good[1].HeadSHA = "another"
	testkit.Same(t, "another commit", JudgeJobs(good, sha, systems), queue.Unknown)
}

func TestJudgesJobsAsRecorded(t *testing.T) {
	for i, row := range testkit.Recorded[struct {
		Jobs    []Job
		Verdict queue.Verdict
	}](t, "jobs") {
		testkit.Same(t, fmt.Sprintf("case %d", i), JudgeJobs(row.Jobs, "a", systems), row.Verdict)
	}
}

func TestJudgesChecksAsRecorded(t *testing.T) {
	check := config.Check{Name: "t", Work: `Ran (\d+) tests`, MinWork: 5}
	for i, row := range testkit.Recorded[struct {
		Code, Work int
		Out, Note  string
		OK         bool
		TimedOut   bool `json:"timed_out"`
	}](t, "checks") {
		got, err := Judge(check, proc.Result{Code: row.Code, Out: row.Out, TimedOut: row.TimedOut})
		testkit.Must(t, err)
		testkit.Same(t, fmt.Sprintf("case %d", i), got, Outcome{"t", row.OK, row.Work, row.Note, row.Out})
	}
}

func TestWorkMayBeCountedInMatches(t *testing.T) {
	check := config.Check{Name: "t", Work: `^--- PASS`, MinWork: 2}
	for out, ok := range map[string]bool{"--- PASS\n--- PASS\n": true, "--- PASS\n": false, "": false} {
		got, err := Judge(check, proc.Result{Out: out})
		testkit.Must(t, err)
		testkit.Same(t, out, got.OK, ok)
	}
	for _, bad := range []string{"(", "(--)"} {
		if _, err := Judge(config.Check{Work: bad}, proc.Result{Out: "-- PASS"}); err == nil {
			t.Errorf("%q was taken for a work pattern", bad)
		}
	}
}

func TestExactRefusesAnotherCommitOrAnEditedTree(t *testing.T) {
	repo := testkit.Repo(t, map[string]string{"a": "1\n"})
	first := testkit.Git(t, repo, "rev-parse", "HEAD")
	testkit.Must(t, Exact(repo, first))
	second := testkit.Save(t, repo, map[string]string{"a": "2\n"})
	if Exact(repo, first) == nil {
		t.Error("took another commit")
	}
	testkit.Must(t, os.WriteFile(filepath.Join(repo.Root, "b"), []byte("stray"), 0o644))
	if Exact(repo, second) == nil {
		t.Error("took an edited tree")
	}
}

func TestMergeBase(t *testing.T) {
	repo := testkit.Repo(t, map[string]string{"a": "1\n"})
	start := testkit.Git(t, repo, "rev-parse", "HEAD")
	settings := config.Queue{Remote: "origin", Main: "main"}
	testkit.Git(t, repo, "checkout", "--quiet", "-b", "work")
	testkit.Save(t, repo, map[string]string{"a": "2\n"})
	got, err := MergeBase(repo, settings)
	testkit.Must(t, err)
	testkit.Same(t, "base", got, start)
	settings.Main = "nowhere"
	if _, err := MergeBase(repo, settings); err == nil {
		t.Error("compared with a branch that is not there")
	}
}

func TestRunNamesUnknownChecks(t *testing.T) {
	if err := Run(testkit.Config(t), ".", "", []string{"tset"}, nil); err == nil {
		t.Error("ran a check that is not there")
	}
}

func TestRunParallelPreservesOrder(t *testing.T) {
	cfg := &config.Config{
		Gate: config.Gate{
			TimeoutMinutes: 1,
			Parallel:       true,
			Checks: []config.Check{
				{Name: "slow-a", Run: []string{"go", "version"}, Work: `go version`, MinWork: 1},
				{Name: "fast-b", Run: []string{"go", "version"}, Work: `go version`, MinWork: 1},
				{Name: "slow-c", Run: []string{"go", "version"}, Work: `go version`, MinWork: 1},
			},
		},
		Flow: config.Flow{Quick: []string{"fast-b"}},
	}
	var names []string
	testkit.Must(t, Run(cfg, t.TempDir(), "", nil, func(o Outcome) {
		testkit.Same(t, o.Name, o.OK, true)
		names = append(names, o.Name)
	}))
	testkit.Same(t, "order", names, []string{"slow-a", "fast-b", "slow-c"})
}

// onGitHub asks the gate about a commit, against a scripted API and a real remote.
func onGitHub(t *testing.T, polls [][]workflowRun, ends []Job, broken string) (queue.Verdict, []string, string) {
	t.Helper()
	repo := testkit.Repo(t, map[string]string{"a": "1\n"})
	bare := filepath.Join(filepath.Dir(repo.Root), "remote.git")
	testkit.Git(t, repo, "init", "--quiet", "--bare", bare)
	testkit.Git(t, repo, "remote", "add", "origin", bare)
	head := testkit.Git(t, repo, "rev-parse", "HEAD")
	for i := range ends {
		ends[i].HeadSHA = head
	}
	var calls []string
	api := func(method, path string, body, answer any) error {
		text, _ := json.Marshal(body)
		calls = append(calls, method+" "+path+" "+string(text))
		if broken != "" && strings.Contains(path, broken) {
			return errors.New("the API is down")
		}
		var reply any
		if strings.Contains(path, "/jobs") {
			reply = map[string]any{"jobs": ends}
		} else if strings.Contains(path, "/runs?") {
			reply = map[string]any{"workflow_runs": polls[0]}
			if len(polls) > 1 {
				polls = polls[1:]
			}
		} else {
			return nil
		}
		text, err := json.Marshal(reply)
		testkit.Must(t, err)
		return json.Unmarshal(text, answer)
	}
	settings := *testkit.Config(t)
	settings.Root = repo.Root
	verdict := GitHub{Config: &settings, Repository: "o/r", API: api, Say: func(string) {}}.Verdict(head)
	testkit.Same(t, "branches left behind", testkit.Git(t, repo, "ls-remote", "origin"), "")
	return verdict, calls, head
}

func TestWaitsForTheNewRunAndIgnoresOlderOnes(t *testing.T) {
	old, queued, done := workflowRun{1, "completed", "old"}, workflowRun{2, "queued", "new"}, workflowRun{2, "completed", "new"}
	verdict, calls, head := onGitHub(t, [][]workflowRun{{old}, {old}, {queued, old}, {done, old}},
		jobs("success", "success", "success"), "")
	testkit.Same(t, "verdict", verdict, queue.Green)
	want := fmt.Sprintf(`POST repos/o/r/actions/workflows/gate.yml/dispatches {"inputs":{"sha":"%s"},"ref":"candidate/%s"}`, head, head)
	testkit.Same(t, "start", calls[1], want)
	testkit.Same(t, "jobs", calls[len(calls)-1], "GET repos/o/r/actions/runs/2/jobs?per_page=100 null")
}

func TestAMissingSystemOrABrokenAPIIsNoAnswer(t *testing.T) {
	done := [][]workflowRun{{}, {{2, "completed", "new"}}}
	verdict, _, _ := onGitHub(t, done, jobs("success", "success"), "")
	testkit.Same(t, "a missing system", verdict, queue.Unknown)
	for _, broken := range []string{"/runs?", "/dispatches", "/jobs"} {
		verdict, _, _ := onGitHub(t, done, jobs("success", "success", "success"), broken)
		testkit.Same(t, broken, verdict, queue.Unknown)
	}
}
