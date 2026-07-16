import { useState, type FormEvent } from 'react'
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  Boxes,
  CheckCircle2,
  CircleDollarSign,
  Gauge,
  GitBranch,
  Info,
  Link2,
  LoaderCircle,
  Pencil,
  Plus,
  RefreshCw,
  Router,
  ServerCog,
  ShieldAlert,
  Trash2,
  Unlink,
  Waypoints,
  X,
} from 'lucide-react'
import {
  createTopologyRelation,
  deleteTopologyRelation,
  updateTopologyRelation,
  type TopologyRelationInput,
} from '../api'
import { useAuth } from '../auth/AuthContext'
import { useTopology } from '../hooks/useTopology'
import { compactNumber, formatDateTime, formatMetric, formatRelative } from '../lib/format'
import { providerMeta } from '../lib/providers'
import type {
  ExternalResource,
  Instance,
  TopologyCapacity,
  TopologyChain,
  TopologyFault,
  TopologyMetricValue,
  TopologyRelation,
  TopologyRelationType,
  TopologyReport,
} from '../types'
import './TopologyPage.css'

interface TopologyPageProps {
  refreshEpoch: number
  onChanged: () => void | Promise<void>
}

type Notice = { tone: 'success' | 'error'; message: string }

export function TopologyPage({ refreshEpoch, onChanged }: TopologyPageProps) {
	const { can } = useAuth()
	const canManage = can('topology.manage')
  const [rangeDays, setRangeDays] = useState(7)
  const { report, loading, refreshing, error, reload } = useTopology(refreshEpoch, rangeDays)
  const [editing, setEditing] = useState<TopologyRelation | null | undefined>(undefined)
  const [presetChannel, setPresetChannel] = useState<ExternalResource | undefined>()
  const [deleting, setDeleting] = useState<TopologyRelation | null>(null)
  const [notice, setNotice] = useState<Notice | null>(null)
  const [mutatingId, setMutatingId] = useState('')

  const changed = async (message: string) => {
    reload()
    await onChanged()
    setNotice({ tone: 'success', message })
  }

  const toggleRelation = async (relation: TopologyRelation) => {
    setMutatingId(relation.id)
    try {
      await updateTopologyRelation(relation.id, { enabled: !relation.enabled })
      await changed(relation.enabled ? '关系已停用' : '关系已启用')
    } catch (requestError) {
      setNotice({ tone: 'error', message: requestError instanceof Error ? requestError.message : '更新关系失败' })
    } finally {
      setMutatingId('')
    }
  }

  if (loading && !report) return <TopologySkeleton />
  if (error && !report) return <TopologyError message={error} onRetry={reload} />
  if (!report) return null

  return (
    <div className="page-stack topology-workspace">
      <section className="topology-toolbar" aria-label="拓扑统计窗口">
        <div className="segmented-control compact-segments">
          {[1, 7, 30].map((days) => (
            <button key={days} type="button" className={rangeDays === days ? 'active' : ''} onClick={() => setRangeDays(days)}>
              {days === 1 ? '24 小时' : `${days} 天`}
            </button>
          ))}
        </div>
        <span className="topology-freshness">更新于 {formatDateTime(report.generatedAt)}</span>
        <button className="secondary-button compact-button" type="button" onClick={reload} disabled={refreshing}>
          <RefreshCw size={15} className={refreshing ? 'spin' : undefined} />
          刷新归因
        </button>
		{canManage ? <button className="primary-button compact-button" type="button" onClick={() => { setPresetChannel(undefined); setEditing(null) }}>
          <Plus size={16} />
          添加关系
		</button> : null}
      </section>

      <TopologySummaryBand report={report} />
      <AttributionCoverage report={report} />
      <RouteChains report={report} />

      <div className="topology-analysis-grid">
        <FaultPanel faults={report.faults} />
        <CapacityPanel capacities={report.capacities} />
      </div>

      <RelationsPanel
        report={report}
        mutatingId={mutatingId}
        onToggle={(relation) => void toggleRelation(relation)}
        onEdit={(relation) => { setPresetChannel(undefined); setEditing(relation) }}
        onDelete={setDeleting}
        onLinkChannel={(channel) => { setPresetChannel(channel); setEditing(null) }}
		canManage={canManage}
      />

      {editing !== undefined ? (
        <RelationDialog
          key={editing?.id || presetChannel?.id || 'new-relation'}
          report={report}
          relation={editing || undefined}
          presetChannel={presetChannel}
          onClose={() => { setEditing(undefined); setPresetChannel(undefined) }}
          onSaved={async (message) => {
            setEditing(undefined)
            setPresetChannel(undefined)
            await changed(message)
          }}
        />
      ) : null}

      {deleting ? (
        <DeleteRelationDialog
          relation={deleting}
          onClose={() => setDeleting(null)}
          onDeleted={async () => {
            setDeleting(null)
            await changed('关系已删除')
          }}
        />
      ) : null}

      {notice ? <div className={`toast ${notice.tone === 'error' ? 'toast-error' : ''}`} role={notice.tone === 'error' ? 'alert' : 'status'}>{notice.message}</div> : null}
    </div>
  )
}

