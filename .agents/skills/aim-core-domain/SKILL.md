---
name: aim-core-domain
description: aim 的核心域。对应 `core` 模块。
---
# aim-core-domain

## 如何使用

- 涉及功能及需求定义 -> `references/detail.md`
- 涉及接口 -> `references/api.md`
- 涉及 Transfer 热路径与幂等规则 -> `references/transfer-pipeline.md`

## 参考资料

- `references/detail.md`
- `references/api.md`
- `references/transfer-pipeline.md`

## 最近变更
- 2026-12-23: `TimelineConsumer` 先读 focus 判定再决定是否查成员。`TimelineEvent` 只来自群会话；当 focus 目录可用且判定为写扩散（活跃关注设备数低于阈值）时直接跳过，不再调用 `ConversationRecipients` 的成员 RPC；focus 不可用或判定为游标推送时仍按原逻辑查成员并推送游标。
- 2026-12-23: 投递热路径接入短 TTL 两级缓存。`push.ConversationRecipients` 缓存 `conversation_id → member_ids + conversation_type`（默认 L1 5s / L2 30s），`push.SenderInfoForUser` 缓存 `user_id → sender_info`（默认 L1 60s / L2 300s），两者复用 `app/shared/cache` 的 `TypedCache.Take`（含 singleflight）与 Redis 失效广播流；新增配置 `Cache`（`RecipientsL1TTLSeconds`/`RecipientsL2TTLSeconds`/`SenderInfoL1TTLSeconds`/`SenderInfoL2TTLSeconds`/`L1Capacity`/`InvalidateStream`）。logic 在会话成员变更（`postCommit`）与用户资料更新时通过 `CacheManager.Invalidate` 广播失效 core 的对应 key，Redis 未配置时自动回退直连 RPC。
## 最近变更
- 2026-12-21: presence 扫描批量化。`cache.PresenceDirectory` 新增 `GetUserGatewayNodesBatch(ctx, userIDs) map[int64][]string`，`CachedPresenceStore` 用一次 Redis Pipeline 解析整批 `aim:user_gateway:{uid}`（L1 命中直接返回、只对 miss 发网络请求，无连接映射为空切片）。`push.PartitionMembers` 改为单次批量调用，不再对每个成员串行 `IsUserOnline` + `GetUserGatewayNodes`（原先每条消息 O(成员数) 次往返，320 条 × 200 成员在 `DeliveryConsumer`/`TimelineConsumer` 串行消费中造成 gateway 推送尾部积压约 2s）。错误语义不变：批量查询失败仍返回错误让 broker 重投；`IsUserOnline` 保留给 presence/typing/已读回执等单用户路径。
- 2026-12-21: 群聊投递模式改为按**活跃关注设备数**动态选择（不再直接按群成员数）。gateway 在 `FRAME_TYPE_FOCUS_CONVERSATION` 时维护 Redis ZSET `aim:conv_focus:{conversation_id}`（member=`{user_id}:{device_id}`，score=过期毫秒）；core 新增 `cache.FocusDirectory` / `RedisFocusDirectory`（`app/core/rpc/internal/cache/focus_directory.go`），用 Lua 脚本原子执行 `ZCOUNT` + 决策并把结果按 `message_id` 记忆化在 `aim:fanout_mode:{message_id}`（TTL 5 分钟），保证 `DeliveryConsumer` 与 `TimelineConsumer` 对同一消息看到同一模式；新增配置 `FocusFanoutThreshold`（默认 50），活跃关注设备数 `< 阈值` 写扩散正文、`>= 阈值` 推游标。Redis 不可用/未配置时回退 `GroupFanoutThreshold` 成员数阈值（`push.WriteFanout` 保留为回退）；单聊与系统消息仍固定写扩散。`push.DecideFanout` 返回 `FanoutDecision{WriteFanout, ActiveFocus, FocusKnown, Threshold}`。详见 `references/transfer-pipeline.md`。
- 2026-12-20: `DeliveryConsumer.Consume` 拆出 `deliver`/`deadLetter`，系统消息投递失败不再阻塞 FIFO 组。此前系统消息分支吞掉 `GetConversationMembers` 错误，`target_user_ids` 为空时收件人为空、通知被 ACK 后静默丢失。现在：任何投递失败（会话查询、sender、presence、发布）对系统消息都记 span 错误 + `logc.Alert`，封装成 `events.DeadLetterEnvelope` 发布到新 NORMAL topic `aim-dead-letter`（best-effort，发布失败只记 Errorf）后 ACK；用户消息路径不变仍返回错误重投。有 `target_user_ids` 时会话查询失败仍降级按 `group` 推送。新增 `events.TopicConversationEvents` 常量；`PushProducerConf` 注册 `aim-dead-letter`；`init-rocketmq-topics.sh` 已创建该 topic，暂无消费者。
- 2026-12-20: 系统消息与用户消息共用投递处理器。删除 `ConversationEventConsumer`；`ConversationEventConsumerConf` 改注册 `DeliveryConsumer`，消费 `aim-conversation-events` 的 `TransferEvent`（`is_system=true`、`target_user_ids`），系统消息始终按显式目标推送完整正文（不受 `GroupFanoutThreshold` 限制、会话查询失败时有 `target_user_ids` 仍推送）；`PushEvent`/`OfflinePushEvent` 新增 `IsSystem` 并由 gateway 透传到 `PushMessagePayload.is_system`；`TimelineConsumer` 跳过系统消息，避免与正文推送重复。
- 2026-12-19: 推送链路按在线状态与网关节点定向。`DeliveryConsumer`/`TimelineConsumer` 通过 `push.PartitionMembers` 对每个成员调用 `PresenceStore.IsUserOnline`：在线成员按 `GatewayNodes` 分组，同一 node 的 `PushEvent` 打包为一条 `events.GatewayPushBatch` 并以 node id 作为 RocketMQ tag 发布到 `aim-gateway-push`；离线成员改用 `events.OfflinePushEvent` 发布到新 NORMAL topic `aim-offline-push`（发送者自己的离线事件跳过，等待后续推送服务接入）。`PushProducerConf` 注册额外 topic，`aim-offline-push` 已在 `rocketmq-init` 创建。
- 2026-12-19: 群聊引入读写混合投递（大群游标推送）。新增 `GroupFanoutThreshold`（默认 50）：`direct` 会话固定写扩散；`group` 成员数 `< 阈值` 仍由 `DeliveryConsumer` 写扩散完整正文，`>= 阈值` 时 `DeliveryConsumer` 直接跳过，改由新 `TimelineConsumer` 消费 NORMAL topic `aim-timeline-events`（由 logic 归档后发布，携带已分配 seq）并发布 `PushEvent{TimelineCursor, Content:"", MemberIDs}`。`push.WriteFanout(conversationType, memberCount, threshold)` 是两处共用的阈值判定。`TimelineEvent`/`PushEvent.TimelineCursor` 已在 `app/shared/events` 定义；`TimelineConsumerConf` 配置组 `aim-core-timeline`。
- 2026-12-17: 网关节点动态发现。core 新增 `GatewayNodeRegistry`（etcd `aim/gateway/nodes/` 前缀）与 `rpc.GatewayDirectory` 服务，随 service group 启动 watch 前缀，动态 `UpsertDiscoveredNode` / `RemoveDiscoveredNode` 维护 `GatewayRouter`；发现条目优先于静态 `GatewayRpc.Target` / `GatewayRpc.Nodes`，静态配置保留为回退。新增网关节点不再需要改 core 配置重启。
- 2026-11-05: 消息写入口迁出 core。`TransferService`（`core.proto` 的 gRPC 服务、`internal/logic`、`internal/server`）整体删除，写链路改由 logic `MessageService.IngestMessage` 完成；core 的 `DeliveryConsumer` 只消费 `aim-message-transfer` 并按会话类型发布 `aim-gateway-push`：单聊逐成员写扩散（`target_user_id`），群聊单条读扩散（`member_ids`），不再查网关节点、不再逐节点 gRPC 推送。`TransferProducerConf` 换成 `PushProducerConf`（group `aim-core-push`，topic `aim-gateway-push`）；`LogicPermissionClient` 删除。`core.proto` 暂无服务定义，`core.rpc` 仍注册 etcd。

