# Dev Tool 命令参考

## 端到端测试 / 限流验收（基于 testsdk）

```bash
# 全量端到端（REST + WS + Bot + 附件），产出 test-artifacts/<run_id>/
dev-tool/.venv/bin/python dev-tool/e2e/e2e_suite.py

# 限流验收（T1-T5，自建独立用户池；可选 t1/t2/t3/t4/t5/all）
dev-tool/.venv/bin/python dev-tool/e2e/rl_smoke.py all

# WS trace + Tempo 链路冒烟
dev-tool/.venv/bin/python dev-tool/e2e/ws_trace_smoke.py
```

## CLI 模式（aim_test.py 调试/交互，legacy）

```bash
cd dev-tool
# Windows: 必须加 PYTHONIOENCODING=utf-8 避免 Unicode 编码错误
PYTHONIOENCODING=utf-8 python dev-tool/e2e/aim_test.py <command> [--args]
```

### 认证

| 命令 | 参数 | 鉴权 | 对应 API |
|------|------|------|----------|
| `register` | `--email` `--password` `--username` [`--avatar`] | 无 | `POST /api/auth/register` |
| `login` | `--email` `--password` [`--profile`] | 无 | `POST /api/auth/login` |
| `refresh` | [`--profile`] | 无 | `POST /api/auth/refresh` |
| `logout` | [`--profile`] | Bearer | `POST /api/auth/logout` |

### 用户

| 命令 | 参数 | 鉴权 | 对应 API |
|------|------|------|----------|
| `search` | `--name` | 无 | `GET /api/users/by-name/:name` |
| `get-user` | `--id` | Bearer | `GET /api/users/by-id/:id` |

### 好友

| 命令 | 参数 | 鉴权 | 对应 API |
|------|------|------|----------|
| `friend-add` | `--id` | Bearer | `POST /api/users/friends/:id` |
| `friend-applications` | — | Bearer | `GET /api/friends/applications` |
| `friend-accept` | `--id` | Bearer | `POST /api/friends/accept/:id` |
| `friend-reject` | `--id` | Bearer | `POST /api/friends/reject/:id` |
| `friend-list` | — | Bearer | `GET /api/friends/me` |
| `presence-friends` | — | Bearer | `GET /api/presence/friends` |

### 会话

| 命令 | 参数 | 鉴权 | 对应 API |
|------|------|------|----------|
| `conv-create` | `--member-id` 或 `--member-ids` [`--name`] | Bearer | `POST /api/conversations` |
| `group-create` | `--member-id` 或 `--member-ids` `--name` [`--avatar`] | Bearer | `POST /api/conversations/group` |
| `conv-members` | `--conversation-id` | Bearer | `GET /api/conversations/:id/members` |
| `conv-add-members` | `--conversation-id` `--member-ids` | Bearer | `POST /api/conversations/:id/members` |
| `conv-remove-member` | `--conversation-id` `--user-id` | Bearer | `DELETE /api/conversations/:id/members/:uid` |
| `conv-leave` | `--conversation-id` | Bearer | `POST /api/conversations/:id/leave` |
| `conv-dismiss` | `--conversation-id` | Bearer | `DELETE /api/conversations/:id` |
| `conv-update` | `--conversation-id` [`--name`] [`--avatar`] | Bearer | `PUT /api/conversations/:id` |
| `history` | `--conversation-id` [`--limit`] [`--cursor-created-at`] [`--cursor-id`] | Bearer | `GET /api/conversations/history/:id` |

注：`direct` 会话（单个成员）不需要客户端上传 `name` 参数；`group` 会话必须上传 `name`。`conv-create` 在 `--member-ids` 指定多个成员时等价创建群聊，需同时传 `--name`；推荐直接使用 `group-create --name <name>`。

### WebSocket

| 命令 | 参数 | 鉴权 | 帧类型 |
|------|------|------|--------|
| `ws-connect` | [`--profile`] | Bearer (header) | — |
| `ws-send` | `--conversation-id` `--content` [`--message-type`] [`--mentions`] [`--profile`] | Bearer | `SEND_MESSAGE` |
| `ws-heartbeat` | [`--profile`] [`--last-seq`] | Bearer | `HEARTBEAT` |
| `ws-typing` | `--conversation-id` [`--profile`] | Bearer | `TYPING` |
| `ws-read-receipt` | `--conversation-id` `--last-msg-id` [`--profile`] | Bearer | `READ_RECEIPT` |
| `ws-ack` | `--ack-seq` [`--profile`] | Bearer | `ACK` |


