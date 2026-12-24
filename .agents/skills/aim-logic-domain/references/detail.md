# 模块需求定义

提供消息投递的判断依据和业务逻辑支撑。

- User/Relationship Service(用户与社交):持有用户资料表、好友申请、黑名单、群组元数据、群成员禁言/转让
- Message Archive Service(消息持久化):从 RocketMQ 异步消费消息,写入 PostgreSQL 分区表 + JSONB;提供 tsvector 全文搜索、历史回溯接口
- Billing & Quota Service(计费管理):平台点数扣费、计费流水审计(PostgreSQL 持久化);实时限额通过 Redis 滑动窗口实现,避免 PostgreSQL 往返延迟
- Content Moderation(内容审核):作为共享库(in-process)供 aim-core 和 aim-ai 同步调用;异步审计日志由独立 worker 处理

## 当前落地范围

- `app/logic/rpc/logic.proto` 定义 `PermissionService`、`UserService`、`ConversationService` 与 `FriendshipService`(四个 gRPC 服务)。
- `CheckMessagePermission` 是 aim-core 在接受消息进入 RocketMQ 前查询的业务上下文接口。
- 当前实现通过 `PermissionChecker` 接口隔离关系/群组策略,默认 scaffold 使用 deny-all fail-closed;真实用户、好友、黑名单、群成员禁言数据模型后续通过 GORM DAO 接入后替换默认 checker。
- 用户资料由 `user_info` 表持有,schema 位于 `app/logic/rpc/model/migrations/003_user_info.sql`,依赖 `app/logic/rpc/model/migrations/000_extensions.sql` 中的 `pg_trgm` 扩展支持昵称模糊检索。
- `app/logic/rpc/model/dao/user.go` 定义用户资料 DAO;业务封装在 `app/logic/rpc/internal/service/user_info_service.go`,RPC 逻辑在 `app/logic/rpc/internal/logic/userservice`。
- 用户资料 avatar 业务默认值:`UserInfoService.CreateUserInfo` 和 `UpdateUserInfoProfile` 必须在写库前将空字符串 avatar 归一化为 `https://implement.me`,否则显式空字符串会覆盖 PostgreSQL `DEFAULT`。
- `UserService.GetUserInfoByNickname` 仅提供内部昵称精确查询;nickname 不唯一,对外 gateway `GET /api/users/by-name/:name` 必须使用 `SearchUserInfoByNickname` 走 PostgreSQL `pg_trgm`/GIN 模糊查询并返回用户列表。gateway `GET /api/users/by-id/:id` 使用 `GetUserInfo` 查询单个用户详情。
- 用户注册同步:auth 服务通过 RocketMQ 发布 `UserCreatedEvent`(topic: `aim-user-events`),logic 服务的 `UserCreatedConsumer`(`app/logic/rpc/internal/mqs/user_created_consumer.go`)消费该事件并调用 `UserInfoService.CreateUserInfo`;事件携带 `traceparent`/`tracestate` 并在消费侧恢复 context 后创建 `logic.rocketmq.user_created.consume` consumer span;`ErrUserExists` 被视为幂等成功,其他错误向上传播;如果 `UserInfoService` 未配置(通常是 Postgres 不可用或未配置),消费者必须返回错误而不是静默跳过,避免 RocketMQ offset 提交后丢失 `user_info` 投影;`UserCreatedConsumerConf` 配置 consumer 名称为 `logic-user-created-consumer`、group 为 `aim-logic-user-created`、topic 为 `aim-user-events`。
- 消息归档同步:`ArchiveConsumer` 消费 core 发布到 `aim-message-transfer` 的 transfer event,消费侧恢复 `traceparent`/`tracestate` 并创建 `logic.rocketmq.archive.consume` consumer span 后写入 PostgreSQL。
- 会话管理:`ConversationService` 提供 `CreateConversation`(创建私聊或群聊)和 `GetConversationHistory`(拉取消息历史,游标分页)。服务封装在 `app/logic/rpc/internal/service/conversation_service.go`,接口为 `ConversationQuerier`;RPC 逻辑在 `app/logic/rpc/internal/logic/conversationservice/`。DAO 位于 `app/logic/rpc/model/dao/conversation.go`(对话 CRUD + 成员查询)和 `app/logic/rpc/model/dao/message.go`(消息插入 + 历史分页查询)。
- 对话创建验证规则:`conversation_type` 必须为 `direct` 或 `group`;`direct` 类型必须恰好 2 个成员;`creator_id` 自动加入成员列表(如未在 member_ids 中)。**direct 类型会先在 `conversation_members` 表中查找已有活跃会话(Find-or-Create)**:通过 `GetDirectConversationByMembers(user_id1, user_id2)` 查询(self-JOIN `conversation_members`),找到则直接返回已有会话 ID,避免重复创建;`dao.ErrNotFound` 表示无已有会话,继续正常创建流程。
- 消息历史分页:首页查询使用 `ListMessagesByConversationInitial`(无游标);翻页使用 `ListMessagesByConversation`(基于 `(created_at DESC, id DESC)` 游标);每页默认 50 条,最大 100 条。
- 服务注册:`app/logic/rpc/logic.go` 启动时 `zrpc.MustNewServer(c.RpcServerConf, ...)` 自动调用 `internal.NewRpcPubServer` 把 `Etcd.Key: logic.rpc` + `ListenOn: 0.0.0.0:8082` 注册到 etcd（由 `figureOutListenOn` 自动把 `0.0.0.0` 解析为容器 IP / `POD_IP`）;`app/logic/rpc/etc/logic.yaml` 的 `Etcd` 块维护 `Hosts` / `Key` 两个字段。
- Docker Compose 配置: 分层 Compose 通过 `${AIM_CONFIG_DIR:-../config/local}/logic.yaml` 挂载到 `/app/etc/logic.yaml`,本地默认配置副本位于 `deploy/config/local/logic.yaml`;`app/logic/rpc/etc/logic.yaml` 保留给本地 `go run` / 单服务调试。Compose 内 `ListenOn` 为 `0.0.0.0:8082`,`Etcd.Hosts` 为 `[etcd:2379]`,`Etcd.Key` 为 `logic.rpc`,PostgreSQL 使用 `postgres:5432`,业务缓存 Redis 使用 `CacheRedis.Addr: redis:6379`(不要命名为 `Redis`,该字段名会与 `zrpc.RpcServerConf.Redis` 冲突),RocketMQ 使用 `rocketmq-proxy:8081`。服务启动前由 `logic-migrate` 容器调用 `deploy/scripts/migrate-postgres.sh` 初始化 `aim_logic` 数据库并按序执行 `app/logic/rpc/model/migrations/` 中的 schema migration。
- go-zero OTel/Tempo:`app/logic/rpc/etc/logic.yaml` 的 `Telemetry` 块使用 `Name: logic.rpc`、`Batcher: otlphttp`、`Endpoint: tempo:4318`、`OtlpHttpPath: /v1/traces`,由 `zrpc.RpcServerConf` 自动接入 RPC tracing。
- 配置加载测试:`app/logic/rpc/internal/config/config_test.go` 覆盖 `Telemetry`、`CacheRedis`、PostgreSQL、Etcd client 和 `UserCreatedConsumerConf` 配置。
- 好友关系：`FriendshipService` 提供 `AddFriend`（发送好友请求，幂等：已 pending/accepted 直接返回现有记录）、`ListFriendApplications`（查询当前用户收到的待处理好友申请）、`AcceptFriend`（接受好友请求）、`RejectFriend`（拒绝好友请求）和 `ListFriends`（列出已接受好友列表）。`friendships` 表 schema 位于 `app/logic/rpc/model/migrations/001_initial_permission.sql`（user_id, friend_id, status, created_at, updated_at），status 取值 `pending`/`accepted`/`blocked`。DAO 位于 `app/logic/rpc/model/dao/friendship.go`（UpsertFriendship, GetFriendshipByPair, ListPendingFriendApplications, ListFriends 等），业务封装在 `app/logic/rpc/internal/service/friendship_service.go`，RPC 逻辑在 `app/logic/rpc/internal/logic/friendshipservice/`。`database_permission_checker.go` 仍通过 `GetFriendshipBidirectional` 做投递权限校验，但对于非好友的 direct 会话，允许作为“临时会话”发送最多 `Dev.TemporaryConversationMessageLimit` 条消息（默认 10；设 0/负数表示不限制，仅供本地开发/压测使用；由 `CountMessagesByConversation` 检查已发送消息数），而非直接拒绝“not friends”。限额配置在 `app/logic/rpc/etc/logic.yaml` 的 `Dev:` 块下。
- 好友接口幂等保护:AddFriend 先通过 `GetFriendshipByPair` 检查正向关系,如已为 `pending` 或 `accepted` 则直接返回,防止 `UpsertFriendship(status=pending)` 将 `accepted` 降级。
- 测试覆盖率:`ConversationService` 服务层 91.6%(含 3 个去重测试用例),`ConversationService` RPC 逻辑层 89.4%;`FriendshipService` RPC 逻辑层 89.7%。

