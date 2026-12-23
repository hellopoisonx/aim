# AIM Gateway WebSocket 帧协议

本文总结当前 gateway 暴露给客户端的 WebSocket 协议。REST API 见 [`docs/api/gateway-openapi.yaml`](api/gateway-openapi.yaml)，协议源文件见 [`shared/proto/ws/ws.proto`](../shared/proto/ws/ws.proto)。

## 1. 连接入口与鉴权

- URL：`GET /ws`
- 协议：WebSocket binary message，只传 Protobuf 二进制帧，不支持 JSON/text frame。
- 鉴权：握手请求必须携带 HTTP Header：

  ```http
  Authorization: Bearer <access_token>
  ```

- gateway 只接受 Header token，不接受 `?token=...`，避免 JWT 泄露到日志、浏览器历史或代理记录。
- 握手前鉴权失败时，不升级 WebSocket，直接返回 HTTP 401 JSON（与 REST 同一错误封装，`code` 为 auth sentinel）：

  ```json
  { "code": 1004, "msg": "missing token", "body": null }
  ```

  `1004` 表示 token 缺失/格式错误/无效，`1005` 表示 token 过期；两种都是 HTTP 401。

- 连接身份来自 access token claims：`user_id` 与 `device_id`。同一 gateway 节点内同一个 `(user_id, device_id)` 只能存在一个活跃连接；重复注册会被拒绝并关闭新连接。
- 当前配置默认值（见 `app/gateway/api/internal/config/config.go` 与 `app/gateway/api/etc/gateway-api.yaml`）：
  - `WebSocket.MaxMsgSize`: `32768` bytes（服务端 `SetReadLimit` 使用该值）
  - 写帧超时：`5s`
  - 建议客户端心跳间隔：`20s~30s`；当前配置 `HeartbeatInterv=30`
  - Redis presence TTL：`45s`
  - 服务端 stale connection 扫描阈值：`60s`
  - token 过期重连宽限：`30s`

## 2. 通用帧格式

所有 WebSocket message 都是 `WsFrame` 的 Protobuf binary 编码。`payload` 字段再承载对应帧类型的 Payload Protobuf binary。

```protobuf
message WsFrame {
  FrameType type = 1;     // 帧类型
  int64 seq = 2;          // 序列号
  bytes payload = 3;      // 按 type 反序列化
  int64 timestamp = 4;    // Unix milliseconds
  string traceparent = 5;  // W3C traceparent（客户端 → 网关请求帧可选携带）
  string tracestate = 6;   // W3C tracestate
  string trace_id = 7;     // 链路 id：响应/推送帧由网关回写；请求帧可由客户端填入自有值
  string ref_trace_id = 8; // 客户端 → 网关：本帧引用的已有 trace（ACK/已读回执等）
}
```

### 2.1 序列号规则

- 客户端发送帧时维护单调递增 `seq`。
- `FRAME_TYPE_SERVER_ACK` 的 `ServerAckPayload.ack_seq` 必须匹配被确认的客户端帧 `seq`。
- 客户端可通过 `FRAME_TYPE_ACK` 的 `ClientAckPayload.ack_seq` 确认已处理的服务端可重放推送帧；不要用 `SERVER_ACK`、`TOKEN_EXPIRED`、`RECONNECT` 等非 pending/control 帧推进该游标。
- 当前实现细节：
  - WebSocket handler 主动写出的 `SERVER_ACK` / `TOKEN_EXPIRED` 使用服务端本地单调 `seq`。
  - 通过内部 `GatewayService` gRPC 写出的推送帧会先以 `seq=0` 作为“待分配”哨兵，实际写出前由 per-connection writer 补齐为正数；客户端仍应兼容历史版本或异常实现中的 `seq=0`，可只对 `seq>0` 的服务端帧发送 `FRAME_TYPE_ACK`。
  - gateway 维护 per-connection `LastAckedSeq` 与短 TTL L1 pending 队列；客户端 `FRAME_TYPE_ACK.ack_seq` 或 `HeartbeatPayload.last_seq` 会推进该游标并清理已确认 pending 帧。该游标面向服务端白名单 pending 推送帧，客户端不要用心跳 ACK 等非 pending 帧的 `seq` 越过尚未处理的 pending 帧。

### 2.2 链路追踪

