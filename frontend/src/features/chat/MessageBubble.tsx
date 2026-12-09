import { Check, CornerUpLeft, RefreshCw, Undo2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { preview } from '../../stores/chatStore'
import type { ChatMessage } from '../../types'
import { Avatar, formatTime } from './ui'

export function MessageBubble({ message, quoted, own, moderator, reply, retry, revoke }: {
  message: ChatMessage
  quoted?: ChatMessage
  own: boolean
  moderator: boolean
  reply: () => void
  retry: () => void
  revoke: () => Promise<void>
}) {
  const [menu, setMenu] = useState(false)
  const [revoking, setRevoking] = useState(false)
  const [now, setNow] = useState(Date.now)
  const deadline = Date.parse(message.created_at) + 120_000
  const confirmed = message.localStatus === 'sent'
  const canRevoke = confirmed && !message.revoked_at && (moderator || (own && now <= deadline))
  const showActions = confirmed && !message.revoked_at
  const name = message.sender?.display_name || '系统'

  useEffect(() => {
    if (!confirmed || message.revoked_at || !own || moderator || deadline < Date.now()) return
    const timer = setTimeout(() => setNow(Date.now()), deadline - Date.now() + 1)
    return () => clearTimeout(timer)
  }, [confirmed, deadline, message.revoked_at, moderator, own])

  return (
    <article className={`message ${own ? 'own' : ''}`} onContextMenu={(event) => {
      if (!showActions) return
      event.preventDefault()
      setMenu((value) => !value)
    }} onKeyDown={(event) => { if (event.key === 'Escape') setMenu(false) }}>
      <Avatar name={name} url={message.sender?.avatar_url} size={34} />
      <div className="message-body">
        <div className="message-byline"><span>{name}</span><time dateTime={message.created_at}>{formatTime(message.created_at)}</time></div>
        <div className="message-content">
          <div className={`bubble ${message.revoked_at ? 'revoked' : ''}`}>
            {message.reply_to_msg_id && !message.revoked_at && <blockquote>
              {quoted ? `${quoted.sender?.display_name ?? '消息'} · ${preview(quoted)}` : '引用了一条消息'}
            </blockquote>}
            <span>{preview(message)}</span>
          </div>
          {showActions && <div className={`bubble-actions ${menu ? 'expanded' : ''}`}>
            <button type="button" className="icon-button" title="引用回复" aria-label="引用回复" onClick={() => {
              setMenu(false)
              reply()
            }}><CornerUpLeft size={15} /></button>
            {canRevoke && <button type="button" className="icon-button" title="撤回消息" aria-label="撤回消息"
              disabled={revoking} onClick={() => {
                setRevoking(true)
                void revoke().finally(() => { setRevoking(false); setMenu(false) })
              }}><Undo2 size={15} /></button>}
          </div>}
        </div>
        {own && message.localStatus === 'sending' && <span className="message-status" role="status">发送中…</span>}
        {own && message.localStatus === 'sent' && !message.revoked_at && <span className="message-status"><Check size={12} />已发送</span>}
        {message.localStatus === 'failed' && <button type="button" className="text-button retry-message"
          onClick={retry}><RefreshCw size={13} />发送失败，点击重试</button>}
      </div>
    </article>
  )
}
