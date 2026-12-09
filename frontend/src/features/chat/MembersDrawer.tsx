import { UserPlus, X } from 'lucide-react'
import type { Member } from '../../types'
import { Avatar } from './ui'

const roles: Record<Member['role'], string> = { owner: '群主', admin: '管理员', member: '成员' }

export function MembersDrawer({ members, loading, error, canInvite, close, invite, reload }: {
  members: Member[]
  loading: boolean
  error: boolean
  canInvite: boolean
  close: () => void
  invite: () => void
  reload: () => void
}) {
  return (
    <aside className="members-drawer" aria-labelledby="members-title">
      <header className="drawer-heading">
        <h2 id="members-title">群成员 <span>{members.length}</span></h2>
        <button type="button" aria-label="关闭群成员" className="icon-button" onClick={close}><X size={19} /></button>
      </header>
      {canInvite && <button type="button" className="secondary-button invite-button" onClick={invite}><UserPlus size={16} />邀请成员</button>}
      {loading && <p className="muted" role="status">正在加载群成员…</p>}
      {error && <p className="field-error" role="alert">群成员加载失败 <button type="button" className="text-button"
        onClick={reload}>重试</button></p>}
      <ul className="member-list">
        {members.map((member) => <li key={member.user_id}>
          <Avatar name={member.display_name} url={member.avatar_url} size={36} online={member.online} />
          <div className="member-name"><strong>{member.display_name}</strong><small>{member.online ? '在线' : '离线'}</small></div>
          <span className="member-role">{roles[member.role]}</span>
        </li>)}
      </ul>
    </aside>
  )
}
