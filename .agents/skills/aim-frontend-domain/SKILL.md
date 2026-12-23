---
name: aim-frontend-domain
description: aim 的网页客户端（frontend/）。React 19 + Tailwind v4 + shadcn/ui，通过 gateway 的 REST `/api/*` 与二进制 Protobuf WebSocket `/ws` 工作。
---
# aim-frontend-domain

## 概览

`frontend/` 是 AIM 的 Web 客户端（React 19 + Vite + Tailwind v4 + shadcn/ui 风格组件），包管理器为 bun。

```text
frontend/src/
├── App.tsx                  # 应用外壳：会话列表、WS 事件分发、通知铃铛
├── components/
│   ├── auth-view.tsx        # 登录/注册
│   ├── call-dialog.tsx      # 音视频通话页面（发起/加入/媒体控制/离开/结束）
│   ├── contacts-pane.tsx    # 好友、好友申请、标签
│   ├── group-dialogs.tsx    # 发起会话、群设置（邀请/踢人/转让群主/解散）
│   ├── confirm-dialog.tsx   # 破坏性操作二次确认
│   ├── message-pane.tsx     # 消息气泡、@提及、已读回执、群成员
│   └── search-dialog.tsx    # 统一搜索（用户/好友/会话/消息）
├── lib/
│   ├── api.ts               # REST 封装 + 64 位 ID 精确解析
│   ├── proto.ts             # WS 二进制 Protobuf 编解码
│   ├── system-message.ts    # 群系统事件解析与文案渲染
│   └── ws-client.ts         # WS 连接、重连、心跳、ACK
└── components/ui/           # shadcn/ui 基础组件
```

## 约定

- **ID 精度**：用户/会话/消息 ID 是 64 位雪花 ID，超过 `Number.MAX_SAFE_INTEGER`。REST 响应统一经 `parseApiJson` 把 `*_id` 与 `*_ids` 转成字符串；请求体经 `stringifyApiBody` 还原为数字字面量。禁止对这些字段直接使用 `JSON.parse` / `Number()`。
- **系统消息**：群系统事件以 JSON 字符串存储在消息 `content` 中，字段为 `event` / `operator_id` / `target_ids`（**不是** `target_user_ids`）。统一用 `lib/system-message.ts` 的 `parseSystemEvent` / `formatSystemMessage` 渲染，不要直接展示原始 JSON。雪花 ID 需要精确解析，因此 `parseSystemEvent` 使用正则读取而不是 `JSON.parse`。
- **系统消息识别**：WS 实时推送目前不携带 `is_system` 标志（gateway 的 `PushConsumer` 未透传），因此判断系统消息要靠 `message_type === "system"`；附件解析回执则靠 `sender_id` 为空 + `message_type` 为媒体类型来判断。
- **群成员**：成员列表必须在会话切换、收到成员变更系统消息、窗口重新获得焦点时刷新，否则 @提及列表与已读人数会过期。
- **已读人数**：只统计当前仍在群内的成员，避免已退群成员的陈旧回执撑大计数。
- **破坏性操作**：解散群聊、退出群聊、踢人、转让群主必须走 `components/confirm-dialog.tsx` 二次确认。
- **弹窗高度**：弹窗必须限制在视口内（`max-h-[calc(100dvh-2rem)]`），头部/底部固定、中间区域滚动，保证矮窗口下按钮可点击。
- **列表宽度**：`ScrollArea` 的 Radix 视口会给内容包裹 `display: table` 的内层 div，长文本会把行撑宽；`components/ui/scroll-area.tsx` 已用 `[&>div]:[display:block!important]` 修正，新增列表项仍需自带 `min-w-0` + `truncate`。

## 命令

```bash
cd frontend
bun install
bun run dev      # Vite 开发服务器，代理到 gateway（默认 127.0.0.1:8888）
bun run build    # tsc -b && vite build
bun run test     # vitest
```

## 时间线游标与关注会话

