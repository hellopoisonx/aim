# 协议规则

## 概览

`shared/proto` 定义 AIM 的跨端/跨服务线缆协议。这里不是业务实现目录，只放 `.proto` 和生成的 Go 代码；生成文件不要手改。

## 结构

```text
shared/proto/
├── ws/ws.proto              # WebSocket 二进制帧协议，gateway 与客户端共用
└── gateway/gateway.proto    # Core 调 GatewayService 的推送/踢下线/drain RPC
```

## 协议规则

### 字段约定

- `PushMessageReq` 字段号：
  - `1` = `message_id`
  - `2` = `conversation_id`
  - `3` = `conversation_type`
  - `4` = `message_type`
  - `5` = `content`
  - `6` = `sender_id`
  - `7` = `sent_at`
  - `8` = `client_msg_id`
  - `9` = `mentions`
  - `10` = `target_user_id`（接收推送的目标用户）
  - `11` = `is_system`
  - `12` = `sender_info`
  - `13` = `source_device_id`（普通消息原始发送设备 ID，仅用于 gateway 跳过发送端设备，不透传 WS）
- `PushPresenceReq` 字段号：
  - `1` = `user_id`（状态变更者）
  - `2` = `status`（online/offline）
  - `3` = `updated_at`
  - `4` = `target_user_id`（接收推送的目标用户；未设置时网关回退用 `user_id` 寻址）
- `PushTypingReq` 字段号：
  - `1` = `target_user_id`
  - `2` = `from_user_id`
  - `3` = `conversation_id`
  - `4` = `timestamp`
- `PushReadReceiptReq` 字段号：
  - `1` = `target_user_id`
  - `2` = `conversation_id`
  - `3` = `from_user_id`（推进游标的成员）
  - `4` = `last_read_message_id`
  - `5` = `updated_at`（毫秒）
- `ws.FrameType` 枚举：客户端→网关使用 `FRAME_TYPE_READ_RECEIPT (4)`；网关→客户端使用 `FRAME_TYPE_PUSH_READ_RECEIPT (109)`。`ReadReceiptPayload` 字段为 `conversation_id`、`last_msg_id`；`PushReadReceiptPayload` 字段为 `conversation_id`、`user_id`、`last_read_message_id`、`updated_at`。
- `ws.FrameType` 客户端→网关追加 `FRAME_TYPE_FOCUS_CONVERSATION (6)`，payload `FocusConversationPayload.conversation_id (1)`：`>0` 表示正在查看该会话，`0` 表示已离开。服务端按设备写 Redis 并带 TTL，不返回 `SERVER_ACK`。

### WS 帧链路追踪字段

- `WsFrame` 字段：`5 = traceparent`、`6 = tracestate`、`7 = trace_id`、`8 = ref_trace_id`。
- 客户端 → 网关：请求帧可携带 W3C `traceparent` / `tracestate`；网关据此把该帧 span 挂到客户端 trace 下并继续向下游传播。缺失或非法时退化为每帧独立 root trace。
- `WsFrame.ref_trace_id`（客户端 → 网关）：后续动作帧引用已有链路（ACK 引用被确认推送帧的 `trace_id`、READ_RECEIPT 引用消息的 `origin_trace_id`）。网关优先把本帧归入被引用 trace（优先于 `traceparent`），使「发送 → 推送 → ACK/已读」同一 trace、可双向查询；缺失或非法时回退到 `traceparent` / 新 trace。
- 网关 → 客户端：响应/推送帧回写产生该帧的 `trace_id`；客户端在请求帧中填入的 `trace_id` 只作为 `ws.client_trace_id` 属性记录，网关回写时使用自身 trace id。
- 推送 payload 带 `origin_trace_id`：`ws.PushMessagePayload.origin_trace_id = 12`、`ws.PushTimelineCursorPayload.origin_trace_id = 7`、`gateway.PushMessageReq.origin_trace_id = 14`，由 core 消费链路按消息原始 trace 写入，客户端用于 `message_id → origin_trace_id` 映射并在后续帧回引。
- 网关帧 span 统一带 `ws.connection_id`（连接级稳定 id）、`ws.client_seq`、`ws.client_trace_id`、`ws.ref_trace_id`，用于按连接聚合长连接上的所有帧；`ws.write_frame` 带 `ws.frame_seq` 及推送 payload 身份（`ws.message_id` / `ws.client_msg_id` / `ws.conversation_id`），`ws.handle_client_ack` 带 `ws.ack_seq` 与写帧 span 的 `ws.frame_seq` 对应。
- 不要用 `trace_id` 字段替代 `WsFrame.seq` / `client_msg_id` 做业务幂等或 ACK 关联。

