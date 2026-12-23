---
name: aim-rtc-domain
description: AIM 的 LiveKit 音视频控制面。涉及 app/rtc/rpc、aim_rtc、房间/participant 状态机、LiveKit Token、RoomService、Webhook 验签、reconciliation 与 RTC 部署端口时使用。
---

# aim-rtc-domain

## 边界

- `app/rtc/rpc` 是独立 gRPC 服务 `rtc.rpc`（监听 8086，Prometheus 9198），使用独立数据库 `aim_rtc`。
- gateway 是唯一对外 REST 入口：`/api/rtc/conversations/:id/calls`、`/api/rtc/conversations/:id/calls/current`、`/api/rtc/calls/:id/join`、`/api/rtc/calls/:id/leave`、`DELETE /api/rtc/calls/:id`、`/api/rtc/webhooks/livekit`。
- `rtc.rpc` 通过 logic `ConversationService.GetConversationMembers` 做会话成员鉴权，不复制会话成员表；logic 不导入 rtc。
- LiveKit Server 只承担信令/媒体/SFU；AIM 不转发媒体，API Secret 只留在 `rtc.rpc` 和 LiveKit 配置中。

## 状态机与数据模型

- migration：`app/rtc/rpc/model/migrations/001_rtc_calls.sql`，包含 `rtc_calls`、`rtc_participants`、`rtc_webhook_events`。
- `rtc_calls.status`：`starting -> active -> ended`，失败为 `failed`；部分唯一索引保证同一会话最多一个 `starting/active`。`ended`/`failed` 是终态。
- `rtc_participants.status`：`joining -> joined -> left`；每次 join 插入独立 participant，使用随机 UUID 作为 LiveKit identity，`device_id` 只审计不返回。
- `rtc_webhook_events.event_id` 为唯一幂等键；事件状态更新与去重记录在同一 `WithTx` 事务提交。
- 发起：成员校验 → 插入 `starting` → `CreateRoom`（`room.auto_create=false` 下必须显式建房）→ `ActivateCall`；激活失败补偿 `DeleteRoom` 并标记 failed。
- 加入：成员/active 校验 → `ListRooms` 校准目标房间与 SID → 插入 `joining` participant → 签发 Token。Token 仅授予 `RoomJoin` + 指定 room + `canPublish/canSubscribe=true` + `canPublishData/canUpdateOwnMetadata/canSubscribeMetrics=false`，TTL 默认 300s。
- 离开：仅 participant 所属用户可操作，`RemoveParticipant` 的 NotFound 视为成功，本地标记 left；重复 leave 幂等。发起者离开不结束通话。
- 结束：仅 `created_by` 可结束；`DeleteRoom` NotFound 视为成功；远端成功后才写 ended。显式 `creator_ended` 优先于 `room_finished` API_DELETE 竞态原因，但不覆盖其他已有终态原因。
- 所有调用 `FinishCall` 的逻辑必须经过单个数据库事务，行锁才真正生效（防止 SELECT FOR UPDATE 自动提交导致 Webhook/显式结束竞态）。

## Webhook 与安全

- 网关读取原始 body（`http.MaxBytesReader` 1 MiB），把原始 bytes + Authorization 传给 `rtc.rpc`；`rtc.rpc` 使用官方 `webhook.ReceiveWebhookEvent` 校验 JWT + SHA256。
- 处理 `room_started`、`room_finished`、`participant_joined`、`participant_left`；track 事件只验签不落媒体明细；其余签名事件确认不做事。
- 未知 room、SID 不匹配、缺失 participant identity 拒绝；duplicate event 返回成功且不改状态。
- 事件时间戳用 `event.created_at`，实时状态不可回退：participant left 终态，迟到 joined/left 事件不能复活或回滚；已结束 call 不被迟到事件覆盖。
- **禁止日志泄露**：`rtc.go` 的 `applyDefaults` 会把 `/rtc.RtcService/HandleWebhook` 加入 `Middlewares.StatConf.IgnoreContentMethods`，避免 go-zero stat 日志输出 `raw_body`/`authorization`。修改 proto 字段或配置生成时不要移除该保护。
- Token、API Secret、Authorization 均不得进入日志、trace 或测试报告；dev-tool 脱敏规则已覆盖 `token`/`authorization` 字段。

