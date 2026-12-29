"""The checks that check the code, checked."""

import unittest

import z3

from sluice.bench import order, regressions
from sluice.git import scratch
from sluice.mutate import changed_lines, mutants
from sluice.prove import Claim, Symbolic, Unsupported, refute
from tests.helpers import repository, save


class PlantedBugs(unittest.TestCase):
    def planted(self, source: str, lines: set[int] | None = None) -> list[str]:
        return [m.source for m in mutants("x.py", source, lines)]

    def test_every_operator(self) -> None:
        cases = {
            "a < b": ["a <= b"], "a == b": ["a != b"], "a in b": ["a not in b"],
            "a + b": ["a - b"], "a // b": ["a * b"], "a and b": ["a or b"], "not a": ["a"],
            "True": ["False"], "7": ["8"], "min(a, b)": ["max(a, b)"], "f(a)": [], "'text'": [],
            "a < b < c": ["a <= b < c", "a < b <= c"],
        }
        for source, expected in cases.items():
            self.assertEqual(self.planted(source), expected, source)

    def test_a_lost_return_value(self) -> None:
        self.assertEqual(self.planted("def f():\n    return x"), ["def f():\n    return None"])
        self.assertEqual(self.planted("def f():\n    return None"), [])

    def test_leaves_annotations_and_decorators_alone(self) -> None:
        self.assertEqual(self.planted("@d(1)\ndef f(a: T[1]) -> T[2]:\n    pass"), [])

    def test_only_the_lines_asked_for(self) -> None:
        self.assertEqual(self.planted("a + b\nc + d", {2}), ["a + b\nc - d"])

    def test_an_excuse_needs_a_reason(self) -> None:
        self.assertEqual(self.planted("a + b  # equivalent: b is 0"), [])
        self.assertEqual(len(self.planted("a + b  # equivalent:")), 1)

    def test_changed_lines(self) -> None:
        with scratch() as folder:
            git = repository(folder / "r", {"x.py": "1\n2\n3\n4\n"})
            base = git("rev-parse", "HEAD")
            save(git, {"x.py": "1\nB\n3\n4\n5\n6\n"}, "edit")
            self.assertEqual(changed_lines(git, base, "x.py"), {2, 5, 6})
            self.assertEqual(changed_lines(git, "HEAD", "x.py"), set())


class Benchmarks(unittest.TestCase):
    limits = {"ops": 0.02}

    def test_interleaves(self) -> None:
        self.assertEqual(order(2), "ABBAABBA")

    def test_judges_the_median_against_the_limit(self) -> None:
        def judged(before: list[float], after: list[float]) -> int:
            return len(regressions([{"ops": n} for n in before], [{"ops": n} for n in after],
                                   self.limits))

        self.assertEqual(judged([100, 100], [102, 102]), 0)
        self.assertEqual(judged([100, 100], [103, 103]), 1)
        self.assertEqual(judged([100, 100, 100], [100, 100, 900]), 0)
        self.assertEqual(judged([100], [50]), 0)
        self.assertEqual(judged([0], [1]), 1)

    def test_a_counter_cannot_quietly_disappear(self) -> None:
        self.assertIn("no longer", regressions([{"ops": 1}], [{}], self.limits)[0])
        self.assertEqual(regressions([{}], [{"ops": 1}], self.limits), [])


def clamp(value: int, top: int) -> int:
    if value < 0:
        return 0
    return min(value, top)


def loops(value: int) -> int:
    while value > 0:
        value = value - 1
    return value


class Proofs(unittest.TestCase):
    value, top = z3.Ints("value top")

    def test_proves_what_is_true_of_the_shipped_source(self) -> None:
        result = Symbolic(clamp)(self.value, self.top)
        self.assertIsNone(refute(Claim("", (self.top >= 0,), result <= self.top)))

    def test_gives_a_counterexample(self) -> None:
        result = Symbolic(clamp)(self.value, self.top)
        self.assertIn("false when", refute(Claim("", (), result <= self.top)) or "")

    def test_assumptions_that_never_hold_prove_nothing(self) -> None:
        impossible = (self.top > 0, self.top < 0)
        self.assertIn("never hold", refute(Claim("", impossible, self.top == 5)) or "")

    def test_refuses_what_it_cannot_model(self) -> None:
        with self.assertRaises(Unsupported):
            Symbolic(loops)(self.value)
