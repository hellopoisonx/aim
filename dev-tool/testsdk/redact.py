from __future__ import annotations

import re
import threading
from typing import Any, Iterable, Mapping
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit

REDACTED = "<REDACTED>"

_SENSITIVE_KEY_PARTS = (
    "password",
    "passwd",
    "pwd",
    "token",
    "secret",
    "cookie",
    "authorization",
    "apikey",
    "credential",
    "session",
    "phone",
    "mobile",
    "telephone",
)

_QUERY_SENSITIVE_KEYS = {
    "password",
    "passwd",
    "pwd",
    "token",
    "access_token",
    "refresh_token",
    "id_token",
    "secret",
    "cookie",
    "authorization",
    "apikey",
    "api_key",
    "phone",
    "mobile",
}

_BEARER_RE = re.compile(r"(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+")
_OPENAPI_SCHEME_RE = re.compile(r"(?i)\bOpenAPI\s+[A-Za-z0-9._~+/=-]{8,}")
_OPENAPI_CREDENTIAL_RE = re.compile(r"\baim_oa_[0-9A-Fa-f]{16,}\b")
_PHONE_RE = re.compile(r"(?<!\d)(?:\+?86[-\s]?)?1[3-9]\d{9}(?!\d)")
_URL_RE = re.compile(r"https?://[^\s'\"<>]+")


def _normalize_key(key: str) -> str:
    return re.sub(r"[^a-z0-9]", "", str(key).lower())


def is_sensitive_key(key: Any) -> bool:
    if key is None:
        return False
    normalized = _normalize_key(key)
    if not normalized:
        return False
    return any(part in normalized for part in _SENSITIVE_KEY_PARTS)


def redact_string(value: str) -> str:
    masked = _BEARER_RE.sub(lambda m: f"{m.group(1)} {REDACTED}", value)
    masked = _OPENAPI_SCHEME_RE.sub(lambda m: f"OpenAPI {REDACTED}", masked)
    masked = _OPENAPI_CREDENTIAL_RE.sub(REDACTED, masked)
    masked = _PHONE_RE.sub(REDACTED, masked)
    return masked


def redact_text(value: str) -> str:
    def _mask_url(match: re.Match[str]) -> str:
        url = match.group(0)
        trailing = ""
        while url and url[-1] in ".,);]":
            trailing = url[-1] + trailing
            url = url[:-1]
        return redact_url(url) + trailing

    masked = _URL_RE.sub(_mask_url, value)
    return redact_string(masked)


def redact_url(url: str) -> str:
    if not url:
        return url
    try:
        parts = urlsplit(url)
    except ValueError:
        return redact_string(url)
    if not parts.query:
        return redact_string(url)
    pairs = parse_qsl(parts.query, keep_blank_values=True)
    masked_pairs = []
    for key, value in pairs:
        if is_sensitive_key(key) or key.lower() in _QUERY_SENSITIVE_KEYS:
            masked_pairs.append((key, REDACTED))
        else:
            masked_pairs.append((key, redact_string(value)))
    query = urlencode(masked_pairs, doseq=True, safe="<>")
    rebuilt = urlunsplit(
        (parts.scheme, parts.netloc, redact_string(parts.path), query, parts.fragment)
    )
    return rebuilt


