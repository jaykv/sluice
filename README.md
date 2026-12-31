# sluice

A software factory for coding agents. Many agents build at once, none of them reviews its own work, and
one gate decides what reaches main.

```mermaid
flowchart LR
  T([Task]) --> A[Builder A] & B[Builder B]
  A & B -->|as X and Y, no names| R1[Reviewer 1] & R2[Reviewer 2]
  R1 & R2 -->|one signed commit| Q[[Merge queue]]
  Q -->|exact commit| G{Gate}
  G -->|green| M[(main)]
  G -.->|red: bisect, bounce one, land the rest| Q
```

There are no pull requests. A change lands because it survived, not because somebody approved it.

- **Four models per task.** Two build without knowing about each other. Two others review without knowing who
  built what. A finding blocks only if its repro fails when it is run.
- **One writer.** The queue tests up to three changes together and moves main to the very commit it tested.
  When a batch fails, it finds the bad change in O(log N) runs, sends that one back and lands the rest.
- **Rules live in code.** Proofs, planted bugs, seeded simulation and benchmark gates run before every
  landing, and a check that did no work fails.
- **Judgment lives in three short skills,** and they grow with you. Each edit has to win a blinded A/B test, and
  agents earn the right to decide alone by agreeing with decisions you already made.

## Install

