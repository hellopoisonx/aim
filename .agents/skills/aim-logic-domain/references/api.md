# 接口定义

## PermissionService RPC

Proto 定义：`app/logic/rpc/logic.proto`，生成的 pb 代码在 `app/logic/rpc/pb/`。

### PermissionService

```protobuf
service PermissionService {
  // CheckMessagePermission checks whether a sender can publish into a conversation.
  // aim-core calls this before accepting a message into the broker.
  rpc CheckMessagePermission(CheckMessagePermissionReq) returns (CheckMessagePermissionResp);
}

message CheckMessagePermissionReq {
  int64 sender_id = 1;
  int64 conversation_id = 2;
  // message_type must be a short client-supported type such as text/image/file/voice/video.
  string message_type = 3;
  // mentions is capped by the logic service before policy evaluation.
  repeated int64 mentions = 4;
}

message CheckMessagePermissionResp {
  bool allowed = 1;
  int32 biz_code = 2;
  string reason = 3;
}
```

### 返回码约定

- `biz_code=0`：允许发送。
- `biz_code=40000`：参数校验失败。
- `biz_code=40300`：无权限，例如非会话成员、被禁言、被拉黑。
- `biz_code=40400`：会话不存在。
- 基础设施错误通过 gRPC `Internal` / `Unavailable` 返回，调用方按可重试错误处理。

### 安全约束

- 默认 `PermissionChecker` 必须 fail-closed，不允许使用 allow-all 作为生产默认值。
- `message_type` 长度上限为 32。
- `mentions` 最多 20 个用户 ID，且每个用户 ID 必须为正数。
- PermissionService 只应由授权内部服务调用；生产环境需要通过内网隔离或 mTLS 等方式保护服务间调用。

### 生成命令

从仓库根目录执行，避免生成冗余 `github.com/hellopoisonx/aim/...` 路径：

```bash
goctl rpc protoc app/logic/rpc/logic.proto --go_out=app/logic/rpc --go-grpc_out=app/logic/rpc --zrpc_out=app/logic/rpc --style go_zero -m
```

注意：由于 `logic.proto` 定义了多个 service（PermissionService、UserService、ConversationService），必须使用 `-m` 标志启用多 service 模式。

## ConversationService RPC

Proto 定义：`app/logic/rpc/logic.proto`，生成的 pb 代码在 `app/logic/rpc/pb/`。

### ConversationService

```protobuf
service ConversationService {
  // CreateConversation creates a new conversation (direct or group).
  rpc CreateConversation(CreateConversationReq) returns (CreateConversationResp);
  // GetConversationHistory retrieves message history for a conversation with cursor-based pagination.
  rpc GetConversationHistory(GetConversationHistoryReq) returns (GetConversationHistoryResp);
  rpc GetConversationTimeline(GetConversationTimelineReq) returns (GetConversationTimelineResp);
  // GetConversationMembers retrieves the member IDs for a conversation.
  rpc GetConversationMembers(GetConversationMembersReq) returns (GetConversationMembersResp);
  // GetUserConversations retrieves all conversations the user is a member of.
  rpc GetUserConversations(GetUserConversationsReq) returns (GetUserConversationsResp);
}

message GetUserConversationsReq {
  int64 user_id = 1;
}

message GetUserConversationsResp {
  repeated ConversationResponse conversations = 1;
}
```

### CreateConversation

- 请求：`CreateConversationReq`（conversation_type: "direct" 或 "group"、creator_id、member_ids 列表）
- 响应：`CreateConversationResp`（包含 `ConversationResponse`：id, conversation_type, is_active, created_at, member_ids）
- 业务逻辑：验证对话类型（direct 必须 2 人、group 可多人）、自动将 creator 加入成员列表。**对于 direct 类型，先查找是否已有两名成员相同的活跃会话（Find-or-Create）**，存在则直接返回已有会话；不存在才创建新会话。group 类型不做去重（成员可动态变化）。
- 服务层：`ConversationService.CreateConversation` → `GetDirectConversationByMembers`（direct 去重） → DAO `CreateConversation` + `AddConversationMemberWithRole`
- 服务层：`ConversationService.CreateConversation` → `GetDirectConversationByMembers`（direct 去重） → 单事务内 DAO `CreateConversation` + `AddConversationMembersBatch`（批量插入成员） → `postCommit` 调 `syncRoles`（`GetUserTypes` 批量查主体类型 + `Authorizer.ReplaceConversationRoles` 批量重建 Casbin 规则；失败时补偿删除刚创建的会话与成员）。`AddGroupMembers` 同样在事务内批量插入新成员，所有群管理角色重建均走批量路径。

