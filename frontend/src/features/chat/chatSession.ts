import type { QueryClient } from '@tanstack/react-query'
import { errorText } from '../../api/client'
import { messaging } from '../../api/messaging'
import { clientId } from '../../clientId'
import { useAuthStore } from '../../stores/authStore'
import { useChatStore } from '../../stores/chatStore'
import { catchUp } from '../../stores/chatSync'
import type { ChatMessage, ConnectionStatus, SendMessage, ServerFrame, User } from '../../types'
import { WSClient } from '../../ws/client'

interface PendingSend {
  room: string
  body: SendMessage
  timer: ReturnType<typeof setTimeout>
}

interface ReadJob {
  seq: number
  timer?: ReturnType<typeof setTimeout>
  reqId?: string
  http?: boolean
}

const chat = useChatStore.getState

export class ChatSession {
  private lifetime = new AbortController()
  private pending = new Map<string, PendingSend>()
  private reads = new Map<string, ReadJob>()
  private typingAt = new Map<string, number>()
  private gaps = new Map<string, Promise<void>>()
  private onlineOnce = false
  private socket = new WSClient({
    onEnvelope: (frame) => this.receive(frame),
    onReconnect: () => this.sync(),
    onState: (status) => this.connection(status),
  })

  constructor(
    private readonly user: User,
    private readonly generation: number,
    private readonly queries: QueryClient,
    private readonly notice: (value: string, retry?: () => void) => void,
  ) {}

  start() {
    if (this.lifetime.signal.aborted) this.lifetime = new AbortController()
    chat().begin(this.user)
    this.socket.start()
  }

  stop() {
    this.lifetime.abort()
    this.socket.stop()
    for (const send of this.pending.values()) clearTimeout(send.timer)
    for (const read of this.reads.values()) clearTimeout(read.timer)
    this.pending.clear()
    this.reads.clear()
    this.gaps.clear()
    this.typingAt.clear()
    this.onlineOnce = false
    chat().reset()
  }

  private active(signal = this.lifetime.signal) {
    return !signal.aborted && useAuthStore.getState().generation === this.generation
  }