It is one file with nothing to install beside it but git. Each [release](https://github.com/jaykv/sluice/releases) has
one for Linux, macOS and Windows. While this repository is private, download it signed in:

```sh
gh release download --repo jaykv/sluice --pattern 'sluice-macos-arm64' --output sluice
chmod +x sluice && sudo mv sluice /usr/local/bin/
```

The others are `sluice-linux-amd64`, `sluice-linux-arm64`, `sluice-macos-amd64`, `sluice-windows-amd64.exe` and
`sluice-windows-arm64.exe`. If a browser downloaded the macOS one, it is blocked until you run
`xattr -d com.apple.quarantine sluice`, because it is not signed with an Apple certificate.

## See it run

```sh
sluice demo            # run the factory locally with scripted agents and no network
sluice init            # set up this repository (add --preset mixed for four vendors)
sluice serve --demo    # start the local HTTP and SSE API for sluice-ui
sluice inbox           # list pending human decisions and raw ideas
sluice help            # list every command
```

In the demo, one builder ships a bug that its own tests miss, and a reviewer proves it. Two changes that each
pass alone break each other in the queue, and the later one goes back.

[Architecture](docs/architecture.md) explains the split between the deterministic checks and the model steps.
[sluice-ui](https://github.com/jaykv/sluice-ui) is the separate control room app that connects to `sluice serve`.

## Control room

![Walkthrough of sluice-ui running against sluice serve --demo](https://raw.githubusercontent.com/jaykv/sluice-ui/main/docs/media/demo.gif)

[Full WebM recording](https://github.com/jaykv/sluice-ui/blob/main/docs/media/demo.webm)

| Morning briefing | Lander and gate walls |
| --- | --- |
| ![Morning briefing](https://raw.githubusercontent.com/jaykv/sluice-ui/main/docs/media/morning-briefing.png) | ![Lander and gate walls](https://raw.githubusercontent.com/jaykv/sluice-ui/main/docs/media/lander-walls.png) |

| Idea to task board | Skills and autonomy |
| --- | --- |
| ![Idea to task board](https://raw.githubusercontent.com/jaykv/sluice-ui/main/docs/media/idea-board.png) | ![Skills and autonomy](https://raw.githubusercontent.com/jaykv/sluice-ui/main/docs/media/skills-autonomy.png) |

## Run it with real agents

1. **Pick your agents.** `sluice.toml` defaults to `claude` with four models. Run `sluice init --preset mixed`
   for `claude`, `grok`, `codex`, and `gemini`. Any headless CLI that reads a prompt and edits files works.
   Set `sandbox = ["auto"]` under `[flow]` to wrap agents and repros in macOS Seatbelt or Linux `bwrap`.
2. **Make a signing key.** Only reviewed work carries its signature.
   ```sh
   export SLUICE_ATTEST_KEY=$(sluice keygen)
   ```
3. **Give it a task.** Agents and repros run as your user unless `flow.sandbox` is set, so enable the sandbox
   or run inside a container.
   ```sh
   sluice run tasks/remaining.toml
   ```
4. **Land it.** Run one queue, and only one:
   ```sh
   sluice queue --watch 30s
   ```
   It checks every candidate on this machine, in a clean copy of the exact commit. The git login needs
   permission to delete branches.
5. **Close the side door.** In Settings, Rules, add a ruleset for `main` that restricts updates and allows only
   the queue's identity to bypass it. A private repository needs GitHub Pro or higher for that. Until then
   `sluice audit` reports pushes that went around the queue.

Nothing here uses GitHub Actions. The price of that is one system per gate: a change that breaks only on Windows
passes a gate on Linux. [The gate on three systems](docs/how-it-works.md#the-gate-on-three-systems) says how to turn
Actions on if you want that later.

## The three projects

Open three long-running agent sessions, in whatever tool you use, and give each its brief from `sluice charter`:

| Project | Looks after | Brief |
| --- | --- | --- |
| Coordinator | Strategy, triage, audits. The one you talk to. | `sluice charter coordinator` |
| Feature engine | Core builds and fixes | `sluice charter feature` |
| Performance engine | Build and runtime speed | `sluice charter performance` |

They share nothing but the repository: tasks in `tasks/`, results on the ledger. The queue bounces work
outside a project's own ground.

## The skills

| Decide | Ship | Evolve |
| --- | --- | --- |
| [design-principles](.agents/skills/design-principles/SKILL.md) | [code-review](.agents/skills/code-review/SKILL.md) | [create-skill](.agents/skills/create-skill/SKILL.md) |
| [project-goals](.agents/skills/project-goals/SKILL.md) | [perf-analysis](.agents/skills/perf-analysis/SKILL.md) | |
| [empirical-research](.agents/skills/empirical-research/SKILL.md) | | |

The first column is the core. [Growing the three skills](docs/growing-skills.md) shows how to make them yours: stay
in the loop, keep the decisions you make, turn them into rules, and hand over one area at a time.

All six start out marked `untested`, because nobody has run their evals with real models yet.
`sluice eval skill design-principles --alone` does that for one of them.

## What is where

| Path | |
| --- | --- |
| `sluice.toml` | Every limit, check, agent and project |
| `internal/`, `main.go` | The factory |
| `sample/` | A rate limiter for the factory to work on. Replace it with your project. |
| `proofs/` | What the limiter and the queue promise, proved by `sluice prove` |
| `evals/` | Decisions to test skills on, and the receipts |
| `template/` | What `sluice init` writes, along with the skills and briefs |

To build it yourself: `go build .`, then `./sluice check` for the full gate. `tools/release.sh v0.2.0` builds the
six release files on one machine and runs the one for that machine with nothing but git in reach. To publish them:

```sh
gh release create v0.2.0 dist/* --repo jaykv/sluice --title v0.2.0 --notes "One file per system."
```

[How it works, and why](docs/how-it-works.md) covers the design, its limits and other languages.

## What has been tried

- The full gate, with all the tests, has passed on Linux, macOS and Windows, built from source on each.
- Of the release files, the Linux amd64 one has been run. The others are built the same way from the same code,
  but nobody has run those exact files yet.
- The queue, bisect and landing have run on real git repositories on one machine, in the demo and the tests, and
  under simulated crashes and races. They have not yet landed anything on GitHub.
- The flow has run with scripted agents only, not with real models. Neither have the skill evals.

## Credit

The idea is not ours. It comes from poteto, who described a project run this way on X in December 2026: three
cooperating agent projects, blinded build and review, a sole-writer queue with an exact-commit gate on three
systems, checks shifted left and three elemental skills. This is an independent implementation written from
that description. It shares no code with the original, and the results reported there are not results of this
repository.
