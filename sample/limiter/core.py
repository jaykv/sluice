"""The arithmetic of the limiter (GCRA): pure integer functions, proved in proofs/limiter.py.

A key's whole state is one integer, `tat`: the tick at which its bucket is full again. Using
integers means no refill is ever lost to rounding.
"""


def decide(tat: int, now: int, interval: int, limit: int) -> tuple[bool, int]:
    """Admit one request? Returns the answer and the key's next state.

    `interval` is ticks per request. `limit` is interval times the burst size.
    """
    after = max(tat, now) + interval
    if after - now > limit:
        return (False, tat)
    return (True, after)


def retry_after(tat: int, now: int, interval: int, limit: int) -> int:
    """Ticks until `decide` would say yes. 0 means now."""
    return max(0, tat + interval - limit - now)
