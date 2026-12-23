# 前端自动化测试（frontend_e2e.mjs）

基于 Playwright 驱动真实浏览器访问 `http://localhost:5173/`，对 AIM Web 客户端做端到端验证，重点覆盖**多 Web 端同时在线**、业务主链路、半离线、写扩散/游标推送与边缘场景。

## 依赖与运行

- 复用全局 `@playwright/cli` 自带的 `playwright` 包，无需在仓库安装 `node_modules`。
- 浏览器默认使用系统 `/usr/bin/chromium`，以无头模式运行（`--headed` 可切换为可见窗口）。
- 需要前端 dev server（`bun run dev`）与后端 gateway/依赖已启动。
- Playwright 脚本只做黑盒 UI 操作与观测，不修改应用代码；单个用例失败后会继续执行后续用例并记录根因。

```bash
# 默认无头模式
node dev-tool/e2e/frontend_e2e.mjs

# 指定前端地址 / 延长超时 / 可见窗口调试
node dev-tool/e2e/frontend_e2e.mjs --frontend http://localhost:5173/ --timeout 25000 --headed
```

参数：

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--frontend URL` | `http://localhost:5173/` | 前端入口 |
| `--artifacts-root DIR` | `test-artifacts` | 产物根目录 |
| `--headless` / `--headed` | 无头 | 是否显示浏览器窗口 |
| `--slow-mo MS` | `0` | 每步放慢毫秒数，便于观察 |
| `--timeout MS` | `25000` | 单步等待超时 |
| `--chrome-path PATH` | `/usr/bin/chromium` | Chromium 可执行文件 |
| `--no-screenshots` | 开启 | 关闭截图 |
| `--keep-open` | 关闭 | 结束后保持浏览器打开 |

## 用例覆盖

| 用例 | 内容 |
|------|------|
| T01 | 登录页渲染、登录/注册入口可见 |
| T02 | 用户 A 通过 UI 注册并进入主界面，WS `connected` |
| T03 | 用户 B 通过 UI 注册并进入主界面，WS `connected` |
| T04 | B 搜索 A 并发送好友申请，A 接受，双方好友列表出现对方 |
| T05 | A 发起单聊；A→B、B→A 双向实时消息送达；B 看到 A 在线 |
| T06 | **多 Web 端同时在线**：A 在第二个独立浏览器上下文（不同 device_id）登录；A1/A2 同 UID 且均 WS connected；B→A1+A2、A1→B+A2、A2→A1+B 三端实时扇出；已读回执；在线状态 |
| T07 | A2 刷新页面后重新登录态、WS 重连、历史消息恢复 |
| T08 | 输入状态：直接会话 typing 指示出现，约 4s 后自动清除，发送方不显示自身输入状态 |
| T09 | 已读回执：在线但不关注会话（进入通讯录）时应仅“已送达”，打开会话后变“已读” |
| T10 | 新用户 C 注册；好友申请被拒绝后再次申请返回 `user is blocked`；好友标签创建/分配/筛选/重命名/删除 |
| T11 | 群聊创建（好友勾选 + 手动输入用户 ID）、@提及、半离线（在线未关注）群消息/未读徽标/已读人数、群改名同步 |
| T12 | 群管理：设/撤管理员、转让群主、移出成员、重新邀请、退出群聊二次确认与系统消息 |
| T13 | 发送失败处理：注入 REJECTED ACK，UI 展示失败与“重发”，重发复用 `client_msg_id` 且对端仅收 1 条 |
| T14 | 多媒体消息：文本文件、图片、音频（wav）、视频（mp4）上传、转发渲染与下载授权 |
| T15 | 输入边缘：Shift+Enter 换行、空白禁用、首尾 Trim、HTML/XSS 文本转义、会话筛选 |
| T16 | 聚合搜索：消息命中跳转、会话/好友/用户 scope、无结果、仅当前会话、分页加载更多 |
| T17 | 消息幂等：raw WS 重复 `client_msg_id` 两次，ACK 同一 `message_id`，历史/UI 仅 1 条 |
| T18 | 服务端 replay：未 ACK 推送经心跳 `last_seq` 按原 seq 重放，ACK 后不再重放 |
| T19 | 前端与服务端 replay 配合：丢 ACK 后手动心跳触发重放，UI 按 `message_id` 去重仅 1 条 |
| T20 | 历史消息分页：60 条新消息后首屏 50 条，点击“加载更早历史消息”补齐旧消息 |
| T21 | Token 失效自动 refresh：篡改 `accessToken` 后刷新页面自动续期并重连 WS |
| T22 | 群主解散群聊：二次确认后展示“该群聊已被群主解散”系统提示 |
| T23 | 登出与重新登录：清空本地会话、重新登录校验 UID/历史消息、刷新保持登录 |
| T24 | 多 Web 端同时离线/上线时对端在线状态正确聚合 |
| T25 | **网关写扩散路径**：新建小群（活跃关注设备 < 50），A 发送群消息；半离线 C 与 raw WS 收到完整正文 `PUSH_MESSAGE`，且未收到 `PUSH_TIMELINE_CURSOR` |
| T26 | **网关游标推送路径**：用 `ws` 建立 55 个独立 device 连接上报 `FOCUS_CONVERSATION`（≥50 阈值）；A 发送群消息后半离线 C 与 raw WS 收到 `PUSH_TIMELINE_CURSOR`（无正文、`timeline_cursor>0`），C 自动请求 `GET /api/conversations/timeline/:id` 拉取正文并在会话列表预览渲染 |
| T27 | 长消息边缘：1200+ 字符消息完整送达（当前命中网关 WS 读取上限问题） |
| T28 | 页面无未捕获异常，关键 API 无 5xx |

