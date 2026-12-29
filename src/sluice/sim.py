"""Deterministic simulation. One seed fixes every interleaving, delay and fault.

Actors are generators that yield wherever another actor could run. The scheduler picks the next
one from a seeded generator, so a failing seed replays the same run, byte for byte.
"""

import hashlib
import random
from collections.abc import Callable, Iterable, Iterator
from dataclasses import dataclass, field


class InvariantBroken(AssertionError):
    pass


@dataclass
class Sim:
    seed: int
    now: int = 0
    trace: list[str] = field(default_factory=list)
    actors: dict[str, Iterator[object]] = field(default_factory=dict)
    invariants: list[Callable[[], None]] = field(default_factory=list)

    def __post_init__(self) -> None:
        self.random = random.Random(self.seed)

    def spawn(self, name: str, actor: Iterator[object]) -> None:
        self.actors[name] = actor

    def log(self, line: str) -> None:
        self.trace.append(f"{self.now} {line}")

    def kill(self, name: str) -> None:
        """Crash an actor between two of its steps. It gets no chance to clean up its work."""
        self.actors.pop(name)
        self.log(f"{name} killed")

    def run(self, max_steps: int = 10_000) -> int:
        """Run until every actor finishes. Checks every invariant after every step."""
        steps = 0
        while self.actors:
            if steps == max_steps:
                raise InvariantBroken(f"seed {self.seed}: not finished after {max_steps} steps")
            steps += 1
            self.now += self.random.randrange(3)
            name = self.random.choice(sorted(self.actors))
            try:
                self.log(f"{name} {next(self.actors[name])}")
            except StopIteration:
                self.actors.pop(name, None)
                self.log(f"{name} done")
            for invariant in self.invariants:
                try:
                    invariant()
                except AssertionError as broken:
                    raise InvariantBroken(f"seed {self.seed}, step {steps}: {broken}") from broken
        return steps

    def digest(self) -> str:
        return hashlib.sha256("\n".join(self.trace).encode()).hexdigest()


def explore(seeds: Iterable[int], build: Callable[[int], Sim]) -> int:
    """Run one simulation per seed. Returns the total number of steps taken."""
    total = 0
    for seed in seeds:
        total += build(seed).run()
    return total
