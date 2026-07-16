import { useMemo, useState, type FormEvent } from 'react'
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  ChartNoAxesCombined,
  CheckCircle2,
  CircleSlash2,
  Clock3,
  Gauge,
  GitPullRequestArrow,
  Layers3,
  LoaderCircle,
  RefreshCw,
  Server,
  ShieldAlert,
  SlidersHorizontal,
  Timer,
  TrendingDown,
  TriangleAlert,
  X,
  Zap,
} from 'lucide-react'
import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { updateSLOPolicy } from '../api'
import { useAuth } from '../auth/AuthContext'
import { useReliability } from '../hooks/useReliability'
import { chartDay, chartHour, compactNumber, formatDateTime, formatMetric, formatRelative } from '../lib/format'
import { providerMeta } from '../lib/providers'
import type {
  CapacityForecast,
  ErrorClassSummary,
  Instance,
  ReliabilityAnomaly,
  ReliabilityConfidence,
  ReliabilityReport,
  ReliabilitySource,
  ReliabilityTimelineEvent,
  RequestCorrelation,
  RequestErrorClass,
  SLOBurnWindow,
  SLOPolicy,
} from '../types'
import './ReliabilityPage.css'

interface ReliabilityPageProps {
  instances: Instance[]
  refreshEpoch: number
}

type ChartMode = 'throughput' | 'latency' | 'errors'
type Notice = { tone: 'success' | 'error'; message: string }

const ranges = [
  { hours: 1, label: '1 小时' },
  { hours: 6, label: '6 小时' },
  { hours: 24, label: '24 小时' },
  { hours: 24 * 7, label: '7 天' },
  { hours: 24 * 30, label: '30 天' },
]

const errorLabels: Record<RequestErrorClass, string> = {
  none: '无错误',
  client: '客户端',
  channel: '渠道',
  account: '账号',
  rate_limit: '限流',
  quota: '配额',
  model: '模型',
  upstream: '上游',
  unknown: '未分类',
}

export function ReliabilityPage({ instances, refreshEpoch }: ReliabilityPageProps) {
	const { can } = useAuth()
	const canManage = can('reliability.manage')
  const eligibleInstances = useMemo(() => instances.filter((instance) => instance.kind !== 'cpamp'), [instances])
  const [rangeHours, setRangeHours] = useState(24)
  const [instanceId, setInstanceId] = useState('')
  const [chartMode, setChartMode] = useState<ChartMode>('throughput')
  const [editingPolicy, setEditingPolicy] = useState(false)
  const [notice, setNotice] = useState<Notice | null>(null)
  const { report, loading, refreshing, error, reload } = useReliability(refreshEpoch, rangeHours, instanceId)

  return (
    <div className="page-stack reliability-workspace">
      {notice ? <div className={`toast ${notice.tone === 'error' ? 'toast-error' : ''}`} role="status">{notice.message}</div> : null}
      <section className="reliability-toolbar" aria-label="请求分析筛选">
        <label className="reliability-instance-filter compact-field">
          <span>实例</span>
          <select value={instanceId} onChange={(event) => setInstanceId(event.target.value)}>
            <option value="">全部请求来源</option>
            {eligibleInstances.map((instance) => <option key={instance.id} value={instance.id}>{instance.name} · {providerMeta[instance.kind].label}</option>)}
          </select>
        </label>
        <div className="segmented-control reliability-range" role="group" aria-label="统计范围">
          {ranges.map((range) => <button key={range.hours} type="button" className={rangeHours === range.hours ? 'active' : ''} onClick={() => setRangeHours(range.hours)}>{range.label}</button>)}
        </div>
        <span className="reliability-generated">{report ? formatDateTime(report.generatedAt) : '--'}</span>
        <button className="icon-button" type="button" title="刷新请求分析" aria-label="刷新请求分析" onClick={reload} disabled={refreshing}>
          <RefreshCw size={16} className={refreshing ? 'spin' : undefined} />
        </button>
      </section>

      {error ? <div className="inline-warning"><AlertTriangle size={15} />请求分析刷新失败：{error}</div> : null}
      {loading && !report ? <ReliabilitySkeleton /> : null}
      {!loading && !report ? <ReliabilityUnavailable onRetry={reload} /> : null}
      {report ? (
        <>
          <MetricBand report={report} />
		<SLOPanel report={report} onEdit={canManage ? () => setEditingPolicy(true) : undefined} />
          <TrendPanel report={report} mode={chartMode} onModeChange={setChartMode} />
          <section className="reliability-analysis-grid">
            <ErrorDistribution errors={report.errors} totalErrors={report.metrics.errors} />
            <SourceHealth sources={report.sources} />
          </section>
          <CorrelationPanel correlations={report.correlations} />
          <section className="reliability-risk-grid">
            <AnomalyPanel anomalies={report.anomalies} />
            <CapacityPanel forecasts={report.capacityForecasts} />
          </section>
          <TimelinePanel events={report.timeline} />
          <DataQualityBand report={report} />
        </>
      ) : null}

		{canManage && editingPolicy && report ? (
        <SLOPolicyDialog
          policy={report.slo.policy}
          onClose={() => setEditingPolicy(false)}
          onSaved={async () => {
            setEditingPolicy(false)
            setNotice({ tone: 'success', message: 'SLO 策略已更新' })
            reload()
          }}
          onError={(message) => setNotice({ tone: 'error', message })}
        />
      ) : null}
    </div>
  )
}

