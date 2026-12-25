---
name: aim-dev-tool
description: AIM 开发测试工具（dev-tool）。Python CLI，覆盖 gateway 全部 REST 端点与 WebSocket 帧协议，支持多 profile 多用户并行测试、并发压测。当需要调试 REST/WS 接口、运行集成测试、压力测试、或新增命令时使用。
---
# aim-dev-tool

## 工具概览

| 工具 | 文件 | 用途 |
|------|------|------|
| 端到端测试 | `dev-tool/e2e/e2e_suite.py` | 基于 SDK 的全量 REST/WS/Bot/附件端到端测试套件（自动产出三件产物） |
| 前端自动化测试 | `dev-tool/e2e/frontend_e2e.mjs` | Playwright 无头浏览器驱动真实 Web 前端，覆盖注册登录、好友/标签、单聊与群聊、多 Web 端同时在线、已读/输入状态、发送失败重发、多媒体、半离线、幂等、replay、聚合搜索、历史分页、token 续期、长消息边缘、写扩散/游标推送路径等 28 个用例，产出 `test-artifacts/<run_id>/` 三件产物与截图 |
| 功能调试 | `dev-tool/e2e/aim_test.py` | 单端点调试、交互探索（legacy CLI） |
| 压力测试 | `dev-tool/bench/benchmark.py` | 并发压测、QPS/延迟分布、容量评估 |
| 写扩散压测 | `dev-tool/bench/fanout_bench.py` | 群规模/并发量阶梯扫描，定位写扩散推送的性能拐点 |
| 读写混合压测 | `dev-tool/bench/mixed_bench.py` | 大群游标推送 + 时间线拉取的端到端表现，与纯写扩散 A/B 对照 |
| 聚合搜索压测 | `dev-tool/bench/search_bench.py` | `GET /api/search` 端到端压测：自动造数/等索引、分 scope 阶段、游标分页与引用-only 契约校验 |
| 图表汇总 | `dev-tool/bench/round_report.py` | 把多阶段压测 JSON 汇总成单文件图表报告（场景对比、A/B 矩阵、延迟分位、吞吐、时延直方图） |
| 基础测试 SDK | `dev-tool/testsdk/` | 接口测试原语：产物/报告、trace、脱敏、状态 diff、断言、REST/WS 客户端、Tempo 查询 |
| 链路冒烟 | `dev-tool/e2e/ws_trace_smoke.py` | 基于 SDK 的 WS 发送→推送→ACK/已读 trace 关联与 Tempo 校验 |
| 限流验收 | `dev-tool/e2e/rl_smoke.py` | 基于 SDK 的限流验收测试（T1-T5，自建独立用户池） |
| OpenAPI 端到端 | `dev-tool/e2e/openapi_e2e.py` | 基于 SDK 的 `app/openapi/api` 全链路测试：管理面 / 运行面 / 错误码负例 / Webhook 验签 / 与 gateway WS 交叉 |
测试脚本与压测脚本共享 `dev-tool/testsdk` 的 HTTP/WS/账户/指标/报告原语与 Protobuf 编解码层；
`aim_test.py` 仅保留为交互调试 CLI。
新编写的接口测试脚本必须基于 `dev-tool/testsdk`（见 `references/testsdk.md`），自动产出
`test-artifacts/<run_id>/` 下的 `trace.jsonl`、`summary.md`、`report.html`。

## 使用顺序

- 先看 `references/setup.md`，确认 Python 环境和依赖就绪。
- 再看 `references/commands.md`，了解所有可用命令和交互模式。
- 编写接口测试脚本前看 `references/testsdk.md`，使用测试 SDK 原语与产物规范。
- 改命令或新增端点时：改 `dev-tool/e2e/aim_test.py`，然后更新本 Skill 的 `references/commands.md`。
- 端到端测试：`dev-tool/.venv/bin/python dev-tool/e2e/e2e_suite.py`（全量 REST/WS/Bot/附件，产出 `test-artifacts/<run_id>/`）。
- 前端自动化测试：`node dev-tool/e2e/frontend_e2e.mjs`（需前端 `http://localhost:5173` 与后端测试环境已启动；默认无头 Chromium，`--headed` 可观察；详见 `references/frontend-e2e.md`）。
- 限流验收：`dev-tool/.venv/bin/python dev-tool/e2e/rl_smoke.py all`（T1-T5）。
- OpenAPI 端到端：`dev-tool/.venv/bin/python dev-tool/e2e/openapi_e2e.py`（需 `aim-openapi:8890` + gateway；`--db-negative` 额外覆盖 40122）。
- CI 完整 e2e：`.github/workflows/pr-check.yaml` 的 `e2e` job 起真实 compose 栈，串行跑 `e2e_suite.py`、`openapi_e2e.py --db-negative`、`rtc_smoke.py`、`ws_trace_smoke.py`、`frontend_e2e.mjs`；`rl_smoke.py` 仍在手动 `smoke-test.yaml`。
- 压测时：`python dev-tool/bench/benchmark.py <scenario>`，详见下方 "压力测试" 段落。
- 压测跑完出图表：`python dev-tool/bench/round_report.py --results-dir <导出的 JSON 目录>`，
  汇总成 `test-artifacts/<run_id>/report.html`（内联 SVG 单文件）+ `summary.md` + `trace.jsonl`。

## 压力测试

`dev-tool/bench/benchmark.py` — 并发压测工具，基于 `testsdk` 的 HTTP/WS 轻量原语（`capture=False`）与 `testsdk.bench` 指标引擎。

### 压测架构

```
dev-tool/bench/benchmark.py
├── MetricsCollector    → 线程安全的指标采集（延迟、错误、状态码）
├── RateLimiter         → 令牌桶速率控制 + 渐进加压
├── LoadGenerator       → ThreadPoolExecutor 并发引擎
├── ReportPrinter       → 实时进度 + ASCII 延迟直方图
├── RegisterScenario    → 批量注册压测
├── LoginScenario       → 批量登录压测
├── FriendChainScenario → 好友链压测（注册→登录→加好友→接受）
├── WsMessageScenario   → WS 消息并发压测（端到端延迟：A→服务器→B）
├── MixedScenario       → REST + WS 混合负载
└── CLI (argparse)      → 子命令模式
```

### 压测场景

| 命令 | 说明 | 示例 |
|------|------|------|
| `register` | 批量注册用户 | `python dev-tool/bench/benchmark.py register --users 100 --rps 50` |
| `login` | 批量登录 | `python dev-tool/bench/benchmark.py login --users 100` |
| `friend-chain` | 好友链（注册→登录→加好友→接受） | `python dev-tool/bench/benchmark.py friend-chain --users 50` |
| `ws-message` | WS 消息并发发送 | `python dev-tool/bench/benchmark.py ws-message --users 20 --messages-per-user 100` |
| `presence` | 好友在线状态查询压测 | `python dev-tool/bench/benchmark.py presence --users 50 --rps 100` |
| `mixed` | REST + WS 混合负载 | `python dev-tool/bench/benchmark.py mixed --users 100 --duration 30 --rps 200` |

### 通用参数

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--users N` | 100 | 并发用户数 |
| `--rps N` | 0 (不限) | 目标每秒请求数 |
| `--duration N` | 0 (跑完即止) | 持续时间（秒） |
| `--ramp-up N` | 0 | 渐进加压时间（秒） |
| `--output PATH` | — | 输出 JSON 报告路径 |
| `--quiet` | — | 静默模式（屏蔽 WS 帧日志） |

### 指标说明

压测输出包含以下指标：

| 指标 | 说明 |
|------|------|
| **Total Requests** | 总请求数 |
| **Success / Errors** | 成功/失败数及比例 |
| **Avg QPS** | 平均每秒请求数 |
| **Min / Avg / Max** | 延迟最小值/均值/最大值 |
| **P50 / P90 / P95 / P99** | 延迟百分位分布 |
| **Error Types** | 错误类型细分（`api_40400`、`recv_timeout`、`ws_disconnected`、`orphaned`、`ConnectionError` 等） |
| **Latency Histogram** | ASCII 延迟分布直方图 |

> **ws-message 延迟语义**：端到端延迟，A 发送消息 → 服务器 → B 收到 PUSH_MESSAGE。通过 `client_msg_id` 关联发送与接收，超时 30 秒未收到推送则记录 `recv_timeout` 错误。
>
> **WS 断线重连**：`WSClient` 内置自动心跳（默认 30s 间隔）和自动重连（默认最多 3 次，指数退避）。压测 `send_one` 捕获 `RuntimeError("Not connected")` 后尝试重连并重试发送（最多 3 次）；重连仍失败则记录 `ws_disconnected` 错误。

### 典型用法

```bash
cd dev-tool

# 快速验证：小规模注册
python dev-tool/bench/benchmark.py register --users 10

# 容量评估：500 用户注册 + 50 RPS 限速 + 10s 渐进加压
python dev-tool/bench/benchmark.py register --users 500 --rps 50 --ramp-up 10

# WS 消息压测：50 用户每用户发 500 条消息
python dev-tool/bench/benchmark.py ws-message --users 50 --messages-per-user 500 --quiet

