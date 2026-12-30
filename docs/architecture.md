# The Dichotomy: Deterministic Factory vs. Probabilistic Agents

`sluice` is built around one sharp boundary: **machines enforce everything that can be checked;
models only do what requires judgment.** Keeping those two halves separate is what lets a single
Go binary govern many coding agents without turning into a brittle prompt pile.

```mermaid
flowchart TB
  subgraph B["Probabilistic Half (Models propose & decide)"]
    T["tasks/*.toml"] --> F["Blinded Build & Review<br/>internal/flow"]
    S[".agents/skills/"] --> F
    E["Blinded Skill Evals<br/>internal/eval"] -.->|receipts gate edits| S
  end

  subgraph A["Deterministic Half (Machines verify & land)"]
    SB["OS Sandbox & Process Control<br/>internal/proc"]
    G["Tiered Parallel Gate<br/>internal/gate · prove · mutate · bench"]
    Q["Sole-Writer Merge Queue<br/>internal/queue · remote · attest"]
    AU["Audit & G7/G8 Telemetry<br/>internal/audit"]
    SB --> G --> Q --> M[(main)]
    Q --> AU
  end

  F -->|runs inside| SB
  F -->|signed submit/task| Q
  AU -.->|one-way ratchet: repeat bounces become checks| G
```

## Side by side

| Dimension | Deterministic Factory (Side A) | Probabilistic Agents & Judgment (Side B) |
| --- | --- | --- |
| **Question answered** | *Is this safe, verified, and releasable?* | *What should we build, and how?* |
| **Lives in** | `internal/proc`, `internal/gate`, `internal/queue`, `internal/prove`, `internal/mutate`, `internal/bench`, `internal/attest`, `internal/audit` | `internal/flow`, `.agents/skills/`, `internal/eval`, `projects/` |
| **Config sections** | `[queue]`, `[gate]`, `[prove]`, `[mutation]`, `[bench]` | `[flow]`, `[agents.*]`, `[projects.*]`, `[evals]` |
| **Failure mode** | **Fail closed** — missing work, timeout, flake, or invalid signature blocks landing | **Bounded & escalated** — crashed builder discarded, repros run twice, max 2 rounds |
| **Cost profile** | Cheap, repeatable, local CPU | Expensive, variable, model tokens |
| **How it changes** | Code, types, proofs, lint rules | Blinded A/B eval receipt (`sluice eval skill`) |

## The one-way ratchet

When an agent makes the same mistake twice, do **not** add another paragraph to `AGENTS.md` or a
skill. Move the rule downward from Side B into Side A:

1. **Observe** repeat bounces or flaky gates in `sluice audit` (the `Factory metrics (G7 / G8)` section) and `sluice tasks`.
2. **Encode** the lesson as a type, a proof in `proofs/`, a test that kills a mutant, or a check under `[[gate.checks]]`.
3. **Delete** the prose rule once the machine enforces it (`sluice eval ablate` finds rules that no longer add lift).

## Key knobs by half

- **Deterministic half (`sluice.toml`)**
  - `gate.parallel = true` — runs `flow.quick` checks concurrently first, then the remaining checks concurrently, reporting in deterministic order.
  - `queue.flake_retries = 1` — retries a `Red` gate once on the exact same SHA; if it turns `Green`, logs a `"flaky"` event in `sluice/ledger` instead of blaming an innocent submission.
  - `flow.sandbox = ["auto"]` — wraps agent and repro commands in macOS `sandbox-exec` (Seatbelt) or Linux `bwrap` (bubblewrap) with workspace-only writes and credential-path denies; fails closed if unavailable. Any custom prefix with `{dir}` also works.
- **Probabilistic half (`sluice init --preset ...`)**
  - `sluice init --preset claude` (default) — four Claude models.
  - `sluice init --preset mixed` — cross-vendor panel (`claude`, SpaceXAI `grok`, `codex`, `gemini`) to avoid single-vendor blind spots.
  - `sluice init --preset grok` — four SpaceXAI Grok models in headless mode.
  - Every `sluice run` records per-role `stats` (exit code, timeout, duration, output bytes) and `base_failing` repros in `.sluice/runs/*.json`, summarized by `sluice audit`.