- 网关为每个收到的帧建立独立的 `ws.handle_frame` span（按帧类型再建 `ws.handle_send_message` / `ws.handle_typing` / `ws.handle_read_receipt` / `ws.handle_heartbeat` / `ws.handle_client_ack` 子 span），写回帧时建 `ws.write_frame` span。`/ws` 握手 HTTP span 不参与父子关系，连接建立后即被 detach。
- 请求帧可选携带 W3C `traceparent` / `tracestate`：网关提取后把该帧的 span 挂到客户端 trace 下，下游 gRPC / RocketMQ 继续沿用同一 trace。格式非法或缺失时忽略，该帧自成 root trace（兼容旧客户端）。
- 网关在响应帧与推送帧上回写产生该帧的 `trace_id`；客户端可将它写入日志或与自身请求记录对齐。请求帧里的 `trace_id` 由客户端自行填写，网关只读取并以 `ws.client_trace_id` 属性记录，不覆盖。
- 所有帧 span 统一带 `ws.connection_id`（连接级唯一 id，跨帧稳定）、`ws.client_seq`（客户端帧 `seq`）与 `ws.client_trace_id`（客户端填入的 `trace_id`，若有），用于在 Tempo 中按连接聚合一条长连接的全部帧。
- 采样：网关使用 go-zero 的 `ParentBased` 采样器，客户端 `traceparent` 的 sampled flag 决定该帧链路是否记录。

#### 帧间关联（ref_trace_id 与 origin_trace_id）

- `WsFrame.ref_trace_id`（客户端 → 网关）：后续动作帧可声明自己引用的已有链路，例如：
  - `FRAME_TYPE_ACK` 引用被确认推送帧的 `trace_id`；
  - `FRAME_TYPE_READ_RECEIPT` 引用 `last_read_message_id` 对应消息的 `origin_trace_id`。
- 网关优先按 `ref_trace_id` 把本帧归入被引用的 trace（优先于 `traceparent`），为其中一个占位父 span；因此一次「发送 → 推送 → 接收端 ACK/已读」属于**同一个 `trace_id`**，任意一帧的 `trace_id` 都能查到整条因果链，且能双向找到对应帧。`ref_trace_id` 缺失或格式非法时回退到 `traceparent` / 新 root trace。
- 推送 payload 带 `origin_trace_id`：`PushMessagePayload.origin_trace_id`（12）与 `PushTimelineCursorPayload.origin_trace_id`（7）为消息原始发送帧所在 trace。即使推送在其它 trace 重放，客户端仍可用它把 `message_id → origin_trace_id` 持久化，并在后续 `READ_RECEIPT` 中作为 `ref_trace_id` 回引。
- 帧对应的 span 属性（用于在 trace 内配对两个方向）：
  - `ws.connection_id`：连接级唯一 id；`ws.client_seq`：客户端帧 `seq`；`ws.client_trace_id`：客户端自填的 `trace_id`；`ws.ref_trace_id`：本帧引用的 trace。
  - `ws.write_frame` span 额外带 `ws.frame_seq`（服务端分配的帧 `seq`）与 payload 身份（`ws.message_id` / `ws.client_msg_id` / `ws.conversation_id` / `ws.timeline_cursor` 等）。
  - `ws.handle_send_message` 带 `ws.client_msg_id` 与入库后的 `ws.message_id`；`ws.handle_client_ack` 带 `ws.ack_seq`（= 被确认服务端帧的 `seq`，与写该帧 span 的 `ws.frame_seq` 对应）。
  - 查询示例：从 c→s 帧的 trace 找到 `ws.write_frame`（`ws.message_id` 匹配推送 `ws.message_id`，`ws.client_seq` 匹配直连响应的请求 seq）；从 s→c 帧的 `trace_id` 查到同一 trace 内的 `ws.handle_frame` / `ws.handle_send_message`（`ws.client_seq` / `ws.client_msg_id` 对应 c→s 帧）。

## 3. 帧类型总览

### 3.1 客户端 → Gateway

| enum | 编号 | Payload | 是否返回 `SERVER_ACK` | 说明 |
|---|---:|---|---|---|
| `FRAME_TYPE_SEND_MESSAGE` | 1 | `SendMessagePayload` | 是 | 发送聊天消息，经 gateway 调 core `Transfer`。 |
| `FRAME_TYPE_HEARTBEAT` | 2 | `HeartbeatPayload` | 是 | 心跳保活，续约 presence TTL。 |
| `FRAME_TYPE_TYPING` | 3 | `TypingPayload` | 仅拒绝时 | 输入状态，校验会话成员后 best-effort 发布 RocketMQ 并本节点即时 fan-out。 |
| `FRAME_TYPE_READ_RECEIPT` | 4 | `ReadReceiptPayload` | 是 | 已读回执，持久化已读游标并 fan-out。 |
| `FRAME_TYPE_ACK` | 5 | `ClientAckPayload` | 否 | 客户端确认收到服务端推送。 |
| `FRAME_TYPE_FOCUS_CONVERSATION` | 6 | `FocusConversationPayload` | 否 | 上报当前正在查看的会话（细粒度在线状态），按设备写入 Redis 并带 TTL；见 §4.5.1。 |

### 3.2 Gateway → 客户端