### GetConversationHistory

- 请求：`GetConversationHistoryReq`（conversation_id、cursor_created_at 游标、cursor_id 游标、limit 分页大小）
- 响应：`GetConversationHistoryResp`（messages 列表、next_cursor_created_at、next_cursor_id、has_more）
- 分页规则：游标 `MessageCursor{CreatedAt, ID}` 零值返回最新一页；否则按 `(created_at, id)` 游标向前翻页；limit 默认 50，最大 100
- 服务层：`ConversationService.GetConversationHistory(ctx, conversationID, cursor conversation.MessageCursor, limit)` → DAO `ListMessagesByConversation`（单一方法，按游标是否为零值决定是否加游标谓词）
- 错误码：40000（conversation_id 必须正数）、40400（会话不存在）、50000（基础设施错误）

### GetConversationTimeline

- 请求：`GetConversationTimelineReq`（conversation_id、after_cursor、limit）
- 响应：`GetConversationTimelineResp`（messages 按 `seq` 升序、next_cursor、latest_cursor、has_more）
- 游标：`after_cursor` 是每会话 `seq`（`messages.seq`），0 表示从头；不是已读游标 `last_read_message_id`，也不是历史分页游标 `(cursor_created_at, cursor_id)`
- 分页规则：返回 `seq > after_cursor` 的消息，limit 默认 50，最大 100；`next_cursor` 为最后一条 `seq`（空页等于 `after_cursor`）；`latest_cursor` 直查 `conversations.last_seq`；`has_more = next_cursor < latest_cursor`
- 消息字段：`MessageItem.seq` 填每会话 `seq`；填 `sender_info`，`read_details` 为空（已读状态走 `PUSH_READ_RECEIPT` 与 history 的 `read_states`）
- 服务层：`ConversationService.GetConversationTimeline` → DAO `ListMessagesAfterSeq`；`latest_cursor` 用 `store.GetConversation` 绕过会话缓存
- 错误码：40000（conversation_id 必须正数、after_cursor 不能为负）、40400（会话不存在）、50000（基础设施错误）

### GetUserConversations

- 请求：`GetUserConversationsReq`（user_id）
- 响应：`GetUserConversationsResp`（conversations 列表，每个元素为 `ConversationResponse` 类型）
- 服务层：`ConversationService.GetUserConversations` → DAO `GetConversationsByUserID`
- 行为：查询 `conversation_members` 表关联 `conversations` 表，返回用户参与的所有会话（按 `created_at DESC` 排序）
- 错误码：40000（user_id 必须正数）、50000（基础设施错误）

### GetConversationMembers

- 请求：`GetConversationMembersReq`（conversation_id）
- 响应：`GetConversationMembersResp`（conversation_id 和 member_ids 列表）
- 服务层：`ConversationService.GetConversationMembers` → DAO `GetConversationMembers`
- 行为：查询指定会话的成员列表
- 错误码：40000（conversation_id 必须正数）、40400（会话不存在）、50000（基础设施错误）

### 数据与查询

- 对话创建：`app/logic/rpc/model/queries/conversation.sql` 包含 `CreateConversation`、`AddConversationMembers`、`GetConversationMembers`、`GetConversationsByUserID`、`GetDirectConversationByMembers`（direct 去重查询）
- 消息历史：`app/logic/rpc/model/queries/message.sql` 包含 `ListMessagesByConversation`（游标分页）、`ListMessagesByConversationInitial`（首页）、`CountMessagesByConversation`
- 服务封装：`app/logic/rpc/internal/service/conversation_service.go` 提供 `ConversationQuerier` 接口，封装 DAO 调用和业务逻辑（验证、错误映射、分页规范化）
- ID 生成：`app/logic/rpc/internal/service/conversation_helpers.go` 提供 `GenerateConversationID()`（时间戳+原子计数器，TODO: 替换为 snowflake）、`PGTimestamptzFromUnix`/`UnixFromPGTimestamptz` 时间戳转换

