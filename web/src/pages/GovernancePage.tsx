import { useState, type FormEvent } from 'react'
import {
  AlertTriangle,
  CalendarClock,
  Check,
  CheckCircle2,
  ChevronRight,
  CircleDot,
  Clock3,
  FileDiff,
  History,
  LoaderCircle,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import {
  approveGovernanceChange,
  captureConfigSnapshots,
  createDesiredStateTemplate,
  createMaintenanceWindow,
  createRunbookBinding,
  deleteDesiredStateTemplate,
  deleteMaintenanceWindow,
  deleteRunbookBinding,
  dismissAutomationSuggestion,
  evaluateDesiredStateTemplate,
  getConfigSnapshotDiffs,
  rejectGovernanceChange,
  submitAutomationSuggestion,
  updateDesiredStateTemplate,
  updateMaintenanceWindow,
  updateRunbookBinding,
} from '../api'
import { useAuth } from '../auth/AuthContext'
import { useGovernance } from '../hooks/useGovernance'
import { formatDateTime, formatRelative } from '../lib/format'
import type {
  AutomationSuggestion,
  ConfigSnapshot,
  ConfigSnapshotDiff,
  DesiredStateTemplate,
  GovernanceChange,
  Instance,
  MaintenanceWindow,
  PlatformKind,
  RunbookBinding,
} from '../types'
import './GovernancePage.css'

type GovernanceTab = 'drift' | 'templates' | 'changes' | 'automation'
type TemplatePreset = 'newapi-routing' | 'cpa-retry' | 'sub2api-account-groups' | 'sub2api-group-status'

interface GovernancePageProps {
  instances: Instance[]
  refreshEpoch: number
}

const tabs: { id: GovernanceTab; label: string; icon: typeof FileDiff }[] = [
  { id: 'drift', label: '漂移与建议', icon: FileDiff },
  { id: 'templates', label: '期望状态', icon: ShieldCheck },
  { id: 'changes', label: '变更与审批', icon: History },
  { id: 'automation', label: '自动化策略', icon: CalendarClock },
]

const presetMeta: Record<TemplatePreset, { label: string; platform: PlatformKind; resourceKind: string; formId: string }> = {
  'newapi-routing': { label: 'NewAPI 渠道标准路由', platform: 'newapi', resourceKind: 'channel', formId: 'channel-routing' },
  'cpa-retry': { label: 'CLIProxyAPI 标准重试策略', platform: 'cliproxyapi', resourceKind: 'cli_config', formId: 'configuration' },
  'sub2api-account-groups': { label: 'Sub2API 账号标准分组', platform: 'sub2api', resourceKind: 'account', formId: 'account-groups' },
  'sub2api-group-status': { label: 'Sub2API 分组标准状态', platform: 'sub2api', resourceKind: 'group', formId: 'group-settings' },
}

export function GovernancePage({ instances, refreshEpoch }: GovernancePageProps) {
  const { can } = useAuth()
  const canManage = can('governance.manage')
  const canApprove = can('approvals.approve')
  const { overview, loading, refreshing, error, reload } = useGovernance(refreshEpoch)
  const [tab, setTab] = useState<GovernanceTab>('drift')
  const [busy, setBusy] = useState<string | null>(null)
  const [notice, setNotice] = useState<{ tone: 'success' | 'error'; message: string } | null>(null)
  const [submission, setSubmission] = useState<AutomationSuggestion | null>(null)
  const [changeDetail, setChangeDetail] = useState<GovernanceChange | null>(null)
  const [snapshotDetail, setSnapshotDetail] = useState<{ snapshot: ConfigSnapshot; diffs: ConfigSnapshotDiff[] } | null>(null)

  async function run(key: string, action: () => Promise<unknown>, message: string) {
    setBusy(key)
    setNotice(null)
    try {
      await action()
      setNotice({ tone: 'success', message })
      reload()
      return true
    } catch (requestError: unknown) {
      setNotice({ tone: 'error', message: requestError instanceof Error ? requestError.message : '操作失败' })
      return false
    } finally {
      setBusy(null)
    }
  }

  async function inspectSnapshot(snapshot: ConfigSnapshot) {
    setNotice(null)
    setBusy(`snapshot:${snapshot.id}`)
    try {
      const diffs = await getConfigSnapshotDiffs(snapshot.id)
      setSnapshotDetail({ snapshot, diffs })
    } catch (requestError: unknown) {
      setNotice({ tone: 'error', message: requestError instanceof Error ? requestError.message : '无法加载字段差异' })
    } finally {
      setBusy(null)
    }
  }

  const summary = overview?.summary
  const pendingChanges = overview?.changes.filter((change) => change.status === 'pending_approval') || []
  const activeSuggestions = overview?.suggestions.filter((suggestion) => suggestion.status === 'suggested') || []

  return (
    <div className="governance-page page-stack">
      <section className="governance-commandbar" aria-label="治理操作">
        <div className="governance-command-copy">
          <ShieldCheck size={20} />
          <span>
            <strong>建议优先模式</strong>
            <small>采集、漂移和运行手册只生成建议，批准后才进入执行队列</small>
          </span>
        </div>
        <div className="governance-command-actions">
          {canManage ? <button
            className="secondary-button"
            type="button"
            disabled={busy !== null}
            onClick={() => void run('capture', () => captureConfigSnapshots(), '配置快照与漂移评估已完成')}
          >
            {busy === 'capture' ? <LoaderCircle className="spin" size={16} /> : <FileDiff size={16} />}
            立即快照
          </button> : null}
          <button className="icon-button" type="button" title="刷新治理数据" aria-label="刷新治理数据" disabled={refreshing} onClick={reload}>
            <RefreshCw className={refreshing ? 'spin' : undefined} size={17} />
          </button>
        </div>
      </section>

      <section className="governance-kpis" aria-label="治理摘要">
        <GovernanceKPI label="24 小时快照" value={summary?.snapshots24h ?? 0} icon={FileDiff} />
        <GovernanceKPI label="开放漂移" value={summary?.openDrifts ?? 0} icon={AlertTriangle} tone={summary?.openDrifts ? 'warning' : 'healthy'} />
        <GovernanceKPI label="待处理建议" value={summary?.suggestions ?? 0} icon={Sparkles} tone={summary?.suggestions ? 'active' : 'neutral'} />
        <GovernanceKPI label="待审批" value={summary?.pendingApprovals ?? 0} icon={ShieldCheck} tone={summary?.pendingApprovals ? 'warning' : 'neutral'} />
        <GovernanceKPI label="计划中" value={summary?.scheduledChanges ?? 0} icon={CalendarClock} tone="active" />
        <GovernanceKPI label="失败待处理" value={summary?.failedChanges ?? 0} icon={RotateCcw} tone={summary?.failedChanges ? 'danger' : 'neutral'} />
      </section>

      <div className="governance-tabs" role="tablist" aria-label="配置治理视图">
        {tabs.map(({ id, label, icon: Icon }) => (
          <button key={id} type="button" role="tab" aria-selected={tab === id} className={tab === id ? 'active' : ''} onClick={() => setTab(id)}>
            <Icon size={15} />
            <span>{label}</span>
            {id === 'drift' && activeSuggestions.length > 0 ? <b>{activeSuggestions.length}</b> : null}
            {id === 'changes' && pendingChanges.length > 0 ? <b>{pendingChanges.length}</b> : null}
          </button>
        ))}
      </div>

      {error && !overview ? <RequestState title="治理数据不可用" detail={error} onRetry={reload} /> : null}
      {loading && !overview ? <RequestState title="正在读取治理状态" detail="加载快照、漂移、建议与审批队列" loading /> : null}

      {overview && tab === 'drift' ? (
        <DriftView
          suggestions={activeSuggestions}
          drifts={overview.drifts}
          snapshots={overview.snapshots}
          busy={busy}
          canManage={canManage}
          onSubmit={(suggestion) => {
            setNotice(null)
            setSubmission(suggestion)
          }}
          onDismiss={(suggestion) => void run(`dismiss:${suggestion.id}`, () => dismissAutomationSuggestion(suggestion.id), '建议已忽略')}
          onSnapshot={(snapshot) => void inspectSnapshot(snapshot)}
        />
      ) : null}

      {overview && tab === 'templates' ? (
        <TemplateView
          instances={instances}
          templates={overview.templates}
          busy={busy}
          canManage={canManage}
          onCreate={(input) => run('template:create', () => createDesiredStateTemplate(input), '期望状态模板已创建')}
          onToggle={(template) => run(`template:${template.id}`, () => updateDesiredStateTemplate(template.id, {
            name: template.name,
            platform: template.platform,
            instanceId: template.instanceId,
            resourceKind: template.resourceKind,
            formId: template.formId,
            desiredValues: template.desiredValues,
            severity: template.severity,
            enabled: !template.enabled,
            revision: template.revision,
          }), `模板已${template.enabled ? '停用' : '启用'}`)}
          onEvaluate={(template) => run(`evaluate:${template.id}`, () => evaluateDesiredStateTemplate(template.id), '模板漂移已重新评估')}
          onDelete={(template) => run(`template:${template.id}`, () => deleteDesiredStateTemplate(template.id), '期望状态模板已删除')}
        />
      ) : null}

      {overview && tab === 'changes' ? (
        <ChangesView changes={overview.changes} onInspect={(change) => {
          setNotice(null)
          setChangeDetail(change)
        }} />
      ) : null}

      {overview && tab === 'automation' ? (
        <AutomationView
          instances={instances}
          windows={overview.maintenanceWindows}
          runbooks={overview.runbooks}
          busy={busy}
          canManage={canManage}
          onCreateWindow={(input) => run('window:create', () => createMaintenanceWindow(input), '维护窗口已创建')}
          onToggleWindow={(window) => run(`window:${window.id}`, () => updateMaintenanceWindow(window.id, {
            name: window.name, instanceId: window.instanceId, timezone: window.timezone,
            weekdays: window.weekdays, startMinute: window.startMinute, durationMinutes: window.durationMinutes,
            enabled: !window.enabled, revision: window.revision,
          }), `维护窗口已${window.enabled ? '停用' : '启用'}`)}
          onDeleteWindow={(window) => run(`window:${window.id}`, () => deleteMaintenanceWindow(window.id), '维护窗口已删除')}
          onCreateRunbook={(input) => run('runbook:create', () => createRunbookBinding(input), '运行手册绑定已创建')}
          onToggleRunbook={(runbook) => run(`runbook:${runbook.id}`, () => updateRunbookBinding(runbook.id, {
            name: runbook.name, alertRuleType: runbook.alertRuleType, platform: runbook.platform,
            resourceKind: runbook.resourceKind, actionId: runbook.actionId,
            notifyOnFailure: runbook.notifyOnFailure, enabled: !runbook.enabled, revision: runbook.revision,
          }), `运行手册已${runbook.enabled ? '停用' : '启用'}`)}
          onDeleteRunbook={(runbook) => run(`runbook:${runbook.id}`, () => deleteRunbookBinding(runbook.id), '运行手册已删除')}
        />
      ) : null}

      {notice ? <div className={`governance-toast ${notice.tone}`} role="status"><span>{notice.message}</span><button type="button" aria-label="关闭提示" onClick={() => setNotice(null)}><X size={14} /></button></div> : null}
      {canManage && submission ? (
        <SuggestionDialog
          suggestion={submission}
          windows={overview?.maintenanceWindows || []}
          busy={busy === `submit:${submission.id}`}
          onClose={() => setSubmission(null)}
          onSubmit={async (input) => {
            const succeeded = await run(`submit:${submission.id}`, () => submitAutomationSuggestion(submission.id, input), '建议已提交审批，尚未执行')
            if (succeeded) {
              setSubmission(null)
              setTab('changes')
            }
          }}
        />
      ) : null}
      {changeDetail ? (
        <ChangeDialog
          change={changeDetail}
          busy={busy === `change:${changeDetail.id}`}
          canApprove={canApprove}
          onClose={() => setChangeDetail(null)}
          onApprove={async () => {
            const succeeded = await run(`change:${changeDetail.id}`, () => approveGovernanceChange(changeDetail.id), '变更已明确批准并进入计划队列')
            if (succeeded) setChangeDetail(null)
          }}
          onReject={async () => {
            const succeeded = await run(`change:${changeDetail.id}`, () => rejectGovernanceChange(changeDetail.id), '变更已拒绝')
            if (succeeded) setChangeDetail(null)
          }}
        />
      ) : null}
      {snapshotDetail ? <SnapshotDialog detail={snapshotDetail} onClose={() => setSnapshotDetail(null)} /> : null}
    </div>
  )
}

function GovernanceKPI({ label, value, icon: Icon, tone = 'neutral' }: { label: string; value: number; icon: typeof FileDiff; tone?: string }) {
  return <div className={`governance-kpi tone-${tone}`}><span><Icon size={16} />{label}</span><strong>{value}</strong></div>
}

function RequestState({ title, detail, loading = false, onRetry }: { title: string; detail: string; loading?: boolean; onRetry?: () => void }) {
  return <section className="panel governance-request-state">{loading ? <LoaderCircle className="spin" size={22} /> : <AlertTriangle size={22} />}<strong>{title}</strong><span>{detail}</span>{onRetry ? <button className="secondary-button" type="button" onClick={onRetry}>重试</button> : null}</section>
}

function DriftView({ suggestions, drifts, snapshots, busy, canManage, onSubmit, onDismiss, onSnapshot }: {
  suggestions: AutomationSuggestion[]
  drifts: NonNullable<ReturnType<typeof useGovernance>['overview']>['drifts']
  snapshots: ConfigSnapshot[]
  busy: string | null
  canManage: boolean
  onSubmit: (suggestion: AutomationSuggestion) => void
  onDismiss: (suggestion: AutomationSuggestion) => void
  onSnapshot: (snapshot: ConfigSnapshot) => void
}) {
  const openDrifts = drifts.filter((drift) => drift.status === 'open')
  return <div className="governance-view-stack">
    <section className="panel">
      <div className="section-heading"><div><h2>待处理建议</h2><p>来源于配置漂移与告警运行手册，不会自动执行</p></div><span className="section-count">{suggestions.length}</span></div>
      {suggestions.length === 0 ? <EmptyRow icon={CheckCircle2} title="当前没有待处理建议" detail="下一次资源采集或告警评估后会自动更新" /> : <div className="governance-suggestion-list">
        {suggestions.map((suggestion) => <article className="governance-suggestion-row" key={suggestion.id}>
          <span className={`governance-source source-${suggestion.sourceType}`}><SuggestionSourceIcon source={suggestion.sourceType} />{suggestion.sourceType === 'config_drift' ? '配置漂移' : '告警手册'}</span>
          <div className="governance-row-copy"><strong>{suggestion.title}</strong><small>{suggestion.instanceName} · {suggestion.reason}</small></div>
          <span className="governance-confidence">{suggestion.confidence === 'exact' ? '精确' : '高可信'}建议</span>
          <div className="governance-row-actions" hidden={!canManage}>
            <button className="text-button" type="button" disabled={busy !== null} onClick={() => onDismiss(suggestion)}>忽略</button>
            <button className="primary-button" type="button" disabled={busy !== null} onClick={() => onSubmit(suggestion)}><ShieldCheck size={15} />提交审批</button>
          </div>
        </article>)}
      </div>}
    </section>

    <section className="panel">
      <div className="section-heading"><div><h2>字段级漂移</h2><p>最新快照与期望状态模板的逐字段比较</p></div><span className="section-count">{openDrifts.length}</span></div>
      {openDrifts.length === 0 ? <EmptyRow icon={CheckCircle2} title="配置符合期望状态" detail="尚未配置模板的资源不会计入漂移" /> : <div className="governance-table-wrap"><table className="governance-table drift-table"><thead><tr><th>资源</th><th>模板 / 字段</th><th>实际值</th><th>期望值</th><th>发现时间</th></tr></thead><tbody>
        {openDrifts.map((drift) => <tr key={drift.id}><td><strong>{drift.resourceName}</strong><small>{drift.instanceName}</small></td><td><span className={`severity-mark severity-${drift.severity}`} />{drift.templateName}<small>{drift.fieldPath}</small></td><td><code>{formatConfigValue(drift.actualValue)}</code></td><td><code>{formatConfigValue(drift.expectedValue)}</code></td><td>{formatRelative(drift.lastDetectedAt)}</td></tr>)}
      </tbody></table></div>}
    </section>

    <section className="panel">
      <div className="section-heading"><div><h2>最近配置快照</h2><p>未变化配置每 6 小时保留一次，字段变化立即留档</p></div><span className="section-count">{snapshots.length}</span></div>
      {snapshots.length === 0 ? <EmptyRow icon={FileDiff} title="尚无配置快照" detail="点击“立即快照”或等待资源采集完成" /> : <div className="governance-table-wrap"><table className="governance-table snapshot-table"><thead><tr><th>资源</th><th>固定表单</th><th>字段覆盖</th><th>来源</th><th>时间</th><th /></tr></thead><tbody>
        {snapshots.map((snapshot) => <tr key={snapshot.id}><td><strong>{snapshot.resourceName}</strong><small>{snapshot.instanceName}</small></td><td><code>{snapshot.formId}</code></td><td>{snapshot.fieldCoverage.length} / {snapshot.fieldCoverage.length + snapshot.missingFields.length}{snapshot.missingFields.length ? <small className="missing-fields">缺少 {snapshot.missingFields.join('、')}</small> : null}</td><td>{snapshotSourceLabel(snapshot.source)}</td><td>{formatDateTime(snapshot.observedAt)}</td><td><button className="icon-button" type="button" title="查看字段差异" aria-label={`查看 ${snapshot.resourceName} 的字段差异`} onClick={() => onSnapshot(snapshot)}>{busy === `snapshot:${snapshot.id}` ? <LoaderCircle className="spin" size={15} /> : <ChevronRight size={16} />}</button></td></tr>)}
      </tbody></table></div>}
    </section>
  </div>
}

function TemplateView({ instances, templates, busy, canManage, onCreate, onToggle, onEvaluate, onDelete }: {
  instances: Instance[]
  templates: DesiredStateTemplate[]
  busy: string | null
  canManage: boolean
  onCreate: (input: Parameters<typeof createDesiredStateTemplate>[0]) => Promise<boolean>
  onToggle: (template: DesiredStateTemplate) => Promise<boolean>
  onEvaluate: (template: DesiredStateTemplate) => Promise<boolean>
  onDelete: (template: DesiredStateTemplate) => Promise<boolean>
}) {
  const [preset, setPreset] = useState<TemplatePreset>('newapi-routing')
  const [name, setName] = useState(presetMeta[preset].label)
  const [instanceId, setInstanceId] = useState('')
  const [severity, setSeverity] = useState<'info' | 'warning' | 'critical'>('warning')
  const [weight, setWeight] = useState('10')
  const [priority, setPriority] = useState('0')
  const [models, setModels] = useState('gpt-4.1,gpt-4o')
  const [groups, setGroups] = useState('default')
  const [requestRetry, setRequestRetry] = useState('3')
  const [retryInterval, setRetryInterval] = useState('30')
  const [strategy, setStrategy] = useState('round-robin')
  const [groupIds, setGroupIds] = useState('1')
  const [groupStatus, setGroupStatus] = useState('active')

  const meta = presetMeta[preset]
  const scopedInstances = instances.filter((instance) => instance.kind === meta.platform)

  function changePreset(value: TemplatePreset) {
    setPreset(value)
    setName(presetMeta[value].label)
    setInstanceId('')
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    let desiredValues: Record<string, unknown>
    if (preset === 'newapi-routing') desiredValues = { weight: Number(weight), priority: Number(priority), models: csvList(models), groups: csvList(groups) }
    else if (preset === 'cpa-retry') desiredValues = { requestRetry: Number(requestRetry), maxRetryIntervalSeconds: Number(retryInterval), routingStrategy: strategy }
    else if (preset === 'sub2api-account-groups') desiredValues = { groupIds: csvList(groupIds) }
    else desiredValues = { status: groupStatus }
    await onCreate({ name, platform: meta.platform, instanceId: instanceId || undefined, resourceKind: meta.resourceKind, formId: meta.formId, desiredValues, severity, enabled: true })
  }

  return <div className="governance-template-layout">
    <section className="panel governance-editor-panel">
      <div className="section-heading"><div><h2>新增期望状态</h2><p>仅开放连接器固定表单中的白名单字段</p></div><Plus size={17} /></div>
      <form className="governance-editor-form" onSubmit={(event) => void submit(event)} hidden={!canManage}>
        <label className="form-field">模板类型<select value={preset} onChange={(event) => changePreset(event.target.value as TemplatePreset)}>{Object.entries(presetMeta).map(([value, item]) => <option value={value} key={value}>{item.label}</option>)}</select></label>
        <label className="form-field">模板名称<input value={name} onChange={(event) => setName(event.target.value)} required maxLength={160} /></label>
        <div className="governance-editor-grid">
          <label className="form-field">实例范围<select value={instanceId} onChange={(event) => setInstanceId(event.target.value)}><option value="">该平台全部实例</option>{scopedInstances.map((instance) => <option value={instance.id} key={instance.id}>{instance.name}</option>)}</select></label>
          <label className="form-field">漂移级别<select value={severity} onChange={(event) => setSeverity(event.target.value as typeof severity)}><option value="info">信息</option><option value="warning">警告</option><option value="critical">严重</option></select></label>
        </div>
        {preset === 'newapi-routing' ? <><div className="governance-editor-grid"><label className="form-field">标准权重<input type="number" min="0" max="1000000" value={weight} onChange={(event) => setWeight(event.target.value)} required /></label><label className="form-field">标准优先级<input type="number" min="-999" max="1000000" value={priority} onChange={(event) => setPriority(event.target.value)} required /></label></div><label className="form-field">模型列表<input value={models} onChange={(event) => setModels(event.target.value)} required /><small>使用英文逗号分隔</small></label><label className="form-field">分组列表<input value={groups} onChange={(event) => setGroups(event.target.value)} required /></label></> : null}
        {preset === 'cpa-retry' ? <><div className="governance-editor-grid"><label className="form-field">重试次数<input type="number" min="0" max="10" value={requestRetry} onChange={(event) => setRequestRetry(event.target.value)} required /></label><label className="form-field">最大间隔（秒）<input type="number" min="0" max="3600" value={retryInterval} onChange={(event) => setRetryInterval(event.target.value)} required /></label></div><label className="form-field">路由策略<select value={strategy} onChange={(event) => setStrategy(event.target.value)}><option value="round-robin">轮询</option><option value="fill-first">优先填满</option></select></label></> : null}
        {preset === 'sub2api-account-groups' ? <label className="form-field">标准分组 ID<input value={groupIds} onChange={(event) => setGroupIds(event.target.value)} required /><small>使用英文逗号分隔</small></label> : null}
        {preset === 'sub2api-group-status' ? <label className="form-field">标准状态<select value={groupStatus} onChange={(event) => setGroupStatus(event.target.value)}><option value="active">启用</option><option value="inactive">停用</option></select></label> : null}
        <button className="primary-button" type="submit" disabled={busy !== null}>{busy === 'template:create' ? <LoaderCircle className="spin" size={15} /> : <Plus size={15} />}创建并评估</button>
      </form>
    </section>

    <section className="panel governance-policy-list-panel">
      <div className="section-heading"><div><h2>期望状态模板</h2><p>模板更新后会立即重新评估最新快照</p></div><span className="section-count">{templates.length}</span></div>
      {templates.length === 0 ? <EmptyRow icon={ShieldCheck} title="尚未设置期望状态" detail="从左侧固定模板开始建立配置基线" /> : <div className="governance-policy-list">{templates.map((template) => <article className="governance-policy-row" key={template.id}>
        <span className={`policy-state ${template.enabled ? 'enabled' : ''}`}><CircleDot size={14} />{template.enabled ? '启用' : '停用'}</span>
        <div className="governance-row-copy"><strong>{template.name}</strong><small>{template.instanceName || platformLabel(template.platform)} · {template.resourceKind} / {template.formId}</small><code>{formatConfigValue(template.desiredValues)}</code></div>
        <span className={`severity-label severity-${template.severity}`}>{severityLabel(template.severity)}</span>
        <div className="governance-icon-actions" hidden={!canManage}><button className="icon-button" title="重新评估" aria-label={`重新评估 ${template.name}`} type="button" disabled={busy !== null} onClick={() => void onEvaluate(template)}><Play size={15} /></button><button className="icon-button" title={template.enabled ? '停用' : '启用'} aria-label={`${template.enabled ? '停用' : '启用'} ${template.name}`} type="button" disabled={busy !== null} onClick={() => void onToggle(template)}>{template.enabled ? <X size={15} /> : <Check size={15} />}</button><button className="icon-button danger-button" title="删除" aria-label={`删除 ${template.name}`} type="button" disabled={busy !== null} onClick={() => void onDelete(template)}><Trash2 size={15} /></button></div>
      </article>)}</div>}
    </section>
  </div>
}

function ChangesView({ changes, onInspect }: { changes: GovernanceChange[]; onInspect: (change: GovernanceChange) => void }) {
  return <section className="panel"><div className="section-heading"><div><h2>治理变更时间线</h2><p>从待审批、计划执行到验证与回滚的完整审计链</p></div><span className="section-count">{changes.length}</span></div>{changes.length === 0 ? <EmptyRow icon={History} title="尚无治理变更" detail="从待处理建议提交审批后会出现在这里" /> : <div className="governance-change-list">{changes.map((change) => <button type="button" className={`governance-change-row status-${change.status}`} key={change.id} onClick={() => onInspect(change)}><span className="change-indicator" /><div className="governance-row-copy"><strong>{change.actionLabel}</strong><small>{change.resourceName} · {change.instanceName}</small></div><span className={`change-status status-${change.status}`}>{changeStatusLabel(change.status)}</span><span className="change-schedule">{change.scheduledFor ? <><CalendarClock size={13} />{formatDateTime(change.scheduledFor)}</> : <><Clock3 size={13} />批准后执行</>}</span><span className="change-time">{formatRelative(change.updatedAt)}</span><ChevronRight size={16} /></button>)}</div>}</section>
}

function AutomationView({ instances, windows, runbooks, busy, canManage, onCreateWindow, onToggleWindow, onDeleteWindow, onCreateRunbook, onToggleRunbook, onDeleteRunbook }: {
  instances: Instance[]
  windows: MaintenanceWindow[]
  runbooks: RunbookBinding[]
  busy: string | null
  canManage: boolean
  onCreateWindow: (input: Parameters<typeof createMaintenanceWindow>[0]) => Promise<boolean>
  onToggleWindow: (window: MaintenanceWindow) => Promise<boolean>
  onDeleteWindow: (window: MaintenanceWindow) => Promise<boolean>
  onCreateRunbook: (input: Parameters<typeof createRunbookBinding>[0]) => Promise<boolean>
  onToggleRunbook: (runbook: RunbookBinding) => Promise<boolean>
  onDeleteRunbook: (runbook: RunbookBinding) => Promise<boolean>
}) {
  const [windowName, setWindowName] = useState('工作日低峰维护')
  const [windowInstance, setWindowInstance] = useState('')
  const [windowTime, setWindowTime] = useState('02:00')
  const [windowDuration, setWindowDuration] = useState('60')
  const [weekdays, setWeekdays] = useState([1, 2, 3, 4, 5])
  const [runbookName, setRunbookName] = useState('Sub2API 账号不可调度恢复')
  const [runbookPlatform, setRunbookPlatform] = useState<PlatformKind>('sub2api')
  const [resourceKind, setResourceKind] = useState('account')
  const [actionId, setActionId] = useState<'recover_state' | 'refresh_credential' | 'refresh_balance' | 'test_connection'>('recover_state')

  async function submitWindow(event: FormEvent) {
    event.preventDefault()
    const [hours, minutes] = windowTime.split(':').map(Number)
    await onCreateWindow({ name: windowName, instanceId: windowInstance || undefined, timezone: 'Asia/Hong_Kong', weekdays, startMinute: hours * 60 + minutes, durationMinutes: Number(windowDuration), enabled: true })
  }
  async function submitRunbook(event: FormEvent) {
    event.preventDefault()
    await onCreateRunbook({ name: runbookName, alertRuleType: 'resource_unavailable', platform: runbookPlatform, resourceKind, actionId, notifyOnFailure: true, enabled: true })
  }
  return <div className="governance-automation-grid" data-read-only={!canManage}>
    <section className="panel"><div className="section-heading"><div><h2>维护窗口</h2><p>已批准变更仅在允许的时间段领取</p></div><span className="section-count">{windows.length}</span></div><form className="governance-inline-form" onSubmit={(event) => void submitWindow(event)}><label className="form-field">窗口名称<input value={windowName} onChange={(event) => setWindowName(event.target.value)} required /></label><label className="form-field">实例范围<select value={windowInstance} onChange={(event) => setWindowInstance(event.target.value)}><option value="">全部实例</option>{instances.map((instance) => <option value={instance.id} key={instance.id}>{instance.name}</option>)}</select></label><div className="governance-editor-grid"><label className="form-field">开始时间<input type="time" value={windowTime} onChange={(event) => setWindowTime(event.target.value)} required /></label><label className="form-field">持续分钟<input type="number" min="1" max="1440" value={windowDuration} onChange={(event) => setWindowDuration(event.target.value)} required /></label></div><fieldset className="weekday-picker"><legend>重复日期</legend>{['日', '一', '二', '三', '四', '五', '六'].map((label, day) => <label key={label}><input type="checkbox" checked={weekdays.includes(day)} onChange={() => setWeekdays((current) => current.includes(day) ? current.filter((item) => item !== day) : [...current, day].sort())} /><span>{label}</span></label>)}</fieldset><button className="primary-button" type="submit" disabled={busy !== null}><Plus size={15} />新增窗口</button></form><div className="governance-policy-list compact">{windows.map((window) => <article className="governance-policy-row" key={window.id}><span className={`policy-state ${window.enabled ? 'enabled' : ''}`}>{window.enabled ? '启用' : '停用'}</span><div className="governance-row-copy"><strong>{window.name}</strong><small>{window.instanceName || '全部实例'} · {weekdayLabel(window.weekdays)} · {minuteLabel(window.startMinute)} / {window.durationMinutes} 分钟</small></div><div className="governance-icon-actions"><button className="icon-button" type="button" title={window.enabled ? '停用' : '启用'} onClick={() => void onToggleWindow(window)}>{window.enabled ? <X size={15} /> : <Check size={15} />}</button><button className="icon-button danger-button" type="button" title="删除" onClick={() => void onDeleteWindow(window)}><Trash2 size={15} /></button></div></article>)}</div></section>
    <section className="panel"><div className="section-heading"><div><h2>告警运行手册</h2><p>匹配资源后只产生恢复建议，失败再通知人工</p></div><span className="section-count">{runbooks.length}</span></div><form className="governance-inline-form" onSubmit={(event) => void submitRunbook(event)}><label className="form-field">手册名称<input value={runbookName} onChange={(event) => setRunbookName(event.target.value)} required /></label><div className="governance-editor-grid"><label className="form-field">平台<select value={runbookPlatform} onChange={(event) => setRunbookPlatform(event.target.value as PlatformKind)}><option value="sub2api">Sub2API</option><option value="newapi">NewAPI</option><option value="cliproxyapi">CLIProxyAPI</option></select></label><label className="form-field">资源类型<input value={resourceKind} onChange={(event) => setResourceKind(event.target.value)} required /></label></div><label className="form-field">首个固定动作<select value={actionId} onChange={(event) => setActionId(event.target.value as typeof actionId)}><option value="recover_state">恢复运行态</option><option value="refresh_credential">刷新凭据</option><option value="refresh_balance">刷新余额</option><option value="test_connection">测试连通性</option></select></label><button className="primary-button" type="submit" disabled={busy !== null}><Plus size={15} />绑定手册</button></form><div className="governance-policy-list compact">{runbooks.map((runbook) => <article className="governance-policy-row" key={runbook.id}><span className={`policy-state ${runbook.enabled ? 'enabled' : ''}`}>{runbook.enabled ? '启用' : '停用'}</span><div className="governance-row-copy"><strong>{runbook.name}</strong><small>{platformLabel(runbook.platform)} · {runbook.resourceKind} · {runbook.actionId}</small><span className="runbook-steps">{runbook.steps.map((step) => <i key={step.order}>{step.order}. {step.label}</i>)}</span></div><div className="governance-icon-actions"><button className="icon-button" type="button" title={runbook.enabled ? '停用' : '启用'} onClick={() => void onToggleRunbook(runbook)}>{runbook.enabled ? <X size={15} /> : <Check size={15} />}</button><button className="icon-button danger-button" type="button" title="删除" onClick={() => void onDeleteRunbook(runbook)}><Trash2 size={15} /></button></div></article>)}</div></section>
  </div>
}

function SuggestionDialog({ suggestion, windows, busy, onClose, onSubmit }: { suggestion: AutomationSuggestion; windows: MaintenanceWindow[]; busy: boolean; onClose: () => void; onSubmit: (input: Parameters<typeof submitAutomationSuggestion>[1]) => Promise<void> }) {
  const [scheduledFor, setScheduledFor] = useState('')
  const [windowId, setWindowId] = useState('')
  const [autoRollback, setAutoRollback] = useState(suggestion.actionType === 'resource_form')
  const [confirmed, setConfirmed] = useState(false)
  const availableWindows = windows.filter((window) => window.enabled && (!window.instanceId || window.instanceId === suggestion.instanceId))
  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!confirmed) return
    await onSubmit({ scheduledFor: scheduledFor ? new Date(scheduledFor).toISOString() : undefined, maintenanceWindowId: windowId || undefined, autoRollback: suggestion.actionType === 'resource_form' && autoRollback })
  }
  return <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget && !busy) onClose() }}><form className="dialog governance-dialog" role="dialog" aria-modal="true" aria-labelledby="suggestion-dialog-title" onSubmit={(event) => void submit(event)}><header className="dialog-header"><div><h2 id="suggestion-dialog-title">提交治理审批</h2><p>{suggestion.title}</p></div><button className="icon-button" type="button" aria-label="关闭提交审批" onClick={onClose} disabled={busy}><X size={17} /></button></header><div className="governance-dialog-body"><div className="governance-impact-line"><span>目标资源</span><strong>{suggestion.resourceName}</strong><small>{suggestion.instanceName}</small></div><div className="governance-impact-line"><span>建议动作</span><strong>{suggestion.formId || suggestion.actionId}</strong><small>{suggestion.reason}</small></div>{Object.keys(suggestion.proposedValues).length ? <div className="governance-code-block"><span>建议字段</span><code>{formatConfigValue(suggestion.proposedValues)}</code></div> : null}<div className="governance-editor-grid"><label className="form-field">计划时间<input type="datetime-local" value={scheduledFor} onChange={(event) => setScheduledFor(event.target.value)} /><small>留空表示批准后尽快执行</small></label><label className="form-field">维护窗口<select value={windowId} onChange={(event) => setWindowId(event.target.value)}><option value="">不限制维护窗口</option>{availableWindows.map((window) => <option value={window.id} key={window.id}>{window.name}</option>)}</select></label></div>{suggestion.actionType === 'resource_form' ? <label className="check-field"><input type="checkbox" checked={autoRollback} onChange={(event) => setAutoRollback(event.target.checked)} /><span><strong>验证失败时允许自动回滚</strong><small>仅回写此次审批保存的固定表单旧值</small></span></label> : null}<label className="check-field governance-confirm"><input type="checkbox" checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} /><span><strong>我确认这里只提交审批，不会立即执行</strong><small>还需要在“变更与审批”中再次明确批准</small></span></label><div className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="submit" disabled={!confirmed || busy}>{busy ? <LoaderCircle className="spin" size={15} /> : <ShieldCheck size={15} />}提交审批</button></div></div></form></div>
}

