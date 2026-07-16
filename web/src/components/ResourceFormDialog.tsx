import { useEffect, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  AlertTriangle,
  Check,
  Clipboard,
  KeyRound,
  LoaderCircle,
  RefreshCw,
  Settings2,
  ShieldCheck,
  X,
} from 'lucide-react'
import {
  APIError,
  createManagementApproval,
  executeResourceMutation,
  getResourceForm,
  previewResourceMutation,
} from '../api'
import type {
  ManagementForm,
  ManagementApproval,
  ManagementFormField,
  ManagementMutationPreview,
  ResourceFormDefinition,
  ResourceMutationExecution,
} from '../types'
import './ResourceFormDialog.css'

interface ResourceFormDialogProps {
  resourceId: string
  resourceName: string
  definition: ResourceFormDefinition
  returnFocusTo: HTMLButtonElement | null
  onClose: () => void
  onExecuted: (execution: ResourceMutationExecution) => void
  onApprovalCreated?: (approval: ManagementApproval) => void
  onExecutionSettled: () => void
}

type BusyState = 'loading' | 'previewing' | 'executing' | null

interface InertRootState {
  users: number
  wasInert: boolean
}

const inertRootStates = new WeakMap<HTMLElement, InertRootState>()

function acquireAppRootInert() {
  const root = document.getElementById('root')
  if (!root) return () => undefined
  const existing = inertRootStates.get(root)
  if (existing) {
    existing.users += 1
  } else {
    inertRootStates.set(root, { users: 1, wasInert: root.inert })
    root.inert = true
  }

  let released = false
  return () => {
    if (released) return
    released = true
    const state = inertRootStates.get(root)
    if (!state) return
    state.users -= 1
    if (state.users > 0) return
    root.inert = state.wasInert
    inertRootStates.delete(root)
  }
}

