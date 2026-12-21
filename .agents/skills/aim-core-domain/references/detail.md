# 模块需求定义

只负责一件事：把消息送到对的人。

- Delivery Consumer（投递消费者）：从 `aim-message-transfer` 消费消息，调用 `IsUserOnline` 只对在线成员按 gateway node 打包发布 `aim-gateway-push`（单聊写扩散 / 群聊读扩散），离线成员发布 `aim-offline-push`
- Presence Consumer：消费 `aim-presence-events`，查好友列表 → 查 `aim:user_gateway:{friend_id}` → 调 `gateway.PushPresence`
- Typing Consumer：消费 `aim-typing-events`，查会话成员 → 查 `aim:user_gateway:{member_id}` → 调 `gateway.PushTyping`
- GatewayRouter：按 `node_id` 路由 gRPC 请求到目标网关实例。节点来源有两条：静态配置（`GatewayRpcConf.Target` / `GatewayRpcConf.Nodes`）与 etcd 节点注册表（`GatewayNodeRegistry`，watch `aim/gateway/nodes/` 前缀，`node_id` → advertise addr）。注册表条目优先于同名静态条目；注册表未配置时行为与静态配置完全一致。

## 关键修复：PresenceConsumer 推送寻址

**Bug 背景**：`PushPresenceReq` 最初只有 `user_id`（状态变更者的 userId），`GatewayServer.PushPresence` 用 `req.UserId` 查 Manager 连接。由于状态变更者本人不在目标好友的网关节点上，推送永远到达不了目标客户端。

**根因**：proto 缺少区分"谁变了状态"和"推送给谁"这两个语义的字段。

**修复**：
1. `PushPresenceReq` 新增 `target_user_id` 字段（proto 字段号 4）
2. `PresenceConsumer` 遍历好友时，对每个 `friendID` 设置 `TargetUserId = friendID`
3. `GatewayServer.PushPresence` 改用 `TargetUserId` 查连接；兼容 `TargetUserId == 0`（旧版 caller）时回退到 `UserId`

**测试覆盖**：新增 `TestGatewayServerPushPresenceFallbackToUserId` 验证回退路径。

## 投递消费契约（写入口已迁至 logic）

消息写入口是 logic 的 `MessageService.IngestMessage`；core 只做投递扩散：

1. `DeliveryConsumer` 消费 `aim-message-transfer`（FIFO，Key/MessageGroup = `conversation_id`）。
2. 调 logic `ConversationService.GetConversationMembers` 取成员快照与 `conversation_type`（logic 不可达时退回只投递 sender）。
3. 补 `SenderInfo`（logic `UserService.GetUserInfo`）。
4. `push.PartitionMembers` 调用一次 `PresenceStore.GetUserGatewayNodesBatch` 解析全部成员的网关节点（单次 Redis Pipeline，L1 命中免网络）：有节点的成员按 node 分组，映射为空的成员收集为离线列表（presence 错误导致消费返回错误并重投）。
5. 按目标 node 发布 `aim-gateway-push`（`PushProducerConf`，group `aim-core-push`，tag = node id），每条消息体为 `events.GatewayPushBatch{GatewayNodeID, Events}`：
   - `direct`：batch 内每个在线成员一条 `PushEvent`，`target_user_id` 为该成员（写扩散，每人一份拷贝）。
   - 其它（`group`）：batch 内一条共享 `PushEvent`，`member_ids` 填该 node 上的在线成员（读扩散，接收侧本地扇出）。
6. 离线成员（跳过发送者本人）每个发布一条 `events.OfflinePushEvent` 到 `aim-offline-push`（NORMAL，Key = `target_user_id`），等待后续推送服务接入。

`PushMessageReq.source_device_id` 仍透传发送设备，gateway 只跳过发送者本人的源设备，其余设备照常收到（多端同步）。

### 依赖方向

- aim-core → aim-logic（单向）：core 通过 gRPC 查询 logic 的好友/群组关系（Redis TTL 缓存），logic 不反向依赖 core
- aim-core → aim-gateway：core 通过 gRPC 调用 GatewayService 推送消息到客户端；当前客户端使用自定义 raw gRPC client，必须保留 unary client interceptor 注入 W3C trace metadata，避免绕过 go-zero zrpc tracing。

### 部署配置