`ws-heartbeat` 默认使用 `WSClient` 跟踪到的“已连续处理的最大白名单 pending 推送 seq”作为 `HeartbeatPayload.last_seq`，用于触发服务端当前连接 L1 pending 补发；CLI 可用 `--last-seq N` 覆盖，交互模式可用 `ws-heartbeat N` 覆盖。

### 元命令

| 命令 | 说明 |
|------|------|
| `interactive` | 进入 REPL 交互模式 |
| `run-all` | 运行全流程集成测试（注册→登录→好友→会话→WS→注销） |

### 用户侧 Bot 管理

| 命令 | 参数 | 鉴权 | 对应 API |
|------|------|------|----------|
| `user-bot-create` | `--nickname` [`--email`] [`--avatar`] | Bearer | `POST /api/user/bots` |
| `user-bot-list` | — | Bearer | `GET /api/user/bots` |
| `user-bot-get` | `--bot-id` | Bearer | `GET /api/user/bots/:id` |
| `user-bot-update` | `--bot-id` `--nickname` [`--avatar`] | Bearer | `PUT /api/user/bots/:id` |
| `user-bot-enable` | `--bot-id` | Bearer | `POST /api/user/bots/:id/enable` |
| `user-bot-disable` | `--bot-id` | Bearer | `POST /api/user/bots/:id/disable` |
| `user-bot-delete` | `--bot-id` | Bearer | `DELETE /api/user/bots/:id` (软删除) |
| `user-bot-token-create` | `--bot-id` [`--name`] [`--expires-at`] [`--actions`] | Bearer | `POST /api/user/bots/:id/tokens` |
| `user-bot-token-list` | `--bot-id` | Bearer | `GET /api/user/bots/:id/tokens` |
| `user-bot-token-update` | `--bot-id` `--token-id` `--actions` [`--name`] [`--expires-at`] | Bearer | `PUT /api/user/bots/:id/tokens/:token_id` |
| `user-bot-token-rotate` | `--bot-id` `--token-id` | Bearer | `POST /api/user/bots/:id/tokens/:token_id/rotate` |
| `user-bot-token-revoke` | `--bot-id` `--token-id` | Bearer | `DELETE /api/user/bots/:id/tokens/:token_id` |
| `user-bot-add-conv` | `--bot-id` `--conversation-id` | Bearer | `POST /api/user/bots/:id/conversations/:conversation_id` |
| `user-bot-direct-conv` | `--bot-id` | Bearer | `POST /api/user/bots/:id/direct-conversation` |
| `bot-actions` | — | Bearer | `GET /api/user/bot-actions` |
| `bot-events` | — | Bearer | `GET /api/user/bot-events` |

注：`--actions` 接受逗号分隔的 action 名称（如 `bot.message.send,bot.conversation.list`），默认 `bot.message.send`。Token 创建/轮换返回的 `plaintext_token` 只在响应中出现一次。软删除 Bot 会禁用 Bot 并撤销所有 Token，不物理删除历史消息。

### --profile 参数

支持多用户并行测试。不同 profile 的 token 独立持久化。

```bash
# Alice
python dev-tool/e2e/aim_test.py login --email alice@t.com --password 12345678 --profile alice
python dev-tool/e2e/aim_test.py ws-connect --profile alice

# Bob（另一个终端）
python dev-tool/e2e/aim_test.py login --email bob@t.com --password 12345678 --profile bob
python dev-tool/e2e/aim_test.py ws-connect --profile bob
```

---

## 交互模式

```bash
python dev-tool/e2e/aim_test.py interactive
```

交互提示符格式：`aim [<profile>] [#<user_id>] <ws_state>>`

| 符号 | 含义 |
|------|------|
| `⚡` | WebSocket 已连接 |
| `·` | WebSocket 未连接 |
| `#?` | 未登录 |

### 交互命令