export function ResourceFormDialog({
  resourceId,
  resourceName,
  definition,
  returnFocusTo,
  onClose,
  onExecuted,
  onApprovalCreated,
  onExecutionSettled,
}: ResourceFormDialogProps) {
  const dialogId = useId()
  const dialogRef = useRef<HTMLElement | null>(null)
  const onCloseRef = useRef(onClose)
  const returnFocusToRef = useRef(returnFocusTo)
  const busyRef = useRef<BusyState>(null)
  const oneTimeSecretRef = useRef<string | null>(null)
  const [form, setForm] = useState<ManagementForm | null>(null)
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [preview, setPreview] = useState<ManagementMutationPreview | null>(null)
  const [busy, setBusy] = useState<BusyState>('loading')
  const [error, setError] = useState<string | null>(null)
  const [revisionConflict, setRevisionConflict] = useState(false)
  const [confirmed, setConfirmed] = useState(false)
  const [oneTimeSecret, setOneTimeSecret] = useState<string | null>(null)
  const [secretAcknowledged, setSecretAcknowledged] = useState(false)
  const [copied, setCopied] = useState(false)
  const [copyError, setCopyError] = useState<string | null>(null)
  const [reloadEpoch, setReloadEpoch] = useState(0)

  onCloseRef.current = onClose
  returnFocusToRef.current = returnFocusTo
  busyRef.current = busy
  oneTimeSecretRef.current = oneTimeSecret

  const pane = oneTimeSecret
    ? 'secret'
    : busy === 'loading'
      ? 'loading'
      : !form
        ? 'request'
        : preview
          ? 'preview'
          : 'editor'

  useEffect(() => {
    const controller = new AbortController()
    setBusy('loading')
    setError(null)
    setRevisionConflict(false)
    setPreview(null)
    setConfirmed(false)
    void getResourceForm(resourceId, definition.id, controller.signal)
      .then((loadedForm) => {
        if (controller.signal.aborted) return
        setForm(loadedForm)
        setValues(normalizeFormValues(loadedForm))
      })
      .catch((requestError: unknown) => {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        setError(requestError instanceof Error ? requestError.message : '无法载入固定表单')
      })
      .finally(() => {
        if (!controller.signal.aborted) setBusy(null)
      })
    return () => controller.abort()
  }, [definition.id, reloadEpoch, resourceId])

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    const releaseAppRootInert = acquireAppRootInert()
    const focusableSelector = [
      'button:not([disabled])',
      'input:not([disabled])',
      'select:not([disabled])',
      '[tabindex]:not([tabindex="-1"])',
    ].join(',')
    const focusableElements = () => Array.from(
      dialog.querySelectorAll<HTMLElement>(focusableSelector),
    ).filter((element) => element.getClientRects().length > 0)
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        if (!busyRef.current && !oneTimeSecretRef.current) onCloseRef.current()
        return
      }
      if (event.key !== 'Tab') return
      const focusable = focusableElements()
      if (focusable.length === 0) {
        event.preventDefault()
        dialog.focus()
        return
      }
      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      const active = document.activeElement
      if (active === dialog || !dialog.contains(active)) {
        event.preventDefault()
        ;(event.shiftKey ? last : first).focus()
      } else if (event.shiftKey && active === first) {
        event.preventDefault()
        last.focus()
      } else if (!event.shiftKey && active === last) {
        event.preventDefault()
        first.focus()
      }
    }

    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('keydown', handleKeyDown)
      releaseAppRootInert()
      if (returnFocusToRef.current?.isConnected) returnFocusToRef.current.focus()
    }
  }, [])

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    const initialFocus = dialog.querySelector<HTMLElement>('[data-initial-focus]:not([disabled])')
    ;(initialFocus ?? dialog).focus()
  }, [pane])

  const closeAndForgetSecret = () => {
    setOneTimeSecret(null)
    setSecretAcknowledged(false)
    setCopied(false)
    setCopyError(null)
    onCloseRef.current()
  }

  const updateValue = (fieldId: string, value: unknown) => {
    setValues((current) => ({ ...current, [fieldId]: value }))
    setPreview(null)
    setConfirmed(false)
    setError(null)
    setRevisionConflict(false)
  }

  const reloadForm = () => {
    setForm(null)
    setReloadEpoch((value) => value + 1)
  }

  const handlePreview = async () => {
    if (!form || busy) return
    const validationError = validateForm(form, values)
    if (validationError) {
      setError(validationError)
      return
    }
    setBusy('previewing')
    setError(null)
    setRevisionConflict(false)
    try {
      const result = await previewResourceMutation(resourceId, definition.id, {
        expectedRevision: form.revision,
        values,
      })
      setPreview(result)
      setConfirmed(false)
    } catch (requestError: unknown) {
      handleRequestError(requestError, '无法预览表单变更')
    } finally {
      setBusy(null)
    }
  }

  const handleExecute = async () => {
    if (!form || !preview || !preview.changed || !confirmed || busy) return
    setBusy('executing')
    setError(null)
    setRevisionConflict(false)
    try {
      if (form.requiresApproval || definition.requiresApproval) {
        const approval = await createManagementApproval({
          resourceId,
          formId: definition.id,
          expectedRevision: preview.revision,
          values,
        })
        onApprovalCreated?.(approval)
        closeAndForgetSecret()
        return
      }
      const execution = await executeResourceMutation(resourceId, definition.id, {
        expectedRevision: preview.revision,
        values,
      })
      onExecuted(execution)
      if (execution.oneTimeSecret) {
        setOneTimeSecret(execution.oneTimeSecret)
        setSecretAcknowledged(false)
        setPreview(null)
        setConfirmed(false)
      } else {
        closeAndForgetSecret()
      }
    } catch (requestError: unknown) {
      handleRequestError(requestError, '固定表单执行失败')
    } finally {
      onExecutionSettled()
      setBusy(null)
    }
  }

  const handleRequestError = (requestError: unknown, fallback: string) => {
    if (requestError instanceof APIError && requestError.status === 409 && requestError.code === 'revision_conflict') {
      setRevisionConflict(true)
      setPreview(null)
      setConfirmed(false)
      setError('远端配置已发生变化，请重新载入表单后再次预览')
      return
    }
    setError(requestError instanceof Error ? requestError.message : fallback)
  }

  const copySecret = async () => {
    if (!oneTimeSecret) return
    try {
      await navigator.clipboard.writeText(oneTimeSecret)
      setCopied(true)
      setCopyError(null)
    } catch {
      setCopied(false)
      setCopyError('无法访问剪贴板，请手动选择密钥')
    }
  }

  return createPortal(
    <div className="resource-form-backdrop" onMouseDown={(event) => {
      if (event.target === event.currentTarget && !busy && !oneTimeSecret) closeAndForgetSecret()
    }}>
      <section
        ref={dialogRef}
        className={`resource-form-dialog resource-form-dialog-${definition.tone}`}
        role="dialog"
        aria-modal="true"
        aria-labelledby={`${dialogId}-title`}
        aria-describedby={`${dialogId}-description`}
        aria-busy={Boolean(busy)}
        tabIndex={-1}
      >
        <header className="resource-form-header">
          <span className="resource-form-header-icon" aria-hidden="true">
            {oneTimeSecret ? <KeyRound size={19} /> : <Settings2 size={19} />}
          </span>
          <div>
            <span>{resourceName}</span>
            <h2 id={`${dialogId}-title`}>{oneTimeSecret ? '一次性密钥' : definition.label}</h2>
            <p id={`${dialogId}-description`}>{oneTimeSecret ? '执行成功后仅显示本次' : definition.description || '固定管理参数'}</p>
          </div>
          <button
            className="icon-button"
            type="button"
            title={oneTimeSecret ? '请先确认已安全保存密钥' : '关闭固定表单'}
            aria-label={oneTimeSecret ? '关闭固定表单（请先确认已安全保存密钥）' : '关闭固定表单'}
            onClick={closeAndForgetSecret}
            disabled={Boolean(busy) || Boolean(oneTimeSecret)}
          >
            <X size={17} />
          </button>
        </header>

        {oneTimeSecret ? (
          <OneTimeSecret
            secret={oneTimeSecret}
            copied={copied}
            copyError={copyError}
            acknowledged={secretAcknowledged}
            onCopy={() => void copySecret()}
            onAcknowledged={setSecretAcknowledged}
          />
        ) : busy === 'loading' ? (
          <DialogRequestState loading message="正在从平台读取最新配置" />
        ) : !form ? (
          <DialogRequestState message={error || '固定表单不可用'} onRetry={reloadForm} />
        ) : preview ? (
          <MutationPreview
            form={form}
            preview={preview}
            confirmed={confirmed}
            error={error}
            conflict={revisionConflict}
            executing={busy === 'executing'}
            requiresApproval={Boolean(form.requiresApproval || definition.requiresApproval)}
            onConfirmed={setConfirmed}
            onBack={() => { setPreview(null); setConfirmed(false); setError(null) }}
            onReload={reloadForm}
            onExecute={() => void handleExecute()}
          />
        ) : (
          <FormEditor
            form={form}
            values={values}
            error={error}
            conflict={revisionConflict}
            previewing={busy === 'previewing'}
            onValue={updateValue}
            onReload={reloadForm}
            onCancel={closeAndForgetSecret}
            onPreview={() => void handlePreview()}
          />
        )}

        {oneTimeSecret ? (
          <footer className="resource-form-footer">
            <button className="primary-button" type="button" onClick={closeAndForgetSecret} disabled={!secretAcknowledged}>销毁显示并关闭</button>
          </footer>
        ) : null}
      </section>
    </div>,
    document.body,
  )
}

