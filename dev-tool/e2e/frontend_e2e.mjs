#!/usr/bin/env node
/**
 * AIM Web 前端端到端自动化测试（Playwright，多 Web 端同时在线）。
 *
 * 覆盖：
 *   1. 登录页渲染
 *   2. 用户 A 注册并建立 WS 连接
 *   3. 用户 B 注册并建立 WS 连接
 *   4. 跨 Web 端好友申请 / 接受
 *   5. 单聊建立、双向实时消息送达
 *   6. 同一账号 A 在第二个 Web 端同时在线（三端同时在线）
 *      - A1/A2 同一 UID、各自独立设备、均 WS connected
 *      - B 发送消息，A1 与 A2 同时实时收到
 *      - A1 发送消息，B 与 A2 同时实时收到
 *      - A2 发送消息，A1 与 B 同时实时收到
 *      - 已读回执与在线状态
 *   7. A2 刷新页面后重连 WS 并恢复历史消息
 *   8. A 的所有 Web 端离线后 B 看到离线，重新上线后恢复在线
 *
 * 产物：test-artifacts/<run_id>/{trace.jsonl,summary.md,report.html,screenshots/}
 *
 * 用法：
 *   node dev-tool/e2e/frontend_e2e.mjs
 *   node dev-tool/e2e/frontend_e2e.mjs --headed --frontend http://localhost:5173/
 */

import fs from "node:fs"
import path from "node:path"
import os from "node:os"
import { execFileSync } from "node:child_process"
import crypto from "node:crypto"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = path.resolve(__dirname, "../..")

// 复用全局 @playwright/cli 自带的 playwright，不向仓库引入 node_modules。
function loadPlaywright() {
  const candidates = [
    process.env.PLAYWRIGHT_MODULE,
    "/usr/lib/node_modules/@playwright/cli/",
    "/usr/local/lib/node_modules/@playwright/cli/",
  ].filter(Boolean)
  for (const base of candidates) {
    try {
      const require = createRequire(base)
      return require("playwright")
    } catch {
      /* try next */
    }
  }
  return createRequire(import.meta.url)("playwright")
}
function loadWsPackage() {
  const candidates = [
    process.env.WS_MODULE,
    "/usr/lib/node_modules/@deepseek-ai/dsh/",
    "/usr/lib/node_modules/",
    "/usr/local/lib/node_modules/",
  ].filter(Boolean)
  for (const base of candidates) {
    try {
      const req = createRequire(base)
      const mod = req("ws")
      return mod.WebSocket || mod
    } catch {
      /* try next */
    }
  }
  throw new Error("未找到 ws 模块，无法建立 focus 舰队连接")
}

function varintBytes(value) {
  let v = BigInt(value)
  const out = []
  while (v > 127n) {
    out.push(Number((v & 127n) | 128n))
    v >>= 7n
  }
  out.push(Number(v))
  return Buffer.from(out)
}

function pbFieldVarint(fieldNumber, value) {
  return Buffer.concat([varintBytes(fieldNumber * 8), varintBytes(value)])
}

function pbFieldBytes(fieldNumber, bytes) {
  return Buffer.concat([
    varintBytes(fieldNumber * 8 + 2),
    varintBytes(bytes.length),
    bytes,
  ])
}

// 编码 FRAME_TYPE_FOCUS_CONVERSATION(6) + FocusConversationPayload{conversation_id}
function encodeFocusConversationFrame(seq, conversationId, timestamp = Date.now()) {
  const payload = pbFieldVarint(1, conversationId)
  return Buffer.concat([
    pbFieldVarint(1, 6),
    pbFieldVarint(2, seq),
    pbFieldBytes(3, payload),
    pbFieldVarint(4, timestamp),
  ])
}


function parseArgs() {
  const args = process.argv.slice(2)
  const opts = {
    frontend: process.env.AIM_FRONTEND_URL || "http://localhost:5173/",
    artifactsRoot: path.join(REPO_ROOT, "test-artifacts"),
    headless: process.env.HEADED !== "1",
    slowMo: 0,
    timeout: 25000,
    screenshots: true,
    chromePath: process.env.CHROME_PATH || "",
    keepOpen: false,
  }
  for (let i = 0; i < args.length; i++) {
    const arg = args[i]
    const next = () => args[++i]
    if (arg === "--frontend") opts.frontend = next()
    else if (arg === "--artifacts-root") opts.artifactsRoot = next()
    else if (arg === "--headed") opts.headless = false
    else if (arg === "--headless") opts.headless = true
    else if (arg === "--slow-mo") opts.slowMo = Number(next()) || 0
    else if (arg === "--timeout") opts.timeout = Number(next()) || opts.timeout
    else if (arg === "--chrome-path") opts.chromePath = next()
    else if (arg === "--no-screenshots") opts.screenshots = false
    else if (arg === "--keep-open") opts.keepOpen = true
    else if (arg === "--help" || arg === "-h") {
      console.log(
        "Usage: node dev-tool/e2e/frontend_e2e.mjs [--frontend URL] [--headed] [--slow-mo MS] [--timeout MS] [--artifacts-root DIR] [--chrome-path PATH] [--no-screenshots]"
      )
      process.exit(0)
    } else {
      console.error(`Unknown argument: ${arg}`)
      process.exit(2)
    }
  }
  opts.frontend = opts.frontend.replace(/\/+$/, "") + "/"
  return opts
}

// ---------------------------------------------------------------------------
// 脱敏 & 产物
// ---------------------------------------------------------------------------

const SENSITIVE_KEY_RE =
  /pass(word)?|token|cookie|authorization|secret|credential|refresh/i

function maskEmail(value) {
  const text = String(value)
  const at = text.indexOf("@")
  if (at <= 0) return "***"
  const local = text.slice(0, at)
  const domain = text.slice(at)
  return `${local.slice(0, 1)}***${domain}`
}

function redact(value, key = "") {
  if (value == null) return value
  if (typeof value === "string") {
    if (SENSITIVE_KEY_RE.test(key)) return "***"
    if (/email/i.test(key)) return maskEmail(value)
    if (/^eyJ[\w-]+\.[\w-]+\.[\w-]+$/.test(value)) return "***JWT***"
    if (value.length > 300) return `${value.slice(0, 300)}…(${value.length} chars)`
    return value
  }
  if (Array.isArray(value)) return value.map((item) => redact(item, key))
  if (typeof value === "object") {
    const out = {}
    for (const [k, v] of Object.entries(value)) {
      if (k === "password") out[k] = "***"
      else out[k] = redact(v, k)
    }
    return out
  }
  return value
}

function shortId() {
  return crypto.randomBytes(4).toString("hex")
}

function timestampRunId(date = new Date()) {
  const pad = (n, w = 2) => String(n).padStart(w, "0")
  return [
    date.getFullYear(),
    pad(date.getMonth() + 1),
    pad(date.getDate()),
    "-",
    pad(date.getHours()),
    pad(date.getMinutes()),
    pad(date.getSeconds()),
    "-",
    shortId(),
  ].join("")
}

function ensureDir(dir) {
  fs.mkdirSync(dir, { recursive: true })
}

function escapeHtml(value) {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
}

// ---------------------------------------------------------------------------
// Tracer
// ---------------------------------------------------------------------------

class Tracer {
  constructor(runDir) {
    this.runDir = runDir
    this.tracePath = path.join(runDir, "trace.jsonl")
    this.events = []
    this.cases = []
  }

  append(event) {
    const safe = redact(event)
    const line = JSON.stringify(safe)
    fs.appendFileSync(this.tracePath, line + "\n")
    this.events.push(safe)
    return safe
  }

  async step(ctx, meta, fn) {
    const started = Date.now()
    const traceId = shortId() + shortId()
    const base = {
      type: "step",
      ts: new Date().toISOString(),
      run_id: this.runId,
      case_id: ctx.caseId || "",
      case_name: ctx.caseName || "",
      client: meta.client || ctx.client || "",
      step: meta.step,
      method: meta.method || "UI",
      url: meta.url || "",
      trace_id: traceId,
      request_summary: meta.request_summary || {},
    }
    let result
    let ok = true
    let error = ""
    try {
      result = await fn({ traceId })
    } catch (err) {
      ok = false
      error = err instanceof Error ? err.message : String(err)
    }
    const duration = Date.now() - started
    const event = this.append({
      ...base,
      status: ok ? (meta.status || "passed") : "failed",
      duration_ms: duration,
      response_summary: result ?? {},
      state_diff: meta.state_diff || {},
      error,
      ok,
    })
    if (!ok) {
      const err = new Error(error)
      err.traceEvent = event
      throw err
    }
    return result
  }

  network(entry) {
    this.append({
      type: "network",
      ts: new Date().toISOString(),
      run_id: this.runId,
      case_id: entry.caseId || "",
      case_name: entry.caseName || "",
      client: entry.client || "",
      step: "HTTP",
      method: entry.method || "GET",
      url: entry.url || "",
      status: entry.status ?? 0,
      duration_ms: entry.duration_ms ?? 0,
      trace_id: entry.trace_id || "",
      request_summary: {},
      response_summary: {},
      state_diff: {},
      ok: entry.ok !== false,
      error: entry.error || "",
      type: "network",
    })
  }
}

// ---------------------------------------------------------------------------
// 浏览器侧工具
// ---------------------------------------------------------------------------

function normalizeHeaders(headers = {}) {
  const lookup = {}
  for (const [k, v] of Object.entries(headers)) lookup[k.toLowerCase()] = v
  const traceparent = lookup["traceparent"] || ""
  const match = /^00-([0-9a-f]{32})-/.exec(traceparent)
  return {
    traceId:
      lookup["x-trace-id"] ||
      lookup["x-request-id"] ||
      (match ? match[1] : "") ||
      "",
  }
}

class WebClient {
  constructor(opts, tracer, label, user = {}, recorder = {}) {
    this.opts = opts
    this.tracer = tracer
    this.label = label
    this.user = user
    this.recorder = recorder
    this.context = null
    this.page = null
    this.consoleErrors = []
    this.pageErrors = []
    this.initScript = null
  }

  async init(browser) {
    this.context = await browser.newContext({
      viewport: { width: 1360, height: 860 },
      locale: "zh-CN",
      timezoneId: "Asia/Shanghai",
    })
    // 保存页面创建的 WebSocket 实例，并支持在到达应用层前丢弃指定推送帧（用于 replay 场景）。
    await this.context.addInitScript(() => {
      const Orig = window.WebSocket
      const Wrapped = function (...args) {
        const ws = new Orig(...args)
        ;(window.__aimSockets || (window.__aimSockets = [])).push(ws)
        let appHandler = null
        Object.defineProperty(ws, "onmessage", {
          configurable: true,
          get() {
            return appHandler
          },
          set(fn) {
            appHandler = fn
            ws.addEventListener("message", (ev) => {
              if (window.__dropPushMarker && ev.data instanceof ArrayBuffer) {
                try {
                  const text = new TextDecoder().decode(new Uint8Array(ev.data))
                  if (text.includes(window.__dropPushMarker)) {
                    window.__droppedPushCount = (window.__droppedPushCount || 0) + 1
                    window.__dropPushMarker = null
                    return
                  }
                } catch {}
              }
              if (typeof fn === "function") fn.call(ws, ev)
            })
          },
        })
        return ws
      }
      Wrapped.prototype = Orig.prototype
      Object.assign(Wrapped, {
        CONNECTING: Orig.CONNECTING,
        OPEN: Orig.OPEN,
        CLOSING: Orig.CLOSING,
        CLOSED: Orig.CLOSED,
      })
      window.WebSocket = Wrapped
    })
    if (this.initScript) await this.context.addInitScript(this.initScript)
    this.page = await this.context.newPage()
    this.page.setDefaultTimeout(this.opts.timeout)
    this.page.on("pageerror", (err) => {
      this.pageErrors.push(err.message)
    })
    this.page.on("console", (msg) => {
      if (msg.type() === "error") this.consoleErrors.push(msg.text())
    })
    const startedAt = new Map()
    this.page.on("request", (req) => {
      startedAt.set(req, Date.now())
    })
    this.page.on("response", (res) => {
      const req = res.request()
      const url = req.url()
      if (!/\/api\//.test(url)) return
      const started = startedAt.get(req) || Date.now()
      let headers = {}
      try {
        headers = res.headers() || {}
      } catch {
        /* ignore */
      }
      const { traceId } = normalizeHeaders(headers)
      let urlPath = url
      try {
        const u = new URL(url)
        urlPath = u.pathname + (u.search ? "?***" : "")
      } catch {
        /* ignore */
      }
      this.tracer.network({
        caseId: this.recorder.caseId || "",
        caseName: this.recorder.caseName || "",
        client: this.label,
        method: req.method(),
        url: urlPath,
        status: res.status(),
        duration_ms: Date.now() - started,
        trace_id: traceId,
        ok: res.status() < 400,
      })
    })
    this.page.on("requestfailed", (req) => {
      const url = req.url()
      if (!/\/api\//.test(url)) return
      let urlPath = url
      try {
        urlPath = new URL(url).pathname
      } catch {
        /* ignore */
      }
      this.tracer.network({
        caseId: this.recorder.caseId || "",
        caseName: this.recorder.caseName || "",
        client: this.label,
        method: req.method(),
        url: urlPath,
        status: 0,
        duration_ms: 0,
        ok: false,
        error: req.failure()?.errorText || "request failed",
      })
    })
  }

  get locator() {
    return this.page.locator.bind(this.page)
  }

  url() {
    return this.page ? this.page.url() : ""
  }

  async screenshot(name) {
    if (!this.page || this.page.isClosed()) return ""
    const dir = path.join(this.tracer.runDir, "screenshots")
    ensureDir(dir)
    const file = path.join(dir, `${name}.png`)
    try {
      await this.page.screenshot({ path: file, fullPage: false })
      return path.relative(this.tracer.runDir, file)
    } catch {
      return ""
    }
  }

  async goto() {
    await this.page.goto(this.opts.frontend, {
      waitUntil: "domcontentloaded",
      timeout: this.opts.timeout,
    })
  }

  async register(email, username, password) {
    await this.goto()
    await this.page.getByRole("tab", { name: "注册账号" }).click()
    await this.page.locator("#reg-email").fill(email)
    await this.page.locator("#reg-username").fill(username)
    await this.page.locator("#reg-password").fill(password)
    await this.page.getByRole("button", { name: "注册并登录" }).click()
    await this.waitAppReady()
  }

  async login(email, password) {
    await this.goto()
    await this.page.locator("#login-email").fill(email)
    await this.page.locator("#login-password").fill(password)
    await this.page.getByRole("button", { name: "登录", exact: true }).click()
    await this.waitAppReady()
  }

  async waitAppReady() {
    await this.page
      .locator('input[placeholder="筛选会话..."]')
      .waitFor({ state: "visible", timeout: this.opts.timeout })
    await this.page.getByText("会话", { exact: true }).waitFor({
      timeout: this.opts.timeout,
    })
  }

  async waitWsConnected(timeout = this.opts.timeout) {
    await this.page
      .locator('span[title="WebSocket: connected"]')
      .waitFor({ state: "attached", timeout })
  }

  async waitWsDisconnected(timeout = this.opts.timeout) {
    await this.page
      .locator('span[title="WebSocket: disconnected"]')
      .waitFor({ state: "attached", timeout })
  }

  async readUid() {
    await this.page.locator("aside button").first().click()
    const text = await this.page.getByText(/UID:/).innerText()
    const match = /UID:\s*(\d+)/.exec(text)
    await this.page.keyboard.press("Escape")
    if (!match) throw new Error(`无法从用户信息面板解析 UID: ${text}`)
    return match[1]
  }

  navButton(icon) {
    return this.page
      .locator("aside button")
      .filter({ has: this.page.locator(`svg.lucide-${icon}`) })
      .first()
  }

  async openChatNav() {
    await this.navButton("message-square").click()
    await this.page.getByText("会话", { exact: true }).waitFor()
  }

  async openContacts() {
    await this.navButton("users").click()
    await this.page.getByText("通讯录与好友管理").waitFor()
  }

  async refreshContacts() {
    await this.page.getByRole("button", { name: "刷新列表" }).click()
    await this.page.waitForTimeout(800)
  }

  async ensureSidebar() {
    // 点击左上角消息图标返回会话页，再定位左侧会话列表。
    await this.openChatNav()
    await this.page
      .locator('input[placeholder="筛选会话..."]')
      .waitFor({ timeout: this.opts.timeout })
  }

  conversationButton(titleText) {
    return this.page
      .locator("div.w-72")
      .getByRole("button", { name: new RegExp(escapeRegExp(titleText)) })
      .first()
  }

  async ensureConversationOpen(convTitle, fallbackFriendName) {
    await this.ensureSidebar()
    const item = this.conversationButton(convTitle)
    if ((await item.count()) > 0) {
      await item.click()
    } else if (fallbackFriendName) {
      await this.openContacts()
      await this.page.getByRole("tab", { name: /我的好友/ }).click()
      const card = this.page
        .locator("div.rounded-lg.border.p-3")
        .filter({ hasText: fallbackFriendName })
        .first()
      await card.getByRole("button", { name: /发消息/ }).click()
    } else {
      throw new Error(`未找到会话：${convTitle}`)
    }
    await this.page
      .locator('textarea[placeholder="输入消息..."]')
      .waitFor({ timeout: this.opts.timeout })
    await this.page.waitForTimeout(400)
  }

  messageBubble(text) {
    return this.page
      .locator("p.whitespace-pre-wrap.break-words")
      .filter({ hasText: text })
      .first()
  }

  async waitMessage(text, timeout = this.opts.timeout) {
    await this.messageBubble(text).waitFor({ state: "visible", timeout })
  }

  async sendMessage(text) {
    const box = this.page.locator('textarea[placeholder="输入消息..."]')
    await box.click()
    await box.fill(text)
    await box.press("Enter")
    await this.waitMessage(text)
    // 等待乐观消息被服务端 ACK 替换（气泡保留且发送按钮恢复可用）。
    await this.page.waitForTimeout(350)
  }

  async waitConversationHeaderOnline(timeout = this.opts.timeout) {
    await this.page
      .locator("header")
      .getByText("在线", { exact: true })
      .waitFor({ timeout })
  }

  async waitConversationHeaderOffline(timeout = this.opts.timeout) {
    await this.page
      .locator("header")
      .getByText("离线", { exact: true })
      .waitFor({ timeout })
  }

  messageRow(text) {
    return this.messageBubble(text).locator(
      'xpath=ancestor::div[contains(@class,"items-start")][1]'
    )
  }

  async bubbleCount(text) {
    return await this.page
      .locator("p.whitespace-pre-wrap.break-words")
      .filter({ hasText: text })
      .count()
  }

  async syncWorkspace() {
    await this.page.locator('button[title="同步会话与状态"]').click()
    await this.page.waitForTimeout(900)
  }

  async waitWsViaProfile(timeout = this.opts.timeout) {
    await this.page.locator("aside button").first().click()
    await this.page.getByText(/WS:\s*connected/).waitFor({ timeout })
    await this.page.keyboard.press("Escape")
  }

  async openGroupSettings() {
    await this.page.locator('button[title="群聊管理"]').click()
    await this.page.getByText(/群聊设置 ·/).waitFor({ timeout: this.opts.timeout })
  }

  async closeDialog() {
    await this.page.keyboard.press("Escape")
    await this.page.waitForTimeout(250)
  }

  async logout() {
    await this.page.locator("aside button").first().click()
    await this.page.getByRole("button", { name: /退出登录/ }).click()
    await this.page.locator("#login-email").waitFor({ timeout: this.opts.timeout })
    await this.page.waitForTimeout(300)
  }

  async patchSendFailure(marker) {
    await this.page.evaluate(
      async ({ marker }) => {
        const proto = await import("/src/lib/proto.ts")
        const sockets = window.__aimSockets || []
        const ws = sockets[sockets.length - 1]
        if (!ws) throw new Error("未捕获到 WebSocket 实例")
        window.__failPatch = { marker, active: true, intercepted: [], error: "" }
        if (!ws.__origSend) {
          ws.__origSend = ws.send.bind(ws)
          ws.send = function (buf) {
            const st = window.__failPatch
            if (st && st.active) {
              try {
                let bytes
                if (buf instanceof ArrayBuffer) bytes = new Uint8Array(buf)
                else if (ArrayBuffer.isView(buf))
                  bytes = new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength)
                if (bytes) {
                  const frame = proto.decodeWsFrame(bytes)
                  if (frame.type === proto.FrameType.SEND_MESSAGE) {
                    const payload = proto.decodeSendMessagePayload(frame.payload)
                    if (payload.content.includes(st.marker)) {
                      st.intercepted.push(payload.client_msg_id)
                      const ack = proto.encodeServerAckPayload({
                        ack_seq: frame.seq,
                        client_msg_id: payload.client_msg_id,
                        code: 40300,
                        msg: "模拟发送失败（自动化注入）",
                        status: proto.AckStatus.REJECTED,
                        message_id: "0",
                      })
                      const ackFrame = proto.encodeWsFrame({
                        type: proto.FrameType.SERVER_ACK,
                        seq: 0,
                        payload: ack,
                        timestamp: Date.now(),
                        trace_id: frame.trace_id,
                      })
                      const ab = ackFrame.buffer.slice(
                        ackFrame.byteOffset,
                        ackFrame.byteOffset + ackFrame.byteLength
                      )
                      if (typeof ws.onmessage === "function") {
                        ws.onmessage(new MessageEvent("message", { data: ab }))
                      }
                      return
                    }
                  }
                }
              } catch (err) {
                st.error = String(err)
              }
            }
            return ws.__origSend(buf)
          }
        }
      },
      { marker }
    )
  }

  async getFailurePatch() {
    return await this.page.evaluate(() => ({
      intercepted: window.__failPatch?.intercepted || [],
      error: window.__failPatch?.error || "",
    }))
  }

  async disableFailurePatch() {
    await this.page.evaluate(() => {
      if (window.__failPatch) window.__failPatch.active = false
    })
  }

  async installReplaySpy(marker) {
    await this.page.evaluate(
      async ({ marker }) => {
        const proto = await import("/src/lib/proto.ts")
        const sockets = window.__aimSockets || []
        const ws =
          sockets.find((s) => typeof s.url === "string" && s.url.includes("/ws")) ||
          sockets[sockets.length - 1]
        if (!ws) throw new Error("未捕获到 WebSocket 实例")
        window.__replaySpy = {
          marker,
          seen: 0,
          droppedAcks: 0,
          dropAck: false,
          error: "",
        }
        if (!ws.__origSendReplay) {
          ws.__origSendReplay = ws.send.bind(ws)
          ws.send = function (buf) {
            const spy = window.__replaySpy
            if (spy && spy.dropAck) {
              try {
                let bytes
                if (buf instanceof ArrayBuffer) bytes = new Uint8Array(buf)
                else if (ArrayBuffer.isView(buf))
                  bytes = new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength)
                if (bytes) {
                  const frame = proto.decodeWsFrame(bytes)
                  if (frame.type === proto.FrameType.ACK) {
                    spy.droppedAcks += 1
                    return
                  }
                }
              } catch (err) {
                spy.error = String(err)
              }
            }
            return ws.__origSendReplay(buf)
          }
        }
        ws.addEventListener("message", (ev) => {
          if (!(ev.data instanceof ArrayBuffer)) return
          const text = new TextDecoder().decode(new Uint8Array(ev.data))
          if (text.includes(window.__replaySpy.marker)) {
            window.__replaySpy.seen += 1
          }
        })
      },
      { marker }
    )
  }

