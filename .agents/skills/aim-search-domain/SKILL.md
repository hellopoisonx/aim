---
name: aim-search-domain
description: AIM 的独立搜索域（app/search）。涉及搜索索引、search_documents、aim_search 迁移、异步搜索消费者、SearchProjectionService 投影、UnifiedSearch 引用-only 查询、search-backfill 回填时使用。
---

# aim-search-domain

## 边界

- `app/search/rpc` 是独立 gRPC 服务 `search.rpc`（监听 8083，指标 9197），使用独立数据库 `aim_search`。
- gateway 是唯一对外 REST 入口，调用 `SearchRpc` 的 `UnifiedSearch`；search 不新增对外 REST/WS。
- search 数据库只保存出处引用、权限/定位元数据和 `tsvector` 索引，**禁止**保存原文、清洗后的全文副本、snippet 或 `content/text/title` 列。
- 索引构建完全异步，不得阻塞 core 投递、logic 归档/系统消息或 gateway 推送。

## 数据模型（`app/search/rpc/model/migrations`）

- `001_search_documents.sql`：`search_documents`（`source_type/source_id` 唯一，`user_id/friend_id/conversation_id/message_id` 引用，`visible_user_ids BIGINT[]`、`is_public`、`search_vector TSVECTOR NULL`、`source_created_at/source_updated_at`、`is_deleted/deleted_at`、`last_event_id`）。
- 相关 GIN/游标索引都带 `WHERE NOT is_deleted`；所有 DDL 幂等。
- 出处键：user=`user_id`；friend=`{owner}:{peer}`；conversation=`conversation_id`；message=`message_id`；friend_application=`{requester}:{recipient}`（原申请方向）。

## 版本与权限

- 所有实时 upsert/delete 使用 `(source_updated_at, last_event_id)` 版本比较的 `ON CONFLICT ... DO UPDATE ... WHERE`；旧事件/乱序不能回退索引。
- delete 直接写带版本 tombstone；backfill 用 `ON CONFLICT DO NOTHING`，不能覆盖实时新版本或复活 tombstone。
- 权限在 SQL 层强制执行：`NOT is_deleted AND (is_public OR caller = ANY(visible_user_ids))`，再按 scope/`conversation_id` 过滤。
- 用户资料 `is_public=true`；好友仅 `owner` 可见，通过 `friend_id` 关联对端用户索引；好友申请双方可见，通过 `user_id/friend_id` 关联双方用户索引；会话/消息 `visible_user_ids` 为当前成员。
- 会话成员变更时，索引更新 conversation 行并通过 `UpdateConversationMessageVisibility` 批量刷新该会话消息权限。

## 消费组（独立 offset）

| 来源 topic | 消费组 | 用途 |
| --- | --- | --- |
| `aim-message-transfer` | `aim-search-message-transfer` | 普通消息，FIFO 有序，Concurrency=1 |
| `aim-conversation-events` | `aim-search-system-messages` | 群系统消息触发 |
| `aim-user-events` | `aim-search-user-events` | 新用户资料触发 |
| `aim-friend-application-events` | `aim-search-friend-applications` | 好友申请/状态触发 |
| `aim-search-source-events`（TRANSACTION） | `aim-search-source-events` | 资料/好友/标签/会话/删除 source change |

- message/system/user/friend_application 消费者只把 payload 当“触发信号”，通过 logic `SearchProjectionService.GetSearchProjection` 回源权威记录、版本和可见成员后再清洗索引。
- 回源 NotFound 视为“暂时未就绪”返回 error 重试；非法 payload 记录 `logc.Alert` 并 ack；禁止把 search 错误传播到其他链路。
- `aim-search-source-events` 只携带 `{event_id, op, source_type, source_id, occurred_at}`；`op=delete` 直接写 tombstone，其他 op 回源投影。

## 文本清洗（`app/search/rpc/service/text_cleaner.go`）

- 清洗只在内存进行，同一实现服务实时与回填；不得写入日志/错误上下文/trace。
- 普通文本支持 JSON string 解包、Unicode/空白规范化、小写化；拉丁字母/数字按词切分；连续中文生成单字 + bigram 词元；查询使用同一分词器。
- 附件只索引 `aim.attachment.v1` 的 `original.name`、`kind`、`original.mime`（复用 `app/shared/attachment` 校验），不索引 object key/URL/SHA256/base64/媒体二进制。
- 系统消息只提取可读字符串与事件短语，不索引 operator/target ID、trace、avatar URL 等机器字段。
- 清洗后无有效词元的可清洗来源写带版本 tombstone；friend/friend_application 允许空向量（仅关系引用）。

