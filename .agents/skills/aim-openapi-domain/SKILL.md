---
name: aim-openapi-domain
description: AIM 的 OpenAPI 应用接入平台域（app/openapi/api）。覆盖外部应用（kind=service/bot）、凭证、安装授权、ABAC、Webhook、主 IM OpenAPIBridgeService、aim_openapi 数据模型与 openapi_sdk。
---
# aim-openapi-domain

## 使用范围

当需求涉及以下任一项时使用：

- 第三方服务或 Bot 通过 `Authorization: OpenAPI <credential>` 调用 `/api/openapi/v2/*`
- 用户通过 Bearer JWT 在 `/api/openapi/v2/apps*` 管理外部应用、凭证、安装、ABAC 策略与 Webhook
- OpenAPI 应用的消息/会话/已读/附件接入，主 IM 影子身份 `user_info.user_type='external'`
- `aim_openapi` 数据库、`openapi_apps/credentials/installations/policies/webhooks/event_receipts/webhook_deliveries`
- 独立消费组 `aim-openapi-message-transfer` / `aim-openapi-conversation-events` 与 Webhook 投递
- Go SDK `openapi_sdk`
- 用户侧管理控制台由 openapi 服务托管在 `GET /`（`internal/web` 内嵌静态资源）

## 核心模型

- **平台主体是 OpenAPI 应用**：`kind=service` 是通用后端接入，`kind=bot` 是交互式 Bot 形态与默认策略模板；二者使用同一 API、表、桥接和事件链路。
- 外部应用拥有独立 `app_id`，主 IM 仅保存通用 `shadow_user_id`（`user_type='external'`）用于成员与消息寻址。
- 凭证明文前缀 `aim_oa_`，仅签发/轮换时返回一次，服务端只存 SHA-256 哈希。
- 权限使用 ABAC：default deny → 显式 deny 优先 → allow；凭证 scopes 是策略输入属性。
- 主 IM 保留消息/会话权威数据；OpenAPI 不连接 `aim_logic` 数据库，只经内部 `OpenAPIBridgeService` RPC。

## 模块边界

| 位置 | 职责 |
| --- | --- |
| `app/openapi/api` | 独立 HTTP 服务（`:8890`），管理 API + 运行 API + ABAC + consumers + webhook dispatcher + reconciler；`GET /` 托管用户侧管理控制台 |
| `app/openapi/api/internal/web` | 内嵌静态管理前端（`assets/index.html`、`app.js`、`styles.css`），管理应用/凭证/安装/策略/Webhook |
| `app/openapi/api/model/migrations` | `aim_openapi` 幂等 schema |
| `app/openapi/api/internal/authz` | ABAC 规则、默认 service/bot 模板、策略版本缓存 |
| `app/openapi/api/internal/service` | 应用/凭证/安装/策略/Webhook/运行时/投递/对账业务 |
| `app/openapi/api/internal/mqs` | 独立消费组、Webhook 调度器、生命周期对账器 |
| `app/logic/rpc/logic.proto` | `OpenAPIBridgeService` 内部桥接 RPC |
| `app/logic/rpc/internal/logic/openapibridgeservice` | 影子身份、安装/direct、消息、历史、成员、已读桥接 |
| `app/shared/openapiwebhook` | Webhook envelope（只携带消息游标）与 HMAC-SHA256 共享契约 |
| `openapi_sdk` | Go 客户端与异步 Webhook 处理器 |

## 数据模型（aim_openapi）

- `openapi_apps`：`app_id`、owner、kind、状态、唯一 `shadow_user_id`、`policy_version`
- `openapi_credentials`：凭证哈希、scopes JSONB、到期/撤销时间
- `openapi_installations`：app + conversation 安装状态、安装/撤销时间、部分唯一索引
- `openapi_policies`：ABAC 规则、结构化 conditions JSONB、优先级与 effect
- `openapi_webhooks`：每 app 一份 URL/secret_hash/events
- `openapi_event_receipts`：确定性 event_id 去重
- `openapi_webhook_deliveries`：`(app_id,event_id)` 唯一、attempts、next_attempt_at、status

## 接入流程

1. 用户在 `/api/openapi/v2/apps` 创建应用（`kind=service` 或 `kind=bot`），服务生成 app_id/shadow_user_id，先写 `provisioning`，调用 `EnsureShadowIdentity` 成功后装默认策略并激活。
2. 用户签发凭证，通过配置 ABAC 策略与 Webhook 控制外部应用能力。
3. 用户通过 `/apps/:id/installations` 或 `/direct-conversation` 将应用安装到群/单聊；桥接复用主 IM 会话成员逻辑。
4. 外部应用使用 `Authorization: OpenAPI aim_oa_...` 调运行 API；消息写入复用 logic `MessageService.IngestMessage`（`device_id=openapi:<app_id>`），主 IM 仍做成员/权限兜底。
5. 消息/系统事件复用现有 `aim-message-transfer` 与 `aim-conversation-events` topic，OpenAPI 只新增独立消费组，不修改生产者。
6. Webhook 使用至少一次投递、确定性 event_id、HMAC-SHA256、指数退避、dead/手工重放；payload 只推送消息游标 `cursor: {created_at, message_id}`，外部服务按需调用 `GET /conversations/:id/messages`（支持 `cursor_id` 前向/后向分页）拉取消息。

## 错误码

| code | 含义 |
| --- | --- |
| 40120 | 凭证缺失/格式错误/未知 |
| 40121 | 凭证已撤销或过期 |
| 40122 | 外部应用被禁用 |
| 40320 | 凭证缺少 ABAC 权限 |
| 40020 | Webhook 配置非法 |
| 40021 | 应用请求非法 |
| 40920 | 应用/安装状态冲突 |

## 反模式

- 不要为 `kind=bot` 建独立表或独立权限体系。
- 不要让 OpenAPI 服务直连 `aim_logic` 数据库。
- 不要新增 Bot 消息 topic；复用现有 topic + 独立 consumer group。
- 不要对 Webhook 宣称 HTTP 恰好一次；依 event_id/delivery 幂等为至少一次。
- 不要在 `aim_logic` 对账时擅自把已被主 IM 管理员移除的影子成员重新加回；应标记安装 `error` 并告警。
- 不要让策略加载/评估失败时放行；必须 fail-closed。

## 测试

- 端到端套件：`dev-tool/e2e/openapi_e2e.py`（基于 `dev-tool/testsdk` 的 OpenAPI 原语，见 `skills/aim-dev-tool/references/testsdk.md`）。
  覆盖管理面、运行面、错误码负例（40120/40121/40122/40320/40020/40920/40000/40300/40400）、Webhook 投递与 HMAC 验签、与 gateway WS 交叉。
- 40122 只能通过 `--db-negative`（SQL 把应用置为 `disabled`）覆盖：公开 API 禁用应用会同时撤销全部凭证，返回 40121。
- Webhook 接收端跑在宿主机，投递方在容器内时用 `--webhook-host`（默认自动探测 `aim-openapi` 所在 docker 网络网关）。
- 应用发送者不回调自身 Webhook；Webhook 只携带消息游标，不内联发送者、内容或 mentions。

## 参考资料

- 开发者指南：`docs/openapi-developer-guide.md`
- OpenAPI 规范：`docs/api/openapi.yaml`
- Gateway 人类接口规范：`docs/api/gateway-openapi.yaml`
- Go SDK：`openapi_sdk/`
