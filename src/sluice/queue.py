"""The merge queue: the only thing that writes to main.

One cycle: plan a batch, chain it onto main, gate that exact commit, then either move main to
the commit that was tested or bisect, bounce the fault and land the green prefix.

`steps` is a generator that yields before every outside effect. Production drains it. The
simulator (tests/test_queue_sim.py) interleaves it with other actors and kills it at any yield,
so what is tested under faults is this code and not a model of it.
"""

from collections.abc import Iterator, Sequence
from dataclasses import dataclass, field
from typing import Any, Protocol

from sluice.batch import Submission, plan
from sluice.bisect import GateUnavailable, Verdict, first_red

Event = dict[str, Any]


@dataclass(frozen=True)
class Bounce:
    submission: Submission
    reason: str


@dataclass(frozen=True)
class Chain:
    """Submissions replayed one by one onto base. commits[i] holds submissions[0..i].

    The chain stops early at a submission that conflicts with an earlier one in the batch: that
    one simply waits, since the earlier one may never land. Only a submission that conflicts
    with base itself is rejected.
    """

    base: str
    submissions: tuple[Submission, ...]
    commits: tuple[str, ...]
    rejected: Bounce | None = None


class Remote(Protocol):
    def main(self) -> str: ...

    def waiting(self) -> Sequence[Submission]: ...

    def admit(self, submission: Submission) -> str | None:
        """A reason to refuse it, or None."""

    def chain(self, base: str, batch: Sequence[Submission]) -> Chain: ...

    def commit(
        self,
        expected: str,
        new: str,
        landed: Sequence[Submission],
        bounced: Sequence[Bounce],
        events: Sequence[Event],
    ) -> bool:
        """Move main, retire and bounce submissions and append to the ledger, all or nothing.

        Returns False, having changed nothing, if main is no longer `expected`.
        """


class Gate(Protocol):
    def verdict(self, sha: str) -> Verdict: ...


class LineStopped(Exception):
    """main itself is red. Nothing may land until a person or a fix gets it green again."""


@dataclass
class Queue:
    remote: Remote
    gate: Gate
    core: Sequence[str]
    max_batch: int = 3
    gate_retries: int = 1
    known: dict[str, Verdict] = field(default_factory=dict)
    gate_runs: int = 0

    def check(self, sha: str) -> Verdict:
        """Verdict for one exact commit. Green and red are remembered, no answer never is."""
        if sha in self.known:
            return self.known[sha]
        for _ in range(self.gate_retries + 1):
            self.gate_runs += 1
            verdict = self.gate.verdict(sha)
            if verdict is not Verdict.ERROR:
                self.known[sha] = verdict
                return verdict
        return Verdict.ERROR

    def steps(self) -> Iterator[str]:
        yield "read"
        base = self.remote.main()
        waiting = self.remote.waiting()

        refused: list[Bounce] = []
        admitted: list[Submission] = []
        for submission in waiting:
            reason = self.remote.admit(submission)
            if reason is None:
                admitted.append(submission)
            else:
                refused.append(Bounce(submission, reason))
        if refused:
            yield "refuse"
            self.finish(base, base, [], refused)
            return

        batch = plan(admitted, self.core, self.max_batch)
        if not batch:
            return
        chain = self.remote.chain(base, batch)
        if chain.rejected:
            yield "conflict"
            self.finish(base, base, [], [chain.rejected])
            return

        yield "gate"
        tip = chain.commits[-1]
        verdict = self.check(tip)
        if verdict is Verdict.ERROR:
            raise GateUnavailable(f"no verdict for {tip}")
        if verdict is Verdict.GREEN:
            yield "land"
            self.finish(base, tip, chain.submissions, [])
            return

        yield "bisect"
        bad = first_red(len(chain.commits), lambda k: self.check(chain.commits[k - 1]))
        if bad == 1:
            # Nothing green sits below the suspect except main, so make sure main is green.
            verdict = self.check(base)
            if verdict is Verdict.ERROR:
                raise GateUnavailable(f"no verdict for main at {base}")
            if verdict is Verdict.RED:
                raise LineStopped(f"main is red at {base}")
        green = chain.commits[bad - 2] if bad > 1 else base
        fault = Bounce(chain.submissions[bad - 1], f"gate red at {chain.commits[bad - 1]}")
        yield "land"
        self.finish(base, green, chain.submissions[: bad - 1], [fault])

    def finish(
        self, base: str, new: str, landed: Sequence[Submission], bounced: Sequence[Bounce]
    ) -> bool:
        if new != base and self.known.get(new) is not Verdict.GREEN:
            raise AssertionError(f"refusing to land {new}: this exact commit was not seen green")
        events: list[Event] = [
            {"event": "landed", "id": s.id, "submission": s.sha, "base": base, "main": new}
            for s in landed
        ]
        events += [
            {"event": "bounced", "id": b.submission.id, "submission": b.submission.sha,
             "base": base, "reason": b.reason}
            for b in bounced
        ]
        return self.remote.commit(base, new, landed, bounced, events)

    def cycle(self) -> None:
        for _ in self.steps():
            pass

    def drain(self, max_cycles: int = 1000) -> int:  # equivalent: any large number
        """Run until nothing waits. Returns the number of cycles used."""
        for cycle in range(max_cycles):
            if not self.remote.waiting():
                return cycle
            self.cycle()
        raise RuntimeError(f"still not empty after {max_cycles} cycles")
