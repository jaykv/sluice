package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/jaykv/sluice/internal/skill"
	"github.com/jaykv/sluice/internal/testkit"
)

const head = "---\nname: s\ndescription: d\n---\n"

var (
	old    = &skill.Skill{Name: "s", Text: head + "- **A1** Be brief.\n- **A2** Pick the red one.\n"}
	new_   = &skill.Skill{Name: "s", Text: head + "- **A1** Be brief.\n- **A2** Pick the blue one.\n"}
	cut    = &skill.Skill{Name: "s", Text: head + "- **A2** Pick the red one.\n"}
	colour = Case{ID: "c", Skill: "s", Area: "colour", Situation: "Which one?", Split: HeldOut,
		Options: []string{"the blue one", "the red one"}, Answer: 1}
	prose = Case{ID: "j", Skill: "s", Area: "prose", Situation: "Write it.", Split: Open, Rubric: "shorter is better"}
)

// obedient picks the colour its skill names, wherever the option landed. Without one, option 1.
func obedient(prompt string) string {
	for _, name := range []string{"blue", "red"} {
		if strings.Contains(prompt, "Pick the "+name+" one") {
			for line := range strings.Lines(prompt) {
				if number, ok := strings.CutSuffix(strings.TrimSpace(line), ". the "+name+" one"); ok {
					return "Thinking...\nANSWER: " + number
				}
			}
		}
	}
	return "ANSWER: 1"
}

func noJudge(t *testing.T) Ask {
	return func(string) string { t.Error("asked the judge"); return "" }
}

func TestABetterSkillWinsWhateverTheOrderOfOptions(t *testing.T) {
	settings := testkit.Config(t).Evals
	tally := Compare([]Case{colour}, old, new_, obedient, noJudge(t), 20, 1)
	testkit.Same(t, "tally", tally, Tally{Wins: 20})
	decision, _ := Decide(tally, false, settings)
	testkit.Same(t, "decision", decision, Ship)
	tally = Compare([]Case{colour}, new_, old, obedient, noJudge(t), 20, 1)
	testkit.Same(t, "the other way", tally, Tally{Losses: 20})
	tally = Compare([]Case{colour}, nil, new_, obedient, noJudge(t), 40, 1)
	if tally.Losses > 0 || tally.Wins < 10 || tally.Ties < 10 {
		t.Errorf("against no skill, option 1 should be right about half the time: %+v", tally)
	}
}

func TestUnreadableAnswersDoNotCount(t *testing.T) {
	tally := Compare([]Case{colour}, old, new_, func(string) string { return "no idea" }, noJudge(t), 20, 1)
	testkit.Same(t, "tally", tally, Tally{Invalid: 20})
	mute := func(string) string { return "both are fine" }
	testkit.Same(t, "a mute judge", Compare([]Case{prose}, old, new_, obedient, mute, 5, 1), Tally{Invalid: 5})
	wild := func(string) string { return `{"better": 3}` }
	testkit.Same(t, "a wild judge", Compare([]Case{prose}, old, new_, obedient, wild, 5, 1), Tally{Invalid: 5})
}

func TestTheJudgeIsBlindAndItsFavouritePositionCancelsOut(t *testing.T) {
	writer := func(prompt string) string {
		if strings.Contains(prompt, "blue") {
			return "short"
		}
		return "very long"
	}
	judge := func(prompt string) string {
		if strings.Contains(prompt, "Pick the") {
			t.Error("the skill leaked to the judge")
		}
		_, answers, _ := strings.Cut(prompt, "Answer 1:\n")
		if strings.HasPrefix(answers, "short") {
			return `I think {"better": 1}`
		}
		return `I think {"better": 2}`
	}
	testkit.Same(t, "a fair judge", Compare([]Case{prose}, old, new_, writer, judge, 30, 3), Tally{Wins: 30})
	biased := func(string) string { return `{"better": 1}` }
	tally := Compare([]Case{prose}, old, new_, writer, biased, 200, 3)
	if gap := tally.Wins - tally.Losses; gap < -50 || gap > 50 {
		t.Errorf("a judge that always says 1 swayed it: %+v", tally)
	}
	even := func(string) string { return `{"better": 0}` }
	testkit.Same(t, "a draw", Compare([]Case{prose}, old, new_, writer, even, 5, 3), Tally{Ties: 5})
}

