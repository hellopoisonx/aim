# OpenAPI 平台架构

```mermaid
flowchart LR
  U[用户管理端] -->|Bearer JWT| O[aim-openapi :8890]
  S[外部应用 / Bot] -->|OpenAPI Credential /api/openapi/v2| O
  O --> P[ABAC + aim_openapi]
  O -->|OpenAPIBridgeService| L[aim-logic]
  L --> DB[(aim_logic 权威消息/会话)]
  L --> T[aim-message-transfer / aim-conversation-events]
  T -->|aim-openapi-message-transfer / aim-openapi-conversation-events| O
  O -->|HMAC Webhook + 持久化投递| W[应用 Webhook]
  O -->|AttachmentService| F[attachment]
```

- 主入口：`app/openapi/api/openapi.go`
- HTTP 契约：`app/openapi/api/openapi.api`
- 内部桥接：`app/logic/rpc/logic.proto::OpenAPIBridgeService`
- 配置：`app/openapi/api/etc/openapi-api.yaml`、`deploy/config/{local,prod.example,bench}/openapi.yaml`
- 迁移：`app/openapi/api/model/migrations/000_openapi_platform.sql`
- 独立消费组：`aim-openapi-message-transfer`（ordered）、`aim-openapi-conversation-events`