## 群管理

### 架构

群变更事件遵循统一模式：

```
┌─────────┐  事务消息  ┌────┐  commit 后可见  ┌──────┐  gRPC   ┌──────────┐  WS   ┌────────┐
│  Logic  │ ─────────→ │ DB │ ─────────────→ │ Core │ ──────→ │ Gateway  │ ────→ │ Client │
└─────────┘  half+本地事务 └────┘               └──────┘         └──────────┘       └────────┘
                          │                        │
                          │ aim-conversation-events │
                          └────────────────────────┘
```

- **先发 half message**：事件体（含 `target_user_ids`）在事务开启前就已确定，因此收件人列表来自事务前的成员读取
- **同一本地事务**：成员变更 + 写 `event_journal`（`event_uid = conversation.event:<message_id>`）；事务消息载荷为 `events.TransferEvent`（`is_system=true` + `target_user_ids`），系统消息不再在事务内 `tx.InsertMessage`，而是由 `SystemMessageConsumerConf` 复用 `ArchiveConsumer` 归档（分配 `seq` → 预热时间线窗口 → 发布 `TimelineEvent`）；未配置事务消息时保留事务内直插的降级路径
- **事务提交后**：commit half message；commit 丢失由 broker 回查 `event_journal` 决定，逻辑侧不再有发件箱轮询
- **Core 消费**：`DeliveryConsumer` 消费 `aim-conversation-events`（与用户消息同一处理器），按 `target_user_ids` 全量推送正文（不受大群阈值限制），`PushEvent`/`OfflinePushEvent` 携带 `is_system=true`；`TimelineConsumer` 跳过系统消息
- **is_system**：`PushMessageReq.is_system = true`（经 `PushEvent.IsSystem` 透传）区分群变更消息和普通消息

