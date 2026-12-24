// TypeScript port of openapi_sdk/client.go.

import * as t from "./types.ts";

const defaultUserAgent = "aim-openapi-sdk-ts/2.0";
const defaultBasePath = "/api/openapi/v2";
const defaultTimeoutMs = 10_000;

export interface ClientOptions {
  fetch?: typeof fetch;
  userAgent?: string;
  basePath?: string;
  timeoutMs?: number;
}

export interface RequestOptions {
  signal?: AbortSignal;
}

export class APIError extends Error {
  statusCode: number;
  code: number;
  body: string;

  constructor(statusCode: number, code: number, message: string, body: string) {
    super(
      code !== 0 || message !== ""
        ? `aim bot api error: status=${statusCode} code=${code} msg=${message}`
        : `aim bot api error: status=${statusCode}`,
    );
    this.name = "APIError";
    this.statusCode = statusCode;
    this.code = code;
    this.body = body;
  }
}

export function isCode(err: unknown, code: number): boolean {
  return err instanceof APIError && err.code === code;
}

export function asAPIError(err: unknown): APIError | undefined {
  return err instanceof APIError ? err : undefined;
}

interface Envelope<T> {
  code: number;
  msg: string;
  body: T;
}

export class Client {
  private baseURL: URL;
  private basePath: string;
  private token: string;
  private authScheme: string;
  private fetchImpl: typeof fetch;
  private userAgent: string;
  private timeoutMs: number;

  constructor(baseURL: string, token: string, authScheme: string, options: ClientOptions = {}) {
    if (baseURL.trim() === "") throw new Error("baseURL is required");
    if (token.trim() === "") throw new Error("token is required");

    let parsed: URL;
    try {
      parsed = new URL(baseURL);
    } catch (err) {
      throw new Error(`parse baseURL: ${(err as Error).message}`);
    }
    if (!parsed.protocol || !parsed.host) throw new Error("baseURL must include scheme and host");

    this.baseURL = parsed;
    this.basePath = options.basePath ?? defaultBasePath;
    this.token = token;
    this.authScheme = authScheme;
    this.fetchImpl = options.fetch ?? fetch;
    this.userAgent = options.userAgent || defaultUserAgent;
    this.timeoutMs = options.timeoutMs ?? defaultTimeoutMs;
  }

  async getMe(opts?: RequestOptions): Promise<t.GetMeResponse> {
    return this.doJSON<t.GetMeResponse>("GET", "/me", undefined, opts);
  }

  async listConversations(opts?: RequestOptions): Promise<t.ListConversationsResponse> {
    return this.doJSON<t.ListConversationsResponse>("GET", "/conversations", undefined, opts);
  }

  // getConversationHistory pages through a conversation's messages.
  async getConversationHistory(
    conversationID: string,
    req: t.GetConversationHistoryRequest = {},
    opts?: RequestOptions,
  ): Promise<t.GetConversationHistoryResponse> {
    const q = new URLSearchParams();
    if (req.cursorCreatedAt && req.cursorCreatedAt > 0) q.set("cursor_created_at", String(req.cursorCreatedAt));
    if (req.cursorId) q.set("cursor_id", req.cursorId);
    if (req.limit && req.limit > 0) q.set("limit", String(req.limit));
    return this.doJSON<t.GetConversationHistoryResponse>(
      "GET",
      `/conversations/${encodeURIComponent(conversationID)}/history`,
      q,
      opts,
    );
  }

  // getConversationMessages pages forward or backward from a message cursor.
  async getConversationMessages(
    conversationID: string,
    req: t.GetConversationMessagesRequest = {},
    opts?: RequestOptions,
  ): Promise<t.GetConversationMessagesResponse> {
    const q = new URLSearchParams();
    if (req.cursorId) q.set("cursor_id", req.cursorId);
    if (req.direction) q.set("direction", req.direction);
    if (req.limit && req.limit > 0) q.set("limit", String(req.limit));
    return this.doJSON<t.GetConversationMessagesResponse>(
      "GET",
      `/conversations/${encodeURIComponent(conversationID)}/messages`,
      q,
      opts,
    );
  }

