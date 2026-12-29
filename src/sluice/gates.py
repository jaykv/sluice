"""Two gates: this machine, or GitHub Actions on three systems."""

import json
import subprocess
import time
from collections.abc import Callable, Sequence
from typing import Any

from sluice.bisect import Verdict
from sluice.config import Config
from sluice.git import Git
from sluice.proc import fill, run, tree_env


class LocalGate:
    """Every check, in a clean checkout of the exact commit, on this system only."""

    def __init__(self, config: Config) -> None:
        self.config = config
        self.git = Git(config.root)
        self.last_output = ""

    def verdict(self, sha: str) -> Verdict:
        base = self.git("merge-base", f"refs/sluice/seen/{self.config.queue.main}", sha)
        with self.git.checkout(sha) as tree:
            cmd = fill(["{python}", "-m", "sluice", "check", "--sha", sha, "--base", base])
            result = run(cmd, tree, tree_env(tree), self.config.gate.timeout_minutes * 60)
        self.last_output = result.out
        if result.timed_out:
            return Verdict.ERROR
        return {0: Verdict.GREEN, 1: Verdict.RED}.get(result.code, Verdict.ERROR)


def judge_jobs(jobs: Sequence[dict[str, Any]], sha: str, required: Sequence[str]) -> Verdict:
    """Fail closed: green needs a success from every required system, on this exact commit.

    Only a real failure blames the change. Missing, skipped, cancelled, timed out or run on
    another commit all mean the gate did not answer.
    """
    verdict = Verdict.GREEN
    for system in required:
        mine = [job for job in jobs if job.get("name") == f"gate ({system})"]
        conclusions = [job.get("conclusion") for job in mine if job.get("head_sha") == sha]
        if "failure" in conclusions:
            return Verdict.RED
        if not conclusions or any(conclusion != "success" for conclusion in conclusions):
            verdict = Verdict.ERROR
    return verdict


Api = Callable[..., Any]


def gh_api(path: str, *fields: str, method: str = "GET") -> Any:
    args = ["gh", "api", "-X", method, path]
    for item in fields:
        args += ["-f", item]
    done = subprocess.run(args, capture_output=True, encoding="utf-8")
    if done.returncode != 0:
        raise RuntimeError(f"gh api {path}: {done.stderr.strip() or done.stdout.strip()}")
    return json.loads(done.stdout) if done.stdout.strip() else None


class GitHubGate:
    """Push the exact commit to candidate/<sha>, start the workflow there and read the jobs."""

    def __init__(
        self, config: Config, repository: str, api: Api = gh_api, poll_seconds: float = 10
    ) -> None:
        self.config = config
        self.git = Git(config.root)
        self.repository = repository
        self.api = api
        self.poll_seconds = poll_seconds

    def _runs(self, sha: str) -> list[dict[str, Any]]:
        path = f"repos/{self.repository}/actions/workflows/{self.config.gate.workflow}/runs"
        answer = self.api(f"{path}?head_sha={sha}&event=workflow_dispatch&per_page=50")
        runs: list[dict[str, Any]] = answer["workflow_runs"]
        return runs

    def verdict(self, sha: str) -> Verdict:
        remote, branch = self.config.queue.remote, f"candidate/{sha}"
        self.git("push", "--quiet", "--force", remote, f"{sha}:refs/heads/{branch}")
        try:
            before = {run["id"] for run in self._runs(sha)}
            self.api(
                f"repos/{self.repository}/actions/workflows/{self.config.gate.workflow}/dispatches",
                f"ref={branch}", f"inputs[sha]={sha}", method="POST",
            )
            return self._wait(sha, before)
        except RuntimeError as problem:
            print(f"gate: {problem}")
            return Verdict.ERROR
        finally:
            code, _, why = self.git.raw("push", "--quiet", remote, f":refs/heads/{branch}")
            if code != 0:
                print(f"gate: {branch} is still there, delete it by hand: {why.strip()}")

    def _wait(self, sha: str, before: set[int]) -> Verdict:
        deadline = time.monotonic() + self.config.gate.timeout_minutes * 60
        while time.monotonic() < deadline:
            mine = [run for run in self._runs(sha) if run["id"] not in before]
            if mine and mine[0]["status"] == "completed":
                jobs = self.api(
                    f"repos/{self.repository}/actions/runs/{mine[0]['id']}/jobs?per_page=100"
                )["jobs"]
                print(f"gate: {mine[0]['html_url']}")
                return judge_jobs(jobs, sha, self.config.gate.required)
            time.sleep(self.poll_seconds)
        return Verdict.ERROR
