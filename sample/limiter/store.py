"""Where a key's state lives. Any store with an atomic compare-and-set works."""

from typing import Protocol


class Store(Protocol):
    def get(self, key: str) -> int | None: ...

    def swap(self, key: str, old: int | None, new: int | None) -> bool:
        """Set key to new only if it still holds old. None means absent."""


class MemoryStore:
    def __init__(self) -> None:
        self.data: dict[str, int] = {}

    def get(self, key: str) -> int | None:
        return self.data.get(key)

    def swap(self, key: str, old: int | None, new: int | None) -> bool:
        if self.data.get(key) != old:
            return False
        if new is None:
            self.data.pop(key, None)
        else:
            self.data[key] = new
        return True