function FormEditor({ form, values, error, conflict, previewing, onValue, onReload, onCancel, onPreview }: {
  form: ManagementForm
  values: Record<string, unknown>
  error: string | null
  conflict: boolean
  previewing: boolean
  onValue: (fieldId: string, value: unknown) => void
  onReload: () => void
  onCancel: () => void
  onPreview: () => void
}) {
  return (
    <>
      <div className="resource-form-body">
        {form.description ? <p className="resource-form-description">{form.description}</p> : null}
        <WarningList warnings={form.warnings} />
        {error ? <FormError message={error} conflict={conflict} onReload={onReload} /> : null}
        <div className="resource-form-fields">
          {form.fields.map((field) => (
            <FormField field={field} value={values[field.id]} onChange={(value) => onValue(field.id, value)} key={field.id} />
          ))}
        </div>
        <div className="resource-form-revision">修订版本 <code>{shortRevision(form.revision)}</code></div>
      </div>
      <footer className="resource-form-footer">
        <button className="secondary-button" type="button" onClick={onCancel} disabled={previewing} data-initial-focus>取消</button>
        <button className="primary-button" type="button" onClick={onPreview} disabled={previewing || conflict}>
          {previewing ? <LoaderCircle className="spin" size={15} /> : <ShieldCheck size={15} />}
          {previewing ? '正在预览' : '预览变更'}
        </button>
      </footer>
    </>
  )
}