function MetricBand({ report }: { report: ReliabilityReport }) {
  const metrics = report.metrics
  const items = [
    { label: '请求观测', value: compactNumber(metrics.requests), detail: `${compactNumber(metrics.knownOutcomes)} 个已知结果`, icon: GitPullRequestArrow, tone: 'edge' },
    { label: '吞吐', value: metrics.throughputPerMinute === undefined ? '--' : metrics.throughputPerMinute.toFixed(2), detail: '次 / 分钟', icon: Activity, tone: 'cyan' },
    { label: '错误率', value: optionalPercent(metrics.errorRatePercent), detail: `${compactNumber(metrics.errors)} 个错误`, icon: ShieldAlert, tone: errorTone(metrics.errorRatePercent) },
    { label: 'P50 延迟', value: optionalLatency(metrics.p50LatencyMs), detail: `${coverage(metrics.latencyCoveragePercent)} 样本覆盖`, icon: Timer, tone: 'neutral' },
    { label: 'P95 延迟', value: optionalLatency(metrics.p95LatencyMs), detail: `${compactNumber(metrics.latencySamples)} 个延迟样本`, icon: Gauge, tone: latencyTone(metrics.p95LatencyMs, report.slo.policy.latencyObjectiveMs) },
    { label: 'P99 延迟', value: optionalLatency(metrics.p99LatencyMs), detail: report.primaryLayer === 'edge' ? '边缘主口径' : '上游退化口径', icon: Zap, tone: 'amber' },
  ]
  return <section className="reliability-kpi-band">{items.map(({ label, value, detail, icon: Icon, tone }) => (
    <div className={`reliability-kpi tone-${tone}`} key={label}>
      <span className="reliability-kpi-icon"><Icon size={17} /></span>
      <span><small>{label}</small><strong>{value}</strong><em>{detail}</em></span>
    </div>
  ))}</section>
}

