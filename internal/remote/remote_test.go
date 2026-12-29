package remote_test

// The queue's git side, on real repositories.

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/attest"
	"github.com/jaykv/sluice/internal/audit"
	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/remote"
	"github.com/jaykv/sluice/internal/testkit"
)

var secret = []byte(strings.Repeat("k", 32))

type green struct{}

func (green) Verdict(string) queue.Verdict { return queue.Green }

type place struct {
	*testing.T
	git    git.Repo
	bare   git.Repo
	base   string
	remote *remote.Remote
}

type files = map[string]string

func setup(t *testing.T) *place {
	t.Helper()
	t.Parallel()
	text, err := os.ReadFile(filepath.Join(testkit.Root(), "sluice.toml"))
	testkit.Must(t, err)
	p := &place{T: t, git: testkit.Repo(t, files{"sluice.toml": string(text), "sample/a": "1\n"})}
	p.bare.Root = filepath.Join(filepath.Dir(p.git.Root), "remote.git")
	testkit.Git(t, p.git, "init", "--quiet", "--bare", "-b", "main", p.bare.Root)
	testkit.Git(t, p.git, "remote", "add", "origin", p.bare.Root)
	testkit.Git(t, p.git, "push", "--quiet", "origin", "main")
	p.base = testkit.Git(t, p.git, "rev-parse", "HEAD")
	settings, err := config.Load(p.git.Root)
	testkit.Must(t, err)
	p.remote = remote.New(settings, secret)
	return p
}

type change struct {
	project, priority string
	secret            []byte
}

func (p *place) submit(id string, what files, c change) string {
	p.Helper()
	if c.project == "" {
		c.project = "feature"
	}
	if c.priority == "" {
		c.priority = "1"
	}
	if c.secret == nil {
		c.secret = secret
	}
	testkit.Git(p, p.git, "checkout", "--quiet", "--detach", p.base)
	tree, err := p.git.Tree(testkit.Save(p, p.git, what))
	testkit.Must(p, err)
	trailers := map[string]string{"Sluice-Task": id, "Sluice-Project": c.project,
		"Sluice-Priority": c.priority, "Sluice-Rounds": "1"}
	message := id + "\n\n"
	for _, name := range attest.Signed {
		message += name + ": " + trailers[name] + "\n"
	}
	message += attest.Seal + ": " + attest.Sign(c.secret, tree, p.base, trailers) + "\n"
	sha, err := p.git.CommitTree(tree, p.base, message, "t <t@t.invalid>", "")
	testkit.Must(p, err)
	p.push(sha, "submit/"+id)
	return sha
}

func (p *place) push(sha, branch string) {
	p.Helper()
	testkit.Git(p, p.git, "push", "--quiet", "--force", "origin", sha+":refs/heads/"+branch)
}

// byHand commits on top of a commit and pushes to main, around the queue.
func (p *place) byHand(on string) string {
	p.Helper()
	testkit.Git(p, p.git, "checkout", "--quiet", "--detach", on)
	sha := testkit.Save(p, p.git, files{"sample/rival": "r\n"})
	p.push(sha, "main")
	return sha
}

func (p *place) waiting() map[string]queue.Submission {
	p.Helper()
	all, err := p.remote.Waiting()
	testkit.Must(p, err)
	found := map[string]queue.Submission{}
	for _, s := range all {
		found[s.ID] = s
	}
	return found
}

func (p *place) refusal(id string) string {
	p.Helper()
	p.main()
	reason, err := p.remote.Admit(p.waiting()[id])
	testkit.Must(p, err)
	return reason
}

func (p *place) main() string {
	p.Helper()
	sha, err := p.remote.Main()
	testkit.Must(p, err)
	return sha
}

func (p *place) ledger() []queue.Event {
	p.Helper()
	events, err := p.remote.Ledger()
	testkit.Must(p, err)
	return events
}

func (p *place) strays() []string {
	p.Helper()
	found, err := audit.History(p.git, p.main(), p.ledger())
	testkit.Must(p, err)
	return found
}

func (p *place) drain(most int) {
	p.Helper()
	_, err := queue.New(p.remote, green{}, nil, most, 1).Drain(20)
	testkit.Must(p, err)
}

func (p *place) contains(what, text, want string) {
	p.Helper()
	if !strings.Contains(text, want) {
		p.Errorf("%s: %q does not say %q", what, text, want)
	}
}

func TestReadsWhatWaits(t *testing.T) {
	p := setup(t)
	sha := p.submit("one", files{"sample/b é": "x\n"}, change{priority: "0"})
	testkit.Same(t, "waiting", p.waiting()["one"], queue.Submission{ID: "one", SHA: sha, Project: "feature",
		Paths: []string{"sample/b é"}, Priority: 0})
	testkit.Same(t, "refusal", p.refusal("one"), "")
}

func TestRefusesUnsignedAndEditedWork(t *testing.T) {
	p := setup(t)
	p.submit("forged", files{"sample/b": "x\n"}, change{secret: []byte(strings.Repeat("z", 32))})
	p.contains("forged", p.refusal("forged"), "attestation")
	sha := p.submit("edited", files{"sample/b": "x\n"}, change{})
	message := testkit.Git(t, p.git, "log", "-1", "--format=%B", sha)
	for what, amend := range map[string]func(){
		"another tree": func() {
			testkit.Must(t, os.WriteFile(filepath.Join(p.git.Root, "sample/b"), []byte("evil\n"), 0o644))
			testkit.Git(t, p.git, "commit", "--quiet", "--all", "--amend", "--no-edit")
		},
		"another priority": func() {
			testkit.Git(t, p.git, "commit", "--quiet", "--amend", "-m",
				strings.Replace(message, "Priority: 1", "Priority: 0", 1))
		},
	} {
		testkit.Git(t, p.git, "checkout", "--quiet", "--detach", sha)
		amend()
		p.push("HEAD", "submit/edited")
		p.contains(what, p.refusal("edited"), "attestation")
	}
}

