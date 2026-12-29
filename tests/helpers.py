from pathlib import Path

from sluice.config import Config, load
from sluice.git import Git

ROOT = Path(__file__).resolve().parent.parent


def repository(folder: Path, files: dict[str, str]) -> Git:
    """A fresh repository with one commit, whatever this machine's git settings say."""
    folder.mkdir(parents=True, exist_ok=True)
    git = Git(folder)
    git("init", "--quiet", "-b", "main")
    for key, value in (("user.name", "t"), ("user.email", "t@t.invalid"),
                       ("commit.gpgsign", "false"), ("core.autocrlf", "false")):
        git("config", key, value)
    save(git, files, "start")
    return git


def save(git: Git, files: dict[str, str], message: str) -> str:
    for name, text in files.items():
        path = git.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8", newline="\n")
    git("add", "--all")
    git("commit", "--quiet", "-m", message)
    return git("rev-parse", "HEAD")


def config() -> Config:
    return load(ROOT)
