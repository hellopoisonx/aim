# 测试 SDK（`dev-tool/testsdk`）

后端接口测试的基础原语层，统一负责运行上下文、证据采集、脱敏、断言与产物报告。
后续的 REST / WebSocket 接口测试脚本应基于它编写，不再各自手写 trace / 报告。

## 产物约定

每次运行写入 `test-artifacts/<run_id>/`：

| 文件 | 内容 |
|------|------|
| `trace.jsonl` | 每行一步（HTTP / WS / 自定义 step / 断言），固定包含 `method`、`url`、`status`、`duration_ms`、`request_summary`、`response_summary`、`trace_id`、`state_diff`，另含 `seq`、`ts`、`case`、`kind`、`ok`、`error` 等 |
| `summary.md` | 运行统计、用例表、失败用例根因摘要、失败证据与可复现 curl；存在链路调用（同用例 ≥2 次调用或带 `trace_id`）时生成 Mermaid 时序图 |
| `report.html` | 自包含单文件报告，内联 CSS/JS，可按状态码、接口、最小/最大耗时、类型筛选步骤表 |

`TestRun` 支持上下文管理器，用例异常或运行崩溃时也会自动产出三件产物。

## 临时文件与环境变量

- `AIM_TEST_ARTIFACTS`：产物根目录，默认 `test-artifacts`（建议在仓库根目录运行）。
- `AIM_GATEWAY_HTTP` / `AIM_GATEWAY_WS`：gateway REST / WS 地址，默认 `http://127.0.0.1:8888`、`ws://127.0.0.1:8888/ws`。
- `AIM_TEST_TIMEOUT`：HTTP / WS 默认超时秒数，默认 `15`。

## 最小示例

```python
from testsdk import TestContext, TestRun

with TestRun(name="friend-flow") as run:
    with TestContext(run) as ctx:
        http = ctx.http()

        with ctx.case("登录并创建群聊") as case:
            login = http.post("/api/auth/login", json={
                "email": "a@example.com", "password": "Password123",
            })
            case.api_ok(login)
            case.status(login, 200)
            http.set_token(login.data["access_token"])
            ctx.state.set("access_token", login.data["access_token"])

            group = http.post(
                "/api/conversations/group",
                json={"member_ids": [2], "name": "sdk-demo"},
            )
            case.api_ok(group)
            case.json_field(group.data, "conversation_id", expected=1)
```

运行后查看 `test-artifacts/<run_id>/summary.md` 与 `report.html`。

## 原语概览

### `TestRun` / `TestContext`

- `TestRun(name, artifacts_root=..., run_id=..., verbose=True, fail_fast=False)`：
  - `run.case(name, description="", fail_fast=None)`：用例上下文，自动捕获断言失败与异常，不中断后续用例。
  - `run.step(name, ...)`：自定义步骤上下文，退出时自动计算 `state_diff`（适合状态变更 / 非 HTTP 操作）。
  - `run.record_event(name, **fields)`：记录自定义事件。
  - `run.finalize()`：幂等落盘 `summary.md` / `report.html`。
- `TestContext(run)`：绑定运行上下文并管理客户端生命周期：
  - `ctx.http(base_url=..., token=..., headers=..., timeout=...) -> HttpClient`
  - `ctx.ws(url=..., token=..., headers=..., on_frame=..., trace_frames=True) -> WsClient`
  - `ctx.case(...)`, `ctx.trace_step(...)`, `ctx.state`, `ctx.close()`。

### `HttpClient` / `ApiResponse`

- `get/post/put/patch/delete/request`：自动附加 token、记录完整请求/响应摘要、提取 `trace_id`（`X-Trace-Id` / `traceparent` 等）、生成脱敏 curl。
- `ApiResponse`：`status_code`、`ok`、`api_code`、`api_message`、`data`、`header(name)`、`trace_id`、`step_id`、`curl`。
- 网络异常也会先记录失败步骤（`status=None`、`ok=false`、含 curl）再抛出。
- `build_curl(...)` 可单独生成脱敏复现命令。

### `WsClient`

- `connect()/disconnect()`、`send_frame(type, payload)`、`send_message(...)`、`send_heartbeat/send_typing/send_read_receipt/send_ack`。
- `wait_for_frame(predicate=None, frame_type=..., timeout=..., consume=True)` / `recv(...)`：按帧类型或谓词等待并匹配 Protobuf 解码后的 `ReceivedFrame`（`payload`、`payload_dict`、`seq`、`step_id`）。
- 连接、收发帧都会写入 trace；收到的帧保存在 `client.frames` 历史中。

### 断言 `Checks`（用例句柄直接代理）

先记录步骤证据，再执行断言；失败断言会关联最近一次调用步骤的 `step_id` / `url` / `curl` 与状态快照。

- `equal` / `not_equal` / `truthy` / `falsy` / `is_none` / `is_not_none`
- `contains` / `not_contains` / `in_`
- `status(resp, expected)` / `api_ok(resp)` / `api_error(resp, code=..., http_status=...)` / `header(resp, name, expected)`
- `json_field(data, "body.users[0].id", expected)` / `field(...)`
- `fail(message)` / `eventually(fn, timeout=..., interval=..., description=...)`
- 默认软断言（收集全部失败后由用例标失败）；`hard=True` 或 `fail_fast=True` 立即抛出 `SdkAssertionError`。

### 状态与脱敏

- `StateTracker`：`set/get/update/remove/snapshot`，步骤前后自动产出 `state_diff`（`added/changed/removed`）。
- `Redactor`：键名脱敏（token/password/cookie/phone/authorization 等）、字符串模式脱敏（Bearer/Basic、手机号、URL query 敏感参数），并自动登记请求中的敏感值，后续响应摘要、异常信息、证据、报告中的同值也会被替换。
- `trace.jsonl` / `summary.md` / `report.html` 落盘前统一经过脱敏与截断（默认单字符串 2048 字符、单集合 50 项）。

## 自测

```bash
cd dev-tool
.venv/bin/python -m unittest discover -s tests -v
.venv/bin/python -m coverage run --branch --source=testsdk -m unittest discover -s tests
.venv/bin/python -m coverage report -m --include="testsdk/*"
/usr/bin/ruff check testsdk tests --select E,F,W,I --ignore E501
```
