# 测试 SDK（`dev-tool/testsdk`）

后端接口测试的基础原语层，统一负责运行上下文、证据采集、脱敏、断言与产物报告。
后续的 REST / WebSocket 接口测试脚本应基于它编写，不再各自手写 trace / 报告。

## 产物约定

每次运行写入 `test-artifacts/<run_id>/`：

| 文件 | 内容 |
|------|------|
| `trace.jsonl` | 每行一步（HTTP / WS / 自定义 step / 断言），固定包含 `method`、`url`、`status`、`duration_ms`、`request_summary`、`response_summary`、`trace_id`、`state_diff`，另含 `seq`、`ts`、`case`、`kind`、`ok`、`error` 等 |
| `summary.md` | 运行统计、用例表、失败用例根因摘要、失败证据与可复现 curl；存在链路调用（同用例 ≥2 次调用或带 `trace_id`）时生成 Mermaid 时序图 |
| `report.html` | 自包含单文件报告，内联 CSS/JS，可按状态码、接口、最小/最大耗时、类型筛选步骤表；含"统计图"区块（内联 SVG 柱状图/折线图/环形图，见下文"报告统计图"）；由 Jinja2 模板 `dev-tool/testsdk/templates/report.html.j2` 渲染 |

`TestRun` 支持上下文管理器，用例异常或运行崩溃时也会自动产出三件产物。

## 临时文件与环境变量

- `AIM_TEST_ARTIFACTS`：产物根目录，默认 `test-artifacts`（建议在仓库根目录运行）。
- `AIM_GATEWAY_HTTP` / `AIM_GATEWAY_WS`：gateway REST / WS 地址，默认 `http://127.0.0.1:8888`、`ws://127.0.0.1:8888/ws`。
- `AIM_TEST_TIMEOUT`：HTTP / WS 默认超时秒数，默认 `15`。
- `AIM_TEMPO_URL`：Tempo HTTP API 地址，默认 `http://127.0.0.1:3200`（dev compose 已映射）。
- `AIM_OPENAPI_HTTP`：OpenAPI v2 服务地址（`SDKConfig.openapi_url`），默认 `http://127.0.0.1:8890`。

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

- `connect()/disconnect()`、`send_frame(type, payload, ref_trace_id=...)`、`send_message(...)`、`send_heartbeat/send_typing/send_read_receipt/send_ack`。
- `wait_for_frame(predicate=None, frame_type=..., timeout=..., consume=True)` / `recv(...)`：按帧类型或谓词等待并匹配 Protobuf 解码后的 `ReceivedFrame`（`payload`、`payload_dict`、`seq`、`step_id`）。
- 连接、收发帧都会写入 trace；收到的帧保存在 `client.frames` 历史中。
- `connect()` 握手会注入当前 W3C `traceparent`/`tracestate`，并从 101 响应头提取 `trace_id`；`client.handshake_response_headers` / `client.trace_id` 可查看握手结果。
- 压测/轻量模式：`capture=False` 跳过 trace、脱敏与状态快照（只保留原始请求与响应），`retain_frames=False` 不缓存收到的帧；`heartbeat_interval` 开启自动心跳，`reconnect(max_retries=...)` / `ensure_connected(...)` 显式重连，`last_pending_seq()` / `send_heartbeat()` 自动携带 `HeartbeatPayload.last_seq`。
- 压测场景回调可直接使用 `ReceivedFrame.payload` 的 Protobuf 字段（`capture=False` 时 `payload_dict` 为空）。
- `bench_on_frame(frame_type, payload, received_at)`：压测轻量接收路径（仅 `capture=False` 生效），跳过 `ReceivedFrame`/dataclass、`_cond` 锁与帧留存，只解 payload 后回调；默认 `on_frame` 行为不变。
- `testsdk.recvpool.ReceiverPool(ws_url, conversation_id, items, on_events=...)`：把仅接收的 WS 连接按成员拆到多个 worker 进程（Linux fork；`auto_worker_count` 每进程约 50 连接、接收成员 ≥20 至少 2 个进程），worker 用 `bench_on_frame` 收帧并批量上报 `(EVENT_PUSH_MESSAGE, ...)` / `(EVENT_TIMELINE_CURSOR, ...)` / `(EVENT_SERVER_ACK, ...)`；`fanout_bench.py` / `mixed_bench.py` 用 `--recv-workers` 覆盖自动值（0=自动）。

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