function TopologySummaryBand({ report }: { report: TopologyReport }) {
  const summary = report.summary
  const metrics = [
    { label: '已配置链路', value: String(summary.configuredRoutes), detail: `${summary.healthyRoutes} 正常 · ${summary.riskRoutes} 风险 · ${summary.brokenRoutes} 故障`, icon: GitBranch, tone: summary.brokenRoutes > 0 ? 'danger' : summary.riskRoutes > 0 ? 'warning' : 'healthy' },
    { label: '可用容量', value: `${summary.availableCapacity}/${summary.totalCapacity}`, detail: '可用资源 / 资源总数', icon: Boxes, tone: summary.availableCapacity === 0 ? 'danger' : 'healthy' },
    { label: '归因入口请求', metric: summary.edgeRequests, icon: Router, tone: 'edge' },
    { label: '重试放大率', metric: summary.retryAmplification, icon: Activity, tone: metricRisk(summary.retryAmplification, 1.2) },
    { label: '成本差异', metric: summary.costDifference, icon: CircleDollarSign, tone: metricRisk(summary.costDifference, 0) },
  ]
  return (
    <section className="topology-summary-grid">
      {metrics.map(({ label, value, detail, metric, icon: Icon, tone }) => (
        <article className={`topology-summary-item tone-${tone}`} key={label}>
          <span className="topology-summary-icon"><Icon size={17} /></span>
          <div>
            <small>{label}</small>
            <strong>{value || (metric ? topologyMetricText(metric) : '--')}</strong>
            <p>{detail || metric?.detail || metricStateCopy(metric?.state)}</p>
          </div>
        </article>
      ))}
    </section>
  )
}

function AttributionCoverage({ report }: { report: TopologyReport }) {
  const summary = report.summary
  const complete = summary.unavailableAttributions === 0 && summary.configuredRoutes > 0
  return (
    <section className={`attribution-coverage ${complete ? 'coverage-complete' : ''}`}>
      <span>{complete ? <CheckCircle2 size={18} /> : <Info size={18} />}</span>
      <div>
        <strong>{complete ? '链路归因数据完整' : '存在归因覆盖缺口'}</strong>
        <p>{summary.exactAttributions} 条实测 · {summary.estimatedAttributions} 条估算 · {summary.unavailableAttributions} 条不可归因</p>
      </div>
      <div className="coverage-bar" aria-label="归因覆盖">
        <span style={{ width: `${coveragePercent(summary.exactAttributions + summary.estimatedAttributions, summary.configuredRoutes)}%` }} />
      </div>
    </section>
  )
}

function RouteChains({ report }: { report: TopologyReport }) {
  return (
    <section className="panel route-chain-panel">
      <div className="section-heading">
        <div><h2>路由链路</h2><p>{formatDateTime(report.from)} 至 {formatDateTime(report.to)}</p></div>
        <span className="section-count">{report.chains.length}</span>
      </div>
      {report.chains.length === 0 ? (
        <div className="topology-empty-state"><Waypoints size={24} /><strong>尚未配置 routes_to</strong></div>
      ) : (
        <div className="route-chain-list">
          {report.chains.map((chain) => <RouteChainRow chain={chain} key={chain.id} />)}
        </div>
      )}
    </section>
  )
}

