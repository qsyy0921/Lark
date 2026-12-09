import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '../stores/authStore'
import { api } from './client'

const session = {
  user: { id: 'me', username: 'me', email: 'me@example.com', display_name: 'Me', avatar_url: '' },
  access_token: 'old', refresh_token: 'refresh-one',
}

const ok = (data: unknown) => Response.json({ code: 'OK', data, request_id: 'req' })
const denied = (code = 'TOKEN_EXPIRED') => Response.json({ code, request_id: 'req' }, { status: 401 })

beforeEach(() => useAuthStore.getState().signIn(session))
afterEach(() => {
  vi.unstubAllGlobals()
  useAuthStore.getState().signOut()
})

describe('authenticated HTTP requests', () => {
  it('rotates once for concurrent and late 401s, then replays all three requests', async () => {
    let releaseLate!: () => void
    const late = new Promise<void>((resolve) => { releaseLate = resolve })
    const rotations: unknown[] = []
    const replayed: string[] = []
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      if (url.endsWith('/auth/refresh')) {
        rotations.push(JSON.parse(String(init.body)))
        return ok({ access_token: 'new', refresh_token: 'refresh-two' })
      }
      const token = new Headers(init.headers).get('Authorization')
      if (token === 'Bearer old') {
        if (url.endsWith('/three')) await late
        return denied(url.endsWith('/two') ? 'UNAUTHORIZED' : 'TOKEN_EXPIRED')
      }
      expect(token).toBe('Bearer new')
      replayed.push(url)
      return ok(url)
    })
    const first = api<string>('/one')
    const second = api<string>('/two')
    const third = api<string>('/three')
    await Promise.all([first, second])
    releaseLate()
    await expect(third).resolves.toBe('/api/v1/three')
    expect(rotations).toEqual([{ refresh_token: 'refresh-one' }])
    expect(replayed.sort()).toEqual(['/api/v1/one', '/api/v1/three', '/api/v1/two'])
    expect(useAuthStore.getState().session?.refresh_token).toBe('refresh-two')
  })

  it('clears the session when refresh fails', async () => {
    vi.stubGlobal('fetch', async () => denied('UNAUTHORIZED'))
    await expect(api('/users/me')).rejects.toMatchObject({ code: 'UNAUTHORIZED' })
    expect(useAuthStore.getState().session).toBeNull()
  })
})
