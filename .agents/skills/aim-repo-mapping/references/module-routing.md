# 模块路由

## 模块职责

- `auth`：登录态、`RefreshToken`、 `AccessToken` 、 刷新 tokens。
- `gateway`：面向客户端的http网关，负责维持管理 `ws` 连接并转发请求给下游grpc服务。
- `core`: 负责转发消息。
- `logic`：逻辑判断层；提供搜索权威投影 `SearchProjectionService`。
- `search`：独立搜索域（`app/search`）：异步消费可搜索事件，在 `aim_search` 维护只含引用/权限/tsvector 索引的 `search_documents`，对外仅由 gateway 调用的 `search.rpc` 提供引用-only `UnifiedSearch`。
- `attachment`：聊天附件服务，负责 SeaweedFS 落盘、附件元数据、下载授权。
- `data_parsing`：附件解析服务，负责媒体元数据提取、缩略图/派生对象生成。
- `dev-tool`：Python CLI 测试工具，覆盖 gateway REST/WS 接口，用于冒烟测试和接口调试。
- `frontend`：React 19 + Tailwind CSS + shadcn/ui 网页客户端，通过 `gateway` `/api/*` 与二进制 Protobuf WebSocket `/ws` 完成认证、会话、消息、附件、好友与群管交互（不含开放平台面板）。

## 外部接口边界

- 只有 `gateway` 能向外暴露 REST API 与 WebSocket：新增客户端 REST/WS 能力必须落到 `app/gateway/api`（先改 `gateway.api`），再由 gateway 调内部 gRPC/RocketMQ。
- `auth`、`core`、`logic`、`search`、`attachment`、`data_parsing` 等模块不得新增面向客户端/公网的 REST/WS 服务；服务间能力优先使用 gRPC；Compose 只能使用内部网络访问，不得 `ports` 映射到宿主机。

## 交接信号

- 需求同时涉及一个域的 API 和另一个域的配置，说明已经越过总路由层，应该切到对应领域 Skill。

## 基础设施 / 运维

- RocketMQ topic/group 预创建、消息类型（FIFO/TRANSACTION）、消费诊断：参考 `references/mq-ops.md`
- Docker 构建约定：参考 `references/docker-build.md`

## 可观测性

- **Prometheus**：每个 AIM 服务通过 go-zero 内置 agent 暴露 `/metrics` 端点，端口 9191-9196
- **Grafana**：预置仪表盘 `deploy/grafana/dashboards/`，包含 go-zero 运行时指标 + AIM 服务 KPI
- **Loki + Promtail**：通过 Docker socket 采集各容器 stdout JSON 日志，Grafana Loki datasource 可查询
- **Prometheus 配置**：`deploy/prometheus/prometheus.yml` 定义 scrape targets
- **Grafana Tempo**：OpenTelemetry 链路追踪后端；OTLP HTTP `tempo:4318`，Grafana 通过 Tempo datasource 查询 trace；docker compose 固定 `grafana/tempo:2.8.1`，避免 `latest` 拉到不兼容的 RC schema