  async getConversationMembers(
    conversationID: string,
    opts?: RequestOptions,
  ): Promise<t.GetConversationMembersResponse> {
    return this.doJSON<t.GetConversationMembersResponse>(
      "GET",
      `/conversations/${encodeURIComponent(conversationID)}/members`,
      undefined,
      opts,
    );
  }

  async sendMessage(req: t.SendMessageRequest, opts?: RequestOptions): Promise<t.SendMessageResponse> {
    return this.doJSON<t.SendMessageResponse>("POST", "/messages", undefined, opts, req);
  }

  async downloadAttachment(fileID: string, opts?: RequestOptions): Promise<t.DownloadAttachmentResponse> {
    return this.doJSON<t.DownloadAttachmentResponse>(
      "GET",
      `/attachments/${encodeURIComponent(fileID)}/download`,
      undefined,
      opts,
    );
  }

  // markRead advances the bot's read cursor in a conversation.
  async markRead(
    conversationID: string,
    req: t.MarkReadRequest,
    opts?: RequestOptions,
  ): Promise<t.MarkReadResponse> {
    return this.doJSON<t.MarkReadResponse>(
      "POST",
      `/conversations/${encodeURIComponent(conversationID)}/read-receipt`,
      undefined,
      opts,
      { last_read_message_id: req.last_read_message_id },
    );
  }

  async listReadStates(conversationID: string, opts?: RequestOptions): Promise<t.ListReadStatesResponse> {
    return this.doJSON<t.ListReadStatesResponse>(
      "GET",
      `/conversations/${encodeURIComponent(conversationID)}/read-states`,
      undefined,
      opts,
    );
  }

  async getWebhook(opts?: RequestOptions): Promise<t.GetWebhookResponse> {
    return this.doJSON<t.GetWebhookResponse>("GET", "/webhook", undefined, opts);
  }

  async setWebhook(req: t.SetWebhookRequest, opts?: RequestOptions): Promise<t.SetWebhookResponse> {
    return this.doJSON<t.SetWebhookResponse>("PUT", "/webhook", undefined, opts, req);
  }

  async deleteWebhook(opts?: RequestOptions): Promise<t.DeleteWebhookResponse> {
    return this.doJSON<t.DeleteWebhookResponse>("DELETE", "/webhook", undefined, opts);
  }

  async createApp(req: t.CreateAppRequest, opts?: RequestOptions): Promise<t.CreateAppResponse> {
    const payload = req.kind ? req : { ...req, kind: t.KindService };
    return this.doJSON<t.CreateAppResponse>("POST", "/apps", undefined, opts, payload);
  }

  async listApps(opts?: RequestOptions): Promise<t.ListAppsResponse> {
    return this.doJSON<t.ListAppsResponse>("GET", "/apps", undefined, opts);
  }

  async getApp(appID: string, opts?: RequestOptions): Promise<t.GetAppResponse> {
    return this.doJSON<t.GetAppResponse>("GET", `/apps/${encodeURIComponent(appID)}`, undefined, opts);
  }

  async updateApp(appID: string, req: t.UpdateAppRequest, opts?: RequestOptions): Promise<t.UpdateAppResponse> {
    return this.doJSON<t.UpdateAppResponse>("PUT", `/apps/${encodeURIComponent(appID)}`, undefined, opts, req);
  }

  async enableApp(appID: string, opts?: RequestOptions): Promise<t.AppActionResponse> {
    return this.doJSON<t.AppActionResponse>(
      "POST",
      `/apps/${encodeURIComponent(appID)}/enable`,
      undefined,
      opts,
    );
  }

