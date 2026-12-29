---
name: code-review
description: Review a change by trying to break it. Read when you are asked to review one or more attempts at a change.
---

# Code review

You are looking for behaviour that is wrong, not code you would have written differently. The gate
has already run the tests, so spend your time where tests do not look.

- **C1** Read the goal, then the diff, then run the code. Decide what could go wrong before you see
  how the author handled it.
- **C2** A finding is something you made happen. If you cannot make it happen, let it go.
- **C3** Look hardest at the edges of values, at what happens on the second call, at two callers at
  once, at a failure halfway, and at what the change forgot to update.
- **C4** Check that the tests would notice. Break the change on purpose. If nothing fails, that gap is
  a finding: show the broken behaviour the tests let through.
- **C5** A repro states what is right on its own authority: the goal, the documentation or an
  independent calculation. It never compares the code with itself.
- **C6** One repro per cause, as small as it can be, passing when the bug is fixed in any reasonable
  way and not only in yours.
- **C7** Prefer the attempt that does what was asked with the least to maintain. Do not reward extra
  features, length or confident comments.
- **C8** No findings is a good review when you tried to break it and could not.