function ChangeDialog({ change, busy, canApprove, onClose, onApprove, onReject }: { change: GovernanceChange; busy: boolean; canApprove: boolean; onClose: () => void; onApprove: () => Promise<void>; onReject: () => Promise<void> }) {
  const [confirmed, setConfirmed] = useState(false)
  const pending = change.status === 'pending_approval' && canApprove
  return <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget && !busy) onClose() }}><section className="dialog governance-dialog" role="dialog" aria-modal="true" aria-labelledby="change-dialog-title"><header className="dialog-header"><div><h2 id="change-dialog-title">{change.actionLabel}</h2><p>{change.resourceName} · {change.instanceName}</p></div><button className="icon-button" type="button" aria-label="关闭变更详情" onClick={onClose} disabled={busy}><X size={17} /></button></header><div className="governance-dialog-body"><div className="change-dialog-summary"><span className={`change-status status-${change.status}`}>{changeStatusLabel(change.status)}</span><span>{change.autoRollback ? '允许验证失败自动回滚' : '不自动回滚'}</span><span>{change.scheduledFor ? `计划 ${formatDateTime(change.scheduledFor)}` : '批准后尽快执行'}</span></div>{change.actionType === 'resource_form' ? <div className="governance-diff-grid"><div><span>变更前</span><code>{formatConfigValue(change.beforeValues)}</code></div><ChevronRight size={18} /><div><span>变更后</span><code>{formatConfigValue(change.afterValues)}</code></div></div> : <div className="governance-code-block"><span>固定动作</span><code>{change.actionId}</code></div>}{change.errorMessage ? <div className="governance-error-band"><AlertTriangle size={15} /><span>{change.errorMessage}</span></div> : null}<div className="governance-timeline"><h3>审批与执行时间线</h3>{change.timeline.map((event) => <div key={event.id}><span><CircleDot size={12} /></span><p><strong>{event.message}</strong><small>{event.actor} · {formatDateTime(event.occurredAt)}</small></p></div>)}</div>{pending ? <><label className="check-field governance-confirm"><input type="checkbox" checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} /><span><strong>我已核对字段差异、计划时间与回滚策略</strong><small>批准后 worker 会在允许的执行窗口调用真实上游接口</small></span></label><div className="dialog-actions"><button className="secondary-button governance-reject" type="button" disabled={busy} onClick={() => void onReject()}>拒绝</button><button className="primary-button" type="button" disabled={!confirmed || busy} onClick={() => void onApprove()}>{busy ? <LoaderCircle className="spin" size={15} /> : <Check size={15} />}明确批准</button></div></> : <div className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose}>关闭</button></div>}</div></section></div>
}