### 账户、错误与压测原语

- `Account` / `AccountStore`（`testsdk.accounts`）：多 profile 凭据（兼容 `.aim_state*.json`），以及
  `register_account` / `login_account` / `register_and_login` / `refresh_account` / `logout_account` 辅助函数。
- `SdkApiError` / `ensure_api_ok(response)`（`testsdk.errors`）：把失败响应转成携带 `code` 的异常，供断言与压测错误分类使用。
- `testsdk.bench`：`MetricsCollector` / `MetricsSnapshot` / `RateLimiter` / `LoadGenerator` / `ReportPrinter` /
  `TokenBucket` / `UserSendPacer` / `latency_stats` / `save_report`，以及 `BenchmarkArtifacts`（压测产物写入
  `test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}`，支持 `add_event` / `add_stage` / `finalize`），
  供 `benchmark.py`、`fanout_bench.py`、`mixed_bench.py` 复用。
- `HttpClient(..., capture=False)` 与 `WsClient(..., capture=False)` 为压测提供低开销传输层；`TestContext.http/ws` 同步支持这些参数。
- 报告构建保留全部 `cases` / `checks` / `records`，不会因 Redactor 的集合截断上限丢失检查结果或步骤。
- `HttpClient` 会把响应头/响应体中的敏感字段（`access_token`、`plaintext_token`、`password`、`Set-Cookie` 等）自动登记进 Redactor，后续断言证据与报告同样脱敏。

### OpenAPI v2 原语（`testsdk.openapi`）

`app/openapi/api` 是独立服务（`:8890`，前缀 `/api/openapi/v2`），管理与运行两个面共用 AIM 信封 `{code,msg,body}`，
因此 `ApiResponse.is_api_ok()`、`Checks` 断言、trace 与脱敏全部复用，不需要第二套传输层。

- `OpenAPICredential`（`testsdk.auth`）：`Authorization: OpenAPI aim_oa_...`；`repr`/`str` 不输出明文。
  直接传给 `ctx.http(token=...)` / `ctx.openapi_runtime(...)`。
- `OpenAPIManagementClient`（Bearer JWT，`/apps*`）：`create_app` / `list_apps` / `get_app` / `update_app` /
  `delete_app` / `enable_app` / `disable_app` / `create_credential` / `list_credentials` / `rotate_credential` /
  `revoke_credential` / `install_app` / `list_installations` / `uninstall_app` / `create_direct_conversation` /
  `get_policies` / `set_policies` / `get_webhook` / `set_webhook` / `delete_webhook`；
  `issue_credential(app_id, ...)` 返回 `(credential_view, OpenAPICredential)`（失败抛 `SdkApiError`）。
- `OpenAPIRuntimeClient`（OpenAPI 凭证）：`get_me` / `list_conversations` / `get_history` / `get_messages` / `get_members` /
  `mark_read` / `list_read_states` / `send_message` / `download_attachment` / `get_webhook` / `set_webhook` /
  `delete_webhook`。所有方法返回 `ApiResponse`（先留证据再断言）。
- 错误码常量：`CODE_CREDENTIAL_INVALID` 40120 / `CODE_CREDENTIAL_REVOKED` 40121 / `CODE_APP_DISABLED` 40122 /
  `CODE_SCOPE_DENIED` 40320 / `CODE_WEBHOOK_INVALID` 40020 / `CODE_APP_INVALID` 40021 /
  `CODE_STATE_CONFLICT` 40920，以及 `CODE_BAD_INPUT` / `CODE_FORBIDDEN` / `CODE_NOT_FOUND` / `CODE_RATE_LIMIT`；
  `openapi_error_codes()` 返回命名映射，`DEFAULT_RUNTIME_SCOPES` 为默认运行 scope 集合。