function FormField({ field, value, onChange }: { field: ManagementFormField; value: unknown; onChange: (value: unknown) => void }) {
  const fieldId = `resource-form-field-${field.id}`
  if (field.type === 'boolean') {
    return (
      <label className="resource-form-switch-field" htmlFor={fieldId}>
        <span><strong>{field.label}</strong>{field.required ? <small>必填</small> : null}</span>
        <input id={fieldId} type="checkbox" role="switch" checked={value === true} onChange={(event) => onChange(event.target.checked)} />
      </label>
    )
  }
  if (field.type === 'number' || field.type === 'integer') {
    return (
      <label className="resource-form-field" htmlFor={fieldId}>
        <span>{field.label}{field.required ? <em>必填</em> : null}</span>
        <input
          id={fieldId}
          type="number"
          value={typeof value === 'number' || typeof value === 'string' ? value : ''}
          min={field.min}
          max={field.max}
          step={field.type === 'integer' ? 1 : 'any'}
          required={field.required}
          onChange={(event) => onChange(event.target.value === '' ? '' : Number(event.target.value))}
        />
        {(field.min !== undefined || field.max !== undefined) ? <small>{rangeLabel(field)}</small> : null}
      </label>
    )
  }
  if (field.type === 'datetime') {
    return (
      <label className="resource-form-field" htmlFor={fieldId}>
        <span>{field.label}{field.required ? <em>必填</em> : null}</span>
        <input
          id={fieldId}
          type="datetime-local"
          step={1}
          value={typeof value === 'string' ? value : ''}
          required={field.required}
          onChange={(event) => onChange(event.target.value)}
        />
      </label>
    )
  }
  if ((field.type === 'select' && field.multiple) || field.type === 'multiselect') {
    const selected = Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
    return (
      <fieldset className="resource-form-field resource-form-multiselect">
        <legend>{field.label}{field.required ? <em>必填</em> : null}<small>已选 {selected.length}</small></legend>
        <div>
          {(field.options || []).map((option) => (
            <label key={option.value}>
              <input
                type="checkbox"
                checked={selected.includes(option.value)}
                onChange={(event) => onChange(event.target.checked
                  ? [...selected, option.value]
                  : selected.filter((item) => item !== option.value))}
              />
              <span>{option.label}</span>
            </label>
          ))}
        </div>
      </fieldset>
    )
  }
  if (field.type === 'select') {
    return (
      <label className="resource-form-field" htmlFor={fieldId}>
        <span>{field.label}{field.required ? <em>必填</em> : null}</span>
        <select id={fieldId} value={typeof value === 'string' ? value : ''} required={field.required} onChange={(event) => onChange(event.target.value)}>
          {!field.required ? <option value="">未选择</option> : null}
          {(field.options || []).map((option) => <option value={option.value} key={option.value}>{option.label}</option>)}
        </select>
      </label>
    )
  }
  if (field.type === 'command') {
    return (
      <fieldset className="resource-form-field resource-form-command">
        <legend>{field.label}{field.required ? <em>必填</em> : null}</legend>
        <div>
          {(field.options || []).map((option) => (
            <label className={value === option.value ? 'selected' : undefined} key={option.value}>
              <input type="radio" name={fieldId} value={option.value} checked={value === option.value} onChange={() => onChange(option.value)} />
              <span>{option.label}</span>
            </label>
          ))}
        </div>
      </fieldset>
    )
  }
  return <div className="resource-form-unsupported" role="alert"><AlertTriangle size={15} />字段“{field.label}”使用了不支持的类型 {field.type}</div>
}

