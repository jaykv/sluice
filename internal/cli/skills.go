package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jaykv/sluice/internal/config"
	"github.com/jaykv/sluice/internal/eval"
	"github.com/jaykv/sluice/internal/git"
	"github.com/jaykv/sluice/internal/proc"
	"github.com/jaykv/sluice/internal/skill"
)

// asker sends prompts to one configured agent, from an empty folder: only the prompt may help.
func asker(settings *config.Config, role string) (eval.Ask, error) {
	agent, ok := settings.Agents[role]
	if !ok {
		return nil, fmt.Errorf("no agent configured for %s", role)
	}
	return func(prompt string) (reply string) {
		err := git.Scratch(func(nowhere string) error {
			cmd := proc.Fill(agent.Cmd, "model", agent.Model, "prompt", prompt)
			reply = proc.Run(cmd, nowhere, proc.AgentEnv(), 10*time.Minute, prompt).Out
			return nil
		})
		if err != nil {
			return err.Error()
		}
		return reply
	}, nil
}

type evalArgs struct {
	settings   *config.Config
	skill      skill.Skill
	cases      []eval.Case
	ask, judge eval.Ask
}

func evalSetup(name string) (evalArgs, error) {
	var a evalArgs
	var err error
	if a.settings, err = here(); err != nil {
		return a, err
	}
	if a.skill, err = skill.Read(a.settings.Root, name); err != nil {
		return a, err
	}
	if a.cases, err = eval.LoadCases(a.settings.Root, name); err != nil {
		return a, err
	}
	if a.ask, err = asker(a.settings, "subject"); err != nil {
		return a, err
	}
	a.judge, err = asker(a.settings, "judge")
	return a, err
}

func evalSkill(c *call) (int, error) {
	base := based(c)
	alone := c.Bool("alone", false, "compare with having no skill, to prove one that arrived untested")
	repeats := c.Int("repeats", 3, "how often to put each case")
	seed := c.Uint64("seed", 0, "fix the order of options and answers")
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	a, err := evalSetup(c.words[0])
	if err != nil {
		return 0, err
	}
	var before *skill.Skill
	if !*alone {
		from, err := base(a.settings)
		if err != nil {
			return 0, err
		}
		before = skillAt(git.Repo{Root: a.settings.Root}, from, a.skill.Name)
		if before != nil && before.SHA() == a.skill.SHA() {
			fmt.Printf("%s has not changed since %s\n", a.skill.Name, from[:12])
			return exitFailed, nil
		}
	}
	tally := eval.Compare(a.cases, before, &a.skill, a.ask, a.judge, *repeats, *seed)
	decision, why := eval.Decide(tally, eval.OnlyRemoves(before, &a.skill), a.settings.Evals)
	receipt := eval.Receipt{Skill: a.skill.Name, After: a.skill.SHA(), Decision: decision, Why: why,
		Tally: tally, Seed: *seed, Models: map[string]string{
			"subject": a.settings.Agents["subject"].Model, "judge": a.settings.Agents["judge"].Model}}
	if before != nil {
		receipt.Before = before.SHA()
	}
	fmt.Printf("%s: %s. %d better, %d worse, %d the same\n", decision, why, tally.Wins, tally.Losses, tally.Ties)
	return verdict(decision != eval.Ship), receipt.Write(a.settings.Root)
}

func evalAblate(c *call) (int, error) {
	repeats := c.Int("repeats", 3, "how often to put each case")
	seed := c.Uint64("seed", 0, "fix the order of options and answers")
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	a, err := evalSetup(c.words[0])
	if err != nil {
		return 0, err
	}
	for _, r := range eval.Ablate(a.skill, a.cases, a.ask, a.judge, *repeats, *seed) {
		verdict := "no lift: cut it"
		if r.Tally.Trials() < a.settings.Evals.MinTrials {
			verdict = "not enough trials"
		} else if r.Tally.Losses > r.Tally.Wins {
			verdict = "earns its place"
		}
		fmt.Printf("%s: %s. Without it: %d better, %d worse\n", r.Rule.ID, verdict, r.Tally.Wins, r.Tally.Losses)
	}
	return exitOK, nil
}

