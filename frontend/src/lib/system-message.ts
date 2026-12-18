import type { EntityId, SystemMessageEvent } from "@/lib/types"

/**
 * Group system messages are stored as a JSON payload produced by the backend
 * (`{"event":"member_joined","operator_id":1,"target_ids":[2,3]}`).
 *
 * The payload is parsed with a regex based reader instead of `JSON.parse`
 * because snowflake ids exceed the safe integer range: `JSON.parse` would
 * silently round `259225724861288448` before any reviver could convert it to a
 * string.
 */

const EVENT_RE = /"event"\s*:\s*"([^"]*)"/
const OPERATOR_RE = /"operator_id"\s*:\s*"?(-?\d+)"?/
const NAME_RE = /"name"\s*:\s*"([^"]*)"/

function extractIdArray(raw: string, key: string): EntityId[] {
  const match = new RegExp(`"${key}"\\s*:\\s*\\[([^\\]]*)\\]`).exec(raw)
  if (!match) return []
  return Array.from(match[1].matchAll(/\d+/g)).map((item) => item[0])
}

function extractStringArray(raw: string, key: string): string[] {
  const match = new RegExp(`"${key}"\\s*:\\s*\\[([^\\]]*)\\]`).exec(raw)
  if (!match) return []
  return Array.from(match[1].matchAll(/"([^"]*)"/g)).map((item) => item[1])
}

export function parseSystemEvent(raw: string): SystemMessageEvent | null {
  if (!raw) return null
  const trimmed = raw.trim()
  if (!trimmed.startsWith("{")) return null

  const event = EVENT_RE.exec(trimmed)?.[1]
  if (!event) return null

  const operatorMatch = OPERATOR_RE.exec(trimmed)
  const targetIds = [
    ...extractIdArray(trimmed, "target_ids"),
    ...extractIdArray(trimmed, "target_user_ids"),
  ]
  const targetNames = extractStringArray(trimmed, "target_names")

  return {
    event,
    operator_id: operatorMatch?.[1],
    target_ids: targetIds.length > 0 ? targetIds : undefined,
    target_names: targetNames.length > 0 ? targetNames : undefined,
    name: NAME_RE.exec(trimmed)?.[1],
  }
}

export type SystemMessageNameResolver = (id: EntityId) => string | undefined

export interface SystemMessageFormatOptions {
  /** Resolves a user id to a display name, e.g. a group member nickname. */
  resolveName?: SystemMessageNameResolver
  /** Fallback group name, used when the event does not carry the new name. */
  groupName?: string
}

export const SYSTEM_MESSAGE_EVENTS = [
  "member_joined",
  "member_left",
  "member_removed",
  "group_renamed",
  "group_avatar_changed",
  "group_dismissed",
] as const

export type SystemMessageEventType = (typeof SYSTEM_MESSAGE_EVENTS)[number]

export function isMembershipSystemEvent(event?: string): boolean {
  return (
    event === "member_joined" ||
    event === "member_removed" ||
    event === "member_left"
  )
}

/**
 * Renders a group system message payload as readable text. Unknown payloads
 * fall back to a generic label instead of leaking the raw JSON to the user.
 */
export function formatSystemMessage(
  raw: string,
  options: SystemMessageFormatOptions = {}
): string {
  const trimmed = (raw ?? "").trim()
  if (!trimmed) return ""

  const event = parseSystemEvent(trimmed)
  if (!event) return trimmed

  const resolveName = options.resolveName
  const nameOf = (id?: EntityId): string => {
    if (!id || id === "0") return ""
    const resolved = resolveName?.(id)
    return resolved && resolved.trim() ? resolved : `#${id}`
  }

  const operator = nameOf(event.operator_id)
  const targets = (event.target_ids ?? []).map(
    (id, index) => event.target_names?.[index] || nameOf(id)
  )
  const targetText = targets.join("、")

  switch (event.event) {
    case "member_joined":
      return targetText
        ? `${operator} 邀请 ${targetText} 加入了群聊`
        : `${operator} 加入了群聊`
    case "member_left":
      return `${operator} 退出了群聊`
    case "member_removed":
      return targetText
        ? `${operator} 将 ${targetText} 移出了群聊`
        : `${operator} 移出了群聊`
    case "group_renamed": {
      const name = event.name || options.groupName
      return name ? `群名称已更新为「${name}」` : "群名称已更新"
    }
    case "group_avatar_changed":
      return "群头像已更新"
    case "group_dismissed":
      return "该群聊已被群主解散"
    default:
      return "系统消息"
  }
}
