import { useState, type FormEvent } from 'react'
import {
  AlertTriangle,
  ArrowRight,
  Eye,
  EyeOff,
  KeyRound,
  LoaderCircle,
  LogOut,
  ShieldCheck,
  UserRound,
  Waypoints,
} from 'lucide-react'
import { useAuth } from '../auth/AuthContext'
import './AuthPage.css'

export function AuthLoadingPage() {
  return (
    <main className="auth-screen auth-loading-screen">
      <div className="auth-loading-mark"><Waypoints size={22} /></div>
      <LoaderCircle className="spin" size={18} />
      <span>正在确认安全会话</span>
    </main>
  )
}
export function AuthPage() {
  const { setupRequired, error: statusError, signIn, initializeOwner, refresh } = useAuth()
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (setupRequired && password !== confirmation) {
      setError('两次输入的密码不一致')
      return
    }
    setSubmitting(true)
    setError(null)
    try {
      if (setupRequired) {
        await initializeOwner({ username: username.trim(), displayName: displayName.trim(), password })
      } else {
        await signIn(username.trim(), password)
      }
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : setupRequired ? '初始化失败' : '登录失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <main className="auth-screen">
      <section className="auth-panel" aria-labelledby="auth-title">
        <header className="auth-brand">
          <span className="auth-brand-mark" aria-hidden="true"><Waypoints size={21} /></span>
          <span><strong>RelayCtl</strong><small>Control Plane</small></span>
        </header>

        <div className="auth-heading">
          <span className="auth-heading-icon" aria-hidden="true">{setupRequired ? <ShieldCheck size={20} /> : <KeyRound size={20} />}</span>
          <div>
            <h1 id="auth-title">{setupRequired ? '初始化所有者' : '登录控制台'}</h1>
            <p>{setupRequired ? '创建第一位拥有完整权限的本地管理员' : '使用 RelayCtl 本地账户继续'}</p>
          </div>
        </div>

        {statusError ? (
          <div className="auth-error" role="alert">
            <AlertTriangle size={16} />
            <span>{statusError}</span>
            <button type="button" onClick={() => void refresh()}>重试</button>
          </div>
        ) : null}

        <form className="auth-form" onSubmit={submit}>
          {setupRequired ? (
            <label>
              <span>显示名称</span>
              <div className="auth-input"><UserRound size={16} /><input value={displayName} onChange={(event) => setDisplayName(event.target.value)} autoComplete="name" maxLength={120} required autoFocus placeholder="例如：平台管理员" /></div>
            </label>
          ) : null}
          <label>
            <span>用户名</span>
            <div className="auth-input"><UserRound size={16} /><input value={username} onChange={(event) => setUsername(event.target.value)} autoComplete="username" minLength={3} maxLength={64} required autoFocus={!setupRequired} spellCheck={false} placeholder="relayctl-admin" /></div>
          </label>
          <label>
            <span>密码</span>
            <div className="auth-input"><KeyRound size={16} /><input type={showPassword ? 'text' : 'password'} value={password} onChange={(event) => setPassword(event.target.value)} autoComplete={setupRequired ? 'new-password' : 'current-password'} minLength={12} maxLength={128} required placeholder="输入密码" /><button type="button" title={showPassword ? '隐藏密码' : '显示密码'} aria-label={showPassword ? '隐藏密码' : '显示密码'} onClick={() => setShowPassword((value) => !value)}>{showPassword ? <EyeOff size={16} /> : <Eye size={16} />}</button></div>
            {setupRequired ? <small>至少 12 位，包含大小写字母、数字和符号</small> : null}
          </label>
          {setupRequired ? (
            <label>
              <span>确认密码</span>
              <div className="auth-input"><ShieldCheck size={16} /><input type={showPassword ? 'text' : 'password'} value={confirmation} onChange={(event) => setConfirmation(event.target.value)} autoComplete="new-password" minLength={12} maxLength={128} required placeholder="再次输入密码" /></div>
            </label>
          ) : null}
          {error ? <div className="auth-error" role="alert"><AlertTriangle size={16} /><span>{error}</span></div> : null}
          <button className="auth-submit" type="submit" disabled={submitting || !username.trim() || !password || (setupRequired && (!displayName.trim() || !confirmation))}>
            {submitting ? <LoaderCircle className="spin" size={17} /> : <ArrowRight size={17} />}
            {submitting ? (setupRequired ? '正在初始化' : '正在登录') : (setupRequired ? '创建并进入控制台' : '登录')}
          </button>
        </form>

        <footer className="auth-footer"><ShieldCheck size={14} />会话凭证存储在 HttpOnly Cookie 中</footer>
      </section>
    </main>
  )
}

export function RequiredPasswordChangePage() {
  const { principal, updatePassword, signOut } = useAuth()
  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (newPassword !== confirmation) {
      setError('两次输入的新密码不一致')
      return
    }
    setBusy(true)
    setError(null)
    try {
      await updatePassword(currentPassword, newPassword)
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '密码更新失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="auth-screen">
      <section className="auth-panel" aria-labelledby="password-change-title">
        <header className="auth-brand"><span className="auth-brand-mark"><Waypoints size={21} /></span><span><strong>RelayCtl</strong><small>{principal?.displayName || principal?.name}</small></span></header>
        <div className="auth-heading"><span className="auth-heading-icon"><KeyRound size={20} /></span><div><h1 id="password-change-title">更新初始密码</h1><p>完成密码更新后才能进入控制台</p></div></div>
        <form className="auth-form" onSubmit={submit}>
          <label><span>当前密码</span><div className="auth-input"><KeyRound size={16} /><input type="password" value={currentPassword} onChange={(event) => setCurrentPassword(event.target.value)} autoComplete="current-password" required autoFocus /></div></label>
          <label><span>新密码</span><div className="auth-input"><ShieldCheck size={16} /><input type="password" value={newPassword} onChange={(event) => setNewPassword(event.target.value)} autoComplete="new-password" minLength={12} maxLength={128} required /></div><small>至少 12 位，包含大小写字母、数字和符号</small></label>
          <label><span>确认新密码</span><div className="auth-input"><ShieldCheck size={16} /><input type="password" value={confirmation} onChange={(event) => setConfirmation(event.target.value)} autoComplete="new-password" minLength={12} maxLength={128} required /></div></label>
          {error ? <div className="auth-error" role="alert"><AlertTriangle size={16} /><span>{error}</span></div> : null}
          <button className="auth-submit" type="submit" disabled={busy || !currentPassword || !newPassword || !confirmation}>{busy ? <LoaderCircle className="spin" size={17} /> : <ShieldCheck size={17} />}{busy ? '正在更新' : '更新密码'}</button>
          <button className="auth-secondary" type="button" onClick={() => void signOut()} disabled={busy}><LogOut size={16} />退出登录</button>
        </form>
      </section>
    </main>
  )
}