- 2026-11-01: 迁移到 RocketMQ 5。`TransferProducerConf`（`aim-core-transfer` → `aim-message-transfer` FIFO，Key 与 MessageGroup 都是 `conversation_id`）取代 `KqPusherConf`；7 个 consumer 改为 `rocketmq.NewConsumerService`（`DeliveryConsumerConf` 等字段名保留，`Offset/Consumers/Processors` 换成 `Endpoint/Concurrency`），消费组名不变，失败不 Ack 由 broker 重投；tracing span 改为 `core.rocketmq.*`。
- 2026-05-28: Core PresenceStore 增加 L1 内存缓存包装 `CachedPresenceStore`，使用 go-zero Redis `Sadd/Smembers/Scard/Expire` 维护 Redis presence Set，并以 5s L1 TTL 降低投递/typing/read-receipt 查目录延迟。
- 2026-05-28: 新增 `AttachmentParsedConsumer`：消费 `aim-attachment-parsed` 事件，将 data_parsing 解析完成的附件更新（缩略图、尺寸、时长）通过 `GatewayClient.PushMessage`（`is_system=true`）推送至会话所有成员。配置结构 `AttachmentParsedConsumerConf kq.KqConf`。详见 `references/detail.md` §AttachmentParsedConsumer。
- 2026-05-28: `app/core/rpc/etc/core.yaml` 已启用 `ConversationEventConsumerConf`，消费 `aim-conversation-events` 并将群管理系统消息推送到目标用户所在 Gateway。
- 2026-06-03: 注册中心从 Nacos 切到 etcd。`core/rpc` 的 `Etcd` / `LogicRpc` / `AttachmentRpc` 全部走 `zrpc.RpcClientConf.Etcd` 字段；删除 `app/shared/nacos` 引用，4 个 `aimnacos.NewNamingClient + RegisterResolver + NewClientWithTarget` 块替换为 `zrpc.NewClient(conf)`。`app/shared/nacos` 与 `aimnacos` scheme 整包删除。

