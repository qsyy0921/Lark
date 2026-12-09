import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'

const tones = ['blue', 'violet', 'teal', 'orange', 'rose']
const clock = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
const day = new Intl.DateTimeFormat('zh-CN', { month: 'short', day: 'numeric' })

export function Avatar({ name, url, online, size = 40 }: {
  name: string; url?: string; online?: boolean; size?: number
}) {
  const [failed, setFailed] = useState<string>()
  const tone = tones[Array.from(name).reduce((sum, character) => sum + (character.codePointAt(0) ?? 0), 0) % tones.length]
  return (
    <span className={`avatar avatar-${tone}`} style={{ width: size, height: size }} aria-hidden="true">
      {url && failed !== url
        ? <img src={url} alt="" onError={() => setFailed(url)} />
        : [...name.trim()].slice(0, /^[a-z]/i.test(name) ? 2 : 1).join('').toUpperCase() || '·'}
      {online !== undefined && <span className={`presence-dot ${online ? 'online' : ''}`} />}
    </span>
  )
}

export function formatTime(value: string, showDate = false) {
  const date = new Date(value)
  if (!Number.isFinite(date.getTime()) || date.getFullYear() < 1970) return ''
  return showDate && date.toDateString() !== new Date().toDateString() ? day.format(date) : clock.format(date)
}

export function formatDay(value: string) {
  const date = new Date(value)
  return date.toDateString() === new Date().toDateString() ? '今天' : day.format(date)
}

export function Dialog({ title, children, close }: { title: string; children: ReactNode; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current
    dialog?.showModal()
    return () => dialog?.close()
  }, [])

  return (
    <dialog ref={ref} className="dialog" aria-label={title} onCancel={(event) => {
      event.preventDefault()
      close()
    }} onClick={(event) => { if (event.target === event.currentTarget) close() }}>
      {children}
    </dialog>
  )
}