```
┌─ Auth ───────────────────────────────────────────┐
│  register <email> <password> <username>           │
│  login <email> <password> [--profile NAME]        │
│  refresh | logout                                 │
├─ Users & Friends ────────────────────────────────┤
│  search <name>          user <id>                 │
│  friend-add <id>        friend-apps               │
│  friend-accept <id>     friend-reject <id>        │
│  friend-list          presence-friends             │
├─ Conversations ──────────────────────────────────┤
│  conv-create <member_id> [name]  (or comma-sep)    │
│  group-create <member_id> [name] (or comma-sep)    │
│  conv-members <conv_id>                            │
│  conv-add-members <conv_id> <uid,uid,...>          │
│  conv-remove-member <conv_id> <uid>                │
│  conv-leave <conv_id>                              │
│  conv-dismiss <conv_id>                            │
│  conv-update <conv_id> [--name N] [--avatar A]     │
│  history <conversation_id> [limit]                │
├─ WebSocket ───────────────────────────────────────┤
│  ws-connect [--profile NAME]                      │
│  ws-send <conv_id> <text> [--profile NAME]        │
│  ws-heartbeat [last_seq] [--profile NAME]         │
│  ws-typing <id> [--profile NAME]                  │
│  ws-read-receipt <conv_id> <last_msg_id>          │
│  ws-ack <ack_seq> [--profile NAME]                │
│  ws-recv (wait for incoming frames)               │
├─ Profiles ────────────────────────────────────────┤
│  switch <profile>   change active profile          │
│  status             show all profiles              │
├─ Meta ────────────────────────────────────────────┤
│  help | quit | exit | status                      │
└───────────────────────────────────────────────────┘
```

### 群聊示例（交互模式）

```bash
aim [default] [#1] ·> conv-create 2,3,4 MyGroup
✓ Conversation #5 created (group)
  Members: [2, 3, 4]
  Name: MyGroup
aim [default] [#1] ·> conv-members 5
✓ 4 member(s) in conversation #5
aim [default] [#1] ·> conv-add-members 5 6,7
✓ Added 2 member(s)
aim [default] [#1] ·> conv-update 5 --name "New Name"
✓ Updated conversation #5
aim [default] [#1] ·> conv-remove-member 5 7
✓ Removed user #7
```

### Bot 管理（交互模式）

```bash
# 创建 Bot
aim [default] [#1] ·> bot-create my-bot bot@example.com
✓ Bot created: #9000000001 (my-bot)

# 查看 Bot 列表
aim [default] [#1] ·> bot-list
✓ 2 bot(s):
  #9000000001: my-bot [1]

# 查看 Bot 详情
aim [default] [#1] ·> bot-get 9000000001
{ "bot_user_id": 9000000001, ... }

# 更新 Bot 昵称
aim [default] [#1] ·> bot-update 9000000001 new-name
✓ Bot updated: new-name

# 启用/禁用
aim [default] [#1] ·> bot-enable 9000000001
aim [default] [#1] ·> bot-disable 9000000001

# 删除（软删除）
aim [default] [#1] ·> bot-delete 9000000001
✓ Deleted: true

# 创建 Token（默认 bot.message.send）
aim [default] [#1] ·> bot-token-create 9000000001
✓ Token created: token_id=...
⚠  Token: aim_bot_... (shown once)

# 创建 Token 带自定义 action
aim [default] [#1] ·> bot-token-create 9000000001 bot.message.send,bot.conversation.list

# 列出 Token
aim [default] [#1] ·> bot-token-list 9000000001

# 轮换 Token
aim [default] [#1] ·> bot-token-rotate 9000000001 <token_id>
✓ Token rotated: ...
⚠  New token: aim_bot_... (shown once)

# 撤销 Token
aim [default] [#1] ·> bot-token-revoke 9000000001 <token_id>
✓ Revoked: true

# 加入群聊
aim [default] [#1] ·> bot-add-conv 9000000001 5
✓ Bot #9000000001 added to conversation #5

# 创建 user-bot direct 会话
aim [default] [#1] ·> bot-direct-conv 9000000001
✓ Direct conversation: #6

# 查看可用 action
aim [default] [#1] ·> bot-actions

# 查看可用 webhook event
aim [default] [#1] ·> bot-events
```

