"""Why the bisect ends, and ends in O(log N) steps."""

import z3

from sluice.bisect import probe
from sluice.prove import Claim, Symbolic

low, high = z3.Ints("low high")
middle = Symbolic(probe)(low, high)
gap = (high - low > 1,)

CLAIMS = [
    Claim("the probe is strictly inside the range", gap, z3.And(low < middle, middle < high)),
    Claim("either answer leaves at most half the range, rounded up", gap,
          z3.And(2 * (middle - low) <= high - low + 1, 2 * (high - middle) <= high - low + 1)),
]