function SLOPanel({ report, onEdit }: { report: ReliabilityReport; onEdit?: () => void }) {
  const slo = report.slo
  return (
    <section className={`panel slo-panel state-${slo.state}`}>
      <div className="section-heading">
        <div><h2>{slo.policy.name}</h2><p>{slo.policy.windowDays} 天窗口 · {slo.policy.targetPercent}% 可用性 · {formatMetric(slo.policy.latencyObjectiveMs, 'ms')} 延迟目标</p></div>
        <div className="section-heading-actions">
          {slo.policy.provisional ? <span className="slo-provisional">待确认</span> : null}
			{onEdit ? <button className="secondary-button compact-button" type="button" onClick={onEdit}><SlidersHorizontal size={14} />策略</button> : null}
        </div>
      </div>
      <div className="slo-layout">
        <div className="slo-overall">
          <span className={`slo-state-icon state-${slo.state}`}>{slo.state === 'healthy' ? <CheckCircle2 size={22} /> : <TriangleAlert size={22} />}</span>
          <div><small>当前状态</small><strong>{sloStateLabel(slo.state)}</strong><p>{formatDateTime(slo.windowFrom)} 至 {formatDateTime(slo.windowTo)}</p></div>
          <div className="slo-stat"><small>成功率</small><strong>{optionalPercent(slo.successRatePercent, 3)}</strong><span>{compactNumber(slo.knownOutcomes)} 个结果</span></div>
          <div className="slo-stat"><small>错误预算剩余</small><strong>{slo.errorBudgetRemainingPercent === undefined ? '--' : `${slo.errorBudgetRemainingPercent.toFixed(1)}%`}</strong><span>{slo.errorBudgetRemainingPercent !== undefined && slo.errorBudgetRemainingPercent < 0 ? '预算已耗尽' : '窗口预算'}</span></div>
          <div className="slo-stat"><small>延迟达标</small><strong>{optionalPercent(slo.latencyCompliancePercent, 2)}</strong><span>{compactNumber(slo.latencySamples)} 个样本</span></div>
        </div>
        <div className="burn-window-list">
          {slo.windows.map((window) => <BurnWindowRow key={window.label} window={window} />)}
        </div>
      </div>
    </section>
  )
}

function BurnWindowRow({ window }: { window: SLOBurnWindow }) {
  const width = window.burnRate === undefined ? 0 : Math.min(100, window.burnRate / 2 * 100)
  return <div className={`burn-window-row state-${window.state}`}>
    <strong>{window.label}</strong>
    <div><span className="burn-track"><i style={{ width: `${width}%` }} /></span><small>{window.knownOutcomes ? `${compactNumber(window.knownOutcomes)} 个结果` : '没有已知结果'}</small></div>
    <span><small>燃尽率</small><strong>{window.burnRate === undefined ? '--' : `${window.burnRate.toFixed(2)}x`}</strong></span>
    <em>{burnStateLabel(window.state)}</em>
  </div>
}

function TrendPanel({ report, mode, onModeChange }: { report: ReliabilityReport; mode: ChartMode; onModeChange: (mode: ChartMode) => void }) {
  const config = {
    throughput: { key: 'throughputPerMinute', label: '吞吐', color: '#2563eb', format: (value: number) => `${value.toFixed(2)} 次/分钟` },
    latency: { key: 'p95LatencyMs', label: 'P95 延迟', color: '#0891b2', format: (value: number) => formatMetric(value, 'ms') },
    errors: { key: 'errorRatePercent', label: '错误率', color: '#c85555', format: (value: number) => `${value.toFixed(2)}%` },
  }[mode]
  const hasValues = report.points.some((point) => point[config.key as keyof typeof point] !== undefined)
  const formatTimestamp = new Date(report.to).getTime() - new Date(report.from).getTime() <= 48 * 60 * 60 * 1000 ? chartHour : chartDay
  return (
    <section className="panel reliability-trend-panel">
      <div className="section-heading chart-heading">
        <div><h2>请求性能趋势</h2><p>{formatDateTime(report.from)} 至 {formatDateTime(report.to)}</p></div>
        <div className="segmented-control compact reliability-chart-mode" role="group" aria-label="趋势指标">
          <button type="button" className={mode === 'throughput' ? 'active' : ''} onClick={() => onModeChange('throughput')}>吞吐</button>
          <button type="button" className={mode === 'latency' ? 'active' : ''} onClick={() => onModeChange('latency')}>延迟</button>
          <button type="button" className={mode === 'errors' ? 'active' : ''} onClick={() => onModeChange('errors')}>错误率</button>
        </div>
      </div>
      <div className="reliability-chart-frame" aria-label={`${config.label}趋势图`}>
        {!report.points.length || !hasValues ? <ChartEmpty mode={mode} /> : (
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={report.points} margin={{ top: 10, right: 12, left: -6, bottom: 0 }}>
              <CartesianGrid stroke="#e8ecef" strokeDasharray="4 4" vertical={false} />
              <XAxis dataKey="timestamp" tickFormatter={formatTimestamp} tick={{ fill: '#77838b', fontSize: 10 }} axisLine={false} tickLine={false} minTickGap={24} />
              <YAxis tickFormatter={(value) => mode === 'errors' ? `${Number(value).toFixed(0)}%` : mode === 'latency' ? compactNumber(Number(value)) : Number(value).toFixed(1)} tick={{ fill: '#77838b', fontSize: 10 }} axisLine={false} tickLine={false} width={52} />
              <Tooltip labelFormatter={(label) => formatDateTime(String(label))} formatter={(value) => [config.format(Number(value)), config.label]} contentStyle={{ border: '1px solid #dce2e6', borderRadius: 6, boxShadow: '0 8px 24px rgba(24, 32, 38, 0.08)', fontSize: 11 }} />
              <Line type="monotone" dataKey={config.key} name={config.label} stroke={config.color} strokeWidth={2.5} dot={false} activeDot={{ r: 4 }} connectNulls={false} isAnimationActive={false} />
            </LineChart>
          </ResponsiveContainer>
        )}
      </div>
    </section>
  )
}

