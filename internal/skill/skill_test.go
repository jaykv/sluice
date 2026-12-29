package skill

import (
	"slices"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/testkit"
)

func TestReadsSkillsAsRecorded(t *testing.T) {
	for _, row := range testkit.Recorded[struct {
		Name, Text, SHA string
		Rules, Without  map[string]string
		Problems        []string
	}](t, "skills") {
		s := Skill{row.Name, row.Text}
		testkit.Same(t, row.Name+" sha", s.SHA(), row.SHA)
		problems := s.Problems(450)
		if problems == nil {
			problems = []string{}
		}
		testkit.Same(t, row.Name+" problems", problems, row.Problems)
		rules, without := map[string]string{}, map[string]string{}
		for _, rule := range s.Rules() {
			rules[rule.ID] = rule.Text
			without[rule.ID] = s.Without(rule).SHA()
		}
		testkit.Same(t, row.Name+" rules", rules, row.Rules)
		if !slices.Contains(row.Problems, "uses a rule id twice") {
			testkit.Same(t, row.Name+" without", without, row.Without)
		}
	}
}

func TestOurSkills(t *testing.T) {
	skills, err := Load(testkit.Root())
	testkit.Must(t, err)
	var names []string
	for _, s := range skills {
		names = append(names, s.Name)
		if found := s.Problems(testkit.Config(t).Evals.MaxSkillWords); len(found) > 0 {
			t.Errorf("%s %s", s.Name, strings.Join(found, ", "))
		}
	}
	for _, core := range []string{"design-principles", "project-goals", "empirical-research"} {
		if !slices.Contains(names, core) {
			t.Errorf("%s is missing", core)
		}
	}
}
