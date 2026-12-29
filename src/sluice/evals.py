"""Does this skill edit make agents better? Blinded, paired, and decided by a rule set up front.

A case is one situation. Both versions of the skill face it with the same options in the same
shuffled order. Where a person already decided, the answer is graded by code. Where quality is a
matter of reading, a judge from another model compares the two answers without knowing which
version wrote which.

An edit that adds or changes text must win. An edit that only removes text must merely not lose:
a rule with no lift is deleted.
"""

import json
import random
import re
import tomllib
from collections.abc import Callable, Sequence
from dataclasses import asdict, dataclass
from math import comb, sqrt
from pathlib import Path
from typing import Any

from sluice.config import EvalConfig
from sluice.flow import last_json
from sluice.skills import Skill

CASES = Path("evals/cases")
RECEIPTS = Path("evals/receipts")
Ask = Callable[[str], str]

SITUATION = """\
{skill}{situation}

{ending}
"""
JUDGE = """\
Two colleagues answered the same request. Say which answer is better by this standard, and only
this standard:
{rubric}

Request:
{situation}

Answer 1:
{one}

Answer 2:
{two}

End with one JSON object: {{"better": 1}}, {{"better": 2}}, or {{"better": 0}} if neither is.
"""


class CaseError(Exception):
    pass


@dataclass(frozen=True)
class Case:
    id: str
    skill: str
    area: str
    situation: str
    split: str  # "held-out" cases are never shown to whoever edits the skill
    options: tuple[str, ...] = ()
    answer: int = 0  # 1-based, for a case a person already decided
    rubric: str = ""  # for a case a judge compares
    reason: str = ""
    example: bool = False  # shipped with the template, not one of your decisions


def load_cases(root: Path, skill: str | None = None) -> list[Case]:
    found = []
    for path in sorted((root / CASES).glob("*/*.toml")):
        if skill is not None and path.parent.name != skill:
            continue
        raw = tomllib.loads(path.read_text(encoding="utf-8"))
        raw["options"] = tuple(raw.get("options", ()))
        try:
            case = Case(id=path.stem, skill=path.parent.name, **raw)
        except TypeError as problem:
            raise CaseError(f"{path}: {problem}") from None
        if bool(case.options) == bool(case.rubric):
            raise CaseError(f"{path}: give either options and an answer, or a rubric")
        if case.options and not 1 <= case.answer <= len(case.options):
            raise CaseError(f"{path}: answer must be the number of an option")
        if case.split not in ("open", "held-out"):
            raise CaseError(f"{path}: split is open or held-out")
        found.append(case)
    return found


def question(case: Case, skill: Skill | None, order: Sequence[int]) -> str:
    text = f"{skill.text}\n\n---\n\n" if skill else ""
    if not case.options:
        return SITUATION.format(skill=text, situation=case.situation.strip(), ending="")
    choices = "\n".join(f"{n}. {case.options[at]}" for n, at in enumerate(order, 1))
    ending = f"{choices}\n\nPick one. End with a line that reads ANSWER: and its number."
    return SITUATION.format(skill=text, situation=case.situation.strip(), ending=ending)


def chosen(reply: str, order: Sequence[int]) -> int | None:
    """The 1-based option they picked, in the case's own order."""
    marks = re.findall(r"ANSWER:\W*(\d+)", reply)
    if not marks or not 1 <= int(marks[-1]) <= len(order):
        return None
    return order[int(marks[-1]) - 1] + 1


@dataclass
class Tally:
    wins: int = 0
    losses: int = 0
    ties: int = 0
    invalid: int = 0

    @property
    def trials(self) -> int:
        return self.wins + self.losses + self.ties

    def add(self, score: int | None) -> None:
        if score is None:
            self.invalid += 1
        elif score > 0:
            self.wins += 1
        elif score < 0:
            self.losses += 1
        else:
            self.ties += 1


def trial(
    case: Case, before: Skill | None, after: Skill | None, ask: Ask, judge: Ask, dice: random.Random
) -> int | None:
    """1 if the new version did better on this case, -1 if worse, 0 if the same."""
    order = list(range(len(case.options)))
    dice.shuffle(order)
    old, new = ask(question(case, before, order)), ask(question(case, after, order))
    if case.options:
        picks = chosen(old, order), chosen(new, order)
        if None in picks:
            return None
        return (picks[1] == case.answer) - (picks[0] == case.answer)
    flipped = dice.random() < 0.5
    one, two = (new, old) if flipped else (old, new)
    verdict = last_json(judge(JUDGE.format(
        rubric=case.rubric.strip(), situation=case.situation.strip(), one=one, two=two)))
    better = verdict.get("better") if isinstance(verdict, dict) else None
    if better not in (0, 1, 2):
        return None
    return 0 if better == 0 else 1 if (better == 1) == flipped else -1


def compare(
    cases: Sequence[Case], before: Skill | None, after: Skill | None, ask: Ask, judge: Ask,
    repeats: int, seed: int,
) -> Tally:
    dice, tally = random.Random(seed), Tally()
    for case in cases:
        for _ in range(repeats):
            tally.add(trial(case, before, after, ask, judge, dice))
    return tally