## Reconciliation

- `RunReconciler` 默认每 30s：`FailStaleStartingCalls`（30s）、`FailStaleJoiningParticipants`（120s）、查询 LiveKit live rooms 收敛缺失房间/SID 不匹配；普通断连不依赖 Webhook 必达。
- 清理 `joining` 超时 participant；把 LiveKit 已连接但本地仍 `joining` 的 participant 提升为 `joined`；本地 `joined` 但远端不存在则关为 `left`。
- 当前实现按 active call 调用 `ListRooms`/`ListParticipants`，新增状态字段时同时更新 DAO 与 fakeStore 测试。

## 部署与配置

- Compose：`rtc-migrate`（`aim_rtc` 幂等迁移）、`aim-rtc`（`rtc.rpc`，无宿主端口，8086/9198 internal expose）、`livekit`（镜像 `livekit/livekit-server:v1.14.1`，healthcheck `nc -z 127.0.0.1 7880`）。
- 本地 `deploy/config/local/livekit.yaml`：`room.auto_create: false`、Redis、keys、`rtc.udp_port: 7882` + `tcp_port: 7881`（不固定 `node_ip`，自动使用容器网卡 IP，避免浏览器过滤回环 ICE candidate）、webhook 指向 `http://aim-gateway:8888/api/rtc/webhooks/livekit`。`dev.yaml` 只把 127.0.0.1:7880/7881/7882 映射到宿主。
- 生产 `deploy/config/prod.example/{rtc,livekit}.yaml`：`PublicWSURL=wss://<livekit-domain>`、`use_external_ip=true`、`port_range 50000-60000`、`prod.yaml` 发布 127.0.0.1:7880 + 7881/tcp + 50000-60000/udp。TURN/TLS 默认关闭并预留 `turn.*`；启用时需独立 TURN 域名/证书并放行端口与 relay range。
- `deploy/deploy.sh` 的 `REQUIRED_CONFIG_FILES`/`INIT_SERVICES` 含 `rtc.yaml`/`livekit.yaml`/`rtc-migrate`；`ask_livekit` 同步 env、`rtc.yaml` 与 `livekit.yaml` 的 API Key/Secret。修改配置文件名必须同步该脚本。
- 已知边界：被移出群的用户立即无法获得新 Token；在线 participant 的即时踢除待群成员变更事件联动 `RemoveParticipant`，本期未实现。

## 常用命令

```bash
# 生成 RPC（在仓库根）
goctl rpc protoc app/rtc/rpc/rtc.proto --go_out=app/rtc/rpc --go-grpc_out=app/rtc/rpc --zrpc_out=app/rtc/rpc --style go_zero -m
# 单测 + 覆盖率
go test ./app/rtc/rpc/... ./app/gateway/api/internal/logic/rtc ./app/gateway/api/internal/handler/rtc
# 真实数据库集成（需 aim_rtc 库）
AIM_TEST_RTC_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/aim_rtc?sslmode=disable' \
  go test -count=1 ./app/rtc/rpc/model/dao
# 真实 RTC 冒烟（需 base+dev Compose 与 aim-rtc/livekit）
dev-tool/.venv/bin/python dev-tool/e2e/rtc_smoke.py
```

## 前端接入

- `frontend/src/components/call-dialog.tsx` 通过 gateway `/api/rtc/*` 发起/加入/离开/结束通话，并使用 `livekit-client` 连接 `livekit_url`。页面细节与错误码映射见 `aim-frontend-domain` Skill；Token 仅保存在内存，禁止落盘或日志输出。

接口契约：`app/rtc/rpc/rtc.proto`、`app/gateway/api/gateway.api`、`docs/api/gateway-openapi.yaml`、`docs/rtc-control-plane.md`。
