---
name: aim-proto-domain
description: aim 的 Protobuf 协议域。定义跨端/跨服务线缆协议。对应 `shared/proto` 目录。
---
# aim-proto-domain

## 如何使用

- 涉及协议规则与帧编号约定 -> `references/protocol-rules.md`
- 涉及 proto 代码生成 -> `references/protocol-rules.md`（生成命令在文末）

## 参考资料

- `references/protocol-rules.md`

## 最近变更
- 2026-12-24: OpenAPI 平台独立化。`logic.proto` 删除旧 `BotService`，新增 `OpenAPIBridgeService`（影子身份、安装/direct、消息、历史、成员、已读）；`auth.proto` 删除 `CreateBotCredential`；共享消息事件直接复用 `TransferEvent`，OpenAPI 仅新增独立消费组不新增 topic。
- 2026-12-22: 并帧信封。`ws.proto` 新增 `FRAME_TYPE_FRAME_BATCH (111)` 与 `FrameBatch{ repeated WsFrame frames = 1 }`；仅对握手协商子协议 `aim.batch` 的连接下发，信封 `seq=0` 无 `trace_id`，内层帧保留各自 `seq`/`trace_id`/payload。未协商客户端永不收到该帧。帧编号 111 属于网关→客户端高位区间，只追加不复用。
- 2026-12-21: 关注会话帧。`ws.proto` 客户端→网关新增 `FRAME_TYPE_FOCUS_CONVERSATION (6)` 与 `FocusConversationPayload.conversation_id (1)`：`>0` 正在查看该会话，`0` 已离开。服务端按设备写 Redis 带 TTL，不返回 SERVER_ACK。
- 2026-12-21: 帧间链路关联。`ws.proto` `WsFrame` 新增 `ref_trace_id`(8)，后续动作帧（ACK/READ_RECEIPT）据此归入被引用 trace；`PushMessagePayload` 新增 `origin_trace_id`(12)、`PushTimelineCursorPayload` 新增 `origin_trace_id`(7)、`gateway.proto` `PushMessageReq` 新增 `origin_trace_id`(14)，承载消息原始发送 trace。网关 `ws.write_frame` span 增加 `ws.frame_seq` 及 payload 身份属性，`ws.handle_send_message` 增加 `ws.client_msg_id`/`ws.message_id`，实现 c→s 与 s→c 帧在同一 trace 内双向配对。
- 2026-12-20: WS 帧链路追踪。`ws.proto` `WsFrame` 新增 `traceparent`(5)、`tracestate`(6)、`trace_id`(7)：请求帧可携带 W3C trace context，网关提取后把每帧 span 挂到客户端 trace 下继续向 gRPC/MQ 传播；响应/推送帧回写产生该帧的 `trace_id`。网关所有帧 span 带 `ws.connection_id`/`ws.client_seq`/`ws.client_trace_id` 用于按连接聚合长连接上的帧。缺失 `traceparent` 时保持每帧独立 root trace 的旧行为。
- 2026-12-19: 群聊时间线游标。`ws.proto` 新增 `FRAME_TYPE_PUSH_TIMELINE_CURSOR (110)` 与 `PushTimelineCursorPayload`（conversation_id、timeline_cursor、message_id、sender_id、message_type、sent_at；`timeline_cursor` 单位是每会话 `seq`，不是已读游标）。`logic.proto` 新增 `ConversationService.GetConversationTimeline` 及 `GetConversationTimelineReq/Resp`（after_cursor、limit、messages、next_cursor、latest_cursor、has_more），`MessageItem` 新增 `seq=12`，`ConversationResponse` 新增 `timeline_cursor=9`。
- 2026-11-05: 消息写入口从 core 迁到 logic。`core.proto` 删除 `TransferService`/`TransferReq`/`TransferResp`（`core.proto` 暂无服务，`app/core/rpc/pb` 只有描述符）；`logic.proto` 新增 `MessageService.IngestMessage`（请求字段与原 `TransferReq` 一致，返回 `message_id`/`client_msg_id`/`accepted_at`）。推送侧新增 `action=aim-gateway-push`（FIFO）与 `events.PushEvent`（`target_user_id` 写扩散 / `member_ids` 读扩散互斥）。


