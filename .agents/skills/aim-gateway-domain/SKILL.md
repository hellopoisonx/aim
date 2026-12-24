---
name: aim-gateway-domain
description: aim 的网关域。对应 `gateway` 模块。
---
# aim-gateway-domain

## 如何使用

- 涉及功能及需求定义 -> `references/detail.md`
- 涉及接口 -> `references/api.md`
- 涉及 WebSocket 内部实现 -> `references/ws-internals.md`

## 外部接口边界

- 人类客户端只能访问 gateway 的 `/api/*` 与 `/ws`。外部应用/Bot 的 OpenAPI v2 由独立 `app/openapi/api` 直接对外提供 `/api/openapi/v2/*`（默认 `:8890`，明确例外），不再经 gateway 代理。
- auth/core/logic/attachment/data_parsing 等非 gateway 模块不得新增对外 REST/WS 端口、`.api` 服务或 WebSocket handler；如需客户端能力，先在 `app/gateway/api/gateway.api` 声明，由 gateway 调内部 gRPC/RocketMQ。
- 允许的例外仅限服务间内部接口（如 GatewayService gRPC、attachment.rpc gRPC），Docker Compose 中不得将这些内部端口 publish 到宿主机；使用内部网络 `expose` 或仅容器名/etcd 访问。


## 参考资料

- `references/detail.md`
- `references/api.md`
- `references/ws-internals.md`

## 最近变更
- 2026-12-24: 移除全部旧 Bot v1 路由（`/api/bot/v1/*`）与用户侧 Bot 管理路由（`/api/user/bots/*`），删除 `BotAuth`/`BotRateLimit` 中间件与 logic `BotService` 客户端；外部应用接入迁移到独立 `app/openapi/api` 与 ABAC 权限模型。

- 2026-12-23: 好友在线快照 `GET /api/presence/friends` 的 `PresenceItem.updated_at` 改为快照生成时的服务端毫秒时间戳（原为 0），供前端与 `PUSH_PRESENCE` 按时间戳合并，忽略乱序旧事件。

