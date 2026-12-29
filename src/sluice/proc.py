"""Run commands. Placeholders like {python} are filled in so commands work on every OS."""

import os
import subprocess
import sys
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path

SECRET_PREFIXES = ("SLUICE_", "GH_", "GITHUB_", "ACTIONS_")


@dataclass(frozen=True)
class Result:
    code: int
    out: str
    timed_out: bool = False


def fill(cmd: Sequence[str], **values: str) -> list[str]:
    values = {"python": sys.executable} | values
    filled = []
    for part in cmd:
        for key, value in values.items():
            part = part.replace("{" + key + "}", value)
        filled.append(part)
    return filled


def agent_env() -> dict[str, str]:
    """The environment for agents and for code they wrote: no signing key, no GitHub token."""
    return {k: v for k, v in os.environ.items() if not k.upper().startswith(SECRET_PREFIXES)}


def tree_env(tree: Path, base: Mapping[str, str] | None = None) -> dict[str, str]:
    """Import from this tree first, whatever is installed."""
    env = dict(os.environ if base is None else base)
    env["PYTHONPATH"] = os.pathsep.join([str(tree / "src"), str(tree)])
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    env["PYTHONUTF8"] = "1"
    return env


def run(
    cmd: Sequence[str],
    cwd: Path,
    env: Mapping[str, str] | None = None,
    timeout: float | None = None,
    stdin: str = "",
) -> Result:
    try:
        done = subprocess.run(
            cmd, cwd=cwd, env=env, input=stdin, timeout=timeout, encoding="utf-8",
            errors="replace", stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        )
    except subprocess.TimeoutExpired as late:
        partial = late.stdout or b""
        text = partial.decode("utf-8", "replace") if isinstance(partial, bytes) else partial
        return Result(124, text, timed_out=True)
    except FileNotFoundError as missing:
        return Result(127, str(missing))
    return Result(done.returncode, done.stdout)
