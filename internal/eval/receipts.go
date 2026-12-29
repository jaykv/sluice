package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/jaykv/sluice/internal/skill"
)

// Receipt is what the gate asks for before a changed skill may land.
type Receipt struct {
	Skill    string            `json:"skill"`
	Before   string            `json:"before,omitempty"` // "" means there was no skill before
	After    string            `json:"after"`
	Decision string            `json:"decision"`
	Why      string            `json:"why"`
	Tally    Tally             `json:"tally"`
	Models   map[string]string `json:"models,omitempty"`
	Seed     uint64            `json:"seed"`
}

func writeJSON(root, name string, value any) error {
	text, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, ReceiptFolder), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, ReceiptFolder, name+".json"), append(text, '\n'), 0o644)
}

// readJSON leaves value alone if there is no such file.
func readJSON(root, name string, value any) error {
	text, err := os.ReadFile(filepath.Join(root, ReceiptFolder, name+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(text, value); err != nil {
		return fmt.Errorf("%s/%s.json: %w", ReceiptFolder, name, err)
	}
	return nil
}

func (r Receipt) Write(root string) error { return writeJSON(root, r.Skill, r) }

// ReadReceipt gives nil if the skill has none.
func ReadReceipt(root, name string) (*Receipt, error) {
	var receipt *Receipt
	err := readJSON(root, name, &receipt)
	return receipt, err
}

// ReceiptProblem says why this skill may not land, or "". A brand new skill may arrive marked
// untested.
func ReceiptProblem(before *skill.Skill, now skill.Skill, receipt *Receipt) string {
	was := ""
	if before != nil {
		was = before.SHA()
	}
	switch {
	case was == now.SHA():
		return ""
	case receipt == nil || receipt.After != now.SHA():
		return now.Name + ": changed without an eval of this exact text (`sluice eval skill`)"
	case before == nil && receipt.Decision == Untested:
		return ""
	case receipt.Before != was:
		return now.Name + ": was evaluated against another version than the one on main"
	case receipt.Decision != Ship:
		return fmt.Sprintf("%s: the eval said %s: %s", now.Name, receipt.Decision, receipt.Why)
	}
	return ""
}

// LowerBound is a Wilson bound: with 95% confidence they agree with you at least this often.
func LowerBound(agreed, asked int) float64 {
	if asked == 0 {
		return 0
	}
	const z = 1.645
	n := float64(asked)
	rate := float64(agreed) / n
	spread := z * math.Sqrt(rate*(1-rate)/n+z*z/(4*n*n))
	return (rate + z*z/(2*n) - spread) / (1 + z*z/n)
}

// Measured is how often agents picked what you picked in one area, and the skill texts they held.
type Measured struct {
	Agreed int               `json:"agreed"`
	Asked  int               `json:"asked"`
	Skills map[string]string `json:"skills"`
}

const autonomyFile = "autonomy"

// MeasureAutonomy has agents holding the skills decide your held-out cases.
func MeasureAutonomy(root string, held []skill.Skill, ask Ask, seed uint64) (map[string]Measured, error) {
	cases, err := LoadCases(root, "")
	if err != nil {
		return nil, err
	}
	roll, areas := dice(seed), map[string]Measured{}
	for _, c := range cases {
		if len(c.Options) == 0 || c.Split != HeldOut || c.Example {
			continue
		}
		area, seen := areas[c.Area]
		if !seen {
			area.Skills = map[string]string{}
		}
		var with *skill.Skill
		if at := slices.IndexFunc(held, func(s skill.Skill) bool { return s.Name == c.Skill }); at >= 0 {
			with = &held[at]
			area.Skills[c.Skill] = with.SHA()
		}
		order := roll.Perm(len(c.Options))
		area.Asked++
		if Chosen(ask(question(c, with, order)), order) == c.Answer {
			area.Agreed++
		}
		areas[c.Area] = area
	}
	return areas, writeJSON(root, autonomyFile, areas)
}

// Freedom says whether agents may settle one area alone, and why.
type Freedom struct {
	Area string
	Free bool
	Why  string
}

// Autonomy lists every area. Editing a skill resets what it had earned.
func Autonomy(root string, held []skill.Skill, floor float64) ([]Freedom, error) {
	measured := map[string]Measured{}
	if err := readJSON(root, autonomyFile, &measured); err != nil {
		return nil, err
	}
	cases, err := LoadCases(root, "")
	if err != nil {
		return nil, err
	}
	now := map[string]string{}
	for _, s := range held {
		now[s.Name] = s.SHA()
	}
	areas := map[string]bool{}
	for area := range measured {
		areas[area] = true
	}
	for _, c := range cases {
		if len(c.Options) > 0 {
			areas[c.Area] = true
		}
	}
	var result []Freedom
	for _, area := range slices.Sorted(maps.Keys(areas)) {
		entry, known := measured[area]
		changed := false
		for name, sha := range entry.Skills {
			changed = changed || now[name] != sha
		}
		switch bound := LowerBound(entry.Agreed, entry.Asked); {
		case !known:
			result = append(result, Freedom{area, false, "never measured on your own decisions"})
		case changed:
			result = append(result, Freedom{area, false, "the skill changed since it was measured"})
		default:
			result = append(result, Freedom{area, bound >= floor, fmt.Sprintf(
				"agreed on %d of %d, so at least %.0f%% (needs %.0f%%)",
				entry.Agreed, entry.Asked, bound*100, floor*100)})
		}
	}
	return result, nil
}