- 2026-12-23: 修复 Gateway WebSocket 读上限：`WebSocket.MaxMsgSize` 默认值及本地/生产示例、Bot SDK testdata 配置从 `1024` 提升为 `32768` 字节（与 `ReadLimit` 对齐），避免 1200+ 字符消息触发 `websocket: message too big` 而卡在发送中；同步配置测试与 `docs/ws.md`。
- 2026-12-22: 写帧并帧与异步扇出。`ws.proto` 新增 `FRAME_TYPE_FRAME_BATCH (111)` + `FrameBatch{ repeated WsFrame frames = 1 }`：客户端在 `/ws` 握手声明子协议 `aim.batch` 且网关回选（`WebSocket.FrameBatch.{Enabled,MaxFrames=64,MaxBytes=24576}`）时，`writerLoop` 把 `writeCh` 里已就绪的帧机会性合并为单个 WebSocket 消息（非阻塞 drain，无人为延迟，单帧仍走原路径）；信封 `seq=0` 无 `trace_id`，内层帧各自分配 `seq`/`trace_id` 并逐条进 pending/ACK。写路径由「逐连接入队并等待写完成」改为「整批入队 → 各连接 writer 并行写 → `GatewayServer.Await` 统一等待」，新增 `EnqueueLocal`/`EnqueueLocalMembers`/`EnqueueLocalCursor` + `PendingWrites`（`PushConsumer` 一批事件全部入队后按 `PushFlushTimeoutMs`（默认 50ms）等待，超时仍在写的帧留给 writer）；`Manager.GetByUserIDs` 单次扫描取成员连接，`ReplayStore` 改 32 分片锁；`ws.write_frame` span 移到 writerLoop 写点并加 `ws.batch_size`/`ws.frame_seq`。进程内 200 成员扇出基准：22k 帧/s（旧）→ 200k（并行写）→ 276k（pipeline+并帧）。详见 `references/ws-internals.md` §并帧写帧份额。
- 2026-12-21: `Manager.RecordFocus` 在原有 `aim:focus:{user_id}:{device_id}` 之外维护会话关注索引 `aim:conv_focus:{conversation_id}`（ZSET，member=`{user_id}:{device_id}`，score=过期毫秒，key TTL=`FocusTTL`）：上报新会话时 `ZADD` 新索引并 `ZREM` 旧会话索引，离开（`conversation_id=0`）/`Unregister`/切会话时清理旧条目；供 core 按活跃关注设备数决定群聊写扩散还是游标推送。失败仍只 `logc.Alert`。详见 `references/ws-internals.md` §RecordFocus、`references/detail.md` §关注会话。
- 2026-12-21: 新增 `FRAME_TYPE_FOCUS_CONVERSATION (6)` 细粒度在线状态。客户端进入会话发送 `FocusConversationPayload{conversation_id}`、离开发送 `conversation_id=0`；gateway `Manager.RecordFocus` 按设备写 Redis `aim:focus:{user_id}:{device_id}` 并带 TTL（`Redis.FocusTTL` 默认 120s，`ws.WithFocusTTL`），`Unregister` 主动清除。不返回 SERVER_ACK、不校验成员、不随心跳续约（心跳续约会让未上报离开的 focus 永不过期），客户端需在会话内每 ~40s 重发。详见 `references/ws-internals.md` §RecordFocus、`references/detail.md` §关注会话。
- 2026-12-19: 推送订阅改为节点定向打包。core 按在线成员所在 gateway node 分组，将同 node 的 `PushEvent` 打包为 `events.GatewayPushBatch` 并以 node id 作为 RocketMQ tag 发布。gateway `Consumers` 把 `PushConsumer.Expression` 设为 `GatewayNodeID`，broker 只投递本节点 tag 的批次；`PushConsumer` 校验 `gateway_node_id` 与自身一致后逐事件投递。`rocketmq.ConsumerConf` 新增 `Expression`，`rocketmq.Message` 新增 `Tag`。
- 2026-12-19: 大群时间线游标推送与拉取。`ws.proto` 新增 `FRAME_TYPE_PUSH_TIMELINE_CURSOR (110)` 与 `PushTimelineCursorPayload`（conversation_id、timeline_cursor、message_id、sender_id、message_type、sent_at）。`PushConsumer` 在 `TimelineCursor != 0` 时走 `GatewayServer.DeliverLocalCursor`（单次编码、按 `member_ids` 本地扇出、跳过源设备），并把该帧加入 replay 白名单；`skipsSourceDevice` 重构为 `skipsSource(senderID, sourceDeviceID, conn)` 供正文推送与游标推送共用。`gateway.api` 新增 `GET /api/conversations/timeline/:id`（`Auth,UserRateLimit`）→ logic `GetConversationTimeline`，响应 `messages[].seq`、`next_cursor`、`latest_cursor`、`has_more`；`ConversationItem` 新增 `timeline_cursor`，`MessageItem` 新增 `seq`。
- 2026-12-17: 网关节点动态发现。gateway 启动后向 etcd 发布 `aim/gateway/nodes/<AIM_GATEWAY_NODE_ID>` → `GatewayAdvertiseAddr`（env `AIM_GATEWAY_ADVERTISE_ADDR`，默认 hostname+GatewayRpc 端口），条目带 lease keepalive，进程退出或租约丢失自动摘除/重发；core 侧新增 `GatewayNodeRegistry` 配置与 `rpc.GatewayDirectory` 服务，watch 前缀动态 `Upsert/Remove` `GatewayRouter` 的发现条目（同 node_id 优先于静态 `GatewayRpc.Target/Nodes`），新增节点无需重启 core。共享实现见 `app/shared/gatewaydir`。
- 2026-12-22: 统一搜索切换到独立 `search.rpc`。gateway 新增 `SearchRpc` 配置与 `SearchClient`，`GET /api/search` 只返回引用-only `hits[]`（`source_type/source_id` + 引用 ID，不返回完整对象/正文/snippet）与统一游标；`scope` 新增 `friend_applications`；`SearchUserResultItem/SearchFriendResultItem/SearchConversationResultItem/SearchMessageResultItem` 已移除，前端按引用解析展示。详见 `references/api.md` §统一搜索。
- 2026-11-05: 消息链路重排。WS `SEND_MESSAGE` 与 Bot REST 发消息不再走 `core.Transfer`，改为 `logic.MessageService.IngestMessage`（复用 `LogicRpc` 连接，`CoreRpc`/`CoreClient` 删除）；聊天消息推送改由 gateway 订阅 `aim-gateway-push`（`PushConsumer`，消费组按节点派生 `aim-gateway-push-<node id>`），单聊 `DeliverLocal` 逐人投递、群聊 `DeliverLocalMembers` 单次编码按本节点成员扇出。`GatewayService.PushMessage` 保留给 core 系统消息路径。
- 2026-11-01: 迁移到 RocketMQ。`Kafka` 配置块改为 `RocketMQ`（`Endpoint` + 4 个 topic），4 个 publisher 共享一个 `*rocketmq.Producer`（group `aim-gateway-producer`），`read_receipt` 用 `conversation_id` 作为 MessageGroup（FIFO topic）；`StartEventProducer`/`GracefulStop` 挂在 `gateway.go`/`Close()`。
- 2026-06-03: 注册中心从 Nacos 切换到 etcd。`AuthRpc` / `CoreRpc` / `LogicRpc` / `AttachmentRpc` 改为 `zrpc.RpcClientConf`，YAML 写 `Etcd: { Hosts, Key }` 块；`zrpc.NewClient(c.X)` 客户端自动 watch。删除 `aimnacos` resolver 和 4 个 `namingClient` 字段，`Close()` 不再需要 4 个 `CloseClient`。