func TestRefusesTwoCommitsAndMerges(t *testing.T) {
	p := setup(t)
	sha := p.submit("two", files{"sample/b": "x\n"}, change{})
	testkit.Git(t, p.git, "checkout", "--quiet", "--detach", sha)
	testkit.Save(t, p.git, files{"sample/c": "y\n"})
	p.push("HEAD", "submit/two")
	p.contains("two commits", p.refusal("two"), "not based on main")
	testkit.Git(t, p.git, "checkout", "--quiet", "--detach", p.base)
	testkit.Git(t, p.git, "merge", "--quiet", "--no-ff", "-m", "merge", sha)
	p.push("HEAD", "submit/merge")
	p.contains("a merge", p.refusal("merge"), "exactly one commit")
}

func TestProjectsStayOnTheirGround(t *testing.T) {
	p := setup(t)
	p.submit("stray", files{"sample/b": "x\n"}, change{project: "coordinator"})
	testkit.Same(t, "stray", p.refusal("stray"), "coordinator may not touch sample/b")
	p.submit("who", files{"sample/b": "x\n"}, change{project: "nobody"})
	p.contains("who", p.refusal("who"), "no known project")
}

func TestAWeakTokenBouncesWorkflowChanges(t *testing.T) {
	p := setup(t)
	p.submit("flow", files{".github/workflows/x.yml": "x\n"}, change{})
	testkit.Same(t, "a strong token", p.refusal("flow"), "")
	p.remote.WeakToken = true
	p.contains("a weak token", p.refusal("flow"), "workflows")
}

func TestLandsTheTestedCommitInOneLineOfHistory(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	p.submit("two", files{"sample/c": "y\n"}, change{})
	p.submit("clash", files{"sample/b": "z\n"}, change{priority: "2"})
	p.drain(3)
	var fates []string
	for _, event := range p.ledger() {
		fates = append(fates, event.Event+" "+event.ID)
	}
	sort.Strings(fates)
	testkit.Same(t, "ledger", fates, []string{"bounced clash", "landed one", "landed two"})
	lines, err := p.bare.Lines("rev-list", "--parents", "main")
	testkit.Must(t, err)
	testkit.Same(t, "commits on main", len(lines), 3)
	for _, line := range lines {
		if len(strings.Fields(line)) > 2 {
			t.Errorf("a merge commit: %s", line)
		}
	}
	testkit.Same(t, "submit/", testkit.Git(t, p.bare, "for-each-ref", "refs/heads/submit"), "")
	testkit.Same(t, "bounced/", testkit.Git(t, p.bare, "for-each-ref", "--format=%(refname)", "refs/heads/bounced"),
		"refs/heads/bounced/clash")
	testkit.Same(t, "strays", p.strays(), []string(nil))
}

func TestRebuildingAChainGivesTheSameCommits(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	waiting, err := p.remote.Waiting()
	testkit.Must(t, err)
	first, err := p.remote.Chain(p.base, waiting)
	testkit.Must(t, err)
	second, err := p.remote.Chain(p.base, waiting)
	testkit.Must(t, err)
	testkit.Same(t, "commits", first.Commits, second.Commits)
}

func TestAChangeAlreadyOnMainBounces(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	p.submit("same", files{"sample/b": "x\n"}, change{priority: "2"})
	p.drain(1)
	events := p.ledger()
	testkit.Same(t, "last", events[len(events)-1].ID, "same")
	p.contains("reason", events[len(events)-1].Reason, "changes nothing")
}

func TestLosingARaceChangesNothing(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	base := p.main()
	waiting, err := p.remote.Waiting()
	testkit.Must(t, err)
	chain, err := p.remote.Chain(base, waiting)
	testkit.Must(t, err)
	rival := p.byHand(p.base)
	ok, err := p.remote.Commit(base, chain.Commits[0], waiting, nil, []queue.Event{{Event: "landed", ID: "one"}})
	testkit.Must(t, err)
	testkit.Same(t, "landed", ok, false)
	testkit.Same(t, "main", p.main(), rival)
	testkit.Same(t, "ledger", len(p.ledger()), 0)
	testkit.Same(t, "still waiting", p.waiting()["one"].ID, "one")
	p.drain(3)
	testkit.Same(t, "strays", p.strays(), []string(nil))
}

func TestTheAuditSeesAPushAroundTheQueue(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	p.drain(3)
	stray := p.byHand(p.main())
	testkit.Same(t, "strays", p.strays(), []string{stray[:12] + " was pushed around the queue"})
}

func TestAResubmissionSurvivesTheBounceOfTheOldOne(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	p.main()
	old := p.waiting()["one"]
	newer := p.submit("one", files{"sample/b": "better\n"}, change{})
	ok, err := p.remote.Commit(p.base, p.base, nil, []queue.Bounce{{Submission: old, Reason: "late"}}, nil)
	testkit.Must(t, err)
	testkit.Same(t, "bounced", ok, false)
	testkit.Same(t, "waiting", p.waiting()["one"].SHA, newer)
}

func TestARemoteThatRefusesIsAnError(t *testing.T) {
	p := setup(t)
	p.submit("one", files{"sample/b": "x\n"}, change{})
	testkit.Git(t, p.bare, "config", "receive.denyDeletes", "true")
	if _, err := queue.New(p.remote, green{}, nil, 3, 1).Drain(20); err == nil {
		t.Error("a refused push went unnoticed")
	}
	testkit.Same(t, "main", p.main(), p.base)
}