- 2026-06-02: 限流从 core 上提到 gateway。core 删除 `TransferQuotaConf` 与 `TransferLogic.checkQuota`;gateway 新增 `app/gateway/api/internal/middleware.RateLimitMiddleware` 与 `BotRateLimitMiddleware`,共享 `app/shared/quota.QuotaStore`,命名空间 `aim:gateway:quota` (人类 / key = `<deviceID>:<userID>`) 与 `aim:gateway:quota:bot` (Bot / 单维 `tokenID`)。WebSocket `handleSendMessage` 在调 `logic.MessageService.IngestMessage` 前手动限流,命中时通过 `ServerAckPayload` 返回 `ACK_STATUS_REJECTED + CodeRateLimit`。详见 `references/protocol-rules.md` §速率限流。

- 2026-05-24: 协议层 name 快照统一。`logic.proto` 新增字段：`ConversationResponse.display_name`(9)、`MemberDetailItem.display_name`(6)、`SenderInfo.display_name`(3)、`MessageReadDetailItem.display_name`(8)、`ReadStateItem.email`(4)/`avatar`(5)/`display_name`(6)、`MessageItem.is_system`(11)。`ws.proto` `SenderInfo` 新增 `display_name`(3)。`gateway.proto` `SenderInfo` 新增 `display_name`(3)。`GetConversationMembersDetail` SQL 新增 `ui.nickname AS display_name`。
- 2026-05-23: @ 提及返回链路：`logic.MessageItem.mentions`（9）、`ws.PushMessagePayload.mentions`（11）；历史与 WS 推送均返回十进制用户 ID 字符串列表。
- 2026-05-23: 后端 proto 实现差距修复。`logic.proto` `GetConversationMembersResp` 新增 `conversation_type`（字段号 3），core delivery/conversation_event consumer 不再硬编码 `"direct"`；`gateway.proto` 新增 `PushNotification(PushNotificationReq) returns (PushNotificationResp)`，对接 ws `FRAME_TYPE_PUSH_NOTIFICATION` 生产链路；`gateway.proto` `PushMessageReq.conversation_type` 注释统一为 `direct/group`。core Transfer 现把 mentions 解析为 int64 后传入 `CheckMessagePermissionReq`，并新增 Redis 滑动窗口限流（`TransferQuotaConf`）。
- 2026-05-23: 已读回执后端链路落地。`ws.proto` 新增 `FRAME_TYPE_PUSH_READ_RECEIPT (109)` 与 `PushReadReceiptPayload`；`gateway.proto` 新增 `PushReadReceipt(PushReadReceiptReq) returns (PushReadReceiptResp)`；`logic.proto` `ConversationService` 新增 `UpdateReadReceipt` / `ListConversationReadStates` 两个 RPC，`GetConversationHistoryResp` 追加 `repeated ReadStateItem read_states`。详见 `references/protocol-rules.md` §已读回执链路。
- 2026-05-22: `ws.proto` PushMessagePayload 新增 `is_system`（字段号 9），标识群变更系统消息；`gateway.proto` PushMessageReq 新增 `is_system`（字段号 11），core `DeliveryConsumer` 消费系统消息事件时经 `PushEvent.IsSystem` 设为 true。参见 `references/protocol-rules.md` §群变更系统消息。
- 2026-05-22: `gateway.proto` 新增 `PushTyping` RPC（`PushTypingReq`/`PushTypingResp`），用于 core `TypingConsumer` 向目标用户网关推送输入状态；字段号 1-4 对应 target_user_id/from_user_id/conversation_id/timestamp。
- 2026-05-22: `PushPresenceReq` 新增 `target_user_id`（字段号 4），解决在线状态/输入中推送无法到达客户端的问题。`PushPresence` 兼容 `target_user_id == 0` 时回退到 `user_id` 寻址。参见 `references/protocol-rules.md` §向后兼容规则。
- 2026-05-20: 从 shared/proto/AGENTS.md 迁移