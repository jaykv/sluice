// Package audit reports what the gate cannot see one commit at a time. It runs on a schedule.
package audit

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/eval"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/mutate"
	"github.com/jaykv/sluice/internal/queue"
	"github.com/jaykv/sluice/internal/skill"
)

// History lists commits that did not come through the queue. The first landing marks where it
// began.
func History(repo git.Repo, main string, ledger []queue.Event) ([]string, error) {
	began := ""
	known := map[string]bool{}
	for _, event := range ledger {
		if event.Event == "landed" {
			known[event.Submission] = true
			if began == "" {
				began = event.Base
			}
		}
	}
	if began == "" {
		return nil, nil
	}
	lines, err := repo.Lines("rev-list", "--parents", began+".."+main)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, line := range lines {
		commits := strings.Fields(line)
		if len(commits) != 2 {
			found = append(found, commits[0][:12]+" is a merge commit")
			continue
		}
		trailers, err := repo.Trailers(commits[0])
		if err != nil {
			return nil, err
		}
		if !known[trailers["Sluice-Submission"]] {
			found = append(found, commits[0][:12]+" was pushed around the queue")
		}
	}
	return found, nil
}

// SkillDebt lists skills that nobody has shown to help, and evals that are not yet yours.
func SkillDebt(root string) ([]string, error) {
	skills, err := skill.Load(root)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, s := range skills {
		cases, err := eval.LoadCases(root, s.Name)
		if err != nil {
			return nil, err
		}
		receipt, err := eval.ReadReceipt(root, s.Name)
		if err != nil {
			return nil, err
		}
		if receipt == nil || receipt.After != s.SHA() || receipt.Decision != eval.Ship {
			found = append(found, s.Name+": never shown to help")
		}
		if !slices.ContainsFunc(cases, func(c eval.Case) bool { return c.Split == eval.HeldOut }) {
			found = append(found, s.Name+": no held-out cases")
		}
		examples := 0
		for _, c := range cases {
			if c.Example {
				examples++
			}
		}
		if examples > 0 {
			found = append(found, fmt.Sprintf("%s: %d of %d cases are template examples", s.Name, examples, len(cases)))
		}
	}
	return found, nil
}

// Excused is every line marked as having only equivalent mutants. Read them now and then.
func Excused(config *config.Config) ([]string, error) {
	var found []string
	for _, target := range config.Mutation.Targets {
		source, err := os.ReadFile(filepath.Join(config.Root, target.Path))
		if err != nil {
			return nil, err
		}
		excused := mutate.Excused(string(source))
		for _, line := range slices.Sorted(maps.Keys(excused)) {
			found = append(found, fmt.Sprintf("%s:%d %s", target.Path, line, excused[line]))
		}
	}
	return found, nil
}
