import { describe, expect, it } from "vitest"
import {
  AckStatus,
  FrameType,
  decodePushMessagePayload,
  decodePushTimelineCursorPayload,
  decodeSendMessagePayload,
  decodeServerAckPayload,
  FRAME_BATCH_SUBPROTOCOL,
  decodeFrameBatch,
  decodeWsFrame,
  encodePushMessagePayload,
  encodePushTimelineCursorPayload,
  encodeFocusConversationPayload,
  encodeSendMessagePayload,
  encodeServerAckPayload,
  encodeWsFrame,
  isReplayableServerFrame,
} from "@/lib/proto"
import { parseApiJson, stringifyApiBody } from "@/lib/api"


describe("ws protobuf wire codec", () => {
  it("round-trips WsFrame with SendMessagePayload and 64-bit Snowflake IDs", () => {
    const payloadBytes = encodeSendMessagePayload({
      conversation_id: "245762623319052288",
      message_type: "text",
      content: "你好，AIM Web 端！",
      client_msg_id: "d1-8899-aabb",
      mentions: ["1001", "1002"],
    })

    const frameBytes = encodeWsFrame({
      type: FrameType.SEND_MESSAGE,
      seq: 42,
      payload: payloadBytes,
      timestamp: 1717056000123,
      traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
      ref_trace_id: "4bf92f3577b34da6a3ce929d0e0e4736",
    })

    const decodedFrame = decodeWsFrame(frameBytes)
    expect(decodedFrame.type).toBe(FrameType.SEND_MESSAGE)
    expect(decodedFrame.seq).toBe(42)
    expect(decodedFrame.timestamp).toBe(1717056000123)
    expect(decodedFrame.traceparent).toBe(
      "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
    )
    expect(decodedFrame.ref_trace_id).toBe("4bf92f3577b34da6a3ce929d0e0e4736")

    const decodedPayload = decodeSendMessagePayload(decodedFrame.payload)
    expect(decodedPayload).toEqual({
      conversation_id: "245762623319052288",
      message_type: "text",
      content: "你好，AIM Web 端！",
      client_msg_id: "d1-8899-aabb",
      mentions: ["1001", "1002"],
    })
  })

  it("round-trips PushMessagePayload and ServerAckPayload", () => {
    const pushBytes = encodePushMessagePayload({
      message_id: "245763041197559808",
      conversation_id: "245762623319052288",
      message_type: "image",
      content: '{"schema":"aim.attachment.v1","file_id":"att_1"}',
      sender_id: "245762623319052289",
      sent_at: 1717056099000,
      conversation_type: "group",
      client_msg_id: "d1-client-7",
      is_system: false,
      sender_info: {
        name: "Alice",
        email: "alice@example.com",
      },
      mentions: ["9"],
    })

    const decodedPush = decodePushMessagePayload(pushBytes)
    expect(decodedPush).toEqual({
      message_id: "245763041197559808",
      conversation_id: "245762623319052288",
      message_type: "image",
      content: '{"schema":"aim.attachment.v1","file_id":"att_1"}',
      sender_id: "245762623319052289",
      sent_at: 1717056099000,
      conversation_type: "group",
      client_msg_id: "d1-client-7",
      is_system: false,
      sender_info: {
        name: "Alice",
        email: "alice@example.com",
      },
      mentions: ["9"],
    })

    const ackBytes = encodeServerAckPayload({
      ack_seq: 12,
      client_msg_id: "d1-client-7",
      code: 0,
      msg: "ok",
      status: AckStatus.ACCEPTED,
      message_id: "245763041197559808",
    })
    expect(decodeServerAckPayload(ackBytes)).toEqual({
      ack_seq: 12,
      client_msg_id: "d1-client-7",
      code: 0,
      msg: "ok",
      status: AckStatus.ACCEPTED,
      message_id: "245763041197559808",
    })
  })

  it("round-trips PushTimelineCursorPayload and encodes FocusConversationPayload", () => {
    const cursorBytes = encodePushTimelineCursorPayload({
      conversation_id: "245762623319052288",
      timeline_cursor: 43,
      message_id: "245763041197559808",
      sender_id: "245762623319052289",
      message_type: "text",
      sent_at: 1717056099000,
      origin_trace_id: "4bf92f3577b34da6a3ce929d0e0e4736",
    })
    expect(decodePushTimelineCursorPayload(cursorBytes)).toEqual({
      conversation_id: "245762623319052288",
      timeline_cursor: 43,
      message_id: "245763041197559808",
      sender_id: "245762623319052289",
      message_type: "text",
      sent_at: 1717056099000,
      origin_trace_id: "4bf92f3577b34da6a3ce929d0e0e4736",
    })

    // FocusConversationPayload{conversation_id = 42} → field 1 varint 42.
    expect(
      Array.from(encodeFocusConversationPayload({ conversation_id: "42" }))
    ).toEqual([0x08, 42])
  })

  it("classifies replayable pending server frames per docs/ws.md", () => {
    expect(isReplayableServerFrame(FrameType.PUSH_MESSAGE)).toBe(true)
    expect(isReplayableServerFrame(FrameType.PUSH_NOTIFICATION)).toBe(true)
    expect(isReplayableServerFrame(FrameType.PUSH_FRIEND_APPLICATION)).toBe(true)
    expect(isReplayableServerFrame(FrameType.PUSH_READ_RECEIPT)).toBe(true)
    expect(isReplayableServerFrame(FrameType.PUSH_TIMELINE_CURSOR)).toBe(true)
    expect(isReplayableServerFrame(FrameType.PUSH_TYPING)).toBe(false)
    expect(isReplayableServerFrame(FrameType.PUSH_PRESENCE)).toBe(false)
    expect(isReplayableServerFrame(FrameType.SERVER_ACK)).toBe(false)
  })

  it("decodes a FRAME_BATCH envelope into its ordered inner frames", () => {
    expect(FrameType.FRAME_BATCH).toBe(111)
    expect(FRAME_BATCH_SUBPROTOCOL).toBe("aim.batch")
    // The envelope itself never counts as pending: only inner frames carry seq.
    expect(isReplayableServerFrame(FrameType.FRAME_BATCH)).toBe(false)

    const inner = [7, 8, 9].map((seq) =>
      encodeWsFrame({
        type: FrameType.PUSH_MESSAGE,
        seq,
        payload: encodePushMessagePayload({
          message_id: String(1000 + seq),
          conversation_id: "42",
          message_type: "text",
          content: `m${seq}`,
          sender_id: "1",
          sent_at: 1700000000000 + seq,
          conversation_type: "group",
          client_msg_id: `c${seq}`,
          is_system: false,
          sender_info: { name: "A", email: "a@example.com" },
          mentions: [],
        }),
        timestamp: 1700000000000 + seq,
        trace_id: `trace-${seq}`,
      })
    )
    // FrameBatch { repeated WsFrame frames = 1 } → tag 0x0A, varint length, bytes.
    const parts: number[] = []
    for (const bytes of inner) {
      expect(bytes.length).toBeLessThan(128)
      parts.push(0x0a, bytes.length, ...bytes)
    }
    const envelope = new Uint8Array(parts)

    const decoded = decodeFrameBatch(envelope)
    expect(decoded.map((f) => f.seq)).toEqual([7, 8, 9])
    expect(decoded.map((f) => f.trace_id)).toEqual(["trace-7", "trace-8", "trace-9"])
    expect(decoded.map((f) => decodePushMessagePayload(f.payload).content)).toEqual(["m7", "m8", "m9"])
    expect(decodeFrameBatch(new Uint8Array(0))).toEqual([])
  })


  it("preserves 64-bit Snowflake IDs across JSON parse and stringify", () => {
    const raw =
      '{"code":0,"msg":"ok","body":{"users":[{"id":245762623319052288,"nickname":"test-user1","email":"test-user@email.com","avatar":""}]}}'
    const parsed = parseApiJson<{
      code: number
      body: { users: Array<{ id: string; nickname: string }> }
    }>(raw)
    expect(parsed.body.users[0].id).toBe("245762623319052288")

    const bodyJson = stringifyApiBody({
      conversation_type: "direct",
      member_ids: ["245762623319052288", "245763041197559808"],
      user_id: "245762623319052288",
    })
    expect(bodyJson).toBe(
      '{"conversation_type":"direct","member_ids":[245762623319052288,245763041197559808],"user_id":245762623319052288}'
    )
  })
})
