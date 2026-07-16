import { lazy, Suspense } from 'react'
import type { TimeseriesPoint } from '../types'

const TrendChart = lazy(() =>
  import('./TrendChart').then((module) => ({ default: module.TrendChart })),
)

interface LazyTrendChartProps {
  data: TimeseriesPoint[]
  mode?: 'both' | 'edge' | 'upstream'
  title?: string
  subtitle?: string
  timeScale?: 'hour' | 'day'
  emptyMessage?: string
}

export function LazyTrendChart({ data, mode = 'both', ...props }: LazyTrendChartProps) {
  return (
    <Suspense fallback={<div className="panel chart-lazy-fallback" aria-label="图表加载中" />}>
      <TrendChart data={data} mode={mode} {...props} />
    </Suspense>
  )
}
