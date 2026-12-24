# AIM OpenAPI v2 接入指南

AIM OpenAPI 是独立的外部应用接入平台，服务入口为 `app/openapi/api`（本地 `http://127.0.0.1:8890`，路径前缀 `/api/openapi/v2`）。平台的主体是**外部应用**；`bot` 只是外部应用的一种 `kind=bot` 形态/默认策略模板，`kind=service` 用于普通后端服务接入。二者共用身份、凭证、安装、ABAC、消息会话与事件链路。

服务同时托管用户侧管理控制台（`GET /`）：内嵌于 `app/openapi/api/internal/web` 的静态页面，覆盖应用、凭证、安装授权、ABAC 策略与 Webhook 管理。控制台复用用户 Bearer JWT：支持账号登录（调用网关 `/api/auth/login`，默认同源；本地直连 `:8890` 时默认 `http://127.0.0.1:8888`，要求网关开启 CORS）或粘贴访问令牌/`#token=...` 导入；同源部署时自动复用主前端的 `aim.web.session.v1` 会话。

规范文件：[`docs/api/openapi.yaml`](api/openapi.yaml)。领域说明：[`skills/aim-openapi-domain/SKILL.md`](../skills/aim-openapi-domain/SKILL.md)。

## 1. 概念

- **应用（app）**：拥有独立 `app_id`、owner、名称/资料与 `kind=service|bot`。主 IM 仅保存通用影子身份 `shadow_user_id`（`user_info.user_type='external'`）。
- **凭证（credential）**：明文前缀 `aim_oa_`，仅在签发/轮换时返回一次；服务端只保存 SHA-256 哈希。运行请求使用 `Authorization: OpenAPI <credential>`。
- **安装（installation）**：应用通过安装授权进入主 IM 群聊或单聊，权限与事件投递均按安装状态控制。
- **ABAC 策略**：default deny → 显式 deny 优先 → allow；凭证 scopes、应用 kind、安装状态、会话、Webhook 订阅都是策略输入属性。
- **事件**：复用 `aim-message-transfer` / `aim-conversation-events` topic，OpenAPI 使用独立消费组 `aim-openapi-message-transfer` / `aim-openapi-conversation-events`；消息均由主 IM 权威归档。

## 2. 鉴权

管理端（应用、凭证、安装、策略、Webhook）：

```
Authorization: Bearer <user access token>
```

运行端（消息/会话/附件/Webhook）：

```
Authorization: OpenAPI aim_oa_<64 hex>
```

- 禁止使用旧 `Bot` 方案和旧 `/api/bot/v1`、`/api/user/bots` 路径（v1 已下线，旧 Token 不再有效）。
- 凭证缺失/格式错误/未知 → `40120`；已撤销或过期 → `40121`；应用被禁用 → `40122`；ABAC 拒绝 → `40320`；Webhook 配置非法 → `40020`；状态冲突 → `40920`。
- 响应统一为 `{"code":0,"msg":"ok","body":{...}}`；Snowflake ID 在 JSON 中均使用十进制字符串。

## 3. 管理 API（Bearer JWT）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/openapi/v2/apps` | 创建应用（`kind=service` 或 `bot`） |
| GET | `/api/openapi/v2/apps` | 列出当前用户应用 |
| GET/PUT/DELETE | `/api/openapi/v2/apps/:id` | 查看/更新/删除应用 |
| POST | `/api/openapi/v2/apps/:id/enable` | 启用应用（同步启用影子身份） |
| POST | `/api/openapi/v2/apps/:id/disable` | 禁用应用并撤销全部凭证 |
| POST | `/api/openapi/v2/apps/:id/credentials` | 签发凭证（返回明文一次） |
| GET | `/api/openapi/v2/apps/:id/credentials` | 列出凭证 |
| POST | `/api/openapi/v2/apps/:id/credentials/:credential_id/rotate` | 轮换凭证 |
| DELETE | `/api/openapi/v2/apps/:id/credentials/:credential_id` | 撤销凭证 |
| POST | `/api/openapi/v2/apps/:id/installations` | 安装到群聊 |
| GET | `/api/openapi/v2/apps/:id/installations` | 列出安装 |
| DELETE | `/api/openapi/v2/apps/:id/installations/:conversation_id` | 卸载 |
| POST | `/api/openapi/v2/apps/:id/direct-conversation` | 创建与应用的直聊会话并安装 |
| GET/PUT | `/api/openapi/v2/apps/:id/policies` | 读取/替换 ABAC 策略 |
| GET/PUT/DELETE | `/api/openapi/v2/apps/:id/webhook` | 管理 Webhook |

`kind=bot` 仅自动应用 Bot 默认策略模板；`service` 与 `bot` 使用同一套 API、数据表、桥接与权限引擎。

### ABAC 策略示例

```json
{
  "rules": [
    {
      "subject": "credential:*",
      "resource": "conversation",
      "action": "message.send",
      "effect": "allow",
      "priority": 10,
      "conditions": [
        {"attribute": "scopes", "operator": "contains", "value": "message.send"},
        {"attribute": "installation_status", "operator": "eq", "value": "active"}
      ]
    },
    {
      "subject": "credential:*",
      "resource": "conversation",
      "action": "message.send",
      "effect": "deny",
      "priority": 999
    }
  ]
}
```

支持的运算符：`eq/ne/in/not_in/prefix/suffix/contains/not_contains/exists/not_exists`；未知运算符或策略加载失败会拒绝请求。

