import json
import unittest
from collections.abc import Callable
from dataclasses import replace

from sluice.evals import (
    UNTESTED, Case, Receipt, Tally, ablate, autonomy, chosen, compare, decide, load_cases,
    lower_bound, measure_autonomy, only_removes, receipt_problem, sign_test,
)
from sluice.git import scratch
from sluice.skills import Skill, load, problems
from tests.helpers import ROOT, config

HEAD = "---\nname: s\ndescription: d\n---\n"
OLD = Skill("s", HEAD + "- **A1** Be brief.\n- **A2** Pick the red one.\n")
NEW = Skill("s", HEAD + "- **A1** Be brief.\n- **A2** Pick the blue one.\n")
CUT = Skill("s", HEAD + "- **A2** Pick the red one.\n")
CASE = Case("c", "s", "colour", "Which one?", "held-out", ("the blue one", "the red one"), 1)
JUDGED = Case("j", "s", "prose", "Write it.", "open", rubric="shorter is better")
SETTINGS = config().evals


def obedient(prompt: str) -> str:
    """Picks the colour its skill names, wherever the option landed. Without one, option 1."""
    for colour in ("blue", "red"):
        if f"Pick the {colour} one" in prompt:
            line = next(li for li in prompt.splitlines() if li.endswith(f". the {colour} one"))
            return f"Thinking...\nANSWER: {line.split('.')[0]}"
    return "ANSWER: 1"


def never(prompt: str) -> str:
    raise AssertionError("asked the judge")


class Compare(unittest.TestCase):
    def test_a_better_skill_wins_whatever_the_option_order(self) -> None:
        tally = compare([CASE], OLD, NEW, obedient, never, repeats=20, seed=1)
        self.assertEqual((tally.wins, tally.losses, tally.ties), (20, 0, 0))
        self.assertEqual(decide(tally, False, SETTINGS)[0], "ship")

    def test_a_worse_one_is_dropped(self) -> None:
        tally = compare([CASE], NEW, OLD, obedient, never, repeats=20, seed=1)
        self.assertEqual(tally.losses, 20)
        for removal in (True, False):
            self.assertEqual(decide(tally, removal, SETTINGS), ("drop", "it regressed"))

    def test_unreadable_answers_do_not_count(self) -> None:
        tally = compare([CASE], OLD, NEW, lambda _: "no idea", never, repeats=20, seed=1)
        self.assertEqual((tally.trials, tally.invalid), (0, 20))
        self.assertEqual(decide(tally, True, SETTINGS)[0], "drop")

    def test_the_judge_is_blind_and_its_favourite_position_cancels_out(self) -> None:
        prompts: list[str] = []

        def writer(prompt: str) -> str:
            return "short" if "blue" in prompt else "very long"

        def judge(prompt: str) -> str:
            prompts.append(prompt)
            first = prompt.split("Answer 1:\n")[1].startswith("short")
            return f'I think {{"better": {1 if first else 2}}}'

        self.assertEqual(compare([JUDGED], OLD, NEW, writer, judge, 30, 3).wins, 30)
        self.assertFalse(any("Pick the" in prompt for prompt in prompts), "the skill leaked")
        biased = compare([JUDGED], OLD, NEW, writer, lambda _: '{"better": 1}', 200, 3)
        self.assertLess(abs(biased.wins - biased.losses), 50)

    def test_ablation_finds_the_rule_that_does_the_work(self) -> None:
        case = replace(CASE, options=("the red one", "the blue one"))
        result = ablate(OLD, [case], obedient, never, repeats=20, seed=1)
        self.assertEqual((result["A1"].wins, result["A1"].losses), (0, 0), "no lift")
        self.assertGreater(result["A2"].losses, 0)


class Decide(unittest.TestCase):
    def test_adding_must_win_and_removing_must_not_lose(self) -> None:
        same = Tally(ties=20)
        self.assertEqual(decide(same, False, SETTINGS)[0], "drop")
        self.assertEqual(decide(same, True, SETTINGS)[0], "ship")
        self.assertEqual(decide(Tally(wins=3, losses=2, ties=10), False, SETTINGS)[0], "drop")

    def test_too_few_trials(self) -> None:
        self.assertEqual(decide(Tally(wins=5), False, SETTINGS)[0], "drop")

    def test_sign_test(self) -> None:
        self.assertEqual(sign_test(5, 0), 1 / 32)
        self.assertEqual(sign_test(0, 0), 1)
        self.assertAlmostEqual(sign_test(3, 1), 5 / 16)

    def test_what_counts_as_a_removal(self) -> None:
        self.assertTrue(only_removes(OLD, CUT))
        self.assertFalse(only_removes(CUT, OLD))
        self.assertFalse(only_removes(OLD, NEW))
        self.assertFalse(only_removes(OLD, OLD))
        self.assertFalse(only_removes(None, OLD))

    def test_answers(self) -> None:
        self.assertEqual(chosen("ANSWER: 2\nno, ANSWER: 1", [1, 0]), 2)
        self.assertIsNone(chosen("ANSWER: 3", [1, 0]))
        self.assertIsNone(chosen("two", [1, 0]))