### 数据库迁移

`app/logic/rpc/model/migrations/004_group_management.sql`：

| 表 | 字段 | 说明 |
|----|------|------|
| conversations | `name VARCHAR(128) DEFAULT ''` | 会话名称；群聊为群名 |
| conversations | `avatar VARCHAR(512) DEFAULT ''` | 群聊头像 URL |
| conversations | `creator_id BIGINT DEFAULT 0` | 创建者/群主 |
| conversation_members | `role VARCHAR(16) DEFAULT 'member'` | 取值：owner / admin / member |

### 事务支持

`ConversationService` 通过 `ConversationTxRunner` 开启 GORM 事务：

```go
func (s *ConversationService) InTx(ctx context.Context, fn func(tx ConversationStore) error) error
```

- 生产实现由 `svc.conversationTxRunner` 包装 `(*dao.Store).WithTx`，事务内回调拿到绑定同一事务的 `*dao.Store`
- GORM 负责提交/回滚；业务错误返回后自动回滚
- 测试可传 nil txRunner 走单 store 回退路径

### 系统消息

群变更消息统一使用 `message_type="system"`、`sender_id=0` 写入 messages 表：

| 事件类型 | 触发场景 |
|---------|---------|
| `member_joined` | 添加成员 |
| `member_left` | 成员主动退群 |
| `member_removed` | 管理员移除成员 |
| `group_renamed` | 群聊改名 |
| `group_dismissed` | 群聊解散 |
| `group_avatar_changed` | 群头像变更 |

### target_user_ids 计算规则

| 事件 | target_user_ids 来源 |
|------|---------------------|
| `member_joined` | 变更后的全部成员（含新增） |
| `member_removed` | 变更前的全部成员（含将被移除的） |
| `member_left` | 变更前的全部成员（含退出者） |
| `group_renamed` | 当前全部成员 |
| `group_avatar_changed` | 当前全部成员 |
| `group_dismissed` | 解散前的全部成员 |

### CreateConversation 改造

- `CreateConversation` 新增 `name` 参数
- 创建者使用 `AddConversationMemberWithRole` 设置 `role = "owner"`
- 其他成员使用 `AddConversationMembers`（默认 role = "member"）

### 配置

`app/logic/rpc/internal/config/config.go` 新增：

```go
type Config struct {
    // ... 现有字段 ...
    ConversationEventProducerConf rocketmq.ProducerConf `json:",optional"`
}
```

`ServiceContext` 新增 `EventProducer *rocketmq.Producer`（构造时传入 `rocketmq.WithJournalChecker(store.DB())` 选项），并作为 `conversationTxRunner{store, producer}` 传入 `ConversationService`；`WithTransactionalEvents(topic)` 打开事件发布。`app/logic/rpc/etc/logic.yaml` 当前配置：

