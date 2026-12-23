import type { PushPresencePayload } from "@/lib/proto"
import type { EntityId, PresenceItem } from "@/lib/types"

export interface PresenceState {
  statuses: Record<EntityId, string>
  updatedAt: Record<EntityId, number>
}

export const EMPTY_PRESENCE_STATE: PresenceState = {
  statuses: {},
  updatedAt: {},
}

function normalizeUpdatedAt(value: unknown): number {
  const parsed = Number(value ?? 0)
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0
}

/**
 * Applies a pushed presence change unless a newer state was already applied.
 * Presence events travel asynchronously and can arrive out of order, so the
 * server timestamp (updated_at) decides which event is authoritative.
 */
export function applyPresencePush(
  state: PresenceState,
  payload: Pick<PushPresencePayload, "user_id" | "status" | "updated_at">
): PresenceState {
  const userId = String(payload.user_id)
  const incomingAt = normalizeUpdatedAt(payload.updated_at)
  const currentAt = state.updatedAt[userId] ?? 0
  if (incomingAt > 0 && currentAt > 0 && incomingAt < currentAt) {
    return state
  }

  const nextAt = Math.max(currentAt, incomingAt)
  if (state.statuses[userId] === payload.status && currentAt === nextAt) {
    return state
  }

  return {
    statuses: { ...state.statuses, [userId]: payload.status },
    updatedAt: { ...state.updatedAt, [userId]: nextAt },
  }
}

/**
 * Replaces the presence snapshot with the REST result while keeping any push
 * that is newer than the snapshot. Items without a server timestamp fall back
 * to fallbackAt (request start time), so pushes received while the snapshot
 * request was in flight still win.
 */
export function applyPresenceSnapshot(
  state: PresenceState,
  items: PresenceItem[],
  fallbackAt = 0
): PresenceState {
  const next: PresenceState = { statuses: {}, updatedAt: {} }
  const fallback = normalizeUpdatedAt(fallbackAt)

  for (const item of items) {
    const userId = String(item.user_id)
    const incomingAt = normalizeUpdatedAt(item.updated_at) || fallback
    const currentAt = state.updatedAt[userId] ?? 0
    const currentStatus = state.statuses[userId]

    if (currentStatus !== undefined && currentAt > incomingAt) {
      next.statuses[userId] = currentStatus
      next.updatedAt[userId] = currentAt
    } else {
      next.statuses[userId] = item.status
      next.updatedAt[userId] = Math.max(currentAt, incomingAt)
    }
  }

  return next
}
