"""Plant bugs. The tests must kill every one of them, or the commit blocks.

Each gate run mutates every line the change touched, plus a sample of the rest of the scope
picked by the commit's own SHA, so the check always has work and drift is found over time.
The audit mutates everything.

A mutant that cannot change behaviour is marked on its line with `# equivalent: why`.
"""

import ast
import copy
import random
import re
import shutil
import time
from collections.abc import Iterator, Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from os import cpu_count
from pathlib import Path
from queue import SimpleQueue

from sluice.config import Config, MutationTarget
from sluice.git import Git, scratch
from sluice.proc import fill, run, tree_env

COMPARE: dict[type[ast.cmpop], type[ast.cmpop]] = {
    ast.Lt: ast.LtE, ast.LtE: ast.Lt, ast.Gt: ast.GtE, ast.GtE: ast.Gt,
    ast.Eq: ast.NotEq, ast.NotEq: ast.Eq, ast.Is: ast.IsNot, ast.IsNot: ast.Is,
    ast.In: ast.NotIn, ast.NotIn: ast.In,
}
ARITHMETIC: dict[type[ast.operator], type[ast.operator]] = {
    ast.Add: ast.Sub, ast.Sub: ast.Add, ast.Mult: ast.Add, ast.FloorDiv: ast.Mult,
    ast.Mod: ast.Mult,
}
EQUIVALENT = re.compile(r"#\s*equivalent:\s*\S")


@dataclass(frozen=True)
class Mutant:
    path: str
    line: int
    what: str
    source: str


def _variants(node: ast.AST) -> Iterator[tuple[str, ast.AST]]:
    """Every single-fault version of this node."""
    if isinstance(node, ast.Compare):
        for i, op in enumerate(node.ops):
            if type(op) in COMPARE:
                bad = copy.deepcopy(node)
                bad.ops[i] = COMPARE[type(op)]()
                yield f"{type(op).__name__} to {type(bad.ops[i]).__name__}", bad
    elif isinstance(node, ast.BinOp) and type(node.op) in ARITHMETIC:
        swapped = copy.deepcopy(node)
        swapped.op = ARITHMETIC[type(node.op)]()
        yield f"{type(node.op).__name__} to {type(swapped.op).__name__}", swapped
    elif isinstance(node, ast.BoolOp):
        other = copy.deepcopy(node)
        other.op = ast.Or() if isinstance(node.op, ast.And) else ast.And()
        yield f"{type(node.op).__name__} to {type(other.op).__name__}", other
    elif isinstance(node, ast.UnaryOp) and isinstance(node.op, ast.Not):
        yield "dropped not", copy.deepcopy(node.operand)
    elif isinstance(node, ast.Constant) and isinstance(node.value, bool):
        yield f"{node.value} to {not node.value}", ast.Constant(not node.value)
    elif isinstance(node, ast.Constant) and isinstance(node.value, int):
        yield f"{node.value} to {node.value + 1}", ast.Constant(node.value + 1)
    elif isinstance(node, ast.Call) and isinstance(node.func, ast.Name):
        if node.func.id in ("min", "max"):
            call = copy.deepcopy(node)
            assert isinstance(call.func, ast.Name)
            call.func.id = "max" if node.func.id == "min" else "min"
            yield f"{node.func.id} to {call.func.id}", call
    elif isinstance(node, ast.Return) and node.value is not None:
        if not (isinstance(node.value, ast.Constant) and node.value.value is None):
            yield "returned None", ast.Return(ast.Constant(None))


def _sites(tree: ast.AST) -> Iterator[tuple[ast.AST, str, int | None]]:
    """(parent, field, index) of every node with behaviour. Annotations have none."""
    for name, value in ast.iter_fields(tree):
        if name in ("annotation", "returns", "type_params", "decorator_list"):
            continue
        for index, child in enumerate(value) if isinstance(value, list) else [(None, value)]:
            if isinstance(child, ast.AST):
                yield tree, name, index
                yield from _sites(child)


def _get(parent: ast.AST, name: str, index: int | None) -> ast.AST:
    value = getattr(parent, name)
    node: ast.AST = value if index is None else value[index]
    return node


