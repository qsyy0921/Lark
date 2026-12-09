import { useAuthStore } from '../stores/authStore'
import type { TokenPair } from '../types'

interface ResponseEnvelope<T> {
  code: string
  data?: T
  message?: string
  request_id?: string
}

interface Options extends Omit<RequestInit, 'body'> {
  body?: unknown
  public?: boolean
}

export class ApiError extends Error {
  constructor(
    public readonly status: number,
    public readonly code: string,
    message: string,
    public readonly requestId?: string,
  ) {
    super(message)
  }
}

export function errorText(error: unknown): string {
  if (error instanceof ApiError && error.message) {
    return error.requestId ? `${error.message}（请求 ID：${error.requestId}）` : error.message
  }
  return '请求失败，请检查网络后重试。'
}

async function request<T>(path: string, options: Options, token?: string): Promise<T> {
  const { public: _public, body, ...init } = options
  const headers = new Headers(init.headers)
  if (body !== undefined) headers.set('Content-Type', 'application/json')
  if (token) headers.set('Authorization', `Bearer ${token}`)
  const response = await fetch(`/api/v1${path}`, {
    ...init, headers, body: body === undefined ? undefined : JSON.stringify(body),
  })
  const envelope = await response.json().catch(() => null) as ResponseEnvelope<T> | null
  if (!response.ok || envelope?.code !== 'OK') {
    throw new ApiError(
      response.status, envelope?.code ?? 'HTTP_ERROR', envelope?.message ?? '请求失败，请重试。',
      envelope?.request_id ?? response.headers.get('X-Request-ID') ?? undefined,
    )
  }
  return envelope.data as T
}

let refreshing: { generation: number; promise: Promise<string> } | undefined
const sessionExpired = '登录已过期，请重新登录。'

function unauthorized(): ApiError {
  return new ApiError(401, 'UNAUTHORIZED', sessionExpired)
}

function refresh(generation: number, expiredToken: string): Promise<string> {
  const current = useAuthStore.getState()
  if (!current.session || current.generation !== generation) return Promise.reject(unauthorized())
  if (current.session.access_token !== expiredToken) return Promise.resolve(current.session.access_token)
  if (refreshing?.generation === generation) return refreshing.promise

  const promise = request<TokenPair>('/auth/refresh', {
    method: 'POST', body: { refresh_token: current.session.refresh_token },
  }).then((tokens) => {
    if (!tokens?.access_token || !tokens.refresh_token) throw unauthorized()
    useAuthStore.getState().rotate(generation, tokens)
    if (useAuthStore.getState().generation !== generation) throw unauthorized()
    return tokens.access_token
  }).catch((error: unknown) => {
    const auth = useAuthStore.getState()
    if (auth.generation === generation) auth.signOut(sessionExpired)
    throw error
  }).finally(() => {
    if (refreshing?.promise === promise) refreshing = undefined
  })
  refreshing = { generation, promise }
  return promise
}

export async function api<T>(path: string, options: Options = {}): Promise<T> {
  if (options.public) return request<T>(path, options)
  const { session, generation } = useAuthStore.getState()
  if (!session) throw unauthorized()
  try {
    return await request<T>(path, options, session.access_token)
  } catch (error) {
    if (!(error instanceof ApiError) || error.status !== 401 ||
        (error.code !== 'UNAUTHORIZED' && error.code !== 'TOKEN_EXPIRED')) throw error
    options.signal?.throwIfAborted()
    const token = await refresh(generation, session.access_token)
    options.signal?.throwIfAborted()
    if (useAuthStore.getState().generation !== generation) throw unauthorized()
    return request<T>(path, options, token)
  }
}
