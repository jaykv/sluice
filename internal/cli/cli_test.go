package cli

// The commands as a person runs them, on projects of their own.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jaykv/sluice/internal/demo"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
	"github.com/jaykv/sluice/internal/testkit"
)

func app() App { return App{Version: "v9.9.9", Assets: os.DirFS(testkit.Root())} }

func TestMain(m *testing.M) {
	testkit.Main(m, func(args []string) int { return Main(app(), args) })
}

type shell struct {
	*testing.T
	dir string
	env []string
}

// sluice runs one command and checks its exit code.
func (s shell) sluice(code int, args ...string) string {
	s.Helper()
	got := proc.Run(append([]string{proc.Self()}, args...), s.dir, append(os.Environ(), s.env...), time.Minute, "")
	if got.Code != code {
		s.Fatalf("sluice %s: exit %d, want %d\n%s", strings.Join(args, " "), got.Code, code, got.Out)
	}
	return got.Out
}

func (s shell) says(out string, wants ...string) {
	s.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			s.Errorf("%q is not in:\n%s", want, out)
		}
	}
}

func TestHelpAndMistakes(t *testing.T) {
	s := shell{t, t.TempDir(), nil}
	s.says(s.sluice(0), "Usage: sluice <command>", "queue", "eval skill")
	s.says(s.sluice(0, "version"), "v9.9.9")
	s.says(s.sluice(0, "--version"), "v9.9.9")
	s.says(s.sluice(2, "qeue"), `no command "qeue"`)
	s.says(s.sluice(2, "queue", "--wtach"), "wtach", "Usage: sluice queue")
	s.says(s.sluice(2, "charter"), "Usage: sluice charter <project>")
	s.says(s.sluice(2, "tasks"), "no sluice.toml here or above")
	if len(strings.TrimSpace(s.sluice(0, "keygen"))) != 64 {
		t.Error("a key should be 64 characters")
	}
}

func initialised(t *testing.T) (shell, git.Repo) {
	t.Helper()
	repo := testkit.Repo(t, map[string]string{"README.md": "mine\n", "AGENTS.md": "mine\n"})
	s := shell{t, repo.Root, nil}
	s.says(s.sluice(0, "init"), "kept  AGENTS.md", "kept 1")
	testkit.Save(t, repo, nil)
	bare := filepath.Join(filepath.Dir(repo.Root), "remote.git")
	testkit.Git(t, repo, "init", "--quiet", "--bare", "-b", "main", bare)
	testkit.Git(t, repo, "remote", "add", "origin", bare)
	testkit.Git(t, repo, "push", "--quiet", "origin", "main")
	return s, repo
}

func TestInitGivesAProjectThatWorks(t *testing.T) {
	t.Parallel()
	s, repo := initialised(t)
	mine, err := os.ReadFile(filepath.Join(repo.Root, "AGENTS.md"))
	testkit.Must(t, err)
	testkit.Same(t, "what was there", string(mine), "mine\n")
	s.says(s.sluice(0, "init"), "wrote 0 files")
	s.says(s.sluice(1, "check"), "FAIL tests", "PASS skills: ok, work 6") // red until they name their tests
	s.says(s.sluice(0, "check", "skills"), "PASS skills")
	s.says(s.sluice(2, "check", "sklils"), "no check called")
	s.says(s.sluice(0, "tasks"), "first-task  [coordinator]  open")
	s.says(s.sluice(0, "charter", "feature"), "# Feature engine")
	s.says(s.sluice(2, "charter", "marketing"), "no project")
	s.says(s.sluice(0, "audit", "--quick"), "landed nothing yet")
	s.says(s.sluice(0, "audit"), "never shown to help")
	if _, err := os.Stat(filepath.Join(repo.Root, ".github")); !os.IsNotExist(err) {
		t.Errorf("init wrote workflows nobody asked for: %v", err)
	}
	head := testkit.Git(t, repo, "rev-parse", "HEAD")
	s.sluice(0, "check", "--sha", head, "skills")
	s.says(s.sluice(2, "check", "skills", "--sha", strings.Repeat("0", 40)), "but HEAD is")
	s.says(s.sluice(0, "init", "--github-actions"), "wrote 3 files")
	gate, err := os.ReadFile(filepath.Join(repo.Root, ".github/workflows/gate.yml"))
	testkit.Must(t, err)
	s.says(string(gate), "SLUICE_VERSION: v9.9.9")
	testkit.Must(t, filepath.WalkDir(repo.Root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && !strings.Contains(path, ".git"+string(filepath.Separator)) {
			text, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(text), "VERSION_HERE") {
				t.Errorf("%s still has a gap to fill", path)
			}
		}
		return err
	}))
}

