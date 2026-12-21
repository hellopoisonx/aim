# Message Ingest & Push Pipeline

## 概览

消息热路径已整体迁到 logic：`MessageService.IngestMessage` 负责校验、授权、幂等、ID 分配与发布，core 只负责把 `aim-message-transfer` 事件扩散成 `aim-gateway-push` 事件，gateway 消费后写本地连接。

## Ingest Pipeline（logic）

1. 校验 `sender_id`、`conversation_id`、`message_type`、`client_msg_id`、`mentions`。
2. 用 `idempotency:transfer:{sender_id}:{device_id}:{client_msg_id}` 查 Redis 幂等键（TTL 24h）；命中直接返回已有 `message_id`。
3. 进程内 `PermissionChecker.CheckMessagePermission`（`DatabasePermissionChecker` + Casbin `message.send` 授权）；checker 未配置时返回 `CodeInternal`（fail-closed）。
4. 用 `mentions` 过滤结果回写事件（非成员 @ 只保留正文）。
5. 附件消息经 `AttachmentService.ValidateReference` 校验。
6. shared Snowflake 生成 `message_id`。
7. 构造事件 JSON（含 `traceparent`/`tracestate`、`device_id`），发布到 `aim-message-transfer`，`Key` 与 MessageGroup 都是 `conversation_id`。
8. 发布成功后 best-effort 写幂等键，失败只记日志。

## Push Pipeline（core → gateway）

1. `DeliveryConsumer` 消费 `aim-message-transfer`，查成员快照与 `conversation_type`。同组的 `ConversationEventConsumerConf` 也用同一个 `DeliveryConsumer` 处理器消费 `aim-conversation-events` 的系统消息事件（`is_system=true` + `target_user_ids`，始终全量正文推送）。错误策略按消息类型分流：用户消息失败返回错误让 broker 重投；系统消息失败不阻塞 FIFO 组——记 span 错误 + `logc.Alert` 后把原始 payload 封装为 `DeadLetterEnvelope` 发布到 NORMAL topic `aim-dead-letter` 并 ACK（DLQ 发布 best-effort，失败只记 Errorf）。会话查询失败但有 `target_user_ids` 时仍降级按 `group` 推送。
2. `push.PartitionMembers` 用一次 `PresenceStore.GetUserGatewayNodesBatch`（Redis Pipeline，L1 命中免网络）拿到每个成员的 node 列表，在线成员按 node 分组、映射为空的成员归入离线列表；批量查询失败直接返回错误让 broker 重投。不再逐成员 `IsUserOnline` + `GatewayNodes`。
3. 每个 node 生成一个 `events.GatewayPushBatch`：单聊按该 node 的在线成员逐人放入 `PushEvent`（`target_user_id`），群聊放一条共享 `PushEvent`（`member_ids` 为该 node 的在线成员）；批次消息的 RocketMQ tag 为 node id，Key/ShardingKey 仍为 `conversation_id`。
4. 离线成员（跳过发送者）每个发布一条 `events.OfflinePushEvent` 到 NORMAL topic `aim-offline-push`，Key 为 `target_user_id`，不走 WS 链路。
5. gateway `PushConsumer` 按自身 node id tag 订阅，只收到发往本节点的 `GatewayPushBatch`；逐事件分流 `DeliverLocal`（单目标）或 `DeliverLocalMembers`（单次编码、本地成员扇出），并校验 `gateway_node_id` 与自身一致。
6. gateway 跳过发送者源设备（`source_device_id`），其余设备照常收到；无 presence 配置的单节点开发环境回退默认 node（空字符串），全员视为在线。

## 本地规则

- `app/logic/rpc/internal/service/message_service.go` 的 `IdempotencyStore` / `MessagePublisher` / `AttachmentReferenceValidator` 是测试缝，不要在测试里直接打 Redis/RocketMQ。
- 新字段进入 Transfer/Push event 时，同步更新 `app/shared/events`、gateway payload 与客户端文档。
- 权限失败、参数错误返回 `errorx.CodeError`；Redis/RocketMQ/Snowflake 基础设施失败返回 `CodeInternal`。
- core 可以调用 logic 的 pb/client；logic 绝不能导入 core。
- 幂等键 TTL 当前为 24h；修改 TTL 需同步重复发送测试。

