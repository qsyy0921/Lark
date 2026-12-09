import { MessageCirclePlus, Pin, Search, UsersRound } from 'lucide-react'
import { useMemo, useState } from 'react'
import type { Conversation } from '../../types'
import { Avatar, formatTime } from './ui'

export function roomName(room: Conversation) {
  return room.type === 'dm' ? room.peer_user?.display_name || room.name || '单聊' : room.name || '群聊'
}

export function roomAvatar(room: Conversation) {
  return room.type === 'dm' ? room.peer_user?.avatar_url || room.avatar_url : room.avatar_url
}

export function ConversationList({ rooms, pinned, selectedId, loading, error, select, create, reload }: {
  rooms: Record<string, Conversation>
  pinned: string[]
  selectedId: string | null
  loading: boolean
  error: boolean
  select: (id: string) => void
  create: (mode: 'dm' | 'group') => void
  reload: () => void
}) {
  const [search, setSearch] = useState('')
  const list = useMemo(() => {
    const query = search.trim().toLocaleLowerCase()
    return Object.values(rooms).filter((room) => roomName(room).toLocaleLowerCase().includes(query))
      .sort((a, b) => Number(pinned.includes(b.id)) - Number(pinned.includes(a.id))
        || Date.parse(b.last_message_at) - Date.parse(a.last_message_at) || b.id.localeCompare(a.id))
  }, [rooms, pinned, search])

  return (
    <aside className="conversation-pane" aria-label="会话列表">
      <header className="conversation-heading">
        <h1>消息</h1>
        <div className="row-actions">
          <button type="button" className="icon-button" title="发起单聊" aria-label="发起单聊" onClick={() => create('dm')}>
            <MessageCirclePlus size={19} />
          </button>
          <button type="button" className="icon-button" title="创建群聊" aria-label="创建群聊" onClick={() => create('group')}>
            <UsersRound size={18} />
          </button>
        </div>
      </header>
      <label className="search-field conversation-search">
        <Search size={16} /><input aria-label="搜索会话" placeholder="搜索会话" value={search} onChange={(e) => setSearch(e.target.value)} />
      </label>
      {error && <div className="list-status" role="alert">会话加载失败 <button className="text-button" onClick={reload}>重试</button></div>}
      {loading && <p className="list-status" role="status">正在加载会话…</p>}
      {!loading && !error && !list.length && <p className="list-status">{search.trim() ? '没有匹配的会话' : '还没有会话'}</p>}
      <ul className="conversation-rows">
        {list.map((room) => (
          <li key={room.id}>
            <button type="button" className="conversation-row" aria-current={selectedId === room.id ? 'true' : undefined}
              onClick={() => select(room.id)}>
              <Avatar name={roomName(room)} url={roomAvatar(room)} size={42} />
              <span className="conversation-copy">
                <span className="conversation-name">
                  {pinned.includes(room.id) && <Pin size={13} aria-label="已置顶" />}
                  <span>{roomName(room)}</span>
                </span>
                <span className="conversation-preview">{room.last_msg_preview || '暂无消息'}</span>
              </span>
              <span className="conversation-meta">
                <time dateTime={room.last_message_at}>{formatTime(room.last_message_at, true)}</time>
                {room.unread_count > 0 && <span className="unread" aria-label={`${room.unread_count} 条未读消息`}>
                  {room.unread_count > 99 ? '99+' : room.unread_count}
                </span>}
              </span>
            </button>
          </li>
        ))}
      </ul>
    </aside>
  )
}