function MutationPreview({ form, preview, confirmed, error, conflict, executing, requiresApproval, onConfirmed, onBack, onReload, onExecute }: {
  form: ManagementForm
  preview: ManagementMutationPreview
  confirmed: boolean
  error: string | null
  conflict: boolean
  executing: boolean
  requiresApproval: boolean
  onConfirmed: (value: boolean) => void
  onBack: () => void
  onReload: () => void
  onExecute: () => void
}) {
  const fieldById = new Map(form.fields.map((field) => [field.id, field]))
  return (
    <>
      <div className="resource-form-body resource-form-preview">
        <div className={`resource-form-preview-state ${preview.changed ? 'changed' : 'unchanged'}`}>
          {preview.changed ? <AlertTriangle size={18} /> : <Check size={18} />}
          <span><strong>{preview.changed ? `将变更 ${preview.changedFields.length} 个字段` : '当前值无需变更'}</strong><small>{preview.actionLabel}</small></span>
        </div>
        <WarningList warnings={preview.warnings} />
        {error ? <FormError message={error} conflict={conflict} onReload={onReload} /> : null}
        {preview.changedFields.length > 0 ? (
          <section className="resource-form-preview-section">
            <h3>字段差异</h3>
            <div className="resource-form-diff-list">
              {preview.changedFields.map((fieldId) => {
                const field = fieldById.get(fieldId)
                return (
                  <div key={fieldId}>
                    <strong>{field?.label || fieldId}</strong>
                    <span><small>原值</small>{formatPreviewValue(preview.before[fieldId], field)}</span>
                    <span className="after"><small>新值</small>{formatPreviewValue(preview.after[fieldId], field)}</span>
                  </div>
                )
              })}
            </div>
          </section>
        ) : null}
        {Object.keys(preview.impact).length > 0 ? (
          <section className="resource-form-preview-section">
            <h3>影响范围</h3>
            <dl className="resource-form-impact-list">
              {Object.entries(preview.impact).map(([key, value]) => <div key={key}><dt>{impactLabel(key)}</dt><dd>{formatPreviewValue(value)}</dd></div>)}
            </dl>
          </section>
        ) : null}
        {preview.changed ? (
          <label className="resource-form-confirmation">
            <input type="checkbox" checked={confirmed} onChange={(event) => onConfirmed(event.target.checked)} />
            <span>我已核对差异与影响，确认{requiresApproval ? '提交审批' : '执行'}“{preview.actionLabel}”</span>
          </label>
        ) : null}
      </div>
      <footer className="resource-form-footer">
        <button className="secondary-button" type="button" onClick={onBack} disabled={executing} data-initial-focus>返回编辑</button>
        <button className="primary-button" type="button" onClick={onExecute} disabled={!preview.changed || !confirmed || executing || conflict}>
          {executing ? <LoaderCircle className="spin" size={15} /> : <Settings2 size={15} />}
          {executing ? (requiresApproval ? '正在提交' : '正在执行') : (requiresApproval ? '提交审批' : '确认执行')}
        </button>
      </footer>
    </>
  )
}

function OneTimeSecret({ secret, copied, copyError, acknowledged, onCopy, onAcknowledged }: {
  secret: string
  copied: boolean
  copyError: string | null
  acknowledged: boolean
  onCopy: () => void
  onAcknowledged: (value: boolean) => void
}) {
  return (
    <div className="resource-form-secret" aria-live="polite">
      <div className="resource-form-secret-alert"><AlertTriangle size={18} /><span><strong>现在保存这份密钥</strong><small>关闭窗口后 RelayCtl 不会再次显示或保留它。</small></span></div>
      <div className="resource-form-secret-value"><code>{secret}</code><button className="icon-button" type="button" onClick={onCopy} title="复制一次性密钥" aria-label="复制一次性密钥" data-initial-focus>{copied ? <Check size={16} /> : <Clipboard size={16} />}</button></div>
      {copied ? <p className="resource-form-copy-state success">已复制到剪贴板</p> : null}
      {copyError ? <p className="resource-form-copy-state error" role="alert">{copyError}</p> : null}
      <label className="resource-form-confirmation resource-form-secret-confirmation">
        <input type="checkbox" checked={acknowledged} onChange={(event) => onAcknowledged(event.target.checked)} />
        <span>我已复制或安全保存此密钥，确认关闭后无需再次查看</span>
      </label>
    </div>
  )
}

function WarningList({ warnings }: { warnings: string[] }) {
  if (warnings.length === 0) return null
  return <ul className="resource-form-warning-list">{warnings.map((warning) => <li key={warning}><AlertTriangle size={13} /><span>{warning}</span></li>)}</ul>
}