function RouteChainRow({ chain }: { chain: TopologyChain }) {
  const sourceName = chain.sourceResource?.displayName || `${chain.source.name} 默认路由`
  const metrics = [
    ['入口请求', chain.metrics.edgeRequests],
    ['入口成功率', chain.metrics.entrySuccessRate],
    ['上游尝试', chain.metrics.upstreamAttempts],
    ['上游成功率', chain.metrics.upstreamSuccessRate],
    ['重试放大', chain.metrics.retryAmplification],
    ['成本差异', chain.metrics.costDifference],
  ] as const
  return (
    <article className={`route-chain-row chain-${chain.status}`}>
      <div className="chain-route-line">
        <TopologyEndpoint icon={Router} provider={chain.source.kind} title={sourceName} subtitle={chain.source.name} />
        <div className="chain-arrow"><ArrowRight size={20} /><span>{chain.relation.trafficSharePercent}%</span></div>
        <TopologyEndpoint icon={ServerCog} provider={chain.target.kind} title={chain.target.name} subtitle={`${chain.capacity.availableResources}/${chain.capacity.totalResources} 可用资源`} />
        <span className={`chain-status status-${chain.status}`}>{chainStatusCopy(chain.status)}</span>
      </div>
      <div className="chain-metric-grid">
        {metrics.map(([label, metric]) => <ChainMetric label={label} metric={metric} key={label} />)}
      </div>
      <div className="chain-footer">
        <span><Gauge size={14} />容量 {chain.capacity.availabilityPercent.toFixed(0)}%</span>
        <span><Activity size={14} />负载 {topologyMetricText(chain.capacity.loadPerAvailable)}</span>
        {chain.faults.slice(0, 2).map((fault) => <span className={`chain-fault severity-${fault.severity}`} key={fault.id}>{fault.title}</span>)}
      </div>
    </article>
  )
}

function TopologyEndpoint({ icon: Icon, provider, title, subtitle }: { icon: typeof Router; provider: Instance['kind']; title: string; subtitle: string }) {
  return (
    <div className="chain-endpoint">
      <span className="endpoint-icon" style={{ '--provider-color': providerMeta[provider].color } as React.CSSProperties}><Icon size={17} /></span>
      <div><strong>{title}</strong><small>{subtitle}</small></div>
    </div>
  )
}

function ChainMetric({ label, metric }: { label: string; metric: TopologyMetricValue }) {
  return (
    <div className={`chain-metric metric-state-${metric.state}`} title={metric.detail}>
      <span>{label}</span>
      <strong>{topologyMetricText(metric)}</strong>
      <small>{metricStateCopy(metric.state)}</small>
    </div>
  )
}

function FaultPanel({ faults }: { faults: TopologyFault[] }) {
  const visible = faults.slice(0, 12)
  return (
    <section className="panel topology-fault-panel">
      <div className="section-heading"><div><h2>故障定位</h2><p>按链路阶段排序</p></div><span className="section-count">{faults.length}</span></div>
      {visible.length === 0 ? (
        <div className="topology-empty-state compact"><CheckCircle2 size={21} /><strong>没有链路故障</strong></div>
      ) : (
        <div className="topology-fault-list">
          {visible.map((fault) => (
            <article key={fault.id}>
              <span className={`fault-icon severity-${fault.severity}`}>{fault.severity === 'critical' ? <ShieldAlert size={16} /> : fault.severity === 'warning' ? <AlertTriangle size={16} /> : <Info size={16} />}</span>
              <div><strong>{fault.title}</strong><p>{fault.detail}</p></div>
              <small>{faultStageCopy(fault.stage)}</small>
            </article>
          ))}
        </div>
      )}
    </section>
  )
}

function CapacityPanel({ capacities }: { capacities: TopologyCapacity[] }) {
  return (
    <section className="panel topology-capacity-panel">
      <div className="section-heading"><div><h2>容量视图</h2><p>上游资源池与窗口负载</p></div><span className="section-count">{capacities.length}</span></div>
      <div className="capacity-list">
        {capacities.map((capacity) => (
          <article key={capacity.instanceId}>
            <span className="provider-symbol" style={{ '--provider-color': providerMeta[capacity.kind].color } as React.CSSProperties}>{providerMeta[capacity.kind].shortLabel}</span>
            <div className="capacity-main">
              <div><strong>{capacity.instanceName}</strong><small>{capacity.resourceKinds.map(resourceKindCopy).join('、') || '未采集资源'}</small></div>
              <div className="capacity-track"><span style={{ width: `${capacity.availabilityPercent}%` }} /></div>
            </div>
            <div className="capacity-number"><strong>{capacity.availableResources}/{capacity.totalResources}</strong><small>{capacity.attentionResources} 风险</small></div>
            <div className="capacity-load"><strong>{topologyMetricText(capacity.loadPerAvailable)}</strong><small>{formatRelative(capacity.lastUsageSyncAt)}</small></div>
          </article>
        ))}
      </div>
    </section>
  )
}