function ChartEmpty({ mode }: { mode: ChartMode }) {
  return <div className="chart-empty"><ChartNoAxesCombined size={22} /><strong>暂无{mode === 'latency' ? '延迟' : mode === 'errors' ? '错误率' : '吞吐'}趋势</strong><span>当前范围没有可绘制的有效样本</span></div>
}

function ErrorDistribution({ errors, totalErrors }: { errors: ErrorClassSummary[]; totalErrors: number }) {
  return (
    <section className="panel error-distribution-panel">
      <div className="section-heading"><div><h2>统一错误分类</h2><p>{compactNumber(totalErrors)} 个已分类错误</p></div><ShieldAlert size={18} /></div>
      {errors.length ? <div className="error-class-list">{errors.map((item) => (
        <div className={`error-class-row class-${item.class}`} key={item.class}>
          <span className="error-class-marker" />
          <strong>{errorLabels[item.class]}</strong>
          <span className="error-class-track"><i style={{ width: `${Math.min(100, item.percent)}%` }} /></span>
          <span>{compactNumber(item.count)}</span>
          <em>{item.percent.toFixed(1)}%</em>
        </div>
      ))}</div> : <CompactEmpty icon={CheckCircle2} title="没有已知错误" detail="当前范围内没有可分类的失败结果" />}
    </section>
  )
}

function SourceHealth({ sources }: { sources: ReliabilitySource[] }) {
  return (
    <section className="panel reliability-source-panel">
      <div className="section-heading"><div><h2>请求数据源</h2><p>覆盖率、新鲜度与来源性能</p></div><span className="section-count">{sources.length}</span></div>
      {sources.length ? <div className="reliability-source-list">{sources.map((source) => <SourceRow key={source.instanceId} source={source} />)}</div> : <CompactEmpty icon={Server} title="没有请求来源" detail="当前筛选中没有可采集请求日志的实例" />}
    </section>
  )
}

function SourceRow({ source }: { source: ReliabilitySource }) {
  const meta = providerMeta[source.kind]
  return <div className="reliability-source-row">
    <span className="source-provider-mark" style={{ color: meta.color }}>{meta.shortLabel}</span>
    <span className="source-main"><strong>{source.instanceName}</strong><small>{formatRelative(source.lastObservedAt)} · {coverage(source.outcomeCoveragePercent)} 结果覆盖</small></span>
    <span className={`source-freshness state-${source.freshness}`}>{freshnessLabel(source.freshness)}</span>
    <span className="source-stat"><small>错误率</small><strong>{optionalPercent(source.metrics.errorRatePercent)}</strong></span>
    <span className="source-stat"><small>P95</small><strong>{optionalLatency(source.metrics.p95LatencyMs)}</strong></span>
  </div>
}