| enum | 编号 | Payload | 说明 |
|---|---:|---|---|
| `FRAME_TYPE_PUSH_MESSAGE` | 101 | `PushMessagePayload` | 推送聊天消息。 |
| `FRAME_TYPE_PUSH_PRESENCE` | 102 | `PushPresencePayload` | 推送好友在线状态变更。 |
| `FRAME_TYPE_PUSH_NOTIFICATION` | 103 | `PushNotificationPayload` | 推送系统通知。 |
| `FRAME_TYPE_PUSH_TYPING` | 104 | `PushTypingPayload` | 推送输入状态。 |
| `FRAME_TYPE_RECONNECT` | 105 | `ReconnectPayload` | 节点 drain，要求客户端重连。 |
| `FRAME_TYPE_SERVER_ACK` | 106 | `ServerAckPayload` | 服务端确认客户端帧。 |
| `FRAME_TYPE_TOKEN_EXPIRED` | 107 | `TokenExpiredPayload` | access token 已过期，随后关闭连接。 |
| `FRAME_TYPE_PUSH_FRIEND_APPLICATION` | 108 | `PushFriendApplicationPayload` | 推送好友申请状态/通知。 |
| `FRAME_TYPE_PUSH_READ_RECEIPT` | 109 | `PushReadReceiptPayload` | 推送已读游标更新。 |
| `FRAME_TYPE_PUSH_TIMELINE_CURSOR` | 110 | `PushTimelineCursorPayload` | 大群时间线游标：有新消息，客户端按游标拉取正文。 |
| `FRAME_TYPE_FRAME_BATCH` | 111 | `FrameBatch` | 并帧信封：仅对协商了 `aim.batch` 子协议的连接发送，内层是若干条完整 `WsFrame`。 |

### 3.3 轻量 pending 队列建议

轻量 pending 指短 TTL、有限容量的临时缓冲/待处理队列，用于降低在线抖动或 UI 处理窗口内的丢帧影响。它不是权威数据源：客户端重连后仍必须通过历史、presence 快照、read states 或业务列表快照校准最终状态。

| 服务端帧 | 是否建议进入 pending | 合并与最终校准策略 |
|---|---|---|
| `FRAME_TYPE_PUSH_MESSAGE` | 是 | 按 `message_id` 去重；发送方还可用 `client_msg_id` 合并本地 sending 记录。断线/重连后最终以 `GET /api/conversations/history/:id` 为准；附件解析更新若复用该帧，只触发对应消息刷新，不覆盖 history 权威结果。 |
| `FRAME_TYPE_PUSH_NOTIFICATION` | 是 | 低容量、短 TTL 保存；如后续存在通知中心/配置快照接口，最终以对应 REST 快照为准。无持久通知中心时 pending 仅降低在线抖动丢失概率。 |
| `FRAME_TYPE_PUSH_FRIEND_APPLICATION` | 是 | 按好友关系双方与 `updated_at` 合并最新状态；收到后可先更新红点/入口，再刷新好友申请列表或好友列表确认最终状态。 |
| `FRAME_TYPE_PUSH_READ_RECEIPT` | 是 | 按 `(conversation_id, user_id)` 合并，只保留最大 `last_read_message_id` 与最新 `updated_at`；最终以历史接口返回的 `read_states` / `read_details` 校准。 |
| `FRAME_TYPE_PUSH_TIMELINE_CURSOR` | 是 | 按 `conversation_id` 取最大 `timeline_cursor`；本地游标只前进不后退。收到后调用 `GET /api/conversations/timeline/:id?after_cursor=<本地游标>` 拉取正文。 |
| `FRAME_TYPE_PUSH_TYPING` | 否 | 输入状态是瞬时 UI 信号，客户端按超时自动清除即可，不做重放。 |
| `FRAME_TYPE_PUSH_PRESENCE` | 否 | presence 变化不做 pending；建连/重连后直接拉 `GET /api/presence/friends` 快照覆盖本地状态。 |
| `FRAME_TYPE_RECONNECT` | 否 | 连接控制帧，只驱动当前连接迁移；错过后由连接关闭/重连状态机兜底，重放没有意义。 |
| `FRAME_TYPE_TOKEN_EXPIRED` | 否 | 连接控制帧；客户端应以 close code、token 过期时间和 refresh 流程处理，不做 pending。 |
| `FRAME_TYPE_SERVER_ACK` | 否 | 它确认客户端上行帧，不属于服务端推送 pending；客户端发送消息的 pending 由 `client_msg_id`、重试和历史拉取兜底。 |