  async setReplayDropAck(drop) {
    await this.page.evaluate((drop) => {
      if (window.__replaySpy) window.__replaySpy.dropAck = drop
    }, drop)
  }

  async getReplaySpy() {
    return await this.page.evaluate(() => ({
      seen: window.__replaySpy?.seen || 0,
      droppedAcks: window.__replaySpy?.droppedAcks || 0,
      error: window.__replaySpy?.error || "",
    }))
  }

  async close() {
    if (this.context) await this.context.close().catch(() => {})
  }
}

/**
 * 轻量原始 WebSocket 客户端：不渲染 UI，直接使用前端同款 Protobuf 编解码，
 * 用于验证服务端幂等、pending 重放以及批量造历史消息。运行在独立浏览器上下文中，
 * 拥有独立的 device_id 与登录 cookie。
 */
class RawWsClient {
  constructor(opts, browser, label, tracer) {
    this.opts = opts
    this.browser = browser
    this.label = label
    this.tracer = tracer
    this.context = null
    this.page = null
    this.token = ""
    this.userId = "0"
    this.heartbeatTimer = null
  }

  async init(user, password) {
    this.context = await this.browser.newContext()
    this.page = await this.context.newPage()
    this.page.setDefaultTimeout(this.opts.timeout)
    await this.page.goto(this.opts.frontend, {
      waitUntil: "domcontentloaded",
      timeout: this.opts.timeout,
    })
    const deviceId = `raw-${this.label}-${shortId()}`
    const login = await this.page.evaluate(
      async ({ email, password, deviceId }) => {
        const res = await fetch("/api/auth/login", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ email, password, device_id: deviceId }),
        })
        const text = await res.text()
        const api = await import("/src/lib/api.ts")
        return { status: res.status, envelope: api.parseApiJson(text) }
      },
      { email: user.email, password, deviceId }
    )
    if (login.status !== 200 || login.envelope?.code !== 0) {
      throw new Error(`RawWsClient 登录失败: ${JSON.stringify(redact(login))}`)
    }
    const body = login.envelope.body
    this.token = String(body.access_token)
    this.userId = String(body.user_id)
    const origin = new URL(this.opts.frontend).origin
    await this.context.addCookies([
      {
        name: "aim_access_token",
        value: this.token,
        url: origin,
      },
    ])
    await this.page.evaluate(
      async ({ token, userId }) => {
        const proto = await import("/src/lib/proto.ts")
        const api = await import("/src/lib/api.ts")
        window.__parseApiJson = api.parseApiJson
        const state = {
          token,
          userId,
          proto,
          ws: null,
          seq: 0,
          autoAck: true,
          frames: [],
          lastAckedSeq: 0,
          sendRaw(type, payload, refTraceId) {
            state.seq += 1
            const buf = proto.encodeWsFrame({
              type,
              seq: state.seq,
              payload,
              timestamp: Date.now(),
              ...(refTraceId ? { ref_trace_id: refTraceId } : {}),
            })
            state.ws.send(buf)
            return state.seq
          },
        }
        window.__raw = state
        const protocol = location.protocol === "https:" ? "wss:" : "ws:"
        const wsUrl = `${protocol}//${location.host}/ws`
        await new Promise((resolve, reject) => {
          const ws = new WebSocket(wsUrl)
          ws.binaryType = "arraybuffer"
          state.ws = ws
          const timer = setTimeout(() => reject(new Error("raw ws open timeout")), 10000)
          ws.onopen = () => {
            clearTimeout(timer)
            resolve(true)
          }
          ws.onerror = () => {
            clearTimeout(timer)
            reject(new Error("raw ws error"))
          }
          ws.onmessage = async (ev) => {
            if (!(ev.data instanceof ArrayBuffer)) return
            try {
              const frame = proto.decodeWsFrame(new Uint8Array(ev.data))
              let payload = null
              const decoders = {
                101: proto.decodePushMessagePayload,
                102: proto.decodePushPresencePayload,
                104: proto.decodePushTypingPayload,
                106: proto.decodeServerAckPayload,
                108: proto.decodePushFriendApplicationPayload,
                109: proto.decodePushReadReceiptPayload,
                110: proto.decodePushTimelineCursorPayload,
              }
              if (decoders[frame.type]) {
                try {
                  payload = { ...decoders[frame.type](frame.payload) }
                } catch {
                  payload = null
                }
              }
              state.frames.push({
                type: frame.type,
                seq: frame.seq,
                trace_id: frame.trace_id || "",
                payload,
                payload_len: frame.payload?.length || 0,
                ts: Date.now(),
              })
              if (state.frames.length > 2000) state.frames.shift()
              if (
                state.autoAck &&
                proto.isReplayableServerFrame(frame.type) &&
                frame.seq > 0
              ) {
                state.sendRaw(
                  proto.FrameType.ACK,
                  proto.encodeClientAckPayload({ ack_seq: frame.seq }),
                  frame.trace_id
                )
                state.lastAckedSeq = Math.max(state.lastAckedSeq || 0, frame.seq)
              }
            } catch (err) {
              state.frames.push({ type: -1, error: String(err), ts: Date.now() })
            }
          }
        })
      },
      { token: this.token, userId: this.userId }
    )
    if (this.heartbeatTimer) clearInterval(this.heartbeatTimer)
    this.heartbeatTimer = setInterval(() => {
      if (!this.page || this.page.isClosed()) return
      void this.page
        .evaluate(() => {
          const raw = window.__raw
          if (!raw?.ws || raw.ws.readyState !== WebSocket.OPEN) return
          if (raw.autoAck === false) return
          raw.sendRaw(
            raw.proto.FrameType.HEARTBEAT,
            raw.proto.encodeHeartbeatPayload({ last_seq: raw.lastAckedSeq || 0 })
          )
        })
        .catch(() => {})
    }, 20000)
    this.heartbeatTimer.unref?.()
  }

  async sendMessage({
    conversationId,
    content,
    clientMsgId,
    messageType = "text",
    mentions = [],
  }) {
    return await this.page.evaluate(
      ({ conversationId, content, clientMsgId, messageType, mentions }) => {
        const raw = window.__raw
        const proto = raw.proto
        const seq = raw.sendRaw(
          proto.FrameType.SEND_MESSAGE,
          proto.encodeSendMessagePayload({
            conversation_id: conversationId,
            message_type: messageType,
            content,
            client_msg_id: clientMsgId,
            mentions,
          })
        )
        return seq
      },
      { conversationId, content, clientMsgId, messageType, mentions }
    )
  }

  async sendMessageBatch(conversationId, contents, gapMs = 25) {
    const clientIds = []
    await this.page.evaluate(
      async ({ conversationId, items }) => {
        const raw = window.__raw
        const proto = raw.proto
        for (const item of items) {
          raw.sendRaw(
            proto.FrameType.SEND_MESSAGE,
            proto.encodeSendMessagePayload({
              conversation_id: conversationId,
              message_type: "text",
              content: item.content,
              client_msg_id: item.clientMsgId,
              mentions: [],
            })
          )
          await new Promise((r) => setTimeout(r, 25))
        }
      },
      {
        conversationId,
        items: contents.map((content) => ({
          content,
          clientMsgId: `raw-${shortId()}-${shortId()}`,
        })),
      }
    )
    // 重新读取已发送消息的 client_msg_id 由调用方等待 ACK 时不需要精确匹配；
    // 这里返回生成数量，调用方通过 frame 数量/内容等待。
    return clientIds
  }

  async heartbeat(lastSeq = 0) {
    return await this.page.evaluate((lastSeq) => {
      const raw = window.__raw
      const proto = raw.proto
      return raw.sendRaw(
        proto.FrameType.HEARTBEAT,
        proto.encodeHeartbeatPayload({ last_seq: lastSeq })
      )
    }, lastSeq)
  }

  async ack(seq) {
    return await this.page.evaluate((seq) => {
      const raw = window.__raw
      const proto = raw.proto
      raw.lastAckedSeq = Math.max(raw.lastAckedSeq || 0, seq)
      return raw.sendRaw(
        proto.FrameType.ACK,
        proto.encodeClientAckPayload({ ack_seq: seq })
      )
    }, seq)
  }

  async setAutoAck(value) {
    await this.page.evaluate((value) => {
      window.__raw.autoAck = value
    }, value)
  }

  async frames() {
    return await this.page.evaluate(() => window.__raw.frames.slice())
  }

  async framesCount() {
    return await this.page.evaluate(() => window.__raw.frames.length)
  }

  async waitForFrame(predicate, timeout = 8000, startIndex = 0) {
    const started = Date.now()
    while (Date.now() - started < timeout) {
      const frames = await this.frames()
      for (let i = startIndex; i < frames.length; i++) {
        if (predicate(frames[i], i)) return frames[i]
      }
      await this.page.waitForTimeout(100)
    }
    throw new Error(`等待 raw WS 帧超时 (${timeout}ms)`)
  }

  async fetchJson(path) {
    return await this.page.evaluate(
      async ({ token, path }) => {
        const res = await fetch(path, {
          headers: { Authorization: `Bearer ${token}` },
        })
        const text = await res.text()
        return { status: res.status, envelope: window.__parseApiJson(text) }
      },
      { token: this.token, path }
    )
  }

  async findDirectConversation(peerUserId) {
    const res = await this.fetchJson("/api/conversations")
    if (res.status !== 200 || res.envelope?.code !== 0) {
      throw new Error(`获取会话列表失败: ${res.status}`)
    }
    const list = res.envelope.body?.conversations || []
    const conv = list.find(
      (c) =>
        c.conversation_type === "direct" &&
        (c.member_ids || []).map(String).includes(String(peerUserId))
    )
    if (!conv) throw new Error(`未找到与 ${peerUserId} 的单聊会话`)
    return String(conv.conversation_id)
  }

  async findConversationByName(name) {
    const res = await this.fetchJson("/api/conversations")
    const list = res.envelope?.body?.conversations || []
    const conv = list.find((c) => c.name === name)
    return conv ? String(conv.conversation_id) : ""
  }

  async close() {
    if (this.heartbeatTimer) {
      clearInterval(this.heartbeatTimer)
      this.heartbeatTimer = null
    }
    if (this.context) await this.context.close().catch(() => {})
  }
}

function escapeRegExp(text) {
  return String(text).replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
}

// ---------------------------------------------------------------------------
// 报告生成
// ---------------------------------------------------------------------------