function CorrelationPanel({ correlations }: { correlations: RequestCorrelation[] }) {
  const exact = correlations.filter((correlation) => !correlation.estimated).length
  return (
    <section className="panel correlation-panel">
      <div className="section-heading"><div><h2>跨平台请求关联</h2><p>{exact} 条精确 · {correlations.length - exact} 条估算</p></div><Layers3 size={18} /></div>
      {correlations.length ? <div className="correlation-list">{correlations.map((correlation) => <CorrelationRow key={correlation.id} correlation={correlation} />)}</div> : <CompactEmpty icon={GitPullRequestArrow} title="没有可关联的请求" detail="当前范围没有跨层指纹交集或足够接近的请求特征" />}
    </section>
  )
}

function CorrelationRow({ correlation }: { correlation: RequestCorrelation }) {
  return <article className="correlation-row">
    <time>{formatDateTime(correlation.occurredAt)}</time>
    <div className="correlation-chain">
      {correlation.members.map((member, index) => <span className="correlation-member-wrap" key={`${member.instanceId}-${member.occurredAt}`}>
        {index ? <span className="correlation-arrow"><ArrowRight size={15} /><small>{signedMilliseconds(member.offsetMs)}</small></span> : null}
        <span className="correlation-member"><i style={{ background: providerMeta[member.kind].color }} /><span><strong>{member.instanceName}</strong><small>{member.model || errorLabels[member.errorClass]}</small></span><em className={`outcome-${member.outcome}`}>{outcomeLabel(member.outcome)}</em></span>
      </span>)}
    </div>
    <div className="correlation-evidence"><span className={`confidence-chip confidence-${correlation.confidence}`}>{correlation.estimated ? '估算' : '精确'} · {confidenceLabel(correlation.confidence)}</span><small>{basisLabels(correlation.basis)}</small></div>
    <strong className="correlation-score">{Math.round(correlation.score * 100)}%</strong>
  </article>
}

function AnomalyPanel({ anomalies }: { anomalies: ReliabilityAnomaly[] }) {
  return (
    <section className="panel anomaly-panel">
      <div className="section-heading"><div><h2>异常检测</h2><p>最近 1 小时与此前 6 小时基线</p></div><span className="section-count">{anomalies.length}</span></div>
      {anomalies.length ? <div className="anomaly-list">{anomalies.map((anomaly) => (
        <article className={`anomaly-row severity-${anomaly.severity}`} key={anomaly.id}>
          <span className="risk-icon">{anomaly.type === 'throughput_drop' ? <TrendingDown size={17} /> : <AlertTriangle size={17} />}</span>
          <span><strong>{anomaly.title}{anomaly.instanceName ? ` · ${anomaly.instanceName}` : ''}</strong><small>{anomaly.detail}</small><em>{compactNumber(anomaly.sampleCount)} 当前样本 · {compactNumber(anomaly.baselineSampleCount)} 基线样本</em></span>
          <span className={`confidence-chip confidence-${anomaly.confidence}`}>{confidenceLabel(anomaly.confidence)}</span>
        </article>
      ))}</div> : <CompactEmpty icon={CheckCircle2} title="没有达到阈值的异常" detail="错误率、P95 延迟和吞吐均未偏离基线" />}
    </section>
  )
}

function CapacityPanel({ forecasts }: { forecasts: CapacityForecast[] }) {
  return (
    <section className="panel reliability-capacity-panel">
      <div className="section-heading"><div><h2>容量耗尽预测</h2><p>Sub2API RPM 与 NewAPI USD 余额</p></div><span className="section-count">{forecasts.length}</span></div>
      {forecasts.length ? <div className="reliability-capacity-list">{forecasts.map((forecast) => <CapacityRow key={`${forecast.instanceId}-${forecast.resourceId}`} forecast={forecast} />)}</div> : <CompactEmpty icon={Gauge} title="没有可预测的容量" detail="当前资源缺少 RPM 上限或明确的 USD 渠道余额" />}
    </section>
  )
}

