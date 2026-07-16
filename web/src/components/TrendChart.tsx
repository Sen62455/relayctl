import { ChartNoAxesCombined, Info } from 'lucide-react'
import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { chartDay, chartHour, compactNumber } from '../lib/format'
import type { TimeseriesPoint } from '../types'

interface TrendChartProps {
  data: TimeseriesPoint[]
  mode?: 'both' | 'edge' | 'upstream'
  title?: string
  subtitle?: string
  timeScale?: 'hour' | 'day'
  emptyMessage?: string
}

export function TrendChart({
  data,
  mode = 'both',
  title = '请求趋势',
  subtitle = '最近 24 小时，按 2 小时聚合',
  timeScale = 'hour',
  emptyMessage = '当前范围暂无趋势数据',
}: TrendChartProps) {
  const showEdge = mode === 'both' || mode === 'edge'
  const showUpstream = mode === 'both' || mode === 'upstream'
  const formatTimestamp = timeScale === 'day' ? chartDay : chartHour
  return (
    <section className="panel trend-panel">
      <div className="section-heading chart-heading">
        <div>
          <h2>{title}</h2>
          <p>{subtitle}</p>
        </div>
        <div className="chart-legend" aria-label="图例">
          {showEdge ? <span className="legend-edge">边缘请求</span> : null}
          {showUpstream ? <span className="legend-upstream">上游尝试</span> : null}
        </div>
      </div>
      <div className="chart-frame" aria-label="边缘请求与上游尝试趋势图">
        {data.length === 0 ? (
          <div className="chart-empty">
            <ChartNoAxesCombined size={22} />
            <strong>暂无趋势数据</strong>
            <span>{emptyMessage}</span>
          </div>
        ) : (
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={data} margin={{ top: 8, right: 6, left: -18, bottom: 0 }}>
            <CartesianGrid stroke="#e8ecef" strokeDasharray="4 4" vertical={false} />
            <XAxis
              dataKey="timestamp"
              tickFormatter={formatTimestamp}
              tick={{ fill: '#77838b', fontSize: 11 }}
              axisLine={false}
              tickLine={false}
              minTickGap={22}
            />
            <YAxis
              tickFormatter={compactNumber}
              tick={{ fill: '#77838b', fontSize: 11 }}
              axisLine={false}
              tickLine={false}
              width={54}
            />
            <Tooltip
              labelFormatter={(label) => formatTimestamp(String(label))}
              formatter={(value, name) => [Number(value).toLocaleString('zh-CN'), name]}
              contentStyle={{
                border: '1px solid #dce2e6',
                borderRadius: 6,
                boxShadow: '0 8px 24px rgba(24, 32, 38, 0.08)',
                fontSize: 12,
              }}
            />
            {showEdge ? (
              <Line
                type="monotone"
                dataKey="edgeRequests"
                name="边缘请求"
                stroke="#2563eb"
                strokeWidth={2.5}
                dot={false}
                activeDot={{ r: 4 }}
                isAnimationActive={false}
              />
            ) : null}
            {showUpstream ? (
              <Line
                type="monotone"
                dataKey="upstreamAttempts"
                name="上游尝试"
                stroke="#0891b2"
                strokeWidth={2.5}
                dot={false}
                activeDot={{ r: 4 }}
                isAnimationActive={false}
              />
            ) : null}
            </LineChart>
          </ResponsiveContainer>
        )}
      </div>
      {mode === 'both' ? (
        <div className="metric-notice">
          <Info size={14} />
          <span>边缘请求与上游尝试分开统计</span>
        </div>
      ) : null}
    </section>
  )
}
