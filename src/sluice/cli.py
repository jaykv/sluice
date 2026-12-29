"""The command line. `sluice --help` lists everything."""

import argparse
import json
import os
import re
import secrets
import sys
import time
from collections.abc import Callable
from pathlib import Path
from typing import Any

from sluice import attest, audit, bench, checks, evals, flow, gates, mutate, skills
from sluice.bisect import GateUnavailable
from sluice.config import Config, ConfigError, load
from sluice.git import Git, GitError, scratch
from sluice.proc import agent_env, fill, run
from sluice.queue import Gate, LineStopped, Queue
from sluice.remote import GitRemote

Args = argparse.Namespace


def root() -> Path:
    for folder in (Path.cwd(), *Path.cwd().parents):
        if (folder / "sluice.toml").is_file():
            return folder
    raise ConfigError("no sluice.toml here or above")


def base_of(config: Config, args: Args) -> str:
    return args.base or checks.merge_base(Git(config.root), config.queue.main)


def check(config: Config, args: Args) -> int:
    git = Git(config.root)
    if args.sha:
        checks.exact(git, args.sha)
    base = base_of(config, args)
    print(f"gating {git('rev-parse', 'HEAD')} against {base}")
    bad = 0
    for result in checks.run_checks(config, config.root, base, args.only):
        print(f"{'PASS' if result.ok else 'FAIL'} {result.name}: {result.note}, work {result.work}")
        if not result.ok:
            bad += 1
            print(result.out)
    return 1 if bad else 0


def mutation(config: Config, args: Args) -> int:
    planted = mutate.select(config, config.root, None if args.all else base_of(config, args))
    report = mutate.hunt(config, config.root, planted)
    for mutant in report.survivors:
        print(f"SURVIVED {mutant.path}:{mutant.line} {mutant.what}")
    print(f"killed {report.killed} planted bugs, {len(report.survivors)} survived")
    return 1 if report.survivors else 0


def benchmark(config: Config, args: Args) -> int:
    runs, problems, report = bench.compare(config, config.root, base_of(config, args))
    print("\n".join(report))
    for problem in problems:
        print(f"REGRESSED {problem}")
    print(f"finished {runs} benchmark runs")
    return 1 if problems else 0


def lint(config: Config, args: Args) -> int:
    """The form of every skill, and a receipt for every one that changed."""
    git, base = Git(config.root), base_of(config, args)
    found, count = [], 0
    for skill in skills.load(config.root):
        count += 1
        found += [f"{skill.name}: {p}" for p in skills.problems(skill, config.evals.max_skill_words)]
        path = f"{base}:{(skills.FOLDER / skill.name / 'SKILL.md').as_posix()}"
        code, old, _ = git.raw("show", path)
        before = skills.Skill(skill.name, old.decode()) if code == 0 else None
        problem = evals.receipt_problem(before, skill, evals.read_receipt(config.root, skill.name))
        found += [problem] if problem else []
    cases = evals.load_cases(config.root)
    print("\n".join(found))
    print(f"read {count} skills and {len(cases)} cases")
    return 1 if found else 0


def repository(config: Config) -> str:
    named = os.environ.get("GITHUB_REPOSITORY")
    if named:
        return named
    url = Git(config.root)("remote", "get-url", config.queue.remote)
    match = re.search(r"([\w.-]+/[\w.-]+?)(?:\.git)?/?$", url)
    if match is None:
        raise ConfigError(f"cannot read owner/name from {url}")
    return match[1]