## 产物

每次运行写入 `test-artifacts/<run_id>/`：

- `trace.jsonl`：步骤事件 + `/api/` 网络记录，字段含 `method`/`url`/`status`/`duration_ms`/`request_summary`/`response_summary`/`trace_id`/`state_diff`。
- `summary.md`：用例结果表、失败根因摘要、多 Web 端/半离线/写扩散与游标推送/replay Mermaid 时序图。
- `report.html`：自包含单文件报告，内嵌截图；支持按状态、接口 URL、耗时、类型筛选。
- `screenshots/`：关键步骤与失败截图。

敏感信息（密码、Token、Cookie、邮箱）在落盘前统一脱敏；测试账号使用随机后缀隔离。

## 测试设计说明

- 多端测试：同一浏览器进程内创建多个独立 `BrowserContext`，每个上下文拥有独立 `localStorage` / `device_id`，等价于多个真实 Web 终端。
- 游标推送阈值测试：通过 Node `ws` 包为同一用户建立 55 个独立 device 的 WS 连接并发送 `FOCUS_CONVERSATION`，触发 core 的 `FocusFanoutThreshold=50` 判定，验证半离线成员收到 `PUSH_TIMELINE_CURSOR` 并自动拉取时间线正文。
- 为避免单设备 100 req/60s 配额耗尽导致后续用例误报，T16/T18/T27 等阶段会切换到新的独立 device 上下文。
- `RawWsClient` 复用前端 `/src/lib/proto.ts` 编解码直接连接 `/ws`，用于幂等、协议级 replay 与批量造历史消息。
- 遇到用例失败不自动修复应用；页面断言失败后会关闭残留弹窗，继续执行剩余用例并汇总所有失败根因。

## 已知失败（当前代码版本）

- **T09 / T11 已读回执过早推进**：用户离开会话页进入通讯录/搜索时，前端仍保留 `activeConvId`，收到新消息会立即发送已读回执并更新本地已读态，导致“在线但不关注”仍被算作已读（群聊读人数显示 2 人已读且无未读徽标）。
- **T27 长消息触发网关 WS 读取上限**：1200+ 字符消息发送帧超过网关 WebSocket `read limit 1025 bytes`，网关返回 `websocket: message too big` 并断开连接，消息停留在“发送中...”，随后客户端重连可能持续重发并造成连接抖动。
- 观察到浏览器客户端心跳 `last_seq` 在存在非可重放帧序号空洞时停在较小值，网关会周期性重放整个 pending 窗口；该现象未单独断言，但在 trace / gateway 日志中可复现。
