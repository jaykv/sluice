"""The real queue, against a simulated remote, under crashes, flaky gates and rival writers."""

import random
import unittest
from collections.abc import Iterator, Sequence
from dataclasses import dataclass, field

from sluice.batch import Submission, touches
from sluice.bisect import GateUnavailable, Verdict
from sluice.queue import Bounce, Chain, Event, LineStopped, Queue
from sluice.sim import Sim, explore

CORE = ("core/*",)
Commit = tuple[str, ...]  # a commit is the list of changes on it


def name(commit: Commit) -> str:
    return "+".join(commit) or "root"


def parse(sha: str) -> Commit:
    return () if sha == "root" else tuple(sha.split("+"))


@dataclass
class World:
    """A remote and a gate in one. `red` names changes, or pairs of changes, that break main."""

    red: set[frozenset[str]] = field(default_factory=set)
    conflicts: set[frozenset[str]] = field(default_factory=set)
    unsigned: set[str] = field(default_factory=set)
    queue: list[Submission] = field(default_factory=list)
    history: list[Commit] = field(default_factory=lambda: [()])
    landings: list[tuple[Commit, Commit]] = field(default_factory=list)
    bounced: dict[str, str] = field(default_factory=dict)
    events: list[Event] = field(default_factory=list)
    gate_silent: Iterator[bool] = field(default_factory=lambda: iter(()))

    def is_red(self, commit: Commit) -> bool:
        return any(broken <= set(commit) for broken in self.red)

    def main(self) -> str:
        return name(self.history[-1])

    def waiting(self) -> Sequence[Submission]:
        return list(self.queue)

    def admit(self, submission: Submission) -> str | None:
        return "unsigned" if submission.id in self.unsigned else None

    def chain(self, base: str, batch: Sequence[Submission]) -> Chain:
        tip, commits = parse(base), []
        for submission in batch:
            if any(pair <= {*tip, submission.id} for pair in self.conflicts):
                if commits:
                    break
                return Chain(base, (), (), Bounce(submission, "conflict"))
            tip = (*tip, submission.id)
            commits.append(name(tip))
        return Chain(base, tuple(batch[: len(commits)]), tuple(commits))

    def commit(
        self,
        expected: str,
        new: str,
        landed: Sequence[Submission],
        bounced: Sequence[Bounce],
        events: Sequence[Event],
    ) -> bool:
        if self.main() != expected:
            return False
        if new != expected:
            self.landings.append((self.history[-1], parse(new)))
            self.history.append(parse(new))
        gone = {s.id for s in landed} | {b.submission.id for b in bounced}
        self.queue = [s for s in self.queue if s.id not in gone]
        self.bounced |= {b.submission.id: b.reason for b in bounced}
        self.events += events
        return True

    def verdict(self, sha: str) -> Verdict:
        if next(self.gate_silent, False):
            return Verdict.ERROR
        return Verdict.RED if self.is_red(parse(sha)) else Verdict.GREEN


def sub(id: str, core: bool = False) -> Submission:
    return Submission(id, f"sha-{id}", "feature", ("core/x" if core else "app/x",))


def broken(*groups: str) -> set[frozenset[str]]:
    return {frozenset(group) for group in groups}


class OneCycle(unittest.TestCase):
    def drain(self, world: World, ids: str) -> Queue:
        world.queue = [sub(c) for c in ids]
        queue = Queue(world, world, CORE)
        queue.drain()
        return queue

    def test_a_green_batch_lands_with_one_gate_run(self) -> None:
        world = World()
        queue = self.drain(world, "abc")
        self.assertEqual(world.main(), "a+b+c")
        self.assertEqual(queue.gate_runs, 1)
        self.assertEqual([e["event"] for e in world.events], ["landed"] * 3)

    def test_the_fault_bounces_and_the_rest_land(self) -> None:
        for fault, rest in (("a", "b+c"), ("b", "a+c"), ("c", "a+b")):
            world = World(red=broken(fault))
            self.drain(world, "abc")
            self.assertEqual(world.main(), rest)
            self.assertEqual(list(world.bounced), [fault])

    def test_two_changes_that_only_break_together(self) -> None:
        world = World(red=broken("ac"))
        self.drain(world, "abc")
        self.assertEqual(world.main(), "a+b")
        self.assertEqual(world.bounced["c"], "gate red at a+b+c")

    def test_a_conflict_inside_a_batch_waits_for_its_turn(self) -> None:
        world = World(red=broken("a"), conflicts=broken("ab"))
        self.drain(world, "ab")
        self.assertEqual(world.main(), "b", "b only conflicted with a, which never landed")

    def test_a_conflict_with_main_bounces(self) -> None:
        world = World(conflicts=broken("ab"))
        self.drain(world, "ab")
        self.assertEqual((world.main(), world.bounced), ("a", {"b": "conflict"}))

    def test_unsigned_work_never_reaches_the_gate(self) -> None:
        world = World(unsigned={"a"})
        queue = self.drain(world, "a")
        self.assertEqual((world.main(), queue.gate_runs), ("root", 0))
        self.assertEqual(world.bounced, {"a": "unsigned"})

    def test_a_silent_gate_lands_nothing_and_blames_nobody(self) -> None:
        world = World(gate_silent=iter([True] * 9))
        with self.assertRaises(GateUnavailable):
            self.drain(world, "ab")
        self.assertEqual((world.main(), world.bounced, len(world.queue)), ("root", {}, 2))

    def test_one_silent_run_is_retried(self) -> None:
        world = World(gate_silent=iter([True]))
        self.assertEqual(self.drain(world, "a").gate_runs, 2)
        self.assertEqual(world.main(), "a")

    def test_a_silent_gate_is_asked_twice_and_no_more(self) -> None:
        queue = Queue(World(), World(gate_silent=iter([True] * 9)), CORE)
        self.assertIs(queue.check("a"), Verdict.ERROR)
        self.assertEqual(queue.gate_runs, 2)

    def test_a_verdict_is_remembered(self) -> None:
        queue = Queue(World(), World(red=broken("b")), CORE)
        for _ in range(2):
            self.assertIs(queue.check("a"), Verdict.GREEN)
            self.assertIs(queue.check("b"), Verdict.RED)
        self.assertEqual(queue.gate_runs, 2)

    def test_drain_counts_cycles_and_gives_up_in_the_end(self) -> None:
        world = World(queue=[sub("a", core=True), sub("b", core=True)])
        self.assertEqual(Queue(world, world, CORE).drain(max_cycles=3), 2)
        world = World(queue=[sub("a", core=True), sub("b", core=True)])
        with self.assertRaises(RuntimeError):
            Queue(world, world, CORE).drain(max_cycles=1)

    def test_a_red_main_stops_the_line(self) -> None:
        world = World(red=broken("x"), history=[("x",)])
        with self.assertRaises(LineStopped):
            self.drain(world, "a")
        self.assertEqual(world.bounced, {}, "a is innocent")

    def test_refuses_to_land_a_commit_nobody_saw_green(self) -> None:
        with self.assertRaises(AssertionError):
            Queue(World(), World(), CORE).finish("root", "a", [sub("a")], [])

    def test_an_empty_queue_does_nothing(self) -> None:
        world = World()
        self.assertEqual(list(Queue(world, world, CORE).steps()), ["read"])