## 4. 运行 API（OpenAPI Credential）

| 方法 | 路径 | 所需 scope |
| --- | --- | --- |
| GET | `/api/openapi/v2/me` | 任意有效凭证 |
| GET | `/api/openapi/v2/conversations` | `conversation.list` |
| GET | `/api/openapi/v2/conversations/:id/history` | `conversation.history` |
| GET | `/api/openapi/v2/conversations/:id/messages` | `conversation.history` |
| GET | `/api/openapi/v2/conversations/:id/members` | `conversation.members` |
| POST | `/api/openapi/v2/conversations/:id/read-receipt` | `receipt.write` |
| GET | `/api/openapi/v2/conversations/:id/read-states` | `receipt.read` |
| POST | `/api/openapi/v2/messages` | `message.send` |
| GET | `/api/openapi/v2/attachments/:id/download` | `attachment.download` |
| GET/PUT/DELETE | `/api/openapi/v2/webhook` | `webhook.manage` |

发送消息示例：

```bash
curl -X POST \
  -H "Authorization: OpenAPI aim_oa_<credential>" \
  -H "Content-Type: application/json" \
  -d '{"conversation_id":"1","message_type":"text","content":"hello","client_msg_id":"uuid"}' \
  http://127.0.0.1:8890/api/openapi/v2/messages
```

`client_msg_id` 幂等；消息通过 `logic.MessageService.IngestMessage` 进入主 IM 消息链路，主 IM 仍执行成员与权限兜底。

消息分页接口 `GET /api/openapi/v2/conversations/:id/messages`：

- 参数：`cursor_id`（消息 ID，可选）、`direction=forward|backward`（默认 `backward`）、`limit`（默认 50，上限 100）。
- `forward` 返回 `cursor_id` 之后的消息（省略 `cursor_id` 从最早消息开始）；`backward` 返回 `cursor_id` 之前的消息（省略 `cursor_id` 返回最新一页）。游标本身不包含在结果中。
- 两种方向都按 `seq` 升序返回 `messages`，响应带 `next_cursor_id`（`forward` 为最新返回消息，`backward` 为最旧返回消息）和 `has_more`，客户端可直接合并增量缓存。
- 该接口只返回消息，不返回 `read_states`，`read_details` 为空；已读状态使用 `/read-states`。
- 权限与历史接口一致：需要 `conversation.history` scope、ABAC 允许且应用在当前会话的安装为 `active`。

## 5. Webhook

- 每个应用一份 Webhook URL，事件当前支持 `message.created`；可通过 `conditions` 指定触发条件：`conversation_ids`（限定会话）、`message_types`（限定消息类型）、`keywords`（内容命中任一关键词，大小写不敏感）、`mention_me`（仅 `@` 本应用）。各条件间为 AND，留空/为 `false` 表示不限制。
- 请求头：`X-AIM-Signature: sha256=<hmac-sha256 hex>`、`X-AIM-Event-ID`。
- 签名密钥：服务端存 `secret_hash`，签名计算使用 `HMAC-SHA256(key=sha256(plaintext_secret), body)`（`openapiwebhook`/`openapi_sdk` 已封装）。
- `event_id = message.created:<message_id>`；payload 只携带消息游标 `cursor: {created_at, message_id}`，不内联消息内容、发送者或 `mentions`，具体消息由外部服务调用 `GET /api/openapi/v2/conversations/:id/messages`（或历史接口）按需拉取。
- 投递语义为**至少一次**：同一 event_id/delivery ID 会贯穿重试，接收方必须幂等。失败按指数退避重试，超过上限进入 dead，可运维手工重放。
- 订阅配置与每次投递都会执行 ABAC；应用禁用、安装撤销或策略 deny 后不再投递。

## 6. Go SDK

```go
import openapisdk "github.com/hellopoisonx/aim/openapi_sdk"

// 管理 API（用户 JWT）
mgmt, _ := openapisdk.NewManagementClient("http://127.0.0.1:8890", os.Getenv("AIM_ACCESS_TOKEN"))
app, _ := mgmt.CreateApp(ctx, openapisdk.CreateAppRequest{Kind: openapisdk.KindService, Name: "my-service"})
cred, _ := mgmt.CreateCredential(ctx, app.App.AppID, openapisdk.CreateCredentialRequest{})

// 运行 API（OpenAPI 凭证）
client, _ := openapisdk.NewClient("http://127.0.0.1:8890", cred.PlaintextSecret)
me, _ := client.GetMe(ctx)
```

`openapi_sdk.AsyncProcessor` 支持 Webhook 验签、去重、异步处理与运行时 `UpdateSecret`。

## 7. 运维与迁移

- 管理控制台：`http://127.0.0.1:8890/`（内嵌于 openapi 二进制，无需额外静态部署）；直连 `:8890` 时账号登录默认请求 `http://127.0.0.1:8888/api/auth/*`，生产建议反向代理同源转发 `/api/auth/*` 到网关，或使用令牌导入。
- 独立数据库 `aim_openapi`；Compose 服务 `aim-openapi`（`8890`）与 `openapi-migrate`。
- 旧 v1 Bot 数据表保留为历史数据，不再读写；验收后可按 `scripts/migrations/cleanup_legacy_bot_tables.sql` 显式清理，脚本不删除旧 `user_type='bot'` 用户。
- 多实例部署必须为每个 OpenAPI 实例提供唯一 `AIM_OPENAPI_MACHINE_ID`。
