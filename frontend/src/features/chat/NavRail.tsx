import { ClipboardList, LogOut, MessagesSquare } from 'lucide-react'
import type { ConnectionStatus, User } from '../../types'
import { Avatar } from './ui'

const connectionLabels: Record<ConnectionStatus, string> = {
  disconnected: '未连接', connecting: '连接中', connected: '已连接', reconnecting: '重连中', syncing: '同步中',
}

export function NavRail({ user, connection, loggingOut, logout, openMessages }: {
  user: User
  connection: ConnectionStatus
  loggingOut: boolean
  logout: () => void
  openMessages: () => void
}) {
  return (
    <nav className="nav-rail" aria-label="工作台">
      <div className="rail-profile" title={user.display_name}>
        <Avatar name={user.display_name} url={user.avatar_url} size={38} />
        <span className="rail-name">{user.display_name}</span>
        <span className="connection-label" role="status">
          <span className={`connection-dot ${connection}`} />{connectionLabels[connection]}
        </span>
      </div>
      <div className="rail-links">
        <button type="button" className="rail-button current" aria-current="page" onClick={openMessages}>
          <MessagesSquare size={21} /><span>消息</span>
        </button>
        <button type="button" className="rail-button" disabled title="任务功能待开放">
          <ClipboardList size={21} /><span>任务</span>
        </button>
      </div>
      <button type="button" className="rail-button rail-logout" disabled={loggingOut} onClick={logout}>
        <LogOut size={19} /><span>{loggingOut ? '退出中' : '退出登录'}</span>
      </button>
    </nav>
  )
}