服务端已实现基于 L1 内存缓存的 per-connection pending 窗口：只对白名单帧（`PUSH_MESSAGE`、`PUSH_NOTIFICATION`、`PUSH_FRIEND_APPLICATION`、`PUSH_READ_RECEIPT`、`PUSH_TIMELINE_CURSOR`）启用，默认每连接最多 128 帧、TTL 5 分钟；只保存已由 writer 分配正数 `seq` 且成功写出的帧。`FRAME_TYPE_FRAME_BATCH` 信封本身不进入 pending、不参与 ACK，pending 以内层每条 `WsFrame` 为单位。客户端心跳携带 `last_seq` 时，gateway 先推进 `LastAckedSeq` 并清理 `seq <= last_seq` 的 pending，再返回心跳 `SERVER_ACK`，随后用原始 `seq` 补发 `seq > last_seq` 的白名单帧。客户端计算 `last_seq` 时只应基于已处理的白名单 pending 推送帧，不能因为先收到心跳 ACK 就跳过尚未处理的 replay 帧。该机制不跨断线/重连持久化，离线或重连后的最终状态仍以 REST 历史/快照接口为准。

## 4. Payload 结构

### 4.1 客户端发送消息：`SendMessagePayload`

```protobuf
message SendMessagePayload {
  int64 conversation_id = 1;
  string message_type = 2;
  string content = 3;
  string client_msg_id = 4;
  repeated string mentions = 5;
}
```

| 字段 | 说明 |
|---|---|
| `conversation_id` | 目标会话 ID。 |
| `message_type` | 业务消息类型，如 `text` / `image` / `file` / `system` 或扩展类型。客户端普通发送通常不要使用 `system`。 |
| `content` | 消息内容。`text` 为纯文本；附件类通常为 JSON 字符串，建议遵循 `aim.attachment.v1` 内容 schema。 |
| `client_msg_id` | 客户端幂等 ID，建议 UUID；重试必须复用同一个值。 |
| `mentions` | 被 @ 用户 ID 的十进制字符串列表。 |

处理结果通过 `FRAME_TYPE_SERVER_ACK` 返回。

### 4.2 心跳：`HeartbeatPayload`

```protobuf
message HeartbeatPayload {
  int64 last_seq = 1;
}
```

- `last_seq` 表示客户端已连续处理的最大白名单 pending 推送帧序列号；客户端应填写已处理的最大可重放服务端推送 `seq`，不能用存在空洞的“最新收到 seq”或非 pending/control 帧 `seq` 越过未处理帧。
- 服务端收到心跳后：
  1. 更新连接 `LastSeen`。
  2. 续约 Redis presence / user_gateway TTL。
  3. 用 `last_seq` 推进连接 `LastAckedSeq`，并清理 `seq <= last_seq` 的 pending 帧。
  4. 返回心跳 `SERVER_ACK`。
  5. 从 L1 pending 队列补发 `seq > last_seq` 的白名单服务端推送帧。

### 4.3 输入状态：`TypingPayload`

```protobuf
message TypingPayload {
  int64 conversation_id = 1;
}
```

- gateway 收到后先校验发送者是该会话成员；非成员收到 `SERVER_ACK`（`ACK_STATUS_REJECTED`，code `40300`），且不发布事件。
- 校验通过后发布 `aim-typing-events`（key=`conversation_id`），并对本节点在线成员做即时 fan-out。
- core 的 TypingConsumer 会跨节点查询会话成员并推送 `PushTypingPayload`。
- 校验通过时不返回 `SERVER_ACK`，仅拒绝时返回。
- 客户端建议：输入中事件按约 `2.5s` 节流发送；收到 `PUSH_TYPING` 后约 `4s` 未再次收到则清除 UI 状态。

### 4.4 已读回执：`ReadReceiptPayload`

```protobuf
message ReadReceiptPayload {
  int64 conversation_id = 1;
  int64 last_read_message_id = 2;
}
```

- `last_read_message_id` 表示当前用户在该会话内已读到的最大消息 ID。
- gateway 收到后：
  1. 调 logic `UpdateReadReceipt` upsert 已读游标。
  2. 发布 RocketMQ `aim-read-receipt-events`（key=`conversation_id`）。
  3. 对本节点其他在线会话成员即时 fan-out `PUSH_READ_RECEIPT`。
  4. 返回 `SERVER_ACK`。
- 成功 ACK 当前使用基础 `ServerAckPayload`，`code=0`，`status=ACK_STATUS_UNSPECIFIED`，客户端应按 `code=0` 视为成功。

### 4.5 客户端确认：`ClientAckPayload`

```protobuf
message ClientAckPayload {
  int64 ack_seq = 1;
}
```

- `ack_seq` 为客户端确认收到的服务端帧 `seq`。
- gateway 记录每个连接的最大 `LastAckedSeq`，并清理 `seq <= ack_seq` 的 L1 pending 帧；该确认帧本身不返回 `SERVER_ACK`。
- 当前实现会在写出前为 `seq=0` 的待分配服务端帧补齐正数；客户端仍应兼容历史版本或异常实现中的 `seq=0`，只对 `seq>0` 的服务端帧发送确认。

### 4.5.1 关注会话：`FocusConversationPayload`

```protobuf
message FocusConversationPayload {
  int64 conversation_id = 1;
}
```