# 混合负载：100 用户持续 60 秒，限速 200 RPS，输出 JSON 报告
python dev-tool/bench/benchmark.py mixed --users 100 --duration 60 --rps 200 --output report.json
```

### 输入/输出格式

**JSON 报告格式** (`--output`):

```json
{
  "title": "mixed",
  "duration_s": 60.0,
  "total_requests": 12000,
  "success": 11950,
  "errors": 50,
  "error_rate": 0.004,
  "avg_qps": 200.0,
  "latency_ms": {
    "min": 0.5, "avg": 5.2, "max": 150.3,
    "p50": 3.1, "p90": 8.5, "p95": 12.2, "p99": 25.8
  },
  "error_types": {
    "api_50000": 45,
    "ConnectionError": 5
  }
}
```
## 聚合搜索压测（search_bench.py）

`dev-tool/bench/search_bench.py` —— 对独立搜索域的 `GET /api/search`（`UnifiedSearch`）做端到端压测：

- 自动造数：注册带唯一搜索 token 的用户、建好友关系/群聊、通过 WS 发送带 token 的消息；
- 轮询五类 scope 等待异步索引就绪（未就绪默认中止，可用 `--ignore-ready` 跳过）；
- 按阶段压测 `all` + `users/friends/conversations/messages/friend_applications`，
  支持 `--query-mode hot|mixed|miss`、`--paginate` 游标翻页、
  `--conversation-ratio` 会话过滤比例、`--rps`/`--duration`/`--requests`；
- 基于 `UserSendPacer` 默认按每用户 90/60s 预限速（对齐 gateway 100/60s 配额，
  `--user-quota 0` 关闭），避免 429 掩盖搜索延迟；
- 校验引用-only 契约（无 `users/friends/...` 旧顶级字段、无 `snippet/content/text/title/body`），
  输出 `latency/json`、hit_rate、avg_hits，并写入 `test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}`。

```bash
# 默认 6 个阶段，每阶段 10s
python dev-tool/bench/search_bench.py --users 20 --duration 10

# 高并发/限定阶段 + 翻页
python dev-tool/bench/search_bench.py --users 50 --workers 32 \\
    --stages all,users,messages --duration 30 --rps 200 --paginate \\
    --output results/search.json

# 热查询 / 空结果专项
python dev-tool/bench/search_bench.py --users 20 --duration 10 --query-mode hot
python dev-tool/bench/search_bench.py --users 20 --duration 10 --query-mode miss
```

Go 微基准（`search.rpc`）：

```bash
go test ./app/search/rpc/service -run '^$' -bench 'BenchmarkTextCleaner|BenchmarkSearchService' -benchmem
go test ./app/search/rpc/internal/logic/searchservice -run '^$' -bench BenchmarkUnifiedSearchLogic -benchmem
# 真实 SQL 路径（需要 aim_search 测试库）
AIM_TEST_SEARCH_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/aim_search?sslmode=disable' \\
  go test ./app/search/rpc/model/dao -run '^$' -bench BenchmarkIntegrationSearchQuery -benchmem
```

## 写扩散压测（fanout_bench.py）

`dev-tool/bench/fanout_bench.py` —— 专门测量**纯写扩散推送**下，群规模与并发量到达什么量级时性能明显下降。

被测链路（单网关节点）：

```
发送方 WS SEND_MESSAGE
  → gateway → core（落库 + aim-message-transfer）
  → core DeliveryConsumer (Concurrency=1) → 查会话成员 → 按在线成员所在 node 打包发布 aim-gateway-push
  → gateway PushConsumer  (Concurrency=1) → DeliverLocalMembers 逐成员串行写 WS 帧
```

即一条群消息的写放大 ≈ 在线群成员数，且扇出在节点内串行。

### 扫描模式

| 模式 | 说明 | 示例 |
|------|------|------|
| `group` | 固定并发发送者，阶梯放大群规模 | `--mode group --group-sizes 10,50,100,200 --senders 4` |
| `concurrency` | 固定群规模，阶梯放大并发发送者 | `--mode concurrency --group-size 100 --concurrency 1,2,4,8,16` |
| `matrix` | 群规模 × 并发二维扫描 | `--mode matrix --group-sizes 50,100,200 --concurrency 1,4,16` |

### 指标

| 指标 | 含义 |
|------|------|
| `delivery_ratio` | 送达率 = 实收推送数 /（成功发送数 ×（在线成员数-1）） |
| `latency_ms` | 单条投递延迟：send → 某接收方收到 PUSH_MESSAGE |
| `fanout_ms` | 整条消息扇出延迟：send → 最后一个接收方收到 |
| `msg_per_s` / `deliveries_per_s` | 发送吞吐 / 投递帧吞吐 |

### 拐点判定

每个序列以**负载最低的阶段为基线**，任一条件命中即判为“明显下降”：

- 投递 P95 > 基线 P95 × `--knee-factor`（默认 2.0）
- 送达率 < `--min-delivery`（默认 0.99）
- 发送错误率 > `--max-error`（默认 0.01）

`matrix` 模式按群规模分组，各自独立判定；结论与逐阶段明细可用 `--output` 导出 JSON。

### 注意事项

- 全部群成员都会建立 WS 连接（扇出满负荷），单进程 Python 客户端在线连接数 >1000 时自身会成为瓶颈。
- 发送前先登记 `client_msg_id` 再发帧，避免极快推送先于登记到达而被误判为丢失。
- 发送失败会撤销登记，不计入期望投递数；服务端 `SERVER_ACK` 非 ACCEPTED 计入 `ack_errors`。
- `--settle`（默认 15s）超时未到齐的推送计为丢失；`--warmup`（默认 3s）等待 presence 注册。
- 压测结束后默认解散群，`--keep-groups` 可保留。
- `--sync-wait`（默认 5s）等待注册用户事件同步到 logic 库，否则首次建群会 `user not found`。

### gateway 限流对压测的影响（重要）

gateway 的 `RateLimitQuota`（默认 100 次/60s，按 `(device_id, user_id)` 滑动窗口）
**同时计入 WS `SEND_MESSAGE` 帧**，而不只是 REST 请求（实测：5 条消息 + 1 次建群 = 计数 6，
WS 建连与注册/登录不计数）。因此：

- 单用户发送上限约 100 条/分钟，跨阶段复用同一批用户会很快把配额打满，
  表现为 `POST /api/conversations/group` 返回 `[42900] rate limit`。
- 脚本对策：owner 只建群/解散不发送；发送者按剩余配额排序轮换；
  `--user-quota`（默认 90）在客户端按用户节流；建群遇 42900 自动等待重试；
  `--stage-cooldown` 可在阶段间留冷却。

## 读写混合压测（mixed_bench.py）

`dev-tool/bench/mixed_bench.py` —— 测量 core 「群聊按活跃关注设备数选择投递模式」的性能：
连接建立后每个成员上报 `FRAME_TYPE_FOCUS_CONVERSATION`（每 40s 续报），core 按活跃关注
设备数是否达到 `core.FocusFanoutThreshold`（默认 50）选择游标推送或写扩散正文。达到阈值
时只推时间线游标，客户端按游标拉时间线取正文；低于阈值走纯写扩散。脚本为每个成员模拟
真实客户端（收到游标 → 按本地游标拉时间线），用**「消息可见」**作为两种模式统一口径的端到端指标。

### 用法

```bash
# 群规模扫描（在线成员均上报关注，按阈值区分写扩散 / 游标模式）
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 10,49,50,100,200 --senders 4

# A/B 对照：服务端 FocusFanoutThreshold 调高 = 纯写扩散基线，阈值 50 = 读写混合
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 --senders 8 \
    --messages 50 --threshold 100000 --output fanout_baseline.json
