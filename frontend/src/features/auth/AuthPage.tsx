import { useMutation } from '@tanstack/react-query'
import { ArrowRight, Eye, EyeOff, MessagesSquare } from 'lucide-react'
import { useState } from 'react'
import type { FormEvent } from 'react'
import { login, register } from '../../api/auth'
import { errorText } from '../../api/client'
import { useAuthStore } from '../../stores/authStore'

export function AuthPage() {
  const [mode, setMode] = useState<'login' | 'register'>('login')
  const [showPassword, setShowPassword] = useState(false)
  const [validation, setValidation] = useState('')
  const reason = useAuthStore((state) => state.reason)
  const isRegister = mode === 'register'
  const mutation = useMutation({
    mutationFn: (fields: FormData) => {
      const password = String(fields.get('password') ?? '')
      if (!isRegister) return login(String(fields.get('account') ?? '').trim(), password)
      return register({
        username: String(fields.get('username') ?? '').trim(),
        display_name: String(fields.get('display_name') ?? '').trim(),
        email: String(fields.get('email') ?? '').trim(),
        password,
      })
    },
    onSuccess: (session) => useAuthStore.getState().signIn(session),
  })

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setValidation('')
    const data = new FormData(event.currentTarget)
    if (isRegister) {
      const password = String(data.get('password') ?? '')
      if ([...password].length < 8 || new TextEncoder().encode(password).byteLength > 72) {
        setValidation('密码至少需要 8 个字符，且长度不能超过 72 字节。')
        return
      }
    }
    mutation.mutate(data)
  }

  return (
    <main className="auth-shell">
      <header className="auth-brand"><span className="brand-icon"><MessagesSquare size={21} /></span>DemoLark</header>
      <section className="auth-card" aria-labelledby="auth-title">
        <div className="auth-tabs" aria-label="账号操作">
          <button type="button" aria-pressed={!isRegister} disabled={mutation.isPending} onClick={() => {
            setMode('login'); mutation.reset(); setValidation(''); setShowPassword(false)
          }}>登录</button>
          <button type="button" aria-pressed={isRegister} disabled={mutation.isPending} onClick={() => {
            setMode('register'); mutation.reset(); setValidation(''); setShowPassword(false)
          }}>注册</button>
        </div>
        <h1 id="auth-title">{isRegister ? '创建账号' : '欢迎回来'}</h1>
        <p className="muted">{isRegister ? '注册后即可发起单聊和群聊。' : '登录 DemoLark，打开你的消息。'}</p>
        <form key={mode} onSubmit={submit} className="auth-form">
          <fieldset disabled={mutation.isPending}>
            {isRegister ? <>
              <label>用户名<input name="username" autoComplete="username" placeholder="字母、数字、下划线或短横线" pattern="[a-zA-Z0-9_\-]{3,64}" required /></label>
              <label>显示名称<input name="display_name" autoComplete="nickname" maxLength={100} placeholder="输入显示名称" required /></label>
              <label>邮箱<input name="email" type="email" autoComplete="email" maxLength={255} placeholder="输入邮箱" required /></label>
            </> : <label>用户名或邮箱<input name="account" autoComplete="username" placeholder="输入用户名或邮箱" required /></label>}
            <label htmlFor="password">密码</label>
            <div className="password-field">
              <input id="password" name="password" type={showPassword ? 'text' : 'password'}
                autoComplete={isRegister ? 'new-password' : 'current-password'}
                minLength={isRegister ? 8 : undefined} placeholder={isRegister ? '至少 8 个字符' : '输入密码'} required />
              <button type="button" className="icon-button" aria-label={showPassword ? '隐藏密码' : '显示密码'}
                onClick={() => setShowPassword(!showPassword)}>{showPassword ? <EyeOff size={18} /> : <Eye size={18} />}</button>
            </div>
          </fieldset>
          {(validation || mutation.isError || reason) &&
            <p className="field-error" role="alert">{validation || (mutation.isError ? errorText(mutation.error) : reason)}</p>}
          <button className="primary-button auth-submit" disabled={mutation.isPending}>
            {mutation.isPending ? '正在提交…' : isRegister ? '创建账号' : '登录'}<ArrowRight size={17} />
          </button>
        </form>
      </section>
    </main>
  )
}
