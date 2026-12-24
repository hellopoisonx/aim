// TypeScript port of openapi_sdk/types.go. Wire fields stay snake_case to match JSON.

export const KindService = "service";
export const KindBot = "bot";

export const ScopeConversationList = "conversation.list";
export const ScopeConversationHistory = "conversation.history";
export const ScopeConversationMembers = "conversation.members";
export const ScopeMessageSend = "message.send";
export const ScopeReceiptRead = "receipt.read";
export const ScopeReceiptWrite = "receipt.write";
export const ScopeAttachmentDownload = "attachment.download";
export const ScopeWebhookManage = "webhook.manage";
export const ScopeWebhookSubscribe = "webhook.subscribe";

export interface App {
  app_id: string;
  shadow_user_id: string;
  owner_user_id: string;
  kind: string;
  name: string;
  nickname: string;
  avatar: string;
  description: string;
  status: string;
  created_at: number;
  updated_at: number;
}

export interface CreateAppRequest {
  kind?: string;
  name: string;
  nickname?: string;
  avatar?: string;
  description?: string;
}
export interface CreateAppResponse {
  app: App;
}
export interface ListAppsResponse {
  apps: App[];
}
export interface GetAppResponse {
  app: App;
}
export interface UpdateAppRequest {
  name: string;
  nickname?: string;
  avatar?: string;
  description?: string;
}
export interface UpdateAppResponse {
  app: App;
}
export interface AppActionResponse {
  app: App;
}
export interface DeleteAppResponse {
  deleted: boolean;
}

export interface Credential {
  credential_id: string;
  app_id: string;
  name: string;
  scopes: string[];
  status: string;
  expires_at?: number;
  revoked_at?: number;
  created_at: number;
}
export interface CreateCredentialRequest {
  name?: string;
  scopes?: string[];
  expires_at?: number;
}
export interface CreateCredentialResponse {
  credential: Credential;
  plaintext_secret: string;
}
export interface ListCredentialsResponse {
  credentials: Credential[];
}
export interface RotateCredentialResponse {
  credential: Credential;
  plaintext_secret: string;
}
export interface RevokeCredentialResponse {
  revoked: boolean;
}

export interface Installation {
  app_id: string;
  conversation_id: string;
  installer_id: string;
  status: string;
  installed_at: number;
  revoked_at?: number;
  last_error?: string;
}
export interface InstallAppResponse {
  installation: Installation;
}
export interface ListInstallationsResponse {
  installations: Installation[];
}
export interface UninstallAppResponse {
  uninstalled: boolean;
}
export interface CreateDirectConversationResponse {
  conversation: Conversation;
}

export interface PolicyCondition {
  attribute: string;
  operator: string;
  value: string;
}
export interface PolicyRule {
  subject?: string;
  resource: string;
  action: string;
  effect: string;
  priority?: number;
  conditions?: PolicyCondition[];
}
export interface GetPoliciesResponse {
  app_id: string;
  rules: PolicyRule[];
}
export interface SetPoliciesResponse {
  app_id: string;
  rules: PolicyRule[];
}

export interface Me {
  app_id: string;
  shadow_user_id: string;
  kind: string;
  name: string;
  nickname: string;
  avatar: string;
  status: string;
  scopes: string[];
}
export interface GetMeResponse {
  app: Me;
}

export interface Conversation {
  conversation_id: string;
  conversation_type: string;
  name: string;
  avatar: string;
  created_at: number;
}
export interface ListConversationsResponse {
  conversations: Conversation[];
}
export interface SendMessageRequest {
  conversation_id: string;
  message_type: string;
  content: string;
  client_msg_id: string;
  mentions?: string[];
}
export interface SendMessageResponse {
  message_id: string;
  client_msg_id: string;
  accepted_at: number;
}
export interface SenderInfo {
  name: string;
  email: string;
}
export interface MessageReadDetail {
  user_id: string;
  is_read: boolean;
  last_read_message_id: string;
  updated_at: number;
  email: string;
  avatar: string;
  name?: string;
}
export interface Message {
  id: string;
  conversation_id: string;
  sender_id: string;
  sender_info: SenderInfo;
  message_type: string;
  content: string;
  client_msg_id: string;
  created_at: number;
  is_system?: boolean;
  mentions?: string[];
  read_details: MessageReadDetail[];
}
export interface ReadState {
  user_id: string;
  last_read_message_id: string;
  updated_at: number;
  email?: string;
  avatar?: string;
  name?: string;
}
export interface GetConversationHistoryRequest {
  cursorCreatedAt?: number;
  cursorId?: string;
  limit?: number;
}
export interface GetConversationHistoryResponse {
  messages: Message[];
  next_cursor_created_at: number;
  next_cursor_id: string;
  has_more: boolean;
  read_states: ReadState[];
}
export interface GetConversationMessagesRequest {
  cursorId?: string;
  direction?: "forward" | "backward";
  limit?: number;
}
export interface GetConversationMessagesResponse {
  messages: Message[];
  next_cursor_id: string;
  has_more: boolean;
}
export interface Member {
  user_id: string;
  email: string;
  avatar: string;
  role: string;
  joined_at: number;
  name?: string;
}
export interface GetConversationMembersResponse {
  members: Member[];
}
export interface MarkReadRequest {
  last_read_message_id: string;
}
export interface MarkReadResponse {
  read_state: ReadState;
}
export interface ListReadStatesResponse {
  read_states: ReadState[];
}
export interface DownloadAttachmentResponse {
  url: string;
  headers?: Record<string, string>;
  expires_at: number;
}
export interface WebhookConfig {
  url: string;
  events: string[];
  enabled: boolean;
  updated_at: number;
}
export interface GetWebhookResponse {
  configured: boolean;
  webhook: WebhookConfig;
}
export interface SetWebhookRequest {
  url: string;
  events?: string[];
  enabled?: boolean;
  secret?: string;
  rotate_secret?: boolean;
}
export interface SetWebhookResponse {
  webhook: WebhookConfig;
  plaintext_secret?: string;
}
export interface DeleteWebhookResponse {
  deleted: boolean;
}