```

`--threshold` 必须与服务端 `core.FocusFanoutThreshold` 一致，否则脚本预判的模式与服务端判定会错。
因为脚本成员都会上报关注，基线阶段需要同时把服务端 `FocusFanoutThreshold` 调高并重启 core。

### 指标

| 指标 | 含义 |
|------|------|
| `visible_ratio` | 可见率 = 成员看到消息的次数 /（成功发送数 ×（在线成员数 − 发送者数)） |
| `visible_ms` | 可见延迟：send → 成员侧拿到正文（写扩散=收到推送；游标模式=拉取返回） |
| `push_ms` | 推送延迟：send → 成员侧收到推送帧 |
| `pull_ms` / `pull_per_member_msg` | 时间线拉取延迟 / 每个「成员·消息」引发的拉取次数（<1 说明拉取被合并） |
| `bytes_per_member_msg` | 传到成员侧的正文字节（写扩散=推送正文，游标模式=拉取返回） |

发送方自己的连接不会收到回显（gateway `skipsSource`），因此可见期望里不含发送者自身。

### 实测结论（本地单网关，4 发送者 × 20 条，payload 64B）

| 群规模 | 写扩散可见 p50/p95 | 读写混合可见 p50/p95 | 可见率 |
|--------|-------------------|---------------------|--------|
| 49 | 63ms / 91ms | —（阈值以下仍写扩散） | 100% |
| 50 | 166ms / 279ms | 351ms / 576ms | 100% |
| 100 | 198ms / 360ms | 533ms / 638ms | 100% |
| 200 | 391ms / 724ms | 939ms / 1141ms | 100% |

重载（200 成员、8 发送者 × 50 条 = 400 条）：写扩散可见 p50 1.60s / p95 3.22s，
读写混合 p50 11.25s / p95 16.49s，两者可见率都是 100%。

要点：

- **延迟变差**：游标链路多一跳——logic 归档并分配 seq → 发 `aim-timeline-events` →
  core `TimelineConsumer` → 推游标 → 客户端再发一次 REST 拉取；可见延迟约为写扩散的 2–4 倍。
- **扇出帧数没变**：游标仍按成员逐个推帧（`DeliverLocalCursor`），只是帧体更小；
  客户端最终仍要拉走同样的正文，所以**带宽基本持平**（实测 65–70B/成员·消息，两种模式一致）。
- **收益点在"不拉就不传"**：客户端不拉取时只消耗游标帧的带宽，正文留在 DB；
  且一次拉取可批量取回多条消息（实测 0.04–0.17 次拉取/成员·消息）。
- **拉取会吃用户限流配额**：时间线拉取是 REST 请求，计入 gateway
  `RateLimitQuota`（100 次/60s 每用户），重载时实测出现 `[42900]`，客户端必须退避重试。

### 与旧「写扩散二维矩阵」对比（吞吐上限是否提高？）

同一参数（群规模 10/50/100/200 × 并发 1/2/4/8/16，每发送者 20 条，payload 64B）跑两遍：
旧矩阵是纯写扩散（`core.GroupFanoutThreshold=100000`），新矩阵走读写混合（阈值 50）。
「帧/s」两边同口径：写扩散=正文推送帧，新=时间线游标帧。

| 群规模 | 并发 | 写扩散 帧/s | 读写混合 帧/s | 帧吞吐变化 | 写扩散可见 p95 | 读写混合可见 p95 |
|--------|------|------------|-------------|-----------|---------------|-----------------|
| 10 | 1 | 219 | 1,719 | +684%* | 819ms | 103ms |
| 10 | 2 | 2,289 | 2,302 | +0.5% | 150ms | 150ms |
| 10 | 4 | 2,615 | 2,691 | +2.9% | 256ms | 253ms |
| 10 | 8 | 2,970 | 3,399 | +14.4% | 423ms | 358ms |
| 10 | 9 | 3,034 | 3,185 | +5.0% | 468ms | 454ms |
| 50 | 1 | 8,686 | 5,870 | −32.4% | 109ms | 268ms |
| 50 | 4 | 11,808 | 9,597 | −18.7% | 300ms | 474ms |
| 50 | 8 | 15,249 | 10,528 | −31.0% | 426ms | 2,906ms |
| 50 | 16 | 15,799 | 12,081 | −23.5% | 814ms | 15,146ms |
| 100 | 4 | 18,514 | 9,637 | −47.9% | 392ms | 756ms |
| 100 | 8 | 15,676 | 15,860 | +1.2% | 828ms | 1,145ms |
| 100 | 16 | 15,468 | 7,174 | −53.6% | 1,740ms | 3,970ms |
| 200 | 1 | 15,407 | 10,733 | −30.3% | 245ms | 770ms |
| 200 | 4 | **19,993** | 16,630 | **−16.8%** | 745ms | 1,190ms |
| 200 | 8 | 18,540 | 7,784 | −58.0% | 1,449ms | 4,166ms |
| 200 | 16 | 19,273 | 4,422 | −77.1% | 2,689ms | 15,217ms |

* 群 10 低于阈值，两边都是写扩散，差异来自环境噪声，可作为对照基线。

结论：**吞吐上限没有提高，反而下降**。旧矩阵峰值 19,993 帧/s（群 200 并发 4），
新矩阵峰值 16,630 帧/s（−17%）；并发 8/16 时掉到 7,784 / 4,422 帧/s（−58% / −77%）。
原因是游标链路把「归档 + 时间线事件 + 游标推送 + 客户端拉取」串在扇出之前，
帧数没少（仍按成员逐个推帧）却多了一跳和一次 REST 往返，管道更早饱和。

附带问题：拉取是 REST 请求，计入 gateway 用户限流（100 次/60s），
矩阵里实测出现 193/196 次 `[42900]`（群 50 并发 8/16），并导致可见率掉到 95.6%/96.3%
（旧矩阵全部阶段都是 100% 送达）。


### 第三轮：加了「时间线正文缓存预热」之后的复测（2026-12-19 晚）

`feat(logic): 大群读扩散预热消息正文缓存` 之后重跑同一套压测（logic 换成新镜像，
core/gateway 镜像与第二轮相同）。结论分两块：

**1) 数据库读压力明显下降（这是缓存的真实收益）**

重负载同参数对比（群 200、16 发送者 × 20 条 = 320 条、200 成员在线，
`pg_stat_reset()` 后单独统计 `aim_logic` 库）：

| 指标 | 关缓存 | 开缓存 | 变化 |
|------|--------|--------|------|
| `messages` 表索引扫描次数 | 1,996 | 1,574 | −21% |
| `tup_returned`（返回行数） | 480,819 | 135,766 | **−72%** |
| `tup_fetched`（实际取回行数） | 16,817 | 2,581 | **−85%** |
| `blks_hit`（命中缓冲块） | 102,736 | 28,523 | −72% |
| `xact_commit` | 5,278 | 4,379 | −17% |

**2) 端到端延迟没有可测量的改进**

每个阶段单独起一个进程（全新用户池、全新 token 与配额窗口）做 A/B：

| 群规模 | 并发 | 关缓存可见 p95 | 开缓存可见 p95 | 关缓存拉取 p95 | 开缓存拉取 p95 | 关/开 拉取次数 |
|--------|------|---------------|---------------|---------------|---------------|---------------|
| 50 | 4 | 498ms | 465ms | 21.3ms | 20.8ms | 691 / 734 |
| 100 | 4 | 609ms | 639ms | 20.4ms | 22.9ms | 934 / 821 |
| 100 | 16 | 2,644ms | 2,421ms | 25.1ms | 24.4ms | 2,090 / 2,405 |
| 200 | 4 | 962ms | 891ms | 19.2ms | 18.4ms | 1,248 / 1,465 |
| 200 | 16 | 1,020ms | 1,135ms | 18.5ms | 19.1ms | 4,802 / 4,522 |

拉取延迟两边都在 18–25ms，说明时间线读并不是瓶颈（DB 读的是几十行，全在 buffer 里），
瓶颈在「归档 → 时间线事件 → 游标推送 → 客户端拉取」这条链的推送侧
（群 200 并发 16 时游标帧到达 p95 仍有 4.0–4.4s）。缓存把 DB 读省掉了，
但省下的时间不在关键路径上。

**矩阵对比（第二轮 vs 第三轮）不能直接用来看缓存**：整轮矩阵跑 20 个阶段、
同一个 4 个发送者用户连续发消息，会撞上两处服务端约束：

- gateway 用户限流 100 次/60s（REST 拉取和 WS 发消息都算）→ `[42900]`
  导致可见率掉到 80%–99%，个别阶段整段消息被拒（`ack_errors`=20，可见率 0%）；
- auth `AccessTTL: 5m` → 长跑后 token 过期，阶段直接失败（`建群失败: token expired`）。

阶段隔离（每阶段独立进程）后，即使**关掉缓存**，群 100 并发 16 的可见 p95 也从
第二轮矩阵的 3,970ms 降到 2,644ms——说明矩阵里的“大幅提升”主要来自方法学，
不是缓存。

**顺带发现的两个实现问题**

- `timelinePageFromWindow` 的窗口命中固定返回 `HasMore=true`（为了兜住归档与预热
  之间的毫秒级空窗），客户端因此每次拉取后都要多发一次请求回源确认；
  这让开缓存时 `xact_commit` 只降 17%（查询次数没少，只是不再取回行）。
  （2026-12-20 已修复：系统消息并入同一归档路径，窗口新增归档高水位，
  `HasMore` 改为 `next_cursor < latest`，高水位缺失/落后时回退数据库。）
- 游标帧到达客户端的比例极低（群 200 并发 16 期望 63,680 帧，实测只到 2,468–3,057 帧），
  开/关缓存都一样，说明网关/客户端侧对游标帧做了合并；消息本身不丢
  （拉取按游标批量取回，可见率 100%），但“帧/s”这个指标在游标模式下已经不可比。

### 第四轮：完整压测复跑（2026-12-21）

方法：`benchmark.py` 六个场景 + `fanout_bench`/`mixed_bench` 群规模矩阵
（群 10/50/100/200 × 并发发送者 1/2/4/8/16，共 20 个阶段），**每个阶段独立进程**
（全新用户池与 token 窗口，规避 gateway 限流与 auth token 过期），
4 发送者 × 20 条消息、payload 64B。A/B 通过切换 core `GroupFanoutThreshold`
（50 = 读写混合 ↔ 100000 = 纯写扩散，重启 core 生效，跑完已恢复 50）。

**1) 场景压测（服务端阈值 50）**

| 场景 | 规模 | 请求数 | 成功 / 失败 | p50 / p95 | 备注 |
|------|------|-------:|-------------:|-----------|------|
| register | 200 用户 | 200 | 200 / 0 | 101ms / 148ms | 实测 1.39 req/s（注册链路本身慢） |
| login | 200 用户 | 200 | 200 / 0 | 224ms / 409ms | 186 req/s |
| friend-chain | 50 组链 | 50 | 50 / 0 | 17ms / 26ms | |
| presence | 50 用户 | 25 | 25 / 0 | 14ms / 21ms | 只有有好友关系的用户产生请求 |
| ws-message | 20 用户 × 50 条 | 500 | 500 / 0 | 25ms / 42ms（max 342ms） | 端到端 A→B，314 msg/s |
| mixed | 100 用户 / 30s / 200 rps | 63,734 | 46,021 / 17,713 | 6.8ms / 16.2ms | 失败全部是 `api_42900`（gateway 用户限流 100 次/60s），2049 req/s |

`mixed` 的 17,713 次 429 是**限流配额打满**而不是服务异常：目标 200 rps 分摊到 100 个用户
＝ 每人 2 rps > 配额 1.67 rps。若要压满吞吐，必须把用户数提高到 ≥ 目标 rps × 0.6s
（200 rps 至少需要 400 个用户）或放宽 `RateLimitQuota`。

**2) 矩阵 A/B（写扩散 = 阈值 100000，读写混合 = 阈值 50）**

| 群规模 | 并发 | 写扩散可见 p50/p95 | 读写混合可见 p50/p95 | 可见率（两模式） | 写扩散帧/s | 读写混合帧/s | 帧吞吐变化 |
|--------|------|-------------------|--------------------|------------------|----------:|------------:|----------:|
| 10 | 1 | 81ms / 122ms | 78ms / 113ms | 100% / 100% | 1,444 | 1,547 | +7.1% |
| 10 | 2 | 118ms / 204ms | 101ms / 195ms | 100% / 100% | 1,676 | 1,729 | +3.2% |
| 10 | 4 | 151ms / 292ms | 173ms / 360ms | 100% / 100% | 2,300 | 1,854 | −19.4% |
| 10 | 8 | 321ms / 627ms | 259ms / 438ms | 100% / 100% | 2,096 | 2,866 | +36.7% |
| 10 | 16 | 368ms / 604ms | 361ms / 647ms | 100% / 100% | 2,424 | 2,279 | −5.9% |
| 50 | 1 | 104ms / 144ms | 272ms / 334ms | 100% / 100% | 6,516 | 3,764 | −42.2% |
| 50 | 2 | 128ms / 219ms | 290ms / 335ms | 100% / 100% | 8,450 | 6,570 | −22.3% |
| 50 | 4 | 189ms / 294ms | 416ms / 566ms | 100% / 100% | 12,342 | 8,381 | −32.1% |
| 50 | 8 | 304ms / 492ms | 642ms / 1,064ms | 100% / 100% | 14,106 | 8,492 | −39.8% |
| 50 | 16 | 470ms / 797ms | 1,217ms / 1,749ms | 100% / 100% | 16,388 | 9,108 | −44.4% |
| 100 | 1 | 140ms / 219ms | 289ms / 376ms | 100% / 100% | 8,584 | 8,235 | −4.1% |
| 100 | 2 | 248ms / 422ms | 388ms / 482ms | 100% / 100% | 8,964 | 11,085 | +23.7% |
| 100 | 4 | 900ms / 1,105ms | 624ms / 780ms | 100% / 100% | 6,974 | 13,346 | +91.4% |
| 100 | 8 | 451ms / 783ms | 1,180ms / 1,365ms | 100% / 100% | 18,670 | 12,866 | −31.1% |
| 100 | 16 | 1,695ms / 2,414ms | 2,139ms / 2,805ms | 100% / 100% | 12,281 | 12,455 | +1.4% |
| 200 | 1 | 472ms / 659ms | 478ms / 660ms | 100% / 100% | 5,889 | 11,119 | +88.8% |
| 200 | 2 | 1,055ms / 1,353ms | 709ms / 878ms | 100% / 100% | 5,718 | 13,297 | +132.5% |
| 200 | 4 | 712ms / 1,068ms | 1,066ms / 1,261ms | 100% / 100% | 14,262 | 16,407 | +15.0% |
| 200 | 8 | 845ms / 1,480ms | 2,146ms / 2,599ms | 100% / 100% | 19,823 | 15,686 | −20.9% |
| 200 | 16 | 1,520ms / 2,671ms | 11,595ms / 13,214ms | 100% / 100% | 21,070 | 4,979 | −76.4% |

**3) 结论**

- **与第二/三轮一致：读写混合没有提高吞吐上限，反而在高并发下明显下降。**
  群 50 并发 16 帧吞吐 −44%，群 200 并发 16 −76%；可见延迟在群 200 并发 16 从
  2.67s 恶化到 13.2s（5 倍）。游标链路（归档 → 时间线事件 → 游标推送 → 客户端 REST 拉取）
  在扇出前多了一跳 + 一次往返，管道更早饱和。
- **可见率与送达率均为 100%**，没有消息丢失；拉取被批量合并得很好
  （`pull_per_member_msg` 0.034–0.224，即一个成员一条消息平均只触发 0.03–0.22 次拉取）。
- **群 10 是天然对照组**（低于阈值，两边都是写扩散），差异 −19% ~ +37%，属环境噪声，
  说明本轮环境噪声量级在 ±30% 左右：单阶段、非重复的矩阵数值不能当作精确结论，
  结论应看量级（差距 2–5 倍）而不是百分点。
- **`fanout_bench` 在游标模式下看不到正文推送**：服务端阈值 50 时群 ≥50 的阶段
  `delivery_ratio = 0`（推送的是游标帧而非正文），这是预期行为，不是消息丢失；
  要用 `fanout_bench` 测纯写扩散必须把 core 阈值临时调高。

### 第五轮：按「活跃关注设备数」选择投递模式后的复跑（2026-12-21 下午）

core 的投递模式改成按**活跃关注设备数**判定（`core.FocusFanoutThreshold`，默认 50），
不再按群成员数。`mixed_bench.py` 新增 `--focus-ratio`（只让一部分成员上报
`FOCUS_CONVERSATION`）与 `--no-pull`（游标模式不拉时间线，用于诊断）。

方法：每阶段独立进程（全新用户池与 token 窗口），4~16 发送者 × 20 条，payload 64B；
A/B 通过临时切换 core `FocusFanoutThreshold`（50 ↔ 100000，重启 core 生效，跑完已恢复 50）：

| 组 | 服务端阈值 | 客户端 `--threshold` | `--focus-ratio` | 关注设备数 | 服务端判定 |
|----|-----------|---------------------|-----------------|-----------|-----------|
| 写扩散基线 | 100000 | 100000 | 1.0 | 全部 | 写扩散 |
| 游标模式 | 50 | 50 | 1.0 | 全部 | 游标 |
| 部分关注 | 50 | 50 | 0.1 | 群规模的 10% | 写扩散 |

**1) 主结果（可见率均 100%，除游标模式群 50 的 99.9%）**

| 群规模 | 并发 | 写扩散可见 p50/p95 | 游标模式可见 p50/p95 | 部分关注可见 p50/p95 | 写扩散帧/s | 游标帧/s | 部分关注帧/s |
|--------|------|-------------------|--------------------|--------------------|----------:|--------:|-----------:|
| 50 | 16 | 524ms / 874ms | 1857ms / 3467ms | 513ms / 870ms（关注 5） | 14,739 | 5,290 | 14,695 |
| 200 | 4 | 529ms / 848ms | 1223ms / 1467ms | 773ms / 1129ms（关注 20） | 17,499 | 14,272 | 13,464 |
| 200 | 16 | 1566ms / 2862ms | 9006ms / 11297ms | 1605ms / 2808ms（关注 20） | 20,811 | 5,994 | 21,132 |

**2) 结论**

- **按关注设备数判定已生效**：群规模不变、只改关注设备数，模式随之切换。
  群 50 / 并发 16：50 个关注设备 → 游标（可见 p95 3467ms、5290 帧/s）；
  49 个关注设备（`--focus-ratio 0.98`）→ 写扩散（p95 890ms、14551 帧/s）。
  core 日志能看到服务端判定：`conversation %d has %d active focus devices (threshold %d)`。
- **大群「少数人真在看」的场景不再退化**：群 200 / 并发 16、只有 20 个设备关注时，
  可见 p95 2808ms、21132 帧/s，与写扩散基线（2862ms、20811 帧/s）持平。
  旧规则（按成员数）会把同样的场景强制走游标（11297ms、5994 帧/s，劣化 4 倍）。
- **全员关注的场景仍然退化**：与第四轮一致，游标模式可见 p95 是写扩散的 3~4 倍
  （群 200/并发 16：11297ms vs 2862ms）。改动只改变「谁来判定」，没有改变游标链路本身的成本。

**3) 剩余瓶颈（游标模式）**

- **服务端多一跳且串行**：游标链路是「logic 归档 → `aim-timeline-events` →
  core `TimelineConsumer` → 推游标」，归档成为推送的前置；写扩散模式下归档与扇出是并行的。
  core 日志实测 `delivery event` → `timeline event` 间隔 p50 0.83s / p95 2.2s / max 2.6s
  （群 60 轻负载时只有 88ms，说明这部分是负载相关的排队，不是固定开销）。
- **服务端 O(成员数) presence 扫描**：每条消息都要 `push.PartitionMembers`
  逐成员 `IsUserOnline` + 节点解析，另加每个离线成员一条 `OfflinePushEvent`；
  跑在 `DeliveryConsumer`(Concurrency=1) / `TimelineConsumer`(Concurrency=4) /
  gateway `PushConsumer`(Concurrency=1) 的串行消费里。320 条 × 200 成员 ≈ 63,680 帧，
  gateway 推送消费者尾部积压约 2s（写扩散与游标模式同样存在，不是游标独有）。
  **已修复（2026-12-21）**：`PresenceDirectory` 新增 `GetUserGatewayNodesBatch`，`PartitionMembers`
  改为单次 Redis Pipeline 解析全部成员，往返次数从 O(成员数) 降到 O(1)；每个离线成员一条
  `OfflinePushEvent` 与串行消费并发度仍是后续可优化点。
- **客户端拉取是可见延迟的主要来源（第四轮结论需要修正的地方）**：
  第四轮「游标模式慢 4~5 倍」有相当一部分是压测客户端自身成为瓶颈——
  200 个 WS 读线程与 16 个拉取线程在同一个 Python 进程里抢 GIL。
  把 `--pull-workers` 降到 2：游标帧到达 p95 从 7850ms 降到 **3060ms**（与 Tempo 里
  gateway 写帧时刻 2.9s 吻合），但可见 p95 反而升到 13560ms（拉取被饿死）。
  `--no-pull` 时整条链路 3.0s 内把 63,680 个游标帧全部推完。
  也就是说：服务端帧到达只比写扩散慢 0.3~0.9s，真正的可见延迟来自
  「客户端再发一次 REST 拉取」的排队 + gateway 每用户 100 次/60s 限流
  （实测每阶段 12~13 次 `[42900]`）。
- **下一步优化优先级**：① 客户端拉取侧（拉取限流与发送限流分离、拉取合并）；
  ② core 的 O(成员数) presence 扫描批量化/缓存；③ 让归档与游标推送并行，
  避免归档成为推送的前置。

产物：`test-artifacts/round5/`（各阶段 JSON、core 日志、Tempo 采样），
图表报告 `test-artifacts/20261221-152850-cb8551c6/report.html`。
### 第六轮：presence 批量化修复后的复跑（2026-12-21 傍晚）

core 提交 e347005 将 `push.PartitionMembers` 的逐成员 presence 查询改为单次 Redis Pipeline
（`PresenceDirectory.GetUserGatewayNodesBatch`，L1 命中不出内存），往返次数从 O(成员数) 降到 O(1)。
复跑主场景（群 200 × 16 发送者 × 20 条 = 320 条、200 成员在线）与对照参数。每阶段独立进程；
服务端 `FocusFanoutThreshold=50` 未动，写扩散口径用 `--focus-ratio 0.1`（关注设备数 < 阈值，
服务端判定写扩散），游标口径 `--focus-ratio 1.0`。

结果 vs 第五轮基线（可见/投递 p50/p95）：

| 阶段 | 第五轮（修复前） | 第六轮（修复后） | 变化 |
|------|----------------|----------------|------|
| fanoutpure 200×16（fanout_bench，送达 100%） | 第四轮矩阵同参数：21,070 帧/s、p95 2.67s | 22,132 投递/s、p95 2.22s | 帧/s +5%、p95 −17% |
| 写扩散 200×4 | 773/1129ms | 533/906ms | p95 −20% |
| 写扩散 200×16（fanoutbase 口径） | 1605/2808ms | 1710/2770ms | 持平 |
| 写扩散 50×16 | 513/870ms | 513/911ms | 持平 |
| 游标 200×4 | 1223/1467ms、14,272 帧/s | 1100/1330ms、16,116 帧/s | 可见 −12%、帧/s +13% |
| 游标 200×16 | 9006/11297ms、5,994 帧/s | 10760/12320ms、5,630 帧/s | 持平（±10% 噪声内，客户端 GIL 主导） |
| 游标 nopull 200×16（纯服务端推送） | ~3.0s 推完 63,680 帧 | 19,857 帧/s（≈3.2s） | 持平 |

benchmark.py：ws-message 20×50 端到端 p50/p95 = 23/39ms（0 错误）；presence 25/25 通过；
mixed 100 用户/30s/200rps 实测 2,322 QPS、p95 12.3ms，19,246 个错误全部是已知 `api_42900`
配额产物（目标 rps 超过每用户配额，与第四轮同样非服务故障）。

结论：

- **「在线状态查询串行化导致的消息挤压」已消除**：`PartitionMembers` 每条消息一次 pipeline
  解析全部成员（core 日志确认批量路径生效：`wrote fan-out` / `pushes a cursor`，无慢日志无错误），
  中负载阶段（群 200×4）端到端改善 12–20%，fanoutpure 200×16 投递 p95 从 2.67s 降到 2.22s。
- **重载（200×16）的剩余积压与 presence 查询无关**：瓶颈是 gateway `PushConsumer`
  （Concurrency=1）串行写帧的 ~2 万帧/s 上限（63,680 帧需 ~3s 排空）与游标链路的归档前置，
  数值与第五轮一致；继续优化需提高推送消费并发或批量写帧。
- mqadmin `consumerProgress` 在 gRPC proxy 部署下查不了 `%RETRY%` 路由（CODE: 17），
  排空与否以送达率/可见率（全部 100%）为准。

产物：`test-artifacts/round6/`（各阶段 JSON、场景快照），
图表报告 `test-artifacts/20261221-161340-78906ca6/report.html`。
### 第七轮：网关并帧与异步扇出后的复跑（2026-12-22 上午）

`8a7adc3`（写路径并帧 `FRAME_TYPE_FRAME_BATCH` + 异步扇出 + `Manager.GetByUserIDs` 单次扫描 +
`ReplayStore` 32 分片锁）上线后重跑 `benchmark.py` 场景与 `fanout_bench`/`mixed_bench` 压测。
网关镜像重建后 testsdk 客户端协商到 `aim.batch`（网关日志 2,465 次 `ws frame batching negotiated`）；
每阶段独立进程，参数同第六轮（群 50/200 × 并发 4/16、每发送者 20 条、payload 64B），
服务端 `FocusFanoutThreshold=50` 未动，写扩散口径 `--focus-ratio 0.1`、游标口径 `--focus-ratio 1.0`。

**1) 场景压测（benchmark.py）**

| 场景 | 规模 | 请求数 | 成功/失败 | p50 / p95 | 对比第六轮 |
|------|------|-------:|----------|-----------|-----------|
| ws-message | 20 用户 × 50 条 | 500 | 500 / 0 | 31.9ms / 57.0ms | 23ms / 39ms（本次偏高） |
| presence | 50 用户 | 25 | 25 / 0 | 13.6ms / 28.9ms | 7.7ms / 13ms（本次偏高） |
| mixed | 100 用户 / 30s / 200 rps | 70,595 | 50,889 / 19,706 | 6.5ms / 11.8ms（2,233 QPS） | 2,324 QPS / p95 12.3ms；失败全为已知 `api_42900` 配额产物 |

**2) 写扩散与游标 A/B（与第六轮对比，含重复采样）**

| 阶段 | 第六轮 | 第七轮（首次） | 第七轮重复 r2/r3 |
|------|--------|----------------|------------------|
| fanoutpure 50×16 | 16,602 投递/s、p95 819ms | 16,603/s、p95 757ms | — |
| fanoutpure 200×16 | 22,132/s、p95 2.22s | 18,996/s、p95 3.15s | 20,723/s p95 2.57s；20,281/s p95 2.59s |
| 写扩散 200×4（fanoutbase） | 18,497/s、p95 906ms | 18,497/s、p95 818ms | — |
| 写扩散 200×16（fanoutbase） | 20,811/s、p95 2.77s | 17,847/s、p95 3.37s | — |
| 游标 200×4 | 16,116/s、p95 1.33s | 13,548/s、p95 1.50s | — |
| 游标 200×16 | 5,630/s、p95 12.3s | 4,552/s、p95 15.1s | 4,996/s p95 13.5s；4,087/s p95 16.5s |
| 游标 nopull 200×16 | 19,857 帧/s | 22,132 帧/s | — |
| 游标 50×16 | 可见率 99.9%、p95 3.47s | 可见率 96.91%（143 次 `api_42900`）、p95 7.27s | — |

结论：

- **与第六轮处于同一量级**：重载 200×16 在重复采样之间波动 ±25%（fanoutpure 18,996~20,723 投递/s、
  p95 2.57~3.15s；游标 4,087~4,996 帧/s、可见 p95 13.5~16.5s），单次差异不足以判定回退。
  首次重载值偏低与当时机器 load average 3~5 的噪声一致，重复两次后回到 ~20.5k/s、p95 2.58s。
- **并帧在本次负载下未产生实际合并**：抽查重载与游标阶段 6 条 trace，每条 `ws.write_frame`
  的 `ws.batch_size` 均为 1（单条广播事件内每个连接只拿到 1 帧，写队列没有可合并的多帧）。
  因此 `FRAME_TYPE_FRAME_BATCH` 对当前「一次消息广播 200 人」场景没有加速，结果与第六轮持平。
  要验证并帧收益需要在单连接同时积压多帧（连续多条消息/更高并发或更慢的出站）下测。
- **游标模式 50×16 可见率 96.91%**：143 次时间线拉取撞上 gateway 每用户 100 次/60s 限流
  （`api_42900`，发送与拉取共用配额），部分拉取在 settle 窗口内未完成。这是已知客户端拉取侧配额问题，
  不是消息丢失；其余阶段可见/送达率 100%，无发送/ACK 错误。
- **环境插曲**：跑测前 08:38 出现一次 RocketMQ 路由瞬时丢失（`TOPIC_NOT_FOUND: aim-message-transfer`），
  导致 `aim-logic-archive` / `aim-core-delivery` 等消费者启动失败后不再重试；重启 `aim-core`、`aim-logic`
  后消费者全部恢复（`rocketmq consumer started`），后续压测正常。排查消费者「不消费」时先查容器日志里的
  `TOPIC_NOT_FOUND` 并重启对应服务。

产物：`test-artifacts/round7/`（各阶段 JSON、重复采样 `*_r2/_r3.json`），
图表报告 `test-artifacts/20261222-103507-44b81924/report.html`。


### 第八轮：压测接收端多进程化修复（2026-12-22 中午）

第七轮 Tempo 复核发现端到端上限被压测客户端封顶：单进程 200 个 `WsClient` 线程共享 GIL，
gateway 用 1.36s 写完 64,000 帧（46.9k 帧/s），但客户端 `last_recv` 落后约 1.7s。
修复（dev-tool）：

- `testsdk.WsClient` 新增 `bench_on_frame(frame_type, payload, received_at)` 轻量接收路径：
  `capture=False` 时跳过 `ReceivedFrame`/dataclass、`_cond` 锁与帧留存，只解 payload 后回调；
  `capture=True` 默认行为不变。
- 新增 `testsdk/recvpool.py`（`ReceiverPool`）：接收端按成员拆到多个 worker 进程
  （Linux 用 fork，每进程约 50 连接，接收成员 ≥20 时至少 2 个进程），
  每个 worker 用 `bench_on_frame` 收帧并每 20ms 批量上报事件，父进程只保留发送者连接与聚合统计；
  `fanout_bench.py` / `mixed_bench.py` 新增 `--recv-workers`（0=自动）。
- 两个脚本输出与 JSON 增加 `recv_workers` 和 `measurement_note`，并打印提示：
  端到端吞吐含客户端接收解帧尾部，服务端推送上限看 Tempo `gateway.rocketmq.push.consume` span。

复跑结果（同第七轮参数；`--recv-workers` 自动）：

| 阶段 | 第七轮（单进程接收） | 第八轮（多进程接收） | 服务端 Tempo（第八轮） |
|------|---------------------|---------------------|----------------------|
| fanoutpure 200×16 | 18,996~20,723 投递/s、p95 2.57~3.15s | **45,820 / 43,724 投递/s、p95 1.26s / 1.35s** | 46,880 帧/s（1.365s 写完 64,000 帧，push p50 1.76ms/p95 5.20ms） |
| 写扩散 200×4 | 18,497/s、p95 818ms | **44,187/s、p95 338ms** | — |
| 写扩散 200×16（fanoutbase） | 17,847/s、p95 3.37s | **43,660/s、p95 1.35s** | 44,580 帧/s（1.436s，push p50 1.85ms/p95 5.10ms） |
| 写扩散 50×16 | 15,527/s、p95 845ms | 15,879/s、p95 893ms（2 worker） | — |
| 游标 200×4 | 13,548/s、p95 1.50s | **20,889/s、p95 1.06s** | — |
| 游标 200×16 | 4,552/s、可见 p95 15.1s | **20,032 / 19,329 帧/s、可见 p95 4.12s / 4.53s** | 20,443 帧/s（3.13s，push p50 2.19ms/p95 6.02ms） |
| 游标 nopull 200×16 | 22,132 帧/s | 22,422 帧/s | — |
| 游标 50×16 | 可见率 96.91%、p95 7.27s | 可见率 100%、p95 5.85s（80 次 `42900`） | — |

benchmark 场景：ws-message 20×50 = 26.8ms/45.9ms（350 QPS，0 错）；presence 25/25；
mixed 100 用户/30s/200rps = 2,328 QPS、p50/p95 6.4/11.7ms，19,754 个失败全部是已知 `api_42900` 配额。

结论：

- **客户端接收瓶颈已消除**：重载 200×16 端到端投递/帧吞吐从 ~20k 提升到 ~44–46k（写扩散）/
  ~20k（游标），与 Tempo 聚合的服务端 push 帧速（44.6k / 46.9k 写扩散、20.4k 游标）相差约 2%，
  端到端与服务端一致；游标 200×16 可见 p95 从 15.1s 降到 4.1s。
- 写扩散 200×16 服务端 push 仍快于 core `DeliveryConsumer`（Concurrency=1，约 247 msg/s），
  下一步瓶颈在 core 投递消费侧（已由 core TODO 跟踪）；游标链路服务端 20.4k 帧/s 仍是归档前置+
  推送消费能力的上限。
- 游标 50×16 可见率回到 100%（80 次拉取撞 `api_42900` 配额受限流退避吸收），低并发下仍受客户端拉取配额影响。

产物：`test-artifacts/round8/`（各阶段 JSON 与重复 `*_r2.json`、`run.log`），
图表报告 `test-artifacts/20261222-112318-7100bc0c/report.html`。

## 压测图表汇总（round_report.py）

`dev-tool/bench/round_report.py` —— 把多阶段压测结果汇总成**一张单文件图表报告**
（内联 SVG，无 CDN / 无 JS 图表库），用于跨阶段、跨模式的横向对比。

```bash
# 1) 压测时用 --output 导出每阶段 JSON（benchmark.py / fanout_bench.py / mixed_bench.py）
python dev-tool/bench/benchmark.py   mixed --users 100 --duration 30 --rps 200 --output results/scenario_mixed.json
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 --senders 16 --threshold 50 \
    --output results/mixed_200_16.json
