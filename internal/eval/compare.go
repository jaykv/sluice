package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/skill"
)

// Ask sends a prompt to an agent and gives back its reply.
type Ask func(prompt string) string

const judgePrompt = `Two colleagues answered the same request. Say which answer is better by this standard, and only
this standard:
%s

Request:
%s

Answer 1:
%s

Answer 2:
%s

End with one JSON object: {"better": 1}, {"better": 2}, or {"better": 0} if neither is.
`

func question(c Case, with *skill.Skill, order []int) string {
	var text strings.Builder
	if with != nil {
		text.WriteString(with.Text + "\n\n---\n\n")
	}
	text.WriteString(strings.TrimSpace(c.Situation) + "\n\n")
	for n, at := range order {
		fmt.Fprintf(&text, "%d. %s\n", n+1, c.Options[at])
	}
	if len(order) > 0 {
		text.WriteString("\nPick one. End with a line that reads ANSWER: and its number.\n")
	}
	return text.String()
}

var answerMark = regexp.MustCompile(`ANSWER:\W*(\d+)`)

// Chosen is the option they picked, 1-based in the case's own order, or 0 if it cannot be read.
func Chosen(reply string, order []int) int {
	marks := answerMark.FindAllStringSubmatch(reply, -1)
	if len(marks) == 0 {
		return 0
	}
	pick, err := strconv.Atoi(marks[len(marks)-1][1])
	if err != nil || pick < 1 || pick > len(order) {
		return 0
	}
	return order[pick-1] + 1
}

// LastJSON decodes the last JSON object in a reply, whatever was said around it.
func LastJSON(text string) (json.RawMessage, bool) {
	var found json.RawMessage
	for at := strings.IndexByte(text, '{'); at >= 0; {
		var object map[string]json.RawMessage
		decoder := json.NewDecoder(strings.NewReader(text[at:]))
		end := at + 1
		if decoder.Decode(&object) == nil {
			end = at + int(decoder.InputOffset())
			found = json.RawMessage(text[at:end])
		}
		next := strings.IndexByte(text[end:], '{')
		if next < 0 {
			break
		}
		at = end + next
	}
	return found, found != nil
}

// Tally counts trials in which the new version did better, worse or the same.
type Tally struct {
	Wins    int `json:"wins"`
	Losses  int `json:"losses"`
	Ties    int `json:"ties"`
	Invalid int `json:"invalid"`
}

func (t Tally) Trials() int { return t.Wins + t.Losses + t.Ties }

// add counts one trial: above 0 the new version did better, below 0 worse.
func (t *Tally) add(score int) {
	switch {
	case score > 0:
		t.Wins++
	case score < 0:
		t.Losses++
	default:
		t.Ties++
	}
}

func point(right bool) int {
	if right {
		return 1
	}
	return 0
}

func dice(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 1)) }

// Compare lets both versions face every case, repeats times each. A nil version means no skill.
func Compare(cases []Case, before, after *skill.Skill, ask, judge Ask, repeats int, seed uint64) Tally {
	var tally Tally
	roll := dice(seed)
	for _, c := range cases {
		for range repeats {
			order := roll.Perm(len(c.Options))
			old, new := ask(question(c, before, order)), ask(question(c, after, order))
			if len(c.Options) > 0 {
				was, is := Chosen(old, order), Chosen(new, order)
				if was == 0 || is == 0 {
					tally.Invalid++
				} else {
					tally.add(point(is == c.Answer) - point(was == c.Answer))
				}
				continue
			}
			first, second, newFirst := old, new, roll.IntN(2) == 0
			if newFirst {
				first, second = new, old
			}
			verdict, _ := LastJSON(judge(fmt.Sprintf(judgePrompt, strings.TrimSpace(c.Rubric),
				strings.TrimSpace(c.Situation), first, second)))
			var said struct{ Better *int }
			switch {
			case json.Unmarshal(verdict, &said) != nil, said.Better == nil, *said.Better < 0, *said.Better > 2:
				tally.Invalid++
			case *said.Better == 0:
				tally.add(0)
			case (*said.Better == 1) == newFirst:
				tally.add(1)
			default:
				tally.add(-1)
			}
		}
	}
	return tally
}

// SignTest is the chance of at least this many wins if the two versions were equally good.
func SignTest(wins, losses int) float64 {
	n := wins + losses
	chance, ways := 0.0, 1.0 // ways to choose k of n
	for k := 0; k <= n; k++ {
		if k >= wins {
			chance += ways
		}
		ways = ways * float64(n-k) / float64(k+1)
	}
	return chance / math.Pow(2, float64(n))
}

// OnlyRemoves says whether the edit did nothing but cut lines.
func OnlyRemoves(before, after *skill.Skill) bool {
	if before == nil {
		return false
	}
	if after == nil {
		return true
	}
	old := strings.Split(before.Text, "\n")
	for _, line := range strings.Split(after.Text, "\n") {
		at := 0
		for at < len(old) && old[at] != line {
			at++
		}
		if at == len(old) {
			return false
		}
		old = old[at+1:]
	}
	return before.Text != after.Text
}

const (
	Ship = "ship"
	Drop = "drop"
	// Untested marks a new skill that arrived without evidence.
	Untested = "untested"
)

// Decide gives Ship or Drop, and why. Anything unclear is a drop.
func Decide(tally Tally, removal bool, settings config.Evals) (decision, why string) {
	if tally.Invalid*5 > tally.Trials()+tally.Invalid {
		return Drop, fmt.Sprintf("%d replies could not be graded", tally.Invalid)
	}
	if tally.Trials() < settings.MinTrials {
		return Drop, fmt.Sprintf("only %d trials of the %d needed", tally.Trials(), settings.MinTrials)
	}
	if tally.Losses > tally.Wins {
		return Drop, "it regressed"
	}
	if removal {
		return Ship, "what it removes had no lift"
	}
	chance := SignTest(tally.Wins, tally.Losses)
	if chance > settings.Alpha {
		return Drop, fmt.Sprintf("no clear lift (p = %.3f)", chance)
	}
	return Ship, fmt.Sprintf("clear lift (p = %.3f)", chance)
}

// RuleTally is how the skill does without one rule. A tie means the rule earns nothing.
type RuleTally struct {
	Rule  skill.Rule
	Tally Tally
}

func Ablate(s skill.Skill, cases []Case, ask, judge Ask, repeats int, seed uint64) []RuleTally {
	var results []RuleTally
	for _, rule := range s.Rules() {
		without := s.Without(rule)
		results = append(results, RuleTally{rule, Compare(cases, &s, &without, ask, judge, repeats, seed)})
	}
	return results
}