def mutants(path: str, source: str, lines: set[int] | None = None) -> list[Mutant]:
    tree = ast.parse(source)
    text = source.splitlines()
    found = []
    for parent, name, index in _sites(tree):
        original = _get(parent, name, index)
        line = getattr(original, "lineno", None)
        if line is None or EQUIVALENT.search(text[line - 1]):
            continue
        end = getattr(original, "end_lineno", None) or line
        if lines is not None and lines.isdisjoint(range(line, end + 1)):
            continue
        for what, bad in _variants(original):
            ast.copy_location(bad, original)
            holder = getattr(parent, name)
            if index is None:
                setattr(parent, name, bad)
            else:
                holder[index] = bad
            found.append(Mutant(path, line, what, ast.unparse(ast.fix_missing_locations(tree))))
            if index is None:
                setattr(parent, name, original)
            else:
                holder[index] = original
    return found


def changed_lines(git: Git, base: str, path: str) -> set[int]:
    lines: set[int] = set()
    diff = git("diff", "--unified=0", "--no-color", base, "--", path)
    for start, count in re.findall(r"^@@ -\S+ \+(\d+)(?:,(\d+))? @@", diff, re.M):
        lines.update(range(int(start), int(start) + int(count or 1)))
    return lines


@dataclass(frozen=True)
class Report:
    killed: int
    survivors: tuple[Mutant, ...]


def hunt(config: Config, tree: Path, planted: Sequence[tuple[MutationTarget, Mutant]]) -> Report:
    """Run each mutant's tests against it, in parallel, in private copies of the tree."""
    settings = config.mutation

    def prepare(folder: Path) -> Path:
        for name in settings.copy:
            source = tree / name
            if source.is_dir():
                shutil.copytree(source, folder / name, ignore=shutil.ignore_patterns("__pycache__"))
            else:
                (folder / name).parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(source, folder / name)
        return folder

    with scratch() as space:
        workers = max(1, cpu_count() or 1)
        homes: SimpleQueue[Path] = SimpleQueue()
        for number in range(workers):
            homes.put(prepare(space / str(number)))

        first = space / "0"
        patience: dict[tuple[str, ...], float] = {}
        for target in {target.tests: target for target, _ in planted}.values():
            started = time.monotonic()
            clean = run(fill(target.tests), first, tree_env(first), settings.timeout_seconds)
            if clean.code != 0:
                raise RuntimeError(f"tests fail with no bug planted: {target.path}\n{clean.out}")
            # A planted bug may loop forever, so wait ten times as long as the clean run took.
            patience[target.tests] = 3 + 10 * (time.monotonic() - started)

        def survives(item: tuple[MutationTarget, Mutant]) -> bool:
            target, mutant = item
            home = homes.get()
            file = home / mutant.path
            original = file.read_bytes()
            try:
                file.write_text(mutant.source, encoding="utf-8")
                result = run(fill(target.tests), home, tree_env(home), patience[target.tests])
                return result.code == 0
            finally:
                file.write_bytes(original)
                homes.put(home)

        with ThreadPoolExecutor(workers) as pool:
            lived = list(pool.map(survives, planted))
    survivors = tuple(m for (_, m), alive in zip(planted, lived, strict=True) if alive)
    return Report(len(planted) - len(survivors), survivors)


def select(config: Config, tree: Path, base: str | None) -> list[tuple[MutationTarget, Mutant]]:
    """Everything, or the lines changed since base plus a sample fixed by the commit."""
    git = Git(tree)
    planted: list[tuple[MutationTarget, Mutant]] = []
    rest: list[tuple[MutationTarget, Mutant]] = []
    for target in config.mutation.targets:
        source = (tree / target.path).read_text(encoding="utf-8")
        everything = [(target, mutant) for mutant in mutants(target.path, source)]
        if base is None:
            planted += everything
            continue
        touched = {m.source for m in mutants(target.path, source,
                                             changed_lines(git, base, target.path))}
        planted += [item for item in everything if item[1].source in touched]
        rest += [item for item in everything if item[1].source not in touched]
    if base is not None:
        chosen = random.Random(git("rev-parse", "HEAD"))
        planted += chosen.sample(rest, min(config.mutation.sample, len(rest)))
    return planted
