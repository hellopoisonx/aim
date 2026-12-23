# RTC 控制面状态机与错误矩阵

## 状态机

`rtc_calls.status`：

```text
(start) -> starting -> active -> ended
             |          |
             v          v
           failed     (terminal)
```

- 每个 AIM 会话最多存在一个 `starting` 或 `active` 通话，由 PostgreSQL 部分唯一索引约束。
- `starting`：AIM 已保存记录，正在显式调用 LiveKit `CreateRoom`。超时且远端创建结果未确认时收敛为 `failed`；删除远端补偿失败只记录告警。
- `active`：LiveKit 房间已创建且客户端可申请加入 Token。加入前必须再次校验会话成员资格与远端房间是否存在。
- `ended`：创建者显式结束、LiveKit `room_finished` 或 room 空房超时，均写入结束时间和原因；终态不可回退。
- `failed`：建房失败或 `starting` 超时未完成；不占用会话活跃房间名额，后续可发起新通话。

`rtc_participants.status`：

```text
(start) -> joining -> joined -> left
              |
              +----------> left (leave before LiveKit join)
```

- 每次 join 申请创建独立 participant，同一用户多设备不共享 identity。
- `joining`：Token 已签发但尚未收到 LiveKit `participant_joined`。
- `joined`：已通过 Webhook 确认加入（或在 live reconciliation 中观察到）。
- `left`：客户端 leave、Webhook `participant_left`、房间结束或 reconciliation 收敛；终态不可回退。
- LiveKit identity 与会话用户/设备不直接对应，由服务端生成的随机 UUID 标识；仅登记过的 identity 才能更新 participant。

## 权限矩阵

| 操作 | 非会话成员 | 会话成员 | 通话发起者 |
|---|---|---|---|
| 发起当前会话通话 | 403 `CodeRTCNotMember` | 允许；已有 starting/active 时 409 `CodeRTCCallAlreadyActive` | 允许 |
| 查询当前通话 | 403 `CodeRTCNotMember` | 允许；无当前通话时 404 `CodeRTCCallNotFound` | 允许 |
| 申请加入 | 403 `CodeRTCNotMember` | 仅 active；非 active 返回 409 `CodeRTCCallNotActive` | 允许 |
| 离开指定 participant | 403 `CodeRTCParticipantForbidden` | 仅自己创建的 participant；重复 leave 幂等 200 | 同样只能操作自己创建的 participant |
| 结束通话 | 403 `CodeRTCNotMember` | 403 `CodeRTCOnlyInitiatorCanEnd` | 允许；重复结束幂等 200 |
| LiveKit Webhook | 不使用用户 JWT；无效签名、原文摘要不匹配或格式错误返回 401 `CodeRTCWebhookInvalid` |

其他错误：找不到 `call_id` 为 404 `CodeRTCCallNotFound`，找不到 participant 为 404 `CodeRTCParticipantNotFound`，请求参数错误为 400 `CodeBadInput`；LiveKit API 故障/超时经 `errorx` 清洗为 500 `CodeInternal` 和 `internal error`。发起者离开通话不会自动结束房间。

## 一致性规则

- 发起：`starting` 先落库，再显式 `CreateRoom`，最后 `active`。远端成功但本地激活失败时补偿 `DeleteRoom`；并发发起只允许一个数据库记录成功。
- 加入：先确认成员与 `active`，通过 LiveKit API 校准房间仍存在，再保存 `joining` participant 并签发短 TTL、最小权限 Token。
- 离开：校验 participant 属于当前用户后调用 `RemoveParticipant`；远端 NotFound 视为已离开；成功后写入 `left`。
- 结束：仅发起者，`DeleteRoom` NotFound 也视为成功；远端调用成功后才写 `ended`，失败时保持 `active` 可重试。
- Webhook：使用原始请求体和 Authorization 验签；事件 ID 唯一；事件状态更新与去重记录同事务提交。事件时间戳旧于当前状态时不回退。
- Reconciliation：周期查询 live rooms，清理超时 `starting`；远端已无的房间/参与者收敛为结束/离开，补偿 Webhook 不保证送达。

## 客户端接入流程

1. 客户端调用 `POST /api/rtc/conversations/:id/calls` 发起通话；同会话已有进行中的通话返回 409 `CodeRTCCallAlreadyActive`，客户端改为查询当前通话。
2. 客户端调用 `POST /api/rtc/calls/:id/join` 获取 `livekit_url`、`room_name`、`token`、`participant_id` 与 `expires_at`。Token 默认 5 分钟有效，只允许加入指定房间的媒体发布/订阅；客户端不得记录或上报 Token。
3. 客户端使用 LiveKit 客户端 SDK 连接 `livekit_url`，以返回的 `token` 完成认证；每次 join 产生独立 participant，多设备互不踢线。不要自行构造 LiveKit identity。
4. 客户端可通过 `GET /api/rtc/conversations/:id/calls/current` 读取当前通话与 `joined` 参与者；在线状态由 LiveKit Webhook/定期 reconciliation 收敛，不依赖 AIM WebSocket presence。
5. 离开使用 `POST /api/rtc/calls/:id/leave` 携带自己的 `participant_id`；重复调用幂等。发起者离开不会结束通话；只有发起者可调用 `DELETE /api/rtc/calls/:id` 结束房间。
6. Token 过期不会主动断开既有 LiveKit 连接；Token 失效后的重连需要重新调用 `join`。已结束房间由 `room.auto_create=false` 与显式建房保护，旧 Token 无法重建。

## Webhook 与安全边界

- gateway 只暴露 `/api/rtc/*` 给客户端；`rtc.rpc`、`aim_rtc` 与 LiveKit Twirp API 不发布宿主机端口。唯一直连 LiveKit 的是客户端信令/媒体流量。
- Webhook 原始请求体传给 `rtc.rpc` 验签，网关限制 1 MiB；验签失败映射为 401 `CodeRTCWebhookInvalid`。`HandleWebhook` 的 gRPC 请求内容在 go-zero stat 日志中被忽略，禁止把 Webhook Authorization/Token 写入日志或 trace。
- 显式结束的 `creator_ended` 优先于 API_DELETE Webhook 竞态写入的 `livekit_api_delete`；已有其他终态原因（如空房超时）不被覆盖。
- 生产部署、端口、TURN/TLS 与反向代理要求见 `deploy/README.md`；本地验证运行 `dev-tool/.venv/bin/python dev-tool/e2e/rtc_smoke.py`。
