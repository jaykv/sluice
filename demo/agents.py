"""Stand-ins for four models: `python agents.py <model>`, prompt on stdin, like a real agent CLI.

They make the mistakes worth demonstrating. first builds well. second ships a bug that its own
tests miss, and fixes it when shown. stubborn ships the same bug and never fixes it. third and
fourth review by running the code, and third also cries wolf. mute approves without a review.
"""

import json
import sys
from pathlib import Path

GOOD = '''
    def remaining(self, key: str, now: int) -> int:
        """How many requests would be admitted right now."""
        tat = self.store.get(key)
        used = 0 if tat is None else max(tat - now, 0)
        return (self.limit - used) // self.interval
'''
BAD = GOOD.replace("max(tat - now, 0)", "tat - now")
TEST = '''
    def test_remaining(self) -> None:
        self.assertEqual(self.limiter.remaining("k", 0), 3)
        self.limiter.allow("k", 0)
        self.assertEqual(self.limiter.remaining("k", 0), 2)
'''
REPRO = '''
import sys
from sample.limiter import Limiter, MemoryStore

limiter = Limiter(MemoryStore(), interval=10, burst=3)
limiter.allow("k", 0)
claimed = limiter.remaining("k", 50)
admitted = sum(limiter.allow("k", 50) for _ in range(9))
sys.exit(1 if claimed != admitted else 0)
'''
WOLF = "import sys\nsys.exit(0)\n"


def edit(path: str, old: str, new: str) -> None:
    file = Path(path)
    text = file.read_text(encoding="utf-8")
    assert old in text, f"{old!r} is not in {path}"
    file.write_text(text.replace(old, new), encoding="utf-8")


def build(model: str, prompt: str) -> None:
    if "It was blocked" in prompt:
        if model != "stubborn":
            edit("sample/limiter/limiter.py", BAD, GOOD)
    elif "how many requests are left" in prompt:
        body = GOOD if model == "first" else BAD
        edit("sample/limiter/limiter.py", "\n    def sweep(", f"{body}\n    def sweep(")
        edit("tests/test_limiter.py", "\n    def test_keys_are", f"{TEST}\n    def test_keys_are")
    elif "Rename the limit attribute" in prompt:
        for path in ("sample/limiter/limiter.py", "tests/test_limiter.py"):
            edit(path, "self.limit)", "self.capacity)")
        edit("sample/limiter/limiter.py", "self.limit =", "self.capacity =")
    elif "Say what a tick is" in prompt:
        edit("sample/limiter/core.py", "A key's whole", "A tick is any unit of time you pick. A key's whole")


def review(model: str) -> None:
    labels = sorted(path.name for path in Path().iterdir() if path.is_dir())
    findings: dict[str, list[dict[str, object]]] = {label: [] for label in labels}
    asked = any("def remaining" in Path(f"{label}.diff").read_text("utf-8") for label in labels)
    for label in labels:
        if asked:
            findings[label].append({"title": "remaining() promises more than is admitted",
                                    "files": {"repro.py": REPRO}, "run": ["python", "repro.py"]})
        if model == "third":
            findings[label].append({"title": "this feels fragile",
                                    "files": {"wolf.py": WOLF}, "run": ["python", "wolf.py"]})
    print("Here is what I found.\n" + json.dumps({"findings": findings, "prefer": labels[0]}))


if __name__ == "__main__":
    model = sys.argv[1].split("-")[0]
    if model == "mute":
        print("LGTM")
    elif model in ("first", "second", "stubborn"):
        build(model, sys.stdin.read())
    else:
        review(model)
