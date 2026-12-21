from __future__ import annotations

import json
import os
import time
import uuid
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from .errors import SdkApiError, ensure_api_ok
from .http import HttpClient

_DEFAULT_ROOT = Path(__file__).resolve().parents[1] / "e2e"


@dataclass
class Account:
    """Authenticated user credentials.

    Only token fields are persisted (compatible with the legacy
    ``.aim_state*.json`` files); email/password stay in memory unless the
    caller saves them explicitly.
    """

    email: str = ""
    password: str = ""
    username: str = ""
    access_token: str = ""
    refresh_token: str = ""
    expires_at: int = 0
    user_id: int = 0
    device_id: str = ""
    profile: str = ""

    def is_expired(self, *, skew_seconds: int = 0) -> bool:
        if not self.access_token or not self.expires_at:
            return True
        return int(time.time()) + skew_seconds >= int(self.expires_at)

    def auth_header(self) -> dict[str, str]:
        if not self.access_token:
            return {}
        return {"Authorization": f"Bearer {self.access_token}"}

    def clear_tokens(self) -> None:
        self.access_token = ""
        self.refresh_token = ""
        self.expires_at = 0

    def to_state_dict(self) -> dict[str, Any]:
        return {
            "access_token": self.access_token,
            "refresh_token": self.refresh_token,
            "expires_at": self.expires_at,
            "user_id": self.user_id,
            "device_id": self.device_id,
        }

    @classmethod
    def from_state_dict(cls, data: dict[str, Any], profile: str = "") -> "Account":
        return cls(
            access_token=str(data.get("access_token") or ""),
            refresh_token=str(data.get("refresh_token") or ""),
            expires_at=int(data.get("expires_at") or 0),
            user_id=int(data.get("user_id") or 0),
            device_id=str(data.get("device_id") or ""),
            profile=profile,
        )


class AccountStore:
    """Per-profile token persistence under ``dev-tool/e2e``."""

    def __init__(self, root: str | Path | None = None):
        self.root = Path(root) if root is not None else _DEFAULT_ROOT

    def path(self, profile: str = "") -> Path:
        if profile:
            return self.root / f".aim_state_{profile}.json"
        return self.root / ".aim_state.json"

    def load(self, profile: str = "") -> Account:
        path = self.path(profile)
        if not path.exists():
            return Account(profile=profile)
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return Account(profile=profile)
        return Account.from_state_dict(data, profile=profile)

    def save(self, account: Account, profile: str | None = None) -> Path:
        profile = account.profile if profile is None else profile
        path = self.path(profile)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(
            json.dumps(account.to_state_dict(), indent=2), encoding="utf-8"
        )
        return path

    def clear(self, profile: str = "") -> None:
        path = self.path(profile)
        if path.exists():
            os.remove(path)

    def profiles(self) -> list[str]:
        if not self.root.exists():
            return []
        names: list[str] = []
        if self.path("").exists():
            names.append("default")
        for item in sorted(self.root.iterdir()):
            name = item.name
            if name.startswith(".aim_state_") and name.endswith(".json"):
                names.append(name[len(".aim_state_") : -len(".json")])
        return names


def register_account(
    http: HttpClient,
    email: str,
    password: str,
    username: str = "",
    *,
    avatar: str = "",
    device_id: str = "",
) -> dict[str, Any]:
    body: dict[str, Any] = {
        "email": email,
        "password": password,
        "device_id": device_id or str(uuid.uuid4()),
    }
    if username:
        body["username"] = username
    if avatar:
        body["avatar"] = avatar
    response = http.post("/api/auth/register", json=body)
    ensure_api_ok(response)
    return response.data or {}


def login_account(
    http: HttpClient,
    email: str,
    password: str,
    *,
    device_id: str = "",
    username: str = "",
) -> Account:
    body = {
        "email": email,
        "password": password,
        "device_id": device_id or str(uuid.uuid4()),
    }
    response = http.post("/api/auth/login", json=body)
    data = ensure_api_ok(response)
    return Account(
        email=email,
        password=password,
        username=username,
        access_token=str(data["access_token"]),
        refresh_token=str(data["refresh_token"]),
        expires_at=int(data["expires_at"]),
        user_id=int(data["user_id"]),
        device_id=body["device_id"],
    )


def register_and_login(
    http: HttpClient,
    email: str,
    password: str,
    username: str = "",
    *,
    device_id: str = "",
) -> Account:
    resolved_device = device_id or str(uuid.uuid4())
    register_account(
        http,
        email,
        password,
        username,
        device_id=resolved_device,
    )
    return login_account(
        http,
        email,
        password,
        device_id=resolved_device,
        username=username,
    )


def refresh_account(http: HttpClient, account: Account) -> Account:
    if not account.refresh_token:
        raise SdkApiError("no_refresh_token", "account has no refresh token")
    response = http.post(
        "/api/auth/refresh", json={"refresh_token": account.refresh_token}
    )
    data = ensure_api_ok(response)
    account.access_token = str(data["access_token"])
    account.refresh_token = str(data.get("refresh_token") or account.refresh_token)
    account.expires_at = int(data.get("expires_at") or 0)
    if data.get("user_id"):
        account.user_id = int(data["user_id"])
    return account


def logout_account(http: HttpClient, account: Account) -> None:
    response = http.post("/api/auth/logout")
    ensure_api_ok(response)
    account.clear_tokens()