### 返回码约定

- 参数错误通过 `errorx.NewCodeError(40000, ...)` 返回 gRPC `InvalidArgument`。
- 会话不存在通过 `errorx.NewCodeError(40400, "conversation not found")` 返回 gRPC `NotFound`。
- 非成员访问通过 `errorx.NewCodeError(40300, "not a member of the conversation")` 返回 gRPC `PermissionDenied`。
- 基础设施错误通过 `errorx.NewCodeError(50000, "internal error")` 返回 gRPC `Internal`，不泄漏底层错误细节。

### 边界

- `ConversationService` 只负责会话管理和消息历史查询，不负责消息投递（由 `aim-core` Transfer 负责）。
- 对话创建返回的 `member_ids` 来自 `conversation_members` 表，确保与实际成员一致。
- 消息历史查询的游标基于 `(created_at DESC, id DESC)` 排序，保证消息时序有序且游标稳定。
- `aim-logic` 不导入 `aim-core`；`aim-core` 仍只通过 gRPC 查询业务上下文。

## UserService RPC

`UserService` 属于 User/Relationship Service，只维护用户资料数据；认证凭证、密码哈希、RefreshToken 仍由 `aim-auth` 的 `user_credentials` 和 Redis 会话持有。

### UserService

```protobuf
service UserService {
  rpc CreateUserInfo(CreateUserInfoReq) returns (CreateUserInfoResp);
  rpc GetUserInfo(GetUserInfoReq) returns (GetUserInfoResp);
  rpc GetUserInfoByEmail(GetUserInfoByEmailReq) returns (GetUserInfoResp);
  rpc GetUserInfoByNickname(GetUserInfoByNicknameReq) returns (GetUserInfoResp);
  rpc UpdateUserInfoProfile(UpdateUserInfoProfileReq) returns (UpdateUserInfoProfileResp);
  rpc UpdateUserInfoStatus(UpdateUserInfoStatusReq) returns (UpdateUserInfoStatusResp);
  rpc SearchUserInfoByNickname(SearchUserInfoByNicknameReq) returns (SearchUserInfoByNicknameResp);
}
```

### 数据与查询

- 表：`app/logic/rpc/model/migrations/003_user_info.sql` 中的 `user_info(id, email, status, nickname, avatar, created_at, updated_at)`。
- 扩展：`app/logic/rpc/model/migrations/000_extensions.sql` 中的 `pg_trgm`，用于 `idx_user_info_nickname_trgm` 和昵称相似度排序。
- 查询：`app/logic/rpc/model/dao/user.go`。
- `GetUserInfoByNickname` 是内部昵称精确查询；由于 nickname 不唯一，gateway `GET /api/users/by-name/:name` 必须调用 `SearchUserInfoByNickname`，使用 `pg_trgm`/GIN 支撑的模糊查询并返回列表。gateway `GET /api/users/by-id/:id` 调用 `GetUserInfo` 返回用户详情。

### 返回码约定

- 参数错误通过 `errorx.NewCodeError(40000, ...)` 返回 gRPC `InvalidArgument`。
- 用户不存在通过 `errorx.NewCodeError(40400, "user not found")` 返回 gRPC `NotFound`。
- 邮箱或 ID 唯一约束冲突通过 `errorx.NewCodeError(40900, "user already exists")` 返回 gRPC `AlreadyExists`。
- 数据库等基础设施错误通过 `errorx.NewCodeError(50000, "internal error")` 返回 gRPC `Internal`，不泄漏底层错误细节。
- `CreateUserInfo` 与 `UpdateUserInfoProfile` 在业务层将空字符串 avatar 归一化为 `https://implement.me`，与 `user_info.avatar` 的数据库默认值一致，避免显式 `""` 覆盖 DB default。

### 边界

- `UserService` 不存储 `password_hash`，也不签发 JWT。
- `aim-logic` 不导入 `aim-core`；`aim-core` 仍只通过 gRPC 查询业务上下文。

## FriendshipService RPC

`FriendshipService` 属于 User/Relationship Service，负责用户好友关系写入；`aim-core` 的投递校验继续通过 `PermissionService` 查询关系上下文。

### FriendshipService