### Profile 切换

```bash
aim [default] [#1] ·> switch bob
✓ Switched to profile 'bob'
aim [bob] [#2] ·> login bob@t.com 12345678
```

---

## run-all 集成测试流程

```
1.  Register & Login (alice + bob)
2.  Search users
3.  Friend request (Alice → Bob)
4.  Accept friend (Bob → Alice)
4.5 Friend lists (verify both sides)
4.6 Friend presence endpoint
5.  Create conversation
6.  Get history (empty)
7.  WebSocket connect (both)
8.  Alice sends → Bob receives (push verify)
9.  Get history (after send)
10. Refresh token
11. Disconnect WS
12. Logout (both)
```

---

## WebSocket 帧类型速查

### 客户端 → 网关

| 帧类型 | 枚举值 | Payload |
|--------|--------|---------|
| `SEND_MESSAGE` | 1 | `SendMessagePayload` (conversation_id, message_type, content, client_msg_id) |
| `HEARTBEAT` | 2 | `HeartbeatPayload` (last_seq) |
| `TYPING` | 3 | `TypingPayload` (conversation_id) |
| `READ_RECEIPT` | 4 | `ReadReceiptPayload` (conversation_id, last_msg_id) |
| `ACK` | 5 | `ClientAckPayload` (ack_seq) |

### 网关 → 客户端

| 帧类型 | 枚举值 | Payload |
|--------|--------|---------|
| `PUSH_MESSAGE` | 101 | `PushMessagePayload` |
| `PUSH_PRESENCE` | 102 | `PushPresencePayload` |
| `PUSH_NOTIFICATION` | 103 | `PushNotificationPayload` |
| `PUSH_TYPING` | 104 | `PushTypingPayload` |
| `RECONNECT` | 105 | `ReconnectPayload` (drain 窗口) |
| `SERVER_ACK` | 106 | `ServerAckPayload` |
| `TOKEN_EXPIRED` | 107 | `TokenExpiredPayload` |
| `PUSH_FRIEND_APPLICATION` | 108 | `PushFriendApplicationPayload` |
| `PUSH_READ_RECEIPT` | 109 | `PushReadReceiptPayload` (conversation_id, user_id, last_read_message_id, updated_at) |

---

## 新增命令检查清单

当 gateway 新增 REST 端点时，dev tool 需同步更新：

- [ ] `RESTClient` 添加对应方法
- [ ] 添加 `cmd_*` CLI handler 函数
- [ ] `argparse` 添加子命令解析器
- [ ] `commands` dict 添加映射
- [ ] `_print_help()` 更新帮助文本
- [ ] 交互模式添加 `elif cmd == "..."` 分支
- [ ] `run-all` 流程中加入验证步骤（如适用）
- [ ] 模块 docstring 添加使用示例
- [ ] 更新本文档的对应表格

---

## Benchmark 压测命令

```bash
cd dev-tool
python dev-tool/bench/benchmark.py <scenario> [--args]
```

### 压测场景

| 命令 | 参数 | 说明 |
|------|------|------|
| `register` | `--users` [`--rps`] [`--ramp-up`] [`--quiet`] [`--output`] | 批量注册用户 |
| `login` | `--users` [`--rps`] [`--ramp-up`] [`--quiet`] [`--output`] | 批量登录 |
| `friend-chain` | `--users` [`--rps`] [`--ramp-up`] [`--quiet`] [`--output`] | 好友链全流程 |
| `ws-message` | `--users` `--messages-per-user` [`--rps`] [`--duration`] [`--ramp-up`] [`--quiet`] [`--output`] | WS 消息并发 |
| `presence` | `--users` [`--rps`] [`--ramp-up`] [`--quiet`] [`--output`] | 好友在线状态查询压测 |
| `mixed` | `--users` `--duration` [`--rps`] [`--ramp-up`] [`--ws-ratio`] [`--quiet`] [`--output`] | 混合负载 |

### 通用参数

