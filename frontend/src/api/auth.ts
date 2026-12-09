import { useAuthStore } from '../stores/authStore'
import type { Session, User } from '../types'
import { api } from './client'

export function login(account: string, password: string) {
  return api<Session>('/auth/login', {
    method: 'POST', public: true, body: { account, password, device_info: navigator.userAgent },
  })
}

export function register(body: { username: string; email: string; display_name: string; password: string }) {
  return api<Session>('/auth/register', { method: 'POST', public: true, body })
}

export async function logout() {
  const { session, generation } = useAuthStore.getState()
  if (!session) return
  const signal = AbortSignal.timeout(15_000)
  const revoke = (token: string) => api('/auth/logout', { method: 'POST', body: { refresh_token: token }, signal })
  try {
    await revoke(session.refresh_token)
    const current = useAuthStore.getState()
    if (current.generation === generation && current.session && current.session.refresh_token !== session.refresh_token) {
      await revoke(current.session.refresh_token)
    }
  } finally {
    const current = useAuthStore.getState()
    if (current.generation === generation) current.signOut()
  }
}

export function issueTicket(signal?: AbortSignal) {
  return api<{ ticket: string; expires_in: number }>('/auth/ws-ticket', { method: 'POST', signal })
}

export function searchUsers(query: string, signal?: AbortSignal) {
  return api<{ items: User[] }>(`/users?q=${encodeURIComponent(query)}`, { signal })
}
