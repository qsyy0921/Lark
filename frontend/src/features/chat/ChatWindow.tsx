import { useQuery } from '@tanstack/react-query'
import { useVirtualizer } from '@tanstack/react-virtual'
import { ArrowDown, ArrowLeft, Pin, PinOff, UsersRound } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { messaging } from '../../api/messaging'
import { emptyMessages, lastConfirmed, useChatStore } from '../../stores/chatStore'
import type { ChatMessage, Conversation } from '../../types'
import type { ChatSession } from './chatSession'
import { Composer } from './Composer'
import { roomAvatar, roomName } from './ConversationList'
import { MembersDrawer } from './MembersDrawer'
import { MessageBubble } from './MessageBubble'
import { NewChatModal } from './NewChatModal'
import { Avatar, formatDay } from './ui'

interface Anchor { key: string; offset: number }

export function ChatWindow({ room, me, scope, runtime, back }: {
  room: Conversation
  me: string
  scope: number
  runtime: ChatSession
  back: () => void
}) {
  const { id } = room
  const timeline = useChatStore((state) => state.timelines[id])
  const pinned = useChatStore((state) => state.pinned.includes(id))
  const namesTyping = useChatStore((state) => state.typing[id])
  const messages = timeline?.messages ?? emptyMessages
  const byID = useMemo(() => new Map(messages.map((message) => [message.id, message])), [messages])
  const [reply, setReply] = useState<ChatMessage | null>(null)
  const [drawer, setDrawer] = useState(false)
  const [invite, setInvite] = useState(false)
  const [newCount, setNewCount] = useState(0)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const [historyError, setHistoryError] = useState(false)
  const scroll = useRef<HTMLDivElement>(null)
  const follow = useRef(true)
  const anchor = useRef<Anchor | null>(null)
  const loading = useRef(false)
  const lastSeq = useRef(0)
  const previousTop = useRef(0)
  const history = useQuery({ ...runtime.timelineQuery(id), enabled: !timeline?.initialized })
  const members = useQuery({
    queryKey: ['members', scope, id],
    queryFn: ({ signal }) => messaging.members(id, signal),
    enabled: room.type === 'group',
    refetchInterval: drawer ? 10_000 : false,
  })
  const groupMembers = members.data?.items ?? []
  const myRole = groupMembers.find((member) => member.user_id === me)?.role
  const moderator = myRole === 'owner' || myRole === 'admin'
  const rowKey = useCallback((index: number) => messages[index].id, [messages])
  const virtual = useVirtualizer({
    count: messages.length,
    getScrollElement: () => scroll.current,
    getItemKey: rowKey,
    estimateSize: () => 94,
    overscan: 8,
    paddingStart: timeline?.hasOlder ? 48 : 14,
    paddingEnd: 18,
  })
  const total = virtual.getTotalSize()
  const newest = lastConfirmed(messages)?.seq ?? 0

  const markVisibleRead = useCallback(() => {
    if (follow.current && !document.hidden && timeline?.cursor) runtime.markRead(id, timeline.cursor)
  }, [id, runtime, timeline?.cursor])

  useEffect(() => {
    markVisibleRead()
    document.addEventListener('visibilitychange', markVisibleRead)
    return () => document.removeEventListener('visibilitychange', markVisibleRead)
  }, [markVisibleRead])

  useLayoutEffect(() => {
    if (newest > lastSeq.current && lastSeq.current && !follow.current) {
      const previous = lastSeq.current
      const received = messages.filter((item) => item.seq > previous && item.sender_id !== me).length
      if (received) setNewCount((count) => count + received)
    }
    lastSeq.current = Math.max(lastSeq.current, newest)
  }, [me, messages, newest])

  useLayoutEffect(() => {
    const node = scroll.current
    if (!node) return
    if (anchor.current && !loading.current) {
      const { key, offset } = anchor.current
      const row = messages.findIndex((message) => message.id === key)
      const position = row < 0 ? undefined : virtual.getOffsetForIndex(row, 'start')?.[0]
      if (position !== undefined) virtual.scrollToOffset(position + offset)
      anchor.current = null
    } else if (follow.current) {
      node.scrollTop = node.scrollHeight
    }
    previousTop.current = node.scrollTop
  }, [messages, total, virtual, loadingOlder])

  async function loadOlder() {
    if (!timeline?.hasOlder || loading.current) return
    loading.current = true
    setLoadingOlder(true)
    setHistoryError(false)
    const node = scroll.current
    try {
      await runtime.older(id, () => {
        // Capture the viewport just before insertion, so scrolling while the request runs is preserved.
        if (!node || follow.current) return
        const first = virtual.getVirtualItems().find((item) => item.end > node.scrollTop)
        if (first) anchor.current = { key: String(first.key), offset: node.scrollTop - first.start }
      })
    } catch {
      setHistoryError(true)
    } finally {
      loading.current = false
      setLoadingOlder(false)
    }
  }

  function toBottom() {
    follow.current = true
    setNewCount(0)
    if (scroll.current) scroll.current.scrollTop = scroll.current.scrollHeight
    markVisibleRead()
  }

  function onScroll() {
    const node = scroll.current
    if (!node) return
    const movingUp = node.scrollTop < previousTop.current
    previousTop.current = node.scrollTop
    follow.current = node.scrollHeight - node.scrollTop - node.clientHeight < 60
    if (follow.current) {
      setNewCount(0)
      markVisibleRead()
    } else if (movingUp && node.scrollTop < 32 && !historyError) {
      void loadOlder()
    }
  }

  const typing = Object.values(namesTyping ?? {})

  return (
    <section className="chat-pane" aria-label={`与${roomName(room)}的会话`}>
      <header className="chat-heading">
        <button type="button" className="icon-button mobile-back" aria-label="返回会话列表" onClick={back}><ArrowLeft size={20} /></button>
        <Avatar name={roomName(room)} url={roomAvatar(room)} size={39} />
        <div className="chat-title"><h2>{roomName(room)}</h2>
          <span>{room.type === 'group' ? groupMembers.length ? `${groupMembers.length} 位成员` : '群聊' : '单聊'}</span>
        </div>
        <div className="row-actions chat-header-actions">
          <button type="button" className="icon-button" aria-label={pinned ? '取消置顶' : '置顶会话'}
            title={pinned ? '取消置顶' : '置顶会话'} onClick={() => useChatStore.getState().togglePin(id)}>
            {pinned ? <PinOff size={18} /> : <Pin size={18} />}
          </button>
          {room.type === 'group' && <button type="button" className="icon-button" aria-label="群成员" aria-expanded={drawer}
            title="群成员" onClick={() => setDrawer(!drawer)}><UsersRound size={19} /></button>}
        </div>
      </header>
      <div className="chat-split">
        <div className="chat-main">
          <div className="message-scroll" ref={scroll} onScroll={onScroll} role="region" aria-label="聊天记录" tabIndex={0}>
            {!timeline?.initialized && history.isPending && <p className="history-state" role="status">正在加载消息…</p>}
            {!timeline?.initialized && history.isError && <p className="history-state" role="alert">消息加载失败 <button type="button"
              className="text-button" onClick={() => { void history.refetch() }}>重试</button></p>}
            {timeline?.initialized && !messages.length && <p className="history-state">还没有消息，打声招呼吧。</p>}
            {!!messages.length && <div className="virtual-messages" style={{ height: total }}>
              {timeline?.hasOlder && <div className="older-control"><button type="button" className="text-button"
                disabled={loadingOlder} onClick={() => { void loadOlder() }}>
                {loadingOlder ? '正在加载历史消息…' : historyError ? '历史消息加载失败，重试' : '加载更早的消息'}
              </button></div>}
              {virtual.getVirtualItems().map((row) => {
                const message = messages[row.index]
                const previous = messages[row.index - 1]
                const date = new Date(message.created_at).toDateString()
                return (
                  <div key={row.key} className="message-row" data-index={row.index} ref={virtual.measureElement}
                    style={{ transform: `translateY(${row.start}px)` }}>
                    {(!previous || date !== new Date(previous.created_at).toDateString()) &&
                      <div className="timeline-day">{formatDay(message.created_at)}</div>}
                    <MessageBubble message={message} quoted={byID.get(message.reply_to_msg_id ?? '')} own={message.sender_id === me}
                      moderator={moderator} reply={() => setReply(message)} retry={() => runtime.retry(message)}
                      revoke={() => runtime.revoke(message.id)} />
                  </div>
                )
              })}
            </div>}
          </div>
          <div className="composer-area">
            {newCount > 0 && <button type="button" className="new-messages" onClick={toBottom}>
              <ArrowDown size={15} />{newCount} 条新消息
            </button>}
            <div className="typing-line" role="status">{typing.length > 0 && <span>{typing.slice(0, 3).join('、')}{typing.length > 3 ? '等' : ''} 正在输入…</span>}</div>
            <Composer reply={reply ? byID.get(reply.id) ?? reply : null} clearReply={() => setReply(null)} typing={() => runtime.typing(id)}
              send={(text, replyId) => { toBottom(); runtime.send(id, text, replyId) }} />
          </div>
        </div>
        {drawer && <MembersDrawer members={groupMembers} loading={members.isPending} error={members.isError}
          canInvite={!!myRole} close={() => setDrawer(false)} invite={() => setInvite(true)} reload={() => { void members.refetch() }} />}
      </div>
      {invite && <NewChatModal mode="invite" roomId={id} memberIds={groupMembers.map((member) => member.user_id)} scope={scope}
        userId={me} close={() => setInvite(false)} done={() => { setInvite(false); void members.refetch() }} />}
    </section>
  )
}
