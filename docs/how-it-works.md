# How it works, and why

## Blinded build and review

`sluice run` (`internal/flow`) takes one task file.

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

`internal/queue` is the only thing that writes to main.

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
| Edge cases in arithmetic | Proofs over every int, read from the shipped source | `internal/prove`, `proofs/` |
| Tests that check nothing | Planted bugs that must be noticed | `internal/mutate` |
| Races | Seeded simulation that replays exactly | `internal/sim` |
| Slow creep in speed and memory | Counters, interleaved base, change, change, base | `internal/bench` |
| Checks that silently did nothing | A minimum amount of work per check | `internal/gate` |

These are held to their own standard. The queue's code is itself run in the simulator, with crashes, a
gate that goes quiet and somebody pushing to main by hand. A proof whose assumptions can never hold is
rejected. The search step of the bisect is proved, and the tests of the queue, the batching and the bisect
have to kill planted bugs.

An example of why more than one kind is needed: `Limiter.Sweep` was first written without its `slack`
argument. Its proof held, since the proof is about one moment in time. The simulator then found a schedule
in which a slow caller with an old clock got a burst twice. There is still a test that looks for it.

### The prover

`sluice prove` needs no outside prover and no compiler. It reads the Go source, follows every path through
the function and turns each claim into a question about whole numbers: is there any input that breaks it? It
eliminates one variable at a time until nothing is left to break. It also proves that no step of the
arithmetic overflows an int64 on the way.

It gives one of three answers. Proved, false with the input that shows it, or undecided, which counts as a
failure. Its tests compare it with trying every point in thousands of small cases. While it was written it was
also compared with Z3 on 6,000 random problems: it was never wrong, and undecided on 2% of them.

**Limits.** Proofs cover pure Go functions of ints and bools: no loops, no strings, and multiplication and
division only by a constant. Planting bugs works on Go code only. For another language, use its own tools as
checks.

### The benchmark

`sluice go-counters` runs one Go test and counts every statement it executes, through Go's coverage tool.
The count is the same on every run and every system. It does not see time spent inside a statement, so the
test can log more counters, like allocations and bytes.

## Skills

Skills hold judgment. If a machine could tell right from wrong, the rule belongs in a check, and the skill
check rejects some obvious cases of that. Each skill is at most 450 words, each rule has an id, and each
edit needs a receipt from a blinded eval of that exact text. `docs/growing-skills.md` has the whole loop.

A receipt is a file, so somebody could write one by hand. It is a guard against haste, not against malice.

## Using it on your own project

Run `sluice init` in the project. It writes `sluice.toml`, the skills with their cases, the three briefs
and a first task, and never replaces a file that is there. Then:

1. Put your test command in `sluice.toml`. Each check needs a `work` pattern that finds a number in its output,
   like `(\d+) passed`, or that matches once per piece of work, like `^ok`. Until then the gate stays red.
2. For mutation in another language, use its own tool as a check: Stryker, cargo-mutants, PIT. For Go, copy the
   `[mutation]` section of this repository.
3. For benchmarks, any command that prints a line of JSON counters works. Copy the `[bench]` section.
4. List what must land alone as `core`, and set `may_touch` for each project.

## The gate on three systems

`sluice queue` runs the checks on the machine it is on. One machine is one system, so to hold a change to Linux,
macOS and Windows at once you need machines for each. GitHub Actions is the way sluice knows, and it is off unless
you ask for it:

1. `sluice init --github-actions` adds three workflows: the gate, the queue and a weekly audit. From then on they
   run on GitHub, and in a private repository they use up paid minutes.
2. They download sluice from this repository's releases. While it is private, give your project a secret
   `SLUICE_DOWNLOAD_TOKEN` that can read it.
3. `sluice queue --gate github` starts the gate there and waits for it. It needs a token in `GH_TOKEN` or a
   signed-in `gh`.
4. To run the queue itself there, set the secret `SLUICE_ATTEST_KEY` to your key and the repository variable
   `SLUICE_QUEUE` to `actions`.

## What it needs at run time

| For | It needs |
| --- | --- |
| Everything | git 2.40 or later |
| `demo`, `init`, `prove`, `examples`, `tasks`, `autonomy`, `lint-skills` | Nothing more |
| `run`, `eval`, `autonomy --measure` | The agent commands named in `sluice.toml` |
| `check`, `mutate`, `bench` | Whatever your project's own tests need. For this repository that is Go. |
| `queue --gate github` | A token in `GH_TOKEN`, or a signed-in `gh` |

## Where it came from

The first version was in Python. Before that was removed, it ran on thousands of random inputs and its answers
were written to `testdata/parity/`: whole queue runs with crashes in the gate, batches, searches, eval decisions,
replies, receipts and the limiter. The tests hold the Go version to them.