function RelationsPanel({ report, mutatingId, onToggle, onEdit, onDelete, onLinkChannel, canManage }: {
  report: TopologyReport
  mutatingId: string
  onToggle: (relation: TopologyRelation) => void
  onEdit: (relation: TopologyRelation) => void
  onDelete: (relation: TopologyRelation) => void
  onLinkChannel: (channel: ExternalResource) => void
	canManage: boolean
}) {
  return (
    <section className="panel topology-relations-panel">
      <div className="section-heading"><div><h2>关系配置</h2><p>manages 与 routes_to</p></div><span className="section-count">{report.relations.length}</span></div>
      <div className="relation-layout">
        <div className="relation-list">
          {report.relations.length === 0 ? <div className="topology-empty-state compact"><Link2 size={21} /><strong>没有已保存关系</strong></div> : report.relations.map((relation) => (
            <article className="relation-row" key={relation.id}>
              <span className={`relation-type relation-${relation.type}`}>{relation.type}</span>
              <div><strong>{relation.sourceResourceName || relation.sourceInstanceName} → {relation.targetInstanceName}</strong><p>{relation.notes || `${providerMeta[relation.sourceKind].label} · ${relation.trafficSharePercent}%`}</p></div>
			{canManage ? <label className="switch-control" title={relation.enabled ? '停用关系' : '启用关系'}>
                <input type="checkbox" checked={relation.enabled} disabled={mutatingId === relation.id} onChange={() => onToggle(relation)} aria-label={`${relation.sourceResourceName || relation.sourceInstanceName} 关系状态`} />
                <span />
			</label> : <span className="relation-readonly-state">{relation.enabled ? '启用' : '停用'}</span>}
			{canManage ? <button className="icon-button" type="button" title="编辑关系" aria-label={`编辑 ${relation.sourceResourceName || relation.sourceInstanceName}`} onClick={() => onEdit(relation)}><Pencil size={15} /></button> : null}
			{canManage ? <button className="icon-button danger-icon" type="button" title="删除关系" aria-label={`删除 ${relation.sourceResourceName || relation.sourceInstanceName}`} onClick={() => onDelete(relation)}><Trash2 size={15} /></button> : null}
            </article>
          ))}
        </div>
        <div className="unlinked-channel-list">
          <header><div><Unlink size={16} /><strong>未关联渠道</strong></div><span>{report.unlinkedChannels.length}</span></header>
          {report.unlinkedChannels.length === 0 ? <p className="unlinked-empty">全部渠道已覆盖</p> : report.unlinkedChannels.slice(0, 12).map((channel) => (
            <article key={channel.id}>
              <div><strong>{channel.displayName}</strong><small>{channel.status || 'unknown'}</small></div>
			{canManage ? <button className="icon-button" type="button" title="关联上游" aria-label={`关联 ${channel.displayName}`} onClick={() => onLinkChannel(channel)}><Link2 size={15} /></button> : null}
            </article>
          ))}
        </div>
      </div>
    </section>
  )
}

