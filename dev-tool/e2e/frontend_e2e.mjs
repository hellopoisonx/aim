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
  }

  async init(browser) {
    this.context = await browser.newContext({
      viewport: { width: 1360, height: 860 },
      locale: "zh-CN",
      timezoneId: "Asia/Shanghai",
    })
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

  async close() {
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
    B->>B: 消息状态变为“已读”`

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
    `- **测试账号**: A=${maskEmail(run.users.aEmail)}（UID ${run.uidA || "?"}），B=${maskEmail(run.users.bEmail)}（UID ${run.uidB || "?"}）`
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
  run.users = {
    aEmail: userA.email,
    aUsername: userA.username,
    bEmail: userB.email,
    bUsername: userB.username,
  }

  const recorder = { caseId: "", caseName: "" }
  const a1 = new WebClient(opts, tracer, "A1", userA, recorder)
  const b = new WebClient(opts, tracer, "B", userB, recorder)
  const a2 = new WebClient(opts, tracer, "A2", userA, recorder)
  const clients = [a1, b, a2]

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

  async function runCase(id, name, fn, { critical = true } = {}) {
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

    // --- 用例 8：多端离线/上线在线状态聚合 --------------------------------
    await runCase("T08", "多 Web 端同时离线/上线时对端在线状态正确聚合", async (ctx) => {
      await tracer.step(ctx, {
        client: "A1+A2",
        step: "关闭 A 的两个 Web 端，B 应看到 A 离线",
        state_diff: { online_clients: "A1,A2,B -> B only" },
      }, async () => {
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
      await capture("B+A2", "T08-presence")
      return "A 全部 Web 端离线后 B 显示离线；重新上线后恢复在线"
    })

    await runCase("T09", "页面无未捕获异常且关键 API 无 5xx", async (ctx) => {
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