- `conversation_id > 0`：该设备正在查看此会话；gateway 写入 Redis `aim:focus:{user_id}:{device_id} = conversation_id`（TTL 为 `Redis.FocusTTL`，默认 120s），同时把设备写入会话关注索引 `aim:conv_focus:{conversation_id}`（ZSET，member=`{user_id}:{device_id}`，score=过期时间毫秒）。
- `conversation_id == 0`：客户端已离开会话，gateway 删除该 key 并从当前会话的 `aim:conv_focus:{conversation_id}` 索引移除该设备，状态退回「仅在线」。
- 不返回 `SERVER_ACK`；与 `TYPING` 一样是瞬时 best-effort 信号，Redis 写入失败只记告警不影响连接。
- 连接断开（含 token 过期）时 gateway 主动删除该 key 及关注索引条目；客户端重连后若仍停留在会话内需重新上报。
- core 读取 `aim:conv_focus:{conversation_id}` 中未过期条目数（`ZCOUNT`），据此决定消息走写扩散正文还是时间线游标推送，见 §4.11.1。

三态在线状态按设备维度聚合：

| 状态 | 判定 |
|---|---|
| 关注某会话 | `aim:presence:{user_id}` 含该 device_id 且 `aim:focus:{user_id}:{device_id}` 存在 |
| 仅在线 | `aim:presence:{user_id}` 含该 device_id，但无对应 focus key |
| 离线 | `aim:presence:{user_id}` 不含该 device_id |

查询某用户是否关注会话 X：`SMEMBERS aim:presence:{user_id}` 取设备列表，再 `MGET` 各设备的 focus key 比对；不要假设用户只有一个 focus。

**为什么 TTL 不随心跳续约**：心跳只能证明连接活着，证明不了用户还停留在会话页。若用心跳续约 focus，客户端「切走但没发 `conversation_id=0`」时 focus 会永久不过期，恰好是 TTL 要兜底的场景。因此客户端停留在会话期间必须自行周期性重发 `FOCUS_CONVERSATION`（建议间隔 `FocusTTL / 3`，默认约 40s），TTL 过期即自动降级为「仅在线」。

### 4.6 推送消息：`PushMessagePayload`

```protobuf
message SenderInfo {
  string name = 1;
  string email = 2;
}

message PushMessagePayload {
  int64 message_id = 1;
  int64 conversation_id = 2;
  string message_type = 3;
  string content = 4;
  int64 sender_id = 5;
  int64 sent_at = 6;
  string conversation_type = 7;
  string client_msg_id = 8;
  bool is_system = 9;
  SenderInfo sender_info = 10;
  repeated string mentions = 11;
}
```

| 字段 | 说明 |
|---|---|
| `message_id` | 服务端消息 ID，全局唯一，用于幂等与已读回执。 |
| `conversation_id` | 会话 ID。 |
| `message_type` | 消息类型：`text` / `image` / `file` / `system` / 扩展类型。 |
| `content` | 消息内容，附件/系统消息通常为 JSON 字符串。 |
| `sender_id` | 发送者用户 ID；系统消息为 `0`。 |
| `sent_at` | 发送时间，Unix milliseconds。 |
| `conversation_type` | `direct` / `group`；容错情况下可能为空字符串，客户端需兼容。 |
| `client_msg_id` | 发送者客户端消息 ID；发送方可用它与本地 pending 消息匹配。 |
| `is_system` | `true` 表示群变更系统消息。 |
| `sender_info` | 发送者名称与邮箱快照。 |
| `mentions` | 被 @ 用户 ID 的十进制字符串列表。 |

群变更系统消息通常满足：`sender_id=0`、`message_type="system"`、`is_system=true`，常见事件包括 `member_joined`、`member_left`、`member_removed`、`group_renamed`、`group_dismissed`、`group_avatar_changed`。

### 4.7 在线状态推送：`PushPresencePayload`

```protobuf
message PushPresencePayload {
  int64 user_id = 1;
  string status = 2;
  int64 updated_at = 3;
}
```

- `user_id` 是状态发生变化的用户，不是接收者。
- `status`: `online` / `offline`。
- `updated_at`: Unix milliseconds。
- 初始快照通过 REST `GET /api/presence/friends` 获取；实时变化通过该 WS 帧更新。

### 4.8 系统通知：`PushNotificationPayload`

```protobuf
message PushNotificationPayload {
  string notification_type = 1;
  string title = 2;
  string body = 3;
  int64 related_id = 4;
}
```

- `notification_type`: 业务自定义，如 `announcement` / `maintenance` / `force_update` 等。
- `body`: 字符串；需要结构化内容时可放 JSON 字符串。
- `related_id`: 业务关联 ID，可为 `0`。

### 4.9 输入状态推送：`PushTypingPayload`

```protobuf
message PushTypingPayload {
  int64 user_id = 1;
  int64 conversation_id = 2;
}
```

