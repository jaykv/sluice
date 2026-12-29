---
name: project-goals
description: What success means here, in order, and the bar that proves it. Read when choosing what to work on, when two goals conflict, or before calling anything done.
---

# Project goals

What this project is for: a rate limiter that is never wrong, and a factory that can change it all
day without breaking it. Replace this paragraph and the bars below with your own.

## Priority order

- **G1** Never admit more than the limit. Any doubt about correctness outranks everything below.
- **G2** main is always releasable. When it is red, getting it green is the only task.
- **G3** Callers can understand what happened to them: a refusal says when to come back.
- **G4** Less work per decision, then less memory per key.
- **G5** New abilities come last, and only if G1 to G4 hold with them in.

## How we know

- **G6** The limiter succeeds when no schedule of callers can exceed the limit. Bar: proved for one
  call, simulated for many.
- **G7** The queue succeeds when a bad change costs its author time and nobody else. Bar: how often
  main is reverted, and how long a good change waits.
- **G8** Review succeeds when it finds what the gate cannot. Bar: the share of findings that
  reproduce, and bugs found after landing that a reviewer had seen.
- **G9** Measure the thing itself. Coverage, commit counts and lines written are not goals, and
  improving one without its goal is a loss.

## Choosing the next task

- **G10** Take the most urgent goal that is not met, then the smallest change that moves its bar. If
  every bar is met, raise one or stop. Do not invent work.
- **G11** A task whose effect on a bar cannot be stated is research. Do that first, as its own task.

## Done

Done means the bar moved, or held while something else improved, and you can show the numbers from
before and after. If a goal and a principle conflict, the principle's invariants win.