```protobuf
service FriendshipService {
  // AddFriend sends a friend request or returns an existing pending/accepted direct relationship.
  rpc AddFriend(AddFriendReq) returns (AddFriendResp);

  // ListFriendApplications lists pending friend applications where the current user is the receiver.
  rpc ListFriendApplications(ListFriendApplicationsReq) returns (ListFriendApplicationsResp);

  // AcceptFriend accepts a pending friend request.
  rpc AcceptFriend(AcceptFriendReq) returns (AcceptFriendResp);

  // RejectFriend rejects a pending friend request.
  rpc RejectFriend(RejectFriendReq) returns (RejectFriendResp);

  // ListFriends lists all accepted friends of the user.
  rpc ListFriends(ListFriendsReq) returns (ListFriendsResp);
}

message AddFriendReq {
  int64 user_id = 1;
  int64 friend_id = 2;
}

message FriendshipResponse {
  int64 user_id = 1;
  int64 friend_id = 2;
  string status = 3;
  int64 created_at = 4;
  int64 updated_at = 5;
}

message AddFriendResp {
  FriendshipResponse friendship = 1;
}

message ListFriendApplicationsReq {
  int64 user_id = 1; // 认证用户 ID（作为接收方查询 pending 申请）
}

message ListFriendApplicationsResp {
  repeated FriendshipResponse applications = 1;
}

message AcceptFriendReq {
  int64 user_id = 1; // 接受请求的用户 ID
  int64 friend_id = 2; // 原始请求方 ID
}

message AcceptFriendResp {
  FriendshipResponse friendship = 1;
}

message RejectFriendReq {
  int64 user_id = 1; // 拒绝请求的用户 ID
  int64 friend_id = 2; // 原始请求方 ID
}

message RejectFriendResp {
  FriendshipResponse friendship = 1;
}

message ListFriendsReq {
  int64 user_id = 1; // 认证用户 ID
}

message ListFriendsResp {
  repeated FriendshipResponse friends = 1;
}
```

### AddFriend

- 请求：`AddFriendReq`（`user_id` 为认证用户 ID，由 gateway 从 JWT 上下文传入；`friend_id` 为 REST 路径参数 `:id`）。
- 响应：`AddFriendResp.friendship`，返回 `user_id/friend_id/status/created_at/updated_at`，时间戳为 Unix milliseconds。
- 行为：`user_id` 和 `friend_id` 必须为正数且不能相等；先通过 `UserInfoService.GetUserInfo(friend_id)` 校验目标用户存在；如双向任一关系为 `blocked`，返回 403；如正向关系已为 `pending` 或 `accepted`，幂等返回原记录，避免将 `accepted` 降级为 `pending`；否则写入 `pending` 关系。
- 数据：`app/logic/rpc/model/migrations/001_initial_permission.sql` 的 `friendships(user_id, friend_id, status, created_at, updated_at)`；DAO 位于 `app/logic/rpc/model/dao/friendship.go`，提供 `UpsertFriendship`、`GetFriendshipByPair` 等方法。
- RPC 逻辑：`app/logic/rpc/internal/logic/friendshipservice/add_friend_logic.go`；server/client 由 `goctl rpc protoc ... -m` 生成到 `internal/server/friendshipservice` 与 `client/friendshipservice`。

### ListFriendApplications

- 请求：`ListFriendApplicationsReq`（`user_id` 为认证用户 ID，作为接收方查询 pending 申请）。
- 响应：`ListFriendApplicationsResp.applications`，返回 `FriendshipResponse` 列表（`user_id/friend_id/status/created_at/updated_at`），时间戳为 Unix milliseconds。
- 行为：查询 `friendships` 表中 `friend_id=user_id AND status=pending` 的记录，按 `created_at DESC` 排序。
- 数据：DAO `ListPendingFriendApplications` 位于 `app/logic/rpc/model/dao/friendship.go`。
- 错误码：40000（user_id 必须正数）、50000（基础设施错误）。

### AcceptFriend

- 请求：`AcceptFriendReq`（`user_id` 为接受请求的用户 ID，`friend_id` 为原始请求方 ID）。
- 响应：`AcceptFriendResp.friendship`，返回更新后的 `FriendshipResponse`。
- 行为：验证 pending 关系存在，更新为 `accepted`，同时创建反向 `accepted` 记录。
- RPC 逻辑：`app/logic/rpc/internal/logic/friendshipservice/accept_friend_logic.go`。