- Webhook 契约（对齐 `app/shared/openapiwebhook`）：`hash_webhook_secret(plaintext)`、
  `sign_webhook_payload(secret_hash, body)`、`webhook_signature_header(...)`、
  `verify_webhook_signature(plaintext, body, header)` / `verify_webhook_signature_with_hash(...)`；
  头为 `X-AIM-Signature: sha256=<hmac hex>` 与 `X-AIM-Event-ID`。
- `WebhookReceiver`：线程化接收端，`secret`/`secret_hash` 已知时自动验签；`deliveries` /
  `wait_for(predicate, timeout=...)` / `snapshot()` / `clear()`；投递会写入 `trace.jsonl` 的 `WEBHOOK_RECV` 步骤。
  `url` 是宿主回环地址；容器内投递方（如 `aim-openapi`）用 `url_for(<docker 网关 IP>)`。
- `TestContext` 便捷方法：`ctx.openapi_url`、`ctx.openapi_management(token=...)`、
  `ctx.openapi_runtime(credential=...)`、`ctx.webhook_receiver(...)`（`ctx.close()` 会停止接收端）。
- 脱敏：`OpenAPI <credential>` 与 `aim_oa_<hex>` 会被 `Redactor` 掩码，curl 用 `OpenAPI $AIM_OPENAPI_CREDENTIAL` 占位。

`dev-tool/e2e/openapi_e2e.py` 是基于这些原语的 OpenAPI 端到端套件（管理面 / 运行面 / 负例 / Webhook / WS 交叉）：

```bash
dev-tool/.venv/bin/python dev-tool/e2e/openapi_e2e.py
dev-tool/.venv/bin/python dev-tool/e2e/openapi_e2e.py --db-negative   # 额外用 SQL 覆盖 40122
```

需要 `aim-openapi`（`:8890`）与 gateway 同时可用；`--webhook-host` 默认自动探测 `aim-openapi` 所在 docker 网络网关。
套件启动时会做「人类消息链路预检」，预检失败时跳过依赖人类发消息的断言并记录 `blocked` 事件。
## 与现有 Trace 体系（OTel → Tempo）接入

现有后端使用 W3C TraceContext：gateway REST 的 go-zero `TraceHandler` 从请求头提取
`traceparent`/`tracestate`，并在响应头回注 `traceparent`；gRPC metadata 与 RocketMQ
事件载荷（`TraceContextFields`）继续向下游传播。测试 SDK 已对接这套机制：

- **用例级 trace**：每个 `run.case(...)` 自动生成一个 32 位 W3C `trace_id`（记录在
  `CaseResult.trace_id` / `summary.md` / `report.html` 的 Trace ID 列）；用例内每次 HTTP
  请求生成新的子 `span_id`，`traceparent` 自动注入请求头并记入 `request_summary`。
- **响应关联**：`HttpClient` 优先从响应 `traceparent` 提取实际服务端 trace id（与注入的
  `trace_id` 一致），写入 `trace.jsonl` 的 `trace_id`；`ApiResponse.trace_id` 同步可读。
- **显式覆盖/关闭**：请求头里已有合法 `traceparent` 时原样保留；要禁用注入可传
  `HttpClient(..., propagate_trace=False)` 或单次 `request(..., propagate_trace=False)`；
  也可通过 `HttpClient(..., trace_context=TraceContext.new_root())` 固定上下文。
