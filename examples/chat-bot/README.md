# AIM 群聊机器人示例（pi-durable + OpenAPI SDK）

基于 `@earendil-works/pi-durable` 的最小群聊机器人：接收 AIM OpenAPI `message.created` Webhook，把每个 IM 会话映射为一个持久化对话，模型回复通过 durable task 发送回群。

## 行为

- Webhook 验签后先同步提交为 pi-durable 输入再返回 202（`requestId = event_id`，重投递与跨进程重启均幂等；崩溃后重启继续处理）。
- 每个 IM `conversation_id` 对应一个 pi-durable 会话，对话历史保存在 SQLite。
- 模型回答后，`afterRun` hook 启动 `aim.deliver-reply` durable task 调用 `POST /api/openapi/v2/messages` 回复；任务失败按指数退避重试，`client_msg_id = reply:<message_id>` 保证至少一次发送不重复。
- 进程崩溃重启后，未完成的模型生成与发送任务会从 SQLite 继续。
- 当前会对已安装会话中的每条文本消息回复；不需要回复时可在 `handleMessage` 中按 `mentions` 过滤。

## 准备

1. 启动 AIM OpenAPI 服务（默认 `http://127.0.0.1:8890`）。
2. 在管理控制台 `http://127.0.0.1:8890/` 创建 `kind=bot` 应用，签发凭证（默认 scopes 已包含 `message.send`、`webhook.manage` 等）。
3. 在应用下配置 Webhook：URL 指向本服务 `/webhook`（本机调试可用隧道），事件选择 `message.created`，保存返回的明文 secret。
4. 把应用安装到目标群聊会话。
5. 准备模型密钥：默认使用 `openai` provider，读 `OPENAI_API_KEY`，模型 `gpt-6-sol`；`LLM_PROVIDER=opencode-go` 时使用 `opencodeGoProvider`，读 `OPENCODE_API_KEY`，默认模型 `deepseek-v4.1-flash`。`OPENAI_MODEL` 可覆盖模型 ID，`OPENAI_BASE_URL` 仅对 `openai` provider 生效。

## 运行

必须在 `examples/chat-bot/` 目录执行，且使用 Bun（`openapi_sdk/ts` 以 TypeScript 源码被引用，Node 不支持剥离 `node_modules` 下的 `.ts`）。不要在仓库根目录运行 `node src/index.ts`。

```bash
cd examples/chat-bot
bun install

export AIM_OPENAPI_URL=http://127.0.0.1:8890
export AIM_OPENAPI_CREDENTIAL=aim_oa_...
export AIM_WEBHOOK_SECRET=...
export OPENAI_API_KEY=...
export OPENAI_MODEL=gpt-6-sol
export OPENAI_BASE_URL=http://127.0.0.1:4000/v1   # 可选：覆盖 OpenAI 模型请求地址
export PORT=3000
export BOT_DB_PATH=./chat-bot.sqlite

bun src/index.ts
```

使用 OpenCode Go：

```bash
export LLM_PROVIDER=opencode-go
export OPENCODE_API_KEY=oc_sk_...
export OPENAI_MODEL=deepseek-v4.1-flash   # 可选
export PORT=3030
export BOT_DB_PATH=./chat-bot.sqlite
bun src/index.ts
```

会话的模型在首次创建时写入 SQLite；更换模型后请使用新的 `BOT_DB_PATH`（或删除旧库）。

需要 Bun（`openapi_sdk/ts` 直接以 TypeScript 源码发布；pi-durable 运行时要求 Node >= 22.19 / 兼容 Bun）。

## 自检

```bash
bun run typecheck
bun test
```

`bun test` 使用 pi-ai faux provider 和假 AIM HTTP 服务，验证 Webhook -> durable generation -> afterRun -> 发送消息的完整链路，不需要真实模型和 AIM 实例。