function CapacityRow({ forecast }: { forecast: CapacityForecast }) {
  const rpm = forecast.metric === 'rpm'
  const progress = rpm ? forecast.utilizationPercent : Math.min(100, forecast.utilizationPercent)
  return <article className={`capacity-forecast-row state-${forecast.state}`}>
    <span className="risk-icon"><Gauge size={17} /></span>
    <span className="capacity-forecast-main"><strong>{forecast.resourceName}</strong><small>{forecast.instanceName}</small><span className="capacity-forecast-track"><i style={{ width: `${Math.max(0, progress)}%` }} /></span></span>
    <span className="capacity-forecast-value"><small>{rpm ? '当前 / 上限' : '剩余余额'}</small><strong>{rpm ? `${compactNumber(forecast.current)} / ${compactNumber(forecast.limit)}` : formatMetric(forecast.current, 'USD', 2)}</strong></span>
    <span className="capacity-forecast-value"><small>预计耗尽</small><strong>{forecast.hoursRemaining === undefined ? '--' : durationHours(forecast.hoursRemaining)}</strong></span>
    <span className={`confidence-chip confidence-${forecast.confidence}`}>{capacityStateLabel(forecast.state)}</span>
    <p>{forecast.basis}</p>
  </article>
}

function TimelinePanel({ events }: { events: ReliabilityTimelineEvent[] }) {
  return (
    <section className="panel reliability-timeline-panel">
      <div className="section-heading"><div><h2>故障时间线</h2><p>错误突发、关联失败、采集与容量风险</p></div><Clock3 size={18} /></div>
      {events.length ? <div className="reliability-timeline">{events.map((event) => (
        <article className={`timeline-event severity-${event.severity}`} key={event.id}>
          <span className="timeline-marker">{timelineIcon(event)}</span>
          <time>{formatDateTime(event.occurredAt)}</time>
          <span><strong>{event.title}{event.instanceName ? ` · ${event.instanceName}` : ''}</strong><small>{event.detail}</small></span>
          <span className={`confidence-chip confidence-${event.confidence}`}>{confidenceLabel(event.confidence)}</span>
        </article>
      ))}</div> : <CompactEmpty icon={CheckCircle2} title="当前时间线没有故障事件" detail="没有异常、错误突发、采集故障或容量风险" />}
    </section>
  )
}

function DataQualityBand({ report }: { report: ReliabilityReport }) {
  return <section className="reliability-quality-band"><span><Activity size={16} /></span><div><strong>数据口径</strong><p>{report.notes.join(' ')}</p></div></section>
}

function SLOPolicyDialog({ policy, onClose, onSaved, onError }: { policy: SLOPolicy; onClose: () => void; onSaved: () => Promise<void>; onError: (message: string) => void }) {
  const [name, setName] = useState(policy.name)
  const [target, setTarget] = useState(policy.targetPercent)
  const [latency, setLatency] = useState(policy.latencyObjectiveMs)
  const [windowDays, setWindowDays] = useState(policy.windowDays)
  const [saving, setSaving] = useState(false)
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setSaving(true)
    try {
      await updateSLOPolicy({ name, targetPercent: target, latencyObjectiveMs: latency, windowDays })
      await onSaved()
    } catch (requestError) {
      onError(requestError instanceof Error ? requestError.message : 'SLO 策略更新失败')
    } finally {
      setSaving(false)
    }
  }
  return <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget && !saving) onClose() }}>
    <form className="dialog slo-policy-dialog" role="dialog" aria-modal="true" aria-labelledby="slo-policy-title" onSubmit={(event) => void submit(event)}>
      <div className="dialog-header"><div><h2 id="slo-policy-title">SLO 策略</h2><p>统一请求可用性与延迟目标</p></div><button className="icon-button" type="button" title="关闭" aria-label="关闭" onClick={onClose} disabled={saving}><X size={16} /></button></div>
      <div className="slo-policy-form">
        <label className="form-field"><span>策略名称</span><input required maxLength={120} value={name} onChange={(event) => setName(event.target.value)} disabled={saving} /></label>
        <div className="form-grid">
          <label className="form-field"><span>成功率目标 (%)</span><input type="number" required min="90" max="99.9999" step="0.001" value={target} onChange={(event) => setTarget(Number(event.target.value))} disabled={saving} /></label>
          <label className="form-field"><span>延迟目标 (ms)</span><input type="number" required min="50" max="600000" step="50" value={latency} onChange={(event) => setLatency(Number(event.target.value))} disabled={saving} /></label>
          <label className="form-field"><span>滚动窗口 (天)</span><input type="number" required min="1" max="30" step="1" value={windowDays} onChange={(event) => setWindowDays(Number(event.target.value))} disabled={saving} /></label>
        </div>
        <div className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={saving}>取消</button><button className="primary-button" type="submit" disabled={saving}>{saving ? <LoaderCircle size={15} className="spin" /> : <SlidersHorizontal size={15} />}保存策略</button></div>
      </div>
    </form>
  </div>
}

