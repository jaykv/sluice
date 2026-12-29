package demo_test

// The blinded flow and the whole factory end to end, with scripted agents.

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/attest"
	"github.com/jaykv/sluice/internal/cli"
	"github.com/jaykv/sluice/internal/demo"
	"github.com/jaykv/sluice/internal/flow"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/testkit"
)

func TestMain(m *testing.M) {
	testkit.Main(m, func(args []string) int { return cli.Main(cli.App{}, args) })
}

// play runs the first demo task with other agents.
func play(t *testing.T, models ...string) flow.Outcome {
	t.Helper()
	settings, err := demo.Project(testkit.Space(t), models...)
	testkit.Must(t, err)
	repo := git.Repo{Root: settings.Root}
	base := testkit.Git(t, repo, "rev-parse", "HEAD")
	factory, err := flow.New(settings, demo.Secret, 0)
	testkit.Must(t, err)
	outcome, err := factory.Run(demo.Tasks[0], base)
	testkit.Must(t, err)
	if outcome.Commit != "" {
		tree, err := repo.Tree(outcome.Commit)
		testkit.Must(t, err)
		seal, err := repo.Trailers(outcome.Commit)
		testkit.Must(t, err)
		testkit.Same(t, "signature", attest.Verify(demo.Secret, tree, base, seal), true)
		said := testkit.Git(t, repo, "log", "-1", "--format=%B%an%ae%cn%ce", outcome.Commit)
		for _, name := range []string{"first", "second", "stubborn", "builder"} {
			if strings.Contains(said, name) {
				t.Errorf("the commit tells who built it: %s", said)
			}
		}
		testkit.Same(t, "submitted", testkit.Git(t, repo, "ls-remote", "origin", "refs/heads/submit/remaining"),
			outcome.Commit+"\trefs/heads/submit/remaining")
	}
	return outcome
}

func TestABlockedBuilderGetsTheReproAndOneMoreTry(t *testing.T) {
	t.Parallel()
	outcome := play(t, "first", "stubborn")
	testkit.Same(t, "status", outcome.Status, flow.Submitted)
	testkit.Same(t, "rounds", len(outcome.Rounds), 2)
	testkit.Same(t, "blocked at first", len(outcome.Rounds[0].Blocked), 2)
	testkit.Same(t, "winner", outcome.Rounds[1].Winner, "builder_b")
}

func TestUnsettledAfterTwoRoundsGoesToTheCoordinator(t *testing.T) {
	t.Parallel()
	outcome := play(t, "first", "stubborn", "second", "stubborn-2")
	testkit.Same(t, "status", outcome.Status, flow.Escalated)
	testkit.Same(t, "rounds", len(outcome.Rounds), 2)
	testkit.Same(t, "commit", outcome.Commit, "")
	testkit.Same(t, "reason", outcome.Reason, "no clean candidate")
}

func TestNoReadableReviewMeansNoLanding(t *testing.T) {
	t.Parallel()
	outcome := play(t, "fourth", "mute")
	testkit.Same(t, "status", outcome.Status, flow.Escalated)
	testkit.Same(t, "reason", outcome.Reason, "a reviewer gave no readable review")
}

func TestBuildersThatChangeNothing(t *testing.T) {
	t.Parallel()
	outcome := play(t, "first", "mute", "second", "mute-2")
	testkit.Same(t, "status", outcome.Status, flow.Escalated)
	testkit.Same(t, "reason", outcome.Reason, "both builders changed nothing")
}

func TestTheDemo(t *testing.T) {
	t.Parallel()
	result, err := demo.Play(t.Logf)
	testkit.Must(t, err)
	for id, outcome := range result.Outcomes {
		testkit.Same(t, id, outcome.Status, flow.Submitted)
	}
	first := result.Outcomes["remaining"].Rounds[0]
	if len(first.Blocked["builder_b"]) != 1 || len(first.Blocked) != 1 {
		t.Errorf("only builder_b should be blocked, once: %q", first.Blocked)
	}
	testkit.Same(t, "winner", first.Winner, "builder_a")
	testkit.Same(t, "live", first.Live, []string{"Remaining promises more than is admitted"})
	testkit.Same(t, "claimed, with the false alarms", first.Claimed, 6)
	// The rename and Remaining each pass alone and break together. Whichever is later goes.
	var fates []string
	explained := false
	for _, event := range result.Events {
		fates = append(fates, event.Event)
		explained = explained || event.ID == "explain-ticks" && event.Event == "landed"
	}
	sort.Strings(fates)
	testkit.Same(t, "fates", fates, []string{"bounced", "landed", "landed"})
	testkit.Same(t, "the harmless one landed", explained, true)
	testkit.Same(t, "commits", len(result.History), 3)
	if slices.ContainsFunc(result.History, func(line string) bool { return len(strings.Fields(line)) > 2 }) {
		t.Error("a merge commit on main")
	}
}