def sign_test(wins: int, losses: int) -> float:
    """Chance of at least this many wins if the two versions were equally good."""
    n = wins + losses
    return float(sum(comb(n, k) for k in range(wins, n + 1)) / 2**n)


def only_removes(before: Skill | None, after: Skill | None) -> bool:
    if before is None:
        return False
    if after is None:
        return True
    rest = iter(before.text.splitlines())
    return before.text != after.text and all(line in rest for line in after.text.splitlines())


def decide(tally: Tally, removal: bool, settings: EvalConfig) -> tuple[str, str]:
    """("ship" or "drop", why). Anything unclear is a drop."""
    if tally.invalid * 5 > tally.trials + tally.invalid:
        return "drop", f"{tally.invalid} replies could not be graded"
    if tally.trials < settings.min_trials:
        return "drop", f"only {tally.trials} trials of the {settings.min_trials} needed"
    if tally.losses > tally.wins:
        return "drop", "it regressed"
    if removal:
        return "ship", "what it removes had no lift"
    chance = sign_test(tally.wins, tally.losses)
    if chance > settings.alpha:
        return "drop", f"no clear lift (p = {chance:.3f})"
    return "ship", f"clear lift (p = {chance:.3f})"


@dataclass(frozen=True)
class Receipt:
    """What the gate asks for before a changed skill may land."""

    skill: str
    before: str | None
    after: str
    decision: str
    why: str
    tally: dict[str, int]
    models: dict[str, str]
    seed: int

    def write(self, root: Path) -> Path:
        path = root / RECEIPTS / f"{self.skill}.json"
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(asdict(self), indent=2) + "\n", encoding="utf-8")
        return path


def read_receipt(root: Path, skill: str) -> Receipt | None:
    path = root / RECEIPTS / f"{skill}.json"
    if not path.is_file():
        return None
    return Receipt(**json.loads(path.read_text(encoding="utf-8")))


UNTESTED = "untested"


def receipt_problem(before: Skill | None, now: Skill, receipt: Receipt | None) -> str | None:
    """Why this skill may not land, or None. A brand new skill may arrive marked untested."""
    if before is not None and before.sha == now.sha:
        return None
    if receipt is None or receipt.after != now.sha:
        return f"{now.name}: changed without an eval of this exact text (`sluice eval skill`)"
    if before is None and receipt.decision == UNTESTED:
        return None
    if receipt.before != (before.sha if before else None):
        return f"{now.name}: was evaluated against another version than the one on main"
    if receipt.decision != "ship":
        return f"{now.name}: the eval said {receipt.decision}: {receipt.why}"
    return None


def ablate(
    skill: Skill, cases: Sequence[Case], ask: Ask, judge: Ask, repeats: int, seed: int
) -> dict[str, Tally]:
    """For each rule, how the skill does without it. A tie means the rule earns nothing."""
    return {
        rule: compare(cases, skill, skill.without(rule), ask, judge, repeats, seed)
        for rule in skill.rules
    }


def lower_bound(agreed: int, asked: int, z: float = 1.645) -> float:
    """Wilson bound: with 95% confidence they agree with you at least this often."""
    if asked == 0:
        return 0.0
    rate = agreed / asked
    spread = z * sqrt(rate * (1 - rate) / asked + z * z / (4 * asked * asked))
    return (rate + z * z / (2 * asked) - spread) / (1 + z * z / asked)


def measure_autonomy(root: Path, skills: Sequence[Skill], ask: Ask, seed: int) -> dict[str, Any]:
    """How often agents holding the skills pick what you picked, on your held-out decisions."""
    dice = random.Random(seed)
    areas: dict[str, Any] = {}
    by_name = {skill.name: skill for skill in skills}
    for case in load_cases(root):
        if not case.options or case.split != "held-out" or case.example:
            continue
        order = list(range(len(case.options)))
        dice.shuffle(order)
        pick = chosen(ask(question(case, by_name.get(case.skill), order)), order)
        area = areas.setdefault(case.area, {"agreed": 0, "asked": 0, "skills": {}})
        area["asked"] += 1
        area["agreed"] += pick == case.answer
        if case.skill in by_name:
            area["skills"][case.skill] = by_name[case.skill].sha
    path = root / RECEIPTS / "autonomy.json"
    path.write_text(json.dumps(areas, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return areas


def autonomy(root: Path, skills: Sequence[Skill], floor: float) -> dict[str, tuple[bool, str]]:
    """Per area: may agents decide alone, and why. Editing a skill resets what it had earned."""
    shas = {skill.name: skill.sha for skill in skills}
    path = root / RECEIPTS / "autonomy.json"
    measured = json.loads(path.read_text(encoding="utf-8")) if path.is_file() else {}
    result = {}
    for area in sorted({case.area for case in load_cases(root) if case.options} | set(measured)):
        entry = measured.get(area)
        if entry is None:
            result[area] = (False, "never measured on your own decisions")
        elif any(shas.get(name) != sha for name, sha in entry["skills"].items()):
            result[area] = (False, "the skill changed since it was measured")
        else:
            bound = lower_bound(entry["agreed"], entry["asked"])
            text = f"agreed on {entry['agreed']} of {entry['asked']}, so at least {bound:.0%}"
            result[area] = (bound >= floor, f"{text} (needs {floor:.0%})")
    return result
