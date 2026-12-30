package audit_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/audit"
	"github.com/jaykv/sluice/internal/flow"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/testkit"
)

func TestFactoryStatsReportsFlakesRepeatBouncesAndRuns(t *testing.T) {
	dir := t.TempDir()
	runsDir := filepath.Join(dir, ".sluice", "runs")
	testkit.Must(t, os.MkdirAll(runsDir, 0o755))

	outcome := flow.Outcome{
		Task:   "t1",
		Status: flow.Submitted,
		Rounds: []flow.Round{{
			Claimed:     4,
			Live:        []string{"bug-a", "bug-b"},
			BaseFailing: []string{"bug-b"},
			Stats:       map[string]flow.CallStats{"builder_a": {Code: 0, DurationMs: 2500}},
		}},
	}
	raw, err := json.Marshal(outcome)
	testkit.Must(t, err)
	testkit.Must(t, os.WriteFile(filepath.Join(runsDir, "t1.json"), raw, 0o644))

	ledger := []queue.Event{
		{Event: "flaky", Submission: "sha1"},
		{Event: "bounced", ID: "stuck"},
		{Event: "bounced", ID: "stuck"},
		{Event: "landed", ID: "ok"},
	}
	got, err := audit.FactoryStats(dir, ledger)
	testkit.Must(t, err)
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"gate flaked 1 time(s)",
		"task stuck bounced 2 times",
		"runs: 1 submitted, 0 escalated (2s total agent time)",
		"review repros: 2 of 4 reproduced (50%), 1 also failed on base",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("%q not in:\n%s", want, joined)
		}
	}
}
