# AIM Bot OpenAPI 指南（已迁移）

旧 `/api/bot/v1/*` 与 `/api/user/bots/*` 已下线，旧 `Bot` Token 不再有效。

Bot 现为 OpenAPI 应用接入平台的一种应用类型（`kind=bot`），与通用 `kind=service` 外部服务共用凭证、安装、ABAC、消息会话与 Webhook 链路。请阅读新的开发者指南：

- [`docs/openapi-developer-guide.md`](openapi-developer-guide.md)
- OpenAPI 规范：[`docs/api/openapi.yaml`](api/openapi.yaml)
- Go SDK：`openapi_sdk/`