| 参数 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `--users` | int | 100 | 并发用户数 |
| `--rps` | float | 0 | 目标 RPS（0 = 不限） |
| `--duration` | float | 0 | 持续时间秒（0 = 跑完即止） |
| `--ramp-up` | float | 0 | 渐进加压秒数 |
| `--output` | str | — | JSON 报告输出路径（额外导出；产物默认同时写入 `test-artifacts/<run_id>/`） |
| `--artifacts-root` | str | `test-artifacts`（`AIM_TEST_ARTIFACTS`） | 压测产物根目录 |
| `--quiet` | flag | — | 静默模式：拑制 WSClient 逓帧调试输出、setup-阶段 LoadGenerator 进度条/小计、websocket-client/urllib3 logger，只保留场景标题、步骤指示与最终报告。适用于所有场景。 |

### 场景特有参数

| 场景 | 参数 | 类型 | 默认值 | 说明 |
|------|------|------|--------|------|
| `ws-message` | `--messages-per-user` | int | 100 | 每用户消息数 |
| `mixed` | `--ws-ratio` | float | 0.7 | WS 请求占比 |
| `mixed` | `--duration` | float | 30 | 持续时间（秒） |

### 示例

```bash
# 快速容量验证
python dev-tool/bench/benchmark.py register --users 10

# 渐进加压：500 用户、50 RPS、10s ramp-up
python dev-tool/bench/benchmark.py register --users 500 --rps 50 --ramp-up 10

# 好友在线状态查询压测
python dev-tool/bench/benchmark.py presence --users 50 --rps 100

# WS 消息压测 + 静默
python dev-tool/bench/benchmark.py ws-message --users 50 --messages-per-user 500 --quiet

# 混合持续负载 + JSON 报告
python dev-tool/bench/benchmark.py mixed --users 100 --duration 60 --rps 200 --output report.json

# 全力压测（不限速）
python dev-tool/bench/benchmark.py ws-message --users 100 --messages-per-user 1000 --quiet
```

### 输出示例

```
  Scenario: Register -- 100 users, RPS=50.0

[==============================]  100%  req=100  qps=50.0  p50=105ms  p95=108ms

------------------------------------------------------------
  Benchmark Results
------------------------------------------------------------
  Duration:        2.0s
  Total Requests:  100
  Success:         100
  Errors:          0 (0.0%)
  Avg QPS:         50.0
  -- Latency (ms) --
  Min:  102.0ms   Avg:  105.5ms   Max:  110.0ms
  P50:  105.0ms   P90:  108.0ms   P95:  108.0ms   P99:  110.0ms
  -- Latency Histogram --
     < 1ms                        (0)
     1-5ms                        (0)
    5-10ms                        (0)
   10-25ms                        (0)
   25-50ms                        (0)
  50-100ms                        (0)
  100-250ms  ####################  (100)
  ...
------------------------------------------------------------
```

### 指标含义

| 指标 | 含义 |
|------|------|
| `Duration` | 压测实际耗时 |
| `Total Requests` | 总请求数（含失败） |
| `Avg QPS` | 平均每秒请求数 |
| `P50` | 50% 请求延迟低于此值（中位数） |
| `P95` | 95% 请求延迟低于此值 |
| `P99` | 99% 请求延迟低于此值（长尾） |
| `Error Types` | 错误细分：`api_40400`、`server_ack_40300`、`recv_timeout`、`ConnectionError` 等 |

## 聚合搜索压测命令（search_bench.py）

```bash
python dev-tool/bench/search_bench.py [--args]
```

| 参数 | 说明 | 默认 |
|------|------|------|
| `--users` | 造数/压测用户数 | 20 |
| `--stages` | 逗号分隔：`all` + 五个公共 scope | `all,users,friends,conversations,messages,friend_applications` |
| `--workers` | 并发 worker 数 | `min(users, 32)` |
| `--duration` / `--requests` | 每阶段时长 / 请求数（二选一） | 10s |
| `--rps` / `--ramp-up` | 目标 QPS / 爬坡秒数 | 0（不限速） |
| `--limit` | 每页条数 | 20 |
| `--query-mode` | `hot` / `mixed` / `miss` | `mixed` |
| `--paginate` / `--paginate-ratio` | 游标翻页与比例 | 关闭 / 0.3 |
| `--conversation-ratio` | all/messages 阶段带 `conversation_id` 比例 | 0.5 |
| `--pairs` / `--messages` | 造数好友对数 / 消息数 | 3 / 20 |
| `--user-quota` | 每用户 60s 预限速配额（0=关闭） | 90 |
| `--ready-timeout` / `--ignore-ready` | 等索引超时 / 未就绪仍继续 | 20s / 关闭 |
| `--max-error` | 阶段允许最大错误率 | 0.01 |
| `--output` / `--artifacts-root` | JSON 报告 / 产物根目录 | — / `test-artifacts` |

