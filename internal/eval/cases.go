// Package eval asks whether a skill edit makes agents better. Blinded, paired, and decided by a
// rule set up front.
//
// A case is one situation. Both versions of the skill face it with the same options in the same
// shuffled order. Where a person already decided, the answer is graded by code. Where quality is a
// matter of reading, a judge from another model compares the two answers without knowing which
// version wrote which.
//
// An edit that adds or changes text must win. An edit that only removes text must merely not lose:
// a rule with no lift is deleted.
package eval

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// CaseFolder and ReceiptFolder are where a project keeps its evals.
	CaseFolder    = "evals/cases"
	ReceiptFolder = "evals/receipts"
	// HeldOut cases are never shown to whoever edits the skill.
	HeldOut = "held-out"
	Open    = "open"
)

type Case struct {
	ID        string   `toml:"-"`
	Skill     string   `toml:"-"`
	Area      string   `toml:"area"`
	Situation string   `toml:"situation"`
	Split     string   `toml:"split"`
	Options   []string `toml:"options,omitempty"`
	Answer    int      `toml:"answer,omitempty"`  // 1-based, for a case a person already decided
	Rubric    string   `toml:"rubric,omitempty"`  // for a case a judge compares
	Reason    string   `toml:"reason,omitempty"`  // why the person decided so
	Example   bool     `toml:"example,omitempty"` // shipped with the template, not one of your decisions
}

func (c Case) sane() string {
	switch {
	case c.Area == "" || strings.TrimSpace(c.Situation) == "":
		return "needs an area and a situation"
	case (len(c.Options) > 0) == (c.Rubric != ""):
		return "give either options and an answer, or a rubric"
	case len(c.Options) > 0 && (c.Answer < 1 || c.Answer > len(c.Options)):
		return "answer must be the number of an option"
	case c.Split != Open && c.Split != HeldOut:
		return "split is open or held-out"
	}
	return ""
}

// LoadCases reads the cases of one skill, or of all of them if skill is "".
func LoadCases(root, skill string) ([]Case, error) {
	if skill == "" {
		skill = "*"
	}
	paths, err := filepath.Glob(filepath.Join(root, CaseFolder, skill, "*.toml"))
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, path := range paths {
		one := Case{ID: strings.TrimSuffix(filepath.Base(path), ".toml"), Skill: filepath.Base(filepath.Dir(path))}
		meta, err := toml.DecodeFile(path, &one)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if extra := meta.Undecoded(); len(extra) > 0 {
			return nil, fmt.Errorf("%s: unknown key %s", path, extra[0])
		}
		if problem := one.sane(); problem != "" {
			return nil, fmt.Errorf("%s: %s", path, problem)
		}
		cases = append(cases, one)
	}
	return cases, nil
}

// Keep writes a new case, and refuses to replace one.
func Keep(root string, one Case) (string, error) {
	if problem := one.sane(); problem != "" {
		return "", fmt.Errorf("%s", problem)
	}
	path := filepath.Join(root, CaseFolder, one.Skill, one.ID+".toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return filepath.ToSlash(filepath.Join(CaseFolder, one.Skill, one.ID+".toml")), toml.NewEncoder(file).Encode(one)
}
