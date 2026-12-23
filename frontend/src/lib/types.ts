export type EntityId = string

export interface SenderInfo {
  name: string
  email: string
}

export interface UserInfo {
  id: EntityId
  email: string
  status: number
  nickname: string
  avatar: string
  created_at: number
  updated_at: number
}

export interface UserListItem {
  id: EntityId
  nickname: string
  email: string
  avatar: string
}

export interface FriendTagItem {
  id: EntityId
  user_id: EntityId
  name: string
  created_at: number
  updated_at: number
}

export interface FriendshipItem {
  user_id: EntityId
  friend_id: EntityId
  status: string
  created_at: number
  updated_at: number
  name?: string
  email?: string
  avatar?: string
  tags?: FriendTagItem[]
}

export interface MessageReadDetailItem {
  user_id: EntityId
  is_read: boolean
  last_read_message_id: EntityId
  updated_at: number
  email: string
  avatar: string
  name: string
}

export interface ReadStateItem {
  user_id: EntityId
  last_read_message_id: EntityId
  updated_at: number
  email?: string
  avatar?: string
  name?: string
}

export interface MessageItem {
  id: EntityId
  seq: number
  conversation_id: EntityId
  sender_id: EntityId
  sender_info: SenderInfo
  message_type: string
  content: string
  client_msg_id: string
  created_at: number
  is_system?: boolean
  mentions?: string[]
  read_details: MessageReadDetailItem[]
}

export type LocalDeliveryStatus = "received" | "sending" | "sent" | "failed"

export interface ChatMessage extends MessageItem {
  local_status: LocalDeliveryStatus
  error_msg?: string
}

export interface ConversationItem {
  conversation_id: EntityId
  conversation_type: "direct" | "group" | string
  is_active: boolean
  created_at: number
  member_ids: EntityId[]
  name: string
  avatar: string
  creator_id: EntityId
  timeline_cursor: number
}

export interface MemberDetailItem {
  user_id: EntityId
  email: string
  avatar: string
  role: "owner" | "admin" | "member" | string
  joined_at: number
  name?: string
}

export interface PresenceItem {
  user_id: EntityId
  status: "online" | "offline" | string
  updated_at: number
  name?: string
}

export interface InitAttachmentUploadRequest {
  conversation_id: EntityId
  kind: "image" | "video" | "audio" | "file"
  original_name: string
  mime: string
  size: number
  sha256?: string
}

export interface InitAttachmentUploadResponse {
  file_id: string
  bucket: string
  object_key: string
  upload_url: string
  upload_method: string
  headers?: Record<string, string>
  expires_at: number
}

export interface AttachmentFileInfo {
  file_id: string
  owner_id: EntityId
  conversation_id: EntityId
  kind: "image" | "video" | "audio" | "file" | string
  original_name: string
  mime: string
  size: number
  sha256?: string
  status: string
  parse_status: string
  bucket: string
  object_key: string
  thumbnail_object_key?: string
  duration_ms?: number
  width?: number
  height?: number
  metadata?: Record<string, unknown>
}

export interface DownloadAttachmentResponse {
  url: string
  headers?: Record<string, string>
  expires_at: number
}

export interface AttachmentContentV1 {
  schema: "aim.attachment.v1"
  file_id: string
  kind: "image" | "video" | "audio" | "file" | string
  original: {
    name: string
    mime: string
    size: number
    sha256?: string
  }
  thumbnail_file_id?: string
  parse_status?: string
  duration_ms?: number
  width?: number
  height?: number
  metadata?: Record<string, unknown>
}

export interface SystemMessageEvent {
  event: string
  operator_id?: EntityId
  /** User ids named by the event, as stored by the backend (`target_ids`). */
  target_ids?: EntityId[]
  /** Optional display names, aligned with `target_ids` by index. */
  target_names?: string[]
  /** Legacy alias kept for payloads written before `target_ids`. */
  target_user_ids?: EntityId[]
  name?: string
  avatar?: string
}
export interface SearchHitItem {
  source_type: "user" | "friend" | "conversation" | "message" | "friend_application" | string
  source_id: string
  user_id: EntityId
  friend_id: EntityId
  conversation_id: EntityId
  message_id: EntityId
  source_created_at: number
  source_updated_at: number
}

export interface SearchResponse {
  hits: SearchHitItem[]
  next_cursor_created_at: number
  next_cursor_id: EntityId
  has_more: boolean
}

export interface AuthSession {
  userId: EntityId
  accessToken: string
  refreshToken: string
  expiresAt: number
  deviceId: string
  email?: string
}

export interface SystemNotificationItem {
  id: string
  notification_type: string
  title: string
  body: string
  related_id: EntityId
  received_at: number
}

export interface RtcParticipantItem {
  participant_id: EntityId
  user_id: EntityId
  status: "joining" | "joined" | "left" | string
  joined_at: number
  left_at?: number
}

export interface RtcCallItem {
  call_id: EntityId
  conversation_id: EntityId
  room_name: string
  created_by: EntityId
  status: "starting" | "active" | "ended" | "failed" | string
  created_at: number
  started_at: number
  ended_at: number
  ended_reason: string
  max_participants: number
  participants: RtcParticipantItem[]
}

export interface RtcJoinCallResponse {
  call_id: EntityId
  participant_id: EntityId
  livekit_url: string
  room_name: string
  token: string
  expires_at: number
}

export interface RtcLeaveCallResponse {
  call_id: EntityId
  participant_id: EntityId
  left_at: number
}

export interface RtcEndCallResponse {
  call_id: EntityId
  status: string
  ended_at: number
  ended_reason: string
}
