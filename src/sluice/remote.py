"""The queue's view of a git remote.

  submit/<id>     one reviewed commit, waiting
  candidate/<sha> a batch being gated
  bounced/<id>    refused or faulty, kept for its builder
  sluice/ledger   append-only history of every landing and bounce

Landing is one atomic push: main moves, submissions retire and the ledger grows together, or
nothing changes. A crash therefore has no half-done state to recover from.
"""

import json
from collections.abc import Sequence

from sluice import attest
from sluice.batch import Submission, touches
from sluice.config import Config
from sluice.git import QUEUE_IDENTITY, Git
from sluice.queue import Bounce, Chain, Event

LEDGER = "sluice/ledger"
SEEN = "refs/sluice/seen"


class GitRemote:
    def __init__(self, config: Config, secret: bytes, can_push_workflows: bool = True) -> None:
        self.git = Git(config.root)
        self.config = config
        self.secret = secret
        self.can_push_workflows = can_push_workflows
        self.name = config.queue.remote

    def _fetch(self) -> None:
        self.git("fetch", "--quiet", "--prune", "--no-tags", self.name, f"+refs/heads/*:{SEEN}/*")

    def _seen(self, branch: str) -> str | None:
        ref = f"{SEEN}/{branch}"
        if not self.git.ok("rev-parse", "--verify", "--quiet", ref):
            return None
        return self.git("rev-parse", ref)

    def main(self) -> str:
        self._fetch()
        sha = self._seen(self.config.queue.main)
        if sha is None:
            raise RuntimeError(f"{self.name} has no {self.config.queue.main} branch")
        return sha

    def waiting(self) -> list[Submission]:
        self._fetch()
        refs = self.git.lines(
            "for-each-ref", "--sort=refname", "--sort=committerdate",
            "--format=%(objectname) %(refname)", f"{SEEN}/submit/",
        )
        found = []
        for line in refs:
            sha, ref = line.split(" ", 1)
            trailers = self.git.trailers(sha)
            paths = self.git.lines("diff-tree", "--no-commit-id", "--name-only", "-r", sha)
            priority = trailers.get("Sluice-Priority", "1")
            found.append(
                Submission(
                    id=ref.removeprefix(f"{SEEN}/submit/"),
                    sha=sha,
                    project=trailers.get("Sluice-Project", ""),
                    paths=tuple(paths),
                    priority=int(priority) if priority.isdigit() else 1,
                )
            )
        return found

    def admit(self, submission: Submission) -> str | None:
        parents = self.git("log", "-1", "--format=%P", submission.sha).split()
        if len(parents) != 1:
            return "must be exactly one commit with one parent"
        main = self._seen(self.config.queue.main)
        assert main is not None
        if not self.git.ok("merge-base", "--is-ancestor", parents[0], main):
            return "is not based on main"
        tree, trailers = self.git.tree(submission.sha), self.git.trailers(submission.sha)
        if not attest.verify(self.secret, tree, parents[0], trailers):
            return "has no valid review attestation"
        project = self.config.projects.get(submission.project)
        if project is None:
            return f"names no known project: {submission.project!r}"
        outside = [p for p in submission.paths if not touches([p], project.may_touch)]
        if outside:
            return f"{submission.project} may not touch {', '.join(outside)}"
        if not self.can_push_workflows and touches(submission.paths, [".github/workflows/*"]):
            return "changes workflows, which this queue's token may not push"
        return None

    def chain(self, base: str, batch: Sequence[Submission]) -> Chain:
        tip = base
        commits: list[str] = []
        for submission in batch:
            commit = self.git.replay(submission.sha, tip)
            reason = None
            if commit is None:
                reason = "conflicts with main"
            elif self.git.tree(commit) == self.git.tree(tip):
                reason = "changes nothing that is not already on main"
            if reason is not None:
                if commits:
                    break
                return Chain(base, (), (), Bounce(submission, reason))
            assert commit is not None
            commits.append(commit)
            tip = commit
        return Chain(base, tuple(batch[: len(commits)]), tuple(commits))

    def ledger(self) -> list[Event]:
        if self._seen(LEDGER) is None:
            return []
        text = self.git("show", f"{SEEN}/{LEDGER}:ledger.jsonl")
        return [json.loads(line) for line in text.splitlines()]

    def _ledger_commit(self, parent: str | None, events: Sequence[Event]) -> str:
        lines = [json.dumps(e, sort_keys=True) for e in [*self.ledger(), *events]]
        blob = self.git("hash-object", "-w", "--stdin", stdin="\n".join(lines) + "\n")
        tree = self.git("mktree", stdin=f"100644 blob {blob}\tledger.jsonl\n")
        name, email = QUEUE_IDENTITY.rstrip(">").split(" <")
        env = {
            "GIT_AUTHOR_NAME": name, "GIT_AUTHOR_EMAIL": email,
            "GIT_COMMITTER_NAME": name, "GIT_COMMITTER_EMAIL": email,
        }
        above = ["-p", parent] if parent else []
        return self.git("commit-tree", tree, *above, "-m", "ledger", env=env)

    def commit(
        self,
        expected: str,
        new: str,
        landed: Sequence[Submission],
        bounced: Sequence[Bounce],
        events: Sequence[Event],
    ) -> bool:
        main, before = self.config.queue.main, self._seen(LEDGER)
        if not self.git.ok("merge-base", "--is-ancestor", expected, new):
            raise AssertionError(f"{new} is not a fast-forward of {expected}")
        ledger = self._ledger_commit(before, events)
        leases = [f"--force-with-lease=refs/heads/{main}:{expected}",
                  f"--force-with-lease=refs/heads/{LEDGER}:{before or ''}"]
        specs = [f"{ledger}:refs/heads/{LEDGER}"]
        if new != expected:
            specs.append(f"{new}:refs/heads/{main}")
        for submission in [*landed, *(b.submission for b in bounced)]:
            ref = f"refs/heads/submit/{submission.id}"
            leases.append(f"--force-with-lease={ref}:{submission.sha}")
            specs.append(f":{ref}")
        for bounce in bounced:
            specs.append(f"+{bounce.submission.sha}:refs/heads/bounced/{bounce.submission.id}")
        done = self.git.ok("push", "--quiet", "--atomic", *leases, self.name, *specs)
        self._fetch()
        if not done and self._seen(main) == expected and self._seen(LEDGER) == before:
            still = {s.id: s.sha for s in self.waiting()}
            if all(still.get(s.id) == s.sha for s in [*landed, *(b.submission for b in bounced)]):
                raise RuntimeError("the remote refused the push though nothing had moved")
        return done
