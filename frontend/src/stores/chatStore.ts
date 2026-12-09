import { create } from 'zustand'
import { clientId } from '../clientId'
import { readStorage, writeStorage } from '../storage'
import type {
  ChatMessage, ConnectionStatus, Conversation, Message, MessagePage, MessageUpdate, ServerFrame, User,
} from '../types'

interface Timeline {
  messages: ChatMessage[]
  cursor: number
  initialized: boolean
  hasOlder: boolean
}

const emptyTimeline: Timeline = { messages: [], cursor: 0, initialized: false, hasOlder: false }
export const emptyMessages: ChatMessage[] = emptyTimeline.messages

interface Update {
  payload: MessageUpdate
  timestamp: number
}

export function preview(message: Pick<Message, 'content' | 'msg_type' | 'revoked_at'>): string {
  if (message.revoked_at) return '消息已撤回'
  if (typeof message.content?.text === 'string') return message.content.text
  switch (message.msg_type) {
    case 'image': return '[图片]'
    case 'file': return '[文件]'
    case 'task_card': return '[任务]'
    default: return '[消息]'
  }
}

function withRead(conversation: Conversation, seq: number): Conversation {
  const last_read_seq = Math.max(conversation.last_read_seq, seq)
  return { ...conversation, last_read_seq, unread_count: Math.max(0, conversation.last_seq - last_read_seq) }
}

function applyUpdate(message: Message, update?: Update): Message {
  if (!update) return message
  const { payload, timestamp } = update
  if (!payload.revoked_at && (message.revoked_at || Math.floor(Date.parse(message.updated_at)) > timestamp)) return message
  return { ...message, content: payload.content, revoked_at: payload.revoked_at, updated_at: new Date(timestamp).toISOString() }
}

function sameClient(message: Pick<Message, 'sender_id' | 'client_msg_id'>): string | undefined {
  if (message.client_msg_id) return JSON.stringify([message.sender_id, message.client_msg_id])
}

export function lastConfirmed(messages: ChatMessage[]): ChatMessage | undefined {
  for (let index = messages.length - 1; index >= 0; index--) {
    if (messages[index].seq) return messages[index]
  }
}

function mergeMessages(timeline: Timeline, items: Message[], updates: ChatState['updates']): Timeline {
  const byID = new Map(timeline.messages.map((message) => [message.id, message]))
  const byClient = new Map<string, ChatMessage>()
  for (const message of timeline.messages) {
    const key = sameClient(message)
    if (key) byClient.set(key, message)
  }
  for (const incoming of items) {
    const key = sameClient(incoming)
    const matching = key ? byClient.get(key) : undefined
    const existing = byID.get(incoming.id) ?? matching
    const candidate = applyUpdate(incoming, updates[incoming.id])
    const message = existing?.localStatus === 'sent' &&
        (existing.revoked_at && !candidate.revoked_at || Date.parse(existing.updated_at) > Date.parse(candidate.updated_at))
      ? existing : { ...candidate, localStatus: 'sent' as const }
    if (matching && matching.id !== message.id) byID.delete(matching.id)
    byID.set(message.id, message)
    if (key) byClient.set(key, message)
  }
  const messages = [...byID.values()].sort((a, b) =>
    (a.seq || Infinity) - (b.seq || Infinity) || a.created_at.localeCompare(b.created_at))
  let cursor = timeline.cursor
  if (timeline.initialized) {
    for (const message of messages) {
      if (!message.seq || message.seq <= cursor) continue
      if (message.seq !== cursor + 1) break
      cursor = message.seq
    }
  }
  return { ...timeline, messages, cursor }
}

interface ChatState {
  user: User | null
  selectedId: string | null
  conversations: Record<string, Conversation>
  timelines: Record<string, Timeline>
  pinned: string[]
  typing: Record<string, Record<string, string>>
  updates: Record<string, Update>
  readCursors: Record<string, number>
  connection: ConnectionStatus
  begin: (user: User) => void
  reset: () => void
  select: (id: string | null) => void
  togglePin: (id: string) => void
  setConnection: (value: ConnectionStatus) => void
  mergeConversations: (items: Conversation[]) => void
  mergeLatest: (id: string, page: MessagePage) => void
  mergeOlder: (id: string, page: MessagePage) => void
  mergeAfter: (id: string, items: Message[]) => void
  enqueue: (id: string, text: string, replyTo: string | null, clientMsgId?: string) => ChatMessage
  changeStatus: (id: string, localId: string, status: 'sending' | 'failed') => void
  confirm: (message: Message) => void
  markRead: (id: string, seq: number) => void
  applyFrame: (frame: ServerFrame) => void
}