### RejectFriend

- 请求：`RejectFriendReq`（`user_id` 为拒绝请求的用户 ID，`friend_id` 为原始请求方 ID）。
- 响应：`RejectFriendResp.friendship`，返回更新后的 `FriendshipResponse`。
- 行为：验证 pending 关系存在，更新为 `blocked`。
- RPC 逻辑：`app/logic/rpc/internal/logic/friendshipservice/reject_friend_logic.go`。

### ListFriends

- 请求：`ListFriendsReq`（`user_id` 为认证用户 ID，由 gateway 从 JWT 上下文传入）。
- 响应：`ListFriendsResp.friends`，返回 `FriendshipResponse` 列表（`user_id/friend_id/status/created_at/updated_at`），时间戳为 Unix milliseconds。
- 行为：查询 `friendships` 表中 `user_id=$1 AND status=accepted` 的记录，按 `created_at DESC` 排序。
- Gateway REST 端点：`GET /api/friends/me`（受 `Auth` 中间件保护，从 JWT 提取 `user_id`）。
- 数据：DAO `ListFriends` 位于 `app/logic/rpc/model/dao/friendship.go`。
- RPC 逻辑：`app/logic/rpc/internal/logic/friendshipservice/list_friends_logic.go`。

### 返回码约定

- 参数错误或自加好友：`errorx.CodeBadInput`（40000）。
- 目标用户不存在：`errorx.CodeNotFound`（40400）。
- 任一方向存在 `blocked` 关系：`errorx.CodeForbidden`（40300）。
- 数据库等基础设施错误：`errorx.CodeInternal`（50000），不泄漏底层错误细节。

## 群管理 RPC

ConversationService 新增 6 个群管理 RPC，用于群聊成员管理和群信息变更。所有群变更操作遵循统一模式：先按当前成员计算 target_user_ids 并发送 half message → 同一本地事务内完成 DB 操作与 `event_journal` 写入（系统消息由 `ArchiveConsumer` 在事务外共享归档路径落库） → 提交后 commit 事务消息到 `aim-conversation-events`。

### AddGroupMembers

```protobuf
rpc AddGroupMembers(AddGroupMembersReq) returns (AddGroupMembersResp);

message AddGroupMembersReq {
  int64 conversation_id = 1;
  int64 operator_id = 2;
  string operator_name = 3;
  repeated int64 member_ids = 4;
}

message AddGroupMembersResp {
  ConversationResponse conversation = 1;
}
```

- 请求：conversation_id、operator_id（操作者）、operator_name（操作者昵称）、member_ids（新增成员列表）。
- 响应：更新后的 `ConversationResponse`。
- 行为：事务内检查 operator 是群成员 → 插入新成员（role=member）→ 插入 system message（event=member_joined）→ 提交 → commit 事务消息。
- 错误码：40000（conversation_id 必须正数、member_ids 不能为空）、40400（会话不存在）、40300（operator 非成员）、50000（基础设施错误）。

### RemoveGroupMembers

```protobuf
rpc RemoveGroupMembers(RemoveGroupMembersReq) returns (RemoveGroupMembersResp);

message RemoveGroupMembersReq {
  int64 conversation_id = 1;
  int64 operator_id = 2;
  string operator_name = 3;
  repeated int64 member_ids = 4;
}

message RemoveGroupMembersResp {}
```

- 行为：事务内检查 operator 是群成员 → 删除成员 → 插入 system message（event=member_removed）→ 提交 → commit 事务消息。target_user_ids 取删除前的全员。
- 错误码：40000（conversation_id 必须正数、member_ids 不能为空）、40400（会话不存在）、40300（operator 非成员）、50000。

### LeaveGroup

```protobuf
rpc LeaveGroup(LeaveGroupReq) returns (LeaveGroupResp);

message LeaveGroupReq {
  int64 conversation_id = 1;
  int64 user_id = 2;
  string user_name = 3;
}

message LeaveGroupResp {}
```

- 行为：事务内检查 user 是群成员 → 删除成员 → 插入 system message（event=member_left）→ 提交 → commit 事务消息。target_user_ids 取退出前的全员。
- 错误码：40000、40400、40300、50000。

