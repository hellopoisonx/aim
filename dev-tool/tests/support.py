from __future__ import annotations

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Callable
from urllib.parse import parse_qs, urlsplit

RouteHandler = Callable[[dict[str, Any]], tuple[int, dict[str, str], Any]]


class _Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def _handle(self) -> None:
        parsed = urlsplit(self.path)
        length = int(self.headers.get("Content-Length") or 0)
        raw_body = self.rfile.read(length) if length else b""
        try:
            json_body = json.loads(raw_body.decode("utf-8")) if raw_body else None
        except ValueError:
            json_body = None
        request_info = {
            "method": self.command,
            "path": parsed.path,
            "query": parse_qs(parsed.query),
            "headers": {key.lower(): value for key, value in self.headers.items()},
            "body": raw_body,
            "json": json_body,
        }
        with self.server.lock:  # type: ignore[attr-defined]
            self.server.requests.append(request_info)  # type: ignore[attr-defined]
        route = self.server.routes.get((self.command, parsed.path))  # type: ignore[attr-defined]
        if route is None:
            route = self.server.routes.get(("*", parsed.path))  # type: ignore[attr-defined]
        if route is None:
            status, headers, payload = (
                404,
                {},
                {"code": 40400, "msg": "not found", "body": {}},
            )
        else:
            status, headers, payload = route(request_info)
        default_type = (
            "application/json" if isinstance(payload, (dict, list)) else "text/plain"
        )
        if isinstance(payload, (dict, list)):
            data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        elif isinstance(payload, bytes):
            data = payload
        else:
            data = str(payload).encode("utf-8")
        self.send_response(status)
        sent_headers = {"Content-Type": default_type}
        sent_headers.update(headers or {})
        for key, value in sent_headers.items():
            self.send_header(key, value)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    do_GET = _handle
    do_POST = _handle
    do_PUT = _handle
    do_PATCH = _handle
    do_DELETE = _handle

    def log_message(self, format: str, *args: Any) -> None:
        return


class LocalHttpServer:
    def __init__(self, routes: dict[tuple[str, str], RouteHandler]):
        self.routes = routes
        self.server: Any = None
        self.thread: threading.Thread | None = None
        self.base_url = ""
        self.requests: list[dict[str, Any]] = []

    def __enter__(self) -> "LocalHttpServer":
        server = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
        server.routes = self.routes  # type: ignore[attr-defined]
        server.requests = self.requests  # type: ignore[attr-defined]
        server.lock = threading.Lock()  # type: ignore[attr-defined]
        self.server = server
        host, port = server.server_address[:2]
        self.base_url = f"http://{host}:{port}"
        self.thread = threading.Thread(target=server.serve_forever, daemon=True)
        self.thread.start()
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        if self.server is not None:
            self.server.shutdown()
            self.server.server_close()
        if self.thread is not None:
            self.thread.join(timeout=2.0)
        return False
