---
name: perf-analysis
description: Find and prove a speed or memory improvement. Read before optimising anything, or when a benchmark moved.
---

# Performance analysis

- **P1** Measure first. The slow part is rarely where it looks, so do not touch code before a counter
  points at it.
- **P2** Count work, not time: instructions, allocations, bytes, round trips. Use time only to check
  that the counter you chose matters to a person.
- **P3** Compare old and new interleaved, in the order old, new, new, old. Numbers taken an hour
  apart compare the machine with itself.
- **P4** Look for work that need not happen at all, then work done twice, then a better algorithm.
  Making each step quicker comes last.
- **P5** Say what the size of the input is and how the cost grows with it. A win at ten items can be a
  loss at ten thousand.
- **P6** Check what paid for it. Speed bought with memory, clarity or a rare slow case is a trade, and
  the project goals say whether it is a good one.
- **P7** If the gain is inside the noise, there is no gain. Revert it and keep the simpler code.
- **P8** Leave the benchmark that shows the gain, so that nobody can lose it without noticing.
