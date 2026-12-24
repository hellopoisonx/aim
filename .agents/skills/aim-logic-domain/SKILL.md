---
name: aim-logic-domain
description: aim 的逻辑域。对应 `logic` 模块。
---
# aim-logic-domain

## 如何使用

- 涉及功能及需求定义 -> `references/detail.md`
- 涉及接口 -> `references/api.md`

## 参考资料

- `references/detail.md`
- `references/api.md`

## 最近变更
- 2026-12-24: 修复好友标签重命名/删除在标签无好友绑定时发布空事务消息批次失败（`FriendshipTagService.runTagTx` 在无搜索事件时直接执行本地变更）。
- 2026-12-24: 修复 `MessageService.IngestMessage` gRPC 入口遗留 goctl 空桩（返回零值 `IngestMessageResp` 且无错误）。`messageservice/ingest_message_logic.go` 现映射请求并调用 `svcCtx.MessageService.IngestMessage`；`MessageService` 未装配时返回 `CodeInternal`。
- 2026-12-23: 会话成员变更（`ConversationService.postCommit`）与用户资料变更（`UserInfoService.delUserInfoCache`）通过共享 `CacheManager.Invalidate` 广播失效 core 的 `conv_recipients` / `sender_info` 缓存，避免 core 投递热路径读到过期成员或发送者信息。
- 2026-12-22: 搜索域拆分与引用-only 投影。新增独立 `app/search/rpc`（`search.rpc`、`aim_search`、五类独立消费组）与 `SearchProjectionService`（`GetSearchProjection`/`ListSearchProjections`），logic 删除旧 `SearchService`、旧 search DAO 与迁移 `019_drop_legacy_search_indexes.sql`；用户/Bot 资料、好友/申请、标签、会话/成员/解散等变更通过 `SearchSourceChangedEvent`（`aim-search-source-events` TRANSACTION）在本地事务内发布，会话变更与系统消息合并使用 `SendTransactionalBatch`。详见 `aim-search-domain` Skill。
- 2026-12-21: 修复大成员群建群/群成员变更超时（200 成员曾触发 gateway→logic 默认 2s deadline）。`CreateConversation` 的会话+成员写入改为单事务并批量插入（`AddConversationMembersBatch`）；`AddGroupMembers` 改为批量插入新成员；`syncRoles` 改为 `GetUserTypes` 一次查询成员类型 + `Authorizer.ReplaceConversationRoles`（先清域、再单批 `AddPolicies`，失败保持 fail-closed），覆盖 Remove/Leave/Grant/Revoke/Transfer 等所有角色重建路径；`RemoveGroupMembers` 校验复用一次成员查询；`CreateConversation` 在角色同步失败时删除已建会话与成员做补偿。DAO 实现 Casbin `persist.BatchAdapter`，gateway `LogicRpc.Timeout` 配为 5000ms 作为兜底。实测 150 成员建群 65.5ms、200 成员 79.9ms，成员数与 `casbin_rule` 规则数一致。
- 2026-12-20: 系统消息并入用户消息归档路径并取消窗口固定 `HasMore=true`。群系统消息不再在群管理事务内 `tx.InsertMessage`，改为与变更同事务发布 `events.TransferEvent`（`is_system=true` + `target_user_ids`）到 `aim-conversation-events`；logic 新增 `SystemMessageConsumerConf`（Group `aim-logic-system-message`）复用同一 `ArchiveConsumer` 落库/分配 `seq`/预热窗口/发布 `TimelineEvent`（未配置事务消息时保留事务内直插降级路径）。`TimelineWindow` 新增单调节点 `prefix:conv:latest` 高水位（`SetLatest`/`Latest`）；`ArchiveConsumer` 对所有会话预热并记录 `seq`，DB 回源读记录 `conv.LastSeq`；`GetConversationTimeline` 窗口命中改为 `has_more = next_cursor < latest`（高水位缺失或落后时回退 DB）。
- 2026-12-20: 大群读扩散的消息正文预热。新增 `service.TimelineCache`（`RedisTimelineCache` 适配 `shared/cache.TimelineWindow`）；`ArchiveConsumer` 落库成功后对 `group` 会话把该消息写入时间线窗口（窗口写在发布 `TimelineEvent` 之前，保证客户端收到游标时正文已就绪），失败则 `MarkDirty`；`ConversationService.GetConversationTimeline` 优先读窗口（要求 seq 连续无空洞，否则回源 `store`），数据库读回的窗口也会回填。配置新增 `TimelineCache` 块（`Disabled`/`MaxEntries`/`TTLSeconds`/`Prefix`），无 Redis 时整体降级为直查 PostgreSQL。
- 2026-12-19: 每会话时间线 seq 与游标拉取。migration `018_conversation_timeline.sql` 给 `messages` 加 `seq`、给 `conversations` 加 `last_seq` 并按 `id` 回填；DAO `InsertMessage` 在事务内 `UPDATE conversations SET last_seq = last_seq + 1 ... RETURNING last_seq, conversation_type` 后写 `messages.seq`，按消息 ID 幂等；新增 `ArchiveMessage`（自带 `WithTx`）与 `ListMessagesAfterSeq`。`ArchiveConsumer` 改为 `ArchiveMessage`，提交后对 `group` 会话发布 `events.TimelineEvent` 到 `aim-timeline-events`（NORMAL），发布失败返回 error 由 broker 重投。新增 `ConversationService.GetConversationTimeline`（`latest_cursor` 直查 store 绕过会话缓存），`logic.proto` 新增 `GetConversationTimeline`、`MessageItem.seq`、`ConversationResponse.timeline_cursor`；`TimelineProducerConf` 接入 `ServiceContext`（`TimelineProducer`，nil 安全）。
- 2026-11-05: 授权统一到 Casbin，并接收消息写入口。新增 `app/logic/rpc/internal/service/rbac`（Casbin v3；`persist.Adapter` 由 `model/dao` 的 GORM 实现，只持久化 g 规则，p 规则每次启动内存注入）+ 迁移 `016_casbin_rule.sql`（按 `conversation_members` 回填）。身份模型 `user:<id>` / `bot:<id>`，域 `conv:<id>`，动作 `group.own|group.manage|message.send`；bot 可 admin 但永不 owner（`TransferGroupOwner` 拒绝 bot 目标）。`ConversationService` 的角色判断改为 `requireAct`（nil authorizer 时回退成员 role），群管理写操作同步 g 规则；`DatabasePermissionChecker.checkGroupPermission` 的成员判定改为 Casbin `message.send`。新增 `MessageService.IngestMessage`（`internal/service/message_service.go`）承接原 core Transfer：校验→Redis 幂等→进程内权限→附件校验→Snowflake→发布 `aim-message-transfer`；checker 未配置时 `CodeInternal` fail-closed。新增配置 `TransferProducerConf`（group `aim-logic-transfer`）与 `AttachmentRpc`。