## logic 投影

- `app/logic/rpc/logic.proto` 定义 `SearchProjectionService`：`GetSearchProjection` / `ListSearchProjections`。
- 权威投影实现在 `app/logic/rpc/internal/service/search_projection_service.go`，只读批量 DAO 在 `model/dao/search_projection.go`；原文只通过 RPC transient 传递。
- logic 通过 `app/shared/rocketmq` 事务消息发布 `SearchSourceChangedEvent`（`app/shared/events/search_source.go`），与资料、Bot、好友/申请、标签、会话/成员/解散等本地事务同提交；会话变更同时发布系统消息 TransferEvent 与 search source event 时使用 `SendTransactionalBatch`。

## API

- `app/search/rpc/search.proto`：`UnifiedSearch` 响应只有 `hits[]`（`source_type/source_id` + 引用 ID + `source_created_at/source_updated_at`）与统一游标 `next_cursor_created_at/next_cursor_id/has_more`；不返回完整业务对象、正文或 snippet。
- scope 公共复数：`users/friends/conversations/messages/friend_applications`；limit 默认 20、上限 100。
- gateway 在 `app/gateway/api/internal/logic/search` 调用 `SearchRpc`，只做 JWT 注入/参数解析/错误清洗。

## 结果缓存

- `SearchService` 通过 `WithSearchCache` 注入 `app/shared/cache` 的两级 `TypedCache[SearchResults]`，只缓存 `UnifiedSearch` 的引用-only 结果页，不缓存原文、清洗文本或投影。
- 缓存键为 `search:results:{caller}:{sha256}`：指纹覆盖调用者、清洗后的 token 查询、排序后的 scope 集合、会话 ID、游标和 limit；原始查询文本不进入 Redis key 或日志。
- `search.yaml` 配置 `CacheRedis` 与 `Cache`（L1 默认 5s/1000 容量、L2 默认 30s，`InvalidateStream` 复用共享失效流）；Redis 未配置时退化为直查 `search_documents`。
- 索引写入不做逐键失效，结果依赖短 TTL 收敛；权限过滤仍在 SQL 层按调用者执行，缓存页严格按调用者隔离。

## 回填

- `app/search/backfill/backfill.go` 独立命令（Compose profile `backfill`，镜像同时构建 `search-backfill`）；通过 `ListSearchProjections` 分批读取五类来源并复用 `IndexService.BackfillProjection`（`InsertIgnore`）。
- 批量大小/间隔由 `search.yaml` 的 `Backfill.{BatchSize,IntervalMs}` 配置；可中断后从头重跑，支持 `-source` 单类型。
- 上线顺序：search migration/RPC/消费者 → 回填 → gateway 切换 `SearchRpc`。

## 常用命令

```bash
goctl rpc protoc app/search/rpc/search.proto --go_out=app/search/rpc --go-grpc_out=app/search/rpc --zrpc_out=app/search/rpc --style go_zero
go test ./app/search/...
golangci-lint run ./app/search/...
```

集成测试：

```bash
# 创建 aim_search 与 aim_logic_test 后
AIM_TEST_SEARCH_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/aim_search?sslmode=disable' \
  go test ./app/search/rpc/model/dao -run Integration -v
AIM_TEST_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/aim_logic_test?sslmode=disable' \
  go test ./app/logic/rpc/model/dao -run TestIntegrationSearchProjectionQueries -v
```

压测与 Go benchmark：

```bash
# 端到端压测（造数 + 等索引 + 分 scope 阶段 + 引用-only 契约校验）
python dev-tool/bench/search_bench.py --users 20 --duration 10
# Go 微基准（清洗/服务/逻辑映射；DAO 真实 SQL 需 AIM_TEST_SEARCH_POSTGRES_DSN）
go test ./app/search/rpc/service -run '^$' -bench . -benchmem
go test ./app/search/rpc/internal/logic/searchservice -run '^$' -bench . -benchmem
AIM_TEST_SEARCH_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/aim_search?sslmode=disable' \
  go test ./app/search/rpc/model/dao -run '^$' -bench BenchmarkIntegrationSearchQuery -benchmem
```
