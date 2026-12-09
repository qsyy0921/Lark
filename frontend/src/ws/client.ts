import { issueTicket } from '../api/auth'
import { clientId } from '../clientId'
import type { ClientFrame, ConnectionStatus, ServerFrame } from '../types'

type Socket = Pick<WebSocket, 'readyState' | 'send' | 'close' | 'addEventListener'>

interface Options {
  issueTicket?: typeof issueTicket
  createSocket?: (url: string) => Socket
  url?: () => string
  random?: () => number
  onEnvelope: (frame: ServerFrame) => void
  onState?: (status: ConnectionStatus) => void
  onReconnect?: () => Promise<void> | void
}

const inboundTypes = new Set([
  'pong', 'message.ack', 'message.push', 'message.updated', 'read.synced', 'typing.notify', 'error',
])

function parseFrame(data: unknown): ServerFrame | undefined {
  if (typeof data !== 'string') return
  try {
    const frame = JSON.parse(data) as ServerFrame | null
    if (frame && inboundTypes.has(frame.type) && typeof frame.ts === 'number' &&
        frame.payload && typeof frame.payload === 'object') return frame
  } catch {
    // Ignore non-protocol frames.
  }
}

function sameOriginWS() {
  const { protocol, host } = window.location
  return `${protocol === 'https:' ? 'wss:' : 'ws:'}//${host}/ws`
}

export class WSClient {
  private running = false
  private socket?: Socket
  private attempt?: AbortController
  private heartbeat?: ReturnType<typeof setInterval>
  private connectTimeout?: ReturnType<typeof setTimeout>
  private retry?: ReturnType<typeof setTimeout>
  private failures = 0
  private opened = false
  private pings = new Set<string>()

  constructor(private readonly options: Options) {}

  start() {
    if (this.running) return
    this.running = true
    this.options.onState?.('connecting')
    void this.connect()
  }

  stop() {
    this.running = false
    clearTimeout(this.retry)
    this.closeTransport()
    this.opened = false
    this.failures = 0
    this.options.onState?.('disconnected')
  }

  send(frame: ClientFrame): boolean {
    if (this.socket?.readyState !== 1) return false
    try {
      this.socket.send(JSON.stringify(frame))
      return true
    } catch {
      this.connectionLost()
      return false
    }
  }

  private async connect() {
    const attempt = new AbortController()
    this.attempt = attempt
    this.connectTimeout = setTimeout(() => this.connectionLost(), 12_000)
    try {
      const { ticket } = await (this.options.issueTicket ?? issueTicket)(attempt.signal)
      if (attempt.signal.aborted) return
      const url = (this.options.url ?? sameOriginWS)()
      const socket = (this.options.createSocket ?? ((address) => new WebSocket(address)))(
        `${url}?ticket=${encodeURIComponent(ticket)}`,
      )
      this.socket = socket
      socket.addEventListener('open', () => {
        if (this.socket !== socket) return
        clearTimeout(this.connectTimeout)
        this.failures = 0
        this.heartbeat = setInterval(() => this.ping(), 25_000)
        const reconnect = this.opened && this.options.onReconnect
        this.opened = true
        if (!reconnect) {
          this.options.onState?.('connected')
          return
        }
        this.options.onState?.('syncing')
        void Promise.resolve().then(reconnect).catch(() => {
          // The workspace presents synchronization failures and offers a retry.
        }).finally(() => {
          if (this.socket === socket) this.options.onState?.('connected')
        })
      })
      socket.addEventListener('message', (event) => {
        if (this.socket !== socket) return
        const frame = parseFrame((event as MessageEvent).data)
        if (!frame) return
        if (frame.type === 'pong') {
          if (frame.req_id && this.pings.has(frame.req_id)) this.pings.clear()
          return
        }
        this.options.onEnvelope(frame)
      })
      const lost = () => { if (this.socket === socket) this.connectionLost() }
      socket.addEventListener('close', lost)
      socket.addEventListener('error', lost)
    } catch {
      if (!attempt.signal.aborted) this.connectionLost()
    }
  }

  private ping() {
    if (this.pings.size >= 2) {
      this.connectionLost()
      return
    }
    const id = clientId()
    this.pings.add(id)
    this.send({ type: 'ping', req_id: id, ts: Date.now(), payload: {} })
  }

  private connectionLost() {
    this.closeTransport()
    if (!this.running) return
    this.options.onState?.('reconnecting')
    const delay = Math.min(15_000, 1000 * 2 ** this.failures++)
    const jitter = Math.floor((this.options.random ?? Math.random)() * 300)
    this.retry = setTimeout(() => { void this.connect() }, delay + jitter)
  }

  private closeTransport() {
    this.attempt?.abort()
    clearTimeout(this.connectTimeout)
    clearInterval(this.heartbeat)
    this.pings.clear()
    const socket = this.socket
    this.socket = undefined
    socket?.close()
  }
}
