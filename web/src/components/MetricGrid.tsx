import {
  Activity,
  ArrowDownToLine,
  ArrowDownRight,
  ArrowUpFromLine,
  ArrowUpRight,
  Coins,
  Database,
  Gauge,
  GitPullRequestArrow,
  Timer,
  Workflow,
} from 'lucide-react'
import { formatMetric } from '../lib/format'
import type { DashboardMetric } from '../types'

const metricIcons = {
  边缘请求: GitPullRequestArrow,
  上游尝试: Workflow,
  成功率: Activity,
  'P95 延迟': Timer,
  Token: Gauge,
  '输入 Token': ArrowDownToLine,
  '输出 Token': ArrowUpFromLine,
  '缓存 Token': Database,
  '总 Token': Gauge,
  预估成本: Coins,
}

export function MetricGrid({ metrics }: { metrics: DashboardMetric[] }) {
  return (
    <div className="metric-grid">
      {metrics.map((metric) => {
        const Icon = metricIcons[metric.label as keyof typeof metricIcons] || Activity
        const delta = metric.delta
        const favorableDown = metric.label === 'P95 延迟'
        const positive = delta === undefined || (favorableDown ? delta <= 0 : delta >= 0)
        const DeltaIcon = delta !== undefined && delta < 0 ? ArrowDownRight : ArrowUpRight
        return (
          <article className={`metric-tile metric-${metric.layer || 'neutral'}`} key={metric.label}>
            <div className="metric-topline">
              <span className="metric-icon" aria-hidden="true">
                <Icon size={18} />
              </span>
              {delta === undefined ? (
                <span className="metric-delta metric-delta-empty" aria-hidden="true" />
              ) : (
                <span className={`metric-delta ${positive ? 'positive' : 'negative'}`}>
                  <DeltaIcon size={13} />
                  {Math.abs(delta).toFixed(1)}%
                </span>
              )}
            </div>
            <div>
              <p>{metric.label}</p>
              <strong>{formatMetric(metric.value, metric.unit, metric.precision)}</strong>
            </div>
          </article>
        )
      })}
    </div>
  )
}