### 并帧信封与子协议
- `FRAME_TYPE_FRAME_BATCH (111)`（网关 → 客户端，高编号区间只追加不复用）payload 为 `FrameBatch{ repeated WsFrame frames = 1 }`。
- 仅在客户端 `/ws` 握手提供 `Sec-WebSocket-Protocol: aim.batch` 且网关回选该子协议时下发；未协商连接永远一帧一个消息（会丢弃未知帧类型，不能给他们发信封）。
- 信封自身 `seq=0`、无 `trace_id`，不参与 ACK/pending/重放；内层每条 `WsFrame` 与普通服务端帧完全一致，各自持有 `seq`/`trace_id`/payload，客户端按 `frames` 顺序逐条处理。
- 若要在信封上加字段，只能追加新字段号；不要把信封做成承载业务语义的聚合帧（例如压缩或合并 payload）。

### 向后兼容规则

- 服务端 `PushPresence` 收到 `target_user_id == 0` 时，自动回退到 `user_id` 寻址连接，保证旧版 caller（未设置 `target_user_id` 的 core 部署）行为不变。

### 已读回执链路

- 入站：客户端发送 `FRAME_TYPE_READ_RECEIPT`（带 `conversation_id / last_msg_id`），网关 handler 在 `app/gateway/api/internal/handler/ws/ws_handler.go::handleReadReceipt` 调用 `logic.ConversationService.UpdateReadReceipt` upsert 游标，并将 `readReceiptEvent` 推到 RocketMQ 主题 `aim-read-receipt-events`（key=`conversation_id`）。
- 出站：core 的 `ReadReceiptConsumer` 消费该主题，按 `GetConversationMembers` 拿到会话成员后，向除发送者外的成员所在网关节点调用 `gateway.GatewayService.PushReadReceipt`；网关收到后通过 `FRAME_TYPE_PUSH_READ_RECEIPT` 推给目标用户的所有连接。
- 历史接口：`ConversationService.GetConversationHistory` 在返回消息列表的同时附带 `repeated ReadStateItem read_states`，客户端可据此渲染“谁已读到哪条”。

### @ 提及（mentions）

- 发送：`SendMessagePayload.mentions`（字段号 5）为十进制用户 ID 字符串列表；core `Transfer` 转 `int64` 后做权限校验并写入 `messages.mentions` JSONB。
- 历史：`logic.MessageItem.mentions`（字段号 9）、`gateway.api MessageItem.mentions` 返回同格式字符串列表。
- 推送：`PushMessagePayload.mentions`（字段号 11）、`gateway.PushMessageReq.mentions`（字段号 9）透传；Desktop 用 `mentions` 渲染「提及」行，正文中的 `@昵称` 由客户端在发送时写入。

### 群变更系统消息

- `PushMessagePayload.is_system`（字段号 9）：`true` 表示群变更系统消息（member_joined, member_left, member_removed, group_renamed, group_dismissed, group_avatar_changed）。前端据此区分展示。
- `PushMessageReq.is_system`（字段号 11）：core `DeliveryConsumer` 消费 `aim-conversation-events` 的系统消息事件并通过 `PushEvent.IsSystem` 透传为 `true`。
- `sender_id=0`、`message_type="system"` 标识系统消息，与普通用户消息区分。

### conversation_type 规约

