import { useEffect, useState, type FormEvent } from 'react'
import { Activity, Clock3, Database, KeyRound, Save, ShieldCheck, Trash2 } from 'lucide-react'
import { clearOperatorToken, getOperatorToken, storeOperatorToken } from '../api'
import { useAuth } from '../auth/AuthContext'
import { formatClock } from '../lib/format'
import { formatRuntimeStatus, formatStoreLabel } from '../lib/runtime'
import type { RuntimeStatus } from '../types'

interface SettingsPageProps {
  runtime: RuntimeStatus | null
  runtimeError: string | null
}

export function SettingsPage({ runtime, runtimeError }: SettingsPageProps) {
	const { can } = useAuth()
	const canManage = can('settings.manage')
  const initialOperatorToken = getOperatorToken()
  const [operatorToken, setOperatorToken] = useState(initialOperatorToken)
  const [operatorTokenConfigured, setOperatorTokenConfigured] = useState(Boolean(initialOperatorToken))
  const [notice, setNotice] = useState<{ tone: 'status' | 'error'; message: string } | null>(null)
  const unavailableLabel = runtimeError ? '状态不可用' : '正在读取'
  const values = [
    { icon: Database, label: '存储', value: runtime ? formatStoreLabel(runtime.store) : unavailableLabel },
    {
      icon: Activity,
      label: '服务状态',
      value: runtime
        ? `${formatRuntimeStatus(runtime)} · ${formatClock(runtime.checkedAt)}`
        : unavailableLabel,
    },
    { icon: Clock3, label: '运行模式', value: runtime ? (runtime.demoMode ? '演示数据模式' : '标准模式') : unavailableLabel },
    { icon: KeyRound, label: '凭证加密', value: 'AES-256-GCM' },
    { icon: ShieldCheck, label: '连接器权限', value: '固定白名单管理 API' },
  ]

  useEffect(() => {
    if (!notice) return
    const timeout = window.setTimeout(() => setNotice(null), 4_200)
    return () => window.clearTimeout(timeout)
  }, [notice])

  const saveOperatorToken = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const token = operatorToken.trim()
    if (!token) return
    if (!storeOperatorToken(token)) {
      setNotice({ tone: 'error', message: '当前浏览器会话无法保存操作员令牌' })
      return
    }
    setOperatorToken(token)
    setOperatorTokenConfigured(true)
    setNotice({ tone: 'status', message: '操作员令牌已保存到当前会话' })
  }

  const removeOperatorToken = () => {
    if (!clearOperatorToken()) {
      setNotice({ tone: 'error', message: '当前浏览器会话无法清除操作员令牌' })
      return
    }
    setOperatorToken('')
    setOperatorTokenConfigured(false)
    setNotice({ tone: 'status', message: '当前会话的操作员令牌已清除' })
  }

  return (
    <div className="page-stack">
      {notice ? <div className="toast" role={notice.tone === 'error' ? 'alert' : 'status'}>{notice.message}</div> : null}

		{canManage ? <section className="panel settings-panel">
        <div className="section-heading">
          <div>
            <h2>运行状态</h2>
            <p>当前服务进程的基础配置</p>
          </div>
        </div>
        <dl className="settings-list">
          {values.map(({ icon: Icon, label, value }) => (
            <div key={label}>
              <dt><Icon size={17} />{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
		</section> : null}

      <section className="panel settings-panel">
        <div className="section-heading">
          <div>
            <h2>写操作认证</h2>
            <p>用于受保护的实例与资源管理请求</p>
          </div>
          <span className="section-count">{operatorTokenConfigured ? '已配置' : '未配置'}</span>
        </div>
        <form className="instance-form" onSubmit={saveOperatorToken}>
          <label className="form-field">
            <span>操作员令牌</span>
            <input
              type="password"
              value={operatorToken}
              autoComplete="new-password"
              spellCheck={false}
              placeholder="APIM_OPERATOR_TOKEN"
              onChange={(event) => setOperatorToken(event.target.value)}
            />
            <small>仅保存在当前标签页的 sessionStorage，并且只随 API 写请求发送</small>
          </label>
          <footer className="dialog-actions">
            <button
              className="secondary-button"
              type="button"
              disabled={!operatorTokenConfigured && !operatorToken}
              onClick={removeOperatorToken}
            >
              <Trash2 size={15} />
              清除
            </button>
            <button className="primary-button" type="submit" disabled={!operatorToken.trim()}>
              <Save size={15} />
              保存到当前会话
            </button>
          </footer>
        </form>
      </section>

      <section className="panel settings-panel">
        <div className="section-heading">
          <div>
            <h2>统计边界</h2>
            <p>防止重试链路造成重复计量</p>
          </div>
        </div>
        <dl className="settings-list">
          <div><dt>NewAPI</dt><dd>edge · 客户端请求</dd></div>
          <div><dt>CPAMP / CPA / Sub2API</dt><dd>upstream · 实际调用尝试</dd></div>
          <div><dt>CPA usage-queue</dt><dd>禁用 · 读取会消费队列</dd></div>
        </dl>
      </section>
    </div>
  )
}
