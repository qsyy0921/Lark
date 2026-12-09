import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WSClient } from './client'
import type { WSEnvelope } from '../types'

class Socket extends EventTarget {
  readyState = 0
  frames: WSEnvelope[] = []
  send(data: string) { this.frames.push(JSON.parse(data) as WSEnvelope) }
  open() { this.readyState = 1; this.dispatchEvent(new Event('open')) }
  close() { this.readyState = 3; this.dispatchEvent(new Event('close')) }
  receive(frame: WSEnvelope) {
    this.dispatchEvent(new MessageEvent('message', { data: JSON.stringify(frame) }))
  }
}

function setup() {
  const sockets: Socket[] = []
  const urls: string[] = []
  const events: WSEnvelope[] = []
  const reconnect = vi.fn()
  let tickets = 0
  const client = new WSClient({
    issueTicket: async () => ({ ticket: `ticket ${++tickets}`, expires_in: 30 }),
    url: () => 'wss://chat.example/ws',
    createSocket: (url) => {
      urls.push(url)
      const socket = new Socket()
      sockets.push(socket)
      return socket
    },
    random: () => 0,
    onEnvelope: (event) => events.push(event),
    onReconnect: reconnect,
  })
  client.start()
  return { client, sockets, urls, events, reconnect }
}

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('WSClient', () => {
  it('uses a one-time ticket and dispatches parsed incoming events', async () => {
    const { client, sockets, urls, events } = setup()
    await vi.advanceTimersByTimeAsync(0)
    expect(urls).toEqual(['wss://chat.example/ws?ticket=ticket%201'])
    sockets[0].open()
    const incoming = { type: 'read.synced', ts: 1, payload: { conversation_id: 'room', last_read_seq: 4 } } as const
    sockets[0].receive(incoming)
    expect(events).toEqual([incoming])
    client.stop()
  })

  it('pings every 25 seconds and closes after two unanswered heartbeats', async () => {
    const { client, sockets } = setup()
    await vi.advanceTimersByTimeAsync(0)
    const socket = sockets[0]
    socket.open()
    await vi.advanceTimersByTimeAsync(24_999)
    expect(socket.frames).toHaveLength(0)
    await vi.advanceTimersByTimeAsync(1)
    expect(socket.frames[0]).toMatchObject({ type: 'ping', payload: {} })
    socket.receive({ type: 'pong', req_id: socket.frames[0].req_id, ts: 1, payload: {} })
    await vi.advanceTimersByTimeAsync(50_000)
    expect(socket.frames).toHaveLength(3)
    expect(socket.readyState).toBe(1)
    await vi.advanceTimersByTimeAsync(25_000)
    expect(socket.readyState).toBe(3)
    client.stop()
  })

  it('retries with fresh tickets at 1s, 2s, 4s, 8s and then a 15s cap', async () => {
    const { client, sockets, urls, reconnect } = setup()
    await vi.advanceTimersByTimeAsync(0)
    sockets[0].open()
    for (const delay of [1000, 2000, 4000, 8000, 15_000, 15_000]) {
      sockets.at(-1)?.close()
      const previous = sockets.length
      await vi.advanceTimersByTimeAsync(delay - 1)
      expect(sockets).toHaveLength(previous)
      await vi.advanceTimersByTimeAsync(1)
      expect(sockets).toHaveLength(previous + 1)
    }
    sockets.at(-1)?.open()
    await vi.advanceTimersByTimeAsync(0)
    expect(new Set(urls).size).toBe(7)
    expect(reconnect).toHaveBeenCalledTimes(1)
    client.stop()
  })
})
