import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Conversation, Message, User } from '../types'
import { useChatStore } from './chatStore'
import { catchUp } from './chatSync'

const me: User = { id: 'me', username: 'me', email: 'me@example.com', display_name: 'Me', avatar_url: '' }
const time = '2026-12-09T00:00:00Z'
const room: Conversation = {
  id: 'room', name: 'Room', type: 'group', avatar_url: '', last_seq: 3, last_read_seq: 3,
  unread_count: 0, last_msg_preview: '3', last_message_at: time,
}
const message = (seq: number, sender = 'peer', client = `client-${seq}`): Message => ({
  id: `message-${seq}`, conversation_id: 'room', seq, client_msg_id: client, sender_id: sender,
  sender: { id: sender, display_name: sender, avatar_url: '' }, content: { text: String(seq) },
  msg_type: 'text', reply_to_msg_id: null, revoked_at: null, created_at: time, updated_at: time,
})
const state = useChatStore.getState
const list = () => state().timelines.room.messages
const summary = () => state().conversations.room
const push = (item: Message) => state().applyFrame({ type: 'message.push', ts: 1, payload: { message: item } })

beforeEach(() => {
  state().begin(me)
  state().mergeConversations([room])
  state().select('room')
  state().mergeLatest('room', { items: [message(3)], has_more: true })
})
afterEach(() => { state().reset(); vi.useRealTimers() })

describe('chat state', () => {
  it('replaces optimistic messages with the ack and ignores a duplicate push', () => {
    state().enqueue('room', 'hello', null, 'sent-by-me')
    expect(list().at(-1)).toMatchObject({ id: 'sent-by-me', localStatus: 'sending' })
    const confirmed = message(4, 'me', 'sent-by-me')
    state().applyFrame({ type: 'message.ack', ts: 1, payload: { client_msg_id: 'sent-by-me', message: confirmed } })
    push(confirmed)
    expect(list().map(({ id }) => id)).toEqual(['message-3', 'message-4'])
    expect(list().at(-1)?.localStatus).toBe('sent')
    expect(summary().last_read_seq).toBe(4)
  })

  it('updates the preview and unread count once per push and honors a monotonic read cursor', () => {
    push(message(4))
    push(message(4))
    expect(summary()).toMatchObject({ last_msg_preview: '4', unread_count: 1 })
    for (const seq of [4, 3]) {
      state().applyFrame({ type: 'read.synced', ts: 1, payload: { conversation_id: 'room', last_read_seq: seq } })
    }
    expect(summary()).toMatchObject({ last_read_seq: 4, unread_count: 0 })
  })

  it('reconciles a push that arrives before the ack and scopes client IDs to the sender', () => {
    state().enqueue('room', 'hello', null, 'shared-client-id')
    push(message(4, 'peer', 'shared-client-id'))
    expect(list().at(-1)).toMatchObject({ localStatus: 'sending' })
    const confirmed = message(5, 'me', 'shared-client-id')
    push(confirmed)
    state().applyFrame({ type: 'message.ack', ts: 1, payload: { client_msg_id: 'shared-client-id', message: confirmed } })
    expect(list().map(({ id }) => id)).toEqual(['message-3', 'message-4', 'message-5'])
  })

  it('updates a revoked message in place and preserves the update over stale history', () => {
    push(message(4))
    const revoked = '2026-12-09T00:01:00Z'
    state().applyFrame({
      type: 'message.updated', ts: Date.parse(revoked),
      payload: { conversation_id: 'room', message_id: 'message-4', seq: 4, revoked_at: revoked, content: { text: '消息已撤回' } },
    })
    state().mergeLatest('room', { items: [message(4)], has_more: true })
    expect(list().map(({ id }) => id)).toEqual(['message-3', 'message-4'])
    expect(list().at(-1)).toMatchObject({ revoked_at: revoked, content: { text: '消息已撤回' } })
    expect(summary().last_msg_preview).toBe('消息已撤回')
  })

  it('paginates after the last contiguous seq even when a newer push arrived first', async () => {
    push(message(8))
    const fetchPage = vi.fn(async (_id: string, after: number) => after === 3
      ? { items: [message(4), message(5)], has_more: true }
      : { items: [message(6), message(7), message(8)], has_more: false })
    await catchUp('room', fetchPage)
    expect(fetchPage.mock.calls).toEqual([['room', 3], ['room', 5]])
    expect(list().map(({ seq }) => seq)).toEqual([3, 4, 5, 6, 7, 8])
  })

  it('follows a newer push that arrived while a terminal catch-up page was in flight', async () => {
    const fetchPage = vi.fn(async (_id: string, after: number) => {
      if (after === 3) {
        push(message(6))
        return { items: [message(4)], has_more: false }
      }
      return { items: [message(5), message(6)], has_more: false }
    })
    await catchUp('room', fetchPage)
    expect(fetchPage.mock.calls).toEqual([['room', 3], ['room', 4]])
    expect(list().map(({ seq }) => seq)).toEqual([3, 4, 5, 6])
  })

  it('expires typing notifications after three seconds', () => {
    vi.useFakeTimers()
    state().applyFrame({
      type: 'typing.notify', ts: 1,
      payload: { conversation_id: 'room', user_id: 'peer', display_name: 'Peer' },
    })
    vi.advanceTimersByTime(2999)
    expect(state().typing.room.peer).toBe('Peer')
    vi.advanceTimersByTime(1)
    expect(state().typing.room.peer).toBeUndefined()
  })
})
