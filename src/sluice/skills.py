"""Skill files: short, and holding only judgment. Their form is checked here."""

import hashlib
import re
from dataclasses import dataclass
from pathlib import Path

FOLDER = Path(".agents/skills")
RULE = re.compile(r"^- \*\*(?P<id>[A-Z]+\d+)\*\* ", re.M)
MECHANICAL = re.compile(
    r"\b(always run|never commit|must be formatted|lint|line length|naming convention|"
    r"run the tests before)\b", re.I
)


@dataclass(frozen=True)
class Skill:
    name: str
    text: str

    @property
    def sha(self) -> str:
        return hashlib.sha256(self.text.encode()).hexdigest()

    @property
    def rules(self) -> dict[str, str]:
        """Each rule by id: from its `- **D1** ` to the next rule, blank line or heading."""
        found = {}
        for match in RULE.finditer(self.text):
            rest = self.text[match.start():]
            end = re.search(r"\n(?=- \*\*[A-Z]+\d+\*\* |\n|#)", rest)
            found[match["id"]] = rest[: end.start()] if end else rest.rstrip("\n")
        return found

    def without(self, rule: str) -> "Skill":
        return Skill(self.name, self.text.replace(self.rules[rule] + "\n", ""))


def read(path: Path) -> Skill:
    return Skill(path.parent.name, path.read_text(encoding="utf-8").replace("\r\n", "\n"))


def load(root: Path) -> list[Skill]:
    return [read(path) for path in sorted((root / FOLDER).glob("*/SKILL.md"))]


def problems(skill: Skill, max_words: int) -> list[str]:
    found = []
    head = re.match(r"---\nname: (?P<name>\S+)\ndescription: (?P<what>.+)\n---\n", skill.text)
    if head is None:
        found.append("needs front matter with a name and a one-line description")
    elif head["name"] != skill.name:
        found.append(f"is named {head['name']} but lives in {skill.name}/")
    words = len(skill.text.split())
    if words > max_words:
        found.append(f"is {words} words, over the limit of {max_words}")
    ids = RULE.findall(skill.text)
    if not ids:
        found.append("has no rules with ids, so nothing in it can be tested")
    if len(ids) != len(set(ids)):
        found.append("uses a rule id twice")
    for line in skill.text.splitlines():
        if MECHANICAL.search(line):
            found.append(f"asks for something a check could enforce: {line.strip()}")
    return found
