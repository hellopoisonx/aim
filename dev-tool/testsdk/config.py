from __future__ import annotations

import os
from dataclasses import dataclass


@dataclass
class SDKConfig:
    base_url: str = "http://127.0.0.1:8888"
    ws_url: str = "ws://127.0.0.1:8888/ws"
    artifacts_root: str = "test-artifacts"
    timeout: float = 15.0

    @classmethod
    def from_env(cls, **overrides: object) -> "SDKConfig":
        values: dict[str, object] = {
            "base_url": os.environ.get("AIM_GATEWAY_HTTP", cls.base_url),
            "ws_url": os.environ.get("AIM_GATEWAY_WS", cls.ws_url),
            "artifacts_root": os.environ.get("AIM_TEST_ARTIFACTS", cls.artifacts_root),
            "timeout": float(os.environ.get("AIM_TEST_TIMEOUT", cls.timeout)),
        }
        values.update(overrides)
        return cls(**values)
