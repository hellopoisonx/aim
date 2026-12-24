from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

OPENAPI_SCHEME = "OpenAPI"


@dataclass
class OpenAPICredential:
    """Plaintext OpenAPI credential (``Authorization: OpenAPI aim_oa_...``).

    Only the plaintext secret is persisted in memory; the server stores the
    SHA-256 hash and returns the plaintext once on issue/rotation.
    """

    secret: str = field(default="", repr=False)
    credential_id: str = ""
    app_id: str = ""
    scopes: list[str] = field(default_factory=list)
    expires_at: int = 0

    def auth_header(self) -> dict[str, str]:
        if not self.secret:
            return {}
        return {"Authorization": f"{OPENAPI_SCHEME} {self.secret}"}

    def __str__(self) -> str:  # keep secrets out of logs/tracebacks
        return f"OpenAPICredential(credential_id={self.credential_id!r})"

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
