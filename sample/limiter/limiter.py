"""The limiter itself: many callers, one shared store."""

from collections.abc import Iterator

from sample.limiter.core import decide, retry_after
from sample.limiter.store import Store


class Limiter:
    """At most `burst` requests at once, refilling one every `interval` ticks, per key."""

    def __init__(self, store: Store, interval: int, burst: int) -> None:
        if interval < 1 or burst < 1:
            raise ValueError("interval and burst must be at least 1")
        self.store = store
        self.interval = interval
        self.limit = interval * burst

    def steps(self, key: str, now: int) -> Iterator[bool | None]:
        """Yields None wherever another caller may run, then the answer."""
        while True:
            old = self.store.get(key)
            yield None
            allowed, new = decide(old if old is not None else now, now, self.interval, self.limit)
            if not allowed or self.store.swap(key, old, new):
                yield allowed
                return

    def allow(self, key: str, now: int) -> bool:
        return any(self.steps(key, now))

    def retry_after(self, key: str, now: int) -> int:
        tat = self.store.get(key)
        return 0 if tat is None else retry_after(tat, now, self.interval, self.limit)

    def sweep(self, keys: list[str], now: int, slack: int) -> int:
        """Forget keys whose bucket is full, since absent and full decide alike (proved).

        `slack` is the longest a call to `allow` may take, clock read to write. Without it a slow
        caller whose `now` is already old finds the key missing and gets a burst it had spent.
        """
        gone = 0
        for key in keys:
            tat = self.store.get(key)
            if tat is not None and tat <= now - slack and self.store.swap(key, tat, None):
                gone += 1
        return gone