- `user_id` 是正在输入的用户。
- 客户端应按会话隔离输入状态，并避免向发送者自己展示。

### 4.10 好友申请推送：`PushFriendApplicationPayload`

```protobuf
message PushFriendApplicationPayload {
  int64 user_id = 1;
  int64 friend_id = 2;
  string status = 3;
  int64 created_at = 4;
  int64 updated_at = 5;
}
```

- 当前 gateway proto 中该 payload 表达好友关系/申请状态快照。
- `status` 取值由 logic 侧好友关系状态决定，例如 `pending` / `accepted` / `rejected`。
- 收到后客户端通常应刷新好友申请列表或好友列表。

### 4.11 已读回执推送：`PushReadReceiptPayload`

```protobuf
message PushReadReceiptPayload {
  int64 conversation_id = 1;
  int64 user_id = 2;
  int64 last_read_message_id = 3;
  int64 updated_at = 4;
}
```

- `user_id` 是推进已读游标的成员。
- `last_read_message_id` 是该成员已读到的最大消息 ID。
- `updated_at` 为 Unix milliseconds。
- 客户端也可通过 REST 历史接口响应中的 `read_states` / `read_details` 补齐快照。

### 4.11.1 大群时间线游标推送：`PushTimelineCursorPayload`

群聊的投递模式由发送时刻该会话的**活跃关注设备数**决定：来自 `FRAME_TYPE_FOCUS_CONVERSATION` 写入的关注索引 `aim:conv_focus:{conversation_id}` 中未过期条目数达到 core `FocusFanoutThreshold`（默认 50）时不再推送消息正文，只推送时间线游标；低于该值继续推送 `PUSH_MESSAGE` 完整正文。单聊始终推送完整正文。关注状态不可用（如 Redis 故障）时回退到成员数规则 `GroupFanoutThreshold`（默认 50）。同一条消息的判定结果在 core 内按 `message_id` 记忆化（Redis TTL 5 分钟），保证正文推送与游标推送两条消费者不会对同一消息做出不同决定；客户端始终要同时处理两种帧。

```protobuf
message PushTimelineCursorPayload {
  int64 conversation_id = 1;
  int64 timeline_cursor = 2;   // 服务端时间线位置（每会话 seq），不是已读游标
  int64 message_id = 3;        // 触发本次推送的消息 ID
  int64 sender_id = 4;         // 发送者，供通知栏预览
  string message_type = 5;     // 消息类型，供通知栏预览
  int64 sent_at = 6;           // 发送时间戳（毫秒）
}
```

- 帧里不带正文。客户端收到后调用 `GET /api/conversations/timeline/:id?after_cursor=<本地 timeline_cursor>` 拉取 `seq` 更大的消息，按 `message_id` 去重合并，再把本地 `timeline_cursor` 推进到响应的 `next_cursor`。
- 本地 `timeline_cursor` 只前进不后退，乱序到达的旧游标帧直接忽略。
- 发送方源设备不接收该帧，发送方其他设备正常接收。发送方本地游标在后续游标帧或自己的 timeline 拉取中推进。
- 新群成员从加入时刻开始参与游标推送，历史消息用 `after_cursor=0` 拉取。
- 一条消息按发送时刻该会话的活跃关注设备数决定走正文推送还是游标推送；关注人数在阈值附近波动或群规模变化时，客户端要同时处理两种帧。

#### 本协议里的四种序号/游标

| 名称 | 单位 | 维度 | 用途 |
|---|---|---|---|
| WS 帧 `seq` / `HeartbeatPayload.last_seq` / `ClientAckPayload.ack_seq` | 每连接序号 | 每个连接 | 心跳补发 pending 帧，不跨连接。 |
| 已读回执游标 `last_read_message_id` | `message_id` | 每用户 × 每会话 | 用户读到哪，由用户在 `FRAME_TYPE_READ_RECEIPT` 推进。 |
| 历史分页游标 `cursor_created_at` + `cursor_id` | `(created_at, message_id)` | 每会话 | `GET /api/conversations/history/:id` 向上翻页，只能往后翻。 |
| 时间线游标 `timeline_cursor` / `after_cursor` | 每会话 `seq` | 每会话 | 服务端时间线位置，由服务端推送，客户端用它前向拉取。 |

`timeline_cursor` 与 `last_read_message_id` 单位不同，不能互相填入：禁止把 `timeline_cursor` 作为 `ReadReceiptPayload.last_read_message_id` 发送，也禁止把 `last_read_message_id` 当作 `after_cursor`。

### 4.12 Drain 重连：`ReconnectPayload`

```protobuf
message ReconnectPayload {
  int64 reconnect_delay_ms = 1;
  string gateway_node_id = 2;
}
```

- gateway 节点计划下线时先广播该帧。
- 客户端应在 `reconnect_delay_ms` 后主动重连；服务端会在 drain 超时后关闭旧连接。
- `gateway_node_id` 为空时由负载均衡决定新节点。