  conversationQuery() {
    return {
      queryKey: ['conversations', this.generation] as const,
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        const lifetime = this.lifetime.signal
        const result = await messaging.conversations(signal)
        if (this.active(lifetime) && !signal.aborted) {
          chat().mergeConversations(result.items)
          for (const room of result.items) {
            const read = this.reads.get(room.id)
            if (read && read.seq <= room.last_read_seq) {
              clearTimeout(read.timer)
              this.reads.delete(room.id)
            }
          }
        }
        return result
      },
    }
  }

  timelineQuery(id: string) {
    return {
      queryKey: ['messages', this.generation, id] as const,
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        const lifetime = this.lifetime.signal
        const page = await messaging.messages(id, undefined, signal)
        if (this.active(lifetime) && !signal.aborted) {
          chat().mergeLatest(id, page)
          if (chat().timelines[id].cursor < (chat().conversations[id]?.last_seq ?? 0)) void this.fillGap(id)
        }
        return page
      },
    }
  }

  select(id: string | null) {
    if (!this.active()) return
    chat().select(id)
    if (id && chat().timelines[id]?.initialized) void this.fillGap(id)
  }

  async older(id: string, beforeInsert: () => void) {
    const seq = chat().timelines[id]?.messages[0]?.seq
    if (!seq) return
    const signal = this.lifetime.signal
    const page = await messaging.messages(id, { before_seq: seq }, signal)
    if (this.active(signal)) {
      beforeInsert()
      chat().mergeOlder(id, page)
    }
  }

  send(id: string, text: string, replyTo: string | null) {
    this.deliver(chat().enqueue(id, text, replyTo))
  }

  retry(message: ChatMessage) {
    if (message.localStatus !== 'failed') return
    chat().changeStatus(message.conversation_id, message.id, 'sending')
    this.deliver(message)
  }

  private deliver(message: ChatMessage) {
    if (!this.active() || !message.client_msg_id) return
    const room = message.conversation_id
    const reqId = clientId()
    const body = {
      client_msg_id: message.client_msg_id, msg_type: message.msg_type,
      content: message.content, reply_to_msg_id: message.reply_to_msg_id,
    }
    if (!this.socket.send({
      type: 'message.send', req_id: reqId, ts: Date.now(), payload: { conversation_id: room, ...body },
    })) {
      void this.sendHTTP(room, body)
      return
    }
    const timer = setTimeout(() => this.recoverSend(reqId), 8000)
    this.pending.set(reqId, { room, body, timer })
  }

  private forgetSend(reqId: string) {
    const send = this.pending.get(reqId)
    if (send) clearTimeout(send.timer)
    this.pending.delete(reqId)
    return send
  }

  private recoverSend(reqId: string) {
    const send = this.forgetSend(reqId)
    if (send) void this.sendHTTP(send.room, send.body)
  }

  private async sendHTTP(room: string, body: SendMessage) {
    const lifetime = this.lifetime.signal
    if (!this.active(lifetime)) return
    const signal = AbortSignal.any([lifetime, AbortSignal.timeout(15_000)])
    try {
      const { message } = await messaging.send(room, body, signal)
      if (this.active(lifetime)) chat().confirm(message)
    } catch (error) {
      if (!this.active(lifetime)) return
      chat().changeStatus(room, body.client_msg_id, 'failed')
      this.notice(errorText(error))
    }
  }

  markRead(id: string, seq: number) {
    if (!this.active()) return
    const existing = this.reads.get(id)
    if (existing && seq <= existing.seq) return
    if (seq <= Math.max(chat().readCursors[id] ?? 0, chat().conversations[id]?.last_read_seq ?? 0)) return
    clearTimeout(existing?.timer)
    chat().markRead(id, seq)
    const job: ReadJob = { seq }
    job.timer = setTimeout(() => {
      job.timer = undefined
      this.flushRead(id, job)
    }, 250)
    this.reads.set(id, job)
  }

  private flushRead(id: string, job: ReadJob, forceHTTP = false) {
    const lifetime = this.lifetime.signal
    if (!this.active(lifetime) || job.http || this.reads.get(id) !== job) return
    const reqId = clientId()
    if (!forceHTTP && this.socket.send({
      type: 'read.ack', req_id: reqId, ts: Date.now(), payload: { conversation_id: id, seq: job.seq },
    })) {
      job.reqId = reqId
      return
    }
    job.http = true
    job.reqId = undefined
    const signal = AbortSignal.any([lifetime, AbortSignal.timeout(15_000)])
    void messaging.read(id, job.seq, signal).then(() => {
      if (this.reads.get(id) === job) this.reads.delete(id)
    }).catch(() => {
      job.http = false
      if (this.active(lifetime) && this.reads.get(id) === job) {
        this.notice('已读状态同步失败。', () => this.flushRead(id, job, true))
      }
    })
  }

  typing(id: string) {
    if (!this.active()) return
    const now = Date.now()
    if (now - (this.typingAt.get(id) ?? -Infinity) < 3000) return
    if (this.socket.send({ type: 'typing.start', ts: now, payload: { conversation_id: id } })) {
      this.typingAt.set(id, now)
    }
  }

  async revoke(id: string) {
    const lifetime = this.lifetime.signal
    try {
      const { message } = await messaging.revoke(id)
      if (this.active(lifetime)) chat().confirm(message)
    } catch (error) {
      if (this.active(lifetime)) this.notice(errorText(error))
    }
  }

  private receive(frame: ServerFrame) {
    if (!this.active()) return
    if (frame.type === 'error') {
      const reqId = frame.payload.req_id || frame.req_id
      const send = reqId ? this.forgetSend(reqId) : undefined
      if (send) chat().changeStatus(send.room, send.body.client_msg_id, 'failed')
      for (const [room, job] of this.reads) {
        if (reqId && job.reqId === reqId) {
          this.flushRead(room, job, true)
          return
        }
      }
      this.notice(frame.payload.message || frame.payload.code || '实时请求失败。')
      return
    }

    chat().applyFrame(frame)
    if (frame.type === 'message.ack' || frame.type === 'message.push') {
      const message = frame.payload.message
      const id = message.conversation_id
      if (message.sender_id === this.user.id) {
        for (const [reqId, send] of this.pending) {
          if (send.room === id && send.body.client_msg_id === message.client_msg_id) this.forgetSend(reqId)
        }
      }
      if (!chat().conversations[id]) {
        void this.queries.invalidateQueries({ queryKey: this.conversationQuery().queryKey })
      }
      const timeline = chat().timelines[id]
      if (id === chat().selectedId && timeline?.initialized && message.seq > timeline.cursor) void this.fillGap(id)
    }
  }

  private connection(status: ConnectionStatus) {
    if (!this.active()) return
    chat().setConnection(status)
    if (status === 'connected' && !this.onlineOnce) {
      this.onlineOnce = true
      void this.sync()
    }
    if (status === 'reconnecting') {
      for (const reqId of this.pending.keys()) this.recoverSend(reqId)
      for (const [id, job] of this.reads) if (!job.timer) this.flushRead(id, job, true)
    }
  }

  private async sync() {
    const signal = this.lifetime.signal
    try {
      if (!this.active(signal)) return
      await this.queries.fetchQuery(this.conversationQuery())
      if (!this.active(signal)) return
      const id = chat().selectedId
      if (id && !chat().timelines[id]?.initialized) await this.queries.fetchQuery(this.timelineQuery(id))
      if (id && this.active(signal)) {
        await this.gaps.get(id)
        if (this.active(signal) && chat().selectedId === id) await this.fillGap(id)
      }
      if (this.active(signal)) {
        for (const [room, job] of this.reads) if (!job.timer && !job.reqId) this.flushRead(room, job)
      }
    } catch {
      if (this.active(signal)) this.notice('会话同步失败。', () => { void this.sync() })
    }
  }

  private fillGap(id: string): Promise<void> {
    const existing = this.gaps.get(id)
    if (existing) return existing
    const lifetime = this.lifetime.signal
    const signal = AbortSignal.any([lifetime, AbortSignal.timeout(20_000)])
    const attempt = catchUp(id, (room, seq) => messaging.messages(room, { after_seq: seq }, signal), signal)
      .catch(() => {
        if (this.active(lifetime)) this.notice('消息同步失败。', () => { void this.fillGap(id) })
      }).finally(() => {
        if (this.gaps.get(id) === attempt) this.gaps.delete(id)
      })
    this.gaps.set(id, attempt)
    return attempt
  }
}
