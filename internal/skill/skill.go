// Package skill reads skill files: short, and holding only judgment. Their form is checked here.
package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Folder is where skills live in a project.
const Folder = ".agents/skills"

var (
	ruleStart  = regexp.MustCompile(`(?m)^- \*\*([A-Z]+\d+)\*\* `)
	ruleEnd    = regexp.MustCompile(`\n(?:- \*\*[A-Z]+\d+\*\* |\n|#)`)
	head       = regexp.MustCompile(`^---\nname: (\S+)\ndescription: .+\n---\n`)
	mechanical = regexp.MustCompile(`(?i)\b(always run|never commit|must be formatted|lint|line length|` +
		`naming convention|run the tests before)\b`)
)

// Skill is one SKILL.md.
type Skill struct {
	Name string
	Text string
}

// Rule is one line of judgment with an id, so that it can be tested and cut.
type Rule struct {
	ID   string
	Text string
}

func (s Skill) SHA() string {
	sum := sha256.Sum256([]byte(s.Text))
	return hex.EncodeToString(sum[:])
}

// Rules runs from each `- **D1** ` to the next rule, blank line or heading.
func (s Skill) Rules() []Rule {
	var rules []Rule
	for _, at := range ruleStart.FindAllStringSubmatchIndex(s.Text, -1) {
		text := strings.TrimRight(s.Text[at[0]:], "\n")
		if end := ruleEnd.FindStringIndex(s.Text[at[0]:]); end != nil {
			text = s.Text[at[0] : at[0]+end[0]]
		}
		rules = append(rules, Rule{s.Text[at[2]:at[3]], text})
	}
	return rules
}

// Without is the skill with one rule cut.
func (s Skill) Without(rule Rule) Skill {
	return Skill{s.Name, strings.Replace(s.Text, rule.Text+"\n", "", 1)}
}

// Problems lists what is wrong with a skill's form.
func (s Skill) Problems(maxWords int) []string {
	var found []string
	if front := head.FindStringSubmatch(s.Text); front == nil {
		found = append(found, "needs front matter with a name and a one-line description")
	} else if front[1] != s.Name {
		found = append(found, fmt.Sprintf("is named %s but lives in %s/", front[1], s.Name))
	}
	if words := len(strings.Fields(s.Text)); words > maxWords {
		found = append(found, fmt.Sprintf("is %d words, over the limit of %d", words, maxWords))
	}
	seen := map[string]bool{}
	twice := false
	for _, rule := range s.Rules() {
		twice = twice || seen[rule.ID]
		seen[rule.ID] = true
	}
	if len(seen) == 0 {
		found = append(found, "has no rules with ids, so nothing in it can be tested")
	}
	if twice {
		found = append(found, "uses a rule id twice")
	}
	for line := range strings.Lines(s.Text) {
		if mechanical.MatchString(line) {
			found = append(found, "asks for something a check could enforce: "+strings.TrimSpace(line))
		}
	}
	return found
}

// Read loads one skill of a project.
func Read(root, name string) (Skill, error) {
	text, err := os.ReadFile(filepath.Join(root, Folder, name, "SKILL.md"))
	return Skill{name, strings.ReplaceAll(string(text), "\r\n", "\n")}, err
}

// Load loads every skill of a project, by name.
func Load(root string) ([]Skill, error) {
	paths, err := filepath.Glob(filepath.Join(root, Folder, "*", "SKILL.md"))
	if err != nil {
		return nil, err
	}
	var skills []Skill
	for _, path := range paths {
		one, err := Read(root, filepath.Base(filepath.Dir(path)))
		if err != nil {
			return nil, err
		}
		skills = append(skills, one)
	}
	return skills, nil
}