class Receipts(unittest.TestCase):
    good = Receipt("s", OLD.sha, NEW.sha, "ship", "", {}, {}, 0)

    def test_a_changed_skill_needs_a_receipt_for_this_very_text(self) -> None:
        self.assertIsNone(receipt_problem(OLD, OLD, None))
        self.assertIsNone(receipt_problem(OLD, NEW, self.good))
        for bad in (None, replace(self.good, after="x"), replace(self.good, before="x"),
                    replace(self.good, decision="drop"), replace(self.good, decision=UNTESTED)):
            self.assertIsNotNone(receipt_problem(OLD, NEW, bad))

    def test_only_a_new_skill_may_arrive_untested(self) -> None:
        self.assertIsNone(receipt_problem(None, NEW, replace(self.good, decision=UNTESTED)))
        self.assertIsNotNone(receipt_problem(None, NEW, None))


class Autonomy(unittest.TestCase):
    def test_is_earned_on_held_out_decisions_and_lost_when_the_skill_changes(self) -> None:
        def write(name: str, answer: int = 1, **extra: object) -> None:
            fields = {"area": "colour", "split": "held-out", "situation": "Which?",
                      "options": list(CASE.options), "answer": answer, **extra}
            text = "\n".join(f"{k} = {json.dumps(v)}" for k, v in fields.items())
            (folder / f"evals/cases/s/{name}.toml").write_text(text, encoding="utf-8")

        with scratch() as folder:
            (folder / "evals/cases/s").mkdir(parents=True)
            (folder / "evals/receipts").mkdir()
            write("seen", split="open", answer=2)
            write("template", example=True, answer=2)
            for number in range(20):
                write(f"case-{number}")
            free = lambda skill: autonomy(folder, [skill], 0.8)["colour"][0]  # noqa: E731
            self.assertFalse(free(NEW), "never measured")
            measured = measure_autonomy(folder, [NEW], obedient, seed=0)
            self.assertEqual((measured["colour"]["agreed"], measured["colour"]["asked"]), (20, 20))
            self.assertTrue(free(NEW))
            self.assertFalse(free(OLD), "the skill changed")
            measure_autonomy(folder, [OLD], obedient, seed=0)
            self.assertFalse(free(OLD), "it disagrees with you")

    def test_a_few_lucky_answers_are_not_enough(self) -> None:
        self.assertLess(lower_bound(5, 5), 0.8)
        self.assertGreater(lower_bound(12, 12), 0.8)
        self.assertEqual(lower_bound(0, 0), 0)


class SkillFiles(unittest.TestCase):
    def test_rules_and_cutting_one(self) -> None:
        self.assertEqual(list(OLD.rules), ["A1", "A2"])
        self.assertEqual(OLD.without("A1"), CUT)
        wrapped = Skill("s", "- **A1** one\n  more\n- **A2** two\n\n## Next\n")
        self.assertEqual(wrapped.rules["A1"], "- **A1** one\n  more")
        self.assertNotIn("more", wrapped.without("A1").text)

    def test_form(self) -> None:
        self.assertEqual(problems(OLD, 50), [])
        bad: dict[str, Callable[[str], str]] = {
            "front matter": lambda t: t.removeprefix("---\n"),
            "lives in": lambda t: t.replace("name: s", "name: z"),
            "over the limit": lambda t: t + "word " * 50,
            "no rules": lambda t: HEAD,
            "twice": lambda t: t.replace("A2", "A1"),
            "check could enforce": lambda t: t + "Never commit without formatting.\n",
        }
        for expected, change in bad.items():
            self.assertIn(expected, " ".join(problems(Skill("s", change(OLD.text)), 50)))

    def test_ours(self) -> None:
        held = load(ROOT)
        self.assertLessEqual({"design-principles", "project-goals", "empirical-research"},
                             {skill.name for skill in held})
        for skill in held:
            self.assertEqual(problems(skill, SETTINGS.max_skill_words), [], skill.name)
            self.assertTrue(load_cases(ROOT, skill.name), f"{skill.name} has no cases")