### DismissGroup

```protobuf
rpc DismissGroup(DismissGroupReq) returns (DismissGroupResp);

message DismissGroupReq {
  int64 conversation_id = 1;
  int64 operator_id = 2;
}

message DismissGroupResp {}
```

- 行为：事务内检查 operator 是群成员 → 查询全员 → 设置 is_active=false → 插入 system message（event=group_dismissed）→ 提交 → commit 事务消息。
- 错误码：40000、40400、40300、50000。

### UpdateGroupInfo

```protobuf
rpc UpdateGroupInfo(UpdateGroupInfoReq) returns (UpdateGroupInfoResp);

message UpdateGroupInfoReq {
  int64 conversation_id = 1;
  int64 operator_id = 2;
  string operator_name = 3;
  optional string name = 4;
  optional string avatar = 5;
}

message UpdateGroupInfoResp {
  ConversationResponse conversation = 1;
}
```

- 行为：事务内检查 operator 是群成员 → 更新 name/avatar（至少提供一个）→ 插入 system message（event=group_renamed / group_avatar_changed）→ 提交 → commit 事务消息。
- 错误码：40000（至少提供 name 或 avatar）、40400、40300、50000。

### GetConversationMembersDetail

```protobuf
rpc GetConversationMembersDetail(GetConversationMembersDetailReq) returns (GetConversationMembersDetailResp);

message GetConversationMembersDetailReq {
  int64 conversation_id = 1;
}

message MemberDetailItem {
  int64 user_id = 1;
  string email = 2;
  string avatar = 3;
  string role = 4;
  int64 joined_at = 5;
}

message GetConversationMembersDetailResp {
  repeated MemberDetailItem members = 1;
}
```

- 行为：查询 conversation_members 与 user_info 关联，返回成员详情（user_id, email, avatar, role, joined_at）。
- 错误码：40000、40400、50000。

### 系统消息约定

群变更消息统一使用 `message_type="system"`、`sender_id=0` 写入 messages 表。content 为 JSONB：

```json
{
  "event": "member_joined | member_left | member_removed | group_renamed | group_dismissed | group_avatar_changed",
  "operator_id": 100,
  "operator_name": "张三",
  "target_ids": [101],
  "target_names": ["李四"],
  "extra": {}
}
```

### 事件设计（RocketMQ 事务消息）

logic 事务提交后生产事件到 `aim-conversation-events`（best-effort，失败仅日志告警）：

| 字段 | 说明 |
|------|------|
| traceparent/tracestate | W3C 追踪上下文 |
| message_id | 已持久化的系统消息 ID |
| conversation_id | 会话 ID |
| sender_id | 固定 0 |
| message_type | 固定 "system" |
| content | JSONB（同系统消息 content） |
| target_user_ids | 由 logic 在事务内计算，包含所有需推送的用户 |
| timestamp | Unix 毫秒 |

### ConversationResponse 扩展

```protobuf
message ConversationResponse {
  int64 id = 1;
  string conversation_type = 2;
  bool is_active = 3;
  int64 created_at = 4;
  repeated int64 member_ids = 5;
  string name = 6;       // 新增：会话名称
  string avatar = 7;     // 新增：会话头像 URL
  int64 creator_id = 8;  // 新增：创建者 ID
}
```


### SearchProjectionService（搜索域投影，旧聚合搜索已删除）

```protobuf
service SearchProjectionService {
  rpc GetSearchProjection(GetSearchProjectionReq) returns (GetSearchProjectionResp);
  rpc ListSearchProjections(ListSearchProjectionsReq) returns (ListSearchProjectionsResp);
}
```

- 请求按 `source_type`（`user/friend/conversation/message/friend_application`）+ 稳定 `source_id` 读取权威投影；`ListSearchProjections` 按 `cursor` 分批用于历史回填。
- 投影返回引用字段、`visible_user_ids`、`is_public`、transient `text_fields/content_type`、来源版本时间与 `last_event_id`；原文不落 logic 搜索表，只在 RPC 临时传递。
- 旧 `SearchService.UnifiedSearch` 已迁移到独立 `app/search/rpc`（见 `aim-search-domain`）；logic 不再注册 `SearchService`。
