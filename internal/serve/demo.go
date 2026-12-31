package serve

import (
	"time"

	"github.com/jaykv/sluice/internal/flow"
	"github.com/jaykv/sluice/internal/inbox"
	"github.com/jaykv/sluice/internal/queue"
)

func demoSnapshot() State {
	now := time.Now().UTC().Format(time.RFC3339)
	return State{
		Demo:      true,
		Repo:      "sluice (demo)",
		Branch:    "main",
		Head:      "5d8521d",
		UpdatedAt: now,
		Summary: Summary{
			Landed:           42,
			Bounced:          5,
			Flaky:            1,
			Reverts:          0,
			PendingDecisions: 2,
			OpenIdeas:        3,
			ActiveTasks:      3,
			ReproHitRate:     67,
			TotalAgentSec:    184,
			GateSummary:      "6 checks (parallel tiered · 14s)",
		},
		Projects: []ProjectInfo{
			{Name: "coordinator", Charter: "projects/coordinator.md", MayTouch: []string{"tasks/*", "docs/*", ".agents/*", "evals/*"}},
			{Name: "feature", Charter: "projects/feature-engine.md", MayTouch: []string{"*"}},
			{Name: "performance", Charter: "projects/performance-engine.md", MayTouch: []string{"sample/*", "internal/*", "proofs/*"}},
		},
		Decisions: []inbox.Decision{
			{
				ID:          "project-memory-layout",
				Title:       "Change the design of project memory",
				Summary:     "2 prototypes built, one is 3.2x faster on cold start",
				Skill:       "design-principles",
				Area:        "storage",
				Bot:         "Researcher",
				Situation:   "Agents need shared project memory across sessions. Prototype A uses a flat append-only git-tracked JSONL ledger; Prototype B uses a local SQLite index rebuilt on boot.",
				Options:     []string{"Flat append-only JSONL in git (zero deps, 3.2x faster cold start)", "Local SQLite index with background sync (richer queries, extra state)"},
				Recommended: 1,
				Evidence:    "Prototype A: 11ms cold read, 0 merge conflicts across 500 simulated runs. Prototype B: 36ms cold read, required lock recovery after crash.",
				CreatedAt:   now,
			},
			{
				ID:          "prune-stale-skill-rules",
				Title:       "Delete 4 rules that change nothing",
				Summary:     "Same results with and without them across 24 blinded trials",
				Skill:       "design-principles",
				Area:        "skill-hygiene",
				Bot:         "Research",
				Situation:   "`sluice eval ablate design-principles --repeats 5` found 4 rules whose removal produced 0 losses across 24 held-out trials.",
				Options:     []string{"Delete all 4 passenger rules and spend the word budget on real edge cases", "Keep them as documentation for new human contributors"},
				Recommended: 1,
				Evidence:    "Ablation p=0.50 (12 ties, 0 wins, 0 losses). Removing them cuts skill size by 78 words.",
				CreatedAt:   now,
			},
		},
		Ideas: []inbox.Idea{
			{
				ID:        "cold-start-under-2s",
				Title:     "Make startup open in under 2 seconds",
				Source:    "“this page is slow”",
				Project:   "performance",
				Stage:     "ready",
				Notes:     "Prototype A lazy-loads ledger history and cuts cold start from 4.1s to 1.2s.",
				DoneWhen:  []string{"opens in under 2 seconds on a cold start", "slower? the benchmark gate fails"},
				CreatedAt: now,
			},
			{
				ID:        "base-commit-gate-pinning",
				Title:     "Pin gate policy to base commit",
				Source:    "a link from X",
				Project:   "feature",
				Stage:     "formalize",
				Notes:     "Ensure a candidate diff cannot lower min_work or delete a check in sluice.toml.",
				DoneWhen:  []string{"lowering min_work fails gate", "removing a check fails gate"},
				CreatedAt: now,
			},
			{
				ID:        "cross-vendor-cost-report",
				Title:     "Compare cost-per-landed-task across Claude, Grok, Codex",
				Source:    "an open issue",
				Project:   "coordinator",
				Stage:     "research",
				Notes:     "Aggregate CallStats duration and output bytes by model from .sluice/runs/.",
				CreatedAt: now,
			},
		},
		Tasks: []TaskView{
			{ID: "remaining", Title: "Tell callers what is left", Project: "feature", Goal: "Add Remaining(tat, now, interval, limit) so callers know remaining quota.", DoneWhen: []string{"equals the number that would be admitted", "proof passes for every int64"}, Priority: 1, Status: "waiting"},
			{ID: "less-work", Title: "Cut limiter allocations by 20%", Project: "performance", Goal: "Avoid per-call map allocation on hot path.", DoneWhen: []string{"allocs drop >= 20%", "all proofs and simulations hold"}, Priority: 1, Status: "open"},
			{ID: "rename-owed", Title: "Call a debt a debt", Project: "feature", Goal: "Rename Owed to Debt without changing behaviour.", DoneWhen: []string{"no behaviour changes", "all callers updated"}, Priority: 2, Status: "bounced", Reason: "gate red at a+b+c (conflicts with remaining)"},
		},
		Runs: []flow.Outcome{
			{
				Task:   "remaining",
				Base:   "5d8521d",
				Seed:   42,
				Status: flow.Submitted,
				Commit: "9a7c2e1",
				Rounds: []flow.Round{
					{
						Candidates:  map[string]string{"builder_a": "7f11aa2", "builder_b": "8b30cc9"},
						Claimed:     6,
						Live:        []string{"Remaining promises more than is admitted at burst boundary"},
						BaseFailing: []string{"Remaining promises more than is admitted at burst boundary"},
						Blocked:     map[string][]string{"builder_b": {"Remaining promises more than is admitted at burst boundary"}},
						Stats: map[string]flow.CallStats{
							"builder_a":  {Code: 0, DurationMs: 28400, OutBytes: 4120},
							"builder_b":  {Code: 0, DurationMs: 31200, OutBytes: 5380},
							"reviewer_1": {Code: 0, DurationMs: 14900, OutBytes: 2150},
							"reviewer_2": {Code: 0, DurationMs: 11800, OutBytes: 1890},
						},
						Winner: "builder_a",
					},
				},
			},
		},
		Ledger: []queue.Event{
			{Event: "landed", ID: "explain-ticks", Submission: "c102ab9", Base: "d89fd0e", Main: "4a11e20", At: now},
			{Event: "landed", ID: "remaining", Submission: "9a7c2e1", Base: "4a11e20", Main: "5d8521d", At: now},
			{Event: "flaky", ID: "", Submission: "5d8521d", Base: "4a11e20", Reason: "red turned green on retry", At: now},
			{Event: "bounced", ID: "rename-owed", Submission: "f4421b0", Base: "5d8521d", Reason: "gate red at 99c01e2", At: now},
		},
		Walls: []WallView{
			{Name: "vet", MinWork: 15, Work: 25, Status: "pass", Note: "ok", Quick: true},
			{Name: "tests", MinWork: 100, Work: 133, Status: "pass", Note: "ok", Quick: true},
			{Name: "proofs", MinWork: 9, Work: 9, Status: "pass", Note: "ok", Quick: true},
			{Name: "mutation", MinWork: 8, Work: 17, Status: "pass", Note: "ok", Quick: false},
			{Name: "bench", MinWork: 2, Work: 4, Status: "pass", Note: "ok", Quick: false},
			{Name: "skills", MinWork: 3, Work: 6, Status: "pass", Note: "ok", Quick: false},
		},
		Skills: []SkillView{
			{
				Name: "design-principles", Words: 245, MaxWords: 450, Status: "ship", RuleCount: 10, CaseCount: 14,
				Text: "# Design principles\n\n- **D1** State has one owner.\n- **D2** When unknown, fail closed.\n- **D3** Failures are louder than successes.\n- **D4** Correct, then legible (to humans and agents), then fast.\n",
				Autonomy: []AutonomyArea{
					{Area: "storage", Agreed: 14, Total: 14, Bound: 84, Decide: true},
					{Area: "priority", Agreed: 6, Total: 7, Bound: 55, Decide: false},
				},
			},
			{
				Name: "project-goals", Words: 230, MaxWords: 450, Status: "ship", RuleCount: 11, CaseCount: 9,
				Text: "# Project goals\n\n- **G1** Never admit more than the limit.\n- **G2** main is always releasable.\n",
				Autonomy: []AutonomyArea{
					{Area: "triage", Agreed: 8, Total: 9, Bound: 62, Decide: false},
				},
			},
			{
				Name: "empirical-research", Words: 210, MaxWords: 450, Status: "ship", RuleCount: 12, CaseCount: 11,
				Text: "# Empirical research\n\n- **R1** Write the claim in one sentence that could turn out false.\n- **R4** Go to the source.\n",
				Autonomy: []AutonomyArea{
					{Area: "benchmarks", Agreed: 11, Total: 11, Bound: 80, Decide: true},
				},
			},
		},
	}
}
