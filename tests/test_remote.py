"""The queue's git side, on real repositories."""

import unittest

from sluice import attest, audit
from sluice.batch import Submission
from sluice.bisect import Verdict
from sluice.git import Git, scratch
from sluice.queue import Bounce, Queue
from sluice.remote import GitRemote
from tests.helpers import config, repository, save

SECRET = b"k" * 32


class Green:
    def verdict(self, sha: str) -> Verdict:
        return Verdict.GREEN


class OnGit(unittest.TestCase):
    def setUp(self) -> None:
        space = scratch()
        self.folder = space.__enter__()
        self.addCleanup(space.__exit__, None, None, None)
        text = (config().root / "sluice.toml").read_text(encoding="utf-8")
        self.git = repository(self.folder / "work", {"sluice.toml": text, "sample/a": "1\n"})
        self.bare = self.folder / "remote.git"
        self.git("init", "--quiet", "--bare", "-b", "main", str(self.bare))
        self.git("remote", "add", "origin", str(self.bare))
        self.git("push", "--quiet", "origin", "main")
        self.base = self.git("rev-parse", "HEAD")
        from sluice.config import load
        self.remote = GitRemote(load(self.git.root), SECRET)

    def submit(self, id: str, files: dict[str, str], project: str = "feature",
               secret: bytes = SECRET, priority: str = "1") -> str:
        self.git("checkout", "--quiet", "--detach", self.base)
        draft = save(self.git, files, "draft")
        tree = self.git.tree(draft)
        trailers = {"Sluice-Task": id, "Sluice-Project": project, "Sluice-Priority": priority,
                    "Sluice-Rounds": "1"}
        trailers[attest.SEAL] = attest.sign(secret, tree, self.base, trailers)
        message = f"{id}\n\n" + "\n".join(f"{k}: {v}" for k, v in trailers.items()) + "\n"
        date = self.git("log", "-1", "--format=%aI", draft)
        sha = self.git.commit_tree(tree, self.base, message, "t <t@t.invalid>", date)
        self.git("push", "--quiet", "--force", "origin", f"{sha}:refs/heads/submit/{id}")
        return sha

    def waiting(self) -> dict[str, Submission]:
        return {s.id: s for s in self.remote.waiting()}

    def refusal(self, id: str) -> str:
        self.remote.main()
        return self.remote.admit(self.waiting()[id]) or ""

    def test_reads_what_waits(self) -> None:
        sha = self.submit("one", {"sample/b": "x\n"}, priority="0")
        found = self.waiting()["one"]
        self.assertEqual((found.sha, found.project, found.paths, found.priority),
                         (sha, "feature", ("sample/b",), 0))
        self.assertEqual(self.refusal("one"), "")

    def test_refuses_unsigned_and_edited_work(self) -> None:
        self.submit("forged", {"sample/b": "x\n"}, secret=b"z" * 32)
        self.assertIn("attestation", self.refusal("forged"))
        sha = self.submit("edited", {"sample/b": "x\n"})
        self.git("checkout", "--quiet", "--detach", sha)
        (self.git.root / "sample/b").write_text("evil\n")
        self.git("commit", "--quiet", "--all", "--amend", "--no-edit")
        self.git("push", "--quiet", "--force", "origin", "HEAD:refs/heads/submit/edited")
        self.assertIn("attestation", self.refusal("edited"))
        promoted = self.git("log", "-1", "--format=%B", sha).replace("Priority: 1", "Priority: 0")
        self.git("commit", "--quiet", "--amend", "-m", promoted)

    def test_refuses_two_commits(self) -> None:
        sha = self.submit("two", {"sample/b": "x\n"})
        self.git("checkout", "--quiet", "--detach", sha)
        save(self.git, {"sample/c": "y\n"}, "extra")
        self.git("push", "--quiet", "--force", "origin", "HEAD:refs/heads/submit/two")
        self.assertIn("not based on main", self.refusal("two"))

    def test_projects_stay_on_their_ground(self) -> None:
        self.submit("stray", {"sample/b": "x\n"}, project="coordinator")
        self.assertIn("coordinator may not touch sample/b", self.refusal("stray"))
        self.submit("who", {"sample/b": "x\n"}, project="nobody")
        self.assertIn("no known project", self.refusal("who"))

    def test_a_weak_token_bounces_workflow_changes(self) -> None:
        self.submit("flow", {".github/workflows/x.yml": "x\n"})
        self.assertEqual(self.refusal("flow"), "")
        self.remote.can_push_workflows = False
        self.assertIn("workflows", self.refusal("flow"))

    def test_lands_the_tested_commit_in_one_line_of_history(self) -> None:
        self.submit("one", {"sample/b": "x\n"})
        self.submit("two", {"sample/c": "y\n"})
        self.submit("clash", {"sample/b": "z\n"})
        Queue(self.remote, Green(), []).drain()
        bare = Git(self.bare)
        self.assertEqual(sorted(e["event"] for e in self.remote.ledger()),
                         ["bounced", "landed", "landed"])
        for line in bare.lines("rev-list", "--parents", "main"):
            self.assertLessEqual(len(line.split()), 2, "a merge commit")
        self.assertEqual(bare.lines("for-each-ref", "refs/heads/submit"), [])
        self.assertEqual(len(bare.lines("for-each-ref", "refs/heads/bounced")), 1)
        main = self.remote.main()
        self.assertEqual(audit.history(self.git, main, self.remote.ledger()), [])

    def test_rebuilding_a_chain_gives_the_same_commit(self) -> None:
        self.submit("one", {"sample/b": "x\n"})
        waiting = self.remote.waiting()
        self.assertEqual(self.remote.chain(self.base, waiting).commits,
                         self.remote.chain(self.base, waiting).commits)

    def test_a_change_already_on_main_bounces(self) -> None:
        self.submit("one", {"sample/b": "x\n"})
        self.submit("same", {"sample/b": "x\n"})
        Queue(self.remote, Green(), [], max_batch=1).drain()
        bounced = [e for e in self.remote.ledger() if e["event"] == "bounced"]
        self.assertIn("changes nothing", bounced[0]["reason"])

    def test_losing_a_race_changes_nothing(self) -> None:
        self.submit("one", {"sample/b": "x\n"})
        base, waiting = self.remote.main(), self.remote.waiting()
        chain = self.remote.chain(base, waiting)
        self.git("checkout", "--quiet", "--detach", self.base)
        rival = save(self.git, {"sample/rival": "r\n"}, "by hand")
        self.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
        event = {"event": "landed", "id": "one", "submission": waiting[0].sha, "base": base}
        self.assertFalse(self.remote.commit(base, chain.commits[-1], waiting, [], [event]))
        self.assertEqual((self.remote.main(), self.remote.ledger()), (rival, []))
        self.assertIn("one", self.waiting())
        Queue(self.remote, Green(), []).drain()
        self.assertEqual(audit.history(self.git, self.remote.main(), self.remote.ledger()), [])

    def test_the_audit_sees_a_push_around_the_queue(self) -> None:
        self.submit("one", {"sample/b": "x\n"})
        Queue(self.remote, Green(), []).drain()
        self.git("checkout", "--quiet", "--detach", self.remote.main())
        stray = save(self.git, {"sample/rival": "r\n"}, "by hand")
        self.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
        found = audit.history(self.git, self.remote.main(), self.remote.ledger())
        self.assertEqual(found, [f"{stray[:12]} was pushed around the queue"])

    def test_a_resubmission_survives_the_bounce_of_the_old_one(self) -> None:
        self.submit("one", {"sample/b": "x\n"})
        old = self.waiting()["one"]
        self.submit("one", {"sample/b": "better\n"})
        self.assertFalse(self.remote.commit(self.base, self.base, [], [Bounce(old, "late")], []))
        self.assertNotEqual(self.waiting()["one"].sha, old.sha)