- **WS 握手与帧级链路**：`WsClient.connect()` 升级请求注入 `traceparent` 并捕获 101
  响应头 `traceparent`（记录到 `WS_CONNECT` 的 `trace_id`）。每个请求帧（`WsFrame`
  新增 `traceparent`/`tracestate` 字段）按当前用例 trace 生成新的子 span 注入，gateway
  把该帧及下游 gRPC/MQ span 挂在同一 `trace_id` 下；响应/推送帧回写 `trace_id`，
  SDK 将 `WS_SEND` 记录为注入的 trace id、`WS_RECV` 记录响应帧的 `trace_id`
  （`ReceivedFrame.trace_id` 可直接读取）。未开启传播或旧服务端场景下请求帧不带
  `traceparent`，gateway 自建 root trace 并在响应帧回写 `trace_id`。握手 HTTP span
  仍由 gateway `DetachSpanContext` 与逐帧 span 解耦，但逐帧之间通过 `WsFrame` 字段对齐。
- **帧间引用（C+D）**：`send_frame(..., ref_trace_id=...)` 可显式声明本帧引用的 trace；
  `send_ack(ack_seq, ref_trace_id=...)` 自动按已收到的服务端帧（`seq → trace_id`）填入
  `ref_trace_id`；`send_read_receipt(conversation_id, last_read_message_id, ref_trace_id=...)`
  自动按推送 payload 的 `origin_trace_id`（缺失时回退帧 `trace_id`）填入 `ref_trace_id`。
  `ref_trace_id` 为合法 W3C trace id 时，帧的 `traceparent` 也生成在同一 trace 下，
  发送记录 `trace_id` 记为帧实际归属 trace（`ref_trace_id` 优先；非法值回退当前 trace）。
  `ReceivedFrame.trace_id` / `ReceivedFrame.origin_trace_id` / `traceparent` / `ref_trace_id`
  可直接读取；收发帧的证据摘要中也会保留这些 trace 字段。
- **Tempo 查询与校验**：`TestContext.tempo_trace_url(trace_id)` 返回
  `<AIM_TEMPO_URL>/api/traces/<trace_id>`；`TestContext.tempo()` 返回 `TempoClient`：
  - `get_trace(trace_id) -> list[TempoSpan]`：查询一次 Tempo（未入库返回空列表）。
  - `wait_for_trace(trace_id, predicate=..., timeout=..., interval=...)`：轮询等待链路入库，
    返回解析后的 span 列表（含 `name`、`trace_id`、`span_id`、`parent_span_id`、`attributes`，
    `span.attr("ws.frame_seq")` 可直接读取；OTLP JSON 的 int/bool/double/array 属性会解码）。
  - Tempo 查询请求不注入 `traceparent`，不会污染被测链路。
- **端到端链路**：只要 REST 入口注入了 `traceparent`，gateway → auth/logic/core RPC →
  RocketMQ 消费 → gateway push 的 span 都由后端现有传播机制挂到同一个 `trace_id` 下。

## 端到端测试与冒烟

`dev-tool/e2e/e2e_suite.py` 是功能端到端套件（基于 SDK，自动产出三件产物）：

```bash
dev-tool/.venv/bin/python dev-tool/e2e/e2e_suite.py
```

覆盖 auth、用户/好友、好友标签、群聊/成员/管理员/转让、WS 收发/心跳/Typing/ACK/已读、历史/时间线/统一搜索、
附件预签名上传下载、个人 Bot 管理、Bot OpenAPI 消息/已读/Webhook/附件下载。

`dev-tool/e2e/rl_smoke.py` 是限流验收套件（T1 REST / T2 WS / T3 Bot / T4 共享桶 / T5 非 SEND_MESSAGE opcode），
每个场景使用独立新用户池，无需依赖 `--setup` 或手工 profile：

```bash
dev-tool/.venv/bin/python dev-tool/e2e/rl_smoke.py all
```

`dev-tool/e2e/ws_trace_smoke.py` 使用 SDK 验证真实链路：

```bash
# 需要先重新构建并启动 gateway/core（新协议字段与 span 属性）
dev-tool/.venv/bin/python dev-tool/e2e/ws_trace_smoke.py
```

