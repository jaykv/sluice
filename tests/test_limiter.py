import unittest
from collections.abc import Callable, Iterator

from sample.limiter import Limiter, MemoryStore, decide, retry_after
from sluice.sim import InvariantBroken, Sim, explore


class Arithmetic(unittest.TestCase):
    def test_decide(self) -> None:
        self.assertEqual(decide(0, 0, 10, 30), (True, 10))
        self.assertEqual(decide(20, 0, 10, 30), (True, 30))
        self.assertEqual(decide(21, 0, 10, 30), (False, 21))
        self.assertEqual(decide(5, 100, 10, 30), (True, 110))

    def test_retry_after(self) -> None:
        self.assertEqual(retry_after(30, 0, 10, 30), 10)
        self.assertEqual(retry_after(30, 9, 10, 30), 1)
        self.assertEqual(retry_after(30, 10, 10, 30), 0)
        self.assertEqual(retry_after(0, 500, 10, 30), 0)


class OneCaller(unittest.TestCase):
    def setUp(self) -> None:
        self.store = MemoryStore()
        self.limiter = Limiter(self.store, interval=10, burst=3)

    def test_burst_then_one_per_interval(self) -> None:
        self.assertEqual([self.limiter.allow("k", 0) for _ in range(4)], [True] * 3 + [False])
        self.assertEqual(self.limiter.retry_after("k", 0), 10)
        self.assertFalse(self.limiter.allow("k", 9))
        self.assertTrue(self.limiter.allow("k", 10))
        self.assertFalse(self.limiter.allow("k", 10))

    def test_keys_are_separate(self) -> None:
        for _ in range(3):
            self.limiter.allow("a", 0)
        self.assertTrue(self.limiter.allow("b", 0))
        self.assertEqual(self.limiter.retry_after("never seen", 0), 0)

    def test_sweep_forgets_only_full_buckets(self) -> None:
        self.limiter.allow("old", 0)
        self.limiter.allow("new", 5)
        self.assertEqual(self.limiter.sweep(["old", "new", "missing"], 12, slack=2), 1)
        self.assertEqual(self.store.data, {"new": 15})
        self.assertEqual(self.limiter.sweep(["new"], 14, slack=0), 0)

    def test_sweep_does_not_count_a_lost_race(self) -> None:
        self.limiter.allow("k", 0)
        self.store.swap = lambda *_: False  # type: ignore[method-assign]
        self.assertEqual(self.limiter.sweep(["k"], 100, slack=0), 0)

    def test_refuses_nonsense(self) -> None:
        for interval, burst in ((0, 1), (1, 0)):
            with self.assertRaises(ValueError):
                Limiter(self.store, interval, burst)
        Limiter(self.store, 1, 1)

    def test_swap_compares_first(self) -> None:
        self.assertTrue(self.store.swap("k", None, 1))
        self.assertIs(self.store.swap("k", None, 2), False)
        self.assertFalse(self.store.swap("k", 2, None))
        self.assertTrue(self.store.swap("k", 1, None))
        self.assertIsNone(self.store.get("k"))


class Racy(Limiter):
    """The classic mistake: read, decide, write, with no check that nothing changed."""

    def steps(self, key: str, now: int) -> Iterator[bool | None]:
        old = self.store.get(key)
        yield None
        allowed, new = decide(old if old is not None else now, now, self.interval, self.limit)
        self.store.swap(key, self.store.get(key), new)
        yield allowed


def crowd(kind: type[Limiter], seed: int, careful: bool = True) -> Sim:
    """Several callers and a sweeper share one key. A careless sweeper allows no slack."""
    sim = Sim(seed)
    limiter = kind(MemoryStore(), interval=10, burst=2)
    admitted: list[int] = []
    running: list[int] = []

    def caller() -> Iterator[str]:
        for _ in range(4):
            now = sim.now
            running.append(now)
            for answer in limiter.steps("k", now):
                if answer:
                    admitted.append(now)
                yield f"asked at {now}: {answer}"
            running.remove(now)

    def sweeper() -> Iterator[str]:
        for _ in range(5):
            slack = sim.now - min(running, default=sim.now) if careful else 0
            yield f"swept {limiter.sweep(['k'], sim.now, slack)}"

    def never_over_the_limit() -> None:
        times = sorted(admitted)
        for i, start in enumerate(times):
            for j in range(i, len(times)):
                most = 2 + (times[j] - start) // 10
                assert j - i + 1 <= most, f"{j - i + 1} admitted in {times[j] - start} ticks"

    sim.invariants.append(never_over_the_limit)
    for number in range(4):
        sim.spawn(f"caller-{number}", caller())
    sim.spawn("sweeper", sweeper())
    return sim


def failing_seed(build: Callable[[int], Sim]) -> int | None:
    for seed in range(200):
        try:
            build(seed).run()
        except InvariantBroken:
            return seed
    return None


class ManyCallers(unittest.TestCase):
    def test_the_limit_holds_under_every_schedule(self) -> None:
        explore(range(200), lambda seed: crowd(Limiter, seed))

    def test_the_simulator_catches_the_classic_race_and_replays_it(self) -> None:
        seed = failing_seed(lambda seed: crowd(Racy, seed))
        assert seed is not None
        first, second = crowd(Racy, seed), crowd(Racy, seed)
        for sim in (first, second):
            with self.assertRaises(InvariantBroken):
                sim.run()
        self.assertEqual(first.digest(), second.digest())

    def test_sweeping_with_no_slack_is_a_real_bug(self) -> None:
        """Found by the simulator in the first version of this file."""
        self.assertIsNotNone(failing_seed(lambda seed: crowd(Limiter, seed, careful=False)))
