import { useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import {
  AlertTriangle,
  Ban,
  Check,
  ChevronRight,
  Eye,
  ListChecks,
  LoaderCircle,
  Minus,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Square,
  X,
} from 'lucide-react'
import {
  cancelManagementTask,
  createManagementTask,
  previewManagementTask,
  retryManagementTask,
} from '../api'
import { useManagementResources } from '../hooks/useManagementResources'
import { useManagementTasks } from '../hooks/useManagementTasks'
import { formatDateTime, formatRelative } from '../lib/format'
import type {
  ExternalResource,
  Instance,
  ManagementActionId,
  ManagementPreview,
  ManagementTask,
  ManagementTaskItemStatus,
  ManagementTaskStatus,
  PlatformKind,
} from '../types'
import './DeepManagementPage.css'

interface DeepManagementPageProps {
  instances: Instance[]
  refreshEpoch: number
}

interface ActionOption {
  id: ManagementActionId
  label: string
  scope: string
  detail: string
}

interface ManagementSubmissionSnapshot {
  action: ManagementActionId
  resourceIds: string[]
  concurrencyLimit: number
}

const actionOptions: ActionOption[] = [
  { id: 'enable', label: '启用资源', scope: 'NewAPI / Sub2API / CLIProxyAPI', detail: '恢复所选渠道、账号或凭证的服务状态。' },
  { id: 'disable', label: '停用资源', scope: 'NewAPI / Sub2API / CLIProxyAPI', detail: '停止所选渠道、账号或凭证继续承接请求。' },
  { id: 'test_connection', label: '测试渠道连通性', scope: 'NewAPI 渠道', detail: '通过 NewAPI 向真实上游发送测试请求，并更新响应时间。' },
  { id: 'refresh_balance', label: '刷新渠道余额', scope: 'NewAPI 渠道', detail: '读取上游计费接口，并将最新余额写回 NewAPI。' },
  { id: 'pause_scheduling', label: '暂停账号调度', scope: 'Sub2API 账号', detail: '保持账号启用，但停止参与 Sub2API 请求调度。' },
  { id: 'resume_scheduling', label: '恢复账号调度', scope: 'Sub2API 账号', detail: '让账号重新参与 Sub2API 请求调度。' },
  { id: 'recover_state', label: '恢复账号运行态', scope: 'Sub2API 账号', detail: '清除错误、限流、过载和临时不可调度状态。' },
  { id: 'refresh_credential', label: '刷新 OAuth 凭据', scope: 'Sub2API OAuth 账号', detail: '立即刷新 OAuth 凭据并更新 Sub2API 中保存的状态。' },
  { id: 'reset_quota', label: '清除配额冷却', scope: 'CLIProxyAPI 凭证', detail: '清除凭证及模型的配额冷却状态，使其可重新尝试上游请求。' },
]

export function DeepManagementPage({ instances, refreshEpoch }: DeepManagementPageProps) {
  const resourceState = useManagementResources(refreshEpoch)
  const taskState = useManagementTasks(refreshEpoch)
  const [platform, setPlatform] = useState('')
  const [instanceId, setInstanceId] = useState('')
  const [kind, setKind] = useState('')
  const [status, setStatus] = useState('')
  const [query, setQuery] = useState('')
  const [action, setAction] = useState<ManagementActionId>('enable')
  const [concurrency, setConcurrency] = useState(2)
  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set())
  const [preview, setPreview] = useState<ManagementPreview | null>(null)
  const [confirmed, setConfirmed] = useState(false)
  const [previewing, setPreviewing] = useState(false)
  const [creating, setCreating] = useState(false)
  const [taskBusy, setTaskBusy] = useState<{ id: string; action: 'retry' | 'cancel' } | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const previewSequence = useRef(0)
  const previewRef = useRef<HTMLElement>(null)

  const instanceById = useMemo(
    () => new Map(instances.map((instance) => [instance.id, instance])),
    [instances],
  )
  const visibleInstances = useMemo(
    () => instances.filter((instance) => !platform || instance.kind === platform),
    [instances, platform],
  )
  const resourceKinds = useMemo(
    () => uniqueSorted(resourceState.resources.map((resource) => resource.kind)),
    [resourceState.resources],
  )
  const resourceStatuses = useMemo(
    () => uniqueSorted(resourceState.resources.map(resourceStatus)),
    [resourceState.resources],
  )
  const filteredResources = useMemo(() => {
    const needle = query.trim().toLocaleLowerCase('zh-CN')
    return resourceState.resources.filter((resource) => {
      const instance = instanceById.get(resource.instanceId)
      if (platform && instance?.kind !== platform) return false
      if (instanceId && resource.instanceId !== instanceId) return false
      if (kind && resource.kind !== kind) return false
      if (status && resourceStatus(resource) !== status) return false
      if (!needle) return true
      return [resource.displayName, resource.externalId, resource.kind, resource.status, instance?.name, instance?.kind]
        .some((value) => value?.toLocaleLowerCase('zh-CN').includes(needle))
    })
  }, [instanceById, instanceId, kind, platform, query, resourceState.resources, status])
  const actionCandidates = useMemo(() => selectedIds.size
    ? resourceState.resources.filter((resource) => selectedIds.has(resource.id))
    : filteredResources,
  [filteredResources, resourceState.resources, selectedIds])
  const availableActionOptions = useMemo(() => actionOptions.filter((option) =>
    actionCandidates.some((resource) => resourceSupportsAction(resource, instanceById.get(resource.instanceId), option.id))),
  [actionCandidates, instanceById])
  const selectedAction = availableActionOptions.find((candidate) => candidate.id === action) || availableActionOptions[0] || actionOptions[0]
  const allVisibleSelected = filteredResources.length > 0
    && filteredResources.every((resource) => selectedIds.has(resource.id))
  const someVisibleSelected = filteredResources.some((resource) => selectedIds.has(resource.id))
  const selectedTask = taskState.selectedTask?.id === taskState.selectedTaskId
    ? taskState.selectedTask
    : null

  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setNotice(null), 4600)
    return () => window.clearTimeout(timer)
  }, [notice])

  useEffect(() => {
    previewSequence.current += 1
    setPreview(null)
    setConfirmed(false)
  }, [action, selectedIds])

  useEffect(() => {
    if (!preview) return
    const frame = window.requestAnimationFrame(() => {
      previewRef.current?.focus({ preventScroll: true })
      previewRef.current?.scrollIntoView({ block: 'nearest' })
    })
    return () => window.cancelAnimationFrame(frame)
  }, [preview])

  useEffect(() => {
    const available = new Set(resourceState.resources.map((resource) => resource.id))
    setSelectedIds((current) => {
      const retained = new Set([...current].filter((id) => available.has(id)))
      return retained.size === current.size ? current : retained
    })
  }, [resourceState.resources])

  useEffect(() => {
    if (availableActionOptions.length && !availableActionOptions.some((option) => option.id === action)) {
      setAction(availableActionOptions[0].id)
    }
  }, [action, availableActionOptions])

  const toggleResource = (resourceId: string, checked: boolean) => {
    if (creating) return
    if (checked && !selectedIds.has(resourceId) && selectedIds.size >= 100) {
      setNotice('单个批量任务最多选择 100 个资源')
      return
    }
    setSelectedIds((current) => {
      const next = new Set(current)
      if (checked) next.add(resourceId)
      else next.delete(resourceId)
      return next
    })
  }

  const toggleVisibleResources = () => {
    if (creating) return
    setSelectedIds((current) => {
      const next = new Set(current)
      if (allVisibleSelected) {
        filteredResources.forEach((resource) => next.delete(resource.id))
        return next
      }
      let truncated = false
      for (const resource of filteredResources) {
        if (next.has(resource.id)) continue
        if (next.size >= 100) {
          truncated = true
          break
        }
        next.add(resource.id)
      }
      if (truncated) setNotice('已选满 100 个资源，其余资源未加入任务')
      return next
    })
  }

  const handlePreview = async () => {
    if (selectedIds.size === 0 || creating) return
    const sequence = ++previewSequence.current
    setPreviewing(true)
    setConfirmed(false)
    try {
      const result = await previewManagementTask(action, [...selectedIds])
      if (previewSequence.current !== sequence) return
      setPreview(result)
    } catch (error) {
      if (previewSequence.current === sequence) {
        setNotice(error instanceof Error ? error.message : '无法预览批量操作')
      }
    } finally {
      if (previewSequence.current === sequence) setPreviewing(false)
    }
  }

  const keepEligibleResources = () => {
    if (!preview || creating) return
    setSelectedIds(new Set(preview.items.filter((item) => item.eligible).map((item) => item.resourceId)))
  }

  const handleCreateTask = async () => {
    if (!preview || !confirmed || preview.blocked > 0 || preview.eligible === 0 || creating) return
    const submission: ManagementSubmissionSnapshot = {
      action,
      resourceIds: [...selectedIds],
      concurrencyLimit: concurrency,
    }
    const submittedIds = new Set(submission.resourceIds)
    setCreating(true)
    try {
      const task = await createManagementTask(submission)
      taskState.upsertTask(task)
      setNotice(`批量任务已创建，共 ${task.summary.total} 项`)
      setSelectedIds((current) => new Set([...current].filter((id) => !submittedIds.has(id))))
      setPreview((current) => current
        && current.action === submission.action
        && equalSets(new Set(current.items.map((item) => item.resourceId)), submittedIds)
        ? null
        : current)
      setConfirmed(false)
    } catch (error) {
      setNotice(error instanceof Error ? error.message : '创建批量任务失败')
    } finally {
      setCreating(false)
    }
  }

  const handleTaskAction = async (task: ManagementTask, taskAction: 'retry' | 'cancel') => {
    setTaskBusy({ id: task.id, action: taskAction })
    try {
      const updated = taskAction === 'retry'
        ? await retryManagementTask(task.id)
        : await cancelManagementTask(task.id)
      taskState.upsertTask(updated)
      setNotice(taskAction === 'retry' ? '失败项已重新进入队列' : '已请求取消，运行中的项目将完成当前请求')
    } catch (error) {
      setNotice(error instanceof Error ? error.message : taskAction === 'retry' ? '重试失败' : '取消失败')
    } finally {
      setTaskBusy(null)
    }
  }

  return (
    <div className="page-stack management-page">
      {notice ? <div className="toast" role="status">{notice}</div> : null}

      <section className="management-command-panel panel" aria-busy={creating}>
        <div className="section-heading management-command-heading">
          <div>
            <h2>批量操作工作台</h2>
            <p>官方管理接口动作、执行范围与并发策略</p>
          </div>
          <span className="management-selection-count">已选 <strong>{selectedIds.size}</strong> / 100</span>
        </div>

        <div className="management-command-grid">
          <label className="management-control-field management-action-field">
            <span>执行动作</span>
            <select value={action} onChange={(event) => setAction(event.target.value as ManagementActionId)} disabled={creating}>
              {availableActionOptions.map((option) => (
                <option key={option.id} value={option.id}>{option.label} · {option.scope}</option>
              ))}
            </select>
            <small>{selectedAction.detail}</small>
          </label>

          <div className="management-control-field">
            <span>并发上限</span>
            <div className="management-stepper" aria-label="任务并发上限">
              <button type="button" onClick={() => setConcurrency((value) => Math.max(1, value - 1))} disabled={creating || concurrency === 1} title="降低并发" aria-label="降低并发">
                <Minus size={15} />
              </button>
              <output>{concurrency}</output>
              <button type="button" onClick={() => setConcurrency((value) => Math.min(8, value + 1))} disabled={creating || concurrency === 8} title="提高并发" aria-label="提高并发">
                <Plus size={15} />
              </button>
            </div>
            <small>允许范围 1–8</small>
          </div>

          <div className="management-command-action">
            <button className="primary-button" type="button" onClick={() => void handlePreview()} disabled={selectedIds.size === 0 || previewing || creating}>
              {previewing ? <LoaderCircle size={16} className="spin" /> : <Eye size={16} />}
              预览影响
            </button>
          </div>
        </div>

        {preview ? (
          <PreviewBand
            sectionRef={previewRef}
            preview={preview}
            confirmed={confirmed}
            creating={creating}
            onConfirmed={(value) => { if (!creating) setConfirmed(value) }}
            onKeepEligible={keepEligibleResources}
            onCreate={() => void handleCreateTask()}
          />
        ) : null}

        <div className="management-filterbar">
          <label className="filter-field resource-search-field">
            <span>关键词</span>
            <span className="search-input-wrap">
              <Search size={14} />
              <input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="资源、实例或外部 ID" disabled={creating} />
              {query ? (
                <button className="search-clear-button" type="button" onClick={() => setQuery('')} title="清除搜索" aria-label="清除搜索" disabled={creating}><X size={13} /></button>
              ) : null}
            </span>
          </label>
          <FilterSelect label="平台" value={platform} onChange={(value) => { setPlatform(value); setInstanceId('') }} options={uniqueSorted(instances.map((instance) => instance.kind)).map((value) => ({ value, label: platformLabel(value as PlatformKind) }))} disabled={creating} />
          <FilterSelect label="实例" value={instanceId} onChange={setInstanceId} options={visibleInstances.map((instance) => ({ value: instance.id, label: instance.name }))} disabled={creating} />
          <FilterSelect label="资源类型" value={kind} onChange={setKind} options={resourceKinds.map((value) => ({ value, label: resourceKindLabel(value) }))} disabled={creating} />
          <FilterSelect label="状态" value={status} onChange={setStatus} options={resourceStatuses.map((value) => ({ value, label: resourceStatusLabel(value) }))} disabled={creating} />
        </div>

        <div className="management-resource-meta">
          <TriStateCheckbox
            checked={allVisibleSelected}
            indeterminate={!allVisibleSelected && someVisibleSelected}
            onChange={toggleVisibleResources}
            label="选择当前筛选结果"
            disabled={creating}
          />
          <span>筛选结果 {filteredResources.length} 项</span>
          {selectedIds.size > 0 ? <button className="text-button" type="button" onClick={() => setSelectedIds(new Set())} disabled={creating}>清空选择</button> : null}
          <button className="icon-button" type="button" title="刷新资源" aria-label="刷新资源" onClick={resourceState.reload} disabled={resourceState.loading || creating}>
            <RefreshCw size={15} className={resourceState.loading ? 'spin' : undefined} />
          </button>
        </div>

        <ResourceSelection
          resources={filteredResources}
          instanceById={instanceById}
          selectedIds={selectedIds}
          loading={resourceState.loading}
          error={resourceState.error}
          disabled={creating}
          onToggle={toggleResource}
          onRetry={resourceState.reload}
        />
      </section>

      <section className="management-task-panel panel">
        <div className="section-heading">
          <div>
            <h2>任务队列</h2>
            <p>持久化执行进度与最近 50 个批量任务</p>
          </div>
          <button className="icon-button" type="button" title="刷新任务" aria-label="刷新任务" onClick={taskState.reload} disabled={taskState.refreshing}>
            <RefreshCw size={15} className={taskState.refreshing ? 'spin' : undefined} />
          </button>
        </div>
        <TaskQueue
          tasks={taskState.tasks}
          selectedTaskId={taskState.selectedTaskId}
          loading={taskState.loading}
          error={taskState.error}
          onSelect={taskState.selectTask}
          onRetry={taskState.reload}
        />
      </section>

      {taskState.selectedTaskId ? (
        <TaskDetail
          task={selectedTask}
          busy={taskBusy}
          onRetry={() => selectedTask && void handleTaskAction(selectedTask, 'retry')}
          onCancel={() => selectedTask && void handleTaskAction(selectedTask, 'cancel')}
        />
      ) : null}
    </div>
  )
}