def queue(config: Config, args: Args) -> int:
    remote = GitRemote(config, attest.key(), can_push_workflows=not args.no_workflows)
    gate: Gate = gates.LocalGate(config) if args.gate == "local" else gates.GitHubGate(
        config, repository(config))
    line = Queue(remote, gate, config.queue.core, config.queue.max_batch, config.queue.gate_retries)
    seen = len(remote.ledger())
    try:
        while True:
            line.drain()
            for event in remote.ledger()[seen:]:
                print(json.dumps(event, sort_keys=True))
            seen = len(remote.ledger())
            if not args.watch:
                print(f"queue empty after {line.gate_runs} gate runs, main at {remote.main()}")
                return 0
            time.sleep(args.watch)
    except (GateUnavailable, LineStopped) as stop:
        print(f"stopped, nothing landed: {stop}")
        return 2


def task(config: Config, args: Args) -> int:
    secret = attest.key()
    remote = GitRemote(config, secret)
    base = remote.main()
    seed = args.seed if args.seed is not None else secrets.randbelow(2**32)
    outcome = flow.Factory(config, secret, seed).run(flow.load_task(Path(args.task)), base)
    folder = config.root / ".sluice" / "runs"
    folder.mkdir(parents=True, exist_ok=True)
    path = folder / f"{Path(args.task).stem}-{base[:8]}-{seed}.json"
    path.write_text(json.dumps(outcome.record, indent=2) + "\n", encoding="utf-8")
    print(f"{outcome.status} after {outcome.rounds} round(s) {outcome.reason}".strip())
    print(f"record: {path.relative_to(config.root)}")
    return 0 if outcome.status == "submitted" else 3


def tasks(config: Config, args: Args) -> int:
    """Open tasks, most urgent first, with where each one stands."""
    remote = GitRemote(config, b"")
    waiting = {s.id for s in remote.waiting()}
    last = {event["id"]: event["event"] for event in remote.ledger()}
    rows = [flow.load_task(path) for path in sorted((config.root / "tasks").glob("*.toml"))]
    for item in sorted(rows, key=lambda t: t.priority):
        state = "waiting to land" if item.id in waiting else last.get(item.id, "open")
        if args.project in (None, item.project) and (args.all or state != "landed"):
            print(f"{item.priority}  {item.id}  [{item.project}]  {state}  {item.title}")
    return 0


def charter(config: Config, args: Args) -> int:
    if args.project not in config.projects:
        raise ConfigError(f"projects are {', '.join(config.projects)}")
    print((config.root / config.projects[args.project].charter).read_text(encoding="utf-8"))
    return 0


def asker(config: Config, name: str) -> evals.Ask:
    agent = config.agents[name]

    def ask(prompt: str) -> str:
        cmd = fill(agent.cmd, model=agent.model, prompt=prompt)
        with scratch() as nowhere:  # no project in reach: only the prompt may help
            return run(cmd, nowhere, agent_env(), 600, stdin=prompt).out

    return ask


def eval_skill(config: Config, args: Args) -> int:
    base = base_of(config, args)
    now = skills.read(config.root / skills.FOLDER / args.skill / "SKILL.md")
    code, old, _ = Git(config.root).raw(
        "show", f"{base}:{(skills.FOLDER / args.skill / 'SKILL.md').as_posix()}")
    before = skills.Skill(args.skill, old.decode()) if code == 0 and not args.alone else None
    if before is not None and before.sha == now.sha:
        print(f"{args.skill} has not changed since {base[:12]}")
        return 1
    cases = evals.load_cases(config.root, args.skill)
    tally = evals.compare(cases, before, now, asker(config, "subject"), asker(config, "judge"),
                          args.repeats, args.seed)
    decision, why = evals.decide(tally, evals.only_removes(before, now), config.evals)
    models = {name: config.agents[name].model for name in ("subject", "judge")}
    receipt = evals.Receipt(args.skill, before.sha if before else None, now.sha, decision, why,
                            vars(tally), models, args.seed)
    receipt.write(config.root)
    print(f"{decision}: {why}. {tally.wins} better, {tally.losses} worse, {tally.ties} the same")
    return 0 if decision == "ship" else 1