python dev-tool/bench/fanout_bench.py --mode group --group-sizes 200 --senders 16 \
    --output results/fanoutpure_200_16.json

# 2) 汇总出图表报告
python dev-tool/bench/round_report.py --results-dir results --artifacts-root test-artifacts
```

产物：`test-artifacts/<run_id>/report.html`（图表 + 明细表）、`summary.md`（markdown 表）、
`trace.jsonl`（每阶段一条 bench 记录，便于二次分析）。

识别的文件名约定：

| 文件名 | 含义 |
|--------|------|
| `scenario_<name>.json` | `benchmark.py` 场景快照（register/login/friend_chain/presence/ws_message/mixed） |
| `mixed_<群规模>_<并发>.json` | 读写混合（游标模式）阶段 |
| `fanoutbase_<群规模>_<并发>.json` | 纯写扩散基线（`mixed_bench` 口径，服务端阈值临时调高） |
| `fanoutpure_<群规模>_<并发>.json` | 纯写扩散基线（`fanout_bench` 口径） |
| `fanout_<群规模>_<并发>.json` | 游标模式下的 `fanout_bench` 视角（正文送达率为 0 属预期） |

图表内容：场景延迟分位/吞吐/成功失败/错误类型环形图；A/B 的可见 p50、p95、推送帧吞吐、
**可见延迟劣化倍数**、拉取次数/成员·条；两种模式的时延直方图；按并发的群规模折线图；
游标模式正文送达率。

## 架构

```
dev-tool/e2e/aim_test.py
├── RESTClient     → gateway HTTP API（POST/GET + Bearer token）
├── WSClient       → gateway WebSocket（Protobuf 帧 encode/decode）
├── TokenManager   → 多 profile 的 access/refresh token 持久化
├── CLI (argparse) → 子命令模式
└── Interactive    → REPL 交互模式
```

依赖：
- `dev-tool/pb/ws_pb2.py`：由 `shared/proto/ws/ws.proto` 生成，不要手改；重新生成用
  `protoc -I . --python_out=/tmp/pbnew shared/proto/ws/ws.proto` 后拷到 `dev-tool/pb/`。
- `requests`, `websocket-client`, `protobuf`

## 约定

- 压测环境与本地开发是同一套 Compose 服务（`deploy/compose/base.yaml`），只多挂
  `deploy/config/bench/{auth,logic}.yaml`；两者容器名相同，不能同时运行。
- Gateway 容器需设置 `AIM_GATEWAY_NODE_ID` 环境变量（Snowflake 机器 ID），主开发环境为 `0`，压测环境也为 `0`（因两者不会同时运行于同一数据库）。
- Fixture 数据（`user.json`、`msg.txt`）由 `generate_fixtures.py` 生成，不要手动编辑；如需自定义数量用 `--count` 参数。

## 故障排查

### Windows 编码错误

`run-all` 使用 Unicode 字符（如 `✓`），Windows 终端默认 GBK 编码会报 `UnicodeEncodeError`。
所有 `python dev-tool/e2e/aim_test.py` 命令前加 `PYTHONIOENCODING=utf-8`：

```bash
PYTHONIOENCODING=utf-8 python dev-tool/e2e/aim_test.py run-all
```

### 注册后立即好友请求失败（`user not found`）

`run-all` 注册 Alice/Bob 后立即调 `add_friend` 可能返回 `[40400] user not found`。根因：

1. 注册 → auth 服务写入 auth 库 → RocketMQ `UserCreated` 事件
2. logic 服务消费 RocketMQ 事件 → 写入 logic 库用户信息表
3. `add_friend` 走 logic 查询用户 → 步骤 2 未完成则失败

延迟约 2-3 秒。`run-all` 已在注册完成后 `time.sleep(5)` 等待 RocketMQ 事件消费。
手动测试时需自行加延迟或重试。

### 接口 404（路由不存在）

如 `/api/friends/me` 返回 404 但 API 定义和 routes.go 中已存在路由，说明 Docker 容器运行的是旧镜像。
需重建并重启：

```bash
docker compose build --no-cache
docker compose up -d --force-recreate aim-auth aim-core aim-gateway aim-logic
```

判定 gateway HTTP 是否正常：`curl http://127.0.0.1:8888/api/auth/register` 返回 405（非连接拒绝）即 gateway HTTP 正常。