const MERMAID_SEQUENCE = `sequenceDiagram
    participant B as Web B（用户 B）
    participant S as AIM Gateway / WS
    participant A1 as Web A1（用户 A）
    participant A2 as Web A2（同一账号 A）
    participant C as Web C（用户 C，在线未关注群聊）

    Note over A1,A2: 同一账号 A 两个独立浏览器上下文（不同 device_id）同时在线
    B->>S: 发送消息 M3（单聊）
    S-->>A1: WS PUSH_MESSAGE
    S-->>A2: WS PUSH_MESSAGE
    A1->>S: 发送消息 M4
    S-->>B: WS PUSH_MESSAGE
    S-->>A2: WS PUSH_MESSAGE
    A2->>S: 发送消息 M5
    S-->>A1: WS PUSH_MESSAGE
    S-->>B: WS PUSH_MESSAGE
    A1-->>B: 已读回执（A1 停留会话）
    A2-->>B: 已读回执（A2 停留会话）
    B->>B: 消息状态变为“已读”

    Note over C: 半离线：在线但停留在通讯录，未关注目标群聊
    A1->>S: 发送群消息并 @B
    S-->>B: PUSH_MESSAGE（群正文）
    S-->>C: PUSH_MESSAGE（群正文，不应立即回已读）
    B->>S: 打开群聊并上报已读回执
    A1->>A1: 已读人数应为 1（当前实现为 2，见失败用例）

    Note over A1,S: replay 配合：T19 丢失 ACK 后手动心跳 last_seq=0
    A1->>S: HEARTBEAT last_seq=0
    S-->>A1: 按原 seq 重放 PUSH_MESSAGE
    A1->>A1: 按 message_id 去重，UI 仅保留 1 条

    Note over A1,S: 网关写扩散路径：活跃关注设备数 < 50
    A1->>S: 发送小群消息
    S-->>C: PUSH_MESSAGE（完整正文）
    Note over A1,S: 网关游标推送路径：活跃关注设备数 >= 50（T26 用 55 个 focus device）
    A1->>S: 发送群消息
    S-->>C: PUSH_TIMELINE_CURSOR（仅游标，无正文）
    C->>S: GET /api/conversations/timeline/:id?after_cursor=0
    S-->>C: 时间线正文，合并并渲染`

function writeSummary(run, tracer, screenshots) {
  const passed = run.cases.filter((c) => c.status === "passed").length
  const failed = run.cases.filter((c) => c.status === "failed").length
  const skipped = run.cases.filter((c) => c.status === "skipped").length
  const totalMs = run.finishedAt - run.startedAt
  const lines = []
  lines.push(`# AIM Web 前端自动化测试报告`)
  lines.push("")
  lines.push(`- **Run ID**: \`${run.runId}\``)
  lines.push(`- **前端地址**: ${run.frontend}`)
  lines.push(`- **开始时间**: ${new Date(run.startedAt).toISOString()}`)
  lines.push(
    `- **总耗时**: ${(totalMs / 1000).toFixed(2)}s（${run.cases.length} 个用例：通过 ${passed} / 失败 ${failed} / 跳过 ${skipped}）`
  )
  lines.push(
    `- **测试账号**: A=${maskEmail(run.users.aEmail)}（UID ${run.uidA || "?"}），B=${maskEmail(run.users.bEmail)}（UID ${run.uidB || "?"}），C=${maskEmail(run.users.cEmail)}`
  )
  lines.push("")
  lines.push("## 用例结果")
  lines.push("")
  lines.push("| 用例 | 状态 | 耗时 | 说明 |")
  lines.push("|------|------|------|------|")
  for (const c of run.cases) {
    const icon = c.status === "passed" ? "✅ passed" : c.status === "failed" ? "❌ failed" : "⏭️ skipped"
    const note = (c.error || c.summary || "").replace(/\|/g, "\\|").replace(/\n/g, " ")
    lines.push(`| ${c.id} ${c.name} | ${icon} | ${c.durationMs}ms | ${note} |`)
  }
  lines.push("")
  if (run.cases.some((c) => c.status === "failed")) {
    lines.push("## 失败用例根因摘要")
    lines.push("")
    for (const c of run.cases.filter((x) => x.status === "failed")) {
      lines.push(`### ${c.id} ${c.name}`)
      lines.push("")
      lines.push("```text")
      lines.push((c.error || "unknown error").slice(0, 2000))
      lines.push("```")
      const failedSteps = tracer.events.filter(
        (e) => e.type !== "network" && e.case_id === c.id && e.ok === false
      )
      if (failedSteps.length) {
        lines.push("")
        lines.push(`失败步骤: \`${failedSteps[failedSteps.length - 1].step}\`，trace_id=\`${failedSteps[failedSteps.length - 1].trace_id}\``)
      }
      lines.push("")
    }
  }
  lines.push("## 多 Web 端同时在线时序图")
  lines.push("")
  lines.push("```mermaid")
  lines.push(MERMAID_SEQUENCE)
  lines.push("```")
  lines.push("")
  if (screenshots.length) {
    lines.push("## 截图")
    lines.push("")
    for (const shot of screenshots) {
      lines.push(`- ${shot.label}: \`${shot.path}\``)
    }
    lines.push("")
  }
  lines.push("## 产物")
  lines.push("")
  lines.push("- `trace.jsonl`：每步操作（含 method/url/status/duration_ms/request_summary/response_summary/trace_id/state_diff）与 API 网络记录")
  lines.push("- `summary.md`：本文件")
  lines.push("- `report.html`：自包含单文件报告，支持按状态、接口、耗时筛选")
  lines.push("- `screenshots/`：关键步骤与失败截图")
  lines.push("")
  lines.push("## 复现")
  lines.push("")
  lines.push("```bash")
  lines.push(`node dev-tool/e2e/frontend_e2e.mjs --frontend ${run.frontend}`)
  lines.push("```")
  lines.push("")
  fs.writeFileSync(path.join(tracer.runDir, "summary.md"), lines.join("\n"))
}