def eval_ablate(config: Config, args: Args) -> int:
    skill = skills.read(config.root / skills.FOLDER / args.skill / "SKILL.md")
    cases = evals.load_cases(config.root, args.skill)
    results = evals.ablate(skill, cases, asker(config, "subject"), asker(config, "judge"),
                           args.repeats, args.seed)
    for rule, tally in results.items():
        if tally.trials < config.evals.min_trials:
            verdict = "not enough trials"
        else:
            verdict = "earns its place" if tally.losses > tally.wins else "no lift: cut it"
        print(f"{rule}: {verdict}. Without it: {tally.wins} better, {tally.losses} worse")
    return 0


def mark_untested(config: Config, args: Args) -> int:
    """Say plainly that a new skill arrives without evidence. The audit keeps listing it."""
    skill = skills.read(config.root / skills.FOLDER / args.skill / "SKILL.md")
    evals.Receipt(args.skill, None, skill.sha, evals.UNTESTED, "new, not evaluated yet",
                  {}, {}, 0).write(config.root)
    return 0


def autonomy(config: Config, args: Args) -> int:
    held = skills.load(config.root)
    if args.measure:
        evals.measure_autonomy(config.root, held, asker(config, "subject"), args.seed)
    for area, (free, why) in evals.autonomy(config.root, held, config.evals.autonomy_floor).items():
        print(f"{'decide' if free else 'ask me'}  {area}: {why}")
    return 0


def decision(config: Config, args: Args) -> int:
    """Keep a decision you just made as an eval case."""
    if not re.fullmatch(r"[a-z0-9-]+", args.id):
        raise ConfigError("the id is lowercase words and dashes")
    folder = config.root / evals.CASES / args.skill
    if not (config.root / skills.FOLDER / args.skill).is_dir():
        raise ConfigError(f"no skill called {args.skill}")
    taken = sum(c.area == args.area and not c.example for c in evals.load_cases(config.root))
    split = "open" if taken % 3 == 0 else "held-out"  # one in three may shape the skill
    # JSON strings are valid TOML strings
    lines = [f"area = {json.dumps(args.area)}", f"split = {json.dumps(split)}",
             f"situation = {json.dumps(args.situation, ensure_ascii=False)}",
             f"options = {json.dumps([args.chose, *args.over], ensure_ascii=False)}", "answer = 1",
             f"reason = {json.dumps(args.because, ensure_ascii=False)}"]
    folder.mkdir(parents=True, exist_ok=True)
    path = folder / f"{args.id}.toml"
    if path.exists():
        raise ConfigError(f"{path.relative_to(config.root)} exists")
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(f"kept as {path.relative_to(config.root).as_posix()} ({split})")
    return 0


def run_audit(config: Config, args: Args) -> int:
    git, remote = Git(config.root), GitRemote(config, b"")
    main, ledger = remote.main(), remote.ledger()
    strays = audit.history(git, main, ledger)
    if args.quick:
        fine = f"every commit up to {main[:12]} came through the queue"
        print("\n".join(strays) or (fine if ledger else "the queue has landed nothing yet"))
        return 1 if strays else 0
    report = mutate.hunt(config, config.root, mutate.select(config, config.root, None))
    weak = [f"{m.path}:{m.line} {m.what}" for m in report.survivors]
    sections = [
        ("Around the queue", strays, True),
        (f"Planted bugs that survived (killed {report.killed})", weak, True),
        ("Skills to prove or cut", audit.skill_debt(config.root, config), False),
        ("Lines excused from mutation", audit.excused(config.root, config), False),
    ]
    print(f"# Audit of {main[:12]}\n\nLedger: {audit.outcomes(ledger)}\n")
    for title, items, _ in sections:
        print(f"## {title}\n")
        print("\n".join(f"- {item}" for item in items) or "Nothing.")
        print()
    return 1 if any(items and serious for _, items, serious in sections) else 0


def keygen(config: Config, args: Args) -> int:
    print(secrets.token_hex(32))
    return 0