function ResourceSelection({
  resources,
  instanceById,
  selectedIds,
  loading,
  error,
  disabled,
  onToggle,
  onRetry,
}: {
  resources: ExternalResource[]
  instanceById: Map<string, Instance>
  selectedIds: Set<string>
  loading: boolean
  error: string | null
  disabled: boolean
  onToggle: (id: string, checked: boolean) => void
  onRetry: () => void
}) {
  if (loading) return <div className="management-request-state"><LoaderCircle size={18} className="spin" /><span>正在读取资源清单</span></div>
  if (error) return <RequestError message={error} onRetry={onRetry} />
  if (resources.length === 0) return <div className="management-request-state"><ListChecks size={20} /><strong>没有匹配资源</strong><span>调整筛选条件后结果会在此显示</span></div>

  return (
    <>
      <div className="management-resource-table-wrap">
        <table className="management-resource-table">
          <thead><tr><th aria-label="选择" /><th>资源</th><th>平台与实例</th><th>类型</th><th>状态</th><th>最近采集</th></tr></thead>
          <tbody>
            {resources.map((resource) => {
              const instance = instanceById.get(resource.instanceId)
              return (
                <tr key={resource.id} className={selectedIds.has(resource.id) ? 'selected' : undefined}>
                  <td><input type="checkbox" checked={selectedIds.has(resource.id)} onChange={(event) => onToggle(resource.id, event.target.checked)} aria-label={`选择 ${resource.displayName}`} disabled={disabled} /></td>
                  <td className="management-resource-name"><strong>{resource.displayName}</strong><small>{resource.externalId}</small></td>
                  <td><span className={`management-platform-mark platform-${instance?.kind || 'unknown'}`} />{instance ? `${platformLabel(instance.kind)} · ${instance.name}` : '未知实例'}</td>
                  <td>{resourceKindLabel(resource.kind)}</td>
                  <td><StatusPill status={resourceStatus(resource)} /></td>
                  <td>{formatRelative(resource.lastSeenAt)}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      <div className="management-resource-mobile-list">
        {resources.map((resource) => {
          const instance = instanceById.get(resource.instanceId)
          return (
            <label key={resource.id} className={selectedIds.has(resource.id) ? 'management-resource-mobile-row selected' : 'management-resource-mobile-row'}>
              <input type="checkbox" checked={selectedIds.has(resource.id)} onChange={(event) => onToggle(resource.id, event.target.checked)} disabled={disabled} />
              <span><strong>{resource.displayName}</strong><small>{instance?.name || '未知实例'} · {resourceKindLabel(resource.kind)}</small></span>
              <StatusPill status={resourceStatus(resource)} />
            </label>
          )
        })}
      </div>
    </>
  )
}

function PreviewBand({ sectionRef, preview, confirmed, creating, onConfirmed, onKeepEligible, onCreate }: {
  sectionRef: RefObject<HTMLElement | null>
  preview: ManagementPreview
  confirmed: boolean
  creating: boolean
  onConfirmed: (value: boolean) => void
  onKeepEligible: () => void
  onCreate: () => void
}) {
  const blocked = preview.items.filter((item) => !item.eligible)
  const executable = preview.eligible > 0 && preview.blocked === 0
  return (
    <section ref={sectionRef} className={`management-preview-band ${executable ? 'ready' : 'blocked'}`} tabIndex={-1} role="status" aria-live="polite" aria-atomic="true" aria-labelledby="management-preview-title">
      <div className="management-preview-summary">
        <span className="management-preview-icon">{executable ? <Check size={19} /> : <AlertTriangle size={19} />}</span>
        <div><strong id="management-preview-title">{preview.actionLabel || actionLabel(preview.action)}</strong><span>{executable ? '影响范围已通过校验' : `${preview.blocked} 项被阻止，任务尚不可提交`}</span></div>
      </div>
      <div className="management-impact-metrics">
        <span><strong>{preview.eligible}</strong> 可执行</span>
        <span><strong>{preview.blocked}</strong> 阻止</span>
        <span><strong>{preview.impact.instanceCount}</strong> 实例</span>
      </div>
      {blocked.length > 0 ? (
        <div className="management-blocker-list">
          {blocked.map((item) => <span key={item.resourceId}><Ban size={13} /><strong>{item.resourceName || item.resourceId}</strong>{blockReasonLabel(item.reason)}</span>)}
        </div>
      ) : (
        <label className="management-confirmation">
          <input type="checkbox" checked={confirmed} onChange={(event) => onConfirmed(event.target.checked)} disabled={creating} />
          <span>确认对 {preview.eligible} 个资源执行“{preview.actionLabel || actionLabel(preview.action)}”</span>
        </label>
      )}
      <div className="management-preview-actions">
        {blocked.length > 0 && preview.eligible > 0 ? <button className="secondary-button" type="button" onClick={onKeepEligible} disabled={creating}>仅保留可执行项</button> : null}
        <button className="primary-button" type="button" onClick={onCreate} disabled={!executable || !confirmed || creating}>
          {creating ? <LoaderCircle size={16} className="spin" /> : <Play size={16} />}
          创建任务
        </button>
      </div>
    </section>
  )
}

function TaskQueue({ tasks, selectedTaskId, loading, error, onSelect, onRetry }: {
  tasks: ManagementTask[]
  selectedTaskId: string | null
  loading: boolean
  error: string | null
  onSelect: (id: string) => void
  onRetry: () => void
}) {
  if (loading) return <div className="management-request-state"><LoaderCircle size={18} className="spin" /><span>正在读取任务队列</span></div>
  if (error) return <RequestError message={error} onRetry={onRetry} />
  if (tasks.length === 0) return <div className="management-request-state"><ListChecks size={20} /><strong>尚无批量任务</strong><span>通过上方影响预览后可创建任务</span></div>
  return (
    <>
      <div className="management-task-table-wrap">
        <table className="management-task-table">
          <thead><tr><th>动作</th><th>状态</th><th>进度</th><th>并发</th><th>创建时间</th><th aria-label="详情" /></tr></thead>
          <tbody>{tasks.map((task) => (
            <tr key={task.id} className={selectedTaskId === task.id ? 'selected' : undefined}>
              <td><button className="management-task-name" type="button" onClick={() => onSelect(task.id)}><strong>{task.actionLabel || actionLabel(task.action)}</strong><small>{shortId(task.id)}</small></button></td>
              <td><TaskStatus status={task.status} /></td>
              <td><TaskProgress task={task} /></td>
              <td>{task.concurrencyLimit}</td>
              <td>{formatDateTime(task.createdAt)}</td>
              <td><button className="icon-button" type="button" onClick={() => onSelect(task.id)} title="查看任务详情" aria-label="查看任务详情"><ChevronRight size={15} /></button></td>
            </tr>
          ))}</tbody>
        </table>
      </div>
      <div className="management-task-mobile-list">
        {tasks.map((task) => (
          <button key={task.id} type="button" className={selectedTaskId === task.id ? 'management-task-mobile-row selected' : 'management-task-mobile-row'} onClick={() => onSelect(task.id)}>
            <span><strong>{task.actionLabel || actionLabel(task.action)}</strong><small>{formatDateTime(task.createdAt)} · 并发 {task.concurrencyLimit}</small></span>
            <TaskStatus status={task.status} />
            <TaskProgress task={task} />
          </button>
        ))}
      </div>
    </>
  )
}

function TaskDetail({ task, busy, onRetry, onCancel }: {
  task: ManagementTask | null
  busy: { id: string; action: 'retry' | 'cancel' } | null
  onRetry: () => void
  onCancel: () => void
}) {
  if (!task) return <section className="management-detail-panel panel"><div className="management-request-state"><LoaderCircle size={18} className="spin" /><span>正在读取任务详情</span></div></section>
  const items = [...(task.items || [])].sort((left, right) => left.position - right.position)
  const canRetry = task.summary.failed > 0 && ['failed', 'partial'].includes(task.status)
    && items.some((item) => item.status === 'failed' && item.attempts < 100)
  const canCancel = ['queued', 'running'].includes(task.status)
  return (
    <section className="management-detail-panel panel">
      <div className="section-heading management-detail-heading">
        <div><h2>{task.actionLabel || actionLabel(task.action)}</h2><p>{shortId(task.id)} · {task.actor} · 创建于 {formatDateTime(task.createdAt)}</p></div>
        <div className="management-detail-actions">
          {canRetry ? <button className="secondary-button" type="button" onClick={onRetry} disabled={busy?.id === task.id}><RotateCcw size={15} className={busy?.id === task.id && busy.action === 'retry' ? 'spin' : undefined} />重试失败项</button> : null}
          {canCancel ? <button className="secondary-button danger-button" type="button" onClick={onCancel} disabled={busy?.id === task.id}><Square size={14} />取消任务</button> : null}
        </div>
      </div>
      <div className="management-detail-summary">
        <TaskStatus status={task.status} />
        <span>总计 <strong>{task.summary.total}</strong></span>
        <span className="success">成功 <strong>{task.summary.succeeded}</strong></span>
        <span className="failure">失败 <strong>{task.summary.failed}</strong></span>
        <span>等待 <strong>{task.summary.queued}</strong></span>
        <span>运行 <strong>{task.summary.running}</strong></span>
        <span>取消 <strong>{task.summary.canceled}</strong></span>
      </div>
      {items.length > 0 ? (
        <div className="management-item-list">
          {items.map((item) => (
            <div key={item.id} className="management-item-row">
              <span className={`management-item-indicator tone-${taskStatusTone(item.status)}`} />
              <span className="management-item-copy"><strong>{item.resourceName || item.resourceId}</strong><small>{item.instanceName || platformLabel(item.platform)} · {resourceKindLabel(item.resourceKind)}</small></span>
              <ItemStatus status={item.status} />
              <span className="management-item-attempts">尝试 {item.attempts}</span>
              <span className={item.errorCode ? 'management-item-error' : 'management-item-time'}>{item.errorCode ? errorCodeLabel(item.errorCode) : formatDateTime(item.finishedAt || item.startedAt)}</span>
            </div>
          ))}
        </div>
      ) : <div className="management-request-state"><span>任务明细正在准备</span></div>}
    </section>
  )
}

function TaskProgress({ task }: { task: ManagementTask }) {
  const completed = task.summary.succeeded + task.summary.failed + task.summary.canceled
  const percent = task.summary.total > 0 ? Math.round((completed / task.summary.total) * 100) : 0
  return <div className="management-progress"><span><i style={{ width: `${percent}%` }} /></span><small>{completed} / {task.summary.total}</small></div>
}

function TaskStatus({ status }: { status: ManagementTaskStatus }) {
  return <span className={`management-task-status tone-${taskStatusTone(status)}`}>{taskStatusLabel(status)}</span>
}

function ItemStatus({ status }: { status: ManagementTaskItemStatus }) {
  return <span className={`management-task-status tone-${taskStatusTone(status)}`}>{taskStatusLabel(status)}</span>
}

function StatusPill({ status }: { status: string }) {
  return <span className={`management-resource-status tone-${resourceStatusTone(status)}`}>{resourceStatusLabel(status)}</span>
}

function FilterSelect({ label, value, options, onChange, disabled = false }: { label: string; value: string; options: { value: string; label: string }[]; onChange: (value: string) => void; disabled?: boolean }) {
  return <label className="filter-field"><span>{label}</span><select value={value} onChange={(event) => onChange(event.target.value)} disabled={disabled}><option value="">全部</option>{options.map((option) => <option key={option.value} value={option.value}>{option.label}</option>)}</select></label>
}

function TriStateCheckbox({ checked, indeterminate, onChange, label, disabled = false }: { checked: boolean; indeterminate: boolean; onChange: () => void; label: string; disabled?: boolean }) {
  const ref = useRef<HTMLInputElement>(null)
  useEffect(() => { if (ref.current) ref.current.indeterminate = indeterminate }, [indeterminate])
  return <label className="management-select-all"><input ref={ref} type="checkbox" checked={checked} onChange={onChange} disabled={disabled} /><span>{label}</span></label>
}

function RequestError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className="management-request-state error"><AlertTriangle size={19} /><strong>数据加载失败</strong><span>{message}</span><button className="secondary-button" type="button" onClick={onRetry}><RefreshCw size={14} />重试</button></div>
}

function uniqueSorted(values: (string | undefined)[]) {
  return [...new Set(values.filter((value): value is string => Boolean(value)))].sort((left, right) => left.localeCompare(right, 'zh-CN'))
}

function equalSets(left: Set<string>, right: Set<string>) {
  if (left.size !== right.size) return false
  for (const value of left) if (!right.has(value)) return false
  return true
}

const actionCapabilityByPlatform: Partial<Record<ManagementActionId, Partial<Record<PlatformKind, string>>>> = {
  enable: { newapi: 'newapi.channel.status.write', sub2api: 'sub2api.account.status.write', cliproxyapi: 'cliproxyapi.auth_file.status.write' },
  disable: { newapi: 'newapi.channel.status.write', sub2api: 'sub2api.account.status.write', cliproxyapi: 'cliproxyapi.auth_file.status.write' },
  test_connection: { newapi: 'newapi.channel.test.execute' },
  refresh_balance: { newapi: 'newapi.channel.balance.read' },
  pause_scheduling: { sub2api: 'sub2api.account.scheduling.write' },
  resume_scheduling: { sub2api: 'sub2api.account.scheduling.write' },
  recover_state: { sub2api: 'sub2api.account.recover.write' },
  refresh_credential: { sub2api: 'sub2api.account.credential.refresh' },
  reset_quota: { cliproxyapi: 'cliproxyapi.auth_file.quota_reset.write' },
}

function resourceSupportsAction(resource: ExternalResource, instance: Instance | undefined, action: ManagementActionId) {
  if (!instance || resource.deletedAt) return false
  const kindMatches = action === 'enable' || action === 'disable'
    ? (instance.kind === 'newapi' && resource.kind === 'channel')
      || (instance.kind === 'sub2api' && resource.kind === 'account')
      || (instance.kind === 'cliproxyapi' && resource.kind === 'auth_file')
    : action === 'test_connection' || action === 'refresh_balance'
      ? instance.kind === 'newapi' && resource.kind === 'channel'
      : action === 'reset_quota'
        ? instance.kind === 'cliproxyapi' && resource.kind === 'auth_file'
        : instance.kind === 'sub2api' && resource.kind === 'account'
  if (!kindMatches) return false
  const wanted = actionCapabilityByPlatform[action]?.[instance.kind]
  if (!wanted) return false
  if (instance.capabilities.includes(wanted)) return true
  return !instance.capabilities.some((capability) => capability.includes('.'))
}

function resourceStatus(resource: ExternalResource) {
  return resource.deletedAt ? 'retired' : resource.status?.trim().toLowerCase() || 'unknown'
}

function platformLabel(platform: PlatformKind | string) {
  const labels: Record<string, string> = { newapi: 'NewAPI', sub2api: 'Sub2API', cliproxyapi: 'CLIProxyAPI', cpamp: 'CPAMP' }
  return labels[platform] || platform || '未知平台'
}

function resourceKindLabel(kind: string) {
  const labels: Record<string, string> = { channel: '渠道', account: '账号', auth_file: '凭证', collector: '采集器', api_key_usage: 'API Key 用量' }
  return labels[kind] || kind || '外部资源'
}

function resourceStatusLabel(status: string) {
  const labels: Record<string, string> = { active: '启用', enabled: '启用', disabled: '停用', inactive: '停用', available: '可用', unavailable: '不可用', healthy: '健康', degraded: '异常', error: '错误', retired: '已退役', unknown: '未知' }
  return labels[status] || status.replaceAll('_', ' ')
}

function resourceStatusTone(status: string) {
  if (['active', 'enabled', 'available', 'healthy', 'normal'].includes(status)) return 'success'
  if (['disabled', 'inactive', 'unknown', 'retired'].includes(status)) return 'neutral'
  if (['degraded', 'warning', 'cooldown', 'rate_limited'].includes(status)) return 'warning'
  return 'danger'
}

function actionLabel(action: ManagementActionId) {
  return actionOptions.find((option) => option.id === action)?.label || action
}

function taskStatusLabel(status: ManagementTaskStatus | ManagementTaskItemStatus) {
  const labels: Record<string, string> = { queued: '等待中', running: '执行中', cancel_requested: '取消中', succeeded: '已成功', partial: '部分成功', failed: '失败', canceled: '已取消' }
  return labels[status] || status
}

function taskStatusTone(status: ManagementTaskStatus | ManagementTaskItemStatus) {
  if (status === 'succeeded') return 'success'
  if (status === 'running' || status === 'cancel_requested') return 'active'
  if (status === 'queued' || status === 'canceled') return 'neutral'
  if (status === 'partial') return 'warning'
  return 'danger'
}

function blockReasonLabel(reason?: string) {
  const labels: Record<string, string> = {
    resource_not_found: '资源不存在', resource_retired: '资源已退役', instance_disabled: '实例已停用', credential_missing: '实例缺少管理凭据', connector_unavailable: '连接器不可用', management_unsupported: '平台不支持管理操作', action_unavailable: '当前资源状态不支持此动作', action_scope_mismatch: '与本次任务的平台或资源类型不一致',
  }
  return labels[reason || ''] || reason?.replaceAll('_', ' ') || '不可执行'
}

function errorCodeLabel(code: string) {
	const labels: Record<string, string> = { resource_busy: '资源正忙', request_canceled: '请求已取消', request_timeout: '请求超时', execution_failed: '执行失败', execution_outcome_unknown: '执行结果未知，请核对远端状态后再决定是否重试', retry_limit_exceeded: '已达到 100 次尝试上限', remote_unavailable: '远端不可用', unauthorized: '管理凭据无效', resource_missing: '远端资源不存在' }
	return labels[code] || code.replaceAll('_', ' ')
}

function shortId(id: string) {
  return id.length > 12 ? `${id.slice(0, 8)}…` : id
}
