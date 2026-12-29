"""Prove claims about shipped functions, for every possible input.

`Symbolic(f)` reads the source of the real function and turns it into a z3 expression, so the
proof is about the code that runs and cannot drift from it. It covers pure integer functions:
assignment, if, return, + - * and comparison, min, max, and // or % by a positive constant.
Anything else raises, because a proof about half a function proves nothing.
"""

import ast
import inspect
import textwrap
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from typing import Any

import z3


class Unsupported(Exception):
    pass


class Symbolic:
    def __init__(self, function: Callable[..., Any]) -> None:
        tree = ast.parse(textwrap.dedent(inspect.getsource(function))).body[0]
        if not isinstance(tree, ast.FunctionDef):
            raise Unsupported("only plain functions")
        self.body = tree.body
        self.names = [argument.arg for argument in tree.args.args]

    def __call__(self, *values: Any) -> Any:
        return self._block(self.body, dict(zip(self.names, values, strict=True)))

    def _block(self, body: Sequence[ast.stmt], env: dict[str, Any]) -> Any:
        if not body:
            raise Unsupported("a path returns nothing")
        first, rest = body[0], body[1:]
        if isinstance(first, ast.Expr) and isinstance(first.value, ast.Constant):
            return self._block(rest, env)  # docstring
        if isinstance(first, ast.Return) and first.value is not None:
            return self._value(first.value, env)
        if isinstance(first, ast.Assign) and isinstance(first.targets[0], ast.Name):
            value = self._value(first.value, env)
            return self._block(rest, env | {first.targets[0].id: value})
        if isinstance(first, ast.If):
            yes = self._block([*first.body, *rest], env)
            no = self._block([*first.orelse, *rest], env)
            return self._merge(self._value(first.test, env), yes, no)
        raise Unsupported(ast.unparse(first))

    def _merge(self, test: Any, yes: Any, no: Any) -> Any:
        if isinstance(yes, tuple):
            return tuple(self._merge(test, a, b) for a, b in zip(yes, no, strict=True))
        return z3.If(test, yes, no)

    def _value(self, node: ast.expr, env: dict[str, Any]) -> Any:
        match node:
            case ast.Name(id=name) if name in env:
                return env[name]
            case ast.Constant(value=bool() as value):
                return z3.BoolVal(value)
            case ast.Constant(value=int() as value):
                return z3.IntVal(value)
            case ast.Tuple(elts=items):
                return tuple(self._value(item, env) for item in items)
            case ast.BinOp(left=left, op=ast.FloorDiv() | ast.Mod(), right=right):
                if not (isinstance(right, ast.Constant) and isinstance(right.value, int)
                        and right.value > 0):
                    raise Unsupported("division by anything but a positive constant")
                top = self._value(left, env)
                return top / right.value if isinstance(node.op, ast.FloorDiv) else top % right.value
            case ast.BinOp(left=left, op=ast.Add(), right=right):
                return self._value(left, env) + self._value(right, env)
            case ast.BinOp(left=left, op=ast.Sub(), right=right):
                return self._value(left, env) - self._value(right, env)
            case ast.BinOp(left=left, op=ast.Mult(), right=right):
                return self._value(left, env) * self._value(right, env)
            case ast.Compare(left=left, ops=[op], comparators=[right]):
                a, b = self._value(left, env), self._value(right, env)
                table: dict[type[ast.cmpop], Callable[[], Any]] = {
                    ast.Lt: lambda: a < b, ast.LtE: lambda: a <= b, ast.Gt: lambda: a > b,
                    ast.GtE: lambda: a >= b, ast.Eq: lambda: a == b, ast.NotEq: lambda: a != b,
                }
                if type(op) in table:
                    return table[type(op)]()
            case ast.Call(func=ast.Name(id="max" | "min" as name), args=[left, right]):
                a, b = self._value(left, env), self._value(right, env)
                return z3.If(a >= b, a, b) if name == "max" else z3.If(a <= b, a, b)
        raise Unsupported(ast.unparse(node))


@dataclass(frozen=True)
class Claim:
    text: str
    given: tuple[Any, ...]
    then: Any


def refute(claim: Claim) -> str | None:
    """None if proved, otherwise why not. An unknown is a failure, never a pass."""
    premises = z3.Solver()
    premises.set("timeout", 10_000)
    premises.add(*claim.given)
    if premises.check() != z3.sat:
        return "its assumptions can never hold, so it says nothing"
    solver = z3.Solver()
    solver.set("timeout", 30_000)
    solver.add(*claim.given, z3.Not(claim.then))
    answer = solver.check()
    if answer == z3.unsat:
        return None
    if answer == z3.sat:
        model = solver.model()
        return "false when " + ", ".join(sorted(f"{d} = {model[d]}" for d in model.decls()))
    return f"undecided: {solver.reason_unknown()}"


def report(claims: Sequence[Claim]) -> int:
    failures = 0
    for claim in claims:
        problem = refute(claim)
        failures += problem is not None
        print(f"{'proved' if problem is None else 'FAILED'}: {claim.text}")
        if problem:
            print(f"  {problem}")
    print(f"proved {len(claims) - failures} claims")
    return 1 if failures else 0
