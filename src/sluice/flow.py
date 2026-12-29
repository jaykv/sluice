"""One task: two blinded builders, two blinded reviewers, four different models.

  build    each builder works alone in a copy of main with no history and no remote
  check    the machine goes first: a candidate that fails the quick checks is not reviewed
  review   each reviewer gets the candidates as X and Y, in an order of its own
  repro    a finding blocks only if its repro fails here, twice, in a clean copy
  choose   the better clean candidate becomes one signed commit on submit/<task>

A builder is never told there is another one. A reviewer never learns who built what, or that
someone else is reviewing. After the last round an unsettled task goes to the coordinator.
"""

import json
import random
import re
import tomllib
from collections.abc import Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from sluice import attest
from sluice.checks import run_checks
from sluice.config import Agent, Config
from sluice.git import Git, remove, scratch
from sluice.proc import agent_env, fill, run, tree_env
from sluice.prompts import BUILD, FIX, REVIEW

NEUTRAL = "candidate <candidate@sluice.invalid>"
SIGNATURE = re.compile(r"co-authored-by:|(generated|written|made|built) (by|with) \W*[A-Z]", re.I)
TASK_ID = re.compile(r"[a-z0-9][a-z0-9-]*")


class TaskError(Exception):
    pass


@dataclass(frozen=True)
class Task:
    id: str
    title: str
    project: str
    goal: str
    done_when: tuple[str, ...]
    priority: int = 1


def load_task(path: Path) -> Task:
    raw = tomllib.loads(path.read_text(encoding="utf-8"))
    if not TASK_ID.fullmatch(path.stem):
        raise TaskError(f"task file names are lowercase words and dashes: {path.name}")
    try:
        raw["done_when"] = tuple(raw["done_when"])
        return Task(id=path.stem, **raw)
    except (KeyError, TypeError) as problem:
        raise TaskError(f"{path.name}: {problem}") from None


@dataclass(frozen=True)
class Repro:
    title: str
    files: tuple[tuple[str, str], ...]
    run: tuple[str, ...]


@dataclass(frozen=True)
class Review:
    findings: dict[str, tuple[Repro, ...]]  # by label
    prefer: str | None


@dataclass
class Candidate:
    role: str
    commit: str
    problems: list[str] = field(default_factory=list)


@dataclass(frozen=True)
class Outcome:
    status: str  # "submitted" or "escalated"
    rounds: int
    reason: str
    commit: str | None
    record: dict[str, Any]


def last_json(text: str) -> Any:
    """The last JSON object in a reply, whatever was said around it."""
    decoder = json.JSONDecoder()
    found = None
    at = text.find("{")
    while at != -1:
        try:
            found, end = decoder.raw_decode(text, at)
        except json.JSONDecodeError:
            end = at + 1
        at = text.find("{", end)
    return found


def parse_review(text: str, labels: Sequence[str]) -> Review | None:
    """None if any part is missing. A review we cannot read is not an approval."""
    raw = last_json(text)
    try:
        findings = {}
        for label in labels:
            repros = []
            for item in raw["findings"][label]:
                files = tuple((str(k), str(v)) for k, v in item.get("files", {}).items())
                cmd = tuple(str(part) for part in item.get("run", []))
                repros.append(Repro(str(item["title"]), files, cmd))
            findings[label] = tuple(repros)
        prefer = raw["prefer"]
        return Review(findings, prefer if prefer in labels else None)
    except (AttributeError, KeyError, TypeError):
        return None


def confirmed(repro: Repro, tree: Path, timeout: float) -> bool:
    """Does it show the bug? Exit 1 means yes, 0 no, and anything else is a broken repro."""
    if not repro.run:
        return False
    for path, content in repro.files:
        target = (tree / path).resolve()
        if not target.is_relative_to(tree.resolve()):
            return False
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8")
    env = tree_env(tree, agent_env())
    return all(run(fill(repro.run), tree, env, timeout).code == 1 for _ in range(2))


