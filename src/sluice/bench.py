"""Interleaved A/B benchmarks: base, change, change, base.

A run is a command that prints one JSON object of counters, lower is better. Counting work
(operations, bytes) instead of timing it makes a 2% regression visible on a noisy CI machine.
The A B B A order cancels slow drift for any counter that still has noise in it.
"""

import json
from collections.abc import Mapping, Sequence
from pathlib import Path
from statistics import median

from sluice.config import Config, load
from sluice.git import Git, scratch
from sluice.proc import fill, run, tree_env

Counters = dict[str, float]


def order(rounds: int) -> str:
    return "ABBA" * rounds


def measure(cmd: Sequence[str], tree: Path) -> Counters:
    result = run(fill(cmd), tree, tree_env(tree), 300)
    if result.code != 0:
        raise RuntimeError(f"benchmark failed in {tree}:\n{result.out}")
    counters: Counters = json.loads(result.out.strip().splitlines()[-1])
    return counters


def regressions(
    base: Sequence[Counters], change: Sequence[Counters], tolerance: Mapping[str, float]
) -> list[str]:
    """Counters that got worse by more than their tolerance. A counter that vanished counts."""
    found = []
    for name, allowed in tolerance.items():
        if any(name not in run for run in change):
            found.append(f"{name} is no longer reported")
            continue
        if any(name not in run for run in base):
            continue  # new counter: this change sets its baseline
        before, after = median(r[name] for r in base), median(r[name] for r in change)
        if after > before * (1 + allowed):
            growth = f"{after / before - 1:+.1%}" if before else "from zero"
            found.append(f"{name} {before:g} to {after:g} ({growth}, allowed {allowed:.1%})")
    return found


def compare(config: Config, tree: Path, base: str) -> tuple[int, list[str], list[str]]:
    """(runs, problems, report lines) over every configured case."""
    runs, problems, report = 0, [], []
    with scratch() as folder:
        before = folder / "base"
        Git(tree).export(base, before)
        settings = before / "sluice.toml"
        known = load(before).bench.cases if settings.is_file() else {}
        for name, cmd in config.bench.cases.items():
            sides: dict[str, list[Counters]] = {"A": [], "B": []}
            sequence = order(config.bench.rounds)
            if name not in known:
                sequence = "BB"
                report.append(f"{name}: no baseline, this commit becomes it")
            for side in sequence:
                sides[side].append(measure(cmd, before if side == "A" else tree))
                runs += 1
            found = regressions(sides["A"], sides["B"], config.bench.tolerance)
            problems += [f"{name}: {problem}" for problem in found]
            for counter in sorted(sides["B"][0]):
                values = [f"{median(r[counter] for r in s if counter in r):g}" if s else "none"
                          for s in (sides["A"], sides["B"])]
                report.append(f"{name}: {counter} {values[0]} to {values[1]}")
    return runs, problems, report