  async disableApp(appID: string, opts?: RequestOptions): Promise<t.AppActionResponse> {
    return this.doJSON<t.AppActionResponse>(
      "POST",
      `/apps/${encodeURIComponent(appID)}/disable`,
      undefined,
      opts,
    );
  }

  async deleteApp(appID: string, opts?: RequestOptions): Promise<t.DeleteAppResponse> {
    return this.doJSON<t.DeleteAppResponse>("DELETE", `/apps/${encodeURIComponent(appID)}`, undefined, opts);
  }

  async createCredential(
    appID: string,
    req: t.CreateCredentialRequest,
    opts?: RequestOptions,
  ): Promise<t.CreateCredentialResponse> {
    return this.doJSON<t.CreateCredentialResponse>(
      "POST",
      `/apps/${encodeURIComponent(appID)}/credentials`,
      undefined,
      opts,
      req,
    );
  }

  async listCredentials(appID: string, opts?: RequestOptions): Promise<t.ListCredentialsResponse> {
    return this.doJSON<t.ListCredentialsResponse>(
      "GET",
      `/apps/${encodeURIComponent(appID)}/credentials`,
      undefined,
      opts,
    );
  }

  async rotateCredential(
    appID: string,
    credentialID: string,
    opts?: RequestOptions,
  ): Promise<t.RotateCredentialResponse> {
    return this.doJSON<t.RotateCredentialResponse>(
      "POST",
      `/apps/${encodeURIComponent(appID)}/credentials/${encodeURIComponent(credentialID)}/rotate`,
      undefined,
      opts,
    );
  }

  async revokeCredential(
    appID: string,
    credentialID: string,
    opts?: RequestOptions,
  ): Promise<t.RevokeCredentialResponse> {
    return this.doJSON<t.RevokeCredentialResponse>(
      "DELETE",
      `/apps/${encodeURIComponent(appID)}/credentials/${encodeURIComponent(credentialID)}`,
      undefined,
      opts,
    );
  }

  async installApp(appID: string, conversationID: string, opts?: RequestOptions): Promise<t.InstallAppResponse> {
    return this.doJSON<t.InstallAppResponse>(
      "POST",
      `/apps/${encodeURIComponent(appID)}/installations`,
      undefined,
      opts,
      { conversation_id: conversationID },
    );
  }

  async listInstallations(appID: string, opts?: RequestOptions): Promise<t.ListInstallationsResponse> {
    return this.doJSON<t.ListInstallationsResponse>(
      "GET",
      `/apps/${encodeURIComponent(appID)}/installations`,
      undefined,
      opts,
    );
  }

  async uninstallApp(appID: string, conversationID: string, opts?: RequestOptions): Promise<t.UninstallAppResponse> {
    return this.doJSON<t.UninstallAppResponse>(
      "DELETE",
      `/apps/${encodeURIComponent(appID)}/installations/${encodeURIComponent(conversationID)}`,
      undefined,
      opts,
    );
  }

  async createDirectConversation(
    appID: string,
    opts?: RequestOptions,
  ): Promise<t.CreateDirectConversationResponse> {
    return this.doJSON<t.CreateDirectConversationResponse>(
      "POST",
      `/apps/${encodeURIComponent(appID)}/direct-conversation`,
      undefined,
      opts,
    );
  }

  async getPolicies(appID: string, opts?: RequestOptions): Promise<t.GetPoliciesResponse> {
    return this.doJSON<t.GetPoliciesResponse>(
      "GET",
      `/apps/${encodeURIComponent(appID)}/policies`,
      undefined,
      opts,
    );
  }

  async setPolicies(appID: string, rules: t.PolicyRule[], opts?: RequestOptions): Promise<t.SetPoliciesResponse> {
    return this.doJSON<t.SetPoliciesResponse>(
      "PUT",
      `/apps/${encodeURIComponent(appID)}/policies`,
      undefined,
      opts,
      { rules },
    );
  }