指标除常规 QPS/延迟分位/错误类型外，还包含 `hits_total`、`hit_rate`、`avg_hits_per_request`、
`paginated_requests`、`has_more_responses`、`contract_violations`；检查项覆盖
`has_samples`、`error_rate`、`reference_only_contract`。

## 写扩散压测命令（fanout_bench.py）

```bash
cd dev-tool
python dev-tool/bench/fanout_bench.py [--args]
```

定位「纯写扩散」推送下，群规模 / 并发量到达什么量级时性能明显下降。

### 参数

| 参数 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `--mode` | str | `group` | `group`（扫群规模）/ `concurrency`（扫并发发送者）/ `matrix`（二维） |
| `--group-sizes` | str | `10,50,100,200` | 群规模阶梯（group/matrix） |
| `--group-size` | int | 100 | 固定群规模（concurrency） |
| `--concurrency` | str | `1,2,4,8,16` | 并发发送者阶梯（concurrency/matrix） |
| `--senders` | int | 4 | 固定并发发送者数（group） |
| `--messages` | int | 20 | 每个发送者每阶段发送条数 |
| `--rps` | float | 0 | 全局发送速率上限（0=不限） |
| `--payload-bytes` | int | 64 | 消息内容字节数 |
| `--warmup` | float | 3.0 | 建连后预热秒数 |
| `--settle` | float | 15.0 | 等待尾随推送的秒数，超时记为丢失 |
| `--connect-workers` | int | 32 | 并发建连线程数 |
| `--recv-workers` | int | 0 | 接收端多进程 worker 数；0=自动（每进程约 50 连接，接收成员 ≥20 至少 2 个进程） |
| `--knee-factor` | float | 2.0 | 投递 P95 超过基线多少倍判为明显下降 |
| `--min-delivery` | float | 0.99 | 送达率低于该值判为明显下降 |
| `--max-error` | float | 0.01 | 发送错误率高于该值判为明显下降 |
| `--sync-wait` | float | 5.0 | 注册后等待用户事件同步到 logic 库的秒数 |
| `--user-quota` | int | 90 | 每用户每 60s 发送上限（gateway 限流 100，留余量；0=不节流） |
| `--stage-cooldown` | float | 0 | 阶段间冷却秒数 |
| `--output` | str | — | JSON 报告路径 |
| `--gateway` | str | — | gateway HTTP 地址 |
| `--keep-groups` | flag | — | 保留压测群（默认解散） |
| `--quiet` | flag | — | 静默模式 |

### 示例

```bash
# 群规模扫描
python dev-tool/bench/fanout_bench.py --mode group --group-sizes 10,50,100,200,500 --senders 4

# 并发量扫描
python dev-tool/bench/fanout_bench.py --mode concurrency --group-size 100 --concurrency 1,2,4,8,16

# 二维矩阵 + JSON 报告
python dev-tool/bench/fanout_bench.py --mode matrix --group-sizes 50,100,200 --concurrency 1,4,16 \
    --messages 20 --quiet --output fanout_report.json
```

### 指标与拐点

| 指标 | 含义 |
|------|------|
| `delivery_ratio` | 送达率 = 实收推送数 /（成功发送数 ×（在线成员数-1）） |
| `latency_ms` | 单条投递延迟（send → 接收方收到 PUSH_MESSAGE） |
| `fanout_ms` | 整条消息扇出延迟（send → 最后一个接收方收到） |
| `msg_per_s` / `deliveries_per_s` | 发送吞吐 / 投递帧吞吐 |

每个序列以负载最低的阶段为基线；投递 P95 超基线 `--knee-factor` 倍、送达率低于 `--min-delivery`、
或发送错误率高于 `--max-error` 即判为“明显下降”。`matrix` 模式按群规模分组独立判定。

