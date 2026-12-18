import { describe, expect, it } from "vitest"
import {
  formatSystemMessage,
  isMembershipSystemEvent,
  parseSystemEvent,
} from "@/lib/system-message"

describe("parseSystemEvent", () => {
  it("reads the fields the backend writes", () => {
    const event = parseSystemEvent(
      '{"event":"member_joined","operator_id":259225724861288448,"target_ids":[259225724861288449],"target_names":null}'
    )
    expect(event?.event).toBe("member_joined")
    expect(event?.operator_id).toBe("259225724861288448")
    expect(event?.target_ids).toEqual(["259225724861288449"])
  })

  it("keeps snowflake ids exact instead of rounding them", () => {
    const event = parseSystemEvent(
      '{"event":"member_removed","operator_id":"259225724861288448","target_ids":["259225724861288449"]}'
    )
    expect(event?.operator_id).toBe("259225724861288448")
    expect(event?.target_ids?.[0]).toBe("259225724861288449")
  })

  it("returns null for plain text", () => {
    expect(parseSystemEvent("hello")).toBeNull()
  })
})

describe("formatSystemMessage", () => {
  const names: Record<string, string> = {
    "1": "张三",
    "2": "李四",
  }

  it("renders member_joined with resolved names", () => {
    const text = formatSystemMessage(
      '{"event":"member_joined","operator_id":1,"target_ids":[2]}',
      { resolveName: (id) => names[id] }
    )
    expect(text).toBe("张三 邀请 李四 加入了群聊")
  })

  it("renders member_removed with resolved names", () => {
    const text = formatSystemMessage(
      '{"event":"member_removed","operator_id":1,"target_ids":[2]}',
      { resolveName: (id) => names[id] }
    )
    expect(text).toBe("张三 将 李四 移出了群聊")
  })

  it("renders member_left", () => {
    const text = formatSystemMessage(
      '{"event":"member_left","operator_id":2}',
      { resolveName: (id) => names[id] }
    )
    expect(text).toBe("李四 退出了群聊")
  })

  it("falls back to the raw id when the name is unknown", () => {
    const text = formatSystemMessage(
      '{"event":"member_joined","operator_id":1,"target_ids":[999]}',
      { resolveName: (id) => names[id] }
    )
    expect(text).toBe("张三 邀请 #999 加入了群聊")
  })

  it("renders the renamed group", () => {
    expect(
      formatSystemMessage('{"event":"group_renamed","name":"新群名"}')
    ).toBe("群名称已更新为「新群名」")
  })

  it("uses the conversation name when the event carries none", () => {
    expect(
      formatSystemMessage('{"event":"group_renamed"}', { groupName: "旧群名" })
    ).toBe("群名称已更新为「旧群名」")
  })

  it("never leaks the raw JSON payload", () => {
    const text = formatSystemMessage(
      '{"event":"group_dismissed","operator_id":1,"target_ids":[]}'
    )
    expect(text).toBe("该群聊已被群主解散")
    expect(text).not.toContain("{")
  })

  it("uses a generic label for unknown events", () => {
    expect(formatSystemMessage('{"event":"something_new"}')).toBe("系统消息")
  })

  it("keeps plain text messages untouched", () => {
    expect(formatSystemMessage("普通消息")).toBe("普通消息")
  })
})

describe("isMembershipSystemEvent", () => {
  it("detects the events that change the member list", () => {
    expect(isMembershipSystemEvent("member_joined")).toBe(true)
    expect(isMembershipSystemEvent("member_removed")).toBe(true)
    expect(isMembershipSystemEvent("member_left")).toBe(true)
    expect(isMembershipSystemEvent("group_renamed")).toBe(false)
  })
})