function RelationDialog({ report, relation, presetChannel, onClose, onSaved }: {
  report: TopologyReport
  relation?: TopologyRelation
  presetChannel?: ExternalResource
  onClose: () => void
  onSaved: (message: string) => void | Promise<void>
}) {
  const initialType: TopologyRelationType = relation?.type || 'routes_to'
  const [type, setType] = useState<TopologyRelationType>(initialType)
  const initialSource = relation?.sourceInstanceId || presetChannel?.instanceId || report.instances.find((item) => item.kind === 'newapi')?.id || ''
  const [sourceInstanceId, setSourceInstanceId] = useState(initialSource)
  const [sourceResourceId, setSourceResourceId] = useState(relation?.sourceResourceId || presetChannel?.id || '')
  const [targetInstanceId, setTargetInstanceId] = useState(relation?.targetInstanceId || '')
  const [share, setShare] = useState(relation?.trafficSharePercent || 100)
  const [notes, setNotes] = useState(relation?.notes || '')
  const [enabled, setEnabled] = useState(relation?.enabled ?? true)
  const [submitting, setSubmitting] = useState(false)
  const [formError, setFormError] = useState<string | null>(null)

  const sourceInstances = report.instances.filter((instance) => type === 'manages' ? instance.kind === 'cpamp' : instance.kind === 'newapi')
  const targetInstances = report.instances.filter((instance) => type === 'manages' ? instance.kind === 'cliproxyapi' : instance.kind === 'cliproxyapi' || instance.kind === 'sub2api')
  const channels = report.edgeChannels.filter((channel) => channel.instanceId === sourceInstanceId)

  const changeType = (next: TopologyRelationType) => {
    setType(next)
    const source = report.instances.find((instance) => next === 'manages' ? instance.kind === 'cpamp' : instance.kind === 'newapi')
    const target = report.instances.find((instance) => next === 'manages' ? instance.kind === 'cliproxyapi' : instance.kind === 'cliproxyapi' || instance.kind === 'sub2api')
    setSourceInstanceId(source?.id || '')
    setSourceResourceId('')
    setTargetInstanceId(target?.id || '')
    setShare(100)
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setSubmitting(true)
    setFormError(null)
    try {
      if (relation) {
        await updateTopologyRelation(relation.id, { enabled, trafficSharePercent: share, notes })
        await onSaved('关系已更新')
      } else {
        const input: TopologyRelationInput = {
          type, sourceInstanceId, targetInstanceId, enabled,
          sourceResourceId: type === 'routes_to' ? sourceResourceId || undefined : undefined,
          trafficSharePercent: type === 'routes_to' ? share : 100,
          notes,
        }
        await createTopologyRelation(input)
        await onSaved('关系已创建')
      }
    } catch (requestError) {
      setFormError(requestError instanceof Error ? requestError.message : '保存关系失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.currentTarget === event.target) onClose() }}>
      <section className="dialog topology-relation-dialog" role="dialog" aria-modal="true" aria-labelledby="relation-dialog-title">
        <header className="dialog-header"><div><h2 id="relation-dialog-title">{relation ? '编辑关系' : '添加关系'}</h2><p>{type === 'manages' ? 'CPA Manager Plus → CLIProxyAPI' : 'NewAPI 渠道 → 上游代理'}</p></div><button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭"><X size={18} /></button></header>
        <form className="instance-form" onSubmit={submit}>
          <div className="form-grid">
            <label className="form-field"><span>关系类型</span><select value={type} disabled={Boolean(relation)} onChange={(event) => changeType(event.target.value as TopologyRelationType)}><option value="routes_to">routes_to</option><option value="manages">manages</option></select></label>
            <label className="form-field"><span>来源实例</span><select required value={sourceInstanceId} disabled={Boolean(relation)} onChange={(event) => { setSourceInstanceId(event.target.value); setSourceResourceId('') }}><option value="">选择实例</option>{sourceInstances.map((instance) => <option value={instance.id} key={instance.id}>{instance.name}</option>)}</select></label>
            {type === 'routes_to' ? <label className="form-field"><span>NewAPI 渠道</span><select value={sourceResourceId} disabled={Boolean(relation)} onChange={(event) => setSourceResourceId(event.target.value)}><option value="">实例默认路由</option>{channels.map((channel) => <option value={channel.id} key={channel.id}>{channel.displayName}</option>)}</select></label> : null}
            <label className="form-field"><span>目标实例</span><select required value={targetInstanceId} disabled={Boolean(relation)} onChange={(event) => setTargetInstanceId(event.target.value)}><option value="">选择实例</option>{targetInstances.map((instance) => <option value={instance.id} key={instance.id}>{instance.name}</option>)}</select></label>
            {type === 'routes_to' ? <label className="form-field"><span>流量份额（%）</span><input type="number" min="0.01" max="100" step="0.01" required value={share} onChange={(event) => setShare(Number(event.target.value))} /></label> : null}
            <label className="form-field form-field-wide"><span>备注</span><input maxLength={500} value={notes} onChange={(event) => setNotes(event.target.value)} placeholder="例如：按渠道名称确认的生产上游" /></label>
          </div>
          <label className="check-field"><input type="checkbox" checked={enabled} onChange={(event) => setEnabled(event.target.checked)} /><span><strong>启用关系</strong><small>启用后纳入拓扑、归因和故障定位</small></span></label>
          {formError ? <div className="form-error">{formError}</div> : null}
          <footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose}>取消</button><button className="primary-button" type="submit" disabled={submitting || !sourceInstanceId || !targetInstanceId}>{submitting ? <LoaderCircle size={17} className="spin" /> : null}保存关系</button></footer>
        </form>
      </section>
    </div>
  )
}

function DeleteRelationDialog({ relation, onClose, onDeleted }: { relation: TopologyRelation; onClose: () => void; onDeleted: () => void | Promise<void> }) {
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const remove = async () => {
    setSubmitting(true)
    try {
      await deleteTopologyRelation(relation.id)
      await onDeleted()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '删除关系失败')
    } finally {
      setSubmitting(false)
    }
  }
  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.currentTarget === event.target) onClose() }}>
      <section className="dialog confirm-dialog" role="alertdialog" aria-modal="true" aria-labelledby="delete-relation-title">
        <header className="dialog-header"><div><h2 id="delete-relation-title">删除拓扑关系</h2><p>{relation.sourceResourceName || relation.sourceInstanceName} → {relation.targetInstanceName}</p></div><button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭"><X size={18} /></button></header>
        <div className="confirm-body"><span className="confirm-icon warning"><Trash2 size={20} /></span><div><strong>归因历史不会被改写</strong><p>删除后该关系立即退出当前拓扑和后续归因。</p></div></div>
        {error ? <div className="form-error">{error}</div> : null}
        <footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose}>取消</button><button className="danger-button" type="button" disabled={submitting} onClick={() => void remove()}>{submitting ? <LoaderCircle size={17} className="spin" /> : <Trash2 size={16} />}删除关系</button></footer>
      </section>
    </div>
  )
}

