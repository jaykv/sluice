// Package demo is the whole factory in a few seconds, with scripted agents, no network and no
// compiler: this program plays every part.
package demo

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/flow"
	"github.com/jaykv/sluice/internal/gate"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/remote"
)

//go:embed project
var files embed.FS

// Secret signs the demo's submissions. It protects nothing.
var Secret = []byte("a demo key that protects nothing, 32+ chars")

// Tasks go in together. One loses a builder to review, one is bounced by the gate, the rest land.
var Tasks = []flow.Task{
	{ID: "remaining", Title: "Tell callers what is left", Project: "feature", Priority: 1,
		Goal:     "Add Remaining(tat, now, interval, limit): how many requests are left right now.",
		DoneWhen: []string{"it equals the number that would be admitted"}},
	{ID: "rename-owed", Title: "Call a debt a debt", Project: "feature", Priority: 1,
		Goal: "Rename Owed to Debt.", DoneWhen: []string{"no behaviour changes"}},
	{ID: "explain-ticks", Title: "Say what a tick is", Project: "feature", Priority: 1,
		Goal: "Say what a tick is where the state is described.", DoneWhen: []string{"one sentence"}},
}

// Project sets up the demo project in dir, with a remote of its own. models replaces the names of
// the scripted agents: old, new, old, new.
func Project(dir string, models ...string) (*config.Config, error) {
	work, bare := filepath.Join(dir, "work"), filepath.Join(dir, "remote.git")
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	inside, err := fs.Sub(files, "project")
	if err != nil {
		return nil, err
	}
	if err := os.CopyFS(work, inside); err != nil {
		return nil, err
	}
	for i := 0; i < len(models); i += 2 {
		if err := edit(filepath.Join(work, "sluice.toml"), `"`+models[i]+`"`, `"`+models[i+1]+`"`); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(work, ".gitattributes"), []byte("* text=auto eol=lf\n"), 0o644); err != nil {
		return nil, err
	}
	repo := git.Repo{Root: work}
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"},
		{"init", "--quiet", "--bare", "-b", "main", bare},
		{"config", "user.name", "demo"},
		{"config", "user.email", "demo@sluice.invalid"},
		{"config", "commit.gpgsign", "false"},
		{"add", "--all"},
		{"commit", "--quiet", "-m", "start"},
		{"remote", "add", "origin", bare},
		{"push", "--quiet", "origin", "main"},
	} {
		if _, err := repo.Run(args...); err != nil {
			return nil, err
		}
	}
	return config.Load(work)
}

// Result is everything that happened.
type Result struct {
	Outcomes map[string]flow.Outcome
	Events   []queue.Event
	GateRuns int
	History  []string // commits of main with their parents, newest first
}

// Play runs the demo and tells the story as it goes.
func Play(say func(format string, args ...any)) (Result, error) {
	result := Result{Outcomes: map[string]flow.Outcome{}}
	err := git.Scratch(func(dir string) error {
		settings, err := Project(dir)
		if err != nil {
			return err
		}
		origin := remote.New(settings, Secret)
		for number, task := range Tasks {
			base, err := origin.Main()
			if err != nil {
				return err
			}
			factory, err := flow.New(settings, Secret, uint64(number))
			if err != nil {
				return err
			}
			outcome, err := factory.Run(task, base)
			if err != nil {
				return err
			}
			result.Outcomes[task.ID] = outcome
			say("%s: %s in round %d", task.Title, outcome.Status, len(outcome.Rounds))
			last := outcome.Rounds[len(outcome.Rounds)-1]
			say("  bugs claimed by reviewers: %d. Reproduced: %d", last.Claimed, len(last.Live))
			for role, problems := range last.Blocked {
				reason, _, _ := strings.Cut(problems[0], "\n")
				say("  blocked %s: %s", role, reason)
			}
		}
		line := queue.New(origin, gate.Local{Config: settings, Say: func(string) {}}, settings.Queue.Core,
			settings.Queue.MaxBatch, settings.Queue.GateRetries)
		if _, err := line.Drain(20); err != nil {
			return err
		}
		if result.Events, err = origin.Ledger(); err != nil {
			return err
		}
		result.GateRuns = line.GateRuns
		say("\nThe queue took %d gate runs:", line.GateRuns)
		for _, event := range result.Events {
			say("  %s %s", event.Event, event.ID)
		}
		main, err := origin.Main()
		if err != nil {
			return err
		}
		result.History, err = origin.Git.Lines("rev-list", "--parents", main)
		return err
	})
	return result, err
}
