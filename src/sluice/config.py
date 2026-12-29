"""sluice.toml, parsed into types. Anything missing or misspelled is an error."""

import tomllib
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

ROLES = ("builder_a", "builder_b", "reviewer_1", "reviewer_2")


class ConfigError(Exception):
    pass


@dataclass(frozen=True)
class QueueConfig:
    remote: str
    main: str
    max_batch: int
    gate_retries: int
    core: tuple[str, ...]


@dataclass(frozen=True)
class Check:
    name: str
    run: tuple[str, ...]
    work: str  # regex with one group: how much work the check says it did
    min_work: int  # below this the check fails, whatever its exit code


@dataclass(frozen=True)
class GateConfig:
    workflow: str
    required: tuple[str, ...]
    timeout_minutes: int
    checks: tuple[Check, ...]


@dataclass(frozen=True)
class Agent:
    model: str
    cmd: tuple[str, ...]


@dataclass(frozen=True)
class FlowConfig:
    max_rounds: int
    agent_timeout_minutes: int
    repro_timeout_seconds: int
    quick: tuple[str, ...]  # names of gate checks a candidate must pass before review


@dataclass(frozen=True)
class Project:
    charter: str
    may_touch: tuple[str, ...]


@dataclass(frozen=True)
class MutationTarget:
    path: str
    tests: tuple[str, ...]


@dataclass(frozen=True)
class MutationConfig:
    copy: tuple[str, ...]
    sample: int
    timeout_seconds: int
    targets: tuple[MutationTarget, ...]


@dataclass(frozen=True)
class BenchConfig:
    rounds: int
    tolerance: dict[str, float]
    cases: dict[str, tuple[str, ...]]


@dataclass(frozen=True)
class EvalConfig:
    alpha: float
    min_trials: int
    autonomy_floor: float
    max_skill_words: int


@dataclass(frozen=True)
class Config:
    root: Path
    queue: QueueConfig
    gate: GateConfig
    flow: FlowConfig
    agents: dict[str, Agent]
    projects: dict[str, Project]
    mutation: MutationConfig
    bench: BenchConfig
    evals: EvalConfig = field(repr=False)

    def independent(self) -> None:
        """Four roles, four different models: nobody reviews work from their own model."""
        missing = [role for role in ROLES if role not in self.agents]
        if missing:
            raise ConfigError(f"no agent configured for {', '.join(missing)}")
        models = [self.agents[role].model for role in ROLES]
        if len(set(models)) != len(models):
            raise ConfigError(f"builders and reviewers must be four different models, got {models}")


def _strings(value: Any) -> tuple[str, ...]:
    if not isinstance(value, list) or not all(isinstance(item, str) for item in value):
        raise ConfigError(f"expected a list of strings, got {value!r}")
    return tuple(value)


def _table(kind: type[Any], raw: dict[str, Any], **ready: Any) -> Any:
    """Build a dataclass from a TOML table. Unknown and missing keys raise."""
    values = {
        key: _strings(value) if isinstance(value, list) and key not in ready else value
        for key, value in raw.items()
    }
    try:
        return kind(**(values | ready))
    except TypeError as problem:
        raise ConfigError(f"[{kind.__name__}] {problem}") from None


def parse(text: str, root: Path) -> Config:
    raw = tomllib.loads(text)
    try:
        config = Config(
            root=root,
            queue=_table(QueueConfig, raw["queue"]),
            gate=_table(
                GateConfig,
                raw["gate"],
                checks=tuple(_table(Check, check) for check in raw["gate"]["checks"]),
            ),
            flow=_table(FlowConfig, raw["flow"]),
            agents={name: _table(Agent, agent) for name, agent in raw["agents"].items()},
            projects={name: _table(Project, item) for name, item in raw["projects"].items()},
            mutation=_table(
                MutationConfig,
                raw["mutation"],
                targets=tuple(_table(MutationTarget, t) for t in raw["mutation"]["targets"]),
            ),
            bench=_table(
                BenchConfig,
                raw["bench"],
                cases={name: _strings(cmd) for name, cmd in raw["bench"]["cases"].items()},
            ),
            evals=_table(EvalConfig, raw["evals"]),
        )
    except KeyError as key:
        raise ConfigError(f"sluice.toml has no {key}") from None
    if not config.gate.required or not config.gate.checks:
        raise ConfigError("a gate with no systems or no checks would pass everything")
    unguarded = [check.name for check in config.gate.checks if check.min_work < 1]
    if unguarded:
        raise ConfigError(f"min_work must be at least 1: {', '.join(unguarded)}")
    if not 1 <= config.flow.max_rounds <= 2:
        raise ConfigError("max_rounds must be 1 or 2")
    return config


def load(root: Path) -> Config:
    path = root / "sluice.toml"
    if not path.is_file():
        raise ConfigError(f"no sluice.toml in {root}")
    return parse(path.read_text(encoding="utf-8"), root)