### 接口层测试编译失败（fake/querier 不满足接口）

当 `model.Querier` 新增方法后，使用 `fakeQuerier` 的测试文件需同步补充对应空实现。
例如新增 `ListFriends` → 在 `database_permission_checker_test.go` 加：

```go
func (f *fakeQuerier) ListFriends(ctx context.Context, userID int64) ([]model.Friendship, error) {
    return nil, nil
}
```

## 文档结构

- `references/setup.md`：环境与配置（aim_test + benchmark 通用）
- `references/commands.md`：aim_test 命令参考 + benchmark 命令参考

### 压测环境（复用 deploy 分层 Compose）

压测不再是独立的一套服务定义：在本地开发组合上叠加 `deploy/compose/bench.yaml`，
它只替换 `deploy/config/bench/{auth,logic}.yaml`（token TTL 30m、临时会话消息不限制）。
端口、服务名、容器名与本地开发一致，因此不能与本地开发栈同时启动。

```bash
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  -f deploy/compose/bench.yaml \
  up -d --build

python dev-tool/bench/benchmark.py register --users 100
python dev-tool/bench/benchmark.py ws-message --users 20 --messages-per-user 100

docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml -f deploy/compose/dev.yaml -f deploy/compose/bench.yaml \
  down -v
```

