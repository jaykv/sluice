import re
import unittest
from dataclasses import replace

from sluice.config import Agent, ConfigError, parse
from tests.helpers import ROOT, config

TEXT = (ROOT / "sluice.toml").read_text(encoding="utf-8")


class Parse(unittest.TestCase):
    def refuses(self, old: str, new: str) -> None:
        changed = re.sub(old, new, TEXT, count=1, flags=re.S)
        self.assertNotEqual(changed, TEXT)
        with self.assertRaises(ConfigError):
            parse(changed, ROOT)

    def test_ours_is_valid(self) -> None:
        parse(TEXT, ROOT).independent()

    def test_refuses_typos_and_gaps(self) -> None:
        self.refuses("max_batch", "max_bacth")
        self.refuses(r"gate_retries = 1\n", "")
        self.refuses(r"\[evals\].*", "")

    def test_refuses_a_gate_that_cannot_fail(self) -> None:
        self.refuses(r'required = \[.*?\]', "required = []")
        self.refuses("min_work = 20", "min_work = 0")

    def test_refuses_endless_review(self) -> None:
        self.refuses("max_rounds = 2", "max_rounds = 3")

    def test_refuses_self_review(self) -> None:
        ours = config()
        same = {**ours.agents, "reviewer_2": Agent(ours.agents["builder_a"].model, ("x",))}
        with self.assertRaises(ConfigError):
            replace(ours, agents=same).independent()
        with self.assertRaises(ConfigError):
            replace(ours, agents={}).independent()