- `proto.ts` 解码 `FRAME_TYPE_PUSH_TIMELINE_CURSOR (110)` 与 `PushTimelineCursorPayload`，编码 `FRAME_TYPE_FOCUS_CONVERSATION (6)` 与 `FocusConversationPayload`；`ConversationItem` 带 `timeline_cursor`，`MessageItem` 带 `seq`。
- `ws-client.ts` 按 `conversation_id` 分发游标帧并记录触发消息的 `origin_trace_id`；收到 `PUSH_TIMELINE_CURSOR` 后由 `App.tsx` 按本地 `timeline_cursor` 调用 `GET /api/conversations/timeline/:id?after_cursor=<本地游标>` 分页拉取，按 `message_id` 去重合并，本地游标只前进不后退；重连时按会话列表的 `timeline_cursor` 补拉。
- 停留在会话页且 WS 已连接时每 40s 重发 `FOCUS_CONVERSATION`，切换会话/回列表/页面隐藏时发送 `conversation_id=0`。
- 同一会话同时处理 `PUSH_MESSAGE` 与 `PUSH_TIMELINE_CURSOR`；`timeline_cursor` 禁止填入 `READ_RECEIPT.last_read_message_id`。
- 契约细节见 `docs/ws.md` §4.11.1 与 `docs/client_implement_instruction.md` §3.3.1 / §6.4.8。

## 音视频通话页面（RTC）

- `components/call-dialog.tsx` 是 `/api/rtc/*` 的前端入口：消息页头部电话按钮打开弹窗，先查询当前通话；无通话时“发起通话”，已有 active 通话时“加入通话”。
- 接入 `livekit-client`：`join` 返回的 `livekit_url` + 短期 `token` 仅保存在内存并交给 `Room.connect`，禁止持久化、日志输出或渲染到 DOM；每次 join 使用新的 participant，多设备互不踢线。
- 通话页展示本地/远端视频、静音/关闭摄像头切换、离开通话；仅 `call.created_by === currentUserId` 可结束通话，结束前必须经过 `ConfirmDialog`；离开前调用 `POST /api/rtc/calls/:id/leave`（尽力而为），关闭弹窗或卸载时同样清理。
- 无 RTC WebSocket 推送前每 5s 轮询 `GET /api/rtc/conversations/:id/calls/current` 同步参与者与远端结束；404 视为当前无通话/已结束。错误码映射：40331 非成员、40333 仅发起者可结束、40430 通话不存在、40930 已有通话、40931 非 active。
- `lib/api.ts` 的 64 位 ID 解析需覆盖 `created_by`（不仅是 `*_id`），避免 `RtcCallItem.created_by` 精度丢失。

## 最近变更

- 2026-12-23: 修复多端在线状态乱序抖动：`lib/presence.ts` 统一按 `updated_at` 合并 WS `PUSH_PRESENCE` 与 `GET /api/presence/friends` 快照，旧事件不再覆盖新状态；快照请求保留请求开始时间作为无时间戳条目的回退，避免在途快照覆盖期间到达的推送。

- 2026-12-23: 接入前端音视频通话页面：新增 `CallDialog` 与 `livekit-client`，支持发起/加入、本地/远端媒体、静音/摄像头切换、离开与发起者结束（二次确认），解除弹窗/切换会话/卸载时自动离开并清理房间；补充 RTC API 封装与 `created_by` 精确解析。

- 2026-12-23: 修复非会话页误发已读回执：`App.tsx` 新增 `activeNavRef`，`PUSH_MESSAGE` 自动已读与 `activeConvId` 自动已读 effect 仅在 `activeNav === "chat"` 时推进；进入通讯录后在线不关注设备不再发送 `READ_RECEIPT`，未读徽标与群已读人数保持正确。
- 2026-12-22: 对齐后端最近接口：接入大群时间线游标推送与 `GET /api/conversations/timeline/:id` 补拉、`FOCUS_CONVERSATION` 关注续报（40s/离开清零）、`FRAME_TYPE_FRAME_BATCH` 并帧子协议、WS trace 字段与 `origin_trace_id`，以及统一搜索引用-only `hits[]` 与 `friend_applications` scope。
- 2026-12-17: 群系统事件渲染与群管理交互修复。新增 `lib/system-message.ts`（正则解析 `target_ids`，避免雪花 ID 被 `JSON.parse` 舍入）并在消息气泡、会话列表预览中统一渲染；系统消息识别改用 `message_type === "system"`（WS 推送未透传 `is_system`）；@提及与已读人数改用群成员昵称/成员名单；群成员在成员变更系统消息与窗口聚焦时刷新；群设置/发起会话弹窗限制在视口内并保留底部操作栏；踢人、退出、解散、转让群主增加二次确认；搜索结果过滤自身并对已是好友的用户改为“发消息”。