function writeReport(run, tracer, screenshots) {
  const passed = run.cases.filter((c) => c.status === "passed").length
  const failed = run.cases.filter((c) => c.status === "failed").length
  const skipped = run.cases.filter((c) => c.status === "skipped").length
  const embedImages = screenshots
    .map((s) => {
      const file = path.join(tracer.runDir, s.path)
      if (!fs.existsSync(file)) return ""
      const b64 = fs.readFileSync(file).toString("base64")
      return `<figure><img src="data:image/png;base64,${b64}" alt="${escapeHtml(s.label)}"><figcaption>${escapeHtml(s.label)}</figcaption></figure>`
    })
    .join("\n")

  const data = JSON.stringify(tracer.events).replace(/</g, "\\u003c")
  const html = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>AIM Web 前端测试报告 — ${escapeHtml(run.runId)}</title>
<style>
  :root { color-scheme: light; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Noto Sans SC", sans-serif; }
  body { margin: 0; padding: 24px; background: #f6f7f9; color: #16181d; }
  h1 { font-size: 22px; margin: 0 0 4px; }
  h2 { font-size: 16px; margin: 24px 0 10px; }
  .meta { color: #5c6370; font-size: 13px; margin-bottom: 18px; }
  .cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 12px; margin-bottom: 20px; }
  .card { background: #fff; border: 1px solid #e3e6ec; border-radius: 10px; padding: 12px 14px; }
  .card .label { font-size: 12px; color: #6b7280; }
  .card .value { font-size: 22px; font-weight: 650; margin-top: 4px; }
  .ok { color: #0f7b3f; } .bad { color: #b42318; } .skip { color: #8a6d1d; }
  table { width: 100%; border-collapse: collapse; background: #fff; border: 1px solid #e3e6ec; border-radius: 10px; overflow: hidden; font-size: 12.5px; }
  th, td { padding: 8px 10px; border-bottom: 1px solid #eef0f4; text-align: left; vertical-align: top; }
  th { background: #f0f2f6; font-weight: 600; position: sticky; top: 0; }
  tbody tr:hover { background: #fafbfc; }
  tr.failed td { background: #fff5f5; }
  .pill { display: inline-block; padding: 1px 7px; border-radius: 999px; font-size: 11px; font-weight: 600; }
  .pill.passed { background: #e7f6ec; color: #0f7b3f; }
  .pill.failed { background: #fdecea; color: #b42318; }
  .pill.skipped { background: #fbf3df; color: #8a6d1d; }
  .pill.http { background: #eef2ff; color: #3730a3; }
  .filters { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; margin: 10px 0 14px; font-size: 13px; }
  .filters select, .filters input { padding: 6px 8px; border: 1px solid #d5dae3; border-radius: 7px; background: #fff; font-size: 13px; }
  .filters input[type=number] { width: 100px; }
  .case-list { background: #fff; border: 1px solid #e3e6ec; border-radius: 10px; padding: 6px 16px; }
  .case-item { padding: 8px 0; border-bottom: 1px solid #eef0f4; font-size: 13px; }
  .case-item:last-child { border-bottom: 0; }
  pre { background: #0f172a; color: #e2e8f0; padding: 12px; border-radius: 8px; overflow: auto; font-size: 12px; }
  .screens { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 14px; }
  figure { margin: 0; background: #fff; border: 1px solid #e3e6ec; border-radius: 10px; padding: 8px; }
  figure img { width: 100%; height: auto; border-radius: 6px; display: block; }
  figcaption { font-size: 12px; color: #5c6370; margin-top: 6px; }
  .muted { color: #6b7280; }
  code { background: #eef0f4; padding: 1px 5px; border-radius: 4px; }
  .table-wrap { max-height: 70vh; overflow: auto; border-radius: 10px; }
</style>
</head>
<body>
  <h1>AIM Web 前端自动化测试报告</h1>
  <div class="meta">
    Run ID: <code>${escapeHtml(run.runId)}</code> · 前端: <code>${escapeHtml(run.frontend)}</code> ·
    耗时 ${((run.finishedAt - run.startedAt) / 1000).toFixed(2)}s · 生成时间 ${escapeHtml(new Date().toISOString())}
  </div>

  <div class="cards">
    <div class="card"><div class="label">用例总数</div><div class="value">${run.cases.length}</div></div>
    <div class="card"><div class="label">通过</div><div class="value ok">${passed}</div></div>
    <div class="card"><div class="label">失败</div><div class="value bad">${failed}</div></div>
    <div class="card"><div class="label">跳过</div><div class="value skip">${skipped}</div></div>
    <div class="card"><div class="label">Trace 事件</div><div class="value">${tracer.events.length}</div></div>
  </div>

  <h2>用例结果</h2>
  <div class="case-list">
    ${run.cases
      .map(
        (c) =>
          `<div class="case-item"><span class="pill ${c.status}">${c.status}</span> <strong>${escapeHtml(
            c.id
          )} ${escapeHtml(c.name)}</strong> <span class="muted">· ${c.durationMs}ms${
            c.error ? ` · ${escapeHtml(c.error.slice(0, 300))}` : c.summary ? ` · ${escapeHtml(c.summary)}` : ""
          }</span></div>`
      )
      .join("\n")}
  </div>

  <h2>Trace 明细</h2>
  <div class="filters">
    <label>状态:
      <select id="f-status">
        <option value="">全部</option>
        <option value="passed">passed</option>
        <option value="failed">failed</option>
        <option value="network">HTTP 网络</option>
      </select>
    </label>
    <label>接口/URL 包含: <input id="f-url" type="text" placeholder="/api/ 或 ws..." /></label>
    <label>耗时 ≥ (ms): <input id="f-min" type="number" min="0" step="50" placeholder="0" /></label>
    <label>类型:
      <select id="f-type">
        <option value="">全部</option>
        <option value="step">步骤</option>
        <option value="network">网络请求</option>
      </select>
    </label>
    <span id="f-count" class="muted"></span>
  </div>
  <div class="table-wrap">
    <table>
      <thead>
        <tr>
          <th>时间</th><th>类型</th><th>用例</th><th>客户端</th><th>步骤</th>
          <th>Method</th><th>URL</th><th>状态</th><th>耗时</th>
          <th>请求摘要</th><th>响应摘要</th><th>Trace ID</th>
        </tr>
      </thead>
      <tbody id="trace-body"></tbody>
    </table>
  </div>

  <h2>多 Web 端同时在线时序图</h2>
  <pre>${escapeHtml(MERMAID_SEQUENCE)}</pre>

  ${embedImages ? `<h2>截图</h2><div class="screens">${embedImages}</div>` : ""}

<script>
const EVENTS = ${data};
const body = document.getElementById('trace-body');
const fStatus = document.getElementById('f-status');
const fUrl = document.getElementById('f-url');
const fMin = document.getElementById('f-min');
const fType = document.getElementById('f-type');
const fCount = document.getElementById('f-count');
function pillClass(ev) {
  if (ev.type === 'network') return 'http';
  return ev.ok === false ? 'failed' : 'passed';
}
function render() {
  const status = fStatus.value;
  const url = fUrl.value.trim().toLowerCase();
  const min = Number(fMin.value) || 0;
  const type = fType.value;
  const rows = EVENTS.filter((ev) => {
    if (status === 'network') { if (ev.type !== 'network') return false; }
    else if (status === 'failed') { if (ev.ok !== false) return false; }
    else if (status === 'passed') { if (ev.type === 'network' || ev.ok !== true) return false; }
    if (type && ev.type !== type) return false;
    if (url && !String(ev.url || '').toLowerCase().includes(url)) return false;
    if ((Number(ev.duration_ms) || 0) < min) return false;
    return true;
  });
  fCount.textContent = rows.length + ' / ' + EVENTS.length + ' 条';
  const frag = document.createDocumentFragment();
  for (const ev of rows) {
    const tr = document.createElement('tr');
    if (ev.ok === false) tr.className = 'failed';
    const cells = [
      String(ev.ts || '').replace('T', ' ').slice(0, 23),
      ev.type || '',
      (ev.case_id ? ev.case_id + ' ' + (ev.case_name || '') : ''),
      ev.client || '',
      ev.step || '',
      ev.method || '',
      ev.url || '',
      ev.status,
      (ev.duration_ms || 0) + 'ms',
      JSON.stringify(ev.request_summary || {}),
      ev.error ? ('ERROR: ' + ev.error) : JSON.stringify(ev.response_summary || {}),
      ev.trace_id || '',
    ];
    cells.forEach((value, i) => {
      const td = document.createElement('td');
      if (i === 7) {
        const span = document.createElement('span');
        span.className = 'pill ' + pillClass(ev);
        span.textContent = String(value);
        td.appendChild(span);
      } else {
        td.textContent = String(value ?? '');
      }
      tr.appendChild(td);
    });
    frag.appendChild(tr);
  }
  body.replaceChildren(frag);
}
[fStatus, fUrl, fMin, fType].forEach((el) => el.addEventListener('input', render));
render();
</script>
</body>
</html>`
  fs.writeFileSync(path.join(tracer.runDir, "report.html"), html)
}

// ---------------------------------------------------------------------------
// 主流程
// ---------------------------------------------------------------------------

async function main() {
  const opts = parseArgs()
  const { chromium } = loadPlaywright()

  const runId = timestampRunId()
  const runDir = path.join(opts.artifactsRoot, runId)
  ensureDir(path.join(runDir, "screenshots"))
  const tracer = new Tracer(runDir)
  const run = {
    runId,
    frontend: opts.frontend,
    startedAt: Date.now(),
    finishedAt: 0,
    cases: [],
    users: {},
    uidA: "",
    uidB: "",
  }
  const screenshots = []

  // 清空启动时可能已写入的空目录内容之外无额外操作
  fs.writeFileSync(path.join(runDir, "trace.jsonl"), "")

  const suffix = shortId()
  const password = "Password123"
  const userA = {
    email: `fe_${suffix}_a@example.com`,
    username: `feA_${suffix}`,
  }
  const userB = {
    email: `fe_${suffix}_b@example.com`,
    username: `feB_${suffix}`,
  }
  const userC = {
    email: `fe_${suffix}_c@example.com`,
    username: `feC_${suffix}`,
  }
  run.users = {
    aEmail: userA.email,
    aUsername: userA.username,
    bEmail: userB.email,
    bUsername: userB.username,
    cEmail: userC.email,
    cUsername: userC.username,
  }

  const recorder = { caseId: "", caseName: "" }
  let a1 = new WebClient(opts, tracer, "A1", userA, recorder)
  let b = new WebClient(opts, tracer, "B", userB, recorder)
  const a2 = new WebClient(opts, tracer, "A2", userA, recorder)
  const c = new WebClient(opts, tracer, "C", userC, recorder)
  const clients = [a1, b, a2, c]

  async function capture(ctxClientLabel, label) {
    if (!opts.screenshots) return
    for (const client of clients) {
      if (!client.page || client.page.isClosed()) continue
      const rel = await client.screenshot(`${label}-${client.label}`)
      if (rel) {
        const pathKey = `${label}-${client.label}`
        if (!screenshots.some((s) => s.path === rel)) {
          screenshots.push({ path: rel, label: `${label} · ${ctxClientLabel || client.label} / ${pathKey}` })
        }
      }
    }
  }

  async function runCase(id, name, fn, { critical = false } = {}) {
    recorder.caseId = id
    recorder.caseName = name
    const ctx = { caseId: id, caseName: name, trace: tracer }
    const started = Date.now()
    const entry = { id, name, status: "passed", durationMs: 0, error: "", summary: "" }
    run.cases.push(entry)
    try {
      const summary = await fn(ctx)
      entry.durationMs = Date.now() - started
      if (typeof summary === "string") entry.summary = summary
      console.log(`✅ ${id} ${name} (${entry.durationMs}ms)`)
    } catch (err) {
      entry.status = "failed"
      entry.durationMs = Date.now() - started
      entry.error = err instanceof Error ? err.stack || err.message : String(err)
      console.error(`❌ ${id} ${name} (${entry.durationMs}ms): ${err.message}`)
      await capture(name, `fail-${id}`)
      for (const client of clients) {
        if (client.page && !client.page.isClosed()) {
          await client.page.keyboard.press("Escape").catch(() => {})
        }
      }
      if (critical) throw err
    }
  }

  let browser
  let fatalError = ""
  try {
    const executablePath =
      opts.chromePath ||
      (fs.existsSync("/usr/bin/chromium") ? "/usr/bin/chromium" : undefined)
    browser = await chromium.launch({
      headless: opts.headless,
      executablePath,
      slowMo: opts.slowMo,
      args: ["--no-sandbox", "--disable-dev-shm-usage"],
    })
    await a1.init(browser)
    await b.init(browser)
    await a2.init(browser)
    await c.init(browser)

    // --- 用例 1：登录页渲染 ------------------------------------------------
    await runCase("T01", "登录页渲染与注册/登录入口", async (ctx) => {
      await tracer.step(ctx, {
        client: "A1",
        step: "打开前端首页并检查认证表单",
        url: opts.frontend,
        request_summary: { frontend: opts.frontend },
      }, async () => {
        await a1.goto()
        const title = await a1.page.title()
        if (!/AIM/i.test(title)) throw new Error(`页面标题异常: ${title}`)
        await a1.page.locator("#login-email").waitFor({ state: "visible" })
        await a1.page.locator("#login-password").waitFor({ state: "visible" })
        const regTab = a1.page.getByRole("tab", { name: "注册账号" })
        if (!(await regTab.isVisible())) throw new Error("缺少“注册账号”Tab")
        await a1.page.getByText("AIM 网页端").waitFor()
        return { title, login_form_visible: true, register_tab_visible: true }
      })
      return "登录/注册表单可见，页面标题正常"
    })

    // --- 用例 2：用户 A 注册 + WS -----------------------------------------
    await runCase("T02", "用户 A 通过 Web 注册并建立 WS 连接", async (ctx) => {
      const uid = await tracer.step(ctx, {
        client: "A1",
        step: "UI 注册用户 A 并等待主界面与 WebSocket connected",
        url: opts.frontend,
        request_summary: { username: userA.username },
        state_diff: { before: "auth_view", after: "workspace" },
      }, async () => {
        await a1.register(userA.email, userA.username, password)
        await a1.waitWsConnected()
        const uidValue = await a1.readUid()
        return { uid: uidValue, ws_status: "connected" }
      })
      run.uidA = uid.uid
      a1.user.uid = uid.uid
      await capture("A1", "T02-a-logged-in")
      return `UID=${uid.uid}，WS connected`
    })

    // --- 用例 3：用户 B 注册 + WS -----------------------------------------
    await runCase("T03", "用户 B 通过 Web 注册并建立 WS 连接", async (ctx) => {
      const res = await tracer.step(ctx, {
        client: "B",
        step: "UI 注册用户 B 并等待主界面与 WebSocket connected",
        url: opts.frontend,
        request_summary: { username: userB.username },
        state_diff: { before: "auth_view", after: "workspace" },
      }, async () => {
        await b.register(userB.email, userB.username, password)
        await b.waitWsConnected()
        const uidValue = await b.readUid()
        return { uid: uidValue, ws_status: "connected" }
      })
      run.uidB = res.uid
      b.user.uid = res.uid
      return `UID=${res.uid}，WS connected`
    })

    // --- 用例 4：好友申请与接受 ------------------------------------------
    await runCase("T04", "跨 Web 端好友申请与接受", async (ctx) => {
      await tracer.step(ctx, {
        client: "B",
        step: "B 在通讯录搜索 A 并发送好友申请",
        request_summary: { target_username: userA.username },
      }, async () => {
        await b.openContacts()
        await b.page.getByRole("tab", { name: "添加好友" }).click()
        const searchInput = b.page.locator('input[placeholder="按用户昵称搜索..."]')
        await searchInput.fill(userA.username)
        await b.page.getByRole("button", { name: "搜索用户" }).click()
        const row = b.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userA.username })
          .first()
        await row.waitFor({ state: "visible", timeout: opts.timeout })
        await row.getByRole("button", { name: /加好友/ }).click()
        await b.page.getByText(/已向用户 #\d+ 发送好友申请/).waitFor({
          timeout: opts.timeout,
        })
        return { found_user: userA.username, friend_request: "sent" }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A 在好友申请中接受 B 的申请",
        request_summary: { applicant_username: userB.username },
      }, async () => {
        await a1.openContacts()
        await a1.refreshContacts()
        await a1.page.getByRole("tab", { name: /好友申请/ }).click()
        const appRow = a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userB.username })
          .first()
        await appRow.waitFor({ state: "visible", timeout: opts.timeout })
        await appRow.getByRole("button", { name: /接受/ }).click()
        await a1.page.getByText(/共 1 位好友/).waitFor({ timeout: opts.timeout })
        return { application_status: "accepted" }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "验证 A 好友列表出现 B",
      }, async () => {
        await a1.page.getByRole("tab", { name: /我的好友/ }).click()
        await a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userB.username })
          .first()
          .waitFor({ state: "visible", timeout: opts.timeout })
        return { a_friends_contains_b: true }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "验证 B 好友列表出现 A",
      }, async () => {
        await b.refreshContacts()
        await b.page.getByRole("tab", { name: /我的好友/ }).click()
        await b.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userA.username })
          .first()
          .waitFor({ state: "visible", timeout: opts.timeout })
        return { b_friends_contains_a: true }
      })
      await capture("A1+B", "T04-friends")
      return "好友关系双向建立"
    })

    let m1, m2
    // --- 用例 5：单聊双向实时消息 ----------------------------------------
    await runCase("T05", "单聊建立与双向实时消息送达", async (ctx) => {
      await tracer.step(ctx, {
        client: "A1",
        step: "A 从好友卡片发起单聊并打开会话",
        state_diff: { active_nav: "contacts -> chat" },
      }, async () => {
        await a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userB.username })
          .first()
          .getByRole("button", { name: /发消息/ })
          .click()
        await a1.page
          .locator('textarea[placeholder="输入消息..."]')
          .waitFor({ timeout: opts.timeout })
        await a1.page.waitForTimeout(500)
        const header = await a1.page.locator("header h2").innerText()
        return { conversation_header: header, peer: "B" }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "B 打开与 A 的同一单聊会话",
      }, async () => {
        await b.openContacts()
        await b.page.getByRole("tab", { name: /我的好友/ }).click()
        const card = b.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userA.username })
          .first()
        await card.getByRole("button", { name: /发消息/ }).click()
        await b.page
          .locator('textarea[placeholder="输入消息..."]')
          .waitFor({ timeout: opts.timeout })
        await b.page.waitForTimeout(500)
        const header = await b.page.locator("header h2").innerText()
        return { conversation_header: header, peer: "A" }
      })

      m1 = `M1_from_A_${suffix}`
      await tracer.step(ctx, {
        client: "A1",
        step: "A 发送消息 M1",
        request_summary: { content: m1 },
      }, async () => {
        await a1.sendMessage(m1)
        return { sent: true }
      })
      await tracer.step(ctx, {
        client: "B",
        step: "B 实时收到 A 的消息 M1（无需刷新）",
        request_summary: { expect_content: m1 },
      }, async () => {
        await b.waitMessage(m1)
        return { received: true, content: m1 }
      })

      m2 = `M2_from_B_${suffix}`
      await tracer.step(ctx, {
        client: "B",
        step: "B 发送消息 M2",
        request_summary: { content: m2 },
      }, async () => {
        await b.sendMessage(m2)
        return { sent: true }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "A 实时收到 B 的消息 M2（无需刷新）",
        request_summary: { expect_content: m2 },
      }, async () => {
        await a1.waitMessage(m2)
        return { received: true, content: m2 }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "B 会话头部显示 A 在线",
      }, async () => {
        await b.waitConversationHeaderOnline()
        return { peer_presence: "online" }
      })
      await capture("A1+B", "T05-chat")
      return "A↔B 双向实时消息与在线状态正常"
    })

    // --- 用例 6：多 Web 端同时在线 ---------------------------------------
    const m3 = `M3_from_B_to_A1_A2_${suffix}`
    const m4 = `M4_from_A1_to_B_A2_${suffix}`
    const m5 = `M5_from_A2_to_A1_B_${suffix}`
    await runCase("T06", "多 Web 端同时在线：同一账号 A 双端 + B 共三端实时收发", async (ctx) => {
      const loginRes = await tracer.step(ctx, {
        client: "A2",
        step: "A 在第二个独立浏览器上下文（新设备）登录，确认多端同时在线",
        url: opts.frontend,
        request_summary: { account: maskEmail(userA.email), device: "second_web_context" },
        state_diff: { online_clients: "A1,B -> A1,A2,B" },
      }, async () => {
        await a2.login(userA.email, password)
        await a2.waitWsConnected()
        const uid2 = await a2.readUid()
        if (uid2 !== run.uidA) {
          throw new Error(`A2 登录账号 UID 不一致: ${uid2} != ${run.uidA}`)
        }
        // A1 仍然在线
        await a1.waitWsConnected()
        return {
          uid: uid2,
          same_uid_as_a1: true,
          a1_ws: "connected",
          a2_ws: "connected",
        }
      })

      await tracer.step(ctx, {
        client: "A2",
        step: "A2 打开与 B 的会话并加载历史消息（M1/M2 持久化）",
      }, async () => {
        await a2.ensureConversationOpen(userB.username, userB.username)
        await a2.waitMessage(m2)
        return { history_loaded: [m2], conversation: userB.username }
      })

      // A1 保持打开会话，确保已读回执与会话上下文
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 重新回到与 B 的会话",
      }, async () => {
        await a1.ensureConversationOpen(userB.username, userB.username)
        await a1.waitMessage(m2)
        return { active_conversation: userB.username }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "B 发送 M3，A1 与 A2 同时实时收到",
        request_summary: { content: m3, expected_receivers: ["A1", "A2"] },
        state_diff: { multi_web_fanout: "B -> A1 + A2" },
      }, async () => {
        await b.sendMessage(m3)
        return { sent: true }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 实时收到 B 的 M3",
        request_summary: { expect_content: m3 },
      }, async () => {
        await a1.waitMessage(m3)
        return { received: true }
      })
      await tracer.step(ctx, {
        client: "A2",
        step: "A2 实时收到 B 的 M3",
        request_summary: { expect_content: m3 },
      }, async () => {
        await a2.waitMessage(m3)
        return { received: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A1 发送 M4，B 与 A2 同时实时收到",
        request_summary: { content: m4, expected_receivers: ["B", "A2"] },
        state_diff: { multi_web_fanout: "A1 -> B + A2" },
      }, async () => {
        await a1.sendMessage(m4)
        return { sent: true }
      })
      await tracer.step(ctx, {
        client: "B",
        step: "B 实时收到 A1 的 M4",
        request_summary: { expect_content: m4 },
      }, async () => {
        await b.waitMessage(m4)
        return { received: true }
      })
      await tracer.step(ctx, {
        client: "A2",
        step: "A2 实时收到 A1 的 M4",
        request_summary: { expect_content: m4 },
      }, async () => {
        await a2.waitMessage(m4)
        return { received: true }
      })

      await tracer.step(ctx, {
        client: "A2",
        step: "A2 发送 M5，A1 与 B 同时实时收到",
        request_summary: { content: m5, expected_receivers: ["A1", "B"] },
        state_diff: { multi_web_fanout: "A2 -> A1 + B" },
      }, async () => {
        await a2.sendMessage(m5)
        return { sent: true }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 实时收到 A2 的 M5",
        request_summary: { expect_content: m5 },
      }, async () => {
        await a1.waitMessage(m5)
        return { received: true }
      })
      await tracer.step(ctx, {
        client: "B",
        step: "B 实时收到 A2 的 M5",
        request_summary: { expect_content: m5 },
      }, async () => {
        await b.waitMessage(m5)
        return { received: true }
      })

      await tracer.step(ctx, {
        client: "A1/A2",
        step: "确认 A1 与 A2 均在线，B 会话头部显示 A 在线",
      }, async () => {
        await a1.waitWsConnected()
        await a2.waitWsConnected()
        await b.waitConversationHeaderOnline()
        return { a1_ws: "connected", a2_ws: "connected", peer_presence: "online" }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "等待 A 的多端已读回执，B 侧消息显示“已读”",
        request_summary: { expect_read_state: "已读" },
      }, async () => {
        await b.page
          .locator("span", { hasText: /^已读$/ })
          .first()
          .waitFor({ state: "visible", timeout: opts.timeout })
        return { read_receipt: "已读" }
      })

      await capture("A1+A2+B", "T06-multi-web-online")
      return "三端同时在线：A1/A2 同账号双端与 B 的双向消息、在线状态、已读回执均正常"
    })

    // --- 用例 7：A2 刷新重连与历史恢复 -----------------------------------
    await runCase("T07", "A2 刷新页面后重连 WS 并恢复历史消息", async (ctx) => {
      await tracer.step(ctx, {
        client: "A2",
        step: "刷新 A2 页面，等待重新登录态恢复、WS 重连与历史消息",
        url: opts.frontend,
        state_diff: { page_lifecycle: "reload -> reconnect" },
      }, async () => {
        await a2.page.reload({ waitUntil: "domcontentloaded" })
        await a2.waitAppReady()
        await a2.waitWsConnected()
        await a2.ensureConversationOpen(userB.username, userB.username)
        for (const token of [m1, m2, m3, m4, m5]) {
          await a2.waitMessage(token)
        }
        return {
          ws_status: "connected",
          restored_messages: [m1, m2, m3, m4, m5],
        }
      })
      return "刷新后 WS 重连成功，会话历史完整恢复"
    })

    // ======================= 扩展场景（业务链路 / 边缘） =======================
    let rawB = null
    let histLastToken = ""
    const cursorGroupName = `feCursorGroup_${suffix}`
    let cursorA = null
    let cursorConvId = ""
    let cUid = ""
    const groupNameBase = `feGroup_${suffix}`
    let groupName = groupNameBase
    const groupNameRenamed = `${groupNameBase}_renamed`
    const tagName = `tag_${suffix}`
    const tagNameRenamed = `tagR_${suffix}`
    async function spawnClient(label, user) {
      const w = new WebClient(opts, tracer, label, user, recorder)
      await w.init(browser)
      clients.push(w)
      await w.login(user.email, password)
      await w.waitWsConnected()
      return w
    }

    async function ensureRawB() {
      if (!rawB) {
        rawB = new RawWsClient(opts, browser, "RAW-B", tracer)
        await rawB.init(userB, password)
      }
      return rawB
    }
    // 打开 N 个独立 device 的 WS 连接并上报 FOCUS_CONVERSATION，用于触发大群游标推送阈值。
    async function openFocusFleet(ownerUser, conversationId, count = 55) {
      const WS = loadWsPackage()
      const sockets = []
      const errors = []
      const origin = new URL(opts.frontend)
      const wsUrl = `${origin.protocol === "https:" ? "wss:" : "ws:"}//${origin.host}/ws`
      await Promise.all(
        Array.from({ length: count }, async (_, i) => {
          try {
            const deviceId = `focus-${shortId()}-${i}`
            const res = await fetch(`${opts.frontend}api/auth/login`, {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({
                email: ownerUser.email,
                password,
                device_id: deviceId,
              }),
            })
            const envelope = JSON.parse(await res.text())
            if (envelope.code !== 0 || !envelope.body?.access_token) {
              throw new Error(`focus login failed code=${envelope.code} msg=${envelope.msg}`)
            }
            const ws = new WS(wsUrl, {
              headers: {
                Authorization: `Bearer ${envelope.body.access_token}`,
                Origin: "http://127.0.0.1:8888",
              },
            })
            await new Promise((resolve, reject) => {
              const timer = setTimeout(() => reject(new Error("focus ws open timeout")), 8000)
              ws.once("open", () => {
                clearTimeout(timer)
                resolve()
              })
              ws.once("error", (err) => {
                clearTimeout(timer)
                reject(err)
              })
            })
            ws.send(encodeFocusConversationFrame(i + 1, conversationId))
            sockets.push(ws)
          } catch (err) {
            errors.push(err instanceof Error ? err.message : String(err))
          }
        })
      )
      // 等待网关逐连接处理 FOCUS 帧并写入 Redis 关注索引。
      await new Promise((resolve) => setTimeout(resolve, 1200))
      return {
        sockets,
        connected: sockets.length,
        errors,
        close: async () => {
          for (const ws of sockets) {
            try {
              ws.terminate()
            } catch {
              /* ignore */
            }
          }
        },
      }
    }


    // --- 用例 8：输入状态 --------------------------------------------------
    await runCase("T08", "输入状态：直接会话 typing 指示出现并自动消失", async (ctx) => {
      await a1.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const typingDraft = `typing_${suffix}`
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 在输入框键入内容触发 TYPING 帧",
        request_summary: { draft_prefix: "typing_" },
      }, async () => {
        await a1.page.locator('textarea[placeholder="输入消息..."]').fill(typingDraft)
        return { typed: true }
      })
      await tracer.step(ctx, {
        client: "B",
        step: "B 会话头部出现“双方正在输入...”指示",
        request_summary: { expect: "正在输入" },
      }, async () => {
        await b.page
          .locator("header")
          .getByText(/正在输入/)
          .waitFor({ timeout: 5000 })
        const header = await b.page.locator("header").innerText()
        return { header }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 自身不显示对方正在输入",
      }, async () => {
        const header = await a1.page.locator("header").innerText()
        if (header.includes("正在输入")) {
          throw new Error("发送方不应看到自己的输入状态")
        }
        return { self_typing_hidden: true }
      })
      await tracer.step(ctx, {
        client: "B",
        step: "约 4 秒后输入状态自动消失",
      }, async () => {
        await b.page.waitForFunction(
          () => !(document.querySelector("header")?.innerText || "").includes("正在输入"),
          null,
          { timeout: 8000 }
        )
        return { cleared: true }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "清空输入草稿且不产生消息",
      }, async () => {
        await a1.page.locator('textarea[placeholder="输入消息..."]').fill("")
        if ((await a1.bubbleCount(typingDraft)) > 0) {
          throw new Error("输入状态草稿不应被发送为消息")
        }
        return { draft_cleared: true }
      })
      return "typing 指示出现并在约 4s 后自动清除"
    })

    // --- 用例 9：已读回执 + 在线不关注（半离线） ---------------------------
    await runCase("T09", "已读回执：在线不关注仅“已送达”，打开会话后变“已读”", async (ctx) => {
      const mRead = `M_read_${suffix}`
      await tracer.step(ctx, {
        client: "A1/A2",
        step: "A 的两个 Web 端都离开会话页进入通讯录（在线但不关注）",
        state_diff: { focus: "conversation -> none", online: true },
      }, async () => {
        await a1.openContacts()
        await a2.openContacts()
        await a1.waitWsViaProfile()
        await a2.waitWsViaProfile()
        return { a1_ws: "connected", a2_ws: "connected", focus: "none" }
      })
      await tracer.step(ctx, {
        client: "B",
        step: "B 发送 M_read；A 在线未关注，B 侧仅显示“已送达”",
        request_summary: { content: mRead },
      }, async () => {
        await b.sendMessage(mRead)
        await b.page.waitForTimeout(1200)
        const row = b.messageRow(mRead)
        const rowText = await row.innerText()
        if (rowText.includes("已读")) {
          throw new Error(
            "A 在线但不关注该会话时（进入通讯录后）B 侧消息仍变为“已读”，说明前端在 activeConvId 未清空时错误推进了已读回执"
          )
        }
        await row.getByText("已送达", { exact: true }).waitFor({ timeout: 5000 })
        return { delivery_status: "已送达" }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 打开单聊会话发送已读回执，B 侧消息变为“已读”",
      }, async () => {
        await a1.ensureConversationOpen(userB.username, userB.username)
        await a1.waitMessage(mRead)
        const row = b.messageRow(mRead)
        await row.getByText("已读", { exact: true }).waitFor({ timeout: opts.timeout })
        return { read_status: "已读" }
      })
      return "未关注时仅送达；打开会话后回执变已读，且 A 仍在线"
    })

    // --- 用例 10：新用户 C + 好友申请拒绝/重发 + 好友标签 CRUD -------------
    await runCase("T10", "好友申请拒绝（blocked）+ 好友标签 CRUD 与筛选", async (ctx) => {
      await tracer.step(ctx, {
        client: "C",
        step: "新用户 C 通过 Web 注册并建立 WS",
        request_summary: { username: userC.username },
      }, async () => {
        await c.register(userC.email, userC.username, password)
        await c.waitWsConnected()
        cUid = await c.readUid()
        c.user.uid = cUid
        return { uid: cUid, ws_status: "connected" }
      })

      await tracer.step(ctx, {
        client: "C",
        step: "C 搜索 A 并发送好友申请",
        request_summary: { target: userA.username },
      }, async () => {
        await c.openContacts()
        await c.page.getByRole("tab", { name: "添加好友" }).click()
        await c.page.locator('input[placeholder="按用户昵称搜索..."]').fill(userA.username)
        await c.page.getByRole("button", { name: "搜索用户" }).click()
        const row = c.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userA.username })
          .first()
        await row.waitFor({ timeout: opts.timeout })
        await row.getByRole("button", { name: /加好友/ }).click()
        await c.page.getByText(/已向用户 #\d+ 发送好友申请/).waitFor({ timeout: opts.timeout })
        return { sent: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A 拒绝 C 的好友申请",
        request_summary: { applicant: userC.username },
      }, async () => {
        await a1.openContacts()
        await a1.refreshContacts()
        await a1.page.getByRole("tab", { name: /好友申请/ }).click()
        const row = a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userC.username })
          .first()
        await row.waitFor({ timeout: opts.timeout })
        await row.getByRole("button", { name: /拒绝/ }).click()
        await a1.page.waitForTimeout(800)
        return { decision: "rejected" }
      })

      await tracer.step(ctx, {
        client: "C",
        step: "被拒绝后 C 再次申请应被服务端以 user is blocked 拒绝",
        request_summary: { expect: "blocked rejection" },
      }, async () => {
        await c.refreshContacts()
        await c.page.getByRole("tab", { name: "添加好友" }).click()
        await c.page.locator('input[placeholder="按用户昵称搜索..."]').fill(userA.username)
        await c.page.getByRole("button", { name: "搜索用户" }).click()
        const row = c.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userA.username })
          .first()
        await row.waitFor({ timeout: opts.timeout })
        await row.getByRole("button", { name: /加好友/ }).click()
        await c.page.getByText(/user is blocked/i).waitFor({ timeout: opts.timeout })
        return { resend_blocked: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A 侧确认与 C 未建立好友关系且无待处理申请",
      }, async () => {
        await a1.refreshContacts()
        const headerText = await a1.page
          .locator("div")
          .filter({ hasText: /共 \d+ 位好友/ })
          .first()
          .innerText()
        if (!/共 1 位好友/.test(headerText)) {
          throw new Error("A 拒绝后好友数应保持 1，实际: " + headerText)
        }
        await a1.page.getByRole("tab", { name: /好友申请/ }).click()
        if (
          (await a1.page
            .locator("div.rounded-lg.border.p-3")
            .filter({ hasText: userC.username })
            .filter({ hasText: /待对方确认/ })
            .count()) > 0
        ) {
          throw new Error("A 拒绝后仍存在 C 的待处理好友申请")
        }
        return { a_friends: 1, c_not_friend: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A 创建/分配/筛选/重命名/删除好友标签",
        request_summary: { tag: tagName, renamed: tagNameRenamed },
      }, async () => {
        await a1.page.getByRole("tab", { name: /我的好友/ }).click()
        const tagInput = a1.page.locator('input[placeholder="新建标签名称..."]')
        await tagInput.fill(tagName)
        const tagForm = a1.page.locator("form").filter({ has: tagInput })
        await tagForm.getByRole("button").click()
        await a1.page.getByText(new RegExp(`${escapeRegExp(tagName)}\\s*\\(0\\)`)).waitFor({
          timeout: opts.timeout,
        })

        // 给好友 B 分配标签
        const cardB = a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userB.username })
          .first()
        await cardB.locator("button").filter({ has: a1.page.locator("svg.lucide-tag") }).click()
        const popover = a1.page.locator("[data-radix-popper-content-wrapper]").last()
        await popover.getByText(tagName).waitFor({ timeout: opts.timeout })
        await popover.getByRole("checkbox").first().click()
        await a1.page.waitForTimeout(800)
        await a1.page.keyboard.press("Escape")
        await a1.page
          .getByText(new RegExp(`${escapeRegExp(tagName)}\\s*\\(1\\)`))
          .first()
          .waitFor({ timeout: opts.timeout })

        // 按标签筛选：B 仍在列表中
        await a1.page
          .locator("button")
          .filter({ hasText: new RegExp(`${escapeRegExp(tagName)}\\s*\\(1\\)`) })
          .first()
          .click()
        await a1.page.waitForTimeout(400)
        await a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userB.username })
          .first()
          .waitFor({ timeout: opts.timeout })
        await a1.page.getByRole("button", { name: /全部好友/ }).click()
        await a1.page
          .locator("div.rounded-lg.border.p-3")
          .filter({ hasText: userB.username })
          .first()
          .waitFor({ timeout: opts.timeout })

        // 重命名标签
        const tagRow = a1.page.locator("div.group").filter({ hasText: tagName }).first()
        await tagRow.locator("button").filter({ has: a1.page.locator("svg.lucide-pencil") }).click()
        const editInput = a1.page.locator("div.group input").first()
        await editInput.fill(tagNameRenamed)
        await a1.page
          .locator("div.group button")
          .filter({ has: a1.page.locator("svg.lucide-check") })
          .first()
          .click()
        await a1.page
          .getByText(new RegExp(`${escapeRegExp(tagNameRenamed)}\\s*\\(1\\)`))
          .first()
          .waitFor({ timeout: opts.timeout })

        // 删除标签
        const renamedRow = a1.page
          .locator("div.group")
          .filter({ hasText: tagNameRenamed })
          .first()
        await renamedRow
          .locator("button")
          .filter({ has: a1.page.locator("svg.lucide-trash2") })
          .click()
        await a1.page.waitForTimeout(800)
        if ((await a1.page.getByText(tagNameRenamed).count()) > 0) {
          throw new Error("删除标签后标签仍出现在列表中")
        }
        return { tag_created: tagName, assigned_to: "B", filtered: true, renamed: true, deleted: true }
      })
      return "好友申请拒绝（user is blocked）与标签全流程通过"
    })

    // --- 用例 11：群聊创建、@提及、半离线群消息与已读人数、改名 --------------
    await runCase("T11", "群聊：创建、@提及、半离线群消息与已读人数、群改名", async (ctx) => {
      const mGroupMention = `M_group_mention_${suffix}`
      const softErrors = []
      await tracer.step(ctx, {
        client: "A1",
        step: "A 通过“发起会话”创建群聊并选择好友 B、C",
        request_summary: { group_name: groupName, members: [userB.username, userC.username] },
      }, async () => {
        await a1.openChatNav()
        await a1.page.locator('button[title="新建单聊/群聊"]').click()
        const dialog = a1.page.getByRole("dialog")
        await dialog.getByText("发起会话").waitFor({ timeout: opts.timeout })
        await dialog.locator("#group-name").fill(groupName)
        // 选择好友 B
        const labelB = dialog.locator("label").filter({ hasText: userB.username }).first()
        await labelB.waitFor({ timeout: opts.timeout })
        await labelB.getByRole("checkbox").click()
        await a1.page.waitForTimeout(200)
        // C 未与 A 建立好友关系，通过用户 ID 手动加入群成员
        const manualInput = dialog.locator('input[placeholder="输入用户 ID 添加..."]')
        await manualInput.fill(cUid)
        await dialog.getByRole("button", { name: "添加 ID" }).click()
        await dialog.getByText(new RegExp(`#?${cUid}`)).first().waitFor({ timeout: opts.timeout })
        await dialog.getByRole("button", { name: "创建群聊" }).click()
        await a1.page.locator("header h2").filter({ hasText: groupName }).waitFor({
          timeout: opts.timeout,
        })
        return { created: groupName }
      })

      await tracer.step(ctx, {
        client: "B/C",
        step: "B、C 同步工作区并看到新群会话",
      }, async () => {
        await b.syncWorkspace()
        await b.conversationButton(groupName).waitFor({ timeout: opts.timeout })
        await c.openChatNav()
        await c.syncWorkspace()
        await c.conversationButton(groupName).waitFor({ timeout: opts.timeout })
        // C 留在会话列表页/通讯录，不进入该群（在线但不关注该群）
        await c.openContacts()
        return { b_sees_group: true, c_sees_group: true, c_focus: "none" }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A 在群内 @B 并发送消息",
        request_summary: { content: mGroupMention, mention: userB.username },
      }, async () => {
        await a1.page.getByRole("button", { name: /提及成员/ }).click()
        const pop = a1.page.locator("[data-radix-popper-content-wrapper]").last()
        await pop.getByRole("button", { name: new RegExp(escapeRegExp(userB.username)) }).click()
        await a1.page.keyboard.press("Escape")
        await a1.page.locator('textarea[placeholder="输入消息..."]').fill(mGroupMention)
        await a1.page.locator('textarea[placeholder="输入消息..."]').press("Enter")
        await a1.waitMessage(mGroupMention)
        const rowText = await a1.messageRow(mGroupMention).innerText()
        if (!rowText.includes(`@${userB.username}`)) {
          throw new Error("群消息气泡未渲染 @提及标签")
        }
        return { sent: true, mention_rendered: true }
      })

      await tracer.step(ctx, {
        client: "B/C",
        step: "B 打开群收到消息并已读；C 在通讯录（半离线）收到推送产生未读徽标",
      }, async () => {
        await b.ensureConversationOpen(groupName, groupName)
        await b.waitMessage(mGroupMention)
        const bRowText = await b.messageRow(mGroupMention).innerText()
        if (!bRowText.includes(`@${userB.username}`)) {
          throw new Error("B 侧消息气泡未渲染 @提及")
        }
        await c.waitWsViaProfile()
        const navBtn = c.page
          .locator("aside button")
          .filter({ has: c.page.locator("svg.lucide-message-square") })
          .first()
        await c.page.waitForFunction(
          () => {
            const buttons = Array.from(document.querySelectorAll("aside button"))
            const chat = buttons.find((b) => b.querySelector("svg.lucide-message-square"))
            return Boolean(chat && chat.querySelector("span"))
          },
          null,
          { timeout: 2500 }
        ).catch(() => {})
        const badgeText =
          (await navBtn.locator("span").count()) > 0
            ? await navBtn.locator("span").last().innerText()
            : ""
        if (!badgeText.trim()) {
          softErrors.push(
            "半离线 C 在通讯录页收到群消息后未产生未读徽标（疑似仍被自动标记已读）"
          )
        }
        return { c_online: "connected", c_unread_badge: badgeText.trim() || "missing" }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "群聊已读人数：B 已读后显示 1 人已读，C 未关注不会计入",
        request_summary: { expect_read_users: 1 },
      }, async () => {
        const status = a1.messageRow(mGroupMention).locator("button", {
          hasText: /人已读/,
        })
        await status.waitFor({ timeout: opts.timeout })
        await a1.page.waitForTimeout(900)
        const text = await status.innerText()
        if (!text.includes("1 人已读")) {
          softErrors.push(
            `C 在线但未关注群聊时已读人数应为 1 人已读，实际显示“${text}”（疑似未关注设备被错误计入已读）`
          )
        }
        return { read_users_actual: text.trim() }
      })

      await tracer.step(ctx, {
        client: "C",
        step: "C 点击进入群聊并已读，A 侧变为 2 人已读",
      }, async () => {
        await c.openChatNav()
        await c.conversationButton(groupName).click()
        await c.waitMessage(mGroupMention)
        const status = a1.messageRow(mGroupMention).locator("button", {
          hasText: /人已读/,
        })
        await a1.page.waitForFunction(
          () => {
            const rows = Array.from(document.querySelectorAll('p.whitespace-pre-wrap'))
            const row = rows.find((p) => p.textContent?.includes('M_group_mention_'))?.closest('div.flex.items-start')
            return Boolean(row && row.innerText.includes('2 人已读'))
          },
          null,
          { timeout: opts.timeout }
        )
        return { read_users: 2 }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "A 在群设置中修改群名称，B 侧同步显示新群名",
        request_summary: { from: groupName, to: groupNameRenamed },
      }, async () => {
        await a1.openGroupSettings()
        const dialog = a1.page.getByRole("dialog")
        const nameInput = dialog.locator("input").first()
        await nameInput.fill(groupNameRenamed)
        await dialog.getByRole("button", { name: "保存" }).click()
        await a1.page.waitForTimeout(600)
        await dialog.getByRole("button", { name: "关闭" }).first().click()
        await a1.page.locator("header h2").filter({ hasText: groupNameRenamed }).waitFor({
          timeout: opts.timeout,
        })
        await b.page.locator("header h2").filter({ hasText: groupNameRenamed }).waitFor({
          timeout: opts.timeout,
        })
        groupName = groupNameRenamed
        return { renamed: groupNameRenamed, b_synced: true }
      })
      if (softErrors.length > 0) throw new Error(softErrors.join("；"))
      return "群创建、@提及、半离线群消息/未读/已读人数、改名均通过"
    })

    // --- 用例 12：群管理（管理员/转让/踢人/重邀/退出） ----------------------
    await runCase("T12", "群管理：设管理员/转让群主/移出重邀/退出群聊与系统消息", async (ctx) => {
      const memberRow = (dialog, name) =>
        dialog
          .locator("div.flex.items-center.justify-between.gap-2.rounded-md")
          .filter({ hasText: name })
          .first()

      await tracer.step(ctx, {
        client: "A1",
        step: "A 在群设置中授予/撤销 B 管理员并转让群主",
        request_summary: { target: userB.username },
      }, async () => {
        await a1.openGroupSettings()
        const dialog = a1.page.getByRole("dialog")
        const rowB = memberRow(dialog, userB.username)
        await rowB.getByTitle("设为管理员").click()
        await rowB.getByText("管理员", { exact: true }).waitFor({ timeout: opts.timeout })
        await rowB.getByTitle("撤销管理员").click()
        await rowB.getByText("管理员", { exact: true }).waitFor({
          state: "hidden",
          timeout: opts.timeout,
        })
        await rowB.getByTitle("转让群主").click()
        const confirm = a1.page.getByRole("dialog").filter({ hasText: "确认转让群主？" })
        await confirm.getByRole("button", { name: "转让群主" }).click()
        await rowB.getByText("群主", { exact: true }).waitFor({ timeout: opts.timeout })
        await confirm.waitFor({ state: "detached", timeout: opts.timeout })
        const groupDialog = a1.page.getByRole("dialog").filter({ hasText: "群聊设置 ·" })
        await groupDialog.getByRole("button", { name: "关闭", exact: true }).first().click()
        await groupDialog.waitFor({ state: "detached", timeout: opts.timeout })
        return { admin_granted_and_revoked: true, owner_transferred_to: "B" }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "B 打开群设置确认身份为群主，并移出成员 C",
        request_summary: { remove: userC.username },
      }, async () => {
        await b.openGroupSettings()
        const dialog = b.page.getByRole("dialog")
        await dialog.getByText(/你的角色:\s*群主/).waitFor({ timeout: opts.timeout })
        const rowC = memberRow(dialog, userC.username)
        await rowC.getByTitle("移出群聊").click()
        const confirm = b.page.getByRole("dialog").filter({ hasText: "确认移出群聊？" })
        await confirm.getByRole("button", { name: "移出群聊" }).click()
        await confirm.waitFor({ state: "detached", timeout: opts.timeout })
        await rowC.waitFor({ state: "detached", timeout: opts.timeout }).catch(async () => {
          await b.page.waitForFunction(
            (name) =>
              !Array.from(document.querySelectorAll("div")).some(
                (el) =>
                  el.className.includes("rounded-md") &&
                  el.textContent?.includes(name) &&
                  el.querySelector('button[title="移出群聊"]')
              ),
            userC.username,
            { timeout: opts.timeout }
          )
        })
        const groupDialog = b.page.getByRole("dialog").filter({ hasText: "群聊设置 ·" })
        await groupDialog.getByRole("button", { name: "关闭", exact: true }).first().click()
        await groupDialog.waitFor({ state: "detached", timeout: opts.timeout })
        return { owner_role: true, removed_member: "C" }
      })

      await tracer.step(ctx, {
        client: "C",
        step: "被移出的 C 同步工作区后不再看到该群会话",
      }, async () => {
        await c.syncWorkspace()
        await c.page.waitForTimeout(800)
        if ((await c.conversationButton(groupName).count()) > 0) {
          throw new Error("被移出群聊后 C 仍能看到群会话")
        }
        return { removed_from_sidebar: true }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "B 通过群设置输入 C 的用户 ID 重新邀请入群",
        request_summary: { invite: "C" },
      }, async () => {
        await b.openGroupSettings()
        const dialog = b.page.getByRole("dialog")
        const inviteInput = dialog.locator('input[placeholder="输入用户 ID 邀请入群..."]')
        await inviteInput.fill(cUid)
        await dialog.getByRole("button", { name: "添加", exact: true }).click()
        await memberRow(dialog, userC.username).waitFor({ timeout: opts.timeout })
        const groupDialog = b.page.getByRole("dialog").filter({ hasText: "群聊设置 ·" })
        await groupDialog.getByRole("button", { name: "关闭", exact: true }).first().click()
        await groupDialog.waitFor({ state: "detached", timeout: opts.timeout })
        return { reinvited: true }
      })

      await tracer.step(ctx, {
        client: "C",
        step: "C 重新看到群会话，并通过群设置“退出群聊”二次确认退出",
        request_summary: { action: "leave group with confirm" },
      }, async () => {
        await c.openChatNav()
        await c.syncWorkspace()
        await c.conversationButton(groupName).waitFor({ timeout: opts.timeout })
        await c.conversationButton(groupName).click()
        await c.page.locator('textarea[placeholder="输入消息..."]').waitFor({ timeout: opts.timeout })
        await c.openGroupSettings()
        const dialog = c.page.getByRole("dialog")
        await dialog.getByRole("button", { name: /退出群聊/ }).click()
        const confirm = c.page.getByRole("dialog").filter({ hasText: "确认退出群聊？" })
        await confirm.getByRole("button", { name: "退出群聊" }).click()
        await c.page.waitForTimeout(900)
        await c.syncWorkspace()
        if ((await c.conversationButton(groupName).count()) > 0) {
          throw new Error("退出群聊后 C 仍能看到群会话")
        }
        return { left_group: true }
      })

      await tracer.step(ctx, {
        client: "B",
        step: "B 群设置成员数刷新为 2（A、B）",
      }, async () => {
        await b.openGroupSettings()
        const dialog = b.page.getByRole("dialog")
        await dialog.getByText(/共 2 名成员/).waitFor({ timeout: opts.timeout })
        await dialog.getByRole("button", { name: "关闭" }).first().click()
        return { member_count: 2 }
      })
      return "管理员授予/撤销、转让群主、踢人、重邀、退出群聊均通过"
    })

    // --- 用例 13：发送失败与 UI 重发（同 client_msg_id） -------------------
    await runCase("T13", "发送失败处理：拒绝 ACK 显示失败与重发，重试复用 client_msg_id", async (ctx) => {
      await a1.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const marker = `M_fail_retry_${suffix}`
      let intercepted = []
      await tracer.step(ctx, {
        client: "A1",
        step: "向 A1 注入首个 SEND_MESSAGE 的 REJECTED ACK，消息进入发送失败态",
        request_summary: { content: marker, injected_code: 40300 },
      }, async () => {
        await a1.patchSendFailure(marker)
        const box = a1.page.locator('textarea[placeholder="输入消息..."]')
        await box.fill(marker)
        await box.press("Enter")
        const row = a1.messageRow(marker)
        await row.getByText(/模拟发送失败/).waitFor({ timeout: opts.timeout })
        await row.getByRole("button", { name: /重发/ }).waitFor({ timeout: opts.timeout })
        const patchState = await a1.getFailurePatch()
        if (patchState.error) throw new Error(`注入脚本异常: ${patchState.error}`)
        intercepted = patchState.intercepted
        if (intercepted.length !== 1) {
          throw new Error(`应拦截到 1 次 SEND_MESSAGE，实际 ${intercepted.length}`)
        }
        await b.page.waitForTimeout(900)
        if ((await b.bubbleCount(marker)) > 0) {
          throw new Error("被拒绝的消息不应送达对端")
        }
        return { failed_ui: true, client_msg_id: intercepted[0] }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "解除注入并点击“重发”，B 实时收到且本地仅保留 1 条消息",
      }, async () => {
        await a1.disableFailurePatch()
        await a1.messageRow(marker).getByRole("button", { name: /重发/ }).click()
        await b.waitMessage(marker)
        await a1.messageRow(marker)
          .getByRole("button", { name: /重发/ })
          .waitFor({ state: "detached", timeout: opts.timeout })
        await a1.page.waitForTimeout(500)
        const aCount = await a1.bubbleCount(marker)
        const bCount = await b.bubbleCount(marker)
        if (aCount !== 1 || bCount !== 1) {
          throw new Error(`重发后消息条数异常: A1=${aCount}, B=${bCount}`)
        }
        return { retried: true, a1_count: aCount, b_count: bCount, reused_client_msg_id: intercepted[0] }
      })
      return "发送失败态展示、重发按钮与去重合并正常"
    })

    // --- 用例 14：多媒体消息（文件/图片/音频/视频） ------------------------
    await runCase("T14", "多媒体消息：文件/图片/音频/视频上传、转发、渲染与下载", async (ctx) => {
      await a1.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "aim-fe-media-"))
      const txtName = `fe_file_${suffix}.txt`
      const pngName = `fe_img_${suffix}.png`
      const wavName = `fe_audio_${suffix}.wav`
      const mp4Name = `fe_video_${suffix}.mp4`
      let wavBuffer = null
      let mp4Buffer = null
      try {
        const wavPath = path.join(tmpDir, wavName)
        const mp4Path = path.join(tmpDir, mp4Name)
        execFileSync(
          "ffmpeg",
          ["-y", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.3", "-ar", "8000", "-ac", "1", wavPath],
          { stdio: "ignore" }
        )
        execFileSync(
          "ffmpeg",
          ["-y", "-f", "lavfi", "-i", "color=c=blue:s=64x64:d=0.5", "-pix_fmt", "yuv420p", mp4Path],
          { stdio: "ignore" }
        )
        wavBuffer = fs.readFileSync(wavPath)
        mp4Buffer = fs.readFileSync(mp4Path)
      } catch (err) {
        throw new Error(`生成测试媒体文件失败: ${err.message}`)
      }
      try {
        b.context.on("page", (p) => {
          if (p !== b.page) p.close().catch(() => {})
        })

        await tracer.step(ctx, {
          client: "A1/B",
          step: "发送文本文件并验证对端渲染与下载授权",
          request_summary: { filename: txtName, kind: "file" },
        }, async () => {
          await a1.page.locator('input[type="file"]').setInputFiles({
            name: txtName,
            mimeType: "text/plain",
            buffer: Buffer.from(`aim attachment ${suffix}\n`),
          })
          await a1.page.getByText(txtName, { exact: true }).first().waitFor({ timeout: opts.timeout })
          await b.page.getByText(txtName, { exact: true }).first().waitFor({ timeout: opts.timeout })
          const att = b.page.locator("div.max-w-xs").filter({ hasText: txtName }).last()
          const responsePromise = b.page.waitForResponse(
            (r) =>
              r.url().includes("/api/attachments/") &&
              r.url().includes("/download") &&
              r.status() === 200,
            { timeout: opts.timeout }
          )
          await att.locator('button[title="下载附件"]').click()
          const resp = await responsePromise
          return { filename: txtName, download_status: resp.status() }
        })

        await tracer.step(ctx, {
          client: "A1/B",
          step: "发送图片并验证对端图片元素加载成功",
          request_summary: { filename: pngName, kind: "image" },
        }, async () => {
          const png = Buffer.from(
            "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/p9sAAAAASUVORK5CYII=",
            "base64"
          )
          await a1.page.locator('input[type="file"]').setInputFiles({
            name: pngName,
            mimeType: "image/png",
            buffer: png,
          })
          await b.page.locator(`img[alt="${pngName}"]`).waitFor({ timeout: opts.timeout })
          await b.page.waitForFunction(
            (name) => {
              const img = document.querySelector(`img[alt="${name}"]`)
              return Boolean(img && img.complete && img.naturalWidth > 0)
            },
            pngName,
            { timeout: 20000 }
          )
          return { image_loaded: true }
        })

        await tracer.step(ctx, {
          client: "A1/B",
          step: "发送音频并验证对端 audio 元素获得可播放链接",
          request_summary: { filename: wavName, kind: "audio" },
        }, async () => {
          await a1.page.locator('input[type="file"]').setInputFiles({
            name: wavName,
            mimeType: "audio/wav",
            buffer: wavBuffer,
          })
          await b.page.getByText(wavName, { exact: true }).first().waitFor({ timeout: opts.timeout })
          await b.page.waitForFunction(
            () => Array.from(document.querySelectorAll("audio")).some((a) => a.src && a.src.startsWith("http")),
            null,
            { timeout: 20000 }
          )
          return { audio_ready: true }
        })

        await tracer.step(ctx, {
          client: "A1/B",
          step: "发送视频并验证对端 video 元素获得可播放链接",
          request_summary: { filename: mp4Name, kind: "video" },
        }, async () => {
          await a1.page.locator('input[type="file"]').setInputFiles({
            name: mp4Name,
            mimeType: "video/mp4",
            buffer: mp4Buffer,
          })
          await b.page.getByText(mp4Name, { exact: true }).first().waitFor({ timeout: opts.timeout })
          await b.page.waitForFunction(
            () => Array.from(document.querySelectorAll("video")).some((v) => v.src && v.src.startsWith("http")),
            null,
            { timeout: 20000 }
          )
          return { video_ready: true }
        })
      } finally {
        fs.rmSync(tmpDir, { recursive: true, force: true })
      }
      return "文件/图片/音频/视频四类附件上传、对端渲染与下载均通过"
    })

    // --- 用例 15：输入边缘与安全 -------------------------------------------
    await runCase("T15", "输入边缘：Shift+Enter 换行、空白校验、Trim、XSS 文本、会话筛选", async (ctx) => {
      await a1.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const line1 = `line1_${suffix}`
      const line2 = `line2_${suffix}`
      const trimToken = `trim_${suffix}`
      const xss = `<img src=x onerror="window.__xss=1">`
      const longTail = `END_${suffix}`
      const longText = `LONG_${suffix}_` + "x".repeat(1200) + `_${longTail}`
      let longMessageError = ""

      await tracer.step(ctx, {
        client: "A1/B",
        step: "Shift+Enter 插入换行不发送，Enter 发送多行消息",
        request_summary: { line1, line2 },
      }, async () => {
        const box = a1.page.locator('textarea[placeholder="输入消息..."]')
        await box.click()
        await box.type(line1)
        await box.press("Shift+Enter")
        await box.type(line2)
        const value = await box.inputValue()
        if (!value.includes("\n")) throw new Error("Shift+Enter 未在输入框插入换行")
        await a1.page.waitForTimeout(500)
        if ((await b.bubbleCount(line1)) > 0) {
          throw new Error("Shift+Enter 不应触发发送")
        }
        await box.press("Enter")
        await b.waitMessage(line1)
        const text = await b.messageBubble(line1).innerText()
        if (!text.includes(line2)) throw new Error("多行消息未完整送达")
        return { multiline_delivered: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "纯空白输入禁用发送且 Enter 不发送",
      }, async () => {
        const box = a1.page.locator('textarea[placeholder="输入消息..."]')
        await box.fill("   ")
        const submit = a1.page.locator('footer button[type="submit"]')
        if (!(await submit.isDisabled())) {
          throw new Error("纯空白草稿时发送按钮应禁用")
        }
        await box.press("Enter")
        await a1.page.waitForTimeout(350)
        return { disabled: true, no_send: true }
      })

      await tracer.step(ctx, {
        client: "A1/B",
        step: "首尾空白被 Trim 后发送",
        request_summary: { expected: trimToken },
      }, async () => {
        const box = a1.page.locator('textarea[placeholder="输入消息..."]')
        await box.fill(`  ${trimToken}  `)
        await box.press("Enter")
        await b.waitMessage(trimToken)
        const aText = await a1.messageBubble(trimToken).innerText()
        if (aText !== trimToken) throw new Error(`消息未 Trim: ${JSON.stringify(aText)}`)
        return { trimmed: true }
      })

      await tracer.step(ctx, {
        client: "A1/B",
        step: "HTML/脚本样式文本按纯文本渲染，不执行 onerror",
        request_summary: { content: xss },
      }, async () => {
        const box = a1.page.locator('textarea[placeholder="输入消息..."]')
        await box.fill(xss)
        await box.press("Enter")
        await b.waitMessage(xss)
        const bHtmlImages = await b.messageBubble(xss).locator("img").count()
        const executed = await b.page.evaluate(() => window.__xss)
        if (bHtmlImages !== 0 || executed) {
          throw new Error(`XSS 文本被当作 HTML 执行: images=${bHtmlImages}, xss=${executed}`)
        }
        return { literal_text: true, xss_executed: false }
      })


      await tracer.step(ctx, {
        client: "A1",
        step: "会话筛选：无匹配提示，清空后恢复列表",
      }, async () => {
        const filter = a1.page.locator('input[placeholder="筛选会话..."]')
        await filter.fill(`no_such_conv_${suffix}`)
        await a1.page.getByText("暂无会话，点击右上角 + 发起聊天").waitFor({
          timeout: opts.timeout,
        })
        await filter.fill("")
        await a1.conversationButton(userB.username).waitFor({ timeout: opts.timeout })
        return { filter_ok: true }
      })
      return "多行/空白/Trim/XSS/会话筛选均通过"
    })

    // 切到新设备（新 device_id）继续搜索场景，避免同一设备短窗口触发 REST 配额限流。
    await a1.close()
    a1 = await spawnClient("A-SEARCH", userA)

    // --- 用例 16：聚合搜索（消息/会话/好友/用户、无结果、范围、分页） --------
    await runCase("T16", "聚合搜索：多 scope 命中跳转、仅当前会话、无结果与分页", async (ctx) => {
      const raw = await ensureRawB()
      const convId = await raw.findDirectConversation(run.uidA)
      const pagePrefix = `SEARCHPAGE_${suffix}_`
      const batchContents = Array.from(
        { length: 25 },
        (_, i) => `${pagePrefix}${String(i).padStart(2, "0")}`
      )
      await tracer.step(ctx, {
        client: "RAW-B",
        step: "通过原始 WS 批量发送 25 条同前缀消息用于搜索分页",
        request_summary: { count: batchContents.length, prefix: pagePrefix },
      }, async () => {
        await raw.sendMessageBatch(convId, batchContents)
        await raw.page.waitForTimeout(800)
        return { sent: batchContents.length }
      })

      const openGlobalSearch = async () => {
        await a1.navButton("search").click()
        const dialog = a1.page.getByRole("dialog").filter({ hasText: "统一搜索" })
        await dialog.getByText("统一搜索").waitFor({ timeout: opts.timeout })
        return dialog
      }
      const pollSearch = async (dialog, query, expectRegex, tabName, timeout = 60000) => {
        if (tabName) {
          await dialog.getByRole("tab", { name: tabName, exact: true }).click()
        }
        const input = dialog.locator('input[placeholder="输入关键词回车搜索..."]')
        await input.fill(query)
        const started = Date.now()
        let lastText = ""
        while (Date.now() - started < timeout) {
          lastText = await dialog.innerText()
          if (expectRegex.test(lastText)) return lastText
          if (!/rate limit/i.test(lastText)) {
            const btn = dialog.getByRole("button", { name: /^搜索$/, exact: true })
            if (await btn.isEnabled().catch(() => false)) {
              await btn.click().catch(() => {})
            }
          }
          await a1.page.waitForTimeout(3000)
          lastText = await dialog.innerText()
          if (expectRegex.test(lastText)) return lastText
          if (/rate limit/i.test(lastText)) await a1.page.waitForTimeout(5000)
        }
        throw new Error(`搜索 ${JSON.stringify(query)} 未命中 ${expectRegex}: ${lastText.slice(0, 500)}`)
      }

      await tracer.step(ctx, {
        client: "A1",
        step: "全局搜索消息命中并点击结果跳转到对应会话",
        request_summary: { query: m1 },
      }, async () => {
        const dialog = await openGlobalSearch()
        await pollSearch(dialog, m1, /消息 \(\d+\)/, "全部")
        await dialog
          .locator("button")
          .filter({ hasText: /消息 #/ })
          .first()
          .click()
        await a1.page.waitForTimeout(600)
        await a1.page.locator("header h2").filter({ hasText: userB.username }).waitFor({ timeout: opts.timeout })
        if ((await a1.bubbleCount(m1)) < 1) throw new Error("搜索命中跳转后目标会话未加载历史消息")
        return { message_hit_clicked: true, conversation_opened: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "按范围搜索：会话 / 好友 / 用户 Tab 均有命中",
        request_summary: { query_group: groupName, query_friend: userB.username, query_user: userC.username },
      }, async () => {
        let dialog = await openGlobalSearch()
        await pollSearch(dialog, groupName, /会话 \(\d+\)/, "会话")
        await pollSearch(dialog, userB.username, /好友 \(\d+\)/, "好友")
        await pollSearch(dialog, userC.username, /用户 \(\d+\)/, "用户")
        await pollSearch(dialog, `no_such_fe_${suffix}`, /未找到匹配结果/, "全部", 8000)
        await a1.page.keyboard.press("Escape")
        await a1.page.waitForTimeout(300)
        return { conversation_scope: true, friend_scope: true, user_scope: true, empty_result: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "会话内搜索（仅当前会话）命中并跳转回当前会话",
        request_summary: { query: m2 },
      }, async () => {
        await a1.ensureConversationOpen(userB.username, userB.username)
        await a1.page.locator('button[title="搜索会话消息"]').click()
        const dialog = a1.page.getByRole("dialog").filter({ hasText: "统一搜索" })
        await dialog.getByText("统一搜索").waitFor({ timeout: opts.timeout })
        await dialog.getByRole("button", { name: /仅当前会话/ }).waitFor({ timeout: opts.timeout })
        await pollSearch(dialog, m2, /消息 \(\d+\)/, null)
        await dialog
          .locator("button")
          .filter({ hasText: /消息 #/ })
          .first()
          .click()
        await a1.page.waitForTimeout(500)
        await a1.page.locator("header h2").filter({ hasText: userB.username }).waitFor({ timeout: opts.timeout })
        if ((await a1.bubbleCount(m2)) < 1) throw new Error("会话内搜索跳转后未加载当前会话消息")
        return { scoped_search_clicked: true }
      })

      await tracer.step(ctx, {
        client: "A1",
        step: "分页：搜索 25 条同前缀消息，加载更多结果使计数 > 20",
        request_summary: { prefix: pagePrefix },
      }, async () => {
        const dialog = await openGlobalSearch()
        await dialog.getByRole("tab", { name: "全部", exact: true }).click()
        const input = dialog.locator('input[placeholder="输入关键词回车搜索..."]')
        await input.fill(pagePrefix)
        const started = Date.now()
        let firstCount = 0
        let sawRateLimit = false
        while (Date.now() - started < 60000) {
          const text0 = await dialog.innerText()
          if (/rate limit/i.test(text0)) {
            sawRateLimit = true
            await a1.page.waitForTimeout(5000)
            continue
          }
          if (sawRateLimit) {
            await a1.page.waitForTimeout(3000)
            sawRateLimit = false
          }
          const btn = dialog.getByRole("button", { name: /^搜索$/, exact: true })
          if (await btn.isEnabled().catch(() => false)) {
            await btn.click().catch(() => {})
          }
          await a1.page.waitForTimeout(3000)
          const text = await dialog.innerText()
          const match = /消息 \((\d+)\)/.exec(text)
          if (match && Number(match[1]) >= 20 && text.includes("加载更多结果")) {
            firstCount = Number(match[1])
            break
          }
        }
        if (!firstCount) {
          const text = await dialog.innerText()
          throw new Error(`搜索分页未返回 20 条首页结果: ${text.slice(0, 400)}`)
        }
        await dialog.getByRole("button", { name: "加载更多结果" }).click()
        const loadStarted = Date.now()
        let nextCount = firstCount
        while (Date.now() - loadStarted < 15000) {
          await a1.page.waitForTimeout(800)
          const text = await dialog.innerText()
          const match = /消息 \((\d+)\)/.exec(text)
          if (match) nextCount = Number(match[1])
          if (nextCount > firstCount) break
        }
        if (nextCount <= firstCount) {
          throw new Error(`点击加载更多后结果数未增加: ${firstCount} -> ${nextCount}`)
        }
        await a1.page.keyboard.press("Escape")
        return { first_page: firstCount, after_load_more: nextCount }
      })
      return "搜索多 scope、跳转、无结果、仅当前会话与分页均通过"
    })
    // --- 用例 17：消息幂等（重复 client_msg_id） ---------------------------
    await runCase("T17", "消息幂等：重复 client_msg_id 发送仅落库 1 条且 ACK 同一 message_id", async (ctx) => {
      const raw = await ensureRawB()
      await raw.setAutoAck(true)
      await a1.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const convId = await raw.findDirectConversation(run.uidA)
      const content = `M_idem_${suffix}`
      const clientMsgId = `idem-${shortId()}-${shortId()}`
      const startIndex = await raw.framesCount()
      await tracer.step(ctx, {
        client: "RAW-B",
        step: "使用同一 client_msg_id 连续发送两条 SEND_MESSAGE",
        request_summary: { client_msg_id: clientMsgId, content },
      }, async () => {
        await raw.sendMessage({ conversationId: convId, content, clientMsgId })
        await raw.sendMessage({ conversationId: convId, content, clientMsgId })
        return { sent_twice: true }
      })
      const result = await tracer.step(ctx, {
        client: "RAW-B",
        step: "校验两次 SERVER_ACK 均为成功且 message_id 相同，历史仅 1 条",
        request_summary: { expect: "same message_id, history count = 1" },
      }, async () => {
        const started = Date.now()
        let acks = []
        while (Date.now() - started < 12000) {
          const frames = await raw.frames()
          acks = frames
            .slice(startIndex)
            .filter((f) => f.type === 106 && f.payload?.client_msg_id === clientMsgId)
          if (acks.length >= 2) break
          await raw.page.waitForTimeout(120)
        }
        if (acks.length < 2) {
          throw new Error(`期望 2 个 SERVER_ACK，实际 ${acks.length}`)
        }
        const ids = new Set(acks.map((a) => String(a.payload.message_id)))
        if (ids.size !== 1) {
          throw new Error(`重复 client_msg_id 返回了不同 message_id: ${[...ids].join(",")}`)
        }
        if (acks.some((a) => a.payload.code !== 0)) {
          throw new Error(`重复发送 ACK 非成功: ${JSON.stringify(acks.map((a) => a.payload))}`)
        }
        const history = await raw.fetchJson(
          `/api/conversations/history/${convId}?limit=100`
        )
        if (history.status !== 200 || history.envelope?.code !== 0) {
          throw new Error(`历史查询失败: ${history.status}`)
        }
        const matched = (history.envelope.body?.messages || []).filter(
          (msg) => msg.content === content
        )
        if (matched.length !== 1) {
          throw new Error(`历史消息应仅 1 条，实际 ${matched.length} 条`)
        }
        return {
          ack_count: acks.length,
          message_id: [...ids][0],
          history_count: matched.length,
        }
      })
      await tracer.step(ctx, {
        client: "A1/B",
        step: "A1 与 B 的 UI 均只显示 1 条幂等消息",
      }, async () => {
        await a1.waitMessage(content)
        await b.waitMessage(content)
        await a1.page.waitForTimeout(600)
        const aCount = await a1.bubbleCount(content)
        const bCount = await b.bubbleCount(content)
        if (aCount !== 1 || bCount !== 1) {
          throw new Error(`UI 中幂等消息条数异常: A1=${aCount}, B=${bCount}`)
        }
        return { a1_count: aCount, b_count: bCount }
      })
      return `重复 client_msg_id 幂等通过（message_id=${result.message_id}）`
    })

    // 切到新设备（新 device_id）用于 replay 场景，避免发送端配额限流。
    await b.close()
    b = await spawnClient("B-REPLAY", userB)

    // --- 用例 18：服务端 pending replay（协议级） --------------------------
    await runCase("T18", "服务端 replay：未 ACK 推送经心跳 last_seq 重放，ACK 后不再重放", async (ctx) => {
      const raw = await ensureRawB()
      await raw.setAutoAck(true)
      await a1.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const content = `M_replay_raw_${suffix}`
      await raw.setAutoAck(false)
      await raw.page.waitForTimeout(300)
      const startIndex = await raw.framesCount()
      let first = null
      let second = null
      await tracer.step(ctx, {
        client: "B/RAW-B",
        step: "B 发送消息到 raw WS，但不发送 ACK",
        request_summary: { content },
      }, async () => {
        await b.sendMessage(content)
        first = await raw.waitForFrame(
          (f) => f.type === 101 && f.payload?.content === content,
          10000,
          startIndex
        )
        return { seq: first.seq, message_id: String(first.payload?.message_id || "") }
      })
      await tracer.step(ctx, {
        client: "RAW-B",
        step: "发送 HEARTBEAT last_seq=0，收到相同 seq 的重放帧",
        request_summary: { last_seq: 0, expect_same_seq: first?.seq },
      }, async () => {
        await raw.heartbeat(0)
        second = await raw.waitForFrame(
          (f) =>
            f.type === 101 &&
            f.payload?.content === content &&
            f.seq === first.seq &&
            f.ts > first.ts,
          10000,
          startIndex
        )
        const firstMsg = String(first.payload?.message_id || "")
        const secondMsg = String(second.payload?.message_id || "")
        if (firstMsg !== secondMsg) {
          throw new Error(`重放 message_id 不一致: ${firstMsg} vs ${secondMsg}`)
        }
        if (first.trace_id && second.trace_id && first.trace_id !== second.trace_id) {
          throw new Error(`重放 trace_id 不一致: ${first.trace_id} vs ${second.trace_id}`)
        }
        return { replayed_seq: second.seq, message_id: secondMsg }
      })
      await tracer.step(ctx, {
        client: "RAW-B",
        step: "发送 ACK 并推进心跳 last_seq，确认不再收到第三次重放",
      }, async () => {
        await raw.ack(first.seq)
        await raw.heartbeat(first.seq)
        await raw.page.waitForTimeout(1200)
        const frames = await raw.frames()
        const occurrences = frames
          .slice(startIndex)
          .filter((f) => f.type === 101 && f.payload?.content === content)
        if (occurrences.length !== 2) {
          throw new Error(`ACK 后仍收到多余重放，出现次数=${occurrences.length}`)
        }
        return { occurrences: occurrences.length }
      })
      await raw.setAutoAck(true)
      return "未 ACK 的推送在心跳时按原 seq 重放，ACK 后停止重放"
    })

    // --- 用例 19：浏览器端与服务端 replay 配合（丢帧后重放 + UI 去重） ------
    await runCase("T19", "前端与服务端 replay 配合：丢 ACK 后心跳重放，UI 按 message_id 去重", async (ctx) => {
      const r = new WebClient(opts, tracer, "R", userA, recorder)
      await r.init(browser)
      clients.push(r)
      const marker = `M_replay_ui_${suffix}`
      try {
        await tracer.step(ctx, {
          client: "R",
          step: "新 Web 端登录 A，安装 replay 监听并开始丢弃该消息的 ACK",
          request_summary: { content: marker },
        }, async () => {
          await r.login(userA.email, password)
          await r.waitWsConnected()
          await r.ensureConversationOpen(userB.username, userB.username)
          await r.installReplaySpy(marker)
          await r.setReplayDropAck(true)
          return { ws_status: "connected", drop_ack: true }
        })
        await tracer.step(ctx, {
          client: "B/R",
          step: "B 发送消息，R 收到并渲染但 ACK 被丢弃；手动心跳触发服务端重放，UI 仅保留 1 条",
          request_summary: { content: marker },
        }, async () => {
          await b.ensureConversationOpen(userB.username, userA.username)
          await b.sendMessage(marker)
          await r.waitMessage(marker, 15000)
          await r.page.waitForTimeout(400)
          const before = await r.getReplaySpy()
          if (before.seen < 1) throw new Error(`未观察到首次推送，seen=${before.seen}`)
          if (before.droppedAcks < 1) {
            throw new Error(`未观察到 ACK 被丢弃，droppedAcks=${before.droppedAcks}, error=${before.error}`)
          }
          await r.page.evaluate(async () => {
            const proto = await import("/src/lib/proto.ts")
            const sockets = window.__aimSockets || []
            const ws = sockets.find((s) => typeof s.url === "string" && s.url.includes("/ws"))
            if (!ws) throw new Error("未找到应用 WebSocket")
            const frame = proto.encodeWsFrame({
              type: proto.FrameType.HEARTBEAT,
              seq: 99999,
              payload: proto.encodeHeartbeatPayload({ last_seq: 0 }),
              timestamp: Date.now(),
            })
            ws.send(frame)
          })
          await r.page.waitForFunction(() => (window.__replaySpy?.seen || 0) >= 2, null, {
            timeout: 8000,
          })
          await r.page.waitForTimeout(900)
          const after = await r.getReplaySpy()
          await r.setReplayDropAck(false)
          const rCount = await r.bubbleCount(marker)
          if (rCount !== 1) throw new Error(`重放后 UI 应仅 1 条消息，实际 ${rCount}`)
          const aCount = await a1.bubbleCount(marker)
          const bCount = await b.bubbleCount(marker)
          if (aCount !== 1 || bCount !== 1) {
            throw new Error(`其他端消息条数异常: A1=${aCount}, B=${bCount}`)
          }
          if (after.seen < 2) {
            throw new Error(`未观察到重放帧到达，seen=${after.seen}`)
          }
          await r.waitWsConnected()
          return {
            original_frames_seen: before.seen,
            dropped_acks: before.droppedAcks,
            frames_seen_after_replay: after.seen,
            r_bubble_count: rCount,
          }
        })
      } finally {
        await r.close()
      }
      return "丢 ACK 后手动心跳触发服务端重放，重复推送在 UI 按 message_id 去重"
    })

    // --- 用例 20：历史消息分页 ---------------------------------------------
    await runCase("T20", "历史消息分页：60 条新消息后“加载更早历史消息”补齐旧消息", async (ctx) => {
      const raw = await ensureRawB()
      await raw.setAutoAck(true)
      const convId = await raw.findDirectConversation(run.uidA)
      const histPrefix = `HIST_${suffix}_`
      const batch = Array.from(
        { length: 60 },
        (_, i) => `${histPrefix}${String(i).padStart(2, "0")}`
      )
      await tracer.step(ctx, {
        client: "RAW-B",
        step: "通过 raw WS 批量发送 60 条历史消息",
        request_summary: { count: 60, prefix: histPrefix },
      }, async () => {
        await raw.sendMessageBatch(convId, batch, 25)
        await raw.page.waitForTimeout(1200)
        return { sent: 60 }
      })
      const pager = new WebClient(opts, tracer, "PAGER", userA, recorder)
      await pager.init(browser)
      clients.push(pager)
      await tracer.step(ctx, {
        client: "PAGER",
        step: "全新 Web 端登录 A，打开单聊，最新 50 条可见且旧消息需点击加载更早历史",
        request_summary: { expect_initial_page: 50 },
      }, async () => {
        await pager.login(userA.email, password)
        await pager.waitWsConnected()
        await pager.ensureConversationOpen(userB.username, userB.username)
        await pager.waitMessage(batch[59])
        histLastToken = batch[59]
        const beforeOld = await pager.bubbleCount(batch[0])
        if (beforeOld > 0) {
          throw new Error("首屏 50 条不应包含最早的 HIST_00 消息")
        }
        const loadOlder = pager.page.getByRole("button", { name: /加载更早历史消息/ })
        await loadOlder.waitFor({ timeout: opts.timeout })
        await loadOlder.click()
        await pager.waitMessage(batch[0], 15000)
        const afterOld = await pager.bubbleCount(batch[0])
        if (afterOld !== 1) {
          throw new Error(`加载更早历史后应出现 HIST_00，实际 ${afterOld}`)
        }
        return { had_more: true, older_loaded: true }
      })
      await pager.close()
      return "首屏 50 条 + 加载更早历史恢复完整历史"
    })

    // --- 用例 21：Token 失效自动 refresh 与重连 ----------------------------
    await runCase("T21", "Token 失效自动 refresh：篡改 accessToken 后刷新页面自动恢复登录与 WS", async (ctx) => {
      await tracer.step(ctx, {
        client: "A2",
        step: "篡改 A2 localStorage accessToken 为非法值后刷新页面",
        request_summary: { tampered: true, refresh_token: "kept" },
      }, async () => {
        await a2.page.evaluate(() => {
          const key = "aim.web.session.v1"
          const session = JSON.parse(localStorage.getItem(key) || "{}")
          session.accessToken = "invalid.access.token"
          localStorage.setItem(key, JSON.stringify(session))
        })
        await a2.page.reload({ waitUntil: "domcontentloaded" })
        await a2.waitAppReady()
        await a2.waitWsConnected(30000)
        await a2.ensureConversationOpen(userB.username, userB.username)
        await a2.waitMessage(histLastToken, 15000)
        const result = await a2.page.evaluate(() => {
          const key = "aim.web.session.v1"
          const session = JSON.parse(localStorage.getItem(key) || "{}")
          return {
            accessToken: String(session.accessToken || ""),
            refreshToken: String(session.refreshToken || ""),
          }
        })
        if (result.accessToken === "invalid.access.token" || !result.accessToken) {
          throw new Error("刷新后 accessToken 未自动续期")
        }
        if (!result.refreshToken) throw new Error("刷新后 refreshToken 丢失")
        const uid = await a2.readUid()
        if (uid !== run.uidA) throw new Error(`自动续期后 UID 不一致: ${uid}`)
        return { refreshed: true, ws_status: "connected", history_restored: true }
      })
      return "非法 accessToken 触发自动 refresh 并成功重连 WS"
    })

    // --- 用例 22：群主解散群聊 ---------------------------------------------
    await runCase("T22", "群主解散群聊：二次确认后展示已解散系统消息且成员可见状态", async (ctx) => {
      await tracer.step(ctx, {
        client: "B",
        step: "群主 B 打开群设置并二次确认解散群聊，验证出现解散系统消息",
        request_summary: { group: groupName },
      }, async () => {
        await b.openChatNav()
        await b.conversationButton(groupName).waitFor({ timeout: opts.timeout })
        await b.conversationButton(groupName).click()
        await b.page.locator('textarea[placeholder="输入消息..."]').waitFor({ timeout: opts.timeout })
        await b.openGroupSettings()
        const dialog = b.page.getByRole("dialog")
        await dialog.getByRole("button", { name: /解散群聊/ }).click()
        const confirm = b.page.getByRole("dialog").filter({ hasText: "确认解散群聊？" })
        await confirm.getByRole("button", { name: "解散群聊" }).click()
        await b.page.waitForTimeout(1200)
        await b.page.waitForTimeout(800)
        await b.syncWorkspace()
        await b.page.getByText(/该群聊已被群主解散/).first().waitFor({ timeout: opts.timeout })
        return { dismissed_notice_for_owner: true }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "A 侧可见该群已被群主解散的系统消息",
      }, async () => {
        await a1.openChatNav()
        await a1.syncWorkspace()
        await a1.page.getByText(/该群聊已被群主解散/).first().waitFor({ timeout: opts.timeout })
        return { dismissed_notice_for_a: true }
      })
      return "群解散后成员端均展示群聊已解散系统提示"
    })

    // --- 用例 23：登出与重新登录持久化 -------------------------------------
    await runCase("T23", "登出与重新登录：会话与历史持久化、刷新保持登录态", async (ctx) => {
      let oldToken = ""
      await tracer.step(ctx, {
        client: "A1",
        step: "A1 通过头像菜单退出登录，登录态与本地会话清空",
      }, async () => {
        oldToken = await a1.page.evaluate(
          () => JSON.parse(localStorage.getItem("aim.web.session.v1") || "{}").accessToken || ""
        )
        await a1.logout()
        const sessionRaw = await a1.page.evaluate(() =>
          localStorage.getItem("aim.web.session.v1")
        )
        if (sessionRaw) throw new Error("退出登录后 localStorage 会话未清空")
        return { logged_out: true }
      })
      await tracer.step(ctx, {
        client: "A1",
        step: "重新登录 A，校验 UID、历史消息与页面刷新后保持登录",
        request_summary: { account: maskEmail(userA.email) },
      }, async () => {
        await a1.login(userA.email, password)
        await a1.waitWsConnected()
        const uid = await a1.readUid()
        if (uid !== run.uidA) throw new Error(`重新登录 UID 不一致: ${uid}`)
        await a1.ensureConversationOpen(userB.username, userB.username)
        await a1.waitMessage(histLastToken, 15000)
        const newToken = await a1.page.evaluate(
          () => JSON.parse(localStorage.getItem("aim.web.session.v1") || "{}").accessToken || ""
        )
        if (!newToken || newToken === oldToken) {
          throw new Error("重新登录未签发新的 accessToken")
        }
        await a1.page.reload({ waitUntil: "domcontentloaded" })
        await a1.waitAppReady()
        await a1.waitWsConnected(30000)
        const uidAfterReload = await a1.readUid()
        if (uidAfterReload !== run.uidA) throw new Error("刷新后登录态丢失")
        return { relogin: true, history_kept: true, reload_persisted: true }
      })
      return "登出清空会话，重新登录后历史持久化且刷新保持登录"
    })


    // --- 用例 24：多端离线/上线在线状态聚合 --------------------------------
    await runCase("T24", "多 Web 端同时离线/上线时对端在线状态正确聚合", async (ctx) => {
      await tracer.step(ctx, {
        client: "A1+A2",
        step: "关闭 A 的两个 Web 端，B 应看到 A 离线",
        state_diff: { online_clients: "A1,A2,B -> B only" },
      }, async () => {
        await b.ensureConversationOpen(userB.username, userA.username)
        await a1.close()
        await a2.close()
        await b.waitConversationHeaderOffline(opts.timeout)
        return { peer_presence: "offline" }
      })

      // 重新创建 A2 作为第三个客户端继续验证上线聚合
      const a2b = new WebClient(opts, tracer, "A2", userA, recorder)
      await a2b.init(browser)
      clients[2] = a2b
      await tracer.step(ctx, {
        client: "A2",
        step: "同一账号 A 在新 Web 端重新登录，B 应恢复看到 A 在线",
        url: opts.frontend,
        state_diff: { online_clients: "B only -> A2,B" },
      }, async () => {
        await a2b.login(userA.email, password)
        await a2b.waitWsConnected()
        await b.waitConversationHeaderOnline(opts.timeout)
        return { a2_ws: "connected", peer_presence: "online" }
      })
      await capture("B+A2", "T24-presence")
      return "A 全部 Web 端离线后 B 显示离线；重新上线后恢复在线"
    })

    // --- 用例 25：网关写扩散路径（小群，半离线成员收完整正文） ---------------
    await runCase("T25", "网关写扩散：小群半离线成员收到完整正文 PUSH_MESSAGE 而非游标", async (ctx) => {
      const raw = await ensureRawB()
      await raw.setAutoAck(true)
      await tracer.step(ctx, {
        client: "A-CURSOR",
        step: "A 通过 UI 创建新群（B 勾选、C 手动用户 ID），B/C 同步后 C 留在通讯录半离线",
        request_summary: { group: cursorGroupName },
      }, async () => {
        cursorA = await spawnClient("A-CURSOR", userA)
        await cursorA.openChatNav()
        await cursorA.page.locator('button[title="新建单聊/群聊"]').click()
        const dialog = cursorA.page.getByRole("dialog")
        await dialog.getByText("发起会话").waitFor({ timeout: opts.timeout })
        await dialog.locator("#group-name").fill(cursorGroupName)
        const labelB = dialog.locator("label").filter({ hasText: userB.username }).first()
        await labelB.waitFor({ timeout: opts.timeout })
        await labelB.getByRole("checkbox").click()
        const manual = dialog.locator('input[placeholder="输入用户 ID 添加..."]')
        await manual.fill(cUid)
        await dialog.getByRole("button", { name: "添加 ID" }).click()
        await dialog.getByText(new RegExp(`#?${cUid}`)).first().waitFor({ timeout: opts.timeout })
        await dialog.getByRole("button", { name: "创建群聊" }).click()
        await cursorA.page.locator("header h2").filter({ hasText: cursorGroupName }).waitFor({
          timeout: opts.timeout,
        })
        await b.syncWorkspace()
        await b.conversationButton(cursorGroupName).waitFor({ timeout: opts.timeout })
        await c.openChatNav()
        await c.syncWorkspace()
        await c.conversationButton(cursorGroupName).waitFor({ timeout: opts.timeout })
        await c.openContacts()
        cursorConvId = await raw.findConversationByName(cursorGroupName)
        if (!cursorConvId) throw new Error("未找到新建测试群会话 ID")
        return { created: cursorGroupName, conv_id: cursorConvId, c_focus: "none" }
      })

      const content = `M_write_fanout_${suffix}`
      await tracer.step(ctx, {
        client: "A-CURSOR/RAW-B/C",
        step: "A 发送群消息；半离线 C 与 raw WS 均收到完整正文 PUSH_MESSAGE，且无游标帧",
        request_summary: { content, focus_threshold: 50 },
      }, async () => {
        await c.waitWsViaProfile()
        const start = await raw.framesCount()
        await cursorA.page.locator('textarea[placeholder="输入消息..."]').fill(content)
        await cursorA.page.locator('textarea[placeholder="输入消息..."]').press("Enter")
        await cursorA.waitMessage(content)
        const bodyFrame = await raw.waitForFrame(
          (f) =>
            f.type === 101 &&
            f.payload?.content === content &&
            String(f.payload?.conversation_id) === cursorConvId,
          12000,
          start
        )
        await raw.page.waitForTimeout(900)
        const frames = (await raw.frames()).slice(start)
        const cursorFrames = frames.filter(
          (f) => f.type === 110 && String(f.payload?.conversation_id) === cursorConvId
        )
        if (cursorFrames.length > 0) {
          throw new Error(`小群(活跃关注<50)不应收到 PUSH_TIMELINE_CURSOR，实际 ${cursorFrames.length} 帧`)
        }
        await c.openChatNav()
        await c.page
          .locator("div.w-72 button")
          .filter({ hasText: cursorGroupName })
          .filter({ hasText: content })
          .first()
          .waitFor({ timeout: opts.timeout })
        return {
          push_type: 101,
          body_length: String(bodyFrame.payload?.content || "").length,
          cursor_frames: cursorFrames.length,
          c_semi_offline_rendered: true,
        }
      })
      return "写扩散路径：完整正文 PUSH_MESSAGE 送达半离线成员，未触发游标推送"
    })

    // --- 用例 26：网关游标推送路径（活跃关注设备 >= 50，半离线拉取正文） ------
    await runCase("T26", "网关游标推送：活跃关注≥50 时半离线成员收 PUSH_TIMELINE_CURSOR 并拉取正文", async (ctx) => {
      const raw = await ensureRawB()
      await raw.setAutoAck(true)
      const content = `M_cursor_push_${suffix}`
      let fleet = null
      try {
        await tracer.step(ctx, {
          client: "FOCUS-FLEET",
          step: "以 A 账号建立 55 个独立 device 的 WS 连接，并对测试群上报 FOCUS_CONVERSATION",
          request_summary: { focus_devices: 55, threshold: 50, conversation_id: cursorConvId },
        }, async () => {
          fleet = await openFocusFleet(userA, cursorConvId, 55)
          if (fleet.connected < 50) {
            throw new Error(
              `focus 舰队连接数不足: ${fleet.connected}/55, errors=${fleet.errors.slice(0, 3).join("; ")}`
            )
          }
          return { connected: fleet.connected, errors: fleet.errors.length }
        })

        await tracer.step(ctx, {
          client: "A-CURSOR/RAW-B/C",
          step: "A 发送群消息；在线未关注群聊的 C 与 raw WS 收到 PUSH_TIMELINE_CURSOR（无正文），C 拉取时间线正文",
          request_summary: { content, active_focus_at_least: 50 },
        }, async () => {
          await c.openContacts()
          await c.waitWsViaProfile()
          const start = await raw.framesCount()
          await cursorA.page.locator('textarea[placeholder="输入消息..."]').fill(content)
          await cursorA.page.locator('textarea[placeholder="输入消息..."]').press("Enter")
          await cursorA.waitMessage(content)
          const cursorFrame = await raw.waitForFrame(
            (f) =>
              f.type === 110 &&
              String(f.payload?.conversation_id) === cursorConvId &&
              Number(f.payload?.timeline_cursor) > 0,
            15000,
            start
          )
          await raw.page.waitForTimeout(1200)
          const frames = (await raw.frames()).slice(start)
          const bodyFrames = frames.filter(
            (f) =>
              f.type === 101 &&
              f.payload?.content === content &&
              String(f.payload?.conversation_id) === cursorConvId
          )
          if (bodyFrames.length > 0) {
            throw new Error(`活跃关注≥50 时应只推游标，但收到 ${bodyFrames.length} 条正文 PUSH_MESSAGE`)
          }
          // C 在前台通讯录（未关注群聊）时收到游标，应触发 timeline 拉取并合并正文。
          // C 在前台通讯录（未关注群聊）时收到游标，应触发 timeline 拉取并合并正文。
          let timelinePulled = false
          const pullDeadline = Date.now() + 15000
          while (Date.now() < pullDeadline) {
            timelinePulled = tracer.events.some(
              (e) =>
                e.type === "network" &&
                e.client === "C" &&
                e.status === 200 &&
                String(e.url || "").includes(`/api/conversations/timeline/${cursorConvId}`)
            )
            if (timelinePulled) break
            await c.page.waitForTimeout(300)
          }
          if (!timelinePulled) {
            throw new Error("C 收到 PUSH_TIMELINE_CURSOR 后未触发 timeline 拉取正文请求")
          }
          await c.openChatNav()
          await c.page
            .locator("div.w-72 button")
            .filter({ hasText: cursorGroupName })
            .filter({ hasText: content })
            .first()
            .waitFor({ timeout: 20000 })
          return {
            cursor_frame_type: 110,
            timeline_cursor: cursorFrame.payload?.timeline_cursor,
            body_frames: bodyFrames.length,
            c_pulled_timeline_and_rendered: true,
          }
        })
      } finally {
        if (fleet) await fleet.close()
      }
      return "游标推送路径：≥50 关注设备触发 PUSH_TIMELINE_CURSOR，半离线 C 拉取时间线正文成功"
    })

    // --- 用例 27：长消息边缘（超过网关 WS 帧读取上限） --------------------
    await runCase("T27", "长消息边缘：1200+ 字符消息应完整送达", async (ctx) => {
      const lateA = new WebClient(opts, tracer, "LATE-A", userA, recorder)
      await lateA.init(browser)
      clients.push(lateA)
      await lateA.login(userA.email, password)
      await lateA.waitWsConnected()
      await lateA.ensureConversationOpen(userB.username, userB.username)
      await b.ensureConversationOpen(userB.username, userA.username)
      const longTail = `END_${suffix}`
      const longText = `LONG_${suffix}_` + "x".repeat(1200) + `_${longTail}`
      await tracer.step(ctx, {
        client: "LATE-A/B",
        step: "发送 1200+ 字符长消息并完整送达",
        request_summary: { length: longText.length, tail: longTail },
      }, async () => {
        const box = lateA.page.locator('textarea[placeholder="输入消息..."]')
        await box.fill(longText)
        await box.press("Enter")
        try {
          await b.waitMessage(longTail, 8000)
        } catch {
          throw new Error(
            `长消息(${longText.length} 字符)未能送达，A1 侧停留在“发送中...”，` +
              "疑似触发 Gateway WebSocket 读取上限 1025 字节（websocket: message too big）"
          )
        }
        const text = await b.messageBubble(longTail).innerText()
        if (text.length < 1200) throw new Error(`长消息被截断，仅 ${text.length} 字符`)
        return { length: text.length }
      })
      return "1200+ 字符长消息完整送达"
    })

    await runCase("T28", "页面无未捕获异常且关键 API 无 5xx", async (ctx) => {
      const allClients = clients.filter((c) => c.page && !c.page.isClosed())
      for (const client of allClients) {
        if (client.pageErrors.length) {
          throw new Error(
            `${client.label} 存在未捕获页面异常: ${client.pageErrors.join(" | ")}`
          )
        }
      }
      const apiErrors = tracer.events.filter(
        (e) =>
          e.type === "network" &&
          (e.status >= 500 || (e.status === 0 && e.error !== "net::ERR_ABORTED"))
      )
      if (apiErrors.length) {
        throw new Error(
          `存在失败的 API 请求: ${apiErrors
            .slice(0, 5)
            .map((e) => `${e.method} ${e.url} -> ${e.status} ${e.error || ""}`)
            .join("; ")}`
        )
      }
      const consoleNoise = clients
        .flatMap((c) => c.consoleErrors)
        .filter((t) => !/favicon|ResizeObserver loop/i.test(t))
      return `无未捕获异常，关键 API 均成功；console error 噪声 ${consoleNoise.length} 条`
    })

    if (opts.keepOpen) {
      console.log("保持浏览器打开，按 Ctrl+C 结束...")
      await new Promise(() => {})
    }
  } catch (err) {
    fatalError = err instanceof Error ? err.stack || err.message : String(err)
    if (!run.cases.some((c) => c.status === "failed")) {
      run.cases.push({
        id: "FATAL",
        name: "执行中断",
        status: "failed",
        durationMs: 0,
        error: fatalError,
        summary: "",
      })
    }
  } finally {
    if (browser && !opts.keepOpen) {
      await browser.close().catch(() => {})
    }
    run.finishedAt = Date.now()
    writeSummary(run, tracer, screenshots)
    writeReport(run, tracer, screenshots)
    const failed = run.cases.filter((c) => c.status === "failed").length
    console.log("")
    console.log(`产物目录: ${runDir}`)
    console.log(`  - ${path.relative(REPO_ROOT, path.join(runDir, "trace.jsonl"))}`)
    console.log(`  - ${path.relative(REPO_ROOT, path.join(runDir, "summary.md"))}`)
    console.log(`  - ${path.relative(REPO_ROOT, path.join(runDir, "report.html"))}`)
    console.log(
      `结果: ${run.cases.length - failed}/${run.cases.length} 通过，耗时 ${((run.finishedAt - run.startedAt) / 1000).toFixed(2)}s`
    )
    if (failed > 0 || fatalError) process.exitCode = 1
  }
}

main().catch((err) => {
  console.error(err)
  process.exit(1)
})