- 服务注册：`app/core/rpc/core.go` 启动时 `zrpc.MustNewServer(c.RpcServerConf, ...)` 自动调用 `internal.NewRpcPubServer` 把 `Etcd.Key: core.rpc` + `ListenOn: 0.0.0.0:8080` 注册到 etcd（由 `figureOutListenOn` 自动把 `0.0.0.0` 解析为容器 IP / `POD_IP`）；`app/core/rpc/etc/core.yaml` 的 `Etcd` 块维护 `Hosts` / `Key` 两个字段。
- Docker Compose 配置：分层 Compose 通过 `${AIM_CONFIG_DIR:-../config/local}/core.yaml` 挂载到 `/app/etc/core.yaml`，本地默认配置副本位于 `deploy/config/local/core.yaml`；`app/core/rpc/etc/core.yaml` 保留给本地 `go run` / 单服务调试。Compose 内 `ListenOn` 为 `0.0.0.0:8080`，`Etcd.Hosts` 为 `[etcd:2379]`，`Etcd.Key` 为 `core.rpc`，业务缓存 Redis 使用 `CacheRedis.Addr: redis:6379`（不要命名为 `Redis`，该字段名会与 `zrpc.RpcServerConf.Redis` 冲突），RocketMQ 使用 `TransferProducerConf.Endpoint: rocketmq-proxy:8081`（group `aim-core-transfer`），`GatewayRpc.Target` 为 `aim-gateway:9091`，`LogicRpc` 通过 etcd 服务发现（`etcd://etcd:2379/logic.rpc`）。本地 dev overlay 映射主机端口 `8085:8080`（宿主机 8081 留给 RocketMQ gRPC proxy）。
- go-zero OTel/Tempo：`app/core/rpc/etc/core.yaml` 的 `Telemetry` 块使用 `Name: core.rpc`、`Batcher: otlphttp`、`Endpoint: tempo:4318`、`OtlpHttpPath: /v1/traces`，由 `zrpc.RpcServerConf` 自动接入 RPC tracing。
- 配置加载测试：`app/core/rpc/internal/config/config_test.go` 覆盖 `Telemetry`、`CacheRedis`、RocketMQ producer/consumer 和 Etcd client / `LogicRpc.Etcd.Key` / `AttachmentRpc.Etcd.Key` 配置。
- MQ tracing：`TransferLogic` 发布到 `aim-message-transfer` 的 JSON payload 包含 `traceparent`/`tracestate`；`DeliveryConsumer` 恢复 trace context 并创建 `core.rocketmq.delivery.consume` consumer span，然后用恢复后的 context 调用 GatewayService。

## 群管理系统消息投递（DeliveryConsumer）

群管理系统消息不再有独立消费者：logic 把 `events.TransferEvent`（`is_system=true`、`target_user_ids`）以事务消息发布到 `aim-conversation-events`，core 用 `DeliveryConsumer` 消费（`ConversationEventConsumerConf` 保留配置名与消费组），与用户消息共用同一个处理器：

1. 反序列化 `events.TransferEvent`，恢复 trace context，创建 `core.rocketmq.delivery.consume` span。
2. 会话查询失败时：有 `target_user_ids` 则按 `group` 降级推送，查询失败记入 span 并 `logc.Alert`；没有 `target_user_ids` 则没有任何可解析的收件人，投递失败。查询成功时同样用 `target_user_ids` 覆盖成员列表，为空则退回查到的成员。
3. 系统消息投递失败（会话查询、sender 查询、presence、任一发布）**不返回错误**：`Consume` 记录 span 错误与 `logc.Alert`，把原始 payload 封装成 `events.DeadLetterEnvelope`（`source_topic`/`group`/`key`/`body`/`error`/`failed_at` + trace）发布到 NORMAL topic `aim-dead-letter` 后返回 nil ACK。理由：`aim-conversation-events` 是 FIFO topic，返回错误会让该会话消息组的后续消息一直阻塞到 logic 恢复。DLQ 发布本身是 best-effort，失败只记 `logc.Errorf`，源消息照样 ACK。用户消息路径不变：失败返回错误由 broker 重投。
4. 系统消息不受 `FocusFanoutThreshold` / `GroupFanoutThreshold` 限制，始终推送完整正文（被移除/退群成员仍在 `target_user_ids` 中且无法拉时间线）；`PushEvent`/`OfflinePushEvent` 带 `is_system=true`，gateway `PushConsumer` 透传到 `PushMessagePayload.is_system`。
5. `TimelineConsumer` 跳过 `message_type=system` 的时间线事件，避免与完整正文推送重复。

