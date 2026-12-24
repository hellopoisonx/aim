from __future__ import annotations

from contextlib import contextmanager
from typing import Any, Iterator, Mapping

from .config import SDKConfig
from .http import HttpClient
from .openapi import (
    OpenAPIManagementClient,
    OpenAPIRuntimeClient,
    WebhookReceiver,
)
from .run import CaseHandle, TestRun
from .state import StateTracker
from .tempo import TempoClient
from .tracing import TraceContext, tempo_trace_url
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
        self._tempo_clients: list[TempoClient] = []
        self._webhook_receivers: list[WebhookReceiver] = []

    @property
    def state(self) -> StateTracker:
        return self.run.state

    @property
    def recorder(self):
        return self.run.recorder

    @property
    def redactor(self):
        return self.run.redactor

    @property
    def trace_context(self) -> TraceContext:
        return self.run.current_trace_context()

    def tempo_trace_url(self, trace_id: str) -> str:
        return tempo_trace_url(trace_id, self.config.tempo_url)

    def tempo(self, *, timeout: float | None = None) -> TempoClient:
        client = TempoClient(
            self.config.tempo_url,
            recorder=self.run.recorder,
            state=self.run.state,
            redactor=self.run.redactor,
            timeout=timeout if timeout is not None else self.config.timeout,
        )
        self._tempo_clients.append(client)
        return client

    def http(
        self,
        *,
        base_url: str | None = None,
        token: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float | None = None,
        name: str = "",
        session: Any = None,
        propagate_trace: bool = True,
        trace_context: TraceContext | None = None,
        capture: bool = True,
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
            propagate_trace=propagate_trace,
            trace_context=trace_context,
            capture=capture,
        )
        self._http_clients.append(client)
        return client

    @property
    def openapi_url(self) -> str:
        return self.config.openapi_url

    def openapi_management(
        self,
        token: Any = None,
        *,
        base_url: str | None = None,
        name: str = "openapi-mgmt",
        **kwargs: Any,
    ) -> OpenAPIManagementClient:
        """Management client (``/api/openapi/v2/apps*``, user Bearer token)."""

        http = self.http(
            base_url=base_url or self.config.openapi_url,
            token=token,
            name=name,
            **kwargs,
        )
        return OpenAPIManagementClient(http)

    def openapi_runtime(
        self,
        credential: Any = None,
        *,
        base_url: str | None = None,
        name: str = "openapi-runtime",
        **kwargs: Any,
    ) -> OpenAPIRuntimeClient:
        """Runtime client (``Authorization: OpenAPI <credential>``)."""

        http = self.http(
            base_url=base_url or self.config.openapi_url,
            token=credential,
            name=name,
            **kwargs,
        )
        return OpenAPIRuntimeClient(http)

    def webhook_receiver(self, **kwargs: Any) -> WebhookReceiver:
        """Webhook receiver bound to this run's recorder/state/redactor."""

        kwargs.setdefault("recorder", self.run.recorder)
        kwargs.setdefault("state", self.run.state)
        kwargs.setdefault("redactor", self.run.redactor)
        receiver = WebhookReceiver(**kwargs)
        self._webhook_receivers.append(receiver)
        return receiver

    def ws(
        self,
        *,
        url: str | None = None,
        token: Any = None,
        headers: Mapping[str, Any] | None = None,
        timeout: float | None = None,
        on_frame: Any = None,
        trace_frames: bool = True,
        propagate_trace: bool = True,
        trace_context: TraceContext | None = None,
        capture: bool = True,
        heartbeat_interval: float = 0.0,
        reconnect_max_retries: int = 0,
        reconnect_backoff: float = 1.0,
        retain_frames: bool = True,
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
            propagate_trace=propagate_trace,
            trace_context=trace_context,
            capture=capture,
            heartbeat_interval=heartbeat_interval,
            reconnect_max_retries=reconnect_max_retries,
            reconnect_backoff=reconnect_backoff,
            retain_frames=retain_frames,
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
        for receiver in self._webhook_receivers:
            receiver.stop()
        self._webhook_receivers.clear()
        for client in self._tempo_clients:
            client.close()
        self._tempo_clients.clear()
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