压测脚本默认连本地端口，无需额外环境变量：

```bash
export AIM_GATEWAY_HTTP=http://127.0.0.1:8888
export AIM_GATEWAY_WS=ws://127.0.0.1:8888/ws
```

### Fixture 生成

`dev-tool/fixtures/generate_fixtures.py` 生成压测所需的测试数据，输出到同目录：

```bash
python dev-tool/fixtures/generate_fixtures.py                # 默认 1000 条
python dev-tool/fixtures/generate_fixtures.py --count 5000   # 自定义数量
```

输出（被 `.gitignore` 忽略）：
- `dev-tool/fixtures/user.json`：批量注册用户数据（email, password, username）
- `dev-tool/fixtures/msg.txt`：随机消息字符串（每行一条，混合中文/英文/数字）

## 最近变更

## 最近变更
- 2026-12-24: `app/openapi/api` 接入 `testsdk`：新增 `testsdk/openapi.py`（`OpenAPIManagementClient` / `OpenAPIRuntimeClient` / 错误码常量 / Webhook 签名契约 / `WebhookReceiver`）、`testsdk.auth.OpenAPICredential`、`SDKConfig.openapi_url`（`AIM_OPENAPI_HTTP`，顺带修复 `e2e_suite.py`、`rl_smoke.py` 引用缺失字段的崩溃）、`OpenAPI`/`aim_oa_` 脱敏与 `TestContext.openapi_management/openapi_runtime/webhook_receiver`；新增 `dev-tool/e2e/openapi_e2e.py`（9 用例：管理面、凭证、鉴权负例、安装、运行面、Webhook 应用互发投递+验签、与 gateway WS 交叉、状态冲突与清理）与 `dev-tool/tests/test_openapi.py`（20 个 unittest，含与 Go `openapiwebhook` 对齐的签名向量）。113 个 unittest 通过。
- 2026-12-23: 修复 `frontend_e2e.mjs` 在 `--headed` 慢速执行下的两处假失败：`RawWsClient` 增加 Node 侧 20s 自动心跳（携带已 ACK 的最大 `last_seq`，`autoAck=false` 时暂停）避免 60s 无心跳被 gateway reaper 摘除；T12 群设置关闭改为先等待确认弹窗 `detached`，再操作群设置弹窗并等待其关闭，避免 Radix 双弹窗切换竞态。
- 2026-12-22: 新增聚合搜索压测与基准：`dev-tool/bench/search_bench.py`（自动造数/等索引、分 scope 阶段、热/混合/空查询、游标分页、引用-only 契约校验、每用户配额预限速、三件产物与 JSON 导出）与 `dev-tool/tests/test_search_bench.py`（8 个 unittest）；Go 微基准 `app/search/rpc/service/search_bench_test.go`、`unified_search_logic` 与真实 SQL 路径 `dao/search_bench_test.go`（`AIM_TEST_SEARCH_POSTGRES_DSN`）。

