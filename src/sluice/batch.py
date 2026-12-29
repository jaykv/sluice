"""Decide which submissions go through the gate together."""

from collections.abc import Sequence
from dataclasses import dataclass
from fnmatch import fnmatchcase


@dataclass(frozen=True)
class Submission:
    id: str
    sha: str
    project: str
    paths: tuple[str, ...]
    priority: int = 1  # 0 is most urgent


def touches(paths: Sequence[str], globs: Sequence[str]) -> bool:
    """`*` crosses directories here, so `src/*` covers everything under src."""
    return any(fnmatchcase(path, glob) for path in paths for glob in globs)


def plan(waiting: Sequence[Submission], core: Sequence[str], max_batch: int) -> list[Submission]:
    """Next batch, most urgent first and oldest first within a priority.

    A core change lands alone: when it breaks something there is nobody else to suspect.
    It is never skipped over, so a stream of small changes cannot starve it.
    """
    if max_batch < 1:
        raise ValueError("max_batch must be at least 1")
    ordered = sorted(waiting, key=lambda s: s.priority)  # stable: keeps arrival order
    batch: list[Submission] = []
    for submission in ordered:
        if touches(submission.paths, core):
            return batch or [submission]
        batch.append(submission)
        if len(batch) == max_batch:
            break
    return batch
