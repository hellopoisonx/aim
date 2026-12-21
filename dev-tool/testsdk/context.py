from __future__ import annotations

from contextlib import contextmanager
from typing import Any, Iterator, Mapping

from .config import SDKConfig
from .http import HttpClient
from .run import CaseHandle, TestRun
from .state import StateTracker
from .ws import WsClient


class TestContext:
    """Convenience container wiring HTTP/WS clients to a TestRun."""

    def __init__(
        self,
        run: TestRun,
        config: SDKConfig | None = None,
        *,
        base_url: str | None = None,
        ws_url: str | None = None,
    ):
        self.run = run
        self.config = config or run.config
        self.base_url = base_url or self.config.base_url
        self.ws_url = ws_url or self.config.ws_url
        self._http_clients: list[HttpClient] = []
        self._ws_clients: list[WsClient] = []

    @property
    def state(self) -> StateTracker:
        return self.run.state

    @property
    def recorder(self):
        return self.run.recorder

    @property
    def redactor(self):
        return self.run.redactor

    def http(
        self,
        *,
        base_url: str | None = None,
        token: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float | None = None,
        name: str = "",
        session: Any = None,
    ) -> HttpClient:
        client = HttpClient(
            base_url=base_url or self.base_url,
            recorder=self.run.recorder,
            state=self.run.state,
            redactor=self.run.redactor,
            token=token,
            headers=headers,
            timeout=timeout if timeout is not None else self.config.timeout,
            session=session,
            name=name,
        )
        self._http_clients.append(client)
        return client

    def ws(
        self,
        *,
        url: str | None = None,
        token: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float | None = None,
        on_frame: Any = None,
        trace_frames: bool = True,
    ) -> WsClient:
        client = WsClient(
            url=url or self.ws_url,
            recorder=self.run.recorder,
            state=self.run.state,
            redactor=self.run.redactor,
            token=token,
            headers=headers,
            timeout=timeout if timeout is not None else self.config.timeout,
            on_frame=on_frame,
            trace_frames=trace_frames,
        )
        self._ws_clients.append(client)
        return client

    @contextmanager
    def case(
        self,
        name: str,
        description: str = "",
        fail_fast: bool | None = None,
    ) -> Iterator[CaseHandle]:
        with self.run.case(
            name, description=description, fail_fast=fail_fast
        ) as handle:
            yield handle

    @contextmanager
    def trace_step(self, name: str, **kwargs: Any) -> Iterator[dict[str, Any]]:
        with self.run.step(name, **kwargs) as holder:
            yield holder

    def close(self) -> None:
        for client in self._ws_clients:
            client.disconnect()
        for client in self._http_clients:
            client.close()
        self._ws_clients.clear()
        self._http_clients.clear()

    def __enter__(self) -> "TestContext":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        self.close()
        return False