## 读写混合压测命令（mixed_bench.py）

```bash
cd dev-tool
python dev-tool/bench/mixed_bench.py [--args]
```

测量「群聊按活跃关注设备数选择投递模式」：连接建立后每个成员上报
`FRAME_TYPE_FOCUS_CONVERSATION`（并每 40s 续报），活跃关注设备数达到
`core.FocusFanoutThreshold`（默认 50）时只推时间线游标，客户端按游标拉时间线取正文；
低于阈值走写扩散正文。脚本模拟客户端行为，用统一的「消息可见」口径与纯写扩散对照。

### 参数

| 参数 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `--mode` | str | `group` | `group` / `concurrency` / `matrix`，同 fanout_bench |
| `--group-sizes` | str | `10,49,50,100,200` | 群规模阶梯 |
| `--group-size` | int | 100 | 固定群规模（concurrency） |
| `--concurrency` | str | `1,4,8` | 并发发送者阶梯 |
| `--senders` | int | 4 | 固定并发发送者数 |
| `--messages` | int | 20 | 每个发送者每阶段发送条数 |
| `--threshold` | int | 50 | 服务端 `core.FocusFanoutThreshold`；活跃关注设备数达到该值走游标模式 |
| `--focus-ratio` | float | 1.0 | 上报 `FOCUS_CONVERSATION` 的成员比例（0~1）；其余成员不关注，用于验证「按活跃关注设备数判定」 |
| `--no-pull` | flag | — | 游标模式下不拉取时间线（诊断用：只看游标帧到达延迟） |
| `--rps` | float | 0 | 全局发送速率上限 |
| `--payload-bytes` | int | 64 | 消息内容字节数 |
| `--warmup` | float | 3.0 | 建连后预热秒数 |
| `--settle` | float | 20.0 | 等待消息全部可见的秒数 |
| `--pull-workers` | int | 16 | 客户端并发拉取线程数 |
| `--pull-limit` | int | 50 | 单次拉取的消息条数上限 |
| `--pull-debounce` | float | 0.02 | 收到游标后的合并等待秒数（客户端防抖） |
| `--rate-limit-backoff` | float | 2.0 | 拉取被限流（42900）后的退避秒数 |
| `--connect-workers` | int | 32 | 并发建连线程数 |
| `--recv-workers` | int | 0 | 接收端多进程 worker 数；0=自动（每进程约 50 连接，接收成员 ≥20 至少 2 个进程） |
| `--user-quota` | int | 90 | 每用户每 60s 发送上限（0=不节流） |
| `--sync-wait` | float | 5.0 | 注册后等待用户事件同步到 logic 库的秒数 |
| `--output` | str | — | JSON 报告路径 |
| `--gateway` | str | — | gateway HTTP 地址 |
| `--keep-groups` | flag | — | 保留压测群 |
| `--quiet` | flag | — | 静默模式 |

### 示例

```bash
# 群规模扫描（自动按阈值区分模式）
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 10,49,50,100,200 --senders 4

# A/B：先跑纯写扩散基线（服务端阈值调高到 100000），再跑读写混合（阈值 50）
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 --senders 8 \
    --messages 50 --threshold 100000 --output fanout_baseline.json
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 --senders 8 \
    --messages 50 --threshold 50 --output mixed_report.json

# 大群但只有少数成员关注（服务端阈值 50）：应保持写扩散，不产生任何时间线拉取
python dev-tool/bench/mixed_bench.py --mode group --group-sizes 200 --senders 16 \
    --threshold 50 --focus-ratio 0.1 --output partial_focus.json
```

### 指标

| 指标 | 含义 |
|------|------|
| `visible_ratio` | 可见率 = 成员看到消息次数 /（成功发送数 ×（在线成员数 − 发送者数)） |
| `visible_ms` | 可见延迟：send → 成员侧拿到正文 |
| `push_ms` | 推送延迟：send → 成员侧收到推送帧（游标帧或正文帧） |
| `pull_ms` | 时间线拉取延迟 |
| `pull_per_member_msg` | 每个「成员·消息」引发的拉取次数（<1 说明拉取被合并） |
| `bytes_per_member_msg` | 传到成员侧的正文字节 |
| `pull_errors` | 拉取错误细分（如 `api_42900` 限流） |