- 2026-12-22: 第八轮压测复跑（详见「第八轮」小节）：修复压测接收端单进程 GIL 瓶颈——`WsClient` 新增 `bench_on_frame` 轻量路径，新增 `testsdk/recvpool.py` 多进程 `ReceiverPool`，`fanout_bench`/`mixed_bench` 新增 `--recv-workers`（0=自动）并输出 `recv_workers`/`measurement_note`。重载 200×16 端到端从 ~20k 提升到 43,660~45,820 投递/s（写扩散）、约 20k 帧/s（游标），与 Tempo 服务端 push 帧速（44.6~46.9k、20.4k）相差约 2%；游标 200×16 可见 p95 15.1s→4.1s。新增 6 个 unittest（85 个通过）。
- 2026-12-21: 第六轮压测复跑（详见「第六轮」小节）：验证 `push.PartitionMembers` presence 批量化（e347005）后积压是否消除。中负载（群 200×4）端到端改善 12–20%、fanoutpure 200×16 投递 p95 2.67s→2.22s；重载（200×16）与第五轮持平，剩余积压来自 gateway PushConsumer 串行写帧与游标链路归档前置，与 presence 查询无关；全部阶段送达率/可见率 100%。
- 2026-12-21: 第五轮压测复跑（详见「第五轮」小节）：core 投递模式改为按**活跃关注设备数**判定后重跑 A/B。`mixed_bench.py` 新增 `--focus-ratio`（只让一部分成员上报 `FOCUS_CONVERSATION`）与 `--no-pull`（游标模式不拉时间线，用于诊断）。结论：大群「少数设备真在看」的场景不再退化（群 200/并发 16、关注 20 个设备：可见 p95 2808ms、21132 帧/s，与写扩散基线 2862ms/20811 帧/s 持平；旧规则下同一场景会被强制走游标，p95 11297ms、5994 帧/s）；全员关注的场景仍与第四轮一致地退化 3~4 倍。同时修正第四轮的结论偏差：游标帧到达的服务端耗时只比写扩散慢 0.3~0.9s（`--pull-workers 2` 时游标帧 p95 3060ms，与 Tempo 写帧时刻 2.9s 吻合），可见延迟的大头是压测客户端自身（200 个 WS 读线程 + 16 个拉取线程抢 GIL）与 gateway 每用户 100 次/60s 限流。
- 2026-12-21: `mixed_bench.py` 适配按活跃关注设备数选择投递模式：连接建立后每个成员上报 `FRAME_TYPE_FOCUS_CONVERSATION` 关注当前群聊并每 40s 续报，模式判定改为按已连接（已上报关注）设备数与 `--threshold`（对应服务端 `core.FocusFanoutThreshold`）比较，不再按群规模预判。`fanout_bench.py` 不上报关注，因此仍命中写扩散（活跃关注数 0）路径，无需改动。
- 2026-12-22: `testsdk/ws.py` 与 `e2e/aim_test.py` 支持并帧信封：建连请求声明子协议 `aim.batch`（`FRAME_BATCH_SUBPROTOCOL`），收到 `FRAME_TYPE_FRAME_BATCH` 时解包 `FrameBatch.frames`，内层帧按原顺序逐条走既有 `ReceivedFrame`/pending/ACK 逻辑，信封本身不计数、不推进 pending，并累计 `batch_count`；单条内层帧解码失败只跳过该帧。`ws_pb2.py` 已随 `ws.proto` 重新生成。
- 2026-12-22: `report.html` 新增"统计图"区块：新增 `dev-tool/testsdk/charts.py`，以**内联 SVG**（无 CDN/无 JS 图表库，保持单文件自包含）渲染压测与端到端统计图——各阶段延迟分位对比（p50/p90/p95/p99）、各阶段吞吐量、各阶段成功/失败分布、错误类型环形图、延迟直方图，以及端到端的接口耗时分布、状态码分布、接口平均耗时 Top、调用耗时时间线；`testsdk/report.py` 通过 `build_charts(payload)` 注入模板（`chart_svg` 过滤器）。压测脚本新增同口径桶计数：`testsdk.histogram_counts()`，`benchmark.py` 输出 `latency_histogram`，`fanout_bench.py` / `mixed_bench.py` 输出 `latency/visible/push/pull/fanout_histogram`。新增 `dev-tool/tests/test_charts.py`，77 个 unittest 通过。
- 2026-12-21: 第四轮完整压测复跑（详见「第四轮」小节）：`benchmark.py` 六场景 + `fanout_bench`/`mixed_bench` 群规模矩阵（群 10/50/100/200 × 并发 1/2/4/8/16，20 阶段每阶段独立进程）；A/B 通过临时切换 core `GroupFanoutThreshold`（50 ↔ 100000）实现，跑完已恢复 50。结论：读写混合在高并发下帧吞吐比纯写扩散低 20%–76%（群 200 并发 16 可见 p95 从 2.67s 恶化到 13.2s），可见率/送达率仍为 100%，`pull_per_member_msg` 0.034–0.224。
- 2026-12-22: `testsdk` 的 `report.html` 改用 Jinja2 渲染：新增模板 `dev-tool/testsdk/templates/report.html.j2`（内联 CSS/JS，保持单文件自包含），`testsdk/report.py` 通过 `Environment(FileSystemLoader)` + 自动转义 + `StrictUndefined` 渲染，JSON/curl 片段以自定义过滤器 `pretty_json` / `curl_block` 输出；`summary.md` 仍为纯 Python 拼接。`dev-tool/requirements.txt` 新增 `jinja2>=3.1`。69 个 unittest 通过。
- 2026-12-21: benchmark 补齐产物：新增 `testsdk.BenchmarkArtifacts`，`benchmark.py`/`fanout_bench.py`/`mixed_bench.py` 每次运行默认写入 `test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html}`（阶段指标 + 检查项 + 可筛选 HTML，仍保留 `--output` JSON 导出和 `--artifacts-root`）；HttpClient 响应中的敏感字段（token/password/cookie 等）自动登记到 Redactor，避免断言证据泄漏 Bot Token 等响应密钥。
- 2026-12-21: 基于 `testsdk` 重建 e2e / 验收 / benchmark：新增 `e2e_suite.py`（auth、用户好友、标签、群管理、WS 收发/ACK/已读、时间线、搜索、附件上传下载、个人 Bot 与 Bot OpenAPI 全链路，8/8 用例通过）；重写 `rl_smoke.py`（独立用户池 T1-T5，6/6 通过）与 `benchmark.py`/`fanout_bench.py`/`mixed_bench.py`（统一使用 `testsdk` 轻量客户端与 `testsdk.bench` 指标，写扩散/游标拉取压测冒烟通过）。扩展 SDK：`Account`/`AccountStore`/auth helpers、`SdkApiError`、`testsdk.bench`（Metrics/RateLimiter/LoadGenerator/ReportPrinter/TokenBucket/UserSendPacer）、HTTP/WS `capture=False` 轻量模式、WS 心跳/重连/`last_pending_seq`；修复超过 50 条 checks/records 被 Redactor 截断导致报告崩溃的问题。69 个 unittest 通过，分支覆盖率 92%。

