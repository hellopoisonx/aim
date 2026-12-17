---
name: aim-logging
description: aim 的日志规范。记录 AIM 服务统一使用 go-zero core/logc（ctx 优先）而不是 logx，警告级别用 logc.Alert 而不是 logc.Errorf；涉及日志调用、告警分级、日志规范评审时使用。
---
# aim-logging

## 概览

AIM 全仓统一用 go-zero 的 `core/logc` 打日志，**不要**直接 import `core/logx`：

```go
import "github.com/zeromicro/go-zero/core/logc"

logc.Errorf(ctx, "publish friend application failed: %v", err)
logc.Alert(ctx, fmt.Sprintf("publish friend application failed: %v", err))
logc.Infof(ctx, "gateway node %s published at %s", nodeID, addr)
```

`logc` 是 ctx 优先的 API：第一个参数固定是 `context.Context`，日志级别由函数名决定。

## 级别语义

| 函数 | 用途 |
| --- | --- |
| `logc.Debug/Debugf` | 排障细节，默认不输出 |
| `logc.Info/Infof` | 正常生命周期事件（连接建立、节点发布、状态迁移） |
| `logc.Alert(ctx, msg)` | **警告**：服务仍可用，但出现降级、丢弃、重试耗尽、配置缺失等需要关注的情况 |
| `logc.Error/Errorf` | **真实失败**：操作没有成功，调用方拿到错误或数据丢失 |
| `logc.Slow/Slowf` | 慢操作 |
| `logc.Must(err)` | 启动期致命错误，直接终止进程 |

`logc.Alert` 只接受一个字符串，没有 `Alertf`；需要格式化时用 `fmt.Sprintf`。注意 go-zero 的 `Alert` 不携带 ctx 里的 trace id（error/info 级别才会附带结构化字段）。

## Alert 与 Error 的判定

判据是「**这次调用是否失败了**」，不是「看起来严不严重」：

- **用 Alert**：主流程仍然成功，只是附带动作没做成。
  - best-effort 的旁路发布失败（presence / typing / read receipt / 好友申请事件发布失败）
  - 消息被丢弃但服务继续（`dropping undecodable ...`、载荷字段非法、目标节点未配置）
  - 可自愈的抖动（限流检查失败后 fail-open、etcd 租约丢失后自动重发、消费者重建客户端）
  - 配置缺失导致某个能力被关闭（`message ingestion disabled`）
  - 第三方回调重试失败 / 重试耗尽（bot webhook）
- **用 Error**：这次调用失败了。
  - RPC / 数据库 / Redis / RocketMQ 调用报错并向上返回
  - 编解码失败、marshal 失败
  - 启动期依赖初始化失败

参考实现：`app/gateway/api/internal/handler/ws/ws_handler.go`、`app/core/rpc/internal/mqs/*_consumer.go`、`app/shared/rocketmq/consumer.go`。

## 代码结构约定

- 生成的 logic struct **不再**嵌入 `logx.Logger`，直接用 `l.ctx` 调 `logc.Errorf(l.ctx, ...)`。
- `errorx.SanitizeGRPCError(ctx, operation, err)` 第一个参数是 `ctx`，内部用 `logc.Errorf` 记录基础设施错误。
- `errorx.SanitizeGRPCErrorNoLog(err)` 用于「调用方自己记录日志」的路径。
- `membership.RequireMember(ctx, client, convID, callerID, actor)` 会记录查询失败；调用方自己记录时用 `membership.RequireMemberNoLog(...)`。

## goctl 重新生成后

`goctl api go` 的模板会在 logic struct 里重新嵌入 `logx.Logger`，重新生成后需要：

1. 删掉 struct 里的 `logx.Logger` 嵌入与构造函数里的 `Logger: logx.WithContext(ctx)`。
2. 把 `l.Errorf(...)` 改成 `logc.Errorf(l.ctx, ...)`，并补 `core/logc` import。

## 修改检查

```bash
go build ./...
go test ./...
golangci-lint run ./app/... ./shared/...
grep -rn "core/logx" --include=*.go app shared   # 只允许测试文件里的 ExitOnFatal 开关
```
