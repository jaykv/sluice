"""Run the gate's checks on the tree in front of us.

A check passes only if it exits 0 and proves it did something. A test run that collected no
tests, or a tool that silently skipped, reports no work and fails.
"""

import re
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path

from sluice.config import Check, Config
from sluice.git import Git
from sluice.proc import Result, fill, run, tree_env


@dataclass(frozen=True)
class Outcome:
    name: str
    ok: bool
    work: int
    note: str
    out: str


def judge(check: Check, result: Result) -> Outcome:
    counts = re.findall(check.work, result.out)
    work = sum(int(count) for count in counts)
    if result.timed_out:
        note = "timed out"
    elif result.code != 0:
        note = f"exit {result.code}"
    elif not counts:
        note = "reported no work: failing closed"
    elif work < check.min_work:
        note = f"did {work} of at least {check.min_work}: failing closed"
    else:
        return Outcome(check.name, True, work, "ok", result.out)
    return Outcome(check.name, False, work, note, result.out)


def run_checks(
    config: Config, tree: Path, base: str, only: Sequence[str] = (), timeout: float = 900
) -> list[Outcome]:
    unknown = set(only) - {check.name for check in config.gate.checks}
    if unknown:
        raise ValueError(f"no such check: {', '.join(sorted(unknown))}")
    outcomes = []
    for check in config.gate.checks:
        if only and check.name not in only:
            continue
        result = run(fill(check.run, base=base), tree, tree_env(tree), timeout)
        outcomes.append(judge(check, result))
    return outcomes


def exact(git: Git, sha: str) -> None:
    """Refuse to test anything but this commit, untouched."""
    head = git("rev-parse", "HEAD")
    if head != sha:
        raise RuntimeError(f"asked to gate {sha} but HEAD is {head}")
    dirty = git("status", "--porcelain")
    if dirty:
        raise RuntimeError(f"the tree differs from {sha}:\n{dirty}")


def merge_base(git: Git, main: str) -> str:
    for ref in (f"refs/remotes/origin/{main}", f"refs/sluice/seen/{main}", main):
        if git.ok("rev-parse", "--verify", "--quiet", ref):
            return git("merge-base", ref, "HEAD")
    raise RuntimeError(f"cannot find {main} to compare with")
