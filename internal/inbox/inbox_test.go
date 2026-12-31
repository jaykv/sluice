package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/testkit"
)

func TestResolveWritesEvalCaseAndRemovesPending(t *testing.T) {
	dir := t.TempDir()
	testkit.Must(t, os.MkdirAll(filepath.Join(dir, "decisions"), 0o755))
	raw := `title = "Change project memory"
summary = "2 prototypes built, one is faster"
skill = "design-principles"
area = "memory"
situation = "Two memory layouts were benchmarked."
options = ["Flat append-only log", "Indexed SQLite cache"]
recommended = 1
`
	testkit.Must(t, os.WriteFile(filepath.Join(dir, "decisions", "project-memory.toml"), []byte(raw), 0o644))

	list, err := LoadDecisions(dir)
	testkit.Must(t, err)
	testkit.Same(t, "pending count", len(list), 1)
	testkit.Same(t, "id", list[0].ID, "project-memory")

	rel, err := Resolve(dir, "project-memory", 1, "simpler and faster")
	testkit.Must(t, err)
	testkit.Same(t, "case path", rel, "evals/cases/design-principles/project-memory.toml")

	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	testkit.Must(t, err)
	if !strings.Contains(string(data), "answer = 1") || !strings.Contains(string(data), "simpler and faster") {
		t.Fatalf("unexpected case:\n%s", data)
	}
	after, err := LoadDecisions(dir)
	testkit.Must(t, err)
	testkit.Same(t, "pending after resolve", len(after), 0)
}

func TestSaveAndPromoteIdea(t *testing.T) {
	dir := t.TempDir()
	saved, err := SaveIdea(dir, Idea{
		Title:    "Make startup open faster",
		Source:   "link from X",
		Project:  "performance",
		Stage:    "ready",
		Notes:    "Cold start under 2s",
		DoneWhen: []string{"opens in under 2 seconds on a cold start"},
	})
	testkit.Must(t, err)
	testkit.Same(t, "slug", saved.ID, "make-startup-open-faster")

	ideas, err := LoadIdeas(dir)
	testkit.Must(t, err)
	testkit.Same(t, "ideas", len(ideas), 1)

	taskPath, err := PromoteIdea(dir, saved.ID)
	testkit.Must(t, err)
	testkit.Same(t, "task path", taskPath, "tasks/make-startup-open-faster.toml")

	after, err := LoadIdeas(dir)
	testkit.Must(t, err)
	testkit.Same(t, "ideas after promote", len(after), 0)
}
