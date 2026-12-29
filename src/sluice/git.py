"""Git plumbing. Nothing here needs a checkout except `checkout`."""

import os
import shutil
import stat
import subprocess
import tarfile
import tempfile
from collections.abc import Callable, Iterator, Mapping
from contextlib import contextmanager
from io import BytesIO
from pathlib import Path
from typing import Any

QUEUE_IDENTITY = "sluice-queue <queue@sluice.invalid>"


class GitError(Exception):
    pass


def _force(function: Callable[..., Any], path: str, _: BaseException) -> None:
    os.chmod(path, stat.S_IWRITE)  # Windows will not delete read-only git objects
    function(path)


def remove(path: Path) -> None:
    if path.exists():
        if hasattr(shutil.rmtree, "avoids_symlink_attacks") and os.name != "nt":
            shutil.rmtree(path)
        else:
            shutil.rmtree(path, onerror=lambda f, p, e: _force(f, p, e[1]))


@contextmanager
def scratch() -> Iterator[Path]:
    path = Path(tempfile.mkdtemp(prefix="sluice-")).resolve()
    try:
        yield path
    finally:
        remove(path)


class Git:
    def __init__(self, root: Path) -> None:
        self.root = root

    def raw(
        self, *args: str, stdin: bytes = b"", env: Mapping[str, str] | None = None
    ) -> tuple[int, bytes, str]:
        done = subprocess.run(
            ["git", *args], cwd=self.root, input=stdin, capture_output=True,
            env={**os.environ, **(env or {})},
        )
        return done.returncode, done.stdout, done.stderr.decode("utf-8", "replace")

    def __call__(self, *args: str, stdin: str = "", env: Mapping[str, str] | None = None) -> str:
        code, out, err = self.raw(*args, stdin=stdin.encode(), env=env)
        if code != 0:
            raise GitError(f"git {' '.join(args)}: {err.strip()}")
        return out.decode("utf-8", "replace").strip()

    def lines(self, *args: str) -> list[str]:
        return [line for line in self(*args).splitlines() if line]

    def ok(self, *args: str) -> bool:
        return self.raw(*args)[0] == 0

    def commit_tree(self, tree: str, parent: str, message: str, author: str, date: str) -> str:
        """A commit whose SHA depends only on its content, so a retry rebuilds the same one."""
        name, _, email = author.rstrip(">").partition(" <")
        env = {
            "GIT_AUTHOR_NAME": name, "GIT_AUTHOR_EMAIL": email, "GIT_AUTHOR_DATE": date,
            "GIT_COMMITTER_NAME": name, "GIT_COMMITTER_EMAIL": email, "GIT_COMMITTER_DATE": date,
        }
        return self("commit-tree", tree, "-p", parent, "-F", "-", stdin=message, env=env)

    def replay(self, commit: str, onto: str) -> str | None:
        """Cherry-pick `commit` onto `onto` without a checkout. None if it conflicts."""
        code, out, err = self.raw(
            "merge-tree", "--write-tree", "--no-messages", f"--merge-base={commit}^", onto, commit
        )
        if code == 1:
            return None
        if code != 0:
            raise GitError(f"merge-tree: {err.strip()}")
        tree = out.decode().split()[0]
        message = self("log", "-1", "--format=%B", commit)
        message += f"\nSluice-Submission: {commit}\n"
        return self.commit_tree(
            tree, onto, message, QUEUE_IDENTITY, self("log", "-1", "--format=%aI", commit)
        )

    def tree(self, commit: str) -> str:
        return self("rev-parse", f"{commit}^{{tree}}")

    def trailers(self, commit: str) -> dict[str, str]:
        text = self("log", "-1", "--format=%(trailers:only,unfold)", commit)
        pairs = (line.partition(": ") for line in text.splitlines())
        return {key: value.strip() for key, _, value in pairs}

    def export(self, commit: str, to: Path) -> None:
        """The files of a commit with no history: nothing in there says who wrote them."""
        code, out, err = self.raw("archive", "--format=tar", commit)
        if code != 0:
            raise GitError(f"archive: {err.strip()}")
        to.mkdir(parents=True, exist_ok=True)
        with tarfile.open(fileobj=BytesIO(out)) as tar:
            tar.extractall(to, filter="data")

    @contextmanager
    def checkout(self, commit: str) -> Iterator[Path]:
        with scratch() as folder:
            path = folder / "tree"
            self("worktree", "add", "--detach", "--quiet", str(path), commit)
            try:
                yield path
            finally:
                self.raw("worktree", "remove", "--force", str(path))
                self.raw("worktree", "prune")
