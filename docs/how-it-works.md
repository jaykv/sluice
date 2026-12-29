# How it works, and why

## Blinded build and review

`sluice run` (`src/sluice/flow.py`) takes one task file.

1. Two builders each get a copy of main with no history and no remote. Neither is told about the other.
2. The quick checks run first. A candidate that fails them is not worth a reviewer's time.
3. Each reviewer gets the candidates as folders named X and Y, in its own random order, with no
   authors, dates or messages. A change that signs its author's name is sent back.
4. A finding needs a repro: files to add and a command to run. It is run in a clean copy, twice. Only
   exit 1 both times counts. The rest is dropped.
5. Every repro that holds for one candidate is tried on the other. A candidate with none against it is
   clean.
6. The clean candidate with more votes wins, then the smaller diff. If there is none, both builders get
   their repros and one more round. After that the task goes to the coordinator.

The four roles must be four different models, or nothing starts. Models from the same maker still share
some blind spots, so mix makers if you can.

The winner becomes one commit on `submit/<task>`, signed with `SLUICE_ATTEST_KEY`. The signature covers
the tree, its parent and the task, so what lands is what was reviewed. Agents never see the key: it is
removed from their environment, along with GitHub's tokens.

**Limits.** A repro proves that something exits 1, not that the behaviour is wrong. A reviewer could
assert nonsense, and a builder would have to satisfy it. The escalation after two rounds is what catches
that. Agents and their repros also run as you, on your machine. Use a container or a throwaway machine.

## The merge queue

`src/sluice/queue.py` is the only thing that writes to main.

- **Batches of up to 3.** Waiting changes are replayed one on top of the other. The last commit of that
  chain is gated, and if it is green, main moves to that very commit. No commit is made after the test,
  so there is no untested merge.
- **Core lands alone.** Paths listed as core never share a batch.
- **Bisect.** If the batch is red, prefixes of the same chain are gated, at most log2(N) of them. The green
  prefix lands, since it was tested as it stands. The first red change bounces. The rest try again.
- **Fail closed.** Green, red and no answer are three different things. A cancelled job, a missing system or
  an API error is no answer: nothing lands and nobody is blamed.
- **Stop the line.** Before the first change in a chain is blamed, main itself is gated. If main is red, the
  queue stops.
- **One atomic push.** Moving main, retiring submissions and writing the ledger happen together or not at
  all, and only if main has not moved. A crash leaves nothing to repair.

The ledger is a file on the branch `sluice/ledger`: every landing and every bounce, with the reason.

**Limits.** "Sole writer" is a rule the repository has to enforce. See the setup in the README. Without
that, the audit still reports any push that went around the queue, after the fact.

## Shift left

| Bug | Caught by | Where |
| --- | --- | --- |
| Edge cases in arithmetic | Proofs over every integer, read from the shipped source | `src/sluice/prove.py`, `proofs/` |
| Tests that check nothing | Planted bugs that must be noticed | `src/sluice/mutate.py` |
| Races | Seeded simulation that replays exactly | `src/sluice/sim.py` |
| Slow creep in speed and memory | Counters, interleaved base, change, change, base | `src/sluice/bench.py` |
| Checks that silently did nothing | A minimum amount of work per check | `src/sluice/checks.py` |

These are held to their own standard. The queue's code is itself run in the simulator, with crashes, a
gate that goes quiet and somebody pushing to main by hand. A proof whose assumptions can never hold is
rejected. The search step of the bisect is proved, and the tests of the queue, the batching and the bisect
have to kill planted bugs.

An example of why more than one kind is needed: `Limiter.sweep` was first written without its `slack`
argument. Its proof held, since the proof is about one moment in time. The simulator then found a schedule
in which a slow caller with an old clock got a burst twice. That seed is still a test.

**Limits.** The proofs cover pure integer functions: no loops, no strings. The benchmark counts Python
bytecode, which is exact but blind to time spent in C. For a compiled project, print the instructions
retired from `perf stat` as your counter. The mutation tester understands Python only.

## Skills

Skills hold judgment. If a machine could tell right from wrong, the rule belongs in a check, and the skill
check rejects some obvious cases of that. Each skill is at most 450 words, each rule has an id, and each
edit needs a receipt from a blinded eval of that exact text. `docs/growing-skills.md` has the whole loop.

A receipt is a file, so somebody could write one by hand. It is a guard against haste, not against malice.

## Using it on your own project

The factory only cares about commands and what they print. For a project in another language:

1. Copy `src/sluice`, `pyproject.toml`, `sluice.toml`, `.agents/`, `evals/`, `projects/` and `.github/`.
2. Replace the checks in `sluice.toml` with your own. Each needs a `work` pattern that finds a number in
   its output, like `(\d+) passed`, and a minimum.
3. For mutation, use a tool for your language as a check: Stryker, cargo-mutants, PIT.
4. For benchmarks, any command that prints a line of JSON counters works.
5. List what must land alone as `core`, and set `may_touch` for each project.