- 2026-06-02: Gateway 限流与 `.api` spec 对齐。拆分 `/api/bot/v1` 服务块为 `bot-read` (BotAuth) + `bot-write` (BotAuth,BotRateLimit),为 8 个 `@server` 块追加 `, RateLimit`,routes.go 与 `.api` 一一对应,WS SEND_MESSAGE 限流与 REST 共享 `ServiceContext.RateLimitQuota`。goctl 1.10.1 会重新生成 `botratelimit_middleware.go` 脚手架,已在 `.gitignore` 排除。同步更新 `references/api.md` 「限流」章节。
- 2026-05-30: WS 心跳触发服务端轻量重放。`ReplayStore` 复用 go-zero `collection.Cache` L1 内存缓存，按连接保存白名单 pending 帧（默认 128 帧、5 分钟）；`HeartbeatPayload.last_seq` 与 `FRAME_TYPE_ACK.ack_seq` 基于已连续处理的白名单 pending 推送帧推进 `LastAckedSeq` 并清理已确认帧，心跳 ACK 后补发 `seq > last_seq` 的白名单帧。
- 2026-05-30: WS 轻量 pending 分类文档化。推荐 pending 白名单为 `PUSH_MESSAGE`、`PUSH_NOTIFICATION`、`PUSH_FRIEND_APPLICATION`、`PUSH_READ_RECEIPT`；`PUSH_TYPING`、`PUSH_PRESENCE`、`RECONNECT`、`TOKEN_EXPIRED`、`SERVER_ACK` 不进入 pending，presence 重连后拉 `GET /api/presence/friends` 快照。同步更新 `docs/ws.md`、`docs/client_implement_instruction.md` 与 `references/ws-internals.md`。
- 2026-05-29: Gateway 文档同步。`docs/api/gateway-openapi.yaml` 成为 REST schema/参数/错误响应的权威文档；`docs/client_implement_instruction.md`、`docs/bot-developer-guide.md` 与 `references/api.md` 改为引用 OpenAPI 并同步好友标签、统一搜索、群管理员/群主转让接口。
- 2026-05-29: 好友标签 REST。新增 `GET /api/friends/tags`（列出标签）、`POST /api/friends/tags`（创建标签）、`PUT /api/friends/tags/:id`（重命名）、`DELETE /api/friends/tags/:id`（删除标签）、`PUT /api/friends/:id/tags`（设置好友标签）、`DELETE /api/friends/:id/tags/:tag_id`（删除单个标签）。`FriendshipItem` 新增 `tags` 字段透出好友分组。
- 2026-05-29: 统一搜索 REST。新增 `GET /api/search?q=&scope=&conversation_id=&cursor_created_at=&cursor_id=&limit=` 端点，scope 可组合 `users/friends/conversations/messages`，返回 snippet 高亮片段与游标分页；通过 `LogicSearchClient.UnifiedSearch` 调用 logic `SearchService`。
- 2026-05-28: Docker/压测/Bot SDK 集成配置统一 GatewayRpc 监听端口为 `9091`；根 Compose 拆分为 `deploy/compose/base|dev|prod|observability|tools.yaml`，生产只通过反向代理发布 REST/WS。
- 2026-05-28: （已废弃）原 Nacos gRPC client 目标改为 `aimnacos.BuildTarget(serviceName)`，避免自定义 resolver 使用 `nacos` scheme 抢占 Nacos SDK 内部 `nacos:9848` 连接。2026-06-03 切到 etcd 后该问题不再存在，`aimnacos` scheme 和 `app/shared/nacos` 包已删除。
- 2026-05-25: 明确外部接口边界：只有 gateway 可对客户端/公网暴露 REST API 与 WebSocket；非 gateway 模块的 HTTP/REST 只能作为服务间内部接口，Docker Compose 不得 publish 内部 REST/WS 端口。
- 2026-05-25: attachment 服务由内部 HTTP 改为 `AttachmentService` gRPC；gateway `/api/attachments` 和 core 附件引用校验统一通过 `AttachmentRpc`（`Etcd.Key: attachment.rpc`）调用，不再使用 `/v1/attachments/*` 内部 HTTP。
- 2026-05-25: Gateway 新增 `/api/attachments` 端点：`init`、`complete`、`download`、`get` 均受 Auth 中间件保护，通过 `AttachmentRpc` 调用 `aim-attachment`，客户端仍只面向 gateway 获取 SeaweedFS 直传/下载授权。
- 2026-05-24: Gateway WS 输入状态和已读回执新增本节点即时 fan-out：收到 `FRAME_TYPE_TYPING` / `FRAME_TYPE_READ_RECEIPT` 后仍发布 RocketMQ 给 core 跨节点转发，同时查询会话成员并直接推送到本节点在线连接，降低单节点 Desktop 的输入状态缺失和已读刷新延迟；typing/read_receipt RocketMQ 事件携带 `gateway_node_id` 供 core 跳过源节点，避免本节点重复推送；配置显式补齐 `RocketMQ.ReadReceiptTopic`。
- 2026-05-24: Gateway WS 连接新增 per-connection 写锁，`PushPresence`/`PushTyping`/`PushMessage`/`SERVER_ACK`/`TOKEN_EXPIRED` 等服务端写帧统一串行化，避免同一 WebSocket 上并发写导致推送帧丢失或连接异常。
- 2026-05-24: WebSocket upgrade 后的 per-connection context 使用 `shared/tracing.DetachSpanContext` 清除 HTTP upgrade span 作为当前 span，避免长连接期间 per-frame/RPC/RocketMQ 短 span 引用尚未结束的 upgrade span，避免长连接 upgrade span 成为短生命周期子 span 的父级，减少 tracing backend 的无效父 span/时钟偏移类告警。
- 2026-05-24: REST/WS 协议统一：所有返回用户 ID 的 REST 类型（`FriendshipItem`、`ConversationItem`、`MemberDetailItem`、`PresenceItem`、`SenderInfo`、`ReadStateItem`、`MessageReadDetailItem`、`UserInfo`、`UserListItem`）新增 `display_name` 快照字段；`MessageItem` 新增 `is_system` 布尔字段使 REST 历史接口与 WS `PushMessagePayload` 对齐。WS `SenderInfo` proto（ws.proto / gateway.proto）新增 `display_name` 字段号 3。Logic `GetConversationMembersDetail` SQL JOIN 新增 `ui.nickname AS display_name`；`GetConversationHistory` 现在填充 `is_system`（`sender_id==0 && message_type=="system"`）、`ReadStateItem` 的 email/avatar/display_name（来自成员列表）、`MessageReadDetailItem.display_name`。Gateway REST 各端点从 logic RPC 或 user service 获取 name 快照填充新字段。
- 2026-05-23: 已读回执后端接入。WS handler 新增 `handleReadReceipt` 分支（解码 `ReadReceiptPayload` → 调 `logic.UpdateReadReceipt` upsert → 发布 `aim-read-receipt-events` RocketMQ 事件 → SERVER_ACK）。`GatewayServer` 新增 `PushReadReceipt` RPC，按 `target_user_id` 把 `FRAME_TYPE_PUSH_READ_RECEIPT` 推到目标用户的所有连接。`GET /api/conversations/history/:id` 响应新增 `read_states` 数组（`user_id / last_read_message_id / updated_at`）。新增 `ReadReceiptPublisher` 与配置项 `RocketMQ.ReadReceiptTopic`（默认 `aim-read-receipt-events`）。
- 2026-05-22: 新增 `POST /api/conversations/group` 专用创建群聊端点。请求体只需 `member_ids`（必填）、`name`/`avatar`（可选），无需指定 `conversation_type`。底层复用 `ConversationService.CreateConversation` RPC（固定 `conversation_type="group"`），响应类型与 `POST /api/conversations` 一致。详见 `references/api.md`。
- 2026-05-22: 新增群管理 REST 端点：`GET /api/conversations/:id/members`（成员详情）、`POST /api/conversations/:id/members`（添加成员）、`DELETE /api/conversations/:id/members/:uid`（移除成员）、`POST /api/conversations/:id/leave`（退出群聊）、`DELETE /api/conversations/:id`（解散群聊）、`PUT /api/conversations/:id`（更新群信息）。`ConversationItem` 和 `CreateConversationResponse` 新增 name/avatar/creator_id 字段。`PushMessage` 传递 `is_system` 字段标识群变更系统消息。详见 `references/api.md` §群管理 REST 端点。
- 2026-05-22: 修复 `PushPresence` 推送寻址 Bug：`PushPresenceReq` 改用 `TargetUserId` 查找目标用户连接，兼容 `TargetUserId == 0` 时回退到 `UserId`。新增 `TestGatewayServerPushPresenceFallbackToUserId` 测试覆盖回退兼容路径。参见 `references/ws-internals.md` §PushPresence。
- 2026-05-22: 打通 presence/typing 推送链路：新增 `PushTyping` gRPC、`GET /api/presence/friends` 快照接口；Manager 维护 Redis Set 聚合多设备状态；真发 `aim-presence-events` 和 `aim-typing-events`；PresenceTTL 默认 45s，客户端心跳 20s。
- 2026-05-21: 新增 `GET /api/conversations` 端点，返回当前用户参与的所有会话列表（包含会话基本信息和成员列表）；该端点受 `Auth` 中间件保护，调用 `LogicConversationClient.GetUserConversations` 获取数据。
- 2026-05-19: gateway RPC 容器曾监听 `0.0.0.0:9090`（现已统一为 `0.0.0.0:9091`）。

- 2026-05-19: 补齐 gateway 生产 WS 路由注册与 WS ACK 409 映射；接入 RPC 统一 unary 错误拦截器。