function topologyMetricText(metric: TopologyMetricValue) {
  if (metric.state === 'unavailable') return '--'
  if (metric.unit === 'x') return `${metric.value.toFixed(2)}x`
  if (metric.unit === '次/资源') return `${compactNumber(metric.value)} / 资源`
  if (metric.unit === '次') return compactNumber(metric.value)
  return formatMetric(metric.value, metric.unit, metric.unit === 'USD' || metric.unit === '%' ? 2 : 0)
}

function metricStateCopy(state?: TopologyMetricValue['state']) {
  return ({ observed: '实测', estimated: '估算', partial: '部分覆盖', unavailable: '不可归因' } as const)[state || 'unavailable']
}

function metricRisk(metric: TopologyMetricValue, warningAt: number) {
  if (metric.state === 'unavailable') return 'neutral'
  return metric.value > warningAt ? 'warning' : 'healthy'
}

function coveragePercent(covered: number, total: number) {
  return total > 0 ? Math.min(100, Math.max(0, covered / total * 100)) : 0
}

function chainStatusCopy(status: TopologyChain['status']) {
  return ({ healthy: '正常', risk: '风险', broken: '故障' } as const)[status]
}

function faultStageCopy(stage: string) {
  return ({ routing: '路由配置', edge_instance: '边缘实例', edge_channel: '入口渠道', upstream_instance: '上游实例', upstream_pool: '资源池', collection: '采集', attribution: '归因', management: '管理面' } as Record<string, string>)[stage] || stage
}

function resourceKindCopy(kind: string) {
  return ({ account: '账号', auth_file: '认证文件', channel: '渠道' } as Record<string, string>)[kind] || kind
}

function TopologySkeleton() {
  return <div className="page-stack topology-skeleton" aria-label="正在加载拓扑归因"><div className="skeleton skeleton-metric" /><div className="skeleton-grid">{Array.from({ length: 5 }, (_, index) => <div className="skeleton skeleton-metric" key={index} />)}</div><div className="skeleton skeleton-chart" /></div>
}

function TopologyError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className="load-error"><AlertTriangle size={26} /><h2>无法加载拓扑归因</h2><p>{message}</p><button className="primary-button" type="button" onClick={onRetry}><RefreshCw size={17} />重试</button></div>
}