class Redactor:
    def __init__(self, max_str: int = 2048, max_items: int = 50, max_depth: int = 6):
        self.max_str = max_str
        self.max_items = max_items
        self.max_depth = max_depth
        self._secrets: set[str] = set()
        self._secrets_lock = threading.RLock()

    def add_secret(self, value: Any) -> None:
        if value is None:
            return
        text = str(value).strip()
        if len(text) < 6:
            return
        with self._secrets_lock:
            self._secrets.add(text)

    def add_secrets_from(self, value: Any, key: Any = None) -> None:
        if key is not None and is_sensitive_key(key):
            key_text = str(key).lower()
            if isinstance(value, Mapping):
                for item in value.values():
                    self.add_secrets_from(item)
            elif isinstance(value, (list, tuple, set, frozenset)):
                for item in value:
                    self.add_secrets_from(item)
            else:
                text = str(value).strip()
                self.add_secret(text)
                if "authorization" in key_text and " " in text:
                    self.add_secret(text.split(" ", 1)[1])
                if "cookie" in key_text:
                    for cookie_part in text.split(";"):
                        if "=" in cookie_part:
                            self.add_secret(cookie_part.split("=", 1)[1])
                if "token" in key_text and text.lower().startswith(
                    ("bearer ", "bot ", "openapi ")
                ):
                    self.add_secret(text.split(" ", 1)[1])
            return
        if isinstance(value, Mapping):
            for item_key, item_value in value.items():
                self.add_secrets_from(item_value, key=item_key)
        elif isinstance(value, (list, tuple, set, frozenset)):
            for item in value:
                self.add_secrets_from(item)

    def add_url_secrets(self, url: str) -> None:
        if not url:
            return
        try:
            query = urlsplit(url).query
        except ValueError:
            return
        if not query:
            return
        for key, value in parse_qsl(query, keep_blank_values=True):
            if is_sensitive_key(key) or key.lower() in _QUERY_SENSITIVE_KEYS:
                self.add_secret(value)

    def _mask_secrets(self, text: str) -> str:
        with self._secrets_lock:
            secrets = sorted(self._secrets, key=len, reverse=True)
        for secret in secrets:
            if secret and secret in text:
                text = text.replace(secret, REDACTED)
        return text

    def redact(self, value: Any, key: Any = None, _depth: int = 0) -> Any:
        if key is not None and is_sensitive_key(key):
            return REDACTED
        if _depth >= self.max_depth:
            return "<MAX_DEPTH>"
        if value is None or isinstance(value, (bool, int, float)):
            return value
        if isinstance(value, (bytes, bytearray)):
            value = value.decode("utf-8", errors="replace")
        if isinstance(value, str):
            masked = self._mask_secrets(redact_text(value))
            if len(masked) > self.max_str:
                omitted = len(masked) - self.max_str
                return f"{masked[: self.max_str]}...<truncated {omitted} chars>"
            return masked
        if isinstance(value, Mapping):
            result: dict[str, Any] = {}
            items = list(value.items())
            for item_key, item_value in items[: self.max_items]:
                key_text = str(item_key)
                result[key_text] = self.redact(
                    item_value, key=key_text, _depth=_depth + 1
                )
            if len(items) > self.max_items:
                result["__truncated__"] = (
                    f"...<{len(items) - self.max_items} more keys>"
                )
            return result
        if isinstance(value, (list, tuple, set, frozenset)):
            sequence = list(value)
            result_list = [
                self.redact(item, _depth=_depth + 1)
                for item in sequence[: self.max_items]
            ]
            if len(sequence) > self.max_items:
                result_list.append(f"...<{len(sequence) - self.max_items} more items>")
            return result_list
        return self.redact(str(value), _depth=_depth + 1)

    def redact_headers(self, headers: Mapping[str, Any] | None) -> dict[str, Any]:
        if not headers:
            return {}
        result: dict[str, Any] = {}
        for key, value in headers.items():
            key_text = str(key)
            if is_sensitive_key(key_text):
                result[key_text] = REDACTED
            elif isinstance(value, (list, tuple)):
                result[key_text] = [self.redact(item) for item in value]
            else:
                result[key_text] = self.redact(value)
        return result

    def url(self, url: str) -> str:
        return self._mask_secrets(redact_url(url))

    def summary(self, value: Any) -> Any:
        return self.redact(value)

    def __call__(self, value: Any) -> Any:
        return self.redact(value)


def redact(value: Any) -> Any:
    return Redactor().redact(value)


def redact_headers(headers: Mapping[str, Any] | None) -> dict[str, Any]:
    return Redactor().redact_headers(headers)


def ensure_redacted_text(text: str, secrets: Iterable[str] | None = None) -> str:
    """Mask explicit secret strings in addition to pattern-based redaction."""
    masked = redact_text(text)
    for secret in secrets or ():
        if secret:
            masked = masked.replace(str(secret), REDACTED)
    return masked