- 2026-11-01: 迁移到 RocketMQ 事务消息。`ConversationEventProducerConf` 改为 `rocketmq.ProducerConf`；群管理 5 个方法改为「先算 `target_user_ids` 并发送 half message → 同一本地事务写业务行 + `event_journal`（`event_uid = conversation.event:<message_id>`）→ commit」，`WithOutbox` 换成 `WithTransactionalEvents`，`ConversationTxRunner` 增加可选的 `TransactionalConversationTxRunner.WithEventTx`。`aim-conversation-events` 为 TRANSACTION 类型（不再保序，聊天顺序由 `aim-message-transfer` FIFO 承担）；删除 `OutboxPoller` 与 `outbox_records`（migration `015_event_journal.sql`）。
- 2026-10-29: 数据访问从 sqlc 迁移到 GORM DAO。`app/logic/rpc/model/dao` 按聚合提供用户、会话、消息、好友/标签、Bot、已读游标方法；服务与消费者只依赖 DAO/ORM 类型，事务统一走 `WithTx`（群管理事件走 `WithEventTx` 事务消息）。sqlc 生成代码、`queries/`、`sqlc.yaml` 已删除。
- 2026-05-29: 修复统一搜索 gRPC 注册。`app/logic/rpc/logic.go` 现在注册 `SearchServiceServer`，避免 gateway `GET /api/search` 调用 `UnifiedSearch` 时收到 gRPC `Unimplemented`。新增注册回归测试覆盖 `logic.SearchService`。
- 2026-05-29: 好友多标签管理。新增 `friend_tags` / `friend_tag_assignments` 表（迁移 `012_friend_tags_and_search.sql`）；`FriendshipService` 新增 `CreateFriendTag/RenameFriendTag/DeleteFriendTag/ListFriendTags/SetFriendTags/RemoveFriendTag` 六个 RPC；`ListFriends` 查询支持按 `tag_id/tag_name` 过滤，响应新增 `tags` 字段。详见 `references/api.md` §好友标签 RPC。
- 2026-05-29: 统一搜索落地。新增 `SearchService` 及 `UnifiedSearch` RPC，支持按用户/好友/会话/消息多 scope 搜索，消息按游标分页、返回高亮 snippet；搜索通过 SQL `pg_trgm`/`tsvector` 与 `ILIKE` 兜底上实现中文短词匹配。消息搜索通过 JOIN `conversation_members` 做访问控制。详见 `references/api.md` §搜索服务。
- 2026-05-28: logic 接入共享两级缓存：权限检查热路径缓存会话、成员、好友关系和 user_type；UserInfo/BotToken/ConversationService 接入缓存并在用户、好友、会话写操作后主动失效，`logic.yaml` 新增 `Cache` 配置块。
- 2026-05-28: `app/logic/rpc/etc/logic.yaml` 已启用 `ConversationEventProducerConf`，logic 在群管理事务提交后会将系统消息事件发布到 `aim-conversation-events`，由 core 的 `ConversationEventConsumer` 推送到 Gateway。
- 2026-05-27: `DatabasePermissionChecker` 对 direct 会话新增 Bot 识别：当发送者或对端 `user_info.user_type='bot'` 时，非好友关系仍保留 block 拦截但跳过临时会话累计消息上限，避免 user ↔ echo-bot 对话达到 10 条后被误判为临时会话限额耗尽。
- 2026-05-25: ArchiveConsumer 修正 `messages.content` JSONB 写入：附件消息等合法 JSON 内容按 JSON object 保存，普通文本消息仍按 JSON string 保存，避免附件 `aim.attachment.v1` 被二次编码。
- 2026-05-25: 修复 direct 会话好友权限校验误用 `conversation_id` 作为好友 `friend_id` 的问题。`DatabasePermissionChecker` 现在先从 `conversation_members` 解析发送者与对端成员，再用对端用户 ID 查询 `GetFriendshipBidirectional`，避免已成为好友后仍被判定为临时会话；同时拒绝非成员或成员数异常的 direct 会话发送。
- 2026-05-24: `ListFriends` 查询改为双向归一化：同时读取 `user_id = 当前用户` 与 `friend_id = 当前用户` 的 accepted 关系，并统一返回 `user_id=当前用户 / friend_id=对端用户`，兼容历史单向 accepted 数据导致 presence/好友快照不对称的问题。
- 2026-05-24: 修复历史消息内容从 `messages.content` JSONB 读取后透传 JSON 字符串字面量的问题。`GetConversationHistory` 现在会对 JSONB 字符串执行 `json.Unmarshal`，避免 Desktop/REST 历史消息展示多出首尾两个 `"`；非字符串 JSON（如系统消息对象）保持 JSON 文本。
- 2026-05-24: 成员详情查询新增 `display_name` 字段。`GetConversationMembersDetail` SQL JOIN 新增 `ui.nickname AS display_name`，`MemberDetail` struct 新增 `DisplayName` 字段，`GetConversationMembersDetail` 映射行更新。`GetConversationHistory` 现在填充 `MessageItem.IsSystem`（`sender_id==0 && message_type=="system"`）、`ReadStateItem` 的 email/avatar/display_name（来自成员列表）、`MessageReadDetailItem.DisplayName`。`SenderInfo` 填充新增 `DisplayName`。
- 2026-05-23: 已读回执服务落地。新增 migration `005_conversation_read_states.sql` 与 sqlc queries `read_state.sql`（`UpsertConversationReadState` 用 `GREATEST` 保证单调递增）；`ConversationService` 新增 `UpdateReadReceipt`（校验会话存在 + 成员身份 + 三字段合法）与 `ListConversationReadStates`；`GetConversationHistory` 同步返回会话成员的已读游标。
- 2026-05-22: 新增群管理功能：`ConversationService` 新增 6 个 RPC（AddGroupMembers, RemoveGroupMembers, LeaveGroup, DismissGroup, UpdateGroupInfo, GetConversationMembersDetail）；数据库迁移 `004_group_management.sql` 为 conversations 表添加 name/avatar/creator_id 字段、conversation_members 表添加 role 字段；logic 通过 `aim-conversation-events` 事务消息 topic 生产群变更事件通知 core；`CreateConversation` 支持 name 参数且创建者 role 设为 owner。详见 `references/detail.md` §群管理 和 `references/api.md` §群管理 RPC。
- 2026-05-22: 新增 `config.DevConf` 及 yaml `Dev:` 块，提供 `TemporaryConversationMessageLimit`（默认 10，设 0/负数为不限制）；`DatabasePermissionChecker` 新增 `NewDatabasePermissionCheckerWithLimit` 构造函数。仅供本地开发 / 压测使用，生产保持默认。
- 2026-05-19: logic RPC 本地 docker 监听/注册端口从 8080 调整为 8082，避免与 core RPC 端口冲突。
- 2026-05-19: 为 logic 消息消费者补充 span.RecordError 观测，并修复 WS ACK 冲突映射；接入 RPC 统一 unary 错误拦截器。
- 2026-05-20: ConversationService RPC 暴露 GetConversationMembers，用于 core 投递链路查询 direct/group 会话成员。
- 2026-05-21: direct 会话去重（Find-or-Create）：`CreateConversation` 在 direct 类型下先通过 `GetDirectConversationByMembers` 查找已有活跃会话，找到则直接返回，避免创建重复的直接会话。
- 2026-05-21: ConversationService RPC 新增 `GetUserConversations`，返回指定用户参与的所有会话列表（通过 `GetConversationsByUserID` 查询）；该接口用于 gateway `GET /api/conversations` 端点。
