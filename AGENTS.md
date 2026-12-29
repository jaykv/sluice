# Working here

- Decide with the skills in `.agents/skills/`. Read them fresh each time, they change.
- Nothing is pushed to main. Finished work goes to `submit/<task>` through `sluice run`, and the
  queue lands it.
- `python -m sluice check` runs the whole gate. Add names to run a part: `python -m sluice check tests`.
- A rule a machine can check belongs in `src/sluice/`, a type or a test. Only judgment goes in a skill.
- Changing a skill needs `python -m sluice eval skill <name>` first. The gate checks the receipt.
- `python -m sluice autonomy` says which kinds of decision you may take alone.

How it all fits together: `README.md`. Why it is built this way: `docs/how-it-works.md`.
