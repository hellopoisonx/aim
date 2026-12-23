---
name: aim-shared-domain
description: aim 的进程内共享包域。对应 `app/shared` 模块。
---
# aim-shared-domain

## 如何使用

- 涉及包边界与依赖规则 -> `references/package-rules.md`

## 参考资料

- `references/package-rules.md`

## 最近变更
- 2026-12-23: `app/shared/cache` 新增 `CacheManager.Invalidate(ctx, cacheName, keys...)`：无需在本进程实例化对应 `TypedCache` 即可删除 Redis key、清理本进程 L1 并广播失效事件（供 logic 清理 core 的接收人/发送者缓存）；新增 key/name 构造 `NameConversationRecipients`/`ConversationRecipientsKey` 与 `NameSenderInfo`/`SenderInfoKey`。
- 2026-12-20: `app/shared/cache` 新增 `TimelineWindow`（会话近期消息窗口）：每会话一对 Redis 结构 —— ZSET（member=消息 ID，score=时间线 seq）+ HASH（消息正文），`Put` 写入并裁剪到 `maxEntries` 条、正文用 `HSETNX` 保证重投递不覆盖首写；`Range` 按 seq 区间返回条目与窗口最新 seq，payload 缺失返回 `ErrNotFound`（调用方回源数据库）；`MarkDirty`/`IsDirty` 标记写入失败的会话，读路径据此回源数据库。
- 2026-12-18: 日志统一到 go-zero `core/logc`（ctx 优先）。`errorx.SanitizeGRPCError` 第一个参数由 `ErrorLogger` 改为 `context.Context`，`ErrorLogger` 接口删除；`SanitizeGRPCErrorNoLog` 保持不变。日志级别与 Alert/Error 判定见 `skills/aim-logging`。
- 2026-12-17: 新增 `app/shared/gatewaydir`（网关节点 etcd 注册表）：`Conf`（Hosts/Prefix/LeaseSeconds，默认前缀 `aim/gateway/nodes`）、`Register`（网关侧发布 node_id → advertise addr，lease keepalive，租约丢失自动重发，`Close` 撤销租约）、`Watch`（core 侧先回放现有条目再跟随前缀，dial/list/watch 失败自动重试，`onPut` 幂等）。
- 2026-11-05: 构造器统一为函数式选项：`rocketmq.NewProducer(conf, opts...)`（`WithJournalChecker(db)`、`WithExtraTopics(...)`，删除 `Producer.WithJournalChecker` 就地变更方法）、`jwt.NewManager(secret, opts...)`（`WithAccessTTL`）、`snowflake.NewSnowflake(machineID, opts...)`（`WithEpoch`）；删除对应的 `New…With…` 兄弟构造器。
- 2026-11-01: Kafka → RocketMQ 5 迁移。删除 `app/shared/kafka` 与 `app/shared/outbox`（含 Poller），新增 `app/shared/rocketmq`：`Producer`（`Publish` 同步等 SendReceipt，FIFO topic 用 `ShardingKey` 即 MessageGroup）、`ConsumerService`（go-zero `service.Service`，Concurrency 个 `Receive` 循环，handler 返回错误则不 Ack 等 broker 重投，空轮询不记错误）、`SendTransactional` + `WithJournalChecker`（half message → 本地事务写业务行与 `event_journal` → commit/rollback；commit 丢失由 broker 回查 `event_journal` 决定）。`tracing/kafka.go` 改名 `tracing/mq.go`，span 前缀改为 `<服务>.rocketmq.*`。
- 2026-06-05: 新增 `app/shared/outbox`（事务发件箱模式，2026-11-01 已删除）：`Poller` 轮询投递到 Kafka。
- 2026-06-03: 弃用 Nacos v2，改用 go-zero 内置 etcd 作为服务注册中心。删除 `app/shared/nacos` 与 `aimnacos://` 自定义 resolver scheme；服务注册/发现由 `zrpc.RpcServerConf.Etcd` / `zrpc.RpcClientConf.Etcd` 接管，`zrpc.MustNewServer` 自动 keepalive，进程退出由 `proc.AddWrapUpListener` 自动撤销。YAML 加 `Etcd: { Hosts, Key }` 块即可，业务代码零改动。参考 https://go-zero.dev/guides/microservice/service-discovery/。


- 2026-06-01: 新增 `app/shared/quota`（Redis ZSET 滑动窗口限流）。`New(client, opts)` 在 `MaxRequests<=0` 时返回 `(nil, nil)` 让调用方免 nil 检查；`AllowPair(a, b)` 拼接 `a:b`（空 b 渲染为 `unknown`）保持与 core 旧 `aim:transfer:quota:<sender>:<device>` key 兼容。
- 2026-05-28: （已废弃）原 Nacos gRPC resolver scheme 改为 `aimnacos` 并新增 `BuildTarget`，避免抢占 Nacos SDK 内部 `nacos:9848` 直连目标导致日志反复刷 `SelectInstances for "9848"`。2026-06-03 切到 etcd 后此问题不再存在，`app/shared/nacos` 与 `aimnacos` scheme 整包删除。

- 2026-05-28: 新增 `app/shared/cache` 两级缓存工具：L1 使用 go-zero `collection.Cache`，L2 使用 go-zero `stores/cache` + Redis，跨实例本地缓存失效通过 go-zero Redis `DoCtx(XADD/XREAD)` 的 Redis Stream 实现。


- 2026-05-25: `app/shared/tracing` 新增 MQ producer span helper 与 `RecordSpanError`，用于附件上传/解析事件的 producer/consumer span 串联和统一错误标记。
- 2026-05-25: 新增 `app/shared/attachment`（`aim.attachment.v1` 内容 schema 与校验）、`app/shared/events` 附件事件（`AttachmentUploadedEvent` / `AttachmentParsedEvent`）和 `app/shared/s3signer`（SeaweedFS S3 预签名工具）。
- 2026-05-24: `app/shared/tracing` 新增 `DetachSpanContext(ctx)`，保留 context 值/取消/超时/baggage 但清除 active span context，供 WebSocket 等长连接在 upgrade 后创建独立 per-message span，避免长连接 upgrade span 成为短生命周期子 span 的父级，减少 tracing backend 的无效父 span/时钟偏移类告警。
- 2026-05-20: 从 app/shared/AGENTS.md 迁移
