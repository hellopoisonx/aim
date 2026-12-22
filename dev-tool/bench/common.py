"""Shared helpers for testsdk-based benchmark scripts."""

from __future__ import annotations

import threading
import time
import uuid
from concurrent.futures import ThreadPoolExecutor
from typing import Any, List, Optional

from testsdk import (
    Account,
    HttpClient,
    SdkApiError,
    SDKConfig,
    WsClient,
    ensure_api_ok,
    login_account,
    register_and_login,
)

PASSWORD = "bench123456"


def resolve_urls(base_url: str = "", ws_url: str = "") -> tuple[str, str]:
    config = SDKConfig.from_env()
    http_url = (base_url or config.base_url).rstrip("/")
    socket_url = ws_url
    if not socket_url:
        if base_url:
            socket_url = (
                base_url.replace("http://", "ws://")
                .replace("https://", "wss://")
                .rstrip("/")
                + "/ws"
            )
        else:
            socket_url = config.ws_url
    return http_url, socket_url


def make_http(
    base_url: str,
    account: Optional[Account] = None,
    *,
    token: Any = None,
    headers: Any = None,
    timeout: float = 30.0,
) -> HttpClient:
    return HttpClient(
        base_url,
        token=token if token is not None else account,
        headers=headers,
        timeout=timeout,
        capture=False,
    )


def make_ws(
    ws_url: str,
    account: Account,
    *,
    on_frame: Any = None,
    bench_on_frame: Any = None,
    timeout: float = 15.0,
) -> WsClient:
    return WsClient(
        url=ws_url,
        token=account,
        on_frame=on_frame,
        bench_on_frame=bench_on_frame,
        timeout=timeout,
        capture=False,
        retain_frames=False,
        propagate_trace=False,
    )


def unique_email(prefix: str) -> str:
    return f"{prefix}_{uuid.uuid4().hex[:8]}_{int(time.time() * 1000)}@aim.dev"


def register_user(
    base_url: str,
    *,
    prefix: str = "bench",
    email: str = "",
    password: str = PASSWORD,
    username: str = "",
    timeout: float = 30.0,
) -> Account:
    email = email or unique_email(prefix)
    username = username or f"U_{email[:8]}"
    with make_http(base_url, timeout=timeout) as http:
        account = register_and_login(http, email, password, username)
    return account


def login_user(
    base_url: str,
    email: str,
    password: str = PASSWORD,
    *,
    timeout: float = 30.0,
) -> Account:
    with make_http(base_url, timeout=timeout) as http:
        return login_account(http, email, password)


def build_user_pool(
    count: int,
    base_url: str,
    *,
    prefix: str = "pool",
    workers: int = 20,
    quiet: bool = False,
    timeout: float = 30.0,
) -> List[Account]:
    """Register and login ``count`` users, returning authenticated accounts."""

    accounts: List[Account] = []
    lock = threading.Lock()
    failures = {"n": 0}

    def one(index: int) -> None:
        try:
            account = register_user(
                base_url, prefix=prefix, timeout=timeout
            )
            with lock:
                accounts.append(account)
        except Exception as exc:
            with lock:
                failures["n"] += 1
            if not quiet:
                print(f"    x 注册失败: {type(exc).__name__}: {exc}")

    with ThreadPoolExecutor(max_workers=max(1, min(workers, count))) as pool:
        list(pool.map(one, range(count)))
    if not quiet:
        print(f"  用户池: {len(accounts)}/{count} 就绪")
    return accounts


def create_conversation(
    account: Account, base_url: str, member_ids: List[int], timeout: float = 30.0
) -> int:
    http = make_http(base_url, account, timeout=timeout)
    try:
        body = ensure_api_ok(
            http.post(
                "/api/conversations",
                json={"conversation_type": "direct", "member_ids": member_ids},
            )
        )
        return int(body["conversation_id"])
    finally:
        http.close()


def create_group_with_retry(
    owner: Account,
    base_url: str,
    member_ids: List[int],
    name: str,
    *,
    retries: int = 3,
    wait: float = 20.0,
    timeout: float = 30.0,
) -> int:
    last: Optional[Exception] = None
    for _ in range(max(1, retries)):
        http = make_http(base_url, owner, timeout=timeout)
        try:
            body = ensure_api_ok(
                http.post(
                    "/api/conversations/group",
                    json={"member_ids": member_ids, "name": name},
                )
            )
            return int(body["conversation_id"])
        except SdkApiError as exc:
            last = exc
            if exc.code != 42900:
                raise
            time.sleep(wait)
        finally:
            http.close()
    raise last  # type: ignore[misc]


def dismiss_group(owner: Account, base_url: str, conversation_id: int) -> None:
    http = make_http(base_url, owner)
    try:
        ensure_api_ok(http.delete(f"/api/conversations/{conversation_id}"))
    finally:
        http.close()


def build_friend_pairs(
    accounts: List[Account], base_url: str, *, timeout: float = 30.0
) -> List[tuple[Account, Account]]:
    """Create accepted friendship pairs among accounts."""

    pairs: List[tuple[Account, Account]] = []
    for index in range(0, len(accounts) - 1, 2):
        alice = accounts[index]
        bob = accounts[index + 1]
        alice_http = make_http(base_url, alice, timeout=timeout)
        bob_http = make_http(base_url, bob, timeout=timeout)
        try:
            ensure_api_ok(alice_http.post(f"/api/users/friends/{bob.user_id}"))
            ensure_api_ok(bob_http.post(f"/api/friends/accept/{alice.user_id}"))
            pairs.append((alice, bob))
        finally:
            alice_http.close()
            bob_http.close()
    return pairs