function SnapshotDialog({ detail, onClose }: { detail: { snapshot: ConfigSnapshot; diffs: ConfigSnapshotDiff[] }; onClose: () => void }) {
  return <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}><section className="dialog governance-dialog" role="dialog" aria-modal="true" aria-labelledby="snapshot-dialog-title"><header className="dialog-header"><div><h2 id="snapshot-dialog-title">字段差异</h2><p>{detail.snapshot.resourceName} · {formatDateTime(detail.snapshot.observedAt)}</p></div><button className="icon-button" type="button" aria-label="关闭字段差异" onClick={onClose}><X size={17} /></button></header><div className="governance-dialog-body">{detail.diffs.length === 0 ? <EmptyRow icon={CheckCircle2} title="该快照没有字段变化" detail="这是首个快照或周期性未变化留档" /> : <div className="snapshot-diff-list">{detail.diffs.map((diff) => <div key={diff.id}><span className={`diff-type diff-${diff.changeType}`}>{diffTypeLabel(diff.changeType)}</span><strong>{diff.fieldPath}</strong><code>{formatConfigValue(diff.beforeValue)}</code><ChevronRight size={14} /><code>{formatConfigValue(diff.afterValue)}</code></div>)}</div>}<div className="governance-code-block"><span>完整安全快照</span><code>{formatConfigValue(detail.snapshot.values)}</code></div><div className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose}>关闭</button></div></div></section></div>
}

