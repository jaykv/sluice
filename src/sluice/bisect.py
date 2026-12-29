"""Find the boundary between a green prefix and a red one in O(log N) gate runs.

`probe` is proved in proofs/queue.py for every pair of integers: it always lands strictly
inside the open interval, and always at least halves it. The search below relies on both.
"""

from collections.abc import Callable
from enum import Enum


class Verdict(Enum):
    GREEN = "green"
    RED = "red"
    ERROR = "error"  # the gate did not answer. Never treated as green, never blamed on a change.


class GateUnavailable(Exception):
    """The gate gave no verdict, so nothing may land and nobody may be blamed."""


def probe(low: int, high: int) -> int:
    return low + (high - low) // 2


def first_red(count: int, verdict_of: Callable[[int], Verdict]) -> int:
    """Smallest red boundary k in 1..count, given prefix 0 is green and prefix `count` is red.

    `verdict_of(k)` gates the first k changes. The result is a real boundary even when changes
    interact: prefix k-1 was seen green (or is the base) and prefix k was seen red.
    """
    if count < 1:
        raise ValueError("bisect needs at least one change")
    low, high = 0, count
    while high - low > 1:
        middle = probe(low, high)
        verdict = verdict_of(middle)
        if verdict is Verdict.ERROR:
            raise GateUnavailable(f"no verdict for prefix {middle}")
        if verdict is Verdict.GREEN:
            low = middle
        else:
            high = middle
    return high