func TestAblationFindsTheRuleThatDoesTheWork(t *testing.T) {
	c := colour
	c.Options = []string{"the red one", "the blue one"}
	results := Ablate(*old, []Case{c}, obedient, noJudge(t), 20, 1)
	testkit.Same(t, "A1 has no lift", results[0].Tally, Tally{Ties: 20})
	testkit.Same(t, "rule", results[1].Rule.ID, "A2")
	if results[1].Tally.Losses == 0 {
		t.Error("A2 was not missed")
	}
}

func TestDecidesAsRecorded(t *testing.T) {
	settings := testkit.Config(t).Evals
	for i, row := range testkit.Recorded[struct {
		Tally
		Removal       bool
		Decision, Why string
		P             float64
	}](t, "decide") {
		decision, why := Decide(row.Tally, row.Removal, settings)
		testkit.Same(t, fmt.Sprintf("case %d", i), decision+": "+why, row.Decision+": "+row.Why)
		if p := SignTest(row.Wins, row.Losses); math.Abs(p-row.P) > 1e-12 {
			t.Errorf("case %d: p = %v, want %v", i, p, row.P)
		}
	}
}

func TestBoundsAsRecorded(t *testing.T) {
	for _, row := range testkit.Recorded[struct {
		Agreed, Asked int
		Bound         float64
	}](t, "bound") {
		if got := LowerBound(row.Agreed, row.Asked); math.Abs(got-row.Bound) > 1e-12 {
			t.Errorf("%d of %d: %v, want %v", row.Agreed, row.Asked, got, row.Bound)
		}
	}
}

func TestReadsRepliesAsRecorded(t *testing.T) {
	for _, row := range testkit.Recorded[struct {
		Text string
		Last any
	}](t, "replies") {
		var got any
		if last, ok := LastJSON(row.Text); ok {
			testkit.Must(t, json.Unmarshal(last, &got))
		}
		testkit.Same(t, row.Text, got, row.Last)
	}
	for _, row := range testkit.Recorded[struct {
		Text   string
		Order  []int
		Chosen *int
	}](t, "chosen") {
		want := 0
		if row.Chosen != nil {
			want = *row.Chosen
		}
		testkit.Same(t, row.Text, Chosen(row.Text, row.Order), want)
	}
}

func TestTellsRemovalsAsRecorded(t *testing.T) {
	for i, row := range testkit.Recorded[struct {
		Before, After string
		Removal       bool
	}](t, "removes") {
		got := OnlyRemoves(&skill.Skill{Text: row.Before}, &skill.Skill{Text: row.After})
		testkit.Same(t, fmt.Sprintf("case %d", i), got, row.Removal)
	}
	testkit.Same(t, "from nothing", OnlyRemoves(nil, old), false)
	testkit.Same(t, "to nothing", OnlyRemoves(old, nil), true)
}

func TestAChangedSkillNeedsAReceiptForThisVeryText(t *testing.T) {
	good := Receipt{Skill: "s", Before: old.SHA(), After: new_.SHA(), Decision: Ship}
	testkit.Same(t, "unchanged", ReceiptProblem(old, *old, nil), "")
	testkit.Same(t, "evaluated", ReceiptProblem(old, *new_, &good), "")
	for what, change := range map[string]func(*Receipt){
		"another text":    func(r *Receipt) { r.After = "x" },
		"another base":    func(r *Receipt) { r.Before = "x" },
		"it lost":         func(r *Receipt) { r.Decision = Drop },
		"never evaluated": func(r *Receipt) { r.Decision = Untested },
	} {
		bad := good
		change(&bad)
		if ReceiptProblem(old, *new_, &bad) == "" {
			t.Errorf("%s: let through", what)
		}
	}
	if ReceiptProblem(old, *new_, nil) == "" || ReceiptProblem(nil, *new_, nil) == "" {
		t.Error("no receipt: let through")
	}
	fresh := Receipt{Skill: "s", After: new_.SHA(), Decision: Untested}
	testkit.Same(t, "a new skill", ReceiptProblem(nil, *new_, &fresh), "")
}