function EmptyRow({ icon: Icon, title, detail }: { icon: typeof FileDiff; title: string; detail: string }) {
  return <div className="governance-empty"><Icon size={21} /><strong>{title}</strong><span>{detail}</span></div>
}

function SuggestionSourceIcon({ source }: { source: AutomationSuggestion['sourceType'] }) {
  return source === 'config_drift' ? <FileDiff size={13} /> : <AlertTriangle size={13} />
}

function formatConfigValue(value: unknown) {
  if (value === undefined) return '未采集'
  if (value === null) return 'null'
  if (typeof value === 'string') return value
  return JSON.stringify(value)
}

function csvList(value: string) {
  return [...new Set(value.split(',').map((item) => item.trim()).filter(Boolean))].sort()
}

function platformLabel(platform: PlatformKind) {
  if (platform === 'newapi') return 'NewAPI'
  if (platform === 'sub2api') return 'Sub2API'
  if (platform === 'cliproxyapi') return 'CLIProxyAPI'
  return 'CPAMP'
}

function severityLabel(value: string) {
  return value === 'critical' ? '严重' : value === 'warning' ? '警告' : '信息'
}

function snapshotSourceLabel(value: ConfigSnapshot['source']) {
  if (value === 'manual') return '手动快照'
  if (value === 'post_change') return '变更后'
  if (value === 'rollback') return '回滚后'
  return '周期采集'
}

function changeStatusLabel(value: GovernanceChange['status']) {
  const labels: Record<GovernanceChange['status'], string> = {
    pending_approval: '待审批', approved: '已批准', scheduled: '等待窗口', executing: '执行中',
    succeeded: '成功', failed: '失败', rollback_pending: '等待回滚', rolled_back: '已回滚',
    rollback_failed: '回滚失败', rejected: '已拒绝', canceled: '已取消',
  }
  return labels[value]
}

function diffTypeLabel(value: ConfigSnapshotDiff['changeType']) {
  return value === 'added' ? '新增' : value === 'removed' ? '移除' : '变更'
}

function weekdayLabel(days: number[]) {
  const labels = ['日', '一', '二', '三', '四', '五', '六']
  return days.map((day) => `周${labels[day]}`).join('、')
}

function minuteLabel(value: number) {
  const hour = String(Math.floor(value / 60)).padStart(2, '0')
  const minute = String(value % 60).padStart(2, '0')
  return `${hour}:${minute}`
}
