# Working here

- Decide with the skills in `.agents/skills/`. Read them fresh each time, they change.
- Nothing is pushed to main. Finished work goes to `submit/<task>` through `sluice run`, and the
  queue lands it.
- Build with `go build .`, which leaves the program here as `sluice`. `./sluice check` runs the whole
  gate. Add names to run a part: `./sluice check tests`.
- The program has to stay a single file that needs only git beside it. A new dependency, cgo or a call to
  another tool needs a very good reason.
- A rule a machine can check belongs in `internal/`, a type or a test. Only judgment goes in a skill.
- Changing a skill needs `./sluice eval skill <name>` first. The gate checks the receipt.
- `./sluice autonomy` says which kinds of decision you may take alone.
- `template/`, `.agents/`, `evals/` and `projects/` are built into the program for `sluice init`.

How it all fits together: `README.md`. Why it is built this way: `docs/how-it-works.md`.
