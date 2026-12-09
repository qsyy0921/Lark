import { useMutation } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { useState } from 'react'
import type { FormEvent } from 'react'
import { errorText } from '../../api/client'
import { messaging } from '../../api/messaging'
import type { Conversation, User } from '../../types'
import { Dialog } from './ui'
import { PeoplePicker } from './PeoplePicker'

interface Props {
  mode: 'dm' | 'group' | 'invite'
  userId: string
  scope: number
  roomId?: string
  memberIds?: string[]
  close: () => void
  done: (conversation?: Conversation) => void
}

export function NewChatModal({ mode, userId, scope, roomId, memberIds = [], close, done }: Props) {
  const [name, setName] = useState('')
  const [selected, setSelected] = useState<User[]>([])
  const title = mode === 'dm' ? '发起单聊' : mode === 'group' ? '创建群聊' : '邀请成员'
  const mutation = useMutation({
    mutationFn: async () => {
      const ids = selected.map((person) => person.id)
      if (mode === 'dm') return (await messaging.dm(ids[0])).conversation
      if (mode === 'group') return (await messaging.group(name.trim(), ids)).conversation
      if (roomId) await messaging.invite(roomId, ids)
    },
    onSuccess: (conversation) => done(conversation),
  })
  const canSubmit = selected.length > 0 && (mode !== 'group' || !!name.trim()) && !mutation.isPending
  function submit(event: FormEvent) {
    event.preventDefault()
    if (canSubmit) mutation.mutate()
  }

  return (
    <Dialog title={title} close={() => { if (!mutation.isPending) close() }}>
      <form className="dialog-body" onSubmit={submit}>
        <header className="dialog-heading"><h2>{title}</h2>
          <button type="button" className="icon-button" aria-label="关闭弹窗" disabled={mutation.isPending}
            onClick={close}><X size={20} /></button>
        </header>
        {mode === 'group' && <label className="group-name">群名称<input value={name} maxLength={128}
          placeholder="输入群名称" onChange={(event) => setName(event.target.value)} disabled={mutation.isPending} required /></label>}
        <PeoplePicker scope={scope} exclude={[userId, ...memberIds]} selected={selected} disabled={mutation.isPending}
          onPick={(person) => setSelected((previous) => previous.some((item) => item.id === person.id)
            ? previous.filter((item) => item.id !== person.id) : mode === 'dm' ? [person] : [...previous, person])} />
        {mutation.isError && <p className="field-error" role="alert">{errorText(mutation.error)}</p>}
        <footer className="dialog-footer">
          <button type="button" className="secondary-button" onClick={close} disabled={mutation.isPending}>取消</button>
          <button className="primary-button" disabled={!canSubmit}>{mutation.isPending ? '正在提交…' : title}</button>
        </footer>
      </form>
    </Dialog>
  )
}
