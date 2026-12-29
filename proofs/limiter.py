"""What the limiter promises, for every integer."""

import z3

from sample.limiter.core import decide, retry_after
from sluice.prove import Claim, Symbolic

tat, other, now, interval, limit = z3.Ints("tat other now interval limit")
sane = (interval >= 1, limit >= interval)

allowed, after = Symbolic(decide)(tat, now, interval, limit)
wait = Symbolic(retry_after)(tat, now, interval, limit)
later, _ = Symbolic(decide)(tat, now + wait, interval, limit)
sooner, _ = Symbolic(decide)(tat, now + wait - 1, interval, limit)
fresh = Symbolic(decide)(other, now, interval, limit)

CLAIMS = [
    Claim("a refused request costs nothing", sane, z3.Implies(z3.Not(allowed), after == tat)),
    Claim("an admitted request costs at least one interval", sane,
          z3.Implies(allowed, z3.And(after >= tat + interval, after >= now + interval))),
    Claim("no key can borrow past its burst", sane,
          z3.Implies(allowed, after <= now + limit)),
    Claim("after waiting retry_after the request is admitted", sane, later),
    Claim("one tick less is too soon", (*sane, wait > 0), z3.Not(sooner)),
    Claim("retry_after is 0 exactly when the request is admitted", sane, (wait == 0) == allowed),
    Claim("forgetting a full bucket changes no decision", (*sane, tat <= now, other <= now),
          z3.And(allowed == fresh[0], after == fresh[1])),
]
