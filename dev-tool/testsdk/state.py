from __future__ import annotations

import copy
import threading
from typing import Any, Mapping


def _copy_value(value: Any) -> Any:
    try:
        return copy.deepcopy(value)
    except Exception:
        return value


class StateTracker:
    """Named test state with snapshot/diff support."""

    def __init__(self, initial: Mapping[str, Any] | None = None):
        self._lock = threading.RLock()
        self._data: dict[str, Any] = {
            key: _copy_value(value) for key, value in (initial or {}).items()
        }

    def set(self, key: str, value: Any) -> None:
        with self._lock:
            self._data[str(key)] = _copy_value(value)

    def get(self, key: str, default: Any = None) -> Any:
        with self._lock:
            return _copy_value(self._data.get(str(key), default))

    def update(self, values: Mapping[str, Any]) -> None:
        with self._lock:
            for key, value in values.items():
                self._data[str(key)] = _copy_value(value)

    def remove(self, key: str) -> None:
        with self._lock:
            self._data.pop(str(key), None)

    def clear(self) -> None:
        with self._lock:
            self._data.clear()

    def keys(self) -> list[str]:
        with self._lock:
            return list(self._data.keys())

    def snapshot(self) -> dict[str, Any]:
        with self._lock:
            return {key: _copy_value(value) for key, value in self._data.items()}

    def diff(self, before: Mapping[str, Any]) -> dict[str, Any]:
        with self._lock:
            after = self.snapshot()
        before_dict = dict(before or {})
        added = {key: value for key, value in after.items() if key not in before_dict}
        removed = {key: value for key, value in before_dict.items() if key not in after}
        changed = {
            key: {"from": before_dict[key], "to": after[key]}
            for key in after
            if key in before_dict and before_dict[key] != after[key]
        }
        if not added and not removed and not changed:
            return {}
        return {"added": added, "changed": changed, "removed": removed}

    def __contains__(self, key: str) -> bool:
        with self._lock:
            return str(key) in self._data

    def __len__(self) -> int:
        with self._lock:
            return len(self._data)

    def __bool__(self) -> bool:
        return True

    def __repr__(self) -> str:
        return f"StateTracker(keys={self.keys()!r})"
