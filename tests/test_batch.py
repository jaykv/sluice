import unittest

from sluice.batch import Submission, plan, touches

CORE = ["core/*"]


def sub(name: str, priority: int = 1, core: bool = False) -> Submission:
    return Submission(name, name, "feature", ("core/x.py" if core else "app/x.py",), priority)


def ids(batch: list[Submission]) -> str:
    return "".join(s.id for s in batch)


class Plan(unittest.TestCase):
    def test_takes_the_oldest_up_to_the_limit(self) -> None:
        self.assertEqual(ids(plan([sub(c) for c in "abcd"], CORE, 3)), "abc")
        self.assertEqual(ids(plan([sub("a")], CORE, 3)), "a")
        self.assertEqual(ids(plan([sub("a"), sub("b")], CORE, 1)), "a")

    def test_core_lands_alone(self) -> None:
        self.assertEqual(ids(plan([sub("c", core=True), sub("a")], CORE, 3)), "c")

    def test_core_is_not_skipped_over(self) -> None:
        self.assertEqual(ids(plan([sub("a"), sub("c", core=True), sub("b")], CORE, 3)), "a")

    def test_urgent_first_then_arrival_order(self) -> None:
        waiting = [sub("a"), sub("b", 0), sub("c"), sub("d", 0)]
        self.assertEqual(ids(plan(waiting, CORE, 3)), "bda")

    def test_an_ordinary_change_has_priority_1(self) -> None:
        self.assertEqual(Submission("a", "a", "feature", ()).priority, 1)

    def test_nothing_waiting(self) -> None:
        self.assertEqual(plan([], CORE, 3), [])

    def test_refuses_an_empty_batch_size(self) -> None:
        with self.assertRaises(ValueError):
            plan([], CORE, 0)

    def test_globs_cross_directories(self) -> None:
        self.assertTrue(touches(["core/a/b.py"], CORE))
        self.assertFalse(touches(["app/core/b.py"], CORE))
