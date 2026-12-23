import {
  Loader2Icon,
  MicIcon,
  MicOffIcon,
  PhoneIcon,
  PhoneOffIcon,
  VideoIcon,
  VideoOffIcon,
} from "lucide-react"
import {
  Room,
  RoomEvent,
  Track,
  type Participant,
  type TrackPublication,
} from "livekit-client"
import { useEffect, useRef, useState } from "react"
import { ConfirmDialog } from "@/components/confirm-dialog"
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { ApiError, aimApi } from "@/lib/api"
import type {
  ConversationItem,
  EntityId,
  MemberDetailItem,
  RtcCallItem,
} from "@/lib/types"
import { cn, initialsFromName } from "@/lib/utils"

type CallPhase = "loading" | "lobby" | "joining" | "in_call" | "error"

interface CallDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  conversation: ConversationItem | null
  currentUserId: EntityId
  currentUserName: string
}

interface CallTile {
  key: string
  identity: string
  name: string
  isLocal: boolean
  videoTrack: Track | null
  audioTrack: Track | null
  micEnabled: boolean
  speaking: boolean
}

function isCallNotFound(err: unknown): boolean {
  return err instanceof ApiError && (err.code === 40430 || err.status === 404)
}

function isCallAlreadyActive(err: unknown): boolean {
  return err instanceof ApiError && err.code === 40930
}

function rtcErrorMessage(err: unknown, fallback: string): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 40331:
        return "你不是该会话成员，无法进行通话"
      case 40332:
        return "无法操作其他设备的通话参与者"
      case 40333:
        return "只有通话发起者可以结束通话"
      case 40430:
        return "通话不存在或已结束"
      case 40431:
        return "通话参与者不存在"
      case 40930:
        return "当前会话已有进行中的通话"
      case 40931:
        return "通话尚未开始或已经结束"
      case 42900:
        return "操作过于频繁，请稍后再试"
      case 50000:
        return "通话服务暂时不可用，请稍后再试"
      default:
        return err.message || fallback
    }
  }
  return fallback
}

function statusLabel(status: string): string {
  switch (status) {
    case "starting":
      return "启动中"
    case "active":
      return "进行中"
    case "ended":
      return "已结束"
    case "failed":
      return "启动失败"
    default:
      return status || "未知"
  }
}

function firstTrack(
  participant: Participant,
  kind: Track.Kind
): Track | null {
  const publications: Map<string, TrackPublication> =
    participant.trackPublications
  for (const publication of publications.values()) {
    if (publication.kind === kind && publication.track) {
      return publication.track
    }
  }
  return null
}

function AttachedTrack({
  track,
  local,
}: {
  track: Track
  local: boolean
}) {
  const holderRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const holder = holderRef.current
    if (!holder) return
    const element = track.attach()
    element.autoplay = true
    if (element instanceof HTMLVideoElement) {
      element.playsInline = true
      element.muted = local
      element.className = "h-full w-full object-cover"
    } else {
      element.style.display = "none"
    }
    holder.appendChild(element)
    return () => {
      track.detach(element)
      element.remove()
    }
  }, [track, local])

  return <div ref={holderRef} className="absolute inset-0" />
}

