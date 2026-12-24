const API_BASE = "/api/openapi/v2"
const SESSION_KEY = "aim.openapi.console.session.v1"
const MAIN_SESSION_KEY = "aim.web.session.v1"
const DEVICE_KEY = "aim.openapi.console.device_id.v1"
const GATEWAY_KEY = "aim.openapi.console.gateway.v1"

const SCOPES = [
  "conversation.list",
  "conversation.history",
  "conversation.members",
  "message.send",
  "receipt.read",
  "receipt.write",
  "attachment.download",
  "webhook.manage",
  "webhook.subscribe",
]
const WEBHOOK_EVENTS = ["message.created"]
const TABS = [
  { id: "overview", label: "概览" },
  { id: "credentials", label: "凭证" },
  { id: "installations", label: "安装授权" },
  { id: "policies", label: "ABAC 策略" },
  { id: "webhook", label: "Webhook" },
]

const root = document.getElementById("app")

class ConsoleError extends Error {
  constructor(message, { auth = false } = {}) {
    super(message)
    this.auth = auth
  }
}

function parseJson(raw) {
  try {
    return JSON.parse(raw)
  } catch {
    return null
  }
}

function loadInitialSession() {
  let imported = null
  try {
    const search = new URLSearchParams(location.search)
    const hash = new URLSearchParams(location.hash.replace(/^#/, ""))
    const token = hash.get("token") || search.get("token")
    if (token) {
      const gateway = hash.get("gateway") ?? search.get("gateway")
      if (gateway !== null) localStorage.setItem(GATEWAY_KEY, gateway)
      imported = {
        accessToken: token,
        refreshToken:
          hash.get("refresh_token") || search.get("refresh_token") || "",
        expiresAt: Number(hash.get("expires_at") || search.get("expires_at") || 0),
        email: hash.get("email") || search.get("email") || "",
      }
      history.replaceState(null, "", location.pathname)
    }
  } catch {
    // ignore malformed URL params
  }
  if (imported) {
    localStorage.setItem(SESSION_KEY, JSON.stringify(imported))
    return imported
  }
  const own = parseJson(localStorage.getItem(SESSION_KEY))
  if (own?.accessToken) return own
  const main = parseJson(localStorage.getItem(MAIN_SESSION_KEY))
  if (main?.accessToken) {
    const mapped = {
      accessToken: main.accessToken,
      refreshToken: main.refreshToken || "",
      expiresAt: Number(main.expiresAt || 0),
      email: main.email || "",
    }
    localStorage.setItem(SESSION_KEY, JSON.stringify(mapped))
    return mapped
  }
  return null
}

let session = loadInitialSession()
let refreshing = null

const state = {
  apps: [],
  selectedId: null,
  tab: "overview",
  tabData: null,
  loadingTab: false,
  loadSeq: 0,
  creatingApp: false,
  credFormOpen: false,
  secret: null,
  policyText: "",
  loginMode: "password",
}

function setSession(next) {
  session = next
  localStorage.setItem(SESSION_KEY, JSON.stringify(next))
}

function clearSession() {
  session = null
  localStorage.removeItem(SESSION_KEY)
}

function deviceId() {
  try {
    const existing = localStorage.getItem(DEVICE_KEY)
    if (existing) return existing
    const created = `openapi-console-${crypto.randomUUID()}`
    localStorage.setItem(DEVICE_KEY, created)
    return created
  } catch {
    return `openapi-console-${Math.random().toString(36).slice(2, 12)}`
  }
}

function defaultGatewayBase() {
  if (location.port === "8890") {
    return `${location.protocol}//${location.hostname}:8888`
  }
  return ""
}

function gatewayBase() {
  const stored = localStorage.getItem(GATEWAY_KEY)
  return (stored ?? defaultGatewayBase()).replace(/\/+$/, "")
}

async function gatewayRequest(path, init = {}) {
  const headers = { "Content-Type": "application/json", ...(init.headers || {}) }
  const resp = await fetch(gatewayBase() + path, { ...init, headers })
  const payload = await resp.json().catch(() => null)
  if (!resp.ok || !payload || payload.code !== 0) {
    throw new ConsoleError(payload?.msg || `网关请求失败（${resp.status}）`)
  }
  return payload.body
}

async function refreshSession() {
  if (!session?.refreshToken) return false
  if (refreshing) return refreshing
  refreshing = (async () => {
    try {
      const body = await gatewayRequest("/api/auth/refresh", {
        method: "POST",
        body: JSON.stringify({ refresh_token: session.refreshToken }),
      })
      if (!body?.access_token) return false
      setSession({
        ...session,
        accessToken: body.access_token,
        refreshToken: body.refresh_token || session.refreshToken,
        expiresAt: Number(body.expires_at || 0),
      })
      return true
    } catch {
      return false
    } finally {
      refreshing = null
    }
  })()
  return refreshing
}

function looksLikeAuthFailure(status, payload) {
  return (
    status === 401 ||
    payload?.code === 1004 ||
    payload?.code === 1005 ||
    payload?.code === 40100
  )
}

function sessionLost(message) {
  clearSession()
  state.apps = []
  state.selectedId = null
  state.tab = "overview"
  state.tabData = null
  state.secret = null
  state.creatingApp = false
  state.credFormOpen = false
  render()
  if (message) toast(message, "error")
}

async function apiRequest(path, { method = "GET", body } = {}) {
  if (!session) throw new ConsoleError("未登录", { auth: true })
  const expiresAt = Number(session.expiresAt || 0)
  if (expiresAt > 0 && expiresAt * 1000 - Date.now() < 30_000) {
    await refreshSession()
  }
  const send = async () => {
    if (!session) throw new ConsoleError("未登录", { auth: true })
    const headers = { Authorization: `Bearer ${session.accessToken}` }
    const init = { method, headers }
    if (body !== undefined) {
      headers["Content-Type"] = "application/json"
      init.body = JSON.stringify(body)
    }
    const resp = await fetch(API_BASE + path, init)
    const payload = await resp.json().catch(() => null)
    return { resp, payload }
  }
  let result = await send()
  if (looksLikeAuthFailure(result.resp.status, result.payload) && session?.refreshToken) {
    if (await refreshSession()) {
      result = await send()
    }
  }
  if (looksLikeAuthFailure(result.resp.status, result.payload)) {
    sessionLost(result.payload?.msg || "登录状态已失效，请重新登录")
    throw new ConsoleError("登录状态已失效", { auth: true })
  }
  if (!result.resp.ok || !result.payload || result.payload.code !== 0) {
    throw new ConsoleError(
      result.payload?.msg || `请求失败（${result.resp.status}）`
    )
  }
  return result.payload.body
}

/* ---------- DOM helpers ---------- */

function appendChildren(node, children) {
  for (const child of children.flat(Infinity)) {
    if (child === null || child === undefined || child === false) continue
    node.append(child instanceof Node ? child : document.createTextNode(String(child)))
  }
}

function h(tag, props, ...children) {
  const node = document.createElement(tag)
  if (props) {
    for (const [key, value] of Object.entries(props)) {
      if (value === null || value === undefined || value === false) continue
      if (key === "class") node.className = value
      else if (key === "value") node.value = value
      else if (key === "checked") node.checked = Boolean(value)
      else if (key === "disabled") node.disabled = Boolean(value)
      else if (key.startsWith("on") && typeof value === "function") {
        node.addEventListener(key.slice(2), value)
      } else {
        node.setAttribute(key, value)
      }
    }
  }
  appendChildren(node, children)
  return node
}

function toast(message, kind = "info") {
  const box = document.getElementById("toasts")
  if (!box) return
  const node = h("div", { class: `toast ${kind}` }, message)
  box.append(node)
  setTimeout(() => node.remove(), 4500)
}

function badge(text, kind = "") {
  return h("span", { class: `badge ${kind}` }, text)
}

function formatTime(ms) {
  const value = Number(ms || 0)
  if (!value) return "—"
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? "—" : date.toLocaleString("zh-CN")
}

function inputField(label, name, props = {}) {
  return h(
    "label",
    { class: "field" },
    h("span", {}, label),
    h("input", { name, ...props })
  )
}

function textareaField(label, name, props = {}) {
  return h(
    "label",
    { class: "field" },
    h("span", {}, label),
    h("textarea", { name, ...props })
  )
}

function dataTable(columns, rows, emptyText) {
  if (!rows.length) return h("p", { class: "hint" }, emptyText)
  return h(
    "div",
    { class: "table-wrap" },
    h(
      "table",
      {},
      h("thead", {}, h("tr", {}, columns.map((column) => h("th", {}, column)))),
      h(
        "tbody",
        {},
        rows.map((cells) => h("tr", {}, cells.map((cell) => h("td", {}, cell))))
      )
    )
  )
}

async function copySecret() {
  const value = state.secret?.value
  if (!value) return
  try {
    await navigator.clipboard.writeText(value)
  } catch {
    const area = document.createElement("textarea")
    area.value = value
    document.body.append(area)
    area.select()
    document.execCommand("copy")
    area.remove()
  }
  toast("已复制到剪贴板", "success")
}

/* ---------- render: login ---------- */

function renderLogin() {
  const passwordForm = h(
    "form",
    { onsubmit: handlePasswordLogin },
    inputField("邮箱", "email", {
      type: "email",
      required: true,
      autocomplete: "username",
      placeholder: "you@example.com",
    }),
    inputField("密码", "password", {
      type: "password",
      required: true,
      autocomplete: "current-password",
      minlength: "8",
    }),
    inputField("网关地址", "gateway", {
      type: "url",
      value: gatewayBase(),
      placeholder: "默认同源；本地开发默认 http://127.0.0.1:8888",
    }),
    h(
      "button",
      { type: "submit", class: "btn primary" },
      "登录"
    )
  )

  const tokenForm = h(
    "form",
    { onsubmit: handleTokenLogin },
    textareaField("访问令牌（Bearer JWT）", "token", {
      required: true,
      rows: "3",
      placeholder: "eyJ...",
    }),
    inputField("刷新令牌（可选）", "refresh_token", {
      placeholder: "用于自动续期，建议使用账号登录",
    }),
    h("button", { type: "submit", class: "btn primary" }, "使用令牌进入")
  )

  return h(
    "div",
    { class: "login-page" },
    h(
      "div",
      { class: "login-card" },
      h(
        "div",
        { class: "login-head" },
        h("h1", {}, "AIM OpenAPI 控制台"),
        h("p", { class: "hint" }, "管理你的外部应用、凭证、安装授权、ABAC 策略与 Webhook。")
      ),
      h(
        "div",
        { class: "login-tabs" },
        h(
          "button",
          {
            type: "button",
            class: state.loginMode === "password" ? "active" : "",
            onclick: () => {
              state.loginMode = "password"
              render()
            },
          },
          "账号登录"
        ),
        h(
          "button",
          {
            type: "button",
            class: state.loginMode === "token" ? "active" : "",
            onclick: () => {
              state.loginMode = "token"
              render()
            },
          },
          "令牌登录"
        )
      ),
      state.loginMode === "password" ? passwordForm : tokenForm,
      h(
        "p",
        { class: "login-foot" },
        "使用 AIM 账号登录需要网关允许跨域或同源代理；也可从主客户端复制访问令牌登录。"
      )
    )
  )
}

async function handlePasswordLogin(event) {
  event.preventDefault()
  const form = event.target
  const button = form.querySelector('button[type="submit"]')
  const fd = new FormData(form)
  button.disabled = true
  try {
    const gateway = String(fd.get("gateway") || "")
      .trim()
      .replace(/\/+$/, "")
    localStorage.setItem(GATEWAY_KEY, gateway)
    const email = String(fd.get("email") || "").trim()
    const body = await gatewayRequest("/api/auth/login", {
      method: "POST",
      body: JSON.stringify({
        email,
        password: String(fd.get("password") || ""),
        device_id: deviceId(),
      }),
    })
    setSession({
      accessToken: body.access_token,
      refreshToken: body.refresh_token,
      expiresAt: Number(body.expires_at || 0),
      email,
    })
    await enterConsole()
  } catch (err) {
    toast(err.message, "error")
    button.disabled = false
  }
}

async function handleTokenLogin(event) {
  event.preventDefault()
  const form = event.target
  const button = form.querySelector('button[type="submit"]')
  const fd = new FormData(form)
  const token = String(fd.get("token") || "").trim()
  if (!token) return
  button.disabled = true
  try {
    const resp = await fetch(API_BASE + "/apps", {
      headers: { Authorization: `Bearer ${token}` },
    })
    const payload = await resp.json().catch(() => null)
    if (!resp.ok || !payload || payload.code !== 0) {
      throw new ConsoleError(payload?.msg || "访问令牌无效或已过期")
    }
    setSession({
      accessToken: token,
      refreshToken: String(fd.get("refresh_token") || "").trim(),
      expiresAt: 0,
      email: "",
    })
    state.apps = payload.body?.apps || []
    state.selectedId = state.apps[0]?.app_id ?? null
    state.tab = "overview"
    state.tabData = null
    render()
    await loadTab()
  } catch (err) {
    toast(err.message, "error")
    button.disabled = false
  }
}

/* ---------- render: shell ---------- */

function render() {
  root.replaceChildren(session ? renderShell() : renderLogin())
}

function currentApp() {
  return state.apps.find((app) => app.app_id === state.selectedId) || null
}

function replaceApp(app) {
  const index = state.apps.findIndex((item) => item.app_id === app.app_id)
  if (index >= 0) state.apps[index] = app
  else state.apps.push(app)
}

async function enterConsole() {
  state.apps = []
  state.selectedId = null
  state.tab = "overview"
  state.tabData = null
  state.secret = null
  state.creatingApp = false
  state.credFormOpen = false
  render()
  await refreshApps()
}

async function refreshApps(selectId) {
  try {
    const body = await apiRequest("/apps")
    state.apps = body.apps || []
    if (selectId) state.selectedId = selectId
    if (!state.apps.some((app) => app.app_id === state.selectedId)) {
      state.selectedId = state.apps[0]?.app_id ?? null
    }
    state.tabData = null
    render()
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

async function logout() {
  const token = session?.accessToken
  clearSession()
  state.apps = []
  state.selectedId = null
  state.tabData = null
  state.secret = null
  render()
  if (token) {
    try {
      await fetch(gatewayBase() + "/api/auth/logout", {
        method: "POST",
        headers: { Authorization: `Bearer ${token}` },
      })
    } catch {
      // best effort logout
    }
  }
}

function renderShell() {
  const app = currentApp()
  return h(
    "div",
    { class: "shell" },
    h(
      "aside",
      { class: "sidebar" },
      h(
        "div",
        { class: "brand" },
        h("span", { class: "brand-mark" }, "AIM"),
        h(
          "div",
          {},
          h("strong", {}, "OpenAPI 控制台"),
          h("small", {}, "外部应用接入管理")
        )
      ),
      h(
        "div",
        { class: "account" },
        h(
          "span",
          { class: "account-email", title: session?.email || "" },
          session?.email || "已登录"
        ),
        h("button", { class: "btn ghost sm", onclick: logout }, "退出")
      ),
      h(
        "div",
        { class: "sidebar-head" },
        h("span", {}, `应用（${state.apps.length}）`),
        h(
          "button",
          {
            class: "btn primary sm",
            onclick: () => {
              state.creatingApp = !state.creatingApp
              render()
            },
          },
          state.creatingApp ? "取消" : "新建应用"
        )
      ),
      state.creatingApp ? renderCreateAppForm() : null,
      h(
        "div",
        { class: "app-list" },
        state.apps.length
          ? state.apps.map(renderAppItem)
          : h("p", { class: "hint pad" }, "还没有应用，点击“新建应用”开始接入。")
      )
    ),
    h(
      "main",
      { class: "main" },
      app ? renderAppView(app) : renderEmptyMain()
    )
  )
}

function renderEmptyMain() {
  return h(
    "div",
    { class: "empty-main" },
    h(
      "div",
      {},
      h("h2", {}, "选择或创建一个 OpenAPI 应用"),
      h("p", { class: "hint" }, "应用用于接入外部服务或 Bot，并管理凭证、安装与 Webhook。")
    )
  )
}

function renderCreateAppForm() {
  return h(
    "form",
    { class: "panel sidebar-form", onsubmit: createApp },
    h(
      "label",
      { class: "field" },
      h("span", {}, "类型"),
      h(
        "select",
        { name: "kind" },
        h("option", { value: "service" }, "Service（后端服务）"),
        h("option", { value: "bot" }, "Bot（机器人）")
      )
    ),
    inputField("名称", "name", { required: true, placeholder: "my-service" }),
    inputField("昵称", "nickname", { placeholder: "可选" }),
    inputField("头像 URL", "avatar", { placeholder: "可选" }),
    textareaField("描述", "description", { rows: "2", placeholder: "可选" }),
    h(
      "div",
      { class: "form-actions" },
      h("button", { type: "submit", class: "btn primary sm" }, "创建")
    )
  )
}

function renderAppItem(app) {
  return h(
    "button",
    {
      class: `app-item ${app.app_id === state.selectedId ? "active" : ""}`,
      onclick: () => selectApp(app.app_id),
    },
    h(
      "span",
      { class: "app-item-name" },
      h("span", {}, app.nickname || app.name),
      badge(app.kind === "bot" ? "Bot" : "Service")
    ),
    h(
      "span",
      { class: "app-item-meta" },
      badge(app.status, app.status),
      h("span", { class: "muted" }, app.app_id)
    )
  )
}

function renderAppView(app) {
  const active = app.status === "active"
  const toggleLabel = active ? "禁用" : "启用"
  const canToggle = active || app.status === "disabled"
  return [
    h(
      "header",
      { class: "app-header" },
      h(
        "div",
        {},
        h(
          "div",
          { class: "app-title" },
          h("h2", {}, app.nickname || app.name),
          badge(app.kind === "bot" ? "Bot" : "Service"),
          badge(app.status, app.status)
        ),
        app.description ? h("p", { class: "app-desc" }, app.description) : null
      ),
      h(
        "div",
        { class: "app-actions" },
        canToggle
          ? h("button", { class: "btn", onclick: toggleApp }, toggleLabel)
          : null,
        h("button", { class: "btn danger", onclick: deleteApp }, "删除")
      )
    ),
    state.secret ? renderSecretBanner() : null,
    h(
      "nav",
      { class: "tabs" },
      TABS.map((tab) =>
        h(
          "button",
          {
            type: "button",
            class: state.tab === tab.id ? "active" : "",
            onclick: () => selectTab(tab.id),
          },
          tab.label
        )
      )
    ),
    h("section", { class: "tab-content" }, renderTabContent(app)),
  ]
}

function renderSecretBanner() {
  return h(
    "div",
    { class: "secret-banner" },
    h("strong", {}, state.secret.title),
    h(
      "div",
      { class: "secret-row" },
      h("code", { class: "secret-value" }, state.secret.value),
      h("button", { class: "btn sm", onclick: copySecret }, "复制")
    ),
    h("span", { class: "hint" }, "仅显示一次，关闭后无法再次查看，请立即保存。"),
    h(
      "div",
      {},
      h(
        "button",
        {
          class: "btn ghost sm",
          onclick: () => {
            state.secret = null
            render()
          },
        },
        "关闭"
      )
    )
  )
}

function renderTabContent(app) {
  if (state.loadingTab) return h("div", { class: "loading" }, "加载中…")
  if (state.tabData?.error) {
    return h(
      "div",
      { class: "error-box" },
      h("span", {}, state.tabData.error),
      h("button", { class: "btn sm", onclick: () => loadTab() }, "重试")
    )
  }
  if (!state.tabData) return h("div", { class: "loading" }, "加载中…")
  switch (state.tab) {
    case "overview":
      return renderOverviewTab(app)
    case "credentials":
      return renderCredentialsTab()
    case "installations":
      return renderInstallationsTab()
    case "policies":
      return renderPoliciesTab(app)
    case "webhook":
      return renderWebhookTab(app)
    default:
      return null
  }
}

function selectApp(id) {
  if (state.selectedId === id) return
  state.selectedId = id
  state.tab = "overview"
  state.tabData = null
  state.secret = null
  state.credFormOpen = false
  render()
  loadTab()
}

function selectTab(tab) {
  state.tab = tab
  state.tabData = null
  state.secret = null
  state.credFormOpen = false
  render()
  loadTab()
}

async function loadTab() {
  const app = currentApp()
  if (!app) {
    state.tabData = null
    state.loadingTab = false
    render()
    return
  }
  const seq = ++state.loadSeq
  const tab = state.tab
  const appId = app.app_id
  state.loadingTab = true
  state.tabData = null
  render()
  try {
    let data
    switch (tab) {
      case "overview":
        data = { app }
        break
      case "credentials":
        data = await apiRequest(`/apps/${appId}/credentials`)
        break
      case "installations":
        data = await apiRequest(`/apps/${appId}/installations`)
        break
      case "policies":
        data = await apiRequest(`/apps/${appId}/policies`)
        break
      case "webhook":
        data = await apiRequest(`/apps/${appId}/webhook`)
        break
      default:
        data = {}
    }
    if (seq !== state.loadSeq) return
    state.tabData = data
    if (tab === "policies") {
      state.policyText = JSON.stringify(data?.rules || [], null, 2)
    }
  } catch (err) {
    if (seq !== state.loadSeq) return
    if (!err.auth) toast(err.message, "error")
    state.tabData = { error: err.message }
  } finally {
    if (seq === state.loadSeq) {
      state.loadingTab = false
      render()
    }
  }
}

/* ---------- actions: apps ---------- */

async function createApp(event) {
  event.preventDefault()
  const form = event.target
  const button = form.querySelector('button[type="submit"]')
  const fd = new FormData(form)
  button.disabled = true
  try {
    const body = await apiRequest("/apps", {
      method: "POST",
      body: {
        kind: String(fd.get("kind") || "service"),
        name: String(fd.get("name") || "").trim(),
        nickname: String(fd.get("nickname") || "").trim(),
        avatar: String(fd.get("avatar") || "").trim(),
        description: String(fd.get("description") || "").trim(),
      },
    })
    state.creatingApp = false
    replaceApp(body.app)
    state.selectedId = body.app.app_id
    state.tab = "overview"
    state.tabData = null
    toast("应用已创建", "success")
    render()
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
    button.disabled = false
  }
}

async function updateApp(event) {
  event.preventDefault()
  const app = currentApp()
  if (!app) return
  const form = event.target
  const button = form.querySelector('button[type="submit"]')
  const fd = new FormData(form)
  button.disabled = true
  try {
    const body = await apiRequest(`/apps/${app.app_id}`, {
      method: "PUT",
      body: {
        name: String(fd.get("name") || "").trim(),
        nickname: String(fd.get("nickname") || "").trim(),
        avatar: String(fd.get("avatar") || "").trim(),
        description: String(fd.get("description") || "").trim(),
      },
    })
    replaceApp(body.app)
    state.tabData = { app: body.app }
    toast("应用已保存", "success")
    render()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
    button.disabled = false
  }
}

async function toggleApp() {
  const app = currentApp()
  if (!app) return
  const enabling = app.status !== "active"
  if (
    !enabling &&
    !confirm("禁用应用会撤销全部凭证并停止 Webhook 投递，确定继续？")
  ) {
    return
  }
  try {
    const body = await apiRequest(`/apps/${app.app_id}/${enabling ? "enable" : "disable"}`, {
      method: "POST",
      body: {},
    })
    replaceApp(body.app)
    state.tabData = state.tab === "overview" ? { app: body.app } : null
    toast(enabling ? "应用已启用" : "应用已禁用", "success")
    if (state.tab === "overview") {
      render()
    } else {
      await loadTab()
    }
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

async function deleteApp() {
  const app = currentApp()
  if (!app) return
  if (!confirm(`删除应用「${app.name}」及其凭证、安装、策略与 Webhook？此操作不可恢复。`)) {
    return
  }
  try {
    await apiRequest(`/apps/${app.app_id}`, { method: "DELETE" })
    state.apps = state.apps.filter((item) => item.app_id !== app.app_id)
    state.selectedId = state.apps[0]?.app_id ?? null
    state.tab = "overview"
    state.tabData = null
    state.secret = null
    toast("应用已删除", "success")
    render()
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

/* ---------- render + actions: overview ---------- */

function renderOverviewTab(app) {
  const info = [
    ["App ID", app.app_id],
    ["Kind", app.kind],
    ["Shadow User ID", app.shadow_user_id],
    ["Owner User ID", app.owner_user_id],
    ["创建时间", formatTime(app.created_at)],
    ["更新时间", formatTime(app.updated_at)],
    ["API 入口", `${location.origin}${API_BASE}`],
  ]
  return h(
    "div",
    { class: "stack" },
    h(
      "dl",
      { class: "info-grid" },
      info.map(([label, value]) =>
        h(
          "div",
          { class: "info-item" },
          h("dt", {}, label),
          h("dd", { class: "cell-mono" }, value)
        )
      )
    ),
    h(
      "form",
      { class: "panel", onsubmit: updateApp },
      h(
        "div",
        { class: "grid-2" },
        inputField("名称", "name", {
          required: true,
          value: app.name,
          maxlength: "128",
        }),
        inputField("昵称", "nickname", {
          value: app.nickname || "",
          maxlength: "128",
        }),
        inputField("头像 URL", "avatar", {
          value: app.avatar || "",
          maxlength: "255",
        })
      ),
      textareaField("描述", "description", {
        rows: "2",
        maxlength: "512",
        value: app.description || "",
      }),
      h(
        "div",
        { class: "form-actions" },
        h("button", { type: "submit", class: "btn primary" }, "保存")
      )
    )
  )
}

/* ---------- render + actions: credentials ---------- */

function renderCredentialsTab() {
  const credentials = state.tabData?.credentials || []
  const createForm = state.credFormOpen
    ? h(
        "form",
        { class: "panel", onsubmit: createCredential },
        h(
          "div",
          { class: "grid-2" },
          inputField("名称", "name", {
            placeholder: "例如 production",
            maxlength: "128",
          }),
          inputField("过期时间（可选）", "expires_at", { type: "datetime-local" })
        ),
        h(
          "fieldset",
          { class: "scopes" },
          h("legend", {}, "权限范围（全部取消勾选时默认授予全部）"),
          SCOPES.map((scope) =>
            h(
              "label",
              { class: "check" },
              h("input", {
                type: "checkbox",
                name: "scopes",
                value: scope,
                checked: true,
              }),
              scope
            )
          )
        ),
        h(
          "div",
          { class: "form-actions" },
          h("button", { type: "submit", class: "btn primary" }, "签发"),
          h(
            "button",
            {
              type: "button",
              class: "btn",
              onclick: () => {
                state.credFormOpen = false
                render()
              },
            },
            "取消"
          )
        )
      )
    : h(
        "div",
        { class: "form-actions" },
        h(
          "button",
          {
            class: "btn primary",
            onclick: () => {
              state.credFormOpen = true
              render()
            },
          },
          "签发凭证"
        )
      )

  const rows = credentials.map((cred) => {
    const active = cred.status === "active"
    return [
      h(
        "div",
        {},
        h("div", {}, cred.name || "未命名"),
        h("div", { class: "muted cell-mono" }, cred.credential_id)
      ),
      h(
        "div",
        { class: "cell-mono" },
        (cred.scopes || []).join(", ") || "—"
      ),
      badge(cred.status, cred.status),
      formatTime(cred.expires_at),
      formatTime(cred.created_at),
      h(
        "div",
        { class: "row-actions" },
        active
          ? h(
              "button",
              {
                class: "btn sm",
                onclick: () => rotateCredential(cred.credential_id),
              },
              "轮换"
            )
          : null,
        active
          ? h(
              "button",
              {
                class: "btn danger sm",
                onclick: () => revokeCredential(cred.credential_id),
              },
              "撤销"
            )
          : null
      ),
    ]
  })

  return h(
    "div",
    { class: "stack" },
    h(
      "p",
      { class: "hint" },
      "凭证以 aim_oa_ 开头，明文仅在签发/轮换时返回一次；运行端使用 Authorization: OpenAPI <credential>。"
    ),
    createForm,
    dataTable(
      ["名称 / 凭证 ID", "Scopes", "状态", "过期时间", "创建时间", "操作"],
      rows,
      "还没有凭证。"
    )
  )
}

async function createCredential(event) {
  event.preventDefault()
  const app = currentApp()
  if (!app) return
  const form = event.target
  const button = form.querySelector('button[type="submit"]')
  const fd = new FormData(form)
  const scopes = fd.getAll("scopes")
  const expiresRaw = String(fd.get("expires_at") || "")
  const payload = {
    name: String(fd.get("name") || "").trim(),
    scopes,
  }
  if (expiresRaw) payload.expires_at = new Date(expiresRaw).getTime()
  button.disabled = true
  try {
    const body = await apiRequest(`/apps/${app.app_id}/credentials`, {
      method: "POST",
      body: payload,
    })
    state.credFormOpen = false
    state.secret = {
      title: "凭证已签发（仅显示一次）",
      value: body.plaintext_secret,
    }
    toast("凭证已签发", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
    button.disabled = false
  }
}

async function rotateCredential(credentialId) {
  const app = currentApp()
  if (!app) return
  if (!confirm("轮换后旧凭证立即失效，确定继续？")) return
  try {
    const body = await apiRequest(
      `/apps/${app.app_id}/credentials/${credentialId}/rotate`,
      { method: "POST", body: {} }
    )
    state.secret = {
      title: "凭证已轮换（新密钥仅显示一次）",
      value: body.plaintext_secret,
    }
    toast("凭证已轮换", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

async function revokeCredential(credentialId) {
  const app = currentApp()
  if (!app) return
  if (!confirm("撤销后该凭证立即失效，确定继续？")) return
  try {
    await apiRequest(`/apps/${app.app_id}/credentials/${credentialId}`, {
      method: "DELETE",
    })
    toast("凭证已撤销", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

/* ---------- render + actions: installations ---------- */

function renderInstallationsTab() {
  const installations = state.tabData?.installations || []
  const rows = installations.map((inst) => [
    h("span", { class: "cell-mono" }, inst.conversation_id),
    badge(inst.status, inst.status),
    h("span", { class: "cell-mono" }, inst.installer_id),
    formatTime(inst.installed_at),
    formatTime(inst.revoked_at),
    inst.last_error || "—",
    inst.status !== "revoked"
      ? h(
          "button",
          {
            class: "btn danger sm",
            onclick: () => uninstallApp(inst.conversation_id),
          },
          "卸载"
        )
      : null,
  ])
  return h(
    "div",
    { class: "stack" },
    h(
      "form",
      { class: "panel", onsubmit: installApp },
      h(
        "div",
        { class: "grid-2" },
        inputField("会话 ID", "conversation_id", {
          required: true,
          placeholder: "群聊或已有会话的 conversation_id",
          class: "cell-mono",
        })
      ),
      h(
        "div",
        { class: "form-actions" },
        h("button", { type: "submit", class: "btn primary" }, "安装到会话"),
        h(
          "button",
          { type: "button", class: "btn", onclick: createDirectConversation },
          "创建直聊会话并安装"
        )
      )
    ),
    dataTable(
      ["会话 ID", "状态", "安装人", "安装时间", "撤销时间", "错误", "操作"],
      rows,
      "还没有安装记录。"
    )
  )
}

async function installApp(event) {
  event.preventDefault()
  const app = currentApp()
  if (!app) return
  const form = event.target
  const button = form.querySelector('button[type="submit"]')
  const fd = new FormData(form)
  const conversationId = String(fd.get("conversation_id") || "").trim()
  button.disabled = true
  try {
    await apiRequest(`/apps/${app.app_id}/installations`, {
      method: "POST",
      body: { conversation_id: conversationId },
    })
    toast("已提交安装", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
    button.disabled = false
  }
}

async function createDirectConversation() {
  const app = currentApp()
  if (!app) return
  try {
    const body = await apiRequest(`/apps/${app.app_id}/direct-conversation`, {
      method: "POST",
      body: {},
    })
    toast(`已创建直聊会话 ${body.conversation.conversation_id}`, "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

async function uninstallApp(conversationId) {
  const app = currentApp()
  if (!app) return
  if (!confirm(`从会话 ${conversationId} 卸载应用？`)) return
  try {
    await apiRequest(
      `/apps/${app.app_id}/installations/${conversationId}`,
      { method: "DELETE" }
    )
    toast("已卸载", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

/* ---------- render + actions: policies ---------- */

function renderPoliciesTab() {
  return h(
    "div",
    { class: "stack" },
    h(
      "p",
      { class: "hint" },
      "规则以 JSON 数组编辑；default deny，显式 deny 优先于 allow。可用属性：subject、app_id、owner_user_id、kind、credential_id、resource、resource_owner_id、conversation_id、action、installation_status、credential_status、webhook_enabled、scopes。可用运算符：eq、ne、in、not_in、prefix、suffix、contains、not_contains、exists、not_exists。"
    ),
    h("textarea", {
      class: "json-editor",
      spellcheck: "false",
      value: state.policyText,
      oninput: (event) => {
        state.policyText = event.target.value
      },
    }),
    h(
      "div",
      { class: "form-actions" },
      h(
        "button",
        {
          class: "btn primary",
          onclick: async () => {
            await savePolicies()
          },
        },
        "保存策略"
      ),
      h(
        "button",
        {
          class: "btn",
          onclick: () => {
            loadTab()
          },
        },
        "重新加载"
      )
    )
  )
}

async function savePolicies() {
  const app = currentApp()
  if (!app) return
  let rules
  try {
    rules = JSON.parse(state.policyText)
  } catch {
    toast("策略不是合法的 JSON", "error")
    return
  }
  if (!Array.isArray(rules)) {
    toast("策略必须是规则数组", "error")
    return
  }
  try {
    const body = await apiRequest(`/apps/${app.app_id}/policies`, {
      method: "PUT",
      body: { rules },
    })
    state.tabData = { app_id: body.app_id, rules: body.rules }
    state.policyText = JSON.stringify(body.rules || [], null, 2)
    toast("策略已保存", "success")
    render()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

/* ---------- render + actions: webhook ---------- */

function renderWebhookTab() {
  const data = state.tabData || {}
  const configured = Boolean(data.configured)
  const hook = data.webhook || {}
  const events = hook.events?.length ? hook.events : WEBHOOK_EVENTS
  const conditions = hook.conditions || {}
  const enabled = configured ? Boolean(hook.enabled) : true
  return h(
    "div",
    { class: "stack" },
    h(
      "p",
      { class: "hint" },
      configured
        ? `当前 Webhook 更新于 ${formatTime(hook.updated_at)}。签名请求头：X-AIM-Signature、X-AIM-Event-ID。触发条件留空表示不限。`
        : "尚未配置 Webhook。保存后将生成签名密钥（仅显示一次）；事件支持 message.created，可配置触发条件。"
    ),
    h(
      "form",
      {
        id: "webhook-form",
        class: "panel",
        onsubmit: (event) => {
          event.preventDefault()
          saveWebhook(false)
        },
      },
      inputField("回调 URL", "url", {
        type: "url",
        required: true,
        value: hook.url || "",
        placeholder: "https://example.com/aim/webhook",
      }),
      h(
        "fieldset",
        { class: "scopes" },
        h("legend", {}, "订阅事件"),
        WEBHOOK_EVENTS.map((event) =>
          h(
            "label",
            { class: "check" },
            h("input", {
              type: "checkbox",
              name: "events",
              value: event,
              checked: events.includes(event),
            }),
            event
          )
        )
      ),
      textareaField(
        "触发条件：仅这些会话 ID（逗号或换行分隔，留空不限）",
        "conversation_ids",
        {
          rows: 2,
          value: (conditions.conversation_ids || []).join(", "),
          placeholder: "例如 101, 102",
        }
      ),
      textareaField(
        "触发条件：仅这些消息类型（逗号或换行分隔，留空不限）",
        "message_types",
        {
          rows: 2,
          value: (conditions.message_types || []).join(", "),
          placeholder: "例如 text, image",
        }
      ),
      textareaField(
        "触发条件：任一关键词命中（逗号或换行分隔，留空不限）",
        "keywords",
        {
          rows: 2,
          value: (conditions.keywords || []).join(", "),
          placeholder: "例如 订单, 告警",
        }
      ),
      h(
        "label",
        { class: "check" },
        h("input", {
          type: "checkbox",
          name: "mention_me",
          checked: Boolean(conditions.mention_me),
        }),
        "仅当消息 @ 本应用时触发"
      ),
      h(
        "label",
        { class: "check" },
        h("input", { type: "checkbox", name: "enabled", checked: enabled }),
        "启用投递"
      ),
      inputField("自定义密钥（可选）", "secret", {
        placeholder: configured ? "留空保持当前密钥" : "留空自动生成",
      }),
      h(
        "div",
        { class: "form-actions" },
        h("button", { type: "submit", class: "btn primary" }, "保存 Webhook"),
        configured
          ? h(
              "button",
              {
                type: "button",
                class: "btn",
                onclick: () => saveWebhook(true),
              },
              "轮换密钥"
            )
          : null,
        configured
          ? h(
              "button",
              { type: "button", class: "btn danger", onclick: deleteWebhook },
              "删除 Webhook"
            )
          : null
      )
    )
  )
}

function parseCsv(value) {
  return [
    ...new Set(
      String(value || "")
        .split(/[,，\n]/)
        .map((item) => item.trim())
        .filter(Boolean)
    ),
  ]
}

async function saveWebhook(rotate) {
  const app = currentApp()
  if (!app) return
  const form = document.getElementById("webhook-form")
  if (!form) return
  const fd = new FormData(form)
  const payload = {
    url: String(fd.get("url") || "").trim(),
    events: fd.getAll("events"),
    conditions: {
      conversation_ids: parseCsv(fd.get("conversation_ids")),
      message_types: parseCsv(fd.get("message_types")),
      keywords: parseCsv(fd.get("keywords")),
      mention_me: fd.get("mention_me") === "on",
    },
    enabled: fd.get("enabled") === "on",
  }
  if (!payload.url) {
    toast("请填写回调 URL", "error")
    return
  }
  if (rotate) {
    payload.rotate_secret = true
  } else {
    const secret = String(fd.get("secret") || "").trim()
    if (secret) payload.secret = secret
  }
  try {
    const body = await apiRequest(`/apps/${app.app_id}/webhook`, {
      method: "PUT",
      body: payload,
    })
    if (body.plaintext_secret) {
      state.secret = {
        title: rotate
          ? "Webhook 密钥已轮换（仅显示一次）"
          : "Webhook 密钥（仅显示一次）",
        value: body.plaintext_secret,
      }
    }
    toast("Webhook 已保存", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

async function deleteWebhook() {
  const app = currentApp()
  if (!app) return
  if (!confirm("删除 Webhook 后不再投递事件，确定继续？")) return
  try {
    await apiRequest(`/apps/${app.app_id}/webhook`, { method: "DELETE" })
    state.secret = null
    toast("Webhook 已删除", "success")
    await loadTab()
  } catch (err) {
    if (!err.auth) toast(err.message, "error")
  }
}

/* ---------- boot ---------- */

render()
if (session) {
  refreshApps()
}
