import {
  FileTextIcon,
  MessageSquareIcon,
  SearchIcon,
  UserPlusIcon,
  UsersIcon,
} from "lucide-react"
import { type SyntheticEvent, useEffect, useMemo, useState } from "react"
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { aimApi } from "@/lib/api"
import type {
  ConversationItem,
  EntityId,
  FriendshipItem,
  SearchHitItem,
  SearchResponse,
  UserInfo,
} from "@/lib/types"
import { formatTimestamp, hasId, initialsFromName } from "@/lib/utils"

interface SearchDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  scopedConversation?: ConversationItem | null
  currentUserId: EntityId
  friends: FriendshipItem[]
  conversations: ConversationItem[]
  onSelectConversation: (conversationId: EntityId, messageId?: EntityId) => void
  onStartDirectChat: (targetUserId: EntityId, name?: string) => Promise<void>
  onFriendRequested: () => void
  onOpenApplications: () => void
}

type SearchScope =
  | "all"
  | "messages"
  | "conversations"
  | "friends"
  | "users"
  | "friend_applications"

function userKey(id: EntityId): string {
  return String(id)
}

export function SearchDialog({
  open,
  onOpenChange,
  scopedConversation,
  currentUserId,
  friends,
  conversations,
  onSelectConversation,
  onStartDirectChat,
  onFriendRequested,
  onOpenApplications,
}: SearchDialogProps) {
  const [query, setQuery] = useState("")
  const [scope, setScope] = useState<SearchScope>(
    scopedConversation ? "messages" : "all"
  )
  const [onlyCurrentConv, setOnlyCurrentConv] = useState(
    Boolean(scopedConversation)
  )
  const [results, setResults] = useState<SearchResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)
  const [addingUserId, setAddingUserId] = useState<EntityId | null>(null)
  const [userProfiles, setUserProfiles] = useState<Record<string, UserInfo>>({})

  const friendIds = useMemo(() => {
    const ids = new Set<string>()
    for (const friend of friends) {
      const peerId =
        friend.user_id === currentUserId ? friend.friend_id : friend.user_id
      ids.add(userKey(peerId))
    }
    return ids
  }, [friends, currentUserId])

  const conversationById = useMemo(() => {
    const map = new Map<string, ConversationItem>()
    for (const conversation of conversations) {
      map.set(userKey(conversation.conversation_id), conversation)
    }
    return map
  }, [conversations])

  const friendByPeerId = useMemo(() => {
    const map = new Map<string, FriendshipItem>()
    for (const friend of friends) {
      const peerId =
        friend.user_id === currentUserId ? friend.friend_id : friend.user_id
      map.set(userKey(peerId), friend)
    }
    return map
  }, [friends, currentUserId])

  const hits = results?.hits ?? []
  const userHits = hits.filter((hit) => hit.source_type === "user")
  const friendHits = hits.filter((hit) => hit.source_type === "friend")
  const conversationHits = hits.filter(
    (hit) => hit.source_type === "conversation"
  )
  const messageHits = hits.filter((hit) => hit.source_type === "message")
  const applicationHits = hits.filter(
    (hit) => hit.source_type === "friend_application"
  )

  useEffect(() => {
    if (!open || hits.length === 0) return
    const idsToFetch = new Set<string>()
    const consider = (id: EntityId) => {
      if (!hasId(id) || userKey(id) === userKey(currentUserId)) return
      const key = userKey(id)
      if (!userProfiles[key]) idsToFetch.add(key)
    }
    for (const hit of hits) {
      if (hit.source_type === "user") consider(hit.user_id)
      if (hit.source_type === "friend") consider(hit.friend_id)
      if (hit.source_type === "friend_application") {
        consider(hit.user_id)
        consider(hit.friend_id)
      }
    }
    if (idsToFetch.size === 0) return
    let cancelled = false
    void Promise.all(
      Array.from(idsToFetch).map(async (id) => {
        try {
          const user = await aimApi.getUserById(id)
          if (!cancelled) {
            setUserProfiles((prev) => ({ ...prev, [id]: user }))
          }
        } catch {
          // Reference-only hits degrade to the numeric id when profile lookup fails.
        }
      })
    )
    return () => {
      cancelled = true
    }
  }, [open, hits, currentUserId, userProfiles])

  function profileFor(id: EntityId): { name: string; avatar?: string } {
    const key = userKey(id)
    const profile = userProfiles[key]
    if (profile) {
      return { name: profile.nickname || profile.email, avatar: profile.avatar }
    }
    const friend = friendByPeerId.get(key)
    if (friend) {
      return {
        name: friend.name || `用户 #${key}`,
        avatar: friend.avatar,
      }
    }
    if (key === userKey(currentUserId)) {
      return { name: "我" }
    }
    return { name: `用户 #${key}` }
  }

  async function runSearch(cursor?: { createdAt: number; id: EntityId }) {
    const trimmed = query.trim()
    if (!trimmed) return
    setLoading(true)
    setErrorMsg(null)
    try {
      const effectiveScope =
        onlyCurrentConv && scopedConversation
          ? "messages"
          : scope === "all"
            ? undefined
            : scope
      const data = await aimApi.search({
        q: trimmed,
        scope: effectiveScope,
        conversationId:
          onlyCurrentConv && scopedConversation
            ? scopedConversation.conversation_id
            : undefined,
        cursorCreatedAt: cursor?.createdAt,
        cursorId: cursor?.id,
        limit: 20,
      })
      if (cursor && results) {
        setResults({
          ...data,
          hits: [...results.hits, ...(data.hits ?? [])],
        })
      } else {
        setResults(data)
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "搜索失败")
    } finally {
      setLoading(false)
    }
  }

  function handleSubmit(e: SyntheticEvent<HTMLFormElement>) {
    e.preventDefault()
    void runSearch()
  }

  async function handleAddFriend(userId: EntityId) {
    setAddingUserId(userId)
    try {
      await aimApi.addFriend(userId)
      onFriendRequested()
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "发送好友申请失败")
    } finally {
      setAddingUserId(null)
    }
  }

  function peerIdForFriendHit(hit: SearchHitItem): EntityId {
    return hit.user_id === currentUserId ? hit.friend_id : hit.user_id
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl max-h-[calc(100dvh-2rem)] flex flex-col overflow-hidden p-0 gap-0">
        <DialogHeader className="px-6 pt-6 pb-2 shrink-0">
          <DialogTitle>统一搜索</DialogTitle>
          <DialogDescription>
            搜索消息记录、会话、好友、好友申请或全站用户
          </DialogDescription>
        </DialogHeader>
        <div className="min-h-0 flex-1 overflow-y-auto px-6 pt-2 space-y-3">
          <form onSubmit={handleSubmit} className="flex items-center gap-2">
            <div className="relative flex-1">
              <SearchIcon className="size-4 text-muted-foreground absolute left-3 top-2.5" />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="输入关键词回车搜索..."
                className="pl-9"
                autoFocus
              />
            </div>
            <Button type="submit" disabled={loading || !query.trim()}>
              {loading ? "搜索中..." : "搜索"}
            </Button>
          </form>

          <div className="flex flex-wrap items-center justify-between gap-2">
            <Tabs
              value={onlyCurrentConv ? "messages" : scope}
              onValueChange={(v) => {
                setOnlyCurrentConv(false)
                setScope(v as SearchScope)
              }}
            >
              <TabsList>
                <TabsTrigger value="all">全部</TabsTrigger>
                <TabsTrigger value="messages">消息</TabsTrigger>
                <TabsTrigger value="conversations">会话</TabsTrigger>
                <TabsTrigger value="friends">好友</TabsTrigger>
                <TabsTrigger value="friend_applications">好友申请</TabsTrigger>
                <TabsTrigger value="users">用户</TabsTrigger>
              </TabsList>
            </Tabs>

            {scopedConversation ? (
              <Button
                type="button"
                variant={onlyCurrentConv ? "default" : "outline"}
                size="sm"
                onClick={() => setOnlyCurrentConv((prev) => !prev)}
              >
                仅当前会话:{" "}
                {scopedConversation.name ||
                  `#${scopedConversation.conversation_id}`}
              </Button>
            ) : null}
          </div>

          {errorMsg ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {errorMsg}
            </div>
          ) : null}

          <div className="rounded-md border p-3">
            {!results ? (
              <div className="h-80 flex items-center justify-center text-sm text-muted-foreground">
                输入关键词搜索消息、群组、好友、好友申请或用户
              </div>
            ) : (
              <div className="space-y-5">
                {conversationHits.length ? (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                      <UsersIcon className="size-3.5" />
                      <span>会话 ({conversationHits.length})</span>
                    </div>
                    <div className="space-y-1">
                      {conversationHits.map((hit) => {
                        const conversation = conversationById.get(hit.source_id)
                        const conversationId = hit.conversation_id || hit.source_id
                        const name =
                          conversation?.name || `会话 #${hit.source_id}`
                        return (
                          <button
                            key={`conversation-${hit.source_id}`}
                            type="button"
                            onClick={() => {
                              onSelectConversation(conversationId)
                              onOpenChange(false)
                            }}
                            className="w-full flex items-center justify-between gap-3 rounded-md p-2 text-left hover:bg-accent transition-colors"
                          >
                            <div className="flex items-center gap-2.5 min-w-0">
                              <Avatar className="size-8">
                                <AvatarImage src={conversation?.avatar} />
                                <AvatarFallback>
                                  {initialsFromName(name, "C")}
                                </AvatarFallback>
                              </Avatar>
                              <div className="min-w-0">
                                <div className="text-sm font-medium truncate">
                                  {name}
                                </div>
                                <div className="text-xs text-muted-foreground">
                                  会话 #{hit.source_id}
                                </div>
                              </div>
                            </div>
                            <Badge variant="outline">
                              {conversation?.conversation_type === "group"
                                ? "群聊"
                                : "单聊"}
                            </Badge>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                ) : null}

                {friendHits.length ? (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                      <MessageSquareIcon className="size-3.5" />
                      <span>好友 ({friendHits.length})</span>
                    </div>
                    <div className="space-y-1">
                      {friendHits.map((hit) => {
                        const peerId = peerIdForFriendHit(hit)
                        const profile = profileFor(peerId)
                        return (
                          <div
                            key={`friend-${hit.source_id}`}
                            className="flex items-center justify-between gap-3 rounded-md p-2 hover:bg-accent"
                          >
                            <div className="flex items-center gap-2.5 min-w-0">
                              <Avatar className="size-8">
                                <AvatarImage src={profile.avatar} />
                                <AvatarFallback>
                                  {initialsFromName(profile.name)}
                                </AvatarFallback>
                              </Avatar>
                              <div className="min-w-0">
                                <div className="text-sm font-medium truncate">
                                  {profile.name}
                                </div>
                                <div className="text-xs text-muted-foreground">
                                  好友标签命中
                                </div>
                              </div>
                            </div>
                            <Button
                              size="sm"
                              variant="secondary"
                              onClick={() => {
                                void onStartDirectChat(peerId, profile.name)
                                onOpenChange(false)
                              }}
                            >
                              发消息
                            </Button>
                          </div>
                        )
                      })}
                    </div>
                  </div>
                ) : null}

                {applicationHits.length ? (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                      <UserPlusIcon className="size-3.5" />
                      <span>好友申请 ({applicationHits.length})</span>
                    </div>
                    <div className="space-y-1">
                      {applicationHits.map((hit) => {
                        const requester = profileFor(hit.user_id)
                        const recipient = profileFor(hit.friend_id)
                        return (
                          <button
                            key={`friend-application-${hit.source_id}`}
                            type="button"
                            onClick={() => {
                              onOpenApplications()
                              onOpenChange(false)
                            }}
                            className="w-full flex items-center justify-between gap-3 rounded-md p-2 text-left hover:bg-accent transition-colors"
                          >
                            <div className="min-w-0">
                              <div className="text-sm font-medium truncate">
                                {requester.name} → {recipient.name}
                              </div>
                              <div className="text-xs text-muted-foreground">
                                好友申请记录 #{hit.source_id}
                              </div>
                            </div>
                            <span className="text-xs text-muted-foreground">
                              {formatTimestamp(hit.source_updated_at)}
                            </span>
                          </button>
                        )
                      })}
                    </div>
                  </div>
                ) : null}

                {userHits.filter((hit) => hit.user_id !== currentUserId).length ? (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                      <UserPlusIcon className="size-3.5" />
                      <span>
                        用户 (
                        {
                          userHits.filter(
                            (hit) => hit.user_id !== currentUserId
                          ).length
                        }
                        )
                      </span>
                    </div>
                    <div className="space-y-1">
                      {userHits
                        .filter((hit) => hit.user_id !== currentUserId)
                        .map((hit) => {
                          const profile = profileFor(hit.user_id)
                          const isFriend = friendIds.has(userKey(hit.user_id))
                          return (
                            <div
                              key={`user-${hit.source_id}`}
                              className="flex items-center justify-between gap-3 rounded-md p-2 hover:bg-accent"
                            >
                              <div className="flex items-center gap-2.5 min-w-0">
                                <Avatar className="size-8">
                                  <AvatarImage src={profile.avatar} />
                                  <AvatarFallback>
                                    {initialsFromName(profile.name)}
                                  </AvatarFallback>
                                </Avatar>
                                <div className="min-w-0">
                                  <div className="text-sm font-medium truncate">
                                    {profile.name} (ID: {hit.user_id})
                                  </div>
                                </div>
                              </div>
                              <div className="flex items-center gap-1.5 shrink-0">
                                {isFriend ? (
                                  <Button
                                    size="sm"
                                    variant="secondary"
                                    onClick={() => {
                                      void onStartDirectChat(
                                        hit.user_id,
                                        profile.name
                                      )
                                      onOpenChange(false)
                                    }}
                                  >
                                    发消息
                                  </Button>
                                ) : (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    disabled={addingUserId === hit.user_id}
                                    onClick={() =>
                                      void handleAddFriend(hit.user_id)
                                    }
                                  >
                                    加好友
                                  </Button>
                                )}
                              </div>
                            </div>
                          )
                        })}
                    </div>
                  </div>
                ) : null}

                {messageHits.length ? (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                      <FileTextIcon className="size-3.5" />
                      <span>消息 ({messageHits.length})</span>
                    </div>
                    <div className="space-y-1">
                      {messageHits.map((hit) => {
                        const conversation = conversationById.get(
                          String(hit.conversation_id)
                        )
                        const conversationName =
                          conversation?.name ||
                          `会话 #${hit.conversation_id}`
                        return (
                          <button
                            key={`message-${hit.source_id}`}
                            type="button"
                            onClick={() => {
                              onSelectConversation(
                                hit.conversation_id,
                                hit.message_id || hit.source_id
                              )
                              onOpenChange(false)
                            }}
                            className="w-full flex items-center justify-between gap-3 rounded-md border p-2.5 text-left hover:bg-accent transition-colors"
                          >
                            <div className="min-w-0">
                              <div className="text-sm font-medium truncate">
                                {conversationName}
                              </div>
                              <div className="text-xs text-muted-foreground">
                                消息 #{hit.message_id || hit.source_id}
                              </div>
                            </div>
                            <span className="text-xs text-muted-foreground shrink-0">
                              {formatTimestamp(hit.source_created_at)}
                            </span>
                          </button>
                        )
                      })}
                    </div>
                    {results.has_more ? (
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="w-full"
                        disabled={loading}
                        onClick={() =>
                          void runSearch({
                            createdAt: results.next_cursor_created_at,
                            id: results.next_cursor_id,
                          })
                        }
                      >
                        加载更多结果
                      </Button>
                    ) : null}
                  </div>
                ) : null}

                {hits.length === 0 ? (
                  <div className="h-64 flex items-center justify-center text-sm text-muted-foreground">
                    未找到匹配结果
                  </div>
                ) : null}
              </div>
            )}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}