const defaults = {
  selectedId: null, conversations: {}, timelines: {}, pinned: [], typing: {}, updates: {},
  readCursors: {}, connection: 'disconnected' as const,
}

function pinKey(user: User) { return `demolark.pinned.${user.id}` }

function savedPins(user: User): string[] {
  try {
    const items: unknown = JSON.parse(readStorage(pinKey(user)) ?? '[]')
    if (Array.isArray(items)) return items.filter((item): item is string => typeof item === 'string')
  } catch {
    // Ignore obsolete stored preferences.
  }
  return []
}

function newSummary(
  conversation: Conversation, message: Message | undefined, read: number,
): Conversation {
  const latest = !!message && message.seq >= conversation.last_seq
  return withRead(latest ? {
    ...conversation, last_seq: message.seq, last_message_at: message.created_at,
    last_msg_preview: Array.from(preview(message)).slice(0, 200).join(''),
  } : conversation, read)
}

export const useChatStore = create<ChatState>((set, get) => {
  const typingTimers = new Map<string, ReturnType<typeof setTimeout>>()

  function clearTyping() {
    for (const timer of typingTimers.values()) clearTimeout(timer)
    typingTimers.clear()
  }

  function timeline(id: string) { return get().timelines[id] ?? emptyTimeline }

  function setTimeline(id: string, value: Timeline) {
    set((state) => ({ timelines: { ...state.timelines, [id]: value } }))
  }

  function mergePage(id: string, page: MessagePage, kind: 'latest' | 'older' | 'after') {
    const current = timeline(id)
    const base = kind === 'latest' && !current.initialized ? {
      ...current, initialized: true, hasOlder: page.has_more,
      cursor: page.items.reduce((max, message) => Math.max(max, message.seq), 0),
    } : kind === 'older' ? { ...current, hasOlder: page.has_more } : current
    set((state) => {
      const value = mergeMessages(base, page.items, state.updates)
      const conversation = state.conversations[id]
      return {
        timelines: { ...state.timelines, [id]: value },
        conversations: conversation && kind !== 'older' ? {
          ...state.conversations,
          [id]: newSummary(conversation, lastConfirmed(value.messages), state.readCursors[id] ?? 0),
        } : state.conversations,
      }
    })
  }

  return {
    ...defaults, user: null,
    begin: (user) => { clearTyping(); set({ ...defaults, user, pinned: savedPins(user) }) },
    reset: () => { clearTyping(); set({ ...defaults, user: null }) },
    select: (selectedId) => set({ selectedId }),
    togglePin: (id) => {
      const { user, pinned } = get()
      if (!user) return
      const nextPins = pinned.includes(id) ? pinned.filter((pin) => pin !== id) : [...pinned, id]
      writeStorage(pinKey(user), JSON.stringify(nextPins))
      set({ pinned: nextPins })
    },
    setConnection: (connection) => set({ connection }),
    mergeConversations: (items) => set((state) => {
      const conversations = { ...state.conversations }
      for (const incoming of items) {
        const old = conversations[incoming.id]
        const base = old && old.last_seq > incoming.last_seq ? {
          ...incoming, last_seq: old.last_seq, last_msg_preview: old.last_msg_preview, last_message_at: old.last_message_at,
        } : incoming
        const recent = lastConfirmed(state.timelines[incoming.id]?.messages ?? emptyMessages)
        const ownRead = recent?.sender_id === state.user?.id ? recent?.seq ?? 0 : 0
        const read = Math.max(old?.last_read_seq ?? 0, state.readCursors[incoming.id] ?? 0, ownRead)
        conversations[incoming.id] = newSummary(base, recent, read)
      }
      return { conversations }
    }),
    mergeLatest: (id, page) => mergePage(id, page, 'latest'),
    mergeOlder: (id, page) => mergePage(id, page, 'older'),
    mergeAfter: (id, items) => mergePage(id, { items, has_more: false }, 'after'),
    enqueue: (id, text, replyTo, localId = clientId()) => {
      const user = get().user
      const timestamp = new Date().toISOString()
      const message: ChatMessage = {
        id: localId, conversation_id: id, seq: 0, client_msg_id: localId, sender_id: user?.id ?? null,
        sender: user ? { id: user.id, display_name: user.display_name, avatar_url: user.avatar_url } : null,
        msg_type: 'text', content: { text }, reply_to_msg_id: replyTo,
        revoked_at: null, created_at: timestamp, updated_at: timestamp, localStatus: 'sending',
      }
      const current = timeline(id)
      setTimeline(id, { ...current, messages: [...current.messages, message] })
      return message
    },
    changeStatus: (id, localId, localStatus) => {
      const current = timeline(id)
      setTimeline(id, { ...current, messages: current.messages.map((message) =>
        message.id === localId && !message.seq ? { ...message, localStatus } : message) })
    },
    confirm: (message) => set((state) => {
      const id = message.conversation_id
      const value = mergeMessages(timeline(id), [message], state.updates)
      const latest = lastConfirmed(value.messages)
      const conversation = state.conversations[id]
      const read = message.sender_id === state.user?.id ? message.seq : 0
      return {
        timelines: { ...state.timelines, [id]: value },
        readCursors: read > (state.readCursors[id] ?? 0)
          ? { ...state.readCursors, [id]: read } : state.readCursors,
        conversations: conversation ? {
          ...state.conversations, [id]: newSummary(conversation, latest, read),
        } : state.conversations,
      }
    }),
    markRead: (id, seq) => set((state) => {
      const conversation = state.conversations[id]
      if (seq <= Math.max(state.readCursors[id] ?? 0, conversation?.last_read_seq ?? 0)) return state
      return {
        readCursors: { ...state.readCursors, [id]: seq },
        conversations: conversation
          ? { ...state.conversations, [id]: withRead(conversation, seq) } : state.conversations,
      }
    }),
    applyFrame: (frame) => {
      switch (frame.type) {
        case 'message.ack':
          get().confirm({ ...frame.payload.message, client_msg_id: frame.payload.client_msg_id })
          break
        case 'message.push':
          get().confirm(frame.payload.message)
          break
        case 'read.synced':
          get().markRead(frame.payload.conversation_id, frame.payload.last_read_seq)
          break
        case 'message.updated': {
          const { conversation_id: id, message_id: messageId, seq } = frame.payload
          const update: Update = { payload: frame.payload, timestamp: frame.ts }
          set((state) => {
            const previous = state.updates[messageId]
            if (previous && (previous.timestamp > frame.ts || previous.payload.revoked_at && !frame.payload.revoked_at)) {
              return state
            }
            const current = timeline(id)
            const messages = current.messages.map((message) => message.id === messageId
              ? { ...applyUpdate(message, update), localStatus: message.localStatus } : message)
            const conversation = state.conversations[id]
            return {
              timelines: { ...state.timelines, [id]: { ...current, messages } },
              updates: { ...state.updates, [messageId]: update },
              conversations: conversation?.last_seq === seq ? {
                ...state.conversations,
                [id]: { ...conversation, last_msg_preview: preview({
                  content: frame.payload.content, revoked_at: frame.payload.revoked_at,
                  msg_type: messages.find((message) => message.id === messageId)?.msg_type ?? 'text',
                }) },
              } : state.conversations,
            }
          })
          break
        }
        case 'typing.notify': {
          const { conversation_id: id, user_id: userId, display_name: name } = frame.payload
          if (userId === get().user?.id) break
          const key = JSON.stringify([id, userId])
          clearTimeout(typingTimers.get(key))
          set((state) => ({ typing: { ...state.typing, [id]: { ...state.typing[id], [userId]: name } } }))
          typingTimers.set(key, setTimeout(() => {
            typingTimers.delete(key)
            set((state) => {
              const members = { ...state.typing[id] }
              delete members[userId]
              return { typing: { ...state.typing, [id]: members } }
            })
          }, 3000))
          break
        }
      }
    },
  }
})
