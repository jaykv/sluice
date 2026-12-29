"""Three tasks go in. One loses a builder to review, one is bounced by the gate, the rest land."""

import json
import re
import shutil
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

from sluice.config import load
from sluice.flow import Factory, Outcome, Task
from sluice.gates import LocalGate
from sluice.git import Git, scratch
from sluice.queue import Event, Queue
from sluice.remote import GitRemote

HERE = Path(__file__).resolve().parent
SECRET = b"a demo key that protects nothing, 32+ chars"
TASKS = [
    Task("remaining", "Tell callers what is left", "feature",
         "Add Limiter.remaining(key, now): how many requests are left right now.",
         ("it equals the number that would be admitted",)),
    Task("rename-limit", "Call the capacity a capacity", "feature",
         "Rename the limit attribute of Limiter to capacity.", ("no other behaviour changes",)),
    Task("explain-ticks", "Say what a tick is", "feature",
         "Say what a tick is in the docs of core.py.", ("one sentence",)),
]


@dataclass(frozen=True)
class Result:
    outcomes: dict[str, Outcome]
    events: list[Event]
    gate_runs: int
    parents_per_commit: list[int]


def project(folder: Path) -> Path:
    """A copy of this project with its own remote, scripted agents and a small gate."""
    work, remote = folder / "work", folder / "remote.git"
    work.mkdir()
    for name in ("src", "sample", "tests", "proofs", "projects"):
        shutil.copytree(HERE.parent / name, work / name,
                        ignore=shutil.ignore_patterns("__pycache__", "*.egg-info"))
    text = (HERE.parent / "sluice.toml").read_text(encoding="utf-8")
    text = re.sub(r"(?s)\[\[gate\.checks\]\].*?(?=\[flow\])", '''[[gate.checks]]
name = "tests"
run = ["{python}", "-m", "unittest", "tests.test_limiter"]
work = 'Ran (\\\\d+) tests'
min_work = 5

''', text)
    text = re.sub(r"quick = .*", 'quick = ["tests"]', text)
    text = text.replace('"sample/limiter/core.py", "sample/bench.py",', "")  # nothing here is core
    models = iter(("first", "second", "third", "fourth", "fifth", "sixth"))
    text = re.sub(r'model = ".*"\ncmd = .*', lambda _: f'model = "{next(models)}"\ncmd = '
                  + json.dumps(["{python}", str(HERE / "agents.py"), "{model}"]), text)
    (work / "sluice.toml").write_text(text, encoding="utf-8")
    (work / ".gitattributes").write_text("* text=auto eol=lf\n", encoding="utf-8")
    (work / ".gitignore").write_text("__pycache__/\n", encoding="utf-8")
    git = Git(work)
    git("init", "--quiet", "-b", "main")
    git("init", "--quiet", "--bare", "-b", "main", str(remote))
    git("config", "user.name", "demo")
    git("config", "user.email", "demo@sluice.invalid")
    git("config", "commit.gpgsign", "false")
    git("add", "--all")
    git("commit", "--quiet", "-m", "start")
    git("remote", "add", "origin", str(remote))
    git("push", "--quiet", "origin", "main")
    return work


def play(say: Callable[[str], None]) -> Result:
    with scratch() as folder:
        config = load(project(folder))
        remote = GitRemote(config, SECRET)
        outcomes = {}
        for number, task in enumerate(TASKS):
            outcome = Factory(config, SECRET, seed=number).run(task, remote.main())
            outcomes[task.id] = outcome
            last = {"findings": {"claimed": 0, "live": []}} | outcome.record["rounds"][-1]
            say(f"{task.title}: {outcome.status} in round {outcome.rounds}")
            say(f"  reviewers claimed {last['findings']['claimed']} bug(s), "
                f"{len(last['findings']['live'])} reproduced")
            for role, problems in last["blocked"].items():
                say(f"  blocked {role}: {problems[0].splitlines()[0]}")
        queue = Queue(remote, LocalGate(config), config.queue.core, config.queue.max_batch)
        queue.drain()
        say(f"\nThe queue took {queue.gate_runs} gate runs:")
        for event in remote.ledger():
            say(f"  {event['event']} {event['id']}")
        history = Git(config.root).lines("rev-list", "--parents", f"{remote.main()}")
        return Result(outcomes, remote.ledger(), queue.gate_runs,
                      [len(line.split()) - 1 for line in history])


if __name__ == "__main__":
    play(print)
