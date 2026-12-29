import unittest
from typing import Any

from sluice.bisect import Verdict
from sluice.checks import exact, judge
from sluice.config import Check
from sluice.gates import GitHubGate, judge_jobs
from sluice.git import scratch
from sluice.proc import Result
from tests.helpers import config, repository, save

SHA = "a" * 40
SYSTEMS = ("linux", "macos", "windows")


def jobs(**conclusions: str | None) -> list[dict[str, Any]]:
    return [{"name": f"gate ({system})", "conclusion": end, "head_sha": SHA}
            for system, end in conclusions.items()]


class ThreeSystems(unittest.TestCase):
    def judged(self, found: list[dict[str, Any]]) -> Verdict:
        return judge_jobs(found, SHA, SYSTEMS)

    def test_green_needs_all_three(self) -> None:
        good = jobs(linux="success", macos="success", windows="success")
        self.assertIs(self.judged(good), Verdict.GREEN)
        self.assertIs(self.judged(good[:2]), Verdict.ERROR)
        self.assertIs(self.judged([]), Verdict.ERROR)

    def test_one_failure_is_red(self) -> None:
        bad = jobs(linux="success", macos=None, windows="failure")
        self.assertIs(self.judged(bad), Verdict.RED)

    def test_anything_unclear_is_no_answer(self) -> None:
        for end in ("skipped", "neutral", "cancelled", "timed_out", "action_required", None):
            found = jobs(linux="success", macos="success", windows=end)
            self.assertIs(self.judged(found), Verdict.ERROR, end)

    def test_a_result_for_another_commit_does_not_count(self) -> None:
        found = jobs(linux="success", macos="success", windows="success")
        found[1]["head_sha"] = "b" * 40
        self.assertIs(self.judged(found), Verdict.ERROR)


class ZeroWork(unittest.TestCase):
    check = Check("tests", ("x",), r"Ran (\d+) tests", 5)

    def test_exit_0_is_not_enough(self) -> None:
        cases = {"Ran 5 tests": True, "Ran 4 tests": False, "Ran 0 tests": False, "": False,
                 "all skipped": False, "Ran 3 tests\nRan 2 tests": True}
        for out, ok in cases.items():
            self.assertIs(judge(self.check, Result(0, out)).ok, ok, out)

    def test_work_does_not_excuse_a_failure(self) -> None:
        self.assertFalse(judge(self.check, Result(1, "Ran 50 tests")).ok)
        self.assertFalse(judge(self.check, Result(0, "Ran 50 tests", timed_out=True)).ok)


class ExactCommit(unittest.TestCase):
    def test_refuses_another_commit_or_an_edited_tree(self) -> None:
        with scratch() as folder:
            git = repository(folder / "r", {"a": "1\n"})
            first = git("rev-parse", "HEAD")
            exact(git, first)
            second = save(git, {"a": "2\n"}, "next")
            with self.assertRaises(RuntimeError):
                exact(git, first)
            (git.root / "b").write_text("stray")
            with self.assertRaises(RuntimeError):
                exact(git, second)


class OnGitHub(unittest.TestCase):
    """The gate against a scripted API and a real remote."""

    def ask(self, polls: list[list[dict[str, Any]]], ends: list[dict[str, Any]]) -> Verdict:
        calls: list[str] = []

        def api(path: str, *fields: str, method: str = "GET") -> Any:
            calls.append(f"{method} {path} {' '.join(fields)}")
            if "/jobs" in path:
                return {"jobs": ends}
            if "/runs?" in path:
                return {"workflow_runs": polls.pop(0) if len(polls) > 1 else polls[0]}
            return None

        with scratch() as folder:
            git = repository(folder / "work", {"a": "1\n"})
            git("init", "--quiet", "--bare", str(folder / "remote.git"))
            git("remote", "add", "origin", str(folder / "remote.git"))
            sha = git("rev-parse", "HEAD")
            for end in ends:
                end["head_sha"] = sha
            ours = config()
            gate = GitHubGate(ours, "o/r", api, poll_seconds=0)
            gate.git = git
            verdict = gate.verdict(sha)
            self.assertTrue(any(f"ref=candidate/{sha} inputs[sha]={sha}" in c for c in calls))
            self.assertEqual(git("ls-remote", "origin"), "", "the candidate branch stayed behind")
            return verdict

    def test_waits_for_the_new_run_and_ignores_older_ones(self) -> None:
        old = {"id": 1, "status": "completed", "html_url": "old"}
        new = {"id": 2, "status": "queued", "html_url": "new"}
        polls = [[old], [old], [new, old], [new | {"status": "completed"}, old]]
        good = jobs(linux="success", macos="success", windows="success")
        self.assertIs(self.ask(polls, good), Verdict.GREEN)

    def test_a_missing_system_is_no_answer(self) -> None:
        polls = [[], [{"id": 2, "status": "completed", "html_url": "new"}]]
        self.assertIs(self.ask(polls, jobs(linux="success", macos="success")), Verdict.ERROR)