func TestSkillsAndDecisions(t *testing.T) {
	t.Parallel()
	s, repo := initialised(t)
	decide := []string{"decision", "shared-cache", "--skill", "design-principles", "--area", "storage",
		"--situation", "Two services \"need\"\nthe same cache.", "--chose", "One owner", "--over", "Both write",
		"--over", "A cache each"}
	s.says(s.sluice(2, decide...), "--because is needed")
	decide = append(decide, "--because", "no lost updates")
	s.says(s.sluice(0, decide...), "kept as evals/cases/design-principles/shared-cache.toml (open)")
	s.sluice(2, decide...) // never replaces one
	decide[1] = "second"
	s.says(s.sluice(0, decide...), "(held-out)")
	s.says(s.sluice(0, "autonomy"), "ask me  storage: never measured on your own decisions")

	path := filepath.Join(repo.Root, ".agents/skills/design-principles/SKILL.md")
	text, err := os.ReadFile(path)
	testkit.Must(t, err)
	testkit.Must(t, os.WriteFile(path, []byte(strings.Replace(string(text), "one owner", "exactly one owner", 1)), 0o644))
	s.says(s.sluice(1, "lint-skills"), "design-principles: changed without an eval of this exact text")

	// An agent that always answers the same shows no lift, so the edit is dropped.
	settings := filepath.Join(repo.Root, "sluice.toml")
	config, err := os.ReadFile(settings)
	testkit.Must(t, err)
	parrot := strings.ReplaceAll(string(config), `cmd = ["claude", "-p", "--model", "{model}", "--tools", ""]`,
		`cmd = ["{sluice}", "demo-agent", "mute"]`)
	testkit.Must(t, os.WriteFile(settings, []byte(parrot), 0o644))
	s.says(s.sluice(1, "eval", "skill", "design-principles", "--repeats", "1"), "drop: 6 replies could not be graded")
	s.says(s.sluice(1, "lint-skills"), "the eval said drop")
	s.says(s.sluice(0, "eval", "ablate", "--repeats", "1", "create-skill"), "S1: not enough trials")
	s.says(s.sluice(0, "autonomy", "--measure"), "ask me  storage: agreed on 0 of 1")
}

// A task from its file to main: built, reviewed, signed, gated and landed, one command at a time.
func TestRunAndQueue(t *testing.T) {
	t.Parallel()
	settings, err := demo.Project(testkit.Space(t))
	testkit.Must(t, err)
	repo := git.Repo{Root: settings.Root}
	task := demo.Tasks[0]
	testkit.Save(t, repo, map[string]string{"tasks/remaining.toml": "title = \"" + task.Title +
		"\"\nproject = \"feature\"\ngoal = \"" + task.Goal + "\"\ndone_when = [\"it works\"]\n", ".gitignore": ".sluice/\n"})
	testkit.Git(t, repo, "push", "--quiet", "origin", "main")

	s := shell{t, repo.Root, []string{"SLUICE_ATTEST_KEY="}}
	s.says(s.sluice(2, "run", "tasks/remaining.toml"), "SLUICE_ATTEST_KEY is not set")
	s.env = []string{"SLUICE_ATTEST_KEY=" + strings.Repeat("k", 40)}
	s.says(s.sluice(0, "run", "tasks/remaining.toml", "--seed", "5"), "submitted after 1 round(s)", "record: .sluice/runs/remaining-")
	s.says(s.sluice(0, "tasks"), "waiting to land")

	forger := shell{t, repo.Root, []string{"SLUICE_ATTEST_KEY=" + strings.Repeat("z", 40)}}
	s.says(forger.sluice(0, "queue", "--gate", "local"), `"event":"bounced"`, "no valid review attestation")
	s.says(s.sluice(0, "tasks"), "bounced (has no valid review attestation)")

	s.sluice(0, "run", "tasks/remaining.toml")
	s.says(s.sluice(0, "queue", "--gate", "local"), `"event":"landed"`, "queue empty after 1 gate runs")
	s.says(s.sluice(0, "tasks", "--all"), "landed")
	if out := s.sluice(0, "tasks"); strings.Contains(out, "remaining") {
		t.Errorf("a landed task is still listed:\n%s", out)
	}
	s.says(s.sluice(0, "audit", "--quick"), "came through the queue")
	testkit.Git(t, repo, "pull", "--quiet", "origin", "main")
	s.says(s.sluice(0, "prove"), "proved 1 claims")
	s.says(s.sluice(0, "examples", "limiter.go", "examples.txt"), "checked 8 examples")
}

func TestInitPresets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		preset string
		wants  []string
	}{
		{"mixed", []string{`model = "grok-build"`, `"codex"`, `"gemini"`}},
		{"grok", []string{`model = "grok-4-heavy"`, `"grok", "--headless"`}},
	} {
		dir := t.TempDir()
		s := shell{t, dir, nil}
		s.sluice(0, "init", "--preset", tc.preset)
		raw, err := os.ReadFile(filepath.Join(dir, "sluice.toml"))
		testkit.Must(t, err)
		s.says(string(raw), tc.wants...)
	}
	s := shell{t, t.TempDir(), nil}
	s.says(s.sluice(2, "init", "--preset", "nope"), `unknown preset "nope"`)
}