```yaml
ConversationEventProducerConf:
  Endpoint: rocketmq-proxy:8081
  Group: aim-logic-producer
  Topic: aim-conversation-events
```

## 边界

- aim-core 可以调用 aim-logic:查询会话成员、好友/黑名单、群成员禁言等投递判断依据。
- aim-logic 不依赖 aim-core 内部状态,也不负责消息投递、RocketMQ publish、gateway 推送。
- 实时限额拦截仍由 aim-core 热路径 Redis 滑动窗口负责;logic 只持久化计费/配额配置与审计。

## 时间线 seq 与游标拉取

- `messages.seq` 是每会话递增的时间线位置，`conversations.last_seq` 是当前高水位。二者由 `018_conversation_timeline.sql` 创建并按消息 `id`（Snowflake，时间有序）回填。
- `dao.Store.InsertMessage` 在一个事务内完成：按 `message.ID` 查已有行（命中返回已分配的 `seq` 与 `conversation_type`，保证重投幂等）→ `UPDATE conversations SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq, conversation_type`（会话不存在返回 `ErrNotFound` 回滚）→ 写入 `messages.seq`。
- `dao.Store.ArchiveMessage` 包装 `WithTx` + `InsertMessage`，供 `ArchiveConsumer` 使用（用户消息与系统消息共用）；只有未配置事务消息发布时 `ConversationService` 才在群管理事务内直接 `tx.InsertMessage`，配置事务消息后系统消息同样由 `ArchiveConsumer` 落库并分配 `seq`。
- `ArchiveConsumer` 归档成功后对所有会话预热时间线窗口并写高水位 `SetLatest(seq)`（仅 `group` 会话发布 `events.TimelineEvent{conversation_id, seq, message_id, sender_id, message_type, sent_at, device_id, trace}` 到 `aim-timeline-events`）；发布失败返回 error，broker 重投时幂等不重复分配 `seq`。预热失败或高水位写失败会 `MarkDirty`。
- `ConversationService.GetConversationTimeline(ctx, conversationID, afterSeq, limit)` 读取 `seq > afterSeq` 的消息（`ListMessagesAfterSeq`，`seq ASC`）；DB 回源时 `latest_cursor` 直查 `store.GetConversation` 绕过 `convCache`，回填窗口后 `SetLatest(conv.LastSeq)`。窗口命中要求 seq 连续且存在高水位（`Latest`），`has_more = next_cursor < latest`，高水位缺失或落后于页尾时回退 DB；DB 路径仍是 `has_more = next_cursor < latest_cursor`，空页保持 `afterSeq`。
- `GetConversationTimelineLogic` 填 `sender_info`（复用 `senderInfoForUser`）与 `seq`，不填 `read_details`（大群下 O(成员数×消息数)）；`is_system` 判定与 history 一致。
- 配置：`TimelineProducerConf`（Group `aim-logic-timeline`，Topic `aim-timeline-events`），`ServiceContext.StartTimelineProducer/StopTimelineProducer` 在 `logic.go` 挂接生命周期，未配置时 producer 为 nil 只记录 alert。

- 配置：`SystemMessageConsumerConf`（Group `aim-logic-system-message`，Topic `aim-conversation-events`）注册同一 `ArchiveConsumer`；`app/logic/rpc/etc/logic.yaml`、`deploy/config/{local,bench,prod.example}/logic.yaml` 均已配置。Bot/OpenAPI 接入见独立 `app/openapi/api` 与 `OpenAPIBridgeService`。


## 搜索权威投影与 source change 事件

- `SearchProjectionService` 实现位于 `internal/service/search_projection_service.go`，只读批量投影 DAO 在 `model/dao/search_projection.go`；会话/消息投影包含当前成员 `visible_user_ids`，好友投影仅包含 owner 的标签文本（用户改名无需重写好友/申请索引）。
- 用户/Bot 资料与状态、好友申请/接受/拒绝、好友标签增删改与设置、会话创建/成员增减/退群/解散/改名均在本地事务内发布 `events.SearchSourceChangedEvent` 到 `aim-search-source-events`（TRANSACTION）；事件只带 `event_id/op/source_type/source_id/occurred_at`。
- 会话变更同时发布系统消息 TransferEvent 与 search source event 时使用 `rocketmq.Producer.SendTransactionalBatch`，两条 half message 与业务行/event_journal 同事务提交。
- 旧聚合搜索实现、旧 `search_dao` 与旧索引由迁移 `019_drop_legacy_search_indexes.sql` 清理；保留 `pg_trgm` 和 `SearchUserInfoByNickname`。