func evalUntested(c *call) (int, error) {
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	s, err := skill.Read(settings.Root, c.words[0])
	if err != nil {
		return 0, err
	}
	return exitOK, eval.Receipt{Skill: s.Name, After: s.SHA(), Decision: eval.Untested,
		Why: "new, not evaluated yet"}.Write(settings.Root)
}

func runLint(c *call) (int, error) {
	base := based(c)
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	from, err := base(settings)
	if err != nil {
		return 0, err
	}
	skills, err := skill.Load(settings.Root)
	if err != nil {
		return 0, err
	}
	bad := false
	complain := func(problem string) {
		if problem != "" {
			bad = true
			fmt.Println(problem)
		}
	}
	for _, s := range skills {
		for _, problem := range s.Problems(settings.Evals.MaxSkillWords) {
			complain(s.Name + ": " + problem)
		}
		receipt, err := eval.ReadReceipt(settings.Root, s.Name)
		if err != nil {
			return 0, err
		}
		complain(eval.ReceiptProblem(skillAt(git.Repo{Root: settings.Root}, from, s.Name), s, receipt))
	}
	cases, err := eval.LoadCases(settings.Root, "")
	if err != nil {
		return 0, err
	}
	fmt.Printf("read %d skills and %d cases\n", len(skills), len(cases))
	return verdict(bad), nil
}

func runAutonomy(c *call) (int, error) {
	measure := c.Bool("measure", false, "ask the agents first")
	seed := c.Uint64("seed", 0, "fix the order of options")
	if err := c.parse(0, 0); err != nil {
		return 0, err
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	held, err := skill.Load(settings.Root)
	if err != nil {
		return 0, err
	}
	if *measure {
		ask, err := asker(settings, "subject")
		if err != nil {
			return 0, err
		}
		if _, err := eval.MeasureAutonomy(settings.Root, held, ask, *seed); err != nil {
			return 0, err
		}
	}
	areas, err := eval.Autonomy(settings.Root, held, settings.Evals.AutonomyFloor)
	for _, area := range areas {
		word := "ask me"
		if area.Free {
			word = "decide"
		}
		fmt.Printf("%s  %s: %s\n", word, area.Area, area.Why)
	}
	return exitOK, err
}

var plainName = regexp.MustCompile(`^[a-z0-9-]+$`)

func runDecision(c *call) (int, error) {
	about := c.String("skill", "", "the skill it teaches, like design-principles")
	area := c.String("area", "", "the kind of decision, like storage")
	situation := c.String("situation", "", "what had to be decided, without giving the answer away")
	chose := c.String("chose", "", "what you decided")
	because := c.String("because", "", "why")
	var over several
	c.Var(&over, "over", "an option you turned down. Give one or more")
	if err := c.parse(1, 1); err != nil {
		return 0, err
	}
	for name, value := range map[string]string{"skill": *about, "area": *area, "situation": *situation,
		"chose": *chose, "because": *because, "over": strings.Join(over, "")} {
		if strings.TrimSpace(value) == "" {
			return 0, c.usage(fmt.Errorf("--%s is needed", name))
		}
	}
	if !plainName.MatchString(c.words[0]) {
		return 0, fmt.Errorf("the id is lowercase words and dashes, not %q", c.words[0])
	}
	settings, err := here()
	if err != nil {
		return 0, err
	}
	held, err := skill.Load(settings.Root)
	if err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(held, func(s skill.Skill) bool { return s.Name == *about }) {
		return 0, fmt.Errorf("no skill called %s", *about)
	}
	cases, err := eval.LoadCases(settings.Root, "")
	if err != nil {
		return 0, err
	}
	taken := 0
	for _, one := range cases {
		if one.Area == *area && !one.Example {
			taken++
		}
	}
	split := eval.HeldOut
	if taken%3 == 0 { // one in three may shape the skill
		split = eval.Open
	}
	path, err := eval.Keep(settings.Root, eval.Case{ID: c.words[0], Skill: *about, Area: *area, Split: split,
		Situation: *situation, Options: append([]string{*chose}, over...), Answer: 1, Reason: *because})
	if err != nil {
		return 0, err
	}
	fmt.Printf("kept as %s (%s)\n", path, split)
	return exitOK, nil
}
