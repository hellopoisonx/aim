# AIM OpenAPI TypeScript SDK

`openapi_sdk/ts` 是 Go SDK `openapi_sdk/` 的 TypeScript 移植，仅依赖标准 Web API（`fetch`、`TextEncoder`、`AbortSignal`），签名计算自带纯 TS SHA-256/HMAC，可直接在 Node 22+ / Bun / Vite 使用。

- `newClient(baseURL, credential)`：外部应用凭证（`Authorization: OpenAPI`）。
- `newManagementClient(baseURL, accessToken)`：用户 JWT（`Authorization: Bearer`）管理接口。
- `AsyncProcessor`：验签、去重、异步处理与优雅停机；`handle(rawBody, signature)` 为框架无关入口，`fetchHandler(req)` 适配 Fetch API。
- `hashWebhookSecret` / `verifySignature` / `verifySignatureWithSecretHash` / `parseWebhookEvent`。

```bash
cd openapi_sdk/ts
node --test src/*.test.ts
tsc --noEmit -p tsconfig.json
```

Go 接口一一对应，差异仅在 TS 惯用形式：构造函数抛错而非返回 error，可选项用对象参数，生命周期用 `start()`/`shutdown(signal?)`。
