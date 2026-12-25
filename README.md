# AIM — 分布式多人在线即时通讯系统

基于 **go-zero** 微服务架构，内置可自部署 AI 助手（Bot OpenAPI）。

---

## 项目文档

通过 skills 管理, 通过coding agent与代码同步更新, 见 [skills](./.agents/skills)

## 功能支持列表

### 通信能力

- **实时消息**：WebSocket + Protobuf 帧协议，私聊与群聊；协商 `aim.batch` 子协议后写路径自动并帧（`FRAME_TYPE_FRAME_BATCH`）
- **已读回执 & 输入状态**：消息级已读追踪、typing indicator 实时推送
- **多端同步**：基于 DeviceId 的多设备登录，消息一致投递
- **断线重连**：WS 帧等待队列 + 重放机制
- **音视频通话**：基于 LiveKit 的会话级多人通话，gateway 签发加入 Token，Webhook 同步房间与成员状态

### 社交功能

- **好友管理**：申请/接受/拒绝 + 自定义标签体系
- **群组管理**：创建、加人/踢人、群主转让、管理员授予/撤销、退群、解散
- **聚合搜索**：独立 `search` 域异步消费事件索引，两级缓存加速，`/api/search` 仅返回出处引用
- **在线状态**：Presence 状态广播

### OpenAPI 接入平台

- **外部应用接入**：独立 `app/openapi` 服务（`/api/openapi/v2/*`），`kind=service/bot` 统一接入，凭证鉴权（`Authorization: OpenAPI <credential>`）
- **权限与 Webhook**：ABAC 策略（默认拒绝）、HMAC-SHA256 Webhook（游标事件、触发条件、至少一次投递与重放）
- **会话操作**：发消息、历史消息游标分页、成员查询、标记已读
- **管理控制台 & SDK**：服务托管用户侧管理控制台（`GET /`），提供 Go / TypeScript SDK（`openapi_sdk`）

### 附件系统

- 预签名直传 SeaweedFS（S3 协议），支持 image/video/audio/file
- 异步解析媒体元数据，自动转码生成缩略图

### 可观测性

- OpenTelemetry 全链路追踪 → Grafana Tempo
- Prometheus 指标 → Grafana 仪表盘
- Loki + Promtail 日志聚合

---

## 简要架构表

| 服务                 | 职责                                                                 |
| -------------------- | -------------------------------------------------------------------- |
| **aim-gateway**      | 对外入口，REST API 代理 + WebSocket 连接管理 + RTC 路由，JWT 验签    |
| **aim-auth**         | 注册/登录、JWT 签发与刷新、多设备会话管理；事务消息发布用户创建事件   |
| **aim-core**         | 消息路由与投递，RocketMQ 消费者集群                                  |
| **aim-logic**        | 用户/好友/群组业务逻辑、搜索权威投影、OpenAPI 桥接                    |
| **aim-search**       | 独立搜索索引（`aim_search`）、异步消费者、引用-only 聚合搜索、两级缓存 |
| **aim-rtc**          | LiveKit 控制面：通话房间/参与者状态机、Token 签发、Webhook 验签与对账  |
| **aim-openapi**      | 外部应用平台：凭证、安装授权、ABAC、Webhook 投递，托管管理控制台      |
| **aim-attachment**   | 附件上传预签名、元数据管理、下载授权                                 |
| **aim-data-parsing** | 异步提取附件媒体元数据、生成缩略图                                   |

> 客户端只与 Gateway 通信；Logic 绝不导入 Core。基础设施包含 RocketMQ 5、Redis Stack、PostgreSQL、SeaweedFS、LiveKit、etcd。

---

## 快速部署

### 环境准备

- **Go** ≥ 1.26
- **Docker** + Docker Compose
- **Bun**（前端：React 19 + Tailwind v4 + shadcn/ui）

### 本地部署

```bash
# 启动基础设施 + 业务服务
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  up -d --build

# （可选）启动可观测性
docker compose --env-file deploy/env/local.env \
  -f deploy/compose/base.yaml \
  -f deploy/compose/dev.yaml \
  -f deploy/compose/observability.yaml \
  up -d --build

# 本地构建
go mod tidy
go build ./...

# 启动前端页面
cd frontend/ && bun run dev
```

> 部署拆分说明见 `deploy/README.md`。