覆盖：注册/建会话 → Alice 发消息（c→s trace）→ Bob 收到推送（帧 `trace_id` /
`origin_trace_id` 与发送一致）→ Bob 在不同用例 trace 下发 ACK/已读回执（`ref_trace_id`
归回发送 trace）→ Tempo 查询该 trace 含 `ws.handle_send_message`、`ws.write_frame`
（`ws.frame_seq`/`ws.message_id`）与 `ws.handle_client_ack`（`ws.ack_seq`）。
支持 `--no-tempo`、`--tempo-timeout`、`--ws-timeout`、`--wait-users`。

## 自测

```bash
cd dev-tool
.venv/bin/python -m unittest discover -s tests -v
.venv/bin/python -m coverage run --branch --source=testsdk -m unittest discover -s tests
.venv/bin/python -m coverage report -m --include="testsdk/*"
/usr/bin/ruff check testsdk tests --select E,F,W,I --ignore E501
/usr/bin/ruff check bench e2e/e2e_suite.py e2e/rl_smoke.py e2e/ws_trace_smoke.py --select E,F,W,I --ignore E501
```


## HTML 报告模板

`report.html` 由 Jinja2 模板渲染，模板位于 `dev-tool/testsdk/templates/report.html.j2`：

- 渲染入口：`testsdk/report.py::build_report_html(payload)`，模板环境 `FileSystemLoader` + 自动转义 + `StrictUndefined`（变量写错会直接报错）。
- 模板保持单文件自包含：CSS 与筛选 JS 全部内联，不引用外部资源。
- 自定义过滤器：
  - `pretty_json`：JSON 美化 + 截断，输出 `<pre class="json">`（空值输出 `—`）。
  - `curl_block`：输出 `<pre class="curl">` 请求片段。
  - `check_ratio`：断言通过数 / 总数（如 `2/3`）。
  - `root_cause`：失败用例根因文案。
  - `case_steps`：按 `trace_seq_start/end` 或用例名挑出该用例的步骤记录。
- `summary.md` 仍由 `build_summary_markdown(payload)` 纯 Python 拼接，不依赖模板。
- 修改模板后无需重新生成产物，重新运行一次测试即可验证。

## 报告统计图

`report.html` 的"统计图"区块由 `dev-tool/testsdk/charts.py` 生成，全部是**内联 SVG**，不依赖 CDN 或图表库，保持单文件自包含。

- 渲染入口：`testsdk/charts.py::build_charts(payload)`，结果在 `build_report_html()` 中以 `charts` 变量注入模板；模板用 `chart_svg` 过滤器输出未转义的 SVG。
- 低层 SVG 构造器：`grouped_bar_chart`（分组柱状）、`horizontal_bar_chart`（横向柱状）、`line_chart`（折线）、`donut_chart`（环形）。
- 压测（`kind="bench"` 阶段记录）图表：
  - 各阶段延迟分位对比（p50/p90/p95/p99，取 `latency_ms` / `visible_ms` / `fanout_ms` / `push_ms` / `pull_ms`）。
  - 各阶段吞吐量（`avg_qps` / `msg_per_s` / `deliveries_per_s` / `visible_per_s` / `push_per_s`）。
  - 各阶段成功/失败分布（`total_requests`/`success`/`errors`/`sent`/`lost` 等）。
  - 错误类型分布环形图（`error_types` / `ack_error_types` / `pull_errors`）。
  - 延迟直方图：读取阶段指标里的 `*_histogram` 计数字典（`latency_histogram` / `visible_histogram` / `push_histogram` / `pull_histogram` / `fanout_histogram`），按 `histogram_counts()` 的桶口径聚合。
- 端到端步骤（`kind="http"/"ws"`）图表：接口耗时分布、状态码分布、接口平均耗时 Top、调用耗时时间线。
- 桶口径统一在 `testsdk/charts.py::LATENCY_BUCKETS`（`<5ms … >5s`），压测脚本用 `testsdk.histogram_counts()` 生成同口径计数。
