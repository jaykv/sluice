"""Blinding and repros, then the whole factory end to end with scripted agents."""

import unittest
import unittest.mock
from pathlib import Path

from demo.__main__ import SECRET, TASKS, play, project
from sluice import attest
from sluice.config import load
from sluice.flow import Factory, Outcome, Repro, TaskError, confirmed, last_json, load_task, parse_review
from sluice.git import Git, scratch
from sluice.proc import agent_env


class Reading(unittest.TestCase):
    def test_last_json(self) -> None:
        self.assertEqual(last_json('first {"a": 1} then {"b": {"c": 2}} bye'), {"b": {"c": 2}})
        self.assertIsNone(last_json("no { json"))

    def test_an_unreadable_review_is_not_an_approval(self) -> None:
        for text in ("LGTM", '{"prefer": "X"}', '{"findings": {"X": []}, "prefer": "X"}',
                     '{"findings": {"X": [{}], "Y": []}, "prefer": "X"}', "[]"):
            self.assertIsNone(parse_review(text, ["X", "Y"]), text)

    def test_a_good_review(self) -> None:
        review = parse_review('{"findings": {"X": [{"title": "t", "run": ["a"]}], "Y": []},'
                              ' "prefer": "Z"}', ["X", "Y"])
        assert review is not None
        self.assertEqual(review.findings, {"X": (Repro("t", (), ("a",)),), "Y": ()})
        self.assertIsNone(review.prefer, "Z is not an option")

    def test_tasks(self) -> None:
        with scratch() as folder:
            path = folder / "ok-task.toml"
            path.write_text('title="t"\nproject="feature"\ngoal="g"\ndone_when=["d"]\n')
            self.assertEqual(load_task(path).priority, 1)
            path.write_text('title="t"\n')
            with self.assertRaises(TaskError):
                load_task(path)
            with self.assertRaises(TaskError):
                load_task(path.rename(folder / "Bad Name.toml"))


class LiveRepros(unittest.TestCase):
    def shows(self, code: str, name: str = "r.py") -> bool:
        with scratch() as folder:
            tree = folder / "tree"
            tree.mkdir()
            return confirmed(Repro("t", ((name, code),), ("{python}", name)), tree, 30)

    def test_only_exit_1_twice_shows_a_bug(self) -> None:
        self.assertTrue(self.shows("raise SystemExit(1)"))
        self.assertFalse(self.shows("raise SystemExit(0)"))
        self.assertFalse(self.shows("raise SystemExit(2)"), "a broken repro")
        flaky = "from pathlib import Path\np = Path('ran')\nn = p.exists()\np.touch()\n"
        self.assertFalse(self.shows(flaky + "raise SystemExit(0 if n else 1)"))

    def test_cannot_write_outside_its_copy(self) -> None:
        self.assertFalse(self.shows("raise SystemExit(1)", "../r.py"))

    def test_needs_a_command(self) -> None:
        self.assertFalse(confirmed(Repro("t", (), ()), Path(), 1))


class Secrets(unittest.TestCase):
    def test_agents_never_see_them(self) -> None:
        with unittest.mock.patch.dict("os.environ", {"SLUICE_ATTEST_KEY": "k", "GH_TOKEN": "t"}):
            self.assertFalse({"SLUICE_ATTEST_KEY", "GH_TOKEN"} & set(agent_env()))


class SecondRound(unittest.TestCase):
    def play(self, **models: str) -> Outcome:
        """The first demo task, with other builders."""
        with scratch() as folder:
            work = project(folder)
            text = (work / "sluice.toml").read_text(encoding="utf-8")
            for old, new in models.items():
                text = text.replace(f'model = "{old}"', f'model = "{new}"')
            (work / "sluice.toml").write_text(text, encoding="utf-8")
            config = load(work)
            git = Git(work)
            base = git("rev-parse", "HEAD")
            outcome = Factory(config, SECRET, seed=0).run(TASKS[0], base)
            if outcome.commit:
                seal = git.trailers(outcome.commit)
                self.assertTrue(attest.verify(SECRET, git.tree(outcome.commit), base, seal))
                self.assertNotIn("second", git("log", "-1", "--format=%B%an%ae", outcome.commit))
            return outcome

    def test_a_blocked_builder_gets_the_repro_and_one_more_try(self) -> None:
        outcome = self.play(first="stubborn")
        self.assertEqual((outcome.status, outcome.rounds), ("submitted", 2))
        rounds = outcome.record["rounds"]
        self.assertEqual(set(rounds[0]["blocked"]), {"builder_a", "builder_b"})
        self.assertEqual(rounds[1]["winner"], "builder_b")

    def test_unsettled_after_two_rounds_goes_to_the_coordinator(self) -> None:
        outcome = self.play(first="stubborn", second="stubborn-2")
        self.assertEqual((outcome.status, outcome.rounds), ("escalated", 2))
        self.assertIsNone(outcome.commit)

    def test_no_readable_review_means_no_landing(self) -> None:
        outcome = self.play(fourth="mute")
        self.assertEqual(outcome.status, "escalated")
        self.assertIn("no readable review", outcome.reason)


class EndToEnd(unittest.TestCase):
    def test_the_demo(self) -> None:
        said: list[str] = []
        result = play(said.append)
        self.assertEqual({o.status for o in result.outcomes.values()}, {"submitted"})
        first = result.outcomes["remaining"].record["rounds"][0]
        self.assertEqual(list(first["blocked"]), ["builder_b"])
        self.assertEqual(first["winner"], "builder_a")
        self.assertEqual(first["findings"]["live"], ["remaining() promises more than is admitted"])
        self.assertGreater(first["findings"]["claimed"], 1, "crying wolf was dropped")
        fate = {event["id"]: event["event"] for event in result.events}
        # The rename and `remaining` each pass alone and break together. Whichever is later goes.
        self.assertEqual(sorted(fate.values()), ["bounced", "landed", "landed"])
        self.assertEqual(fate["explain-ticks"], "landed")
        self.assertEqual(result.parents_per_commit, [1, 1, 0], "a merge commit on main")
