# Working here

- Decide with the skills in `.agents/skills/`. Read them fresh each time, they change.
- Nothing is pushed to main. Finished work goes to `submit/<task>` through `sluice run`, and the
  queue lands it.
- `sluice check` runs the whole gate. Add names to run a part: `sluice check tests`.
- A rule a machine can check belongs in a check, a type or a test. Only judgment goes in a skill.
- Changing a skill needs `sluice eval skill <name>` first. The gate checks the receipt.
- `sluice autonomy` says which kinds of decision you may take alone.
