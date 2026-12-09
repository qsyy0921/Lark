import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { MessagesSquare, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { logout } from '../../api/auth'
import { useChatStore } from '../../stores/chatStore'
import type { User } from '../../types'
import { ChatSession } from './chatSession'
import { ChatWindow } from './ChatWindow'
import { ConversationList } from './ConversationList'
import { NavRail } from './NavRail'
import { NewChatModal } from './NewChatModal'

interface Notice { text: string; retry?: () => void }

export function WorkspacePage({ user, generation }: { user: User; generation: number }) {
  const queryClient = useQueryClient()
  const [notice, setNotice] = useState<Notice | null>(null)
  const [newChat, setNewChat] = useState<'dm' | 'group' | null>(null)
  const [runtime] = useState(() => new ChatSession(user, generation, queryClient, (text, retry) => setNotice({ text, retry })))
  const active = useChatStore((state) => state.user?.id === user.id)
  const rooms = useChatStore((state) => state.conversations)
  const selectedId = useChatStore((state) => state.selectedId)
  const connection = useChatStore((state) => state.connection)
  const pinned = useChatStore((state) => state.pinned)
  const leave = useMutation({ mutationFn: logout })
  const conversations = useQuery({
    ...runtime.conversationQuery(), enabled: active, refetchInterval: 30_000,
  })

  useEffect(() => {
    runtime.start()
    return () => {
      runtime.stop()
      queryClient.removeQueries({ predicate: (query) => query.queryKey[1] === generation })
    }
  }, [runtime, generation, queryClient])

  function select(id: string) {
    runtime.select(id)
  }

  const closeChat = () => runtime.select(null)
  const room = selectedId ? rooms[selectedId] : undefined

  return (
    <main className={`workspace ${room ? 'show-chat' : ''}`}>
      <NavRail user={user} connection={connection} loggingOut={leave.isPending}
        logout={() => leave.mutate()} openMessages={closeChat} />
      <ConversationList rooms={rooms} pinned={pinned} selectedId={selectedId}
        loading={!active || conversations.isPending} error={conversations.isError}
        select={select} create={setNewChat} reload={() => { void conversations.refetch() }} />
      {room ? <ChatWindow key={room.id} room={room} me={user.id} scope={generation} runtime={runtime} back={closeChat} />
        : <section className="empty-chat" aria-label="消息">
          <span className="empty-chat-icon"><MessagesSquare size={37} strokeWidth={1.5} /></span>
          <h2>选择一个会话</h2>
          <p>打开左侧会话，或发起一段新对话。</p>
        </section>}
      {newChat && <NewChatModal mode={newChat} userId={user.id} scope={generation} close={() => setNewChat(null)}
        done={(conversation) => {
          setNewChat(null)
          if (!conversation) return
          useChatStore.getState().mergeConversations([conversation])
          select(conversation.id)
          void queryClient.invalidateQueries({ queryKey: runtime.conversationQuery().queryKey })
        }} />}
      {notice && <div className="notice" role="alert">
        <span>{notice.text}</span>
        {notice.retry && <button type="button" className="text-button" onClick={() => {
          setNotice(null)
          notice.retry?.()
        }}>重试</button>}
        <button type="button" className="icon-button" aria-label="关闭通知" onClick={() => setNotice(null)}><X size={17} /></button>
      </div>}
    </main>
  )
}
