"""Counts the limiter's work. Prints one JSON object, lower is better.

ops is the number of bytecode instructions executed, the closest thing Python has to a hardware
counter: exact and repeatable. It does not see time spent inside C code. For a compiled project,
print instructions retired from `perf stat` here instead.
"""

import json
import sys
import tracemalloc
from collections.abc import Callable
from types import FrameType
from typing import Any

from sample.limiter import Limiter, MemoryStore


def work(keys: int = 40, ticks: int = 25) -> int:
    limiter = Limiter(MemoryStore(), interval=10, burst=3)
    names = [f"user-{number}" for number in range(keys)]
    allowed = 0
    for now in range(ticks):
        for name in names:
            allowed += limiter.allow(name, now)
    limiter.sweep(names, ticks, slack=0)
    return allowed


def count_ops(function: Callable[[], object]) -> int:
    count = 0

    def trace(frame: FrameType, event: str, _: Any) -> Any:
        nonlocal count
        frame.f_trace_opcodes = True
        frame.f_trace_lines = False
        count += event == "opcode"
        return trace

    sys.settrace(trace)
    try:
        function()
    finally:
        sys.settrace(None)
    return count


def peak_bytes(function: Callable[[], object]) -> int:
    function()  # warm up caches so only the work itself is measured
    tracemalloc.start()
    try:
        function()
        return tracemalloc.get_traced_memory()[1]
    finally:
        tracemalloc.stop()


if __name__ == "__main__":
    print(json.dumps({"ops": count_ops(work), "peak_bytes": peak_bytes(lambda: work(400, 3))}))
