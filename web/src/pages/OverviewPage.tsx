import { AlertTriangle, BellRing, Boxes, CheckCircle2, CircleDashed, RefreshCw, ShieldCheck, VolumeX } from 'lucide-react'
import { Link } from 'react-router-dom'
import type { DashboardOverview } from '../types'
import { IncidentList } from '../components/IncidentList'
import { InstanceTable } from '../components/InstanceTable'
import { LazyTrendChart } from '../components/LazyTrendChart'
import { MetricGrid } from '../components/MetricGrid'
import { Topology } from '../components/Topology'
import { overallCopy } from '../lib/health'

interface OverviewPageProps {
  overview: DashboardOverview | null
  loading: boolean
  error: string | null
  onRetry: () => void
}

export function OverviewPage({ overview, loading, error, onRetry }: OverviewPageProps) {
  if (loading && !overview) return <DashboardSkeleton />
  if (error && !overview) return <LoadError message={error} onRetry={onRetry} />
  if (!overview) return null

  const { summary } = overview
  const alertSummary = overview.alertSummary || { active: 0, open: 0, acknowledged: 0, silenced: 0, resolved: 0, critical: 0, warning: 0, info: 0 }
  const riskResources = overview.riskResources || []
  const HealthIcon =
    summary.overall === 'healthy'
      ? CheckCircle2
      : summary.overall === 'unknown'
        ? CircleDashed
        : AlertTriangle

  return (
    <div className="dashboard-stack">
      {error ? <div className="inline-warning">数据刷新失败：{error}</div> : null}
      <section className={`health-band health-${summary.overall}`}>
        <div className="health-primary">
          <span className="health-icon"><HealthIcon size={22} /></span>
          <div>
            <h2>{overallCopy(summary.overall, summary.total)}</h2>
            <p>{summary.healthy}/{summary.total} 个实例健康，采集链路最近已检查</p>
          </div>
        </div>
        <div className="health-counts" aria-label="实例状态统计">
          <span><strong>{summary.healthy}</strong> 正常</span>
          <span><strong>{summary.degraded}</strong> 降级</span>
          <span><strong>{summary.down}</strong> 不可用</span>
        </div>
        <div className="read-only-state">
          <ShieldCheck size={17} />
          只读采集
        </div>
      </section>

      <section className={`alert-overview-band ${alertSummary.active > 0 ? 'has-alerts' : ''}`}>
        <div className="alert-overview-primary">
          <span><BellRing size={19} /></span>
          <div>
            <strong>{alertSummary.active > 0 ? `${alertSummary.active} 个待处理告警` : '没有待处理告警'}</strong>
            <small>{alertSummary.critical} 严重 · {alertSummary.warning} 警告 · {alertSummary.silenced} 静默</small>
          </div>
        </div>
        <div className="alert-overview-stats">
          <span><AlertTriangle size={15} />{alertSummary.critical} 严重</span>
          <span><VolumeX size={15} />{alertSummary.silenced} 静默</span>
          <span><Boxes size={15} />{riskResources.reduce((total, group) => total + group.count, 0)} 风险资源</span>
        </div>
        <Link className="secondary-button compact-button" to="/events">进入事件中心</Link>
      </section>

      <Topology instances={overview.instances} relations={overview.topologyRelations || []} />
      <MetricGrid metrics={overview.metrics} />

      <div className="overview-split">
        <LazyTrendChart data={overview.timeseries} />
        <IncidentList incidents={overview.incidents} compact />
      </div>

      <section className="panel risk-resource-panel">
        <div className="section-heading">
          <div><h2>风险资源</h2><p>按实例和资源类型聚合的不可用资源</p></div>
          <Link className="text-button" to="/resources">查看资源</Link>
        </div>
        {riskResources.length === 0 ? (
          <div className="empty-state compact-empty"><CheckCircle2 size={21} /><strong>没有不可用资源</strong></div>
        ) : (
          <div className="risk-resource-list">
            {riskResources.map((group) => (
              <article key={`${group.instanceId}:${group.kind}`}>
                <span className="risk-count">{group.count}</span>
                <div><strong>{group.instanceName}</strong><p>{resourceKindCopy(group.kind)} · {group.samples.map((item) => item.displayName).join('、')}</p></div>
                <AlertTriangle size={17} />
              </article>
            ))}
          </div>
        )}
      </section>

      <InstanceTable instances={overview.instances} compact />
    </div>
  )
}

function resourceKindCopy(kind: string) {
  if (kind === 'account') return '账号'
  if (kind === 'channel') return '渠道'
  if (kind === 'auth_file') return '认证文件'
  return '资源'
}

function DashboardSkeleton() {
  return (
    <div className="dashboard-stack" aria-label="正在加载">
      <div className="skeleton skeleton-health" />
      <div className="skeleton skeleton-topology" />
      <div className="skeleton-grid">
        {Array.from({ length: 6 }, (_, index) => <div className="skeleton skeleton-metric" key={index} />)}
      </div>
      <div className="skeleton skeleton-chart" />
    </div>
  )
}

function LoadError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <div className="load-error">
      <AlertTriangle size={26} />
      <h2>无法连接 RelayCtl API</h2>
      <p>{message}</p>
      <button className="primary-button" type="button" onClick={onRetry}>
        <RefreshCw size={17} />
        重试
      </button>
    </div>
  )
}