- 全栈合法值：`direct`（双人会话）、`group`（群聊），与 `logic.conversations.conversation_type` 列对齐。
- `gateway.proto` 与 `ws.proto` 历史注释中的 `single/group` 已废弃，应只写 `direct/group`。
- 透传链路：`logic.GetConversationMembersResp.conversation_type` -> core delivery / conversation_event consumer -> `gateway.PushMessageReq.conversation_type` -> `ws.PushMessagePayload.conversation_type`。
- core 在 logic 不可达时（fallback 到仅推送给发送者）允许 `conversation_type` 为空字符串；客户端必须能容忍空值。

### 系统通知推送

- gRPC：`gateway.GatewayService.PushNotification(PushNotificationReq) returns (PushNotificationResp)`。
- 字段号：`1` = `target_user_id`（0 表示广播本节点所有连接）、`2` = `notification_type`、`3` = `title`、`4` = `body`、`5` = `related_id`。
- WS：`FRAME_TYPE_PUSH_NOTIFICATION (103)` + `PushNotificationPayload`。
- 调用方：业务（公告 / 维护 / 强制升级）通过 core `GatewayPusher.PushNotification`（或 `GatewayRouter.PushNotificationToNode`）调用网关；网关查找目标用户连接并写帧。

### 速率限流
- 限流收敛在 gateway 一层,不再在 core/logic 重复实现。
- gateway 人类路径:`RateLimitMiddleware` 挂载在 `AuthMiddleware` 之后,对所有受 `Auth` 保护的 REST 路由生效,key 命名空间 `aim:gateway:quota`,key 形如 `aim:gateway:quota:<deviceID>:<userID>`(空 device 渲染为 `unknown`)。
- gateway Bot 路径:`BotRateLimitMiddleware` 仅对 `/api/bot/v1/messages` 生效,key 命名空间 `aim:gateway:quota:bot`,key 形如 `aim:gateway:quota:bot:<tokenID>`(单维 TokenID)。
- 配置:`RateLimitQuotaConf{ WindowSeconds, MaxRequests }`(人类 / Bot 独立配置)。`MaxRequests <= 0` 关闭限流(store 置 nil,middleware 自动放行)。
- WebSocket 路径:`/ws` 不走中间件;`handleSendMessage` 在调 `logic.MessageService.IngestMessage` 之前手动 `AllowPair(deviceID, userID)`,命中时通过 `ServerAckPayload` 返回 `ACK_STATUS_REJECTED + CodeRateLimit`。其它 WS 帧(HEARTBEAT/TYPING/READ_RECEIPT)不限流。
- 命中限流时返回 `errorx.CodeRateLimit (42900)` -> HTTP 429 / ws `ServerAckPayload` `ACK_STATUS_REJECTED`。
- Redis 故障时 fail-open(仅记录日志),保证消息可用性优先。
- 历史 key:`aim:transfer:quota:*`(core 旧)/ `aim:logic:quota:*`(logic dead code 已删) 会随原 TTL 自然过期;如需立即释放可 `redis-cli --scan --pattern 'aim:transfer:quota:*' | xargs redis-cli DEL`。
## 一般规则

- WebSocket 只使用 Protobuf binary frame；不要新增 JSON/text frame 协议。
- `WsFrame.seq` 用于请求/ACK 关联；客户端发消息必须带稳定 `client_msg_id` 以支持重试和幂等。
- `FrameType` 编号保持区间语义：客户端到网关使用低编号，网关到客户端推送/ACK 使用高编号；新增值只追加，不复用旧编号。
- Proto 字段号一旦发布不得改含义；废弃字段保留编号和注释，不删除后复用。
- `gateway.proto` 的 `GatewayService` 由 gateway 实现，core 调用；不要让 logic 反向依赖 core/gateway 内部包。

## 生成

```bash
# WS/Gateway 共享 proto：在仓库根执行
protoc --go_out=. shared/proto/ws/ws.proto
protoc --go_out=. --go-grpc_out=. shared/proto/gateway/gateway.proto
```

若生成路径出现 `shared/proto/gateway` 与 `shared/proto/gateway/pb` 双份输出，先检查 `go_package`，不要手工改生成文件内容来修。

## 修改检查

```bash
go test ./app/gateway/api/internal/ws/... ./app/core/...
go build ./...
```