class Factory:
    def __init__(self, config: Config, secret: bytes, seed: int) -> None:
        config.independent()
        self.config = config
        self.git = Git(config.root)
        self.secret = secret
        self.random = random.Random(seed)
        self.seed = seed

    def _ask(self, agent: Agent, prompt: str, cwd: Path) -> str:
        cmd = fill(agent.cmd, model=agent.model, prompt=prompt)
        timeout = self.config.flow.agent_timeout_minutes * 60
        return run(cmd, cwd, agent_env(), timeout, stdin=prompt).out

    def _build(self, role: str, base: str, start: str, prompt: str) -> Candidate | None:
        """Let a builder edit a copy of `start`. The result is one neutral commit on base."""
        with scratch() as folder:
            work = folder / "project"
            self.git.export(start, work)
            own = Git(work)
            own("init", "--quiet")
            own("add", "--all")
            own("-c", "user.name=base", "-c", "user.email=base@sluice.invalid",
                "commit", "--quiet", "--no-gpg-sign", "-m", "start")
            self._ask(self.config.agents[role], prompt, work)
            remove(work / ".git")
            env = {"GIT_INDEX_FILE": str(folder / "index"),
                   "GIT_DIR": self.git("rev-parse", "--absolute-git-dir")}
            own("add", "--all", env=env)
            tree = own("write-tree", env=env)
        if tree == self.git.tree(base):
            return None
        date = self.git("log", "-1", "--format=%aI", base)
        return Candidate(role, self.git.commit_tree(tree, base, "candidate", NEUTRAL, date))

    def _precheck(self, candidate: Candidate, base: str) -> None:
        added = [line[1:] for line in self.git.lines("diff", base, candidate.commit)
                 if line.startswith("+") and not line.startswith("+++")]
        if any(SIGNATURE.search(line) for line in added):
            candidate.problems.append("The change signs its author's name. Remove that line.")
        with self.git.checkout(candidate.commit) as tree:
            for result in run_checks(self.config, tree, base, self.config.flow.quick):
                if not result.ok:
                    tail = "\n".join(result.out.splitlines()[-40:])
                    candidate.problems.append(f"Check `{result.name}`: {result.note}\n{tail}")

    def _review(
        self, role: str, task: Task, base: str, shown: Sequence[tuple[str, Candidate]]
    ) -> dict[str, Any] | None:
        """One reviewer's findings and preference, translated back from labels to commits."""
        with scratch() as packet:
            for label, candidate in shown:
                self.git.export(candidate.commit, packet / label)
                diff = self.git("diff", base, candidate.commit)
                (packet / f"{label}.diff").write_text(diff + "\n", encoding="utf-8")
            labels = [label for label, _ in shown]
            prompt = REVIEW.format(
                goal=task.goal, done_when="\n".join(f"- {item}" for item in task.done_when),
                labels=" and ".join(labels),
                shape=json.dumps({
                    "findings": {label: [{"title": "...", "files": {"repro.py": "..."},
                                          "run": ["python", "repro.py"]}] for label in labels},
                    "prefer": labels[0],
                }),
            )
            review = None
            for _ in range(2):
                review = parse_review(self._ask(self.config.agents[role], prompt, packet), labels)
                if review is not None:
                    break
        if review is None:
            return None
        by_label = dict(shown)
        return {
            "findings": {by_label[k].commit: repros for k, repros in review.findings.items()},
            "prefer": by_label[review.prefer].commit if review.prefer else None,
        }

    def _shows(self, repro: Repro, commit: str) -> bool:
        cmd = tuple("{python}" if part in ("python", "python3") else part for part in repro.run)
        with scratch() as folder:
            self.git.export(commit, folder / "tree")
            timeout = self.config.flow.repro_timeout_seconds
            return confirmed(Repro(repro.title, repro.files, cmd), folder / "tree", timeout)

    def run(self, task: Task, base: str) -> Outcome:
        if task.project not in self.config.projects:
            raise TaskError(f"{task.id} names no known project: {task.project!r}")
        done_when = "\n".join(f"- {item}" for item in task.done_when)
        roles = ("builder_a", "builder_b")
        starts = {role: (base, BUILD.format(goal=task.goal, done_when=done_when))
                  for role in roles}
        record: dict[str, Any] = {"task": task.id, "base": base, "seed": self.seed, "rounds": []}
        reason = ""

        for number in range(1, self.config.flow.max_rounds + 1):
            with ThreadPoolExecutor(2) as pool:
                built = pool.map(lambda r: self._build(r, base, *starts[r]), roles)
                candidates = [c for c in built if c is not None]
            for candidate in candidates:
                self._precheck(candidate, base)
            ready = [c for c in candidates if not c.problems]
            if len(ready) == 2 and ready[0].commit == ready[1].commit:
                twin = ready.pop()  # both wrote the very same change: review it once
                twin.problems = ready[0].problems  # and share what is found
            log: dict[str, Any] = {"candidates": {c.role: c.commit for c in candidates}}
            record["rounds"].append(log)
            votes: list[str | None] = []

            if ready:
                orders = []
                for _ in range(2):
                    order = list(ready)
                    self.random.shuffle(order)
                    orders.append(list(zip("XY", order, strict=False)))
                with ThreadPoolExecutor(2) as pool:
                    reviews = list(pool.map(
                        lambda pair: self._review(pair[0], task, base, pair[1]),
                        zip(("reviewer_1", "reviewer_2"), orders, strict=True),
                    ))
                if any(review is None for review in reviews):
                    record["reason"] = "a reviewer gave no readable review"
                    return Outcome("escalated", number, record["reason"], None, record)
                self._weigh([r for r in reviews if r is not None], ready, log)
                votes = [r["prefer"] for r in reviews if r is not None]

            clean = [c for c in ready if not c.problems]
            log["blocked"] = {c.role: c.problems for c in candidates if c.problems}
            if clean:
                winner = self._choose(clean, votes, base)
                log["winner"] = winner.role
                commit = self._submit(task, winner, base, number)
                return Outcome("submitted", number, "", commit, record)
            reason = "both builders changed nothing" if not candidates else "no clean candidate"
            starts = {role: (base, BUILD.format(goal=task.goal, done_when=done_when))
                      for role in roles}
            for candidate in candidates:
                starts[candidate.role] = (candidate.commit, FIX.format(
                    goal=task.goal, done_when=done_when,
                    problems="\n\n".join(candidate.problems)))
        record["reason"] = reason
        return Outcome("escalated", self.config.flow.max_rounds, reason, None, record)

    def _weigh(
        self, reviews: Sequence[dict[str, Any]], ready: Sequence[Candidate], log: dict[str, Any]
    ) -> None:
        """Only live repros count, and a repro that holds for one candidate is tried on all."""
        live: list[Repro] = []
        claimed = 0
        for review in reviews:
            for commit, repros in review["findings"].items():
                claimed += len(repros)
                live += [r for r in repros if r not in live and self._shows(r, commit)]
        log["findings"] = {"claimed": claimed, "live": [repro.title for repro in live]}
        for candidate in ready:
            for repro in live:
                if self._shows(repro, candidate.commit):
                    files = "\n".join(f"--- {name}\n{text}" for name, text in repro.files)
                    candidate.problems.append(
                        f"{repro.title}\nThis fails: {' '.join(repro.run)}\n{files}"
                    )

    def _choose(
        self, clean: Sequence[Candidate], votes: Sequence[str | None], base: str
    ) -> Candidate:
        """Most votes, then the smaller diff, then a seeded coin."""
        def size(candidate: Candidate) -> int:
            return len(self.git("diff", "--unified=0", base, candidate.commit).splitlines())

        return min(clean, key=lambda c: (-votes.count(c.commit), size(c), self.random.random()))

    def _submit(self, task: Task, winner: Candidate, base: str, rounds: int) -> str:
        tree = self.git.tree(winner.commit)
        trailers = {
            "Sluice-Task": task.id, "Sluice-Project": task.project,
            "Sluice-Priority": str(task.priority), "Sluice-Rounds": str(rounds),
        }
        trailers[attest.SEAL] = attest.sign(self.secret, tree, base, trailers)
        lines = "\n".join(f"{name}: {value}" for name, value in trailers.items())
        message = f"{task.title}\n\n{task.goal.strip()}\n\n{lines}\n"
        now = datetime.now(UTC).isoformat(timespec="seconds")  # the queue lands oldest first
        commit = self.git.commit_tree(tree, base, message, NEUTRAL, now)
        self.git("push", "--quiet", "--force", self.config.queue.remote,
                 f"{commit}:refs/heads/submit/{task.id}")
        return commit