def parser() -> argparse.ArgumentParser:
    top = argparse.ArgumentParser(prog="sluice", description=__doc__)
    commands = top.add_subparsers(required=True, metavar="command")

    def add(name: str, function: Callable[[Config, Args], int], text: str,
            to: Any = None) -> argparse.ArgumentParser:
        sub: argparse.ArgumentParser = (to or commands).add_parser(
            name, help=text, description=function.__doc__ or text)
        sub.set_defaults(function=function)
        return sub

    def based(sub: argparse.ArgumentParser) -> None:
        sub.add_argument("--base", help="commit to compare with (default: where this left main)")

    def sampled(sub: argparse.ArgumentParser) -> None:
        sub.add_argument("--repeats", type=int, default=3)
        sub.add_argument("--seed", type=int, default=0)

    sub = add("check", check, "run the gate's checks on this checkout")
    based(sub)
    sub.add_argument("--sha", help="fail unless HEAD is exactly this commit and nothing is edited")
    sub.add_argument("only", nargs="*", help="run only these checks")

    sub = add("mutate", mutation, "plant bugs and see whether the tests notice")
    based(sub)
    sub.add_argument("--all", action="store_true", help="the whole scope, not only this change")

    based(add("bench", benchmark, "interleaved benchmarks against the base"))
    based(add("lint-skills", lint, "check skill files and their eval receipts"))

    sub = add("run", task, "take one task through blinded build and review")
    sub.add_argument("task", help="path to a task file")
    sub.add_argument("--seed", type=int)

    sub = add("queue", queue, "land what is waiting")
    sub.add_argument("--gate", choices=("github", "local"), default="github")
    sub.add_argument("--watch", type=float, metavar="SECONDS", help="keep going, polling this often")
    sub.add_argument("--no-workflows", action="store_true",
                     help="bounce changes to workflows, for a token that cannot push them")

    sub = add("tasks", tasks, "list open tasks")
    sub.add_argument("--project")
    sub.add_argument("--all", action="store_true", help="landed ones too")

    add("charter", charter, "print a project's standing brief").add_argument("project")

    group = commands.add_parser("eval", help="prove or cut skills")
    kinds = group.add_subparsers(required=True, metavar="kind")
    sub = add("skill", eval_skill, "blinded A/B of an edited skill", kinds)
    sub.add_argument("skill")
    sub.add_argument("--alone", action="store_true",
                     help="compare with having no skill, to prove one that arrived untested")
    based(sub)
    sampled(sub)
    sub = add("ablate", eval_ablate, "find rules with no lift", kinds)
    sub.add_argument("skill")
    sampled(sub)
    add("untested", mark_untested, "let a new skill in without evidence", kinds).add_argument("skill")

    sub = add("decision", decision, "keep a decision you made as an eval case")
    sub.add_argument("id")
    sub.add_argument("--skill", required=True)
    sub.add_argument("--area", required=True)
    sub.add_argument("--situation", required=True)
    sub.add_argument("--chose", required=True)
    sub.add_argument("--over", required=True, action="append", help="an option you turned down")
    sub.add_argument("--because", required=True)

    sub = add("autonomy", autonomy, "which decisions agents have earned")
    sub.add_argument("--measure", action="store_true", help="ask the agents first")
    sub.add_argument("--seed", type=int, default=0)

    sub = add("audit", run_audit, "what the gate cannot see one commit at a time")
    sub.add_argument("--quick", action="store_true", help="only look for pushes around the queue")
    add("keygen", keygen, "make a signing key")
    return top


def main(argv: list[str] | None = None) -> int:
    args = parser().parse_args(argv)
    sys.stdout.reconfigure(line_buffering=True)  # type: ignore[union-attr]
    try:
        result: int = args.function(load(root()), args)
        return result
    except (ConfigError, GitError, RuntimeError, evals.CaseError, flow.TaskError) as problem:
        print(f"sluice: {problem}", file=sys.stderr)
        return 2
