"""What the gate cannot see one commit at a time. Runs on a schedule."""

from collections.abc import Sequence
from pathlib import Path

from sluice import evals, mutate, skills
from sluice.config import Config
from sluice.git import Git
from sluice.queue import Event


def history(git: Git, main: str, ledger: Sequence[Event]) -> list[str]:
    """Commits that did not come through the queue. The first landing marks where it began."""
    landed = [event for event in ledger if event["event"] == "landed"]
    if not landed:
        return []
    known = {event["submission"] for event in landed}
    found = []
    for line in git.lines("rev-list", "--parents", f"{landed[0]['base']}..{main}"):
        commit, *parents = line.split()
        if len(parents) != 1:
            found.append(f"{commit[:12]} is a merge commit")
        elif git.trailers(commit).get("Sluice-Submission") not in known:
            found.append(f"{commit[:12]} was pushed around the queue")
    return found


def skill_debt(root: Path, config: Config) -> list[str]:
    found = []
    for skill in skills.load(root):
        cases = evals.load_cases(root, skill.name)
        receipt = evals.read_receipt(root, skill.name)
        if receipt is None or receipt.after != skill.sha or receipt.decision != "ship":
            found.append(f"{skill.name}: never shown to help")
        held = [case for case in cases if case.split == "held-out"]
        if not held:
            found.append(f"{skill.name}: no held-out cases")
        examples = sum(case.example for case in cases)
        if examples:
            found.append(f"{skill.name}: {examples} of {len(cases)} cases are template examples")
    return found


def excused(root: Path, config: Config) -> list[str]:
    """Every line marked as having only equivalent mutants. Read them now and then."""
    return [
        f"{target.path}:{number} {line.split('equivalent:', 1)[1].strip()}"
        for target in config.mutation.targets
        for number, line in enumerate((root / target.path).read_text("utf-8").splitlines(), 1)
        if mutate.EQUIVALENT.search(line)
    ]


def outcomes(ledger: Sequence[Event]) -> str:
    landed = sum(event["event"] == "landed" for event in ledger)
    bounced = len(ledger) - landed
    return f"{landed} landed, {bounced} bounced"
