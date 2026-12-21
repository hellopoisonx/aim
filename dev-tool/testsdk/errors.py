from __future__ import annotations

from typing import Any


class SdkApiError(RuntimeError):
    """Raised when an API response is not successful."""

    def __init__(
        self,
        code: Any,
        message: str = "",
        *,
        status_code: int | None = None,
        response: Any = None,
    ):
        self.code = code
        self.message = message
        self.status_code = status_code
        self.response = response
        text = f"[{code}] {message}" if message else f"[{code}]"
        super().__init__(text)


def ensure_api_ok(response: Any) -> Any:
    """Return response.data when the API envelope is successful, else raise."""

    if response is None:
        raise SdkApiError("no_response", "response is None")
    if response.is_api_ok():
        return response.data
    raise SdkApiError(
        response.api_code if response.api_code is not None else "http_error",
        str(response.api_message or f"HTTP {response.status_code}"),
        status_code=response.status_code,
        response=response,
    )