function CompactEmpty({ icon: Icon, title, detail }: { icon: typeof Activity; title: string; detail: string }) {
  return <div className="reliability-empty"><Icon size={20} /><strong>{title}</strong><span>{detail}</span></div>
}

function ReliabilitySkeleton() {
  return <div className="reliability-skeleton" aria-label="请求分析加载中"><div /><div /><div /><div /></div>
}

function ReliabilityUnavailable({ onRetry }: { onRetry: () => void }) {
  return <div className="reliability-request-state"><CircleSlash2 size={22} /><strong>请求分析不可用</strong><span>无法生成当前可靠性报告</span><button className="secondary-button" type="button" onClick={onRetry}><RefreshCw size={15} />重试</button></div>
}

function optionalPercent(value?: number, precision = 2) { return value === undefined ? '--' : `${value.toFixed(precision)}%` }
function optionalLatency(value?: number) { return value === undefined ? '--' : formatMetric(value, 'ms') }
function coverage(value: number) { return `${value.toFixed(0)}%` }
function errorTone(value?: number) { return value !== undefined && value >= 5 ? 'danger' : value !== undefined && value >= 1 ? 'amber' : 'healthy' }
function latencyTone(value: number | undefined, objective: number) { return value !== undefined && value > objective ? 'danger' : 'cyan' }
function signedMilliseconds(value: number) { return `${value >= 0 ? '+' : ''}${value}ms` }
function durationHours(value: number) { return value < 24 ? `${value.toFixed(1)} 小时` : `${(value / 24).toFixed(1)} 天` }
function outcomeLabel(value: string) { return ({ success: '成功', error: '失败', unknown: '未知' } as Record<string, string>)[value] || value }
function confidenceLabel(value: ReliabilityConfidence) { return ({ exact: '精确', high: '高可信', medium: '中可信', low: '低可信' } as const)[value] }
function freshnessLabel(value: ReliabilitySource['freshness']) { return ({ fresh: '新鲜', stale: '陈旧', no_data: '无数据', collector_error: '采集失败' } as const)[value] }
function sloStateLabel(value: string) { return ({ healthy: '达标', at_risk: '预算偏低', breached: '已违约', insufficient_data: '样本不足' } as Record<string, string>)[value] || value }
function burnStateLabel(value: string) { return ({ healthy: '稳定', warning: '加速', critical: '快速燃尽', insufficient_data: '样本不足' } as Record<string, string>)[value] || value }
function capacityStateLabel(value: string) { return ({ healthy: '充足', warning: '关注', critical: '紧急', unavailable: '不可预测' } as Record<string, string>)[value] || value }
function basisLabels(values: string[]) {
  return values.map((value) => {
    if (value.startsWith('time offset ')) return value.replace('time offset ', '时间偏移 ')
    return ({ 'same model': '模型相同', 'model mismatch': '模型不同', 'same channel': '渠道相同', 'same outcome': '结果相同', 'same error class': '错误类型相同', 'configured route': '已配置路由', 'shared request identifier fingerprint': '请求标识指纹相同' } as Record<string, string>)[value] || value
  }).join(' · ')
}
function timelineIcon(event: ReliabilityTimelineEvent) {
  if (event.type === 'capacity') return <Gauge size={15} />
  if (event.type === 'collector') return <Server size={15} />
  if (event.type === 'correlated_failure') return <GitPullRequestArrow size={15} />
  return event.severity === 'critical' ? <ShieldAlert size={15} /> : <AlertTriangle size={15} />
}
