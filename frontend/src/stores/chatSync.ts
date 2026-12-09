import { messaging } from '../api/messaging'
import type { MessagePage } from '../types'
import { lastConfirmed, useChatStore } from './chatStore'

export async function catchUp(
  id: string,
  fetchPage: (id: string, after: number) => Promise<MessagePage> = (room, seq) =>
    messaging.messages(room, { after_seq: seq }),
  signal?: AbortSignal,
) {
  const get = useChatStore.getState
  const initial = get().timelines[id]
  if (!initial?.initialized) return
  let after = initial.cursor
  while (!signal?.aborted) {
    const page = await fetchPage(id, after)
    if (signal?.aborted) return
    get().mergeAfter(id, page.items)
    const newest = page.items.reduce((max, item) => Math.max(max, item.seq), after)
    const state = get()
    const timeline = state.timelines[id]
    const knownLatest = Math.max(state.conversations[id]?.last_seq ?? 0, lastConfirmed(timeline.messages)?.seq ?? 0)
    if (newest === after || (!page.has_more && timeline.cursor >= knownLatest)) return
    after = newest
  }
}
