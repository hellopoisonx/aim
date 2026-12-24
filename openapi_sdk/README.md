# AIM OpenAPI Go SDK

`github.com/hellopoisonx/aim/openapi_sdk` 是 AIM OpenAPI v2 的 Go 客户端与 Webhook 辅助库。

TypeScript 移植版见 `openapi_sdk/ts/`（零依赖，标准 Web API + 纯 TS HMAC 验签）。

- `NewManagementClient(baseURL, accessToken)`：用户 JWT（`Authorization: Bearer`）管理应用、凭证、安装、ABAC 策略与 Webhook。
- `NewClient(baseURL, credential)`：外部应用凭证（`Authorization: OpenAPI`）调用消息、会话、历史、已读、附件与 Webhook 运行接口。
- `AsyncProcessor`：校验 `X-AIM-Signature`、解析 `openapiwebhook.Envelope`、去重并异步处理 `message.created`。
- 应用类型 `kind=service` 与 `kind=bot` 共用同一套 API、数据表、权限与事件链路。

详细文档：`docs/openapi-developer-guide.md`。