func TestReceiptsSurviveTheDisk(t *testing.T) {
	root := t.TempDir()
	none, err := ReadReceipt(root, "s")
	testkit.Must(t, err)
	testkit.Same(t, "none yet", none, (*Receipt)(nil))
	receipt := Receipt{Skill: "s", After: "a", Decision: Ship, Why: "w", Tally: Tally{Wins: 3}, Seed: 7}
	testkit.Must(t, receipt.Write(root))
	back, err := ReadReceipt(root, "s")
	testkit.Must(t, err)
	testkit.Same(t, "receipt", *back, receipt)
}

func TestAutonomyIsEarnedOnHeldOutDecisionsAndLostWhenTheSkillChanges(t *testing.T) {
	root := t.TempDir()
	keep := func(id string, change func(*Case)) {
		c := colour
		c.ID = id
		change(&c)
		_, err := Keep(root, c)
		testkit.Must(t, err)
	}
	keep("seen", func(c *Case) { c.Split, c.Answer = Open, 2 })
	keep("template", func(c *Case) { c.Example, c.Answer = true, 2 })
	for n := range 20 {
		keep(fmt.Sprintf("case-%d", n), func(*Case) {})
	}
	free := func(s *skill.Skill) Freedom {
		areas, err := Autonomy(root, []skill.Skill{*s}, 0.8)
		testkit.Must(t, err)
		testkit.Same(t, "areas", len(areas), 1)
		return areas[0]
	}
	testkit.Same(t, "never measured", free(new_).Free, false)
	measured, err := MeasureAutonomy(root, []skill.Skill{*new_}, obedient, 0)
	testkit.Must(t, err)
	testkit.Same(t, "agreed", [2]int{measured["colour"].Agreed, measured["colour"].Asked}, [2]int{20, 20})
	testkit.Same(t, "earned", free(new_), Freedom{"colour", true, "agreed on 20 of 20, so at least 88% (needs 80%)"})
	testkit.Same(t, "another text", free(old).Free, false)
	_, err = MeasureAutonomy(root, []skill.Skill{*old}, obedient, 0)
	testkit.Must(t, err)
	testkit.Same(t, "it disagrees with you", free(old).Free, false)
}

func TestCases(t *testing.T) {
	root := t.TempDir()
	path, err := Keep(root, colour)
	testkit.Must(t, err)
	testkit.Same(t, "path", path, "evals/cases/s/c.toml")
	if _, err := Keep(root, colour); err == nil {
		t.Error("replaced a case")
	}
	back, err := LoadCases(root, "s")
	testkit.Must(t, err)
	testkit.Same(t, "case", back, []Case{colour})
	for what, change := range map[string]func(*Case){
		"no such option":     func(c *Case) { c.Answer = 3 },
		"no answer":          func(c *Case) { c.Answer = 0 },
		"options and rubric": func(c *Case) { c.Rubric = "r" },
		"neither":            func(c *Case) { c.Options = nil },
		"no split":           func(c *Case) { c.Split = "train" },
	} {
		c := colour
		c.ID = "bad"
		change(&c)
		if _, err := Keep(root, c); err == nil {
			t.Errorf("%s: kept", what)
		}
	}
}

func TestEverySkillHasCases(t *testing.T) {
	skills, err := skill.Load(testkit.Root())
	testkit.Must(t, err)
	for _, s := range skills {
		cases, err := LoadCases(testkit.Root(), s.Name)
		testkit.Must(t, err)
		if len(cases)*3 < testkit.Config(t).Evals.MinTrials {
			t.Errorf("%s has only %d cases", s.Name, len(cases))
		}
	}
}
