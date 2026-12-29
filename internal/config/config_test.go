package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/testkit"
)

func TestEverySettingsFileWeShipIsValid(t *testing.T) {
	for _, name := range []string{"sluice.toml", "template/sluice.toml", "internal/demo/project/sluice.toml"} {
		text, err := os.ReadFile(filepath.Join(testkit.Root(), name))
		testkit.Must(t, err)
		settings, err := config.Parse(string(text), "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err := settings.Independent(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRefuses(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(testkit.Root(), "sluice.toml"))
	testkit.Must(t, err)
	ours := string(text)
	for _, c := range []struct{ what, old, new, says string }{
		{"a typo", "max_batch", "max_bacth", "max_bacth"},
		{"a missing key", "gate_retries = 1\n", "", "queue.gate_retries"},
		{"a missing table", ours[strings.Index(ours, "[evals]"):], "", "evals"},
		{"half a table", "sample = 12\n", "", "mutation.sample"},
		{"a gate with no systems", `required = ["linux", "macos", "windows"]`, "required = []", "would pass everything"},
		{"a check that may do nothing", "min_work = 9", "min_work = 0", "min_work"},
		{"a check that forgets its work", "min_work = 9\n", "", "min_work"},
		{"a check with no command", `run = ["{sluice}", "prove"]`, "run = []", "needs a name, run and work"},
		{"endless review", "max_rounds = 2", "max_rounds = 3", "max_rounds"},
		{"an empty batch", "max_batch = 3", "max_batch = 0", "max_batch"},
		{"an agent with no command", "[agents.judge]\nmodel = \"opus\"\ncmd = ", "[agents.judge]\nmodel = \"opus\"\ncmd = []\n#", "judge"},
	} {
		changed := strings.Replace(ours, c.old, c.new, 1)
		if changed == ours {
			t.Fatalf("%s: nothing to change", c.what)
		}
		if _, err := config.Parse(changed, ""); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: got %v, want something about %q", c.what, err, c.says)
		}
	}
}

func TestSomeTablesAreOptional(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(testkit.Root(), "sluice.toml"))
	testkit.Must(t, err)
	ours := string(text)
	without := ours[:strings.Index(ours, "[prove]")] + ours[strings.Index(ours, "[evals]"):]
	_, err = config.Parse(without, "")
	testkit.Must(t, err)
}

func TestNobodyReviewsTheirOwnModel(t *testing.T) {
	settings := testkit.Config(t)
	settings.Agents["reviewer_2"] = settings.Agents["builder_a"]
	if err := settings.Independent(); err == nil {
		t.Error("a builder's model may review")
	}
	delete(settings.Agents, "reviewer_2")
	if err := settings.Independent(); err == nil {
		t.Error("a role may stay empty")
	}
}

func TestFind(t *testing.T) {
	settings, err := config.Find(filepath.Join(testkit.Root(), "internal", "queue"))
	testkit.Must(t, err)
	testkit.Same(t, "root", filepath.Base(filepath.Join(settings.Root, "go.mod")), "go.mod")
	if _, err := config.Find(t.TempDir()); err == nil {
		t.Error("found settings where there are none")
	}
}