- 2026-12-21: `ws_pb2.py` 重新生成以支持 `FRAME_TYPE_FOCUS_CONVERSATION`/`FocusConversationPayload`；`WsClient.send_focus_conversation(conversation_id)`（`testsdk/ws.py`）与 e2e `WSClient.send_focus_conversation`（`e2e/aim_test.py`）新增，`PAYLOAD_CLASSES`/`FRAME_TYPES`/解码表同步；`tests/test_ws.py` 帧序列单测覆盖新方法。
- 2026-12-21: 测试 SDK 完善 WS 帧间链路关联（`ref_trace_id` / `origin_trace_id`）：`ref_trace_id` 帧的 `traceparent` 对齐目标 trace、收发帧摘要保留 trace 元数据；新增 `TempoClient`（`get_trace` / `wait_for_trace` / OTLP span 属性解析）与 `TestContext.tempo()`；新增 `dev-tool/e2e/ws_trace_smoke.py` 端到端验证发送→推送→ACK/已读→Tempo 链路。56 个 unittest 通过（分支覆盖率 91%），e2e 4/4 用例通过。
- 2026-12-21: 测试 SDK 接入现有 OTel/Tempo trace 体系：W3C `traceparent`/`tracestate` 注入 HTTP、WS 握手与 WS 请求帧（`WsFrame.traceparent/tracestate`），从响应头/WS 响应帧回读实际 `trace_id`，用例级 trace ID 落盘到报告，并提供 `TestContext.tempo_trace_url()`（`AIM_TEMPO_URL`）。48 个 unittest 自测通过。
- 2026-12-21: 新增基础测试 SDK `dev-tool/testsdk/`（`TestRun` / `TestContext` / `HttpClient` / `WsClient` / `Checks` / `StateTracker` / `Redactor`），统一产出 `test-artifacts/<run_id>/trace.jsonl`、`summary.md`、`report.html`（支持按状态码/接口/耗时筛选、失败根因与可复现 curl、Mermaid 时序图），落盘前自动脱敏 Token/Cookie/手机号/密码；配套 40 个 unittest 自测（分支覆盖率 91%）。详见 `references/testsdk.md`。
- 2026-12-20: 时间线窗口新增归档高水位（`prefix:conv:latest`，单调推进），系统消息并入 `ArchiveConsumer`/`DeliveryConsumer` 同一路径，窗口命中不再固定 `HasMore=true`；高水位缺失或落后时回退数据库。详见 `skills/aim-logic-domain/references/detail.md` §时间线 seq 与游标拉取。
- 2026-12-19: 新增 `dev-tool/bench/mixed_bench.py` 读写混合压测脚本：模拟大群客户端「收到时间线游标 → 按游标拉时间线」，用统一的「消息可见」口径与纯写扩散 A/B 对照（`--threshold` 需与服务端 `core.GroupFanoutThreshold` 一致）；`ws_pb2.py` 重新生成以支持 `FRAME_TYPE_PUSH_TIMELINE_CURSOR`/`PushTimelineCursorPayload`，`aim_test.py` 新增 `RESTClient.get_timeline()`。实测结论见下方「读写混合压测」小节。
- 2026-12-21: 新增 `dev-tool/bench/round_report.py` 压测图表汇总：把多阶段压测导出的 JSON 汇总成单文件图表报告（内联 SVG，无 CDN / 无 JS 图表库），产出 `test-artifacts/<run_id>/{report.html,summary.md,trace.jsonl}`；支持场景快照与四组矩阵（读写混合 / 纯写扩散基线 ×2 / 游标模式 fanout 视角）的 A/B 对比图、延迟分位、吞吐、劣化倍数、时延直方图。
- 2026-12-19: 复测「时间线正文缓存预热」后的读写混合性能（第三轮）：A/B（每阶段独立进程）显示端到端延迟无改进，但 `aim_logic` 库的 `tup_returned`/`tup_fetched` 下降 72%/85%；同时记录整轮矩阵压测会撞 gateway 用户限流（100 次/60s）与 auth `AccessTTL: 5m` 的方法学坑，以及窗口命中固定 `HasMore=true` 导致每次拉取多一次回源请求的问题。详见「第三轮」小节。
- 2026-11-06: 新增 `dev-tool/bench/fanout_bench.py` 写扩散压测脚本：阶梯扫描群规模/并发发送者，按投递 P95、送达率、发送错误率判定性能拐点，支持 `group`/`concurrency`/`matrix` 三种模式与 JSON 报告导出。
- 2026-11-05: 目录重组：`e2e/`（`aim_test.py`、`rl_smoke.py`）、`bench/`（`benchmark.py`、PowerShell 包装）、`fixtures/`（`generate_fixtures.py`）、`pb/`（唯一一份 protobuf stub，由 `shared/proto/ws/ws.proto` 生成）。删除 `dev-tool/docker-compose.yaml`、`dev-tool/etc/`、`dev-tool/deploy/prometheus.yml` 与两份过期报告：压测环境改为叠加 `deploy/compose/bench.yaml`，端口不再 +10000 偏移。`ws_pb2.py` 重新生成后 `ReadReceiptPayload` 字段名恢复为 `last_read_message_id`。
- 2026-06-03: 压测环境基础设施从 Nacos 切到 etcd。`dev-tool/docker-compose.yaml` 的 `bench-nacos` 服务改为 `bench-etcd`（`quay.io/coreos/etcd:v3.5.21`，端口 +10000 偏移到 12379/12380）；`dev-tool/etc/*.yaml` 的 `Nacos:` 块改为 `Etcd:` 块。

- 2026-05-30: `WSClient` 自动跟踪已连续处理的白名单 pending 推送 `seq`，自动心跳携带 `HeartbeatPayload.last_seq` 以触发服务端 L1 pending 补发；`ws-heartbeat` 新增 `--last-seq` 覆盖参数，交互模式支持 `ws-heartbeat N`。
- 2026-05-28: 压测配置统一 GatewayRpc 监听 `9091`（宿主机 `19091`），修复 `dev-tool/etc/core.yaml` 中重复 `Consumers` 与误缩进的 `Presence.TTLSeconds`；压测 Compose 迁移/RocketMQ topic 初始化改用 `deploy/scripts/`，避免遗漏新 migration 或 topic。
- 2026-05-28: 压测 compose 的 `bench-tempo` 镜像固定为 `grafana/tempo:2.8.1`，避免 `latest` 拉到 Tempo v3 RC 后无法解析仓库共用的 `deploy/tempo/tempo.yaml`；压测 `etc/logic.yaml`/`etc/core.yaml` 已启用 `aim-conversation-events` 群管理系统消息链路。
- 2026-05-24: 重新生成 `ws_pb2.py`/`gateway_pb2.py`，同步 `PUSH_READ_RECEIPT`、`PushReadReceiptPayload`、`PushMessagePayload.sender_info/is_system/mentions`、`GatewayService.PushReadReceipt` 等协议字段；`aim_test.py` 的帧名称表和解码表新增 `PUSH_READ_RECEIPT`，`ws-send` 支持 `--mentions`，会话创建未传 `name` 时自动生成默认名；`benchmark.py` 修复并发建会话索引竞争，并将非 ACCEPTED 的 `SERVER_ACK` 直接计入错误；压测 compose 的 tracing 后端已改为 Grafana Tempo，HTTP API 暴露在 `13200`；压测 `logic.yaml` 将 `TemporaryConversationMessageLimit` 改为 `-1`，避免 `0` 被服务上下文归一化为默认 10。
- 2026-05-23: 交互模式改用 `prompt_toolkit.patch_stdout` 包裹输入循环，后台 WS 推送/接收打印会显示在 prompt 上方并保留当前输入；新增 `presence-friends` REST 命令、`ws-read-receipt`/`ws-ack` WS 命令；`run-all` 覆盖好友在线状态接口；`benchmark.py` 新增 `presence` 场景，`mixed` REST 负载补充 presence 查询。
- 2026-05-22: 新增 `group-create` CLI 命令和交互命令，调用 `POST /api/conversations/group` 专用创建群聊端点。`RESTClient` 新增 `create_group()` 方法（支持 `name`/`avatar` 可选参数）。详见 `references/commands.md`。
- 2026-05-22: 新增群管理 REST 命令：`conv-members`（获取成员详情）、`conv-add-members`（添加成员）、`conv-remove-member`（移除成员）、`conv-leave`（退出群聊）、`conv-dismiss`（解散群聊）、`conv-update`（更新群信息）；`conv-create` 新增 `--name` 参数；`RESTClient` 新增 `_delete`/`_put` HTTP 方法和 6 个群管理方法；重新生成 `ws_pb2.py`/`gateway_pb2.py`（新增 `is_system` 字段）。
- 2026-05-22: `WSClient` 新增 `rest_client` 参数和 `_try_refresh_token()` 方法：`reconnect()` 重连前自动检测 Token 过期并通过 REST API 刷新。benchmark 数据流扩展：`user_creds`/`conv_pairs` 元组增加 `refresh_token`/`expires_at`/`device_id`，`WsMessageScenario` 和 `MixedScenario` 为每个 `WSClient` 注入对应的 `RESTClient`。压测配置 `dev-tool/etc/auth.yaml` 的 `AccessTTL` 从 `5m` 增大到 `30m`。详见 `aim-ws-token-management` skill。
- 2026-05-22: `WSClient` 新增自动心跳（默认 30s 间隔）、自动重连（默认最多 3 次，指数退避 1/2/4s）、`ensure_connected()` 主动重连方法。`disconnect()` 标记 `_intentional_close` 以区分主动/被动断线；`_on_close` 被动断线时自动触发重连。压测 `ws-message` 的 `send_one` 捕获 `RuntimeError("Not connected")` 后尝试重连重试（最多 3 次），重连仍失败记录 `ws_disconnected` 错误（替代原来笼统的 `RuntimeError`）。`mixed` 场景同步增加断线重连逻辑。
- 2026-05-22: `ws-message` 延迟语义改为端到端（A 发送 → 服务器 → B 收到 PUSH_MESSAGE）。发送方和接收方均建立 WS 连接，通过 `client_msg_id` 关联发送与接收，30s 超时未收到则记录 `recv_timeout` 错误。步骤从 4 步扩展为 5 步（Step 3: 接收方连接，Step 4: 发送方连接，Step 5: 发送消息+等待回执）。`WSClient.send_message()` 现在返回 `client_msg_id`。`LoadGenerator._worker_loop` 支持 `_SKIP_METRICS` 哨兵值，允许 task_fn 自行管理指标记录。
- 2026-05-22: 新增独立压测 Docker Compose 环境（`dev-tool/docker-compose.yaml`，端口 +10000 偏移）、压测专属配置（`dev-tool/etc/`）、Fixture 生成器（`dev-tool/fixtures/generate_fixtures.py`）。主 `docker-compose.yaml` 为 gateway 添加 `AIM_GATEWAY_NODE_ID: 0` 环境变量。
- 2026-05-22: `--quiet` 彻底静默。现在会同时（1）设 `aim_test.VERBOSE=False` 拑制 WSClient 调试输出；（2）将 `websocket`/`urllib3`/`requests` logger 降为 CRITICAL；（3）为 setup-阶段 LoadGenerator 传 `verbose=False` 以去掉注册/创建会话阶段的进度条与中间汇总。CLI 所有场景（含 register/login/friend-chain）都支持 `--quiet`。
