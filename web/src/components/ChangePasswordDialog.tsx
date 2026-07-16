import { useState, type FormEvent } from 'react'
import { AlertTriangle, Check, KeyRound, LoaderCircle, X } from 'lucide-react'
import { useAuth } from '../auth/AuthContext'

export function ChangePasswordDialog({ open, onClose, onSaved }: { open: boolean; onClose: () => void; onSaved: () => void }) {
  const { updatePassword } = useAuth()
  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  if (!open) return null

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (newPassword !== confirmation) {
      setError('两次输入的新密码不一致')
      return
    }
    setBusy(true)
    setError(null)
    try {
      await updatePassword(currentPassword, newPassword)
      setCurrentPassword('')
      setNewPassword('')
      setConfirmation('')
      onSaved()
      onClose()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '密码更新失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="dialog-backdrop">
      <section className="dialog security-dialog compact" role="dialog" aria-modal="true" aria-labelledby="change-password-title">
        <header className="dialog-header">
          <div><h2 id="change-password-title">修改我的密码</h2><p>保存后其他登录会话会被撤销</p></div>
          <button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭改密表单" disabled={busy}><X size={16} /></button>
        </header>
        <form className="instance-form" onSubmit={submit}>
          <label className="form-field"><span>当前密码</span><input type="password" value={currentPassword} onChange={(event) => setCurrentPassword(event.target.value)} autoComplete="current-password" required autoFocus disabled={busy} /></label>
          <label className="form-field"><span>新密码</span><input type="password" value={newPassword} onChange={(event) => setNewPassword(event.target.value)} autoComplete="new-password" minLength={12} maxLength={128} required disabled={busy} /><small>至少 12 位，包含大小写字母、数字和符号</small></label>
          <label className="form-field"><span>确认新密码</span><input type="password" value={confirmation} onChange={(event) => setConfirmation(event.target.value)} autoComplete="new-password" minLength={12} maxLength={128} required disabled={busy} /></label>
          {error ? <div className="form-error" role="alert"><AlertTriangle size={15} />{error}</div> : null}
          <footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="submit" disabled={busy || !currentPassword || !newPassword || !confirmation}>{busy ? <LoaderCircle className="spin" size={15} /> : <><KeyRound size={15} /><Check size={13} /></>}保存新密码</button></footer>
        </form>
      </section>
    </div>
  )
}
