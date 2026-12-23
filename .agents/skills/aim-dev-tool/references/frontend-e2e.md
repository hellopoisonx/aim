# 前端自动化测试（frontend_e2e.mjs）

基于 Playwright 驱动真实浏览器访问 `http://localhost:5173/`，对 AIM Web 客户端做端到端验证，重点覆盖**多 Web 端同时在线**。

## 依赖与运行

- 复用全局 `@playwright/cli` 自带的 `playwright` 包，无需在仓库安装 `node_modules`。
- 浏览器默认使用系统 `/usr/bin/chromium`，以无头模式运行（`--headed` 可切换为可见窗口）。
- 需要前端 dev server（`bun run dev`）与后端 gateway/依赖已启动。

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
| T07 | A2 刷新页面后重新登录态、WS 重连、历史消息 (M1~M5) 恢复 |
| T08 | A 的两个 Web 端全部关闭后 B 看到“离线”，重新登录后恢复“在线” |
| T09 | 页面无未捕获异常，关键 API 无 5xx |

## 产物

每次运行写入 `test-artifacts/<run_id>/`：

- `trace.jsonl`：步骤事件 + `/api/` 网络记录，字段含 `method`/`url`/`status`/`duration_ms`/`request_summary`/`response_summary`/`trace_id`/`state_diff`。
- `summary.md`：用例结果表、失败根因摘要、多 Web 端同时在线 Mermaid 时序图。
- `report.html`：自包含单文件报告，内嵌截图；支持按状态、接口 URL、耗时、类型筛选。
- `screenshots/`：关键步骤与失败截图。

敏感信息（密码、Token、Cookie、邮箱）在落盘前统一脱敏；测试账号使用随机后缀隔离。

## 说明

- 该脚本是纯黑盒测试：只通过浏览器 UI 操作与观测，不调用后端修复接口、不修改应用代码。
- 用例失败时会先保存截图与 trace，再退出（退出码非 0），便于按 trace_id 回溯。
- 多端测试的“同时在线”通过同一浏览器进程内创建多个独立 `BrowserContext` 实现：每个上下文拥有独立 `localStorage` / `device_id`，等价于多个真实 Web 终端。
