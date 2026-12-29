import math
import unittest

from sluice.bisect import GateUnavailable, Verdict, first_red, probe


class FirstRed(unittest.TestCase):
    def test_finds_every_single_fault_in_log_n_runs(self) -> None:
        for count in range(1, 65):
            for fault in range(1, count + 1):
                asked: list[int] = []

                def gate(k: int, fault: int = fault, asked: list[int] = asked) -> Verdict:
                    asked.append(k)
                    return Verdict.RED if k >= fault else Verdict.GREEN

                self.assertEqual(first_red(count, gate), fault)
                self.assertLessEqual(len(asked), math.ceil(math.log2(count)))
                self.assertTrue(all(0 < k < count for k in asked))

    def test_with_many_faults_the_result_is_still_a_real_boundary(self) -> None:
        for bits in range(2**7):
            red = {k + 1 for k in range(7) if bits >> k & 1} | {8}
            found = first_red(8, lambda k, red=red: Verdict.RED if k in red else Verdict.GREEN)
            self.assertIn(found, red)
            self.assertNotIn(found - 1, red)

    def test_no_answer_stops_the_search(self) -> None:
        with self.assertRaises(GateUnavailable):
            first_red(3, lambda _: Verdict.ERROR)

    def test_one_change_needs_no_run(self) -> None:
        self.assertEqual(first_red(1, lambda _: self.fail("ran the gate")), 1)

    def test_nothing_to_search(self) -> None:
        with self.assertRaises(ValueError):
            first_red(0, lambda _: Verdict.RED)

    def test_probe(self) -> None:
        self.assertEqual([probe(0, 2), probe(0, 3), probe(4, 9)], [1, 1, 6])