function FormError({ message, conflict, onReload }: { message: string; conflict: boolean; onReload: () => void }) {
  return <div className="resource-form-error" role="alert"><AlertTriangle size={15} /><span>{message}</span>{conflict ? <button className="secondary-button" type="button" onClick={onReload}><RefreshCw size={14} />重新载入</button> : null}</div>
}

function DialogRequestState({ loading = false, message, onRetry }: { loading?: boolean; message: string; onRetry?: () => void }) {
  return <div className="resource-form-request-state">{loading ? <LoaderCircle className="spin" size={20} /> : <AlertTriangle size={20} />}<strong>{loading ? '读取固定表单' : '表单读取失败'}</strong><span>{message}</span>{onRetry ? <button className="secondary-button" type="button" onClick={onRetry}><RefreshCw size={14} />重新载入</button> : null}</div>
}

function normalizeFormValues(form: ManagementForm) {
  const result: Record<string, unknown> = {}
  for (const field of form.fields) {
    const value = form.values[field.id]
    if ((field.type === 'select' && field.multiple) || field.type === 'multiselect') {
      result[field.id] = Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
    } else if (field.type === 'boolean') {
      result[field.id] = value === true
    } else if (field.type === 'command' && value === undefined) {
      result[field.id] = field.options?.[0]?.value || ''
    } else {
      result[field.id] = value ?? ''
    }
  }
  return result
}

function validateForm(form: ManagementForm, values: Record<string, unknown>) {
  for (const field of form.fields) {
    const value = values[field.id]
    if (!['number', 'integer', 'boolean', 'select', 'multiselect', 'command', 'datetime'].includes(field.type)) return `字段“${field.label}”类型不受支持`
    if (field.required && (value === '' || value === undefined || value === null || (Array.isArray(value) && value.length === 0))) return `请填写“${field.label}”`
    if (field.type === 'number' || field.type === 'integer') {
      if (!field.required && (value === '' || value === undefined || value === null)) continue
      if (typeof value !== 'number' || !Number.isFinite(value)) return `“${field.label}”必须是有效数字`
      if (field.type === 'integer' && !Number.isInteger(value)) return `“${field.label}”必须是整数`
      if (field.min !== undefined && value < field.min) return `“${field.label}”不能小于 ${field.min}`
      if (field.max !== undefined && value > field.max) return `“${field.label}”不能大于 ${field.max}`
    }
  }
  return null
}

function formatPreviewValue(value: unknown, field?: ManagementFormField) {
  if (Array.isArray(value)) {
    if (value.length === 0) return '无'
    const labels = new Map((field?.options || []).map((option) => [option.value, option.label]))
    return value.map((item) => labels.get(String(item)) || String(item)).join('、')
  }
  if (typeof value === 'boolean') return value ? '是' : '否'
  if (value === null || value === undefined || value === '') return '无'
  if (typeof value === 'object') return JSON.stringify(value)
  const option = field?.options?.find((candidate) => candidate.value === String(value))
  return option?.label || String(value)
}

function impactLabel(key: string) {
  const labels: Record<string, string> = {
    affectedAccounts: '受影响账号', groupsBefore: '原分组数量', groupsAfter: '新分组数量', mixedChannelCheck: '混合渠道校验', oneTimeSecret: '一次性密钥', keyCountBefore: '原密钥数量', keyCountAfter: '新密钥数量', routingChanged: '路由变更', approvalRequired: '需要审批', operation: '调整方式', deltaUsd: '金额变化 (USD)', requestLimitPerMinute: '每分钟上限', windowsReset: '重置窗口', platform: '平台', replacementScope: '替换范围', expires: '设置到期时间',
  }
  return labels[key] || key.replaceAll('_', ' ')
}

function rangeLabel(field: ManagementFormField) {
  if (field.min !== undefined && field.max !== undefined) return `范围 ${field.min}–${field.max}`
  if (field.min !== undefined) return `最小值 ${field.min}`
  return `最大值 ${field.max}`
}

function shortRevision(revision: string) {
  return revision.length > 18 ? `${revision.slice(0, 14)}…` : revision
}