  async getAppWebhook(appID: string, opts?: RequestOptions): Promise<t.GetWebhookResponse> {
    return this.doJSON<t.GetWebhookResponse>(
      "GET",
      `/apps/${encodeURIComponent(appID)}/webhook`,
      undefined,
      opts,
    );
  }

  async setAppWebhook(appID: string, req: t.SetWebhookRequest, opts?: RequestOptions): Promise<t.SetWebhookResponse> {
    return this.doJSON<t.SetWebhookResponse>(
      "PUT",
      `/apps/${encodeURIComponent(appID)}/webhook`,
      undefined,
      opts,
      req,
    );
  }

  async deleteAppWebhook(appID: string, opts?: RequestOptions): Promise<t.DeleteWebhookResponse> {
    return this.doJSON<t.DeleteWebhookResponse>(
      "DELETE",
      `/apps/${encodeURIComponent(appID)}/webhook`,
      undefined,
      opts,
    );
  }

  private async doJSON<T>(
    method: string,
    relPath: string,
    query: URLSearchParams | undefined,
    opts: RequestOptions | undefined,
    body?: unknown,
  ): Promise<T> {
    let payload: string | undefined;
    if (body !== undefined && body !== null) {
      try {
        payload = JSON.stringify(body);
      } catch (err) {
        throw new Error(`marshal request: ${(err as Error).message}`);
      }
    }

    const headers: Record<string, string> = {
      Authorization: `${this.authScheme} ${this.token}`,
      "User-Agent": this.userAgent,
    };
    if (payload !== undefined) headers["Content-Type"] = "application/json";

    const signal = this.requestSignal(opts?.signal);
    const resp = await this.fetchImpl(this.urlFor(relPath, query), {
      method,
      headers,
      body: payload,
      signal,
    });

    const data = await resp.text();
    const envelope: Envelope<unknown> = { code: 0, msg: "", body: undefined };
    if (data.length > 0) {
      let parsed: unknown;
      try {
        parsed = JSON.parse(data);
      } catch (err) {
        throw new Error(`decode response: ${(err as Error).message}`);
      }
      if (parsed && typeof parsed === "object") {
        const env = parsed as Partial<Envelope<unknown>>;
        envelope.code = env.code ?? 0;
        envelope.msg = env.msg ?? "";
        envelope.body = env.body;
      }
    }

    if (resp.status < 200 || resp.status >= 300 || envelope.code !== 0) {
      throw new APIError(resp.status, envelope.code, envelope.msg, data);
    }

    if (envelope.body === undefined || envelope.body === null) return {} as T;
    return envelope.body as T;
  }

  private requestSignal(caller?: AbortSignal): AbortSignal | undefined {
    if (this.timeoutMs <= 0) return caller;
    const timeout = AbortSignal.timeout(this.timeoutMs);
    return caller ? AbortSignal.any([caller, timeout]) : timeout;
  }

  private urlFor(relPath: string, query: URLSearchParams | undefined): string {
    const u = new URL(this.baseURL.toString());
    const base = this.basePath.replace(/\/+$/, "");
    const rel = relPath.replace(/^\/+/, "");
    const joined = `${u.pathname}/${base}/${rel}`.replace(/\/{2,}/g, "/");
    u.pathname = joined.startsWith("/") ? joined : `/${joined}`;
    if (relPath.endsWith("/") && !u.pathname.endsWith("/")) u.pathname += "/";
    if (query) u.search = query.toString();
    return u.toString();
  }
}

export function newClient(baseURL: string, credential: string, options?: ClientOptions): Client {
  return new Client(baseURL, credential, "OpenAPI", options);
}

// newManagementClient authenticates management calls with a user Bearer JWT.
export function newManagementClient(baseURL: string, accessToken: string, options?: ClientOptions): Client {
  return new Client(baseURL, accessToken, "Bearer", options);
}