### 4.13 Token 过期：`TokenExpiredPayload`

```protobuf
message TokenExpiredPayload {
  int64 expired_at = 1;
  string reason = 2;
}
```

- `expired_at`: Unix milliseconds。
- 当前 `reason`: `access_token_expired`。
- 服务端发送该帧后会以 WebSocket close code `1008`（Policy Violation）关闭连接。
- 客户端应调用 REST `POST /api/auth/refresh` 获取新 token，然后携带新 Bearer token 重新连接 `/ws`。
- gateway 对 token 过期断开有约 `30s` reconnect grace；宽限期内重连成功不会立即发布 offline presence。

### 4.14 服务端 ACK：`ServerAckPayload`

```protobuf
enum AckStatus {
  ACK_STATUS_UNSPECIFIED = 0;
  ACK_STATUS_ACCEPTED = 1;
  ACK_STATUS_REJECTED = 2;
  ACK_STATUS_RETRYABLE = 3;
}

message ServerAckPayload {
  int64 ack_seq = 1;
  string client_msg_id = 2;
  int32 code = 3;
  string msg = 4;
  AckStatus status = 5;
  int64 message_id = 6;
}
```

| 字段 | 说明 |
|---|---|
| `ack_seq` | 被确认的客户端帧 `seq`。 |
| `client_msg_id` | 对消息发送 ACK 时回传 `SendMessagePayload.client_msg_id`；心跳/已读成功 ACK 可为空。 |
| `code` | `0` 表示成功；否则为 AIM 业务错误码。 |
| `msg` | 错误描述。 |
| `status` | `ACCEPTED` / `REJECTED` / `RETRYABLE`；心跳和已读成功 ACK 当前可能为 `UNSPECIFIED` 且 `code=0`。 |
| `message_id` | 消息发送被接受时的服务端消息 ID；非消息 ACK 为 `0`。 |

### 4.15 并帧信封：`FrameBatch`

```protobuf
// FrameType = FRAME_TYPE_FRAME_BATCH (111)
message FrameBatch {
  repeated WsFrame frames = 1;
}
```

网关在写队列里同时就绪多条服务端帧时，会把它们合并进一个 `WsFrame{type=FRAME_TYPE_FRAME_BATCH, payload=FrameBatch}` 的 WebSocket 消息里写出，以减少 syscall 与客户端事件循环开销。只做**机会性合并**：不加人为延迟，队列里只有一条时仍按普通单帧写出。

- 仅对 WebSocket 握手时声明了子协议 `aim.batch`（`Sec-WebSocket-Protocol: aim.batch`）且网关回选了该子协议的连接生效；未声明的连接永远一帧一个消息。
- 内层每条 `WsFrame` 与未并帧时完全一致：各自持有独立的 `seq`、`trace_id`、`payload`。客户端必须按 `frames` 顺序逐条处理，ACK、pending、心跳重放都以内层帧为单位。
- 信封帧自身 `seq` 恒为 `0`、无 `trace_id`，不参与 ACK、pending、重放；客户端不得对信封计数，也不要对信封回 ACK。
- 网关 `WebSocket.FrameBatch` 配置：`Enabled`（默认 `true`）、`MaxFrames`（默认 `64`）、`MaxBytes`（默认 `24576`，低于 `coder/websocket` 客户端默认 32 KiB 单消息读上限）。
- 解析失败或未知内层帧：客户端跳过该内层帧继续处理其余帧，不要因一帧失败重置 pending 游标。

## 5. ACK 映射与重试策略

`FRAME_TYPE_SEND_MESSAGE` 调用 core `Transfer` 后映射为 `SERVER_ACK`：

| core / gateway 结果 | `status` | `code` | 客户端建议 |
|---|---|---:|---|
| 发送成功 | `ACK_STATUS_ACCEPTED` | `0` | 标记消息已发送，记录 `message_id`。 |
| 重复 `client_msg_id` 且已有消息 | `ACK_STATUS_ACCEPTED` | `0` | 使用返回的已有 `message_id`，不要重复生成新消息。 |
| 参数错误 | `ACK_STATUS_REJECTED` | `40000` | 展示错误，不自动重试。 |
| token/身份无效 | `ACK_STATUS_REJECTED` | `1004` / `1005` / `40100` | 刷新 token 或重新登录后重连。 |
| 无权限、被禁言、非会话成员、拉黑等 | `ACK_STATUS_REJECTED` | `40300` | 展示业务错误，不自动重试。 |
| 会话不存在 | `ACK_STATUS_REJECTED` | `40400` | 刷新会话列表或提示不存在。 |
| 业务冲突 | `ACK_STATUS_REJECTED` | `40900` | 展示业务错误，不自动重试。 |
| 触发限流 | `ACK_STATUS_REJECTED` | `42900` | 按策略退避后再尝试。 |
| core 不可用、deadline、RocketMQ 瞬时故障、未知基础设施错误 | `ACK_STATUS_RETRYABLE` | `50000` | 保留本地 pending 消息，用相同 `client_msg_id` 重试。 |