export function CallDialog({
  open,
  onOpenChange,
  conversation,
  currentUserId,
  currentUserName,
}: CallDialogProps) {
  const conversationId = conversation?.conversation_id

  const [phase, setPhase] = useState<CallPhase>("lobby")
  const phaseRef = useRef<CallPhase>("lobby")
  const [call, setCall] = useState<RtcCallItem | null>(null)
  const callRef = useRef<RtcCallItem | null>(null)
  const [members, setMembers] = useState<MemberDetailItem[]>([])
  const [notice, setNotice] = useState<string | null>(null)
  const [errorText, setErrorText] = useState<string | null>(null)
  const [mediaError, setMediaError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const busyRef = useRef(false)
  const [confirmEndOpen, setConfirmEndOpen] = useState(false)
  const [, setRevision] = useState(0)

  const roomRef = useRef<Room | null>(null)
  const participantIdRef = useRef<EntityId | null>(null)
  const intentionalDisconnectRef = useRef(false)
  const attemptRef = useRef(0)

  function bumpRevision() {
    setRevision((value) => value + 1)
  }

  function changePhase(next: CallPhase) {
    phaseRef.current = next
    setPhase(next)
  }

  function changeCall(next: RtcCallItem | null) {
    callRef.current = next
    setCall(next)
  }

  function stopRoom() {
    const room = roomRef.current
    roomRef.current = null
    if (!room) return
    intentionalDisconnectRef.current = true
    room.removeAllListeners()
    room.disconnect()
  }

  function resolveMemberName(userId: EntityId): string {
    if (String(userId) === String(currentUserId)) {
      return currentUserName || "我"
    }
    const member = members.find((item) => item.user_id === userId)
    if (member?.name) return member.name
    if (member?.email) return member.email
    return `用户 #${userId}`
  }

  async function refreshCurrentCall(): Promise<void> {
    if (!conversationId) return
    const atRequest = phaseRef.current
    if (atRequest !== "lobby" && atRequest !== "in_call") return
    try {
      const current = await aimApi.getCurrentRtcCall(conversationId)
      if (phaseRef.current !== "lobby" && phaseRef.current !== "in_call") {
        return
      }
      changeCall(current)
    } catch (err) {
      if (!isCallNotFound(err)) return
      if (phaseRef.current === "in_call") {
        const participantId = participantIdRef.current
        const callId = callRef.current?.call_id
        participantIdRef.current = null
        stopRoom()
        if (callId && participantId) {
          void aimApi.leaveRtcCall(callId, participantId).catch(() => {})
        }
        changeCall(null)
        changePhase("lobby")
        setNotice("通话已结束")
      } else if (phaseRef.current === "lobby") {
        changeCall(null)
      }
    }
  }

  async function loadCurrentForRetry() {
    if (!conversationId) return
    setErrorText(null)
    changePhase("loading")
    try {
      const current = await aimApi.getCurrentRtcCall(conversationId)
      changeCall(current)
      changePhase("lobby")
    } catch (err) {
      if (isCallNotFound(err)) {
        changeCall(null)
        changePhase("lobby")
        return
      }
      setErrorText(rtcErrorMessage(err, "加载通话状态失败"))
      changePhase("error")
    }
  }

  // Initialise whenever the dialog opens or the conversation changes.
  useEffect(() => {
    if (!open || !conversationId) return
    let cancelled = false
    attemptRef.current += 1
    stopRoom()
    changeCall(null)
    setMembers([])
    setNotice(null)
    setErrorText(null)
    setMediaError(null)
    setConfirmEndOpen(false)
    changePhase("loading")

    aimApi
      .getConversationMembers(conversationId)
      .then((list) => {
        if (!cancelled) setMembers(list)
      })
      .catch(() => {})

    void (async () => {
      try {
        const current = await aimApi.getCurrentRtcCall(conversationId)
        if (cancelled) return
        changeCall(current)
        changePhase("lobby")
      } catch (err) {
        if (cancelled) return
        if (isCallNotFound(err)) {
          changeCall(null)
          changePhase("lobby")
          return
        }
        setErrorText(rtcErrorMessage(err, "加载通话状态失败"))
        changePhase("error")
      }
    })()

    return () => {
      cancelled = true
    }
    // conversationId suffices: opening/closing drives this lifecycle.
  }, [open, conversationId])

  // Poll current call so remote participants, endings and local participants
  // stay reasonably fresh even though RTC has no AIM WebSocket push yet.
  useEffect(() => {
    if (!open || !conversationId) return
    if (phase !== "lobby" && phase !== "in_call") return
    const timer = window.setInterval(() => {
      void refreshCurrentCall()
    }, 5000)
    return () => window.clearInterval(timer)
    // refreshCurrentCall reads refs; re-create the timer when phase changes.
  }, [open, conversationId, phase])

  // Parent may close the dialog (logout, conversation switch) while a call is
  // active; always release the room and tell the server we left.
  useEffect(() => {
    if (open) return
    attemptRef.current += 1
    busyRef.current = false
    setBusy(false)
    const participantId = participantIdRef.current
    const callId = callRef.current?.call_id
    if (!roomRef.current && !participantId) return
    participantIdRef.current = null
    stopRoom()
    if (callId && participantId) {
      void aimApi.leaveRtcCall(callId, participantId).catch(() => {})
    }
    changePhase("lobby")
  }, [open])

  // Unmount cleanup (logout or route teardown).
  useEffect(() => {
    return () => {
      attemptRef.current += 1
      const participantId = participantIdRef.current
      const callId = callRef.current?.call_id
      participantIdRef.current = null
      stopRoom()
      if (callId && participantId) {
        void aimApi.leaveRtcCall(callId, participantId).catch(() => {})
      }
    }
  }, [])

  function wireRoomEvents(room: Room) {
    const bump = () => {
      bumpRevision()
      void refreshCurrentCall()
    }
    const events = [
      RoomEvent.ParticipantConnected,
      RoomEvent.ParticipantDisconnected,
      RoomEvent.TrackSubscribed,
      RoomEvent.TrackUnsubscribed,
      RoomEvent.TrackMuted,
      RoomEvent.TrackUnmuted,
      RoomEvent.LocalTrackPublished,
      RoomEvent.LocalTrackUnpublished,
      RoomEvent.ActiveSpeakersChanged,
    ]
    for (const event of events) {
      room.on(event, bump)
    }
    room.on(RoomEvent.Disconnected, () => {
      if (intentionalDisconnectRef.current) return
      if (roomRef.current === room) roomRef.current = null
      bumpRevision()
      const participantId = participantIdRef.current
      const callId = callRef.current?.call_id
      participantIdRef.current = null
      if (callId && participantId) {
        void aimApi.leaveRtcCall(callId, participantId).catch(() => {})
      }
      if (phaseRef.current === "in_call") {
        changePhase("lobby")
        setNotice("与通话服务的连接已断开，可重新加入")
        void refreshCurrentCall()
      }
    })
  }

  async function handleJoin() {
    if (!conversationId || busyRef.current) return
    const attempt = ++attemptRef.current
    busyRef.current = true
    setBusy(true)
    setNotice(null)
    setErrorText(null)
    setMediaError(null)
    changePhase("joining")

    let joinedCallId: EntityId | null = null
    let joinedParticipantId: EntityId | null = null
    let createdRoom: Room | null = null

    try {
      let target = callRef.current
      if (!target || target.status === "ended" || target.status === "failed") {
        try {
          target = await aimApi.startRtcCall(conversationId)
        } catch (err) {
          if (!isCallAlreadyActive(err)) throw err
          target = await aimApi.getCurrentRtcCall(conversationId)
        }
        if (attempt !== attemptRef.current) return
        changeCall(target)
      }

      if (target.status !== "active") {
        changePhase("lobby")
        setNotice(
          target.status === "starting"
            ? "通话正在启动，请稍候..."
            : "当前通话不可加入"
        )
        return
      }

      const auth = await aimApi.joinRtcCall(target.call_id)
      joinedCallId = target.call_id
      joinedParticipantId = auth.participant_id
      if (attempt !== attemptRef.current) {
        if (joinedCallId && joinedParticipantId) {
          await aimApi
            .leaveRtcCall(joinedCallId, joinedParticipantId)
            .catch(() => {})
        }
        return
      }

      participantIdRef.current = auth.participant_id
      const room = new Room({ adaptiveStream: true, dynacast: true })
      createdRoom = room
      roomRef.current = room
      intentionalDisconnectRef.current = false
      wireRoomEvents(room)

      // The token is only held in this call's local variables and handed to
      // the LiveKit SDK; it is never persisted, logged or rendered.
      await room.connect(auth.livekit_url, auth.token)
      if (attempt !== attemptRef.current) {
        stopRoom()
        participantIdRef.current = null
        await aimApi
          .leaveRtcCall(target.call_id, auth.participant_id)
          .catch(() => {})
        return
      }

      const mediaErrors: string[] = []
      try {
        await room.localParticipant.setMicrophoneEnabled(true)
      } catch {
        mediaErrors.push("无法开启麦克风，请检查浏览器权限")
      }
      try {
        await room.localParticipant.setCameraEnabled(true)
      } catch {
        mediaErrors.push("无法开启摄像头，请检查浏览器权限")
      }
      if (attempt !== attemptRef.current) {
        stopRoom()
        participantIdRef.current = null
        await aimApi
          .leaveRtcCall(target.call_id, auth.participant_id)
          .catch(() => {})
        return
      }

      setMediaError(mediaErrors.length > 0 ? mediaErrors.join("；") : null)
      bumpRevision()
      changePhase("in_call")
      void refreshCurrentCall()
    } catch (err) {
      if (createdRoom) {
        if (roomRef.current === createdRoom) roomRef.current = null
        intentionalDisconnectRef.current = true
        createdRoom.removeAllListeners()
        createdRoom.disconnect()
      }
      if (joinedCallId && joinedParticipantId) {
        void aimApi
          .leaveRtcCall(joinedCallId, joinedParticipantId)
          .catch(() => {})
      }
      if (
        joinedParticipantId &&
        participantIdRef.current === joinedParticipantId
      ) {
        participantIdRef.current = null
      }
      if (attempt !== attemptRef.current) return
      if (isCallAlreadyActive(err)) {
        try {
          const current = await aimApi.getCurrentRtcCall(conversationId)
          changeCall(current)
        } catch {
          changeCall(null)
        }
        setNotice("当前会话已有进行中的通话，可直接加入")
      } else {
        setErrorText(rtcErrorMessage(err, "加入通话失败"))
      }
      changePhase("lobby")
    } finally {
      if (attempt === attemptRef.current) {
        busyRef.current = false
        setBusy(false)
      }
    }
  }

  async function handleLeave(closeAfter: boolean) {
    attemptRef.current += 1
    busyRef.current = true
    setBusy(true)
    const callId = callRef.current?.call_id
    const participantId = participantIdRef.current
    participantIdRef.current = null
    stopRoom()
    if (callId && participantId) {
      try {
        await aimApi.leaveRtcCall(callId, participantId)
      } catch {
        // Leaving is best-effort; the LiveKit room still disconnects locally.
      }
    }
    changePhase("lobby")
    setConfirmEndOpen(false)
    busyRef.current = false
    setBusy(false)
    if (closeAfter) onOpenChange(false)
  }

  function handleRequestClose() {
    if (phaseRef.current === "in_call" || phaseRef.current === "joining") {
      void handleLeave(true)
      return
    }
    onOpenChange(false)
  }

  async function handleConfirmEnd() {
    const callId = callRef.current?.call_id
    if (!callId || busyRef.current) return
    busyRef.current = true
    setBusy(true)
    setErrorText(null)
    try {
      await aimApi.endRtcCall(callId)
      attemptRef.current += 1
      participantIdRef.current = null
      stopRoom()
      changeCall(null)
      changePhase("lobby")
      setConfirmEndOpen(false)
      onOpenChange(false)
    } catch (err) {
      setConfirmEndOpen(false)
      setErrorText(rtcErrorMessage(err, "结束通话失败"))
    } finally {
      busyRef.current = false
      setBusy(false)
    }
  }

  async function toggleMicrophone() {
    const room = roomRef.current
    if (!room) return
    const next = !room.localParticipant.isMicrophoneEnabled
    try {
      await room.localParticipant.setMicrophoneEnabled(next)
      setMediaError(null)
    } catch {
      setMediaError(
        next ? "无法开启麦克风，请检查浏览器权限" : "无法关闭麦克风"
      )
    }
    bumpRevision()
  }

  async function toggleCamera() {
    const room = roomRef.current
    if (!room) return
    const next = !room.localParticipant.isCameraEnabled
    try {
      await room.localParticipant.setCameraEnabled(next)
      setMediaError(null)
    } catch {
      setMediaError(next ? "无法开启摄像头，请检查浏览器权限" : "无法关闭摄像头")
    }
    bumpRevision()
  }

  const room = roomRef.current
  const tiles: CallTile[] = []
  if (phase === "in_call" && room) {
    const toTile = (
      participant: Participant,
      name: string,
      isLocal: boolean
    ): CallTile => ({
      key: isLocal ? `local:${participant.identity}` : participant.identity,
      identity: participant.identity,
      name,
      isLocal,
      videoTrack: firstTrack(participant, Track.Kind.Video),
      audioTrack: firstTrack(participant, Track.Kind.Audio),
      micEnabled: participant.isMicrophoneEnabled,
      speaking: participant.isSpeaking,
    })
    tiles.push(
      toTile(
        room.localParticipant,
        `我${currentUserName ? ` (${currentUserName})` : ""}`,
        true
      )
    )
    let remoteIndex = 0
    for (const participant of room.remoteParticipants.values()) {
      remoteIndex += 1
      tiles.push(
        toTile(
          participant,
          participant.name || `参会者 ${remoteIndex}`,
          false
        )
      )
    }
  }

  const isInitiator =
    Boolean(call) && String(call?.created_by) === String(currentUserId)
  const joinedParticipants = (call?.participants ?? []).filter(
    (item) => item.status === "joined"
  )
  const joinedNames = joinedParticipants.map((item) =>
    resolveMemberName(item.user_id)
  )
  const conversationTitle =
    conversation?.name || `会话 #${conversationId ?? ""}`
  const micEnabled = room?.localParticipant.isMicrophoneEnabled ?? false
  const cameraEnabled = room?.localParticipant.isCameraEnabled ?? false

  return (
    <>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (next) onOpenChange(true)
          else handleRequestClose()
        }}
      >
        <DialogContent className="flex max-h-[calc(100dvh-2rem)] w-[calc(100vw-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl">
          <DialogHeader className="shrink-0 space-y-1 border-b px-5 py-4 text-left">
            <DialogTitle className="flex items-center gap-2 pr-8 text-base">
              <PhoneIcon className="size-4" />
              {phase === "in_call"
                ? `通话中 · ${conversationTitle}`
                : `音视频通话 · ${conversationTitle}`}
            </DialogTitle>
            <DialogDescription className="text-xs">
              {phase === "in_call"
                ? joinedNames.length > 0
                  ? `已加入：${joinedNames.join("、")}`
                  : "正在同步通话成员..."
                : "基于 LiveKit 的多人在线音视频通话，每个设备独立加入。"}
            </DialogDescription>
          </DialogHeader>

          {phase === "in_call" ? (
            <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-4">
              {mediaError ? (
                <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
                  {mediaError}
                </div>
              ) : null}
              {errorText ? (
                <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {errorText}
                </div>
              ) : null}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                {tiles.map((tile) => (
                  <div
                    key={tile.key}
                    className={cn(
                      "relative aspect-video overflow-hidden rounded-lg border bg-zinc-900",
                      tile.speaking && "ring-2 ring-emerald-500"
                    )}
                  >
                    {tile.videoTrack ? (
                      <AttachedTrack track={tile.videoTrack} local={tile.isLocal} />
                    ) : (
                      <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 text-zinc-300">
                        <Avatar className="size-12 border border-white/20">
                          <AvatarFallback>
                            {initialsFromName(tile.name, "U")}
                          </AvatarFallback>
                        </Avatar>
                        <span className="text-[11px] text-zinc-400">
                          {tile.isLocal ? "摄像头已关闭" : "未开启摄像头"}
                        </span>
                      </div>
                    )}
                    {!tile.isLocal && tile.audioTrack ? (
                      <AttachedTrack track={tile.audioTrack} local={false} />
                    ) : null}
                    <div className="absolute inset-x-0 bottom-0 flex items-center justify-between gap-2 bg-gradient-to-t from-black/70 to-transparent p-2">
                      <span className="truncate text-xs text-white">
                        {tile.name}
                      </span>
                      <span className="shrink-0 text-white/80">
                        {tile.micEnabled ? (
                          <MicIcon className="size-3.5" />
                        ) : (
                          <MicOffIcon className="size-3.5 text-red-400" />
                        )}
                      </span>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          ) : (
            <div className="min-h-0 flex-1 overflow-y-auto px-6 py-6">
              <div className="mx-auto flex max-w-lg flex-col items-center gap-4 text-center">
                <Avatar className="size-16 border">
                  <AvatarImage src={conversation?.avatar} />
                  <AvatarFallback>
                    {initialsFromName(conversationTitle, "C")}
                  </AvatarFallback>
                </Avatar>

                {notice ? (
                  <div className="w-full rounded-md border border-primary/20 bg-primary/10 px-3 py-2 text-xs text-primary">
                    {notice}
                  </div>
                ) : null}
                {errorText ? (
                  <div className="w-full rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                    {errorText}
                  </div>
                ) : null}

                {phase === "loading" ? (
                  <div className="flex items-center gap-2 py-6 text-xs text-muted-foreground">
                    <Loader2Icon className="size-4 animate-spin" />
                    正在加载通话状态...
                  </div>
                ) : phase === "joining" ? (
                  <div className="flex items-center gap-2 py-6 text-xs text-muted-foreground">
                    <Loader2Icon className="size-4 animate-spin" />
                    正在连接 LiveKit 并申请麦克风/摄像头...
                  </div>
                ) : phase === "error" ? (
                  <p className="text-xs text-muted-foreground">
                    请检查网络或稍后重试，也可以直接关闭弹窗。
                  </p>
                ) : call ? (
                  <div className="w-full space-y-2 rounded-lg border p-4 text-left">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-sm font-medium">当前通话</span>
                      <Badge
                        variant={
                          call.status === "active" ? "default" : "secondary"
                        }
                        className="text-[10px]"
                      >
                        {statusLabel(call.status)}
                      </Badge>
                    </div>
                    <div className="text-xs text-muted-foreground">
                      发起人：{resolveMemberName(call.created_by)}
                    </div>
                    <div className="text-xs text-muted-foreground">
                      已加入 {joinedParticipants.length} 人
                      {joinedNames.length > 0
                        ? `（${joinedNames.join("、")}）`
                        : ""}
                      {" · "}上限 {call.max_participants} 人
                    </div>
                  </div>
                ) : (
                  <div className="space-y-1">
                    <div className="text-sm font-medium">当前没有进行中的通话</div>
                    <p className="text-xs text-muted-foreground">
                      发起后会话成员可加入，每个设备独立连接、互不踢线。
                    </p>
                  </div>
                )}
              </div>
            </div>
          )}

          <DialogFooter className="shrink-0 flex-wrap border-t bg-muted/20 px-5 py-3">
            {phase === "in_call" ? (
              <>
                <Button
                  type="button"
                  variant={micEnabled ? "outline" : "destructive"}
                  size="sm"
                  onClick={() => void toggleMicrophone()}
                >
                  {micEnabled ? (
                    <MicIcon className="size-4" />
                  ) : (
                    <MicOffIcon className="size-4" />
                  )}
                  {micEnabled ? "静音" : "取消静音"}
                </Button>
                <Button
                  type="button"
                  variant={cameraEnabled ? "outline" : "destructive"}
                  size="sm"
                  onClick={() => void toggleCamera()}
                >
                  {cameraEnabled ? (
                    <VideoIcon className="size-4" />
                  ) : (
                    <VideoOffIcon className="size-4" />
                  )}
                  {cameraEnabled ? "关闭摄像头" : "开启摄像头"}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={busy}
                  onClick={() => void handleLeave(true)}
                >
                  <PhoneOffIcon className="size-4" />
                  离开通话
                </Button>
                {isInitiator ? (
                  <Button
                    type="button"
                    variant="destructive"
                    size="sm"
                    disabled={busy}
                    onClick={() => setConfirmEndOpen(true)}
                  >
                    结束通话
                  </Button>
                ) : null}
              </>
            ) : phase === "loading" || phase === "joining" ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={handleRequestClose}
              >
                取消
              </Button>
            ) : phase === "error" ? (
              <>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => onOpenChange(false)}
                >
                  关闭
                </Button>
                <Button
                  type="button"
                  size="sm"
                  onClick={() => void loadCurrentForRetry()}
                >
                  重试
                </Button>
              </>
            ) : call && call.status === "active" ? (
              <>
                {isInitiator ? (
                  <Button
                    type="button"
                    variant="destructive"
                    size="sm"
                    disabled={busy}
                    onClick={() => setConfirmEndOpen(true)}
                  >
                    结束通话
                  </Button>
                ) : null}
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => onOpenChange(false)}
                >
                  取消
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy}
                  onClick={() => void handleJoin()}
                >
                  <PhoneIcon className="size-4" />
                  加入通话
                </Button>
              </>
            ) : call && call.status === "starting" ? (
              <>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => onOpenChange(false)}
                >
                  取消
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled
                >
                  <Loader2Icon className="size-4 animate-spin" />
                  等待通话就绪...
                </Button>
              </>
            ) : (
              <>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => onOpenChange(false)}
                >
                  取消
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy}
                  onClick={() => void handleJoin()}
                >
                  <PhoneIcon className="size-4" />
                  发起通话
                </Button>
              </>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={confirmEndOpen}
        title="结束当前通话？"
        description="结束通话会让房间内所有参与者离开，且无法恢复。"
        confirmText="结束通话"
        destructive
        busy={busy}
        onConfirm={() => void handleConfirmEnd()}
        onCancel={() => setConfirmEndOpen(false)}
      />
    </>
  )
}
