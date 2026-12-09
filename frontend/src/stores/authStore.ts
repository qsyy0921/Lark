import { create } from 'zustand'
import { readStorage, writeStorage } from '../storage'
import type { Session, TokenPair } from '../types'

const storageKey = 'demolark.session'

function loadSession(): Session | null {
  try {
    const session = JSON.parse(readStorage(storageKey) ?? 'null') as Session | null
    if (typeof session?.user?.id === 'string' && typeof session.access_token === 'string'
        && typeof session.refresh_token === 'string') return session
  } catch {
    // An obsolete or invalid local session falls back to the login screen.
  }
  return null
}

interface AuthState {
  session: Session | null
  generation: number
  reason: string | null
  signIn: (session: Session) => void
  signOut: (reason?: string) => void
  rotate: (generation: number, tokens: TokenPair) => void
}

export const useAuthStore = create<AuthState>((set, get) => ({
  session: loadSession(),
  generation: 0,
  reason: null,
  signIn: (session) => {
    writeStorage(storageKey, JSON.stringify(session))
    set({ session, generation: get().generation + 1, reason: null })
  },
  signOut: (reason) => {
    writeStorage(storageKey, null)
    set({ session: null, generation: get().generation + 1, reason: reason ?? null })
  },
  rotate: (generation, tokens) => {
    const current = get()
    if (generation !== current.generation || !current.session) return
    const session = { ...current.session, ...tokens }
    writeStorage(storageKey, JSON.stringify(session))
    set({ session })
  },
}))
