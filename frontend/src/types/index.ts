export interface UserSnapshot {
  id: string
  display_name: string
  avatar_url: string
}

export interface User extends UserSnapshot {
  username: string
  email: string
}

export interface TokenPair {
  access_token: string
  refresh_token: string
}

export interface Session extends TokenPair {
  user: User
}

export interface Conversation {
  id: string
  type: 'dm' | 'group'
  name: string
  avatar_url: string
  last_seq: number
  last_read_seq: number
  unread_count: number
  last_msg_preview: string
  last_message_at: string
  peer_user?: UserSnapshot
}

export interface Member {
  user_id: string
  display_name: string
  avatar_url: string
  role: 'owner' | 'admin' | 'member'
  online: boolean
}

export type MessageContent = Record<string, unknown>

export interface Message {
  id: string
  conversation_id: string
  seq: number
  client_msg_id: string | null
  sender_id: string | null
  sender: UserSnapshot | null
  msg_type: string
  content: MessageContent
  reply_to_msg_id: string | null
  revoked_at: string | null
  created_at: string
  updated_at: string
}

export interface ChatMessage extends Message {
  localStatus: 'sending' | 'sent' | 'failed'
}

export interface MessagePage {
  items: Message[]
  has_more: boolean
}

export interface SendMessage {
  client_msg_id: string
  msg_type: string
  content: MessageContent
  reply_to_msg_id: string | null
}

export interface MessageUpdate {
  conversation_id: string
  message_id: string
  seq: number
  revoked_at: string | null
  content: MessageContent
}

interface Outbound {
  ping: Record<string, never>
  'message.send': SendMessage & { conversation_id: string }
  'read.ack': { conversation_id: string; seq: number }
  'typing.start': { conversation_id: string }
}

interface Inbound {
  pong: Record<string, never>
  'message.ack': { client_msg_id: string; message: Message }
  'message.push': { message: Message }
  'message.updated': MessageUpdate
  'read.synced': { conversation_id: string; last_read_seq: number }
  'typing.notify': { conversation_id: string; user_id: string; display_name: string }
  error: { req_id: string; code: string; message: string }
}

type Envelope<T> = {
  [K in keyof T]: { type: K; req_id?: string; ts: number; payload: T[K] }
}[keyof T]

export type ClientFrame = Envelope<Outbound>
export type ServerFrame = Envelope<Inbound>
export type WSEnvelope = ClientFrame | ServerFrame
export type ConnectionStatus = 'disconnected' | 'connecting' | 'connected' | 'reconnecting' | 'syncing'
