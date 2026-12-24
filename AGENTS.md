# AGENTS.md

**Generated:** 2026-11-01 | **Commit:** e34920d | **Branch:** v2

## 语言

- 主/从 agent 必须默认使用 `简体中文` 作为自然语言。
- 写文档、总结、计划、问题澄清时优先中文；代码标识符和命令保持原文。

## 概览

AIM 是多人在线即时通讯系统，内置可自部署 AI 助手。后端为 go-zero 微服务（gateway/auth/core/logic/attachment/data_parsing），基础设施包含 RocketMQ 5（namesrv + broker + gRPC proxy）、Redis/Redis Stack、PostgreSQL、SeaweedFS、etcd、Grafana Tempo。

## 工作流

- 代码更改后必须执行测试、覆盖率测试、lint
- 任务完成后及时更新相关文档 (`skills/`)
- 总结工作区改动并 `git commit`, prompt 必须符合 [conventional](https://www.conventionalcommits.org/en/v1.0.0/) 规范

## 测试

编写后端接口测试脚本时，禁止仅输出布尔断言或纯文本 pass/fail：
1. 产物目录：每次运行写入 `test-artifacts/<run_id>/`，包含：
   - `trace.jsonl`：每步 method, url, status, duration_ms, request_summary, response_summary, trace_id, state_diff
   - `summary.md`：含失败用例根因摘要与 Mermaid 时序图（仅在有链路调用时生成）
   - `report.html`：自包含单文件报告，支持按状态码、接口、耗时筛选
2. 敏感信息：Token、Cookie、手机号、密码必须在落盘前脱敏。
3. 断言与证据分离：先完整记录上下文，再做断言；失败时必须附带可复现的 curl 或请求体片段。
4. 自闭环要求：测试失败后，先读取对应用例的 `trace` 记录再改代码或改用例，禁止盲目放宽断言。

## 结构

```text
aim/
├── app/auth/rpc/        # 认证
├── app/core/rpc/        # 消息投递
├── app/gateway/api/     # 对外入口
├── app/logic/rpc/       # 业务上下文
├── app/attachment/rpc/  # 附件服务
├── app/rtc/rpc/         # LiveKit 音视频控制面
├── app/data_parsing/    # 数据解析
├── app/shared/          # 共享库
├── openapi_sdk/         # OpenAPI 外部应用 Go SDK / Webhook helpers
├── dev-tool/            # 调试压测工具（e2e/ bench/ fixtures/ pb/）
├── deploy/              # 部署编排
├── docs/                # 文档与协议规范
├── shared/proto/        # Protobuf 协议
├── skills/              # 领域 Skill（.opencode/skills、.pi/skills 均为 junction）
└── docker-compose.yaml  # 本地基础设施
```

## 领域 Skill 导航

领域知识查阅 `skills/` 下对应 Skill：

- aim-repo-mapping: 仓库路由
- aim-auth-domain: 认证域
- aim-core-domain: 消息投递域
- aim-gateway-domain: 网关域（人类 REST/WS；OpenAPI v2 由独立 app/openapi/api 直接对外）
- aim-logic-domain: 业务上下文域
- aim-shared-domain: 共享包域
- aim-proto-domain: Protobuf 协议域
- aim-openapi-domain: OpenAPI 应用接入平台（外部应用、凭证、安装、ABAC、Webhook；Bot 为 kind=bot）
- aim-database-migration: 数据库迁移
- aim-dev-tool: 开发测试工具
- zero-skills: go-zero 框架
- aim-ws-token-management: WebSocket 连接 Token 生命周期管理
- aim-attachment-domain: 附件上传/下载/存储域
- aim-data-parsing-domain: 附件媒体数据解析域
- aim-rtc-domain: LiveKit 音视频控制面（房间/participant/Token/Webhook）
- aim-logging: 日志规范（统一用 `core/logc`，警告用 `logc.Alert`）

## 约定

- Spec-first：REST 先改 `.api` 并 `goctl api validate`；RPC 先改 `.proto` 并用 goctl/protoc 生成。
- go-zero 代码生成使用 `--style go_zero`；不要手写 scaffold，不要让生成路径出现冗余 `github.com/hellopoisonx/aim`。
- 数据模型使用 GORM：迁移 SQL 在 `app/*/model/migrations`，结构体在 `model/orm`，查询在 `model/dao`；禁止 `AutoMigrate`。
- API/RPC 业务错误使用 `errorx.NewCodeError` / `NewCodeErrorf`；对外基础设施错误清洗为 `internal error`。
- Request 类型必须带 `validate` tag；配置结构体用 `json:",default=value"` / `json:",optional"`。
- core 可以通过 gRPC 调 logic；logic 绝不导入 core，也不负责消息投递。
- 有序投递靠 FIFO topic + `conversation_id` 作为 MessageGroup/ShardingKey；跨消息链路通过 payload 中的 `traceparent`/`tracestate` 传播。
- 需要与数据库事务一致的事件走 RocketMQ 事务消息（`app/shared/rocketmq`）：本地事务同时写 `event_journal`，broker 回查据此决定 commit/rollback；不要再引入发件箱轮询。
- 人类客户端只和 gateway 通信；外部应用/OpenAPI 客户端只和独立 `app/openapi/api`（`/api/openapi/v2/*`，默认 `:8890`）通信。
- 日志统一用 go-zero 的 `core/logc`（ctx 优先），不要直接用 `logx`；警告/降级用 `logc.Alert`，只有真实失败才用 `logc.Errorf`。详见 `skills/aim-logging`。

## 反模式

- 不要编辑 `*.pb.go`、goctl 生成的 routes/types/server/client 文件，除非重新生成；DAO 查询只写在 `model/dao`。
- 不要用 PostgreSQL 做实时配额拦截；热路径使用 Redis 滑动窗口。
- 不要假设 Redis/RedisBloom 返回类型固定；RESP2/RESP3 可能不同，必须类型分支并加回归测试。
- 不要新增循环依赖；特别是 `app/logic` 不能导入 `app/core`。
- 任务完成后必须清理临时文件（如覆盖率输出 `coverage.out`、`coverage.html`、`*.tmp`、`*.bak` 等），不要将它们留在工作目录或提交到版本控制。

## 命令

```bash
go mod tidy
go build ./...
docker compose up -d postgres redis rocketmq-namesrv rocketmq-broker rocketmq-proxy rocketmq-init etcd tempo grafana
```
