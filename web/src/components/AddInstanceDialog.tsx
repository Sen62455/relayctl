import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { Eye, EyeOff, LoaderCircle, X } from 'lucide-react'
import { createInstance, probeInstance } from '../api'
import { platformKinds, providerMeta } from '../lib/providers'
import type { PlatformKind } from '../types'

interface AddInstanceDialogProps {
  open: boolean
  onClose: () => void
  onCreated: (message: string) => void
}

const defaults = {
  newapi: 'https://newapi.example.com',
  cpamp: 'https://cpamp.example.com',
  cliproxyapi: 'http://127.0.0.1:8317',
  sub2api: 'https://sub2api.example.com',
} satisfies Record<PlatformKind, string>

export function AddInstanceDialog({ open, onClose, onCreated }: AddInstanceDialogProps) {
  const [kind, setKind] = useState<PlatformKind>('newapi')
  const [name, setName] = useState('')
  const [baseUrl, setBaseUrl] = useState(defaults.newapi)
  const [verifyTls, setVerifyTls] = useState(true)
  const [credential, setCredential] = useState<Record<string, string>>({})
  const [showSecrets, setShowSecrets] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const provider = providerMeta[kind]

  const defaultName = useMemo(() => provider.label, [provider.label])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose()
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [open, onClose])

  if (!open) return null

  const changeKind = (value: PlatformKind) => {
    setKind(value)
    setBaseUrl(defaults[value])
    setName('')
    setCredential({})
    setError(null)
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setSubmitting(true)
    setError(null)
    try {
      const instance = await createInstance({
        kind,
        name: name.trim() || defaultName,
        baseUrl: baseUrl.trim(),
        verifyTls,
        timeoutMs: 8000,
        collectionIntervalSeconds: 60,
        credential,
      })
      const result = await probeInstance(instance.id)
      onCreated(result.status === 'healthy' ? `${instance.name} 已连接` : `${instance.name} 已保存，连接测试未通过`)
      onClose()
    } catch (submitError) {
      setError(submitError instanceof Error ? submitError.message : '保存实例失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => {
      if (event.currentTarget === event.target) onClose()
    }}>
      <section className="dialog" role="dialog" aria-modal="true" aria-labelledby="add-instance-title">
        <header className="dialog-header">
          <div>
            <h2 id="add-instance-title">添加实例</h2>
            <p>连接管理 API 并执行一次只读测试</p>
          </div>
          <button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭">
            <X size={18} />
          </button>
        </header>

        <form onSubmit={submit} className="instance-form">
          <label className="form-field">
            <span>平台</span>
            <select value={kind} onChange={(event) => changeKind(event.target.value as PlatformKind)}>
              {platformKinds.map((platformKind) => (
                <option value={platformKind} key={platformKind}>{providerMeta[platformKind].label}</option>
              ))}
            </select>
            <small>{provider.description}</small>
          </label>

          <div className="form-grid">
            <label className="form-field">
              <span>实例名称</span>
              <input value={name} onChange={(event) => setName(event.target.value)} placeholder={defaultName} />
            </label>
            <label className="form-field">
              <span>Base URL</span>
              <input type="url" required value={baseUrl} onChange={(event) => setBaseUrl(event.target.value)} />
            </label>
          </div>

          <div className="credential-section">
            <div className="credential-heading">
              <span>管理凭证</span>
              <button className="text-button" type="button" onClick={() => setShowSecrets((value) => !value)}>
                {showSecrets ? <EyeOff size={15} /> : <Eye size={15} />}
                {showSecrets ? '隐藏' : '显示'}
              </button>
            </div>
            <div className="form-grid">
              {provider.credentials.map((field) => (
                <label className="form-field" key={field.key}>
                  <span>{field.label}</span>
                  <input
                    type={field.type === 'password' && !showSecrets ? 'password' : 'text'}
                    required
                    value={credential[field.key] || ''}
                    placeholder={field.placeholder}
                    autoComplete="off"
                    onChange={(event) => setCredential((current) => ({ ...current, [field.key]: event.target.value }))}
                  />
                </label>
              ))}
            </div>
          </div>

          <label className="check-field">
            <input type="checkbox" checked={verifyTls} onChange={(event) => setVerifyTls(event.target.checked)} />
            <span>
              <strong>验证 TLS 证书</strong>
              <small>仅在内网自签证书环境关闭</small>
            </span>
          </label>

          {error ? <div className="form-error">{error}</div> : null}

          <footer className="dialog-actions">
            <button className="secondary-button" type="button" onClick={onClose}>取消</button>
            <button className="primary-button" type="submit" disabled={submitting}>
              {submitting ? <LoaderCircle size={17} className="spin" /> : null}
              保存并测试
            </button>
          </footer>
        </form>
      </section>
    </div>
  )
}
