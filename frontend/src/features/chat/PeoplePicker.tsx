import { useQuery } from '@tanstack/react-query'
import { Search, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { searchUsers } from '../../api/auth'
import { errorText } from '../../api/client'
import type { User } from '../../types'
import { Avatar } from './ui'

export function PeoplePicker({ scope, exclude, selected, onPick, disabled }: {
  scope: number
  exclude: string[]
  selected: User[]
  onPick: (user: User) => void
  disabled: boolean
}) {
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState('')
  const trimmed = search.trim()
  useEffect(() => {
    const timeout = setTimeout(() => setQuery(trimmed), 220)
    return () => clearTimeout(timeout)
  }, [trimmed])

  const results = useQuery({
    queryKey: ['people', scope, query],
    queryFn: ({ signal }) => searchUsers(query, signal),
    enabled: !!query && query === trimmed,
    staleTime: 10_000,
  })
  const people = (results.data?.items ?? []).filter((person) => !exclude.includes(person.id))

  return <>
    <label className="search-field">
      <Search size={17} /><input aria-label="搜索联系人" placeholder="输入姓名、用户名或邮箱"
        value={search} disabled={disabled} onChange={(event) => setSearch(event.target.value)} maxLength={64} />
    </label>
    {!!selected.length && <div className="people-chips" aria-label="已选择的联系人">
      {selected.map((person) => <button type="button" key={person.id} className="person-chip"
        disabled={disabled} aria-label={`移除 ${person.display_name}`} onClick={() => onPick(person)}>
        {person.display_name}<X size={13} />
      </button>)}
    </div>}
    <div className="people-results">
      {trimmed && (query !== trimmed || results.isPending) && <p className="muted" role="status">正在搜索…</p>}
      {trimmed && query === trimmed && results.isError &&
        <p className="field-error" role="alert">{errorText(results.error)} <button type="button" className="text-button"
          disabled={disabled} onClick={() => { void results.refetch() }}>重试</button></p>}
      {trimmed && query === trimmed && results.isSuccess && !people.length && <p className="muted">没有找到可选联系人</p>}
      {query === trimmed && people.map((person) => {
        const picked = selected.some((entry) => entry.id === person.id)
        return <button type="button" className="person-row" key={person.id} onClick={() => onPick(person)}
          aria-pressed={picked} disabled={disabled}>
          <Avatar name={person.display_name} url={person.avatar_url} size={33} />
          <span><strong>{person.display_name}</strong><small>@{person.username}</small></span>
          <span className="person-check" aria-hidden="true">{picked ? '✓' : ''}</span>
        </button>
      })}
    </div>
  </>
}
