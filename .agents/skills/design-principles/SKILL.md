---
name: design-principles
description: Decide between designs. Tradeoffs, defaults and the invariants nothing may break. Read before choosing how to build something, or when two good options conflict.
---

# Design principles

Use these to decide without asking. Name the rule you leaned on, so a wrong call can be traced to
a wrong rule. When two rules pull apart, the earlier section wins.

## Invariants: never traded away

- **D1** State has one owner. If two things can write it, one of them must go through the other.
- **D2** When something is unknown, choose the outcome that can be undone. No answer is not a yes.
- **D3** A failure must be louder than a success. Work that was skipped is reported as skipped.

## Tradeoffs: which side we take

- **D4** Correct, then simple, then fast. Give up speed for clarity until a measurement objects.
- **D5** Make the wrong thing impossible before making it detectable, and detectable before
  documenting it. Prefer a type to a test, and a test to a sentence.
- **D6** Prefer deleting to adding. A new option, layer or dependency must remove more trouble
  than it brings.
- **D7** Solve the case in front of you. Generalise at the third real use, not the first.
- **D8** Pure logic in the middle, effects at the edge, so the hard part can be proved and
  replayed.

## Defaults: when nothing else decides

- **D9** Integers over floats, data over callbacks, the standard library over a package, a plain
  function over a class.
- **D10** Follow what the neighbouring code does, even if you would have done it differently.
  Change a convention everywhere or nowhere.

## When to ask

Ask the person only when the choice breaks an invariant, cannot be undone, or no rule here
settles it. Bring the options, your pick and the rule that is missing. Their answer belongs here.
