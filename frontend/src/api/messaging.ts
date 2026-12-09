import type { Conversation, Member, Message, MessagePage, SendMessage } from '../types'
import { api } from './client'

const route = (id: string) => `/conversations/${encodeURIComponent(id)}`

export const messaging = {
  conversations: (signal?: AbortSignal) => api<{ items: Conversation[] }>('/conversations', { signal }),
  dm: (target_user_id: string) =>
    api<{ conversation: Conversation }>('/conversations/dm', { method: 'POST', body: { target_user_id } }),
  group: (name: string, member_ids: string[]) =>
    api<{ conversation: Conversation }>('/conversations/group', { method: 'POST', body: { name, member_ids } }),
  members: (id: string, signal?: AbortSignal) => api<{ items: Member[] }>(`${route(id)}/members`, { signal }),
  invite: (id: string, user_ids: string[]) =>
    api(`${route(id)}/members`, { method: 'POST', body: { user_ids } }),
  messages: (id: string, cursor?: { before_seq: number } | { after_seq: number }, signal?: AbortSignal) => {
    const query = new URLSearchParams({ limit: '30', ...Object.fromEntries(
      Object.entries(cursor ?? {}).map(([key, value]) => [key, String(value)]),
    ) })
    return api<MessagePage>(`${route(id)}/messages?${query}`, { signal })
  },
  send: (id: string, body: SendMessage, signal?: AbortSignal) =>
    api<{ message: Message }>(`${route(id)}/messages`, { method: 'POST', body, signal }),
  read: (id: string, seq: number, signal?: AbortSignal) =>
    api(`${route(id)}/read`, { method: 'POST', body: { seq }, signal }),
  revoke: (id: string) => api<{ message: Message }>(`/messages/${encodeURIComponent(id)}/revoke`, { method: 'POST' }),
}