- 2026-05-25: Core 附件引用校验改为调用 `AttachmentService.ValidateReference` gRPC，保留 `core.attachment.validate_reference` client span；配置改为 `AttachmentRpc` etcd 服务发现（`Etcd.Key: attachment.rpc`）。

- 2026-05-25: Transfer 热路径新增附件消息校验：`image`/`video`/`audio`/`file` 的 `content` 必须符合 `aim.attachment.v1` JSON schema，并通过 attachment 服务校验上传完成、发送者、会话归属和类型匹配；配置新增 `AttachmentRpc`。
- 2026-05-24: `core.yaml` 补齐 `ReadReceiptConsumerConf`，确保 `aim-read-receipt-events` 由 core 消费并通过 `PushReadReceipt` 跨节点转发；typing/read_receipt consumer 会跳过事件中的源 `gateway_node_id`，避免 Gateway 本节点即时推送后经 broker 回流重复；`rocketmq-init` 同步创建 presence/typing/read_receipt topics（broker 关闭 auto-create），message type 由 `deploy/scripts/init-rocketmq-topics.sh` 声明。
- 2026-05-23: 新增 `ReadReceiptConsumer`：消费 `aim-read-receipt-events`，查会话成员后通过 `GatewayClient.PushReadReceipt` 把已读游标推到除发送者外的成员所在网关节点。`GatewayPusher` 接口与 `GatewayRouter` 同步新增 `PushReadReceipt`。配置结构 `ReadReceiptConsumerConf kq.KqConf`。
- 2026-05-22: 新增 `ConversationEventConsumer`：消费 `aim-conversation-events` topic，将群变更系统消息（AddGroupMembers, RemoveGroupMembers, LeaveGroup, DismissGroup, UpdateGroupInfo）通过 `GatewayClient.PushMessage`（`is_system=true`）推送给每个 target_user_id。配置结构 `ConversationEventConsumerConf kq.KqConf`。详见 `references/detail.md` §ConversationEventConsumer。
- 2026-05-22: 修复 `PresenceConsumer` 在线状态推送无法到达目标客户端 Bug：`PushPresenceReq` 新增 `TargetUserId` 字段，consumer 将 `friendID` 写入 `TargetUserId`，`GatewayServer.PushPresence` 改用 `TargetUserId` 寻址，避免错误使用状态变更者本人的 userId 查连接。详见 `references/detail.md` §PresenceConsumer 修复。
- 2026-05-22: 新增 `PresenceConsumer`（消费 `aim-presence-events`，查好友 → 查目录 → 调 `gateway.PushPresence`）和 `TypingConsumer`（消费 `aim-typing-events`，查成员 → 查目录 → 调 `gateway.PushTyping`）；`PresenceStore` 改为 Set 语义；`GatewayRouter` 按 `node_id` 路由。
- 2026-05-19: 为 core delivery consumer 补充 span.RecordError 观测；接入 RPC 统一 unary 错误拦截器。
- 2026-05-20: 修复消息投递链路：core delivery consumer 通过 logic ConversationService.GetConversationMembers 查询会话成员，并对成员去重 fanout 到 gateway，避免只回推 sender。
