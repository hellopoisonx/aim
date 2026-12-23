import { describe, expect, it } from "vitest"
import {
  EMPTY_PRESENCE_STATE,
  applyPresencePush,
  applyPresenceSnapshot,
  type PresenceState,
} from "@/lib/presence"

describe("presence ordering", () => {
  it("ignores a stale online push arriving after offline", () => {
    const offline: PresenceState = {
      statuses: { "42": "offline" },
      updatedAt: { "42": 2000 },
    }

    const next = applyPresencePush(offline, {
      user_id: "42",
      status: "online",
      updated_at: 1500,
    })

    expect(next).toBe(offline)
    expect(next.statuses["42"]).toBe("offline")
  })

  it("applies a newer offline push after online", () => {
    const online = applyPresencePush(EMPTY_PRESENCE_STATE, {
      user_id: "42",
      status: "online",
      updated_at: 1000,
    })
    const offline = applyPresencePush(online, {
      user_id: "42",
      status: "offline",
      updated_at: 2000,
    })

    expect(offline.statuses["42"]).toBe("offline")
    expect(offline.updatedAt["42"]).toBe(2000)
  })

  it("keeps the existing state for duplicate or older pushes", () => {
    const offline: PresenceState = {
      statuses: { "42": "offline" },
      updatedAt: { "42": 2000 },
    }

    expect(
      applyPresencePush(offline, {
        user_id: "42",
        status: "offline",
        updated_at: 2000,
      })
    ).toBe(offline)
  })

  it("lets a snapshot fill missing users but not overwrite a newer push", () => {
    const pushed: PresenceState = {
      statuses: { "42": "offline", "43": "online" },
      updatedAt: { "42": 5000, "43": 1000 },
    }

    const next = applyPresenceSnapshot(
      pushed,
      [
        { user_id: "42", status: "online", updated_at: 4000 },
        { user_id: "43", status: "offline", updated_at: 3000 },
        { user_id: "44", status: "online", updated_at: 2000 },
      ],
      1000
    )

    expect(next.statuses).toEqual({
      "42": "offline",
      "43": "offline",
      "44": "online",
    })
    expect(next.updatedAt["42"]).toBe(5000)
  })

  it("uses request start time to order snapshots without updated_at", () => {
    const pushed: PresenceState = {
      statuses: { "42": "offline" },
      updatedAt: { "42": 3000 },
    }

    const next = applyPresenceSnapshot(
      pushed,
      [{ user_id: "42", status: "online", updated_at: 0 }],
      2000
    )

    expect(next.statuses["42"]).toBe("offline")
  })
})