## 测试

```bash
go test ./app/logic/rpc/internal/service/...
go test ./app/core/rpc/internal/mqs/...
go test ./app/gateway/api/internal/mqs/...
```

新增分支必须覆盖：重复 client_msg_id、权限拒绝、checker 未配置、mentions 过滤、publish 失败、幂等 set 失败但发布成功、单聊/群聊扩散形态。

## 大群时间线游标推送（读写混合）

群聊的投递模式由该会话的**活跃关注设备数**决定（不再直接按群成员数）：gateway 在客户端上报 `FRAME_TYPE_FOCUS_CONVERSATION` 时把设备写入 Redis ZSET `aim:conv_focus:{conversation_id}`（member=`{user_id}:{device_id}`，score=过期毫秒），core 的 `cache.RedisFocusDirectory.ResolveGroupFanout` 用 Lua 脚本原子执行 `ZCOUNT`（只统计未过期条目）并与 `FocusFanoutThreshold`（默认 50）比较：活跃关注设备数 `< 阈值` 走写扩散完整正文，`>= 阈值` 走游标推送。单聊始终写扩散。关注目录不可用（Redis 故障/未配置）时回退到成员数 `GroupFanoutThreshold`（默认 50）。判定结果按 `message_id` 在 Redis 记忆化（`aim:fanout_mode:{message_id}`，TTL 5 分钟），因此两条消费者对同一消息永远看到同一模式，不会出现「正文没发、游标也没发」；系统消息跳过判定始终全量推送正文。

1. `DeliveryConsumer` 解析成员后调用 `push.DecideFanout`，结果为游标模式时直接返回，不查 sender、不发布 `aim-gateway-push`；系统消息（`is_system=true`）跳过该判定，始终全量推送正文。
2. logic `ArchiveConsumer` 在归档事务中分配每会话 `seq`（`UPDATE conversations SET last_seq = last_seq + 1 ... RETURNING last_seq`）并写入 `messages.seq`，提交后对 `group` 会话发布 `events.TimelineEvent` 到 NORMAL topic `aim-timeline-events`。
3. core `TimelineConsumer` 消费该 topic（跳过 `message_type=system` 的系统消息），再次用 `push.DecideFanout` 判定（命中同一 `message_id` 的记忆化结果）：写扩散模式跳过；游标模式调用 `push.PartitionMembers` 按在线状态与 node 分组，每个 node 发布一个 `GatewayPushBatch`，其中 `PushEvent` 的 `MemberIDs` 为该 node 的在线成员、`TimelineCursor` 为该消息的 `seq`、`Content` 为空，`MessageID/SenderID/MessageType/SentAt/SourceDeviceID` 作为预览元数据；离线成员（跳过发送者）发布 `OfflinePushEvent` 到 `aim-offline-push`。
4. gateway `PushConsumer` 按自身 node id tag 只消费本节点批次，再按 `TimelineCursor != 0` 分流到 `DeliverLocalCursor`，单次编码、按 `member_ids` 本地扇出并跳过发送方源设备，发出 `FRAME_TYPE_PUSH_TIMELINE_CURSOR`。

活跃关注数的计算与缓存见 `app/core/rpc/internal/cache/focus_directory.go`；`push.DecideFanout` 在 `app/core/rpc/internal/push/fanout.go`，`WriteFanout` 仅作为成员数回退。
同一条消息的模式判定通过 `aim:fanout_mode:{message_id}` 在 Redis 记忆化 5 分钟，两条消费者共享同一结果，不存在阈值波动导致一边跳过正文、另一边跳过游标的空洞；判定发生在 focus 索引读取失败时才回退成员数阈值。客户端重连后仍按 `GET /api/conversations` 的 `timeline_cursor` 补拉兜底。

配置：

```yaml
TimelineConsumerConf:
  Name: core-timeline-consumer
  Endpoint: rocketmq-proxy:8081
  Group: aim-core-timeline
  Topic: aim-timeline-events
  Concurrency: 4
FocusFanoutThreshold: 50
GroupFanoutThreshold: 50
```

测试缝：`app/core/rpc/internal/mqs/timeline_consumer_test.go`、`delivery_consumer_test.go`、`app/core/rpc/internal/push/fanout_test.go`。
