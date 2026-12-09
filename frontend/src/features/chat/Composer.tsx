import { CornerDownRight, Send, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { FormEvent, KeyboardEvent } from 'react'
import { preview } from '../../stores/chatStore'
import type { ChatMessage } from '../../types'

export function Composer({ reply, clearReply, send, typing }: {
  reply: ChatMessage | null
  clearReply: () => void
  send: (text: string, replyId: string | null) => void
  typing: () => void
}) {
  const [text, setText] = useState('')
  const input = useRef<HTMLTextAreaElement>(null)
  const canSend = !!text.trim() && !text.includes('\0')

  useEffect(() => { if (reply) input.current?.focus() }, [reply])

  function submit(event: FormEvent) {
    event.preventDefault()
    if (!canSend) return
    send(text.trim(), reply?.id ?? null)
    setText('')
    clearReply()
    input.current?.focus()
  }

  function onKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key !== 'Enter' || event.nativeEvent.isComposing || event.keyCode === 229 || event.shiftKey) return
    event.preventDefault()
    event.currentTarget.form?.requestSubmit()
  }

  return (
    <form className="composer" onSubmit={submit}>
      {reply && <div className="composer-reply">
        <CornerDownRight size={15} />
        <span>回复 {reply.sender?.display_name ?? '消息'} · {preview(reply)}</span>
        <button type="button" className="icon-button" aria-label="取消引用" onClick={clearReply}><X size={16} /></button>
      </div>}
      <textarea ref={input} value={text} onKeyDown={onKeyDown} aria-label="输入消息" placeholder="输入消息…"
        rows={2} maxLength={10_000} onChange={(event) => {
          setText(event.target.value)
          if (event.target.value.trim()) typing()
        }} />
      <div className="composer-footer">
        <span>Enter 发送 <span className="key-divider">·</span> Shift + Enter 换行</span>
        <button className="primary-button send-button" disabled={!canSend}><Send size={15} />发送</button>
      </div>
    </form>
  )
}