### 本地实测（单网关，4 发送者 × 20 条，payload 64B）

| 群规模 | 写扩散可见 p50/p95 | 读写混合可见 p50/p95 | 可见率 |
|--------|-------------------|---------------------|--------|
| 49 | 63ms / 91ms | —（阈值以下仍写扩散） | 100% |
| 50 | 166ms / 279ms | 351ms / 576ms | 100% |
| 100 | 198ms / 360ms | 533ms / 638ms | 100% |
| 200 | 391ms / 724ms | 939ms / 1141ms | 100% |

重载（200 成员、8 发送者 × 50 条 = 400 条）：写扩散可见 p50 1.60s / p95 3.22s，
读写混合 p50 11.25s / p95 16.49s，可见率都是 100%。

结论：读写混合目前**延迟变差**（多一跳归档+游标事件+一次 REST 拉取），
扇出帧数与带宽基本不变；收益在"客户端不拉就不传正文"和"一次拉取批量取回"。
时间线拉取是 REST 请求，计入 gateway 用户限流（100 次/60s），重载时会返回 `[42900]`。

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


### 第三轮：时间线正文缓存预热后的复测（2026-12-19 晚）

缓存开关在 logic 配置里：`deploy/config/local/logic.yaml` → `TimelineCache.Disabled`
（改完 `docker compose ... up -d aim-logic` 生效）。开关粒度是整个 logic 实例，
所以 A/B 要分组跑，不要在同一实例上来回切。

推荐用「每阶段独立进程」做 A/B，避免整轮矩阵撞上限流与 token 过期：

```bash
# 单个阶段一个进程（全新用户池 → 全新 token 与配额窗口）
python dev-tool/bench/mixed_bench.py --mode concurrency \
    --group-size 200 --concurrency 16 --messages 20 --threshold 50 \
    --settle 25 --output /tmp/ab_on_g200_c16.json
```

数据库侧收益（群 200 / 16 发送者 / 320 条 / 200 成员，`pg_stat_reset()` 后统计）：

| 指标 | 关缓存 | 开缓存 | 变化 |
|------|--------|--------|------|
| `messages` 索引扫描 | 1,996 | 1,574 | −21% |
| `tup_returned` | 480,819 | 135,766 | −72% |
| `tup_fetched` | 16,817 | 2,581 | −85% |
| `xact_commit` | 5,278 | 4,379 | −17% |

端到端延迟无改进：拉取 p95 关/开都是 18–25ms，可见 p95 差异在噪声内
（群 200 并发 16：1,020ms 关 / 1,135ms 开）。瓶颈在游标推送侧，不在时间线读。
细节与两个实现问题见 `skills/aim-dev-tool/SKILL.md` 的「第三轮」小节。

## 压测图表汇总（round_report.py）

把多阶段压测导出的 JSON 汇总成一张单文件图表报告（内联 SVG，无 CDN / 无 JS 图表库）。

```bash
python dev-tool/bench/round_report.py \
    --results-dir /tmp/aim_bench/results \
    --artifacts-root test-artifacts \
    --title "AIM 第四轮完整压测 · 图表汇总"
```

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--results-dir` | `/tmp/aim_bench/results` | 压测 `--output` 导出的 JSON 目录 |
| `--artifacts-root` | `test-artifacts` | 产物根目录 |
| `--title` | `AIM 第四轮完整压测 · 图表汇总` | 报告标题 |
| `--source` | `benchmark.py / fanout_bench.py / mixed_bench.py` | 报告里标注的数据来源 |

识别的文件名：`scenario_<name>.json`（场景快照）、`mixed_<群规模>_<并发>.json`（读写混合）、
`fanoutbase_<群规模>_<并发>.json`（纯写扩散基线 · mixed_bench 口径）、
`fanoutpure_<群规模>_<并发>.json`（纯写扩散基线 · fanout_bench 口径）、
`fanout_<群规模>_<并发>.json`（游标模式下的 fanout_bench 视角）。

产物：`test-artifacts/<run_id>/report.html`（图表 + 明细表）、`summary.md`、`trace.jsonl`。