旧 `ConversationEventConsumer` 已删除。事件格式与 `app/shared/events/transfer.go` 的 `TransferEvent` 一致（额外使用 `is_system` / `target_user_ids`），事务消息与 `event_journal`（`event_uid = conversation.event:<message_id>`）发布逻辑不变。`ConversationEventConsumerConf` 仍指向 `aim-conversation-events`。

## AttachmentParsedConsumer

### 概述

`AttachmentParsedConsumer` 消费 `aim-attachment-parsed` topic，将 data_parsing 解析完成的附件更新（缩略图、尺寸、时长等）以系统消息形式推送给会话所有成员。

实现位置：`app/core/rpc/internal/mqs/attachment_parsed_consumer.go`。

### 事件格式

```json
{
  "traceparent": "00-...",
  "tracestate": "",
  "file_id": "uuid",
  "kind": "image",
  "parse_status": "ready",
  "thumbnail_object_key": "attachments/derived/{file_id}/thumbnail.png",
  "thumbnail_file_id": "",
  "duration_ms": 0,
  "width": 1920,
  "height": 1080,
  "metadata": {"format": "png"},
  "error": "",
  "parsed_at": 1234567890
}
```

### 处理流程

1. 反序列化消息体，恢复 W3C trace context
2. 仅处理 `parse_status=ready` 的事件（失败事件暂不推送）
3. 调用 `AttachmentClient.GetFile` 获取完整文件信息（含 `conversation_id`、原始名称、mime 等）
4. 构建更新后的 `Content` JSON（schema=aim.attachment.v1，含缩略图、尺寸等）
5. 通过 `LogicConversationClient.GetConversationMembers` 查询会话所有成员
6. 生成 Snowflake 系统消息 ID
7. 遍历成员 → 查网关节点 → 通过 `GatewayClient.PushMessage` 推送（`is_system=true`）
8. 推送失败记录 span error 并返回错误（不 Ack，等待 broker 重投）

### 配置

`app/core/rpc/internal/config/config.go` 新增：

```go
type Config struct {
    // ... 现有字段 ...
    AttachmentParsedConsumerConf rocketmq.ConsumerConf `json:",optional"`
}
```

`app/core/rpc/etc/core.yaml`：

```yaml
AttachmentParsedConsumerConf:
  Name: core-attachment-parsed-consumer
  Endpoint: rocketmq-proxy:8081
  Group: aim-core-attachment-parsed
  Topic: aim-attachment-parsed
  Concurrency: 1
```

### 关键设计决策

- 消费端通过 `AttachmentClient.GetFile(user_id=0)` 获取文件元数据（利用 `OR f.status='uploaded'` 条件），避免在事件 payload 中冗余携带原始文件信息
- `message_type=event.Kind`（`image`/`video`/`audio`）使客户端能直接匹配到对应的附件消息类型
- `is_system=true` 标识为系统消息，客户端可据此与用户发送的原始消息区分展示
- 仅推送 `parse_status=ready` 的事件；失败事件依赖客户端通过 `GET /api/attachments/{id}` 轮询感知
- 推送消息中 `file_id` 保持不变，客户端可通过 `file_id` 匹配并原地更新已有附件消息的展示（缩略图、尺寸等）
## TimelineConsumer（大群游标推送）

- 消费 `aim-timeline-events`（NORMAL，logic 归档群消息后发布，事件自带 `seq` 与发送设备）。
- 用 `push.ConversationRecipients` 解析成员快照和会话类型，`push.WriteFanout` 为 true 时跳过（小群/单聊已由 `DeliveryConsumer` 写扩散）。
- 阈值以上发布一条 `PushEvent`：`TimelineCursor = event.Seq`、`Content` 为空、`MemberIDs` 为成员快照、`SourceDeviceID` 来自事件，供 gateway 跳过源设备。
- 发布失败返回 error 由 broker 重投；下游 gateway 只推游标，客户端按游标拉取，重复推送幂等。