`FRAME_TYPE_READ_RECEIPT` 错误 ACK 也使用类似策略：参数/认证/权限/不存在/冲突/限流为 `REJECTED`，内部错误为 `RETRYABLE`。

## 6. 推荐客户端流程

### 6.1 建连

1. 调 REST `POST /api/auth/login` 或 `POST /api/auth/refresh` 获取 access token。
2. 发起 `GET /ws`，Header 带 `Authorization: Bearer <access_token>`；可附带子协议 `aim.batch` 声明支持并帧信封（旧网关不回选，连接照常建立且不并帧）。
3. 连接成功后，可调用 REST `GET /api/presence/friends` 获取好友在线状态初始快照。
4. 启动心跳定时器（建议 `20s~30s`）。

### 6.2 发送消息

1. 生成稳定的 `client_msg_id`（建议 UUID）。
2. 编码 `SendMessagePayload`，再编码 `WsFrame{type=SEND_MESSAGE, seq=clientSeq, payload=...}`。
3. 发送 binary WebSocket message。
4. 等待 `SERVER_ACK`：
   - `status=ACCEPTED && code=0`：本地 pending → sent，保存 `message_id`。
   - `status=REJECTED`：本地 pending → failed，提示用户，不自动重试。
   - `status=RETRYABLE`：保留 pending，用相同 `client_msg_id` 退避重试。

### 6.3 接收消息

1. 收到 `PUSH_MESSAGE` 后按 `conversation_id` 入对应会话。
2. 如果 `client_msg_id` 命中本地 pending 消息，可将本地临时消息与服务端消息合并。
3. 如果 `is_system=true` 或 `sender_id=0 && message_type="system"`，按系统消息样式渲染。
4. 收到 `PUSH_TIMELINE_CURSOR` 时，以本地 `timeline_cursor` 调用 `GET /api/conversations/timeline/:id?after_cursor=<本地游标>`，按 `message_id` 去重合并返回的消息，再把本地游标推进到 `next_cursor`。本地游标只前进不后退。
5. 用户打开/滚动到消息后，发送 `READ_RECEIPT` 推进已读游标。`READ_RECEIPT.last_read_message_id` 填消息 ID，不要填 `timeline_cursor`。

### 6.4 Token 续期

1. 收到 `TOKEN_EXPIRED` 或 WebSocket close code `1008` 且 reason 为 token 相关时，停止旧连接读写。
2. 调 REST `POST /api/auth/refresh`。
3. 使用新 access token 重新连接 `/ws`。
4. 重连成功后刷新 presence 快照、会话列表或必要的历史分页。会话列表的 `timeline_cursor` 大于本地值时，用 `GET /api/conversations/timeline/:id?after_cursor=<本地游标>` 补拉，按 `message_id` 去重。

### 6.5 节点 drain

1. 收到 `RECONNECT` 后，等待 `reconnect_delay_ms` 或立即启动新连接（按客户端策略）。
2. 新连接成功后关闭旧连接。
3. 若旧连接被服务端关闭，按普通断线重连流程处理。

### 6.6 上报关注会话

1. 用户进入会话页：发送 `FOCUS_CONVERSATION{ conversation_id = <会话ID> }`。
2. 停留在会话页期间：每隔约 `FocusTTL / 3`（默认 40s）重发同一帧续约。
3. 用户离开会话页（切会话、回列表、切后台）：发送 `FOCUS_CONVERSATION{ conversation_id = 0 }`。
4. 该帧没有 `SERVER_ACK`，不要进入 pending/重试队列；漏发由服务端 TTL 自动降级兜底。

## 7. 编码注意事项

- 必须使用 Protobuf binary：先序列化具体 payload，再填入 `WsFrame.payload`，最后序列化 `WsFrame`。
- 不要发送 JSON 字符串或文本帧。
- 客户端必须容忍新增未知字段；proto3 未知字段应忽略。
- 客户端必须容忍 `FRAME_TYPE_FRAME_BATCH` 信封（仅协商 `aim.batch` 后出现）：先解出 `FrameBatch.frames`，再把每条内层 `WsFrame` 当作普通服务端帧按顺序处理。
- 新增帧类型时只能追加编号，不复用历史编号。
- `mentions` 使用十进制用户 ID 字符串，避免跨语言精度问题。
- `conversation_type` 合法值为 `direct` / `group`；客户端需容忍少数 fallback 推送为空字符串。
- 服务端提供当前连接生命周期内的轻量 ACK/心跳补发窗口，但不提供跨断线/离线持久补发；客户端仍应以 REST 历史/快照接口作为最终状态来源。
