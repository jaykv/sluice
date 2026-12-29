# Growing the three skills

Three skills carry almost all the judgment here:

| Skill | Answers | Grows from |
| --- | --- | --- |
| `design-principles` | How should we build it? | Designs you overruled |
| `project-goals` | What matters most, and is it working? | Priorities you corrected |
| `empirical-research` | Is this idea any good? | Claims that turned out wrong |

With those written down, an agent can turn a new ask into a decision: research it against the
principles, weigh it against the goals, and act. `code-review` and `perf-analysis` apply the same
judgment to one kind of work. `create-skill` is how all of them change.

What is in them now is a starting point, written for the sample limiter. It becomes yours in three
stages.

## 1. In the loop: write down what you decide

Edit `project-goals` first. Replace the first paragraph, put your own goals in order, and give each a
bar you could measure this week. Then read `design-principles` and strike what you do not believe.

Now work normally. Whenever you overrule an agent, or answer a question it asked, keep the decision:

```sh
sluice decision shared-cache --skill design-principles --area storage \
  --situation "Two services need the same cache. One writes rarely, the other all day." \
  --chose "One service owns it and the other asks" \
  --over "Both write, with a lock" --over "A cache each, synced nightly" \
  --because "I never want to debug a lost update again"
```

That takes a minute, and it is the only part nobody can do for you. Write the situation without giving
away the answer, and list options that a sensible person would consider. One decision in three is
marked `open`. The rest are `held-out`: they are for measuring, so keep them away from whoever edits
the skill.

## 2. Turning friction into rules

When two or three open cases point the same way, write the rule behind them. Then find out whether it
helps:

```sh
sluice eval skill design-principles
```

Agents with the old text and agents with the new text face the same situations, with the options
shuffled. Code compares their choices with yours. If you changed or added a rule, it has to win
clearly. If you only cut text, it has to not lose. The result is written to `evals/receipts/`, and the
gate refuses a changed skill without one that matches.

Every so often, look for passengers:

```sh
sluice eval ablate design-principles --repeats 5
```

It removes one rule at a time. A rule whose absence changes nothing is cut, however true it is.

## 3. Out of the loop, one area at a time

```sh
sluice autonomy --measure
```

It asks agents to decide your held-out cases and counts how often they pick what you picked:

```
ask me  priority: agreed on 6 of 7, so at least 55% (needs 80%)
decide  storage: agreed on 14 of 14, so at least 84% (needs 80%)
```

The percentage is a cautious lower bound, so a lucky streak of five earns nothing. Eleven straight
agreements are about the least that gets an area to 80%. `decide` means the coordinator settles that
kind of question alone and tells you afterwards. `ask me` means it brings you the options and its
pick.

Autonomy is tied to the exact text that earned it. Edit a skill and its areas go back to `ask me` until
you measure again. Raise `autonomy_floor` in `sluice.toml` for work where a wrong call is expensive.

The template cases that ship here are marked `example = true` and never count towards autonomy, because
they are not your decisions. Delete them as yours come in. `sluice audit` lists how many are left.

## When it goes wrong

- **Agents agree with you, and you still dislike the results.** The options in your cases are too easy.
  Add the alternatives you really hesitated over.
- **Every edit loses.** Agents already do this without being told. Cut the rule and spend the words
  elsewhere.
- **Two rules keep colliding.** The order between them is the missing rule.
- **A rule needs an exception for the third time.** It is two rules.
