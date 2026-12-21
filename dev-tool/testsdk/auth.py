from __future__ import annotations

from typing import Any


def auth_headers(token: Any) -> dict[str, Any]:
    if not token:
        return {}
    if isinstance(token, str):
        return {"Authorization": f"Bearer {token}"}
    if hasattr(token, "auth_header") and callable(token.auth_header):
        return dict(token.auth_header() or {})
    access_token = getattr(token, "access_token", None)
    if access_token:
        return {"Authorization": f"Bearer {access_token}"}
    if callable(token):
        return dict(token() or {})
    return {}