def factory(seed: int) -> Sim:
    """Agents submit while the queue lands, crashes, restarts and races a rival writer."""
    sim = Sim(seed)
    dice: random.Random = sim.random
    ids = "abcdefgh"
    pairs = [frozenset(dice.sample(ids, 2)) for _ in range(2)]
    world = World(
        red={frozenset(dice.choice(ids)), pairs[0]},
        conflicts={pairs[1]},
        unsigned={dice.choice(ids)},
        gate_silent=iter([dice.random() < 0.15 for _ in range(60)]),
    )
    sent: set[str] = set()

    def agent(mine: str) -> Iterator[str]:
        for id in mine:
            yield f"submit {id}"
            world.queue.append(sub(id, core=dice.random() < 0.25))
            sent.add(id)

    def rival() -> Iterator[str]:
        """Someone breaks the rules and pushes to main by hand."""
        yield "push to main"
        world.history.append((*world.history[-1], "R"))

    def keeper() -> Iterator[str]:
        """Runs the queue. Sometimes the process dies between two steps and starts again."""
        while len(sent) < len(ids) or world.queue:
            queue = Queue(world, world, CORE)  # a restart forgets every verdict
            for _ in range(dice.randrange(1, 4)):
                steps = queue.steps()
                try:
                    for step in steps:
                        yield step
                        if dice.random() < 0.1:
                            yield "crash"
                            break
                except GateUnavailable:
                    yield "gate silent"

    def main_is_green() -> None:
        assert not world.is_red(world.history[-1]), f"red commit on main: {world.main()}"

    def main_only_grows() -> None:
        for before, after in world.landings:
            assert after[: len(before)] == before, "history was rewritten"
            assert 1 <= len(after) - len(before) <= 3, "batch too large"

    def nothing_is_lost() -> None:
        held = {s.id for s in world.queue} | set(world.bounced) | set(world.history[-1])
        assert sent <= held, f"lost {sent - held}"

    def no_double_landing() -> None:
        landed = world.history[-1]
        assert len(landed) == len(set(landed)), f"landed twice: {landed}"

    def unsigned_never_lands() -> None:
        assert world.unsigned.isdisjoint(world.history[-1]), "unsigned work landed"

    def core_lands_alone() -> None:
        for before, after in world.landings:
            new = after[len(before):]
            assert len(new) == 1 or not any(id in cores for id in new), f"core shared {new}"

    cores: set[str] = set()

    def note_cores() -> None:
        cores.update(s.id for s in world.queue if touches(s.paths, CORE))

    sim.invariants = [note_cores, main_is_green, main_only_grows, nothing_is_lost,
                      no_double_landing, unsigned_never_lands, core_lands_alone]
    sim.spawn("agent-1", agent(ids[:4]))
    sim.spawn("agent-2", agent(ids[4:]))
    sim.spawn("rival", rival())
    sim.spawn("queue", keeper())
    return sim


class UnderFire(unittest.TestCase):
    def test_every_invariant_holds_for_every_seed(self) -> None:
        self.assertGreater(explore(range(300), factory), 300 * 10)

    def test_a_seed_replays_byte_for_byte(self) -> None:
        runs = [factory(7), factory(7), factory(8)]
        for sim in runs:
            sim.run()
        self.assertEqual(runs[0].trace, runs[1].trace)
        self.assertEqual(runs[0].digest(), runs[1].digest())
        self.assertNotEqual(runs[0].digest(), runs[2].digest())
