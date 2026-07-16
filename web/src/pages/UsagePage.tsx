import { useMemo, useState } from 'react'
import {
  Activity,
  ArrowDownRight,
  ArrowDownToLine,
  ArrowUpRight,
  ChartNoAxesCombined,
  CircleDollarSign,
  CircleSlash2,
  Database,
  Download,
  Gauge,
  GitPullRequestArrow,
  Info,
  Layers3,
  RefreshCw,
  TriangleAlert,
  Workflow,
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
import { useUsageBreakdown } from '../hooks/useUsageBreakdown'
import { useUsageReport } from '../hooks/useUsageReport'
import { chartDay, compactNumber, formatMetric, formatRelative } from '../lib/format'
import { providerMeta } from '../lib/providers'
import type {
  Instance,
  MeasurementLayer,
  PlatformKind,
  UsageBreakdownDimension,
  UsageBreakdownItem,
  UsageBreakdownMetric,
  UsageBreakdownReport,
  UsageLayerSummary,
  UsageMetricSet,
  UsagePoint,
  UsageReport,
} from '../types'
import './UsagePage.css'

type UsageRangeDays = 7 | 30 | 90
type UsageChartMetric = 'calls' | 'tokens' | 'cost' | 'errors'
type MetricKey =
  | 'requests'
  | 'attempts'
  | 'successes'
  | 'errors'
  | 'input_tokens'
  | 'output_tokens'
  | 'cached_tokens'
  | 'total_tokens'
  | 'cost_microunits'
type CoverageState = 'complete' | 'available' | 'partial' | 'unavailable' | 'supported_no_data' | 'no_data'

interface MetricCoverage {
  layer?: MeasurementLayer
  metric: string
  state: CoverageState
  availableSources?: number
  totalSources?: number
  availableBuckets?: number
  totalBuckets?: number
}

type NullableUsageSummary = Partial<Record<keyof UsageLayerSummary, number | string | null>>

interface UsageSourceReport {
  instanceId: string
  instanceName?: string
  name?: string
  kind: PlatformKind
  layer: MeasurementLayer
  current?: NullableUsageSummary | null
  previous?: NullableUsageSummary | null
  availableMetrics?: string[]
  qualityFlags?: string[] | Record<string, unknown>
  lastBucketAt?: string
  dataState?: string
}

interface EnhancedUsageReport extends UsageReport {
  previousFrom?: string
  previousTo?: string
  previousSummaries?: UsageLayerSummary[]
  sources?: UsageSourceReport[]
  metricCoverage?: MetricCoverage[]
}

interface UsageMetricSpec {
  key: MetricKey
  label: string
  unit: string
  precision?: number
  icon: typeof Activity
}

interface BreakdownOption<T extends string> {
  value: T
  label: string
}

interface BreakdownConfig {
  supportedKind: PlatformKind
  supportedLabel: string
  dimensions: readonly BreakdownOption<UsageBreakdownDimension>[]
  metrics: readonly BreakdownOption<UsageBreakdownMetric>[]
}

const rangeOptions: UsageRangeDays[] = [7, 30, 90]

const edgeMetricSpecs: UsageMetricSpec[] = [
  { key: 'requests', label: '边缘请求', unit: '次', icon: GitPullRequestArrow },
  { key: 'successes', label: '成功请求', unit: '次', icon: Activity },
  { key: 'total_tokens', label: '总 Token', unit: 'token', icon: Gauge },
  { key: 'cost_microunits', label: '预估成本', unit: 'USD', precision: 2, icon: CircleDollarSign },
]

const upstreamMetricSpecs: UsageMetricSpec[] = [
  { key: 'attempts', label: '上游尝试', unit: '次', icon: Workflow },
  { key: 'total_tokens', label: '总 Token', unit: 'token', icon: Gauge },
  { key: 'input_tokens', label: '输入 Token', unit: 'token', icon: ArrowDownToLine },
  { key: 'cached_tokens', label: '缓存 Token', unit: 'token', icon: Database },
  { key: 'errors', label: '失败调用', unit: '次', icon: TriangleAlert },
  { key: 'cost_microunits', label: '预估成本', unit: 'USD', precision: 2, icon: CircleDollarSign },
]

const summaryProperties: Record<MetricKey, keyof UsageLayerSummary> = {
  requests: 'requests',
  attempts: 'attempts',
  successes: 'successes',
  errors: 'errors',
  input_tokens: 'inputTokens',
  output_tokens: 'outputTokens',
  cached_tokens: 'cachedTokens',
  total_tokens: 'totalTokens',
  cost_microunits: 'costMicrounits',
}

const metricAliases: Record<string, MetricKey> = {
  requests: 'requests',
  attempts: 'attempts',
  successes: 'successes',
  errors: 'errors',
  input_tokens: 'input_tokens',
  inputTokens: 'input_tokens',
  output_tokens: 'output_tokens',
  outputTokens: 'output_tokens',
  cached_tokens: 'cached_tokens',
  cachedTokens: 'cached_tokens',
  total_tokens: 'total_tokens',
  totalTokens: 'total_tokens',
  cost_microunits: 'cost_microunits',
  costMicrounits: 'cost_microunits',
}

const breakdownMetricProperties: Record<UsageBreakdownMetric, keyof UsageMetricSet> = {
  requests: 'requests',
  total_tokens: 'totalTokens',
  cost_microunits: 'costMicrounits',
  attempts: 'attempts',
  successes: 'successes',
  errors: 'errors',
}

const breakdownConfigs: Record<MeasurementLayer, BreakdownConfig> = {
  edge: {
    supportedKind: 'newapi',
    supportedLabel: 'NewAPI',
    dimensions: [
      { value: 'channel', label: '渠道' },
      { value: 'model', label: '模型' },
      { value: 'group', label: '用户组' },
    ],
    metrics: [
      { value: 'requests', label: '请求数' },
      { value: 'total_tokens', label: 'Token' },
      { value: 'cost_microunits', label: '成本' },
    ],
  },
  upstream: {
    supportedKind: 'cliproxyapi',
    supportedLabel: 'CLIProxyAPI',
    dimensions: [
      { value: 'provider', label: '供应商' },
      { value: 'upstream_host', label: '上游主机' },
      { value: 'api_key', label: 'API Key' },
    ],
    metrics: [
      { value: 'attempts', label: '尝试数' },
      { value: 'successes', label: '成功数' },
      { value: 'errors', label: '错误数' },
    ],
  },
}

interface UsagePageProps {
  instances: Instance[]
  refreshEpoch: number
}

export function UsagePage({ instances, refreshEpoch }: UsagePageProps) {
  const [layer, setLayer] = useState<MeasurementLayer>('upstream')
  const [instanceId, setInstanceId] = useState('')
  const [rangeDays, setRangeDays] = useState<UsageRangeDays>(30)
  const [comparePrevious, setComparePrevious] = useState(true)
  const [chartMetric, setChartMetric] = useState<UsageChartMetric>('calls')
  const [breakdownDimension, setBreakdownDimension] = useState<UsageBreakdownDimension>('provider')
  const [breakdownMetric, setBreakdownMetric] = useState<UsageBreakdownMetric>('attempts')
  const { report: rawReport, loading, error, range } = useUsageReport(refreshEpoch, layer, instanceId, rangeDays)
  const report = rawReport as EnhancedUsageReport | null
  const summary = report?.summaries.find((item) => item.layer === layer)
  const previousSummary = report?.previousSummaries?.find((item) => item.layer === layer)
  const layerInstances = useMemo(
    () => instances.filter((instance) => instance.measurementLayer === layer),
    [instances, layer],
  )
  const sources = useMemo(
    () => usageSources(report, layer, layerInstances),
    [layer, layerInstances, report],
  )
  const metricSpecs = layer === 'edge' ? edgeMetricSpecs : upstreamMetricSpecs
  const breakdownConfig = breakdownConfigs[layer]
  const selectedInstance = instanceId ? instances.find((instance) => instance.id === instanceId) : undefined
  const hasSupportedBreakdownInstance = layerInstances.some(
    (instance) => instance.kind === breakdownConfig.supportedKind,
  )
  const breakdownEnabled = selectedInstance
    ? selectedInstance.kind === breakdownConfig.supportedKind
    : hasSupportedBreakdownInstance
  const {
    report: breakdownReport,
    loading: breakdownLoading,
    error: breakdownError,
    retry: retryBreakdown,
  } = useUsageBreakdown(
    refreshEpoch,
    breakdownEnabled,
    layer,
    instanceId,
    range.from,
    range.to,
    breakdownDimension,
    breakdownMetric,
  )
  const coverage = useMemo(
    () => metricSpecs.map((spec) => ({ spec, coverage: metricCoverage(report, layer, spec.key) })),
    [layer, metricSpecs, report],
  )

  const changeLayer = (value: MeasurementLayer) => {
    setLayer(value)
    setInstanceId('')
    setChartMetric('calls')
    setBreakdownDimension(breakdownConfigs[value].dimensions[0].value)
    setBreakdownMetric(breakdownConfigs[value].metrics[0].value)
  }

  return (
    <div className="page-stack usage-page">
      <section className="usage-toolbar" aria-label="用量筛选">
        <div className="segmented-control" aria-label="统计层级">
          <button type="button" className={layer === 'edge' ? 'active' : ''} onClick={() => changeLayer('edge')}>边缘请求</button>
          <button type="button" className={layer === 'upstream' ? 'active' : ''} onClick={() => changeLayer('upstream')}>上游尝试</button>
        </div>
        <label className="filter-field usage-instance-filter">
          <span>实例</span>
          <select value={instanceId} onChange={(event) => setInstanceId(event.target.value)}>
            <option value="">全部{layer === 'edge' ? '边缘' : '上游'}实例</option>
            {layerInstances.map((instance) => <option value={instance.id} key={instance.id}>{instance.name}</option>)}
          </select>
        </label>
        <div className="usage-range-control" aria-label="统计范围">
          {rangeOptions.map((days) => (
            <button
              type="button"
              className={rangeDays === days ? 'active' : ''}
              aria-pressed={rangeDays === days}
              onClick={() => setRangeDays(days)}
              key={days}
            >
              {days} 天
            </button>
          ))}
        </div>
        <label className="usage-compare-toggle">
          <input
            type="checkbox"
            checked={comparePrevious}
            onChange={(event) => setComparePrevious(event.target.checked)}
          />
          <span>对比上一周期</span>
        </label>
        <button
          type="button"
          className="icon-button usage-download"
          aria-label="导出当前用量 CSV"
          title="导出当前用量 CSV"
          disabled={!report?.points.length}
          onClick={() => report && exportUsageCSV(report, layer)}
        >
          <Download size={17} />
        </button>
      </section>

      <div className="usage-scope-line">
        <Info size={15} />
        <span>
          {loading
            ? `读取最近 ${rangeDays} 天用量`
            : layer === 'edge'
              ? '客户端进入 NewAPI 的边缘请求'
              : '代理平台实际发出的调用尝试'}
        </span>
        {report?.previousFrom && comparePrevious ? <small>对比等长上一周期</small> : null}
      </div>

      {error ? <div className="inline-warning">用量刷新失败：{error}</div> : null}

      <div className={`usage-metric-grid usage-metric-grid-${metricSpecs.length}`}>
        {coverage.map(({ spec, coverage: metricState }) => (
          <UsageMetricCard
            key={spec.key}
            spec={spec}
            layer={layer}
            summary={summary}
            previousSummary={previousSummary}
            coverage={metricState}
            comparePrevious={comparePrevious}
          />
        ))}
      </div>

      <UsageEfficiencyPanel
        report={report}
        summary={summary}
        layer={layer}
        breakdown={breakdownReport}
        dimensionLabel={breakdownConfig.dimensions.find((item) => item.value === breakdownDimension)?.label || ''}
      />

      <CoverageNotice coverage={coverage.map((item) => item.coverage)} sourceCount={sources.length} />

      <UsageTrendPanel
        points={report?.points || []}
        layer={layer}
        rangeDays={rangeDays}
        metric={chartMetric}
        onMetricChange={setChartMetric}
        coverage={report?.metricCoverage || []}
      />

      <UsageBreakdownPanel
        config={breakdownConfig}
        dimension={breakdownDimension}
        metric={breakdownMetric}
        report={breakdownReport}
        loading={breakdownLoading}
        error={breakdownError}
        enabled={breakdownEnabled}
        selectedInstance={selectedInstance}
        comparePrevious={comparePrevious}
        onDimensionChange={setBreakdownDimension}
        onMetricChange={setBreakdownMetric}
        onRetry={retryBreakdown}
      />

      <UsageSourcesPanel sources={sources} layer={layer} />
    </div>
  )
}

function UsageMetricCard({
  spec,
  layer,
  summary,
  previousSummary,
  coverage,
  comparePrevious,
}: {
  spec: UsageMetricSpec
  layer: MeasurementLayer
  summary?: UsageLayerSummary
  previousSummary?: UsageLayerSummary
  coverage: MetricCoverage
  comparePrevious: boolean
}) {
  const Icon = spec.icon
  const value = usageMetricValue(summary, spec.key)
  const previous = usageMetricValue(previousSummary, spec.key)
  const unavailable = coverage.state === 'unavailable'
  const supportedNoData = coverage.state === 'supported_no_data' || coverage.state === 'no_data'
  const displayValue = unavailable ? '--' : formatUsageMetric(value, spec)
  const delta = comparePrevious && !unavailable ? percentDelta(value, previous) : undefined
  const positive = delta === undefined || delta >= 0
  const DeltaIcon = delta !== undefined && delta < 0 ? ArrowDownRight : ArrowUpRight
  return (
    <article className={`usage-metric-card metric-tile metric-${layer} ${unavailable ? 'is-unavailable' : ''}`}>
      <div className="usage-metric-topline">
        <span className="metric-icon" aria-hidden="true"><Icon size={18} /></span>
        <MetricCoverageBadge coverage={coverage} />
      </div>
      <div>
        <p>{spec.label}</p>
        <strong>{displayValue}</strong>
        <small>
          {unavailable
            ? '上游未提供'
            : supportedNoData
              ? '已支持，当前无数据'
              : delta === undefined
                ? '当前周期'
                : (
                    <span className={positive ? 'positive' : 'negative'}>
                      <DeltaIcon size={12} />较上期 {Math.abs(delta).toFixed(1)}%
                    </span>
                  )}
        </small>
      </div>
    </article>
  )
}

function MetricCoverageBadge({ coverage }: { coverage: MetricCoverage }) {
  if (coverage.state === 'complete' || coverage.state === 'available') return null
  const label = coverage.state === 'partial'
    ? '部分覆盖'
    : coverage.state === 'unavailable'
      ? '不可用'
      : '暂无数据'
  return <span className={`metric-coverage metric-coverage-${coverage.state}`}>{label}</span>
}

function UsageEfficiencyPanel({
  report,
  summary,
  layer,
  breakdown,
  dimensionLabel,
}: {
  report: EnhancedUsageReport | null
  summary?: UsageLayerSummary
  layer: MeasurementLayer
  breakdown: UsageBreakdownReport | null
  dimensionLabel: string
}) {
  const denominator: MetricKey = layer === 'edge' ? 'requests' : 'attempts'
  const denominatorLabel = layer === 'edge' ? '请求' : '尝试'
  const successRate = deriveEfficiency(
    report,
    summary,
    layer,
    'successes',
    denominator,
    (numerator, base) => formatMetric((numerator / base) * 100, '%', 1),
    `成功数 / ${denominatorLabel}数`,
  )
  const tokensPerCall = deriveEfficiency(
    report,
    summary,
    layer,
    'total_tokens',
    denominator,
    (numerator, base) => formatMetric(numerator / base, 'token'),
    `总 Token / ${denominatorLabel}数`,
  )
  const costPerCall = deriveEfficiency(
    report,
    summary,
    layer,
    'cost_microunits',
    denominator,
    (numerator, base) => formatMetric(numerator / 1_000_000 / base, 'USD', 4),
    `预估成本 / ${denominatorLabel}数`,
  )
  const topConcentration = deriveTopConcentration(breakdown, dimensionLabel)
  const cards = [
    { label: '成功率', icon: Activity, result: successRate },
    { label: `单次${layer === 'edge' ? '请求' : '尝试'} Token`, icon: Gauge, result: tokensPerCall },
    { label: `单次${layer === 'edge' ? '请求' : '尝试'}成本`, icon: CircleDollarSign, result: costPerCall },
    { label: 'Top 1 集中度', icon: Layers3, result: topConcentration },
  ]
  return (
    <section className="usage-efficiency-section" aria-label="效率洞察">
      <div className="usage-subsection-heading">
        <div>
          <h2>效率洞察</h2>
          <p>仅使用完整覆盖指标计算</p>
        </div>
      </div>
      <div className="usage-efficiency-grid">
        {cards.map(({ label, icon: Icon, result }) => (
          <article className={`usage-efficiency-item ${result.available ? '' : 'is-unavailable'}`} key={label}>
            <span className="usage-efficiency-icon" aria-hidden="true"><Icon size={17} /></span>
            <div>
              <p>{label}</p>
              <strong>{result.value}</strong>
              <small>{result.note}</small>
            </div>
          </article>
        ))}
      </div>
    </section>
  )
}

function UsageBreakdownPanel({
  config,
  dimension,
  metric,
  report,
  loading,
  error,
  enabled,
  selectedInstance,
  comparePrevious,
  onDimensionChange,
  onMetricChange,
  onRetry,
}: {
  config: BreakdownConfig
  dimension: UsageBreakdownDimension
  metric: UsageBreakdownMetric
  report: UsageBreakdownReport | null
  loading: boolean
  error: string | null
  enabled: boolean
  selectedInstance?: Instance
  comparePrevious: boolean
  onDimensionChange: (value: UsageBreakdownDimension) => void
  onMetricChange: (value: UsageBreakdownMetric) => void
  onRetry: () => void
}) {
  const dimensionLabel = config.dimensions.find((item) => item.value === dimension)?.label || ''
  const metricLabel = config.metrics.find((item) => item.value === metric)?.label || ''
  const total = report ? breakdownMetricValue(report.currentTotal, metric) : 0
  return (
    <section className="panel usage-breakdown-panel" aria-busy={loading}>
      <div className="section-heading usage-breakdown-heading">
        <div>
          <h2>维度排行</h2>
          <p>{dimensionLabel}贡献与周期变化</p>
        </div>
        {report ? <span className="section-count">{report.totalItems}</span> : null}
      </div>
      <div className="usage-breakdown-controls">
        <div className="usage-breakdown-control-group">
          <span>拆分维度</span>
          <div className="usage-breakdown-tabs" role="tablist" aria-label="用量拆分维度">
            {config.dimensions.map((option) => (
              <button
                type="button"
                role="tab"
                aria-selected={dimension === option.value}
                className={dimension === option.value ? 'active' : ''}
                disabled={!enabled}
                onClick={() => onDimensionChange(option.value)}
                key={option.value}
              >
                {option.label}
              </button>
            ))}
          </div>
        </div>
        <div className="usage-breakdown-control-group">
          <span>排行指标</span>
          <div className="usage-breakdown-tabs" role="tablist" aria-label="用量排行指标">
            {config.metrics.map((option) => (
              <button
                type="button"
                role="tab"
                aria-selected={metric === option.value}
                className={metric === option.value ? 'active' : ''}
                disabled={!enabled}
                onClick={() => onMetricChange(option.value)}
                key={option.value}
              >
                {option.label}
              </button>
            ))}
          </div>
        </div>
        <span className="usage-breakdown-scope">数据来源：{config.supportedLabel}</span>
      </div>

      {!enabled ? (
        <UsageBreakdownState
          icon={CircleSlash2}
          title="当前实例没有细分数据"
          detail={selectedInstance
            ? `${selectedInstance.name} 暂不提供这些维度`
            : `当前没有已接入的 ${config.supportedLabel} 实例`}
        />
      ) : loading && !report ? (
        <div className="usage-breakdown-loading" aria-label="正在加载维度排行">
          {[0, 1, 2, 3].map((item) => <span key={item} />)}
        </div>
      ) : error ? (
        <UsageBreakdownState
          icon={TriangleAlert}
          title="维度排行加载失败"
          detail={error}
          action={(
            <button type="button" className="secondary-button usage-breakdown-retry" onClick={onRetry}>
              <RefreshCw size={15} />
              重试
            </button>
          )}
        />
      ) : report?.state === 'unavailable' ? (
        <UsageBreakdownState
          icon={CircleSlash2}
          title="此维度当前不可用"
          detail={`${config.supportedLabel} 尚未提供所选范围的数据`}
        />
      ) : !report || report.state === 'supported_no_data' || report.items.length === 0 ? (
        <UsageBreakdownState
          icon={ChartNoAxesCombined}
          title="暂无维度数据"
          detail={`所选范围内没有${dimensionLabel}${metricLabel}记录`}
        />
      ) : (
        <div className="usage-breakdown-ranking" role="table" aria-label={`${dimensionLabel}${metricLabel}排行`}>
          <div className={`usage-breakdown-row usage-breakdown-table-head ${comparePrevious ? '' : 'without-compare'}`} role="row">
            <span>排名</span>
            <span>{dimensionLabel}</span>
            <span>{metricLabel}</span>
            <span>占比</span>
            {comparePrevious ? <span>较上期</span> : null}
          </div>
          {report.items.map((item, index) => (
            <UsageBreakdownRow
              item={item}
              index={index}
              metric={metric}
              total={total}
              comparePrevious={comparePrevious}
              key={item.key}
            />
          ))}
          <div className="usage-breakdown-footer">
            显示前 {report.items.length} 项，共 {report.totalItems} 项
          </div>
        </div>
      )}
    </section>
  )
}

function UsageBreakdownRow({
  item,
  index,
  metric,
  total,
  comparePrevious,
}: {
  item: UsageBreakdownItem
  index: number
  metric: UsageBreakdownMetric
  total: number
  comparePrevious: boolean
}) {
  const hasMetric = item.availableMetrics.includes(metric)
  const current = breakdownMetricValue(item.current, metric)
  const previous = breakdownMetricValue(item.previous, metric)
  const share = hasMetric && total > 0 ? (current / total) * 100 : 0
  const delta = hasMetric ? percentDelta(current, previous) : undefined
  return (
    <div className={`usage-breakdown-row ${comparePrevious ? '' : 'without-compare'}`} role="row">
      <span className="usage-breakdown-rank">{index + 1}</span>
      <span className="usage-breakdown-identity">
        <strong>{item.label || '未标记'}</strong>
        <small>{item.instanceName}</small>
        <i aria-hidden="true"><b style={{ width: `${Math.min(100, Math.max(share > 0 ? 2 : 0, share))}%` }} /></i>
      </span>
      <strong className="usage-breakdown-value">{hasMetric ? formatBreakdownMetric(current, metric) : '--'}</strong>
      <span className="usage-breakdown-share">{hasMetric && total > 0 ? `${share.toFixed(1)}%` : '--'}</span>
      {comparePrevious ? (
        <span className={`usage-breakdown-delta ${delta === undefined ? '' : delta >= 0 ? 'positive' : 'negative'}`}>
          {delta === undefined ? '无基期' : `${delta >= 0 ? '+' : ''}${delta.toFixed(1)}%`}
        </span>
      ) : null}
    </div>
  )
}

function UsageBreakdownState({
  icon: Icon,
  title,
  detail,
  action,
}: {
  icon: typeof Activity
  title: string
  detail: string
  action?: React.ReactNode
}) {
  return (
    <div className="usage-breakdown-state">
      <Icon size={22} />
      <strong>{title}</strong>
      <span>{detail}</span>
      {action}
    </div>
  )
}

function CoverageNotice({ coverage, sourceCount }: { coverage: MetricCoverage[]; sourceCount: number }) {
  const unavailable = coverage.filter((item) => item.state === 'unavailable').length
  const partial = coverage.filter((item) => item.state === 'partial').length
  const noData = coverage.filter((item) => item.state === 'supported_no_data' || item.state === 'no_data').length
  const complete = coverage.length - unavailable - partial - noData
  return (
    <section className="usage-coverage-notice" aria-label="指标覆盖情况">
      <span className="coverage-notice-icon"><Layers3 size={17} /></span>
      <div>
        <strong>{sourceCount} 个数据来源</strong>
        <span>{complete} 项完整{partial ? `，${partial} 项部分覆盖` : ''}{unavailable ? `，${unavailable} 项不可用` : ''}{noData ? `，${noData} 项暂无数据` : ''}</span>
      </div>
    </section>
  )
}

function UsageTrendPanel({
  points,
  layer,
  rangeDays,
  metric,
  onMetricChange,
  coverage,
}: {
  points: UsagePoint[]
  layer: MeasurementLayer
  rangeDays: UsageRangeDays
  metric: UsageChartMetric
  onMetricChange: (metric: UsageChartMetric) => void
  coverage: MetricCoverage[]
}) {
  const metricKey: MetricKey = metric === 'calls'
    ? layer === 'edge' ? 'requests' : 'attempts'
    : metric === 'tokens'
      ? 'total_tokens'
      : metric === 'cost'
        ? 'cost_microunits'
        : 'errors'
  const metricState = coverage.length
    ? metricCoverage({ metricCoverage: coverage } as EnhancedUsageReport, layer, metricKey)
    : { metric: metricKey, state: 'complete' as CoverageState }
  const chartConfig = usageChartConfig(metric, layer)
  const chartData = points.map((point) => ({
    ...point,
    costDisplay: point.costMicrounits / 1_000_000,
  }))
  const chartUnavailable = metricState.state === 'unavailable'
  return (
    <section className="panel usage-trend-panel">
      <div className="section-heading usage-chart-heading">
        <div>
          <h2>{chartConfig.title}</h2>
          <p>最近 {rangeDays} 天，按日聚合（UTC）</p>
        </div>
        <div className="usage-chart-tabs" role="tablist" aria-label="趋势指标">
          {(['calls', 'tokens', 'cost', 'errors'] as UsageChartMetric[]).map((value) => (
            <button
              type="button"
              role="tab"
              aria-selected={metric === value}
              className={metric === value ? 'active' : ''}
              onClick={() => onMetricChange(value)}
              key={value}
            >
              {usageChartConfig(value, layer).tab}
            </button>
          ))}
        </div>
      </div>
      <div className="usage-chart-frame" aria-label={`${chartConfig.title}图`}>
        {chartUnavailable ? (
          <div className="chart-empty">
            <CircleSlash2 size={22} />
            <strong>此指标不可用</strong>
            <span>所选来源没有提供该指标</span>
          </div>
        ) : chartData.length === 0 ? (
          <div className="chart-empty">
            <ChartNoAxesCombined size={22} />
            <strong>暂无趋势数据</strong>
            <span>所选时间和实例范围内没有用量桶</span>
          </div>
        ) : (
          <ResponsiveContainer width="100%" height="100%">
            <LineChart data={chartData} margin={{ top: 8, right: 8, left: -12, bottom: 0 }}>
              <CartesianGrid stroke="#e8ecef" strokeDasharray="4 4" vertical={false} />
              <XAxis
                dataKey="timestamp"
                tickFormatter={chartDay}
                tick={{ fill: '#77838b', fontSize: 11 }}
                axisLine={false}
                tickLine={false}
                minTickGap={22}
              />
              <YAxis
                tickFormatter={chartConfig.tickFormatter}
                tick={{ fill: '#77838b', fontSize: 11 }}
                axisLine={false}
                tickLine={false}
                width={60}
              />
              <Tooltip
                labelFormatter={(label) => chartDay(String(label))}
                formatter={(value) => [chartConfig.valueFormatter(Number(value)), chartConfig.title]}
                contentStyle={{ border: '1px solid #dce2e6', borderRadius: 6, boxShadow: '0 8px 24px rgba(24, 32, 38, 0.08)', fontSize: 12 }}
              />
              <Line
                type="monotone"
                dataKey={chartConfig.dataKey}
                name={chartConfig.title}
                stroke={layer === 'edge' ? '#2563eb' : '#0891b2'}
                strokeWidth={2.5}
                dot={false}
                activeDot={{ r: 4 }}
                isAnimationActive={false}
              />
            </LineChart>
          </ResponsiveContainer>
        )}
      </div>
    </section>
  )
}

function UsageSourcesPanel({ sources, layer }: { sources: UsageSourceReport[]; layer: MeasurementLayer }) {
  const primaryMetric: MetricKey = layer === 'edge' ? 'requests' : 'attempts'
  return (
    <section className="panel usage-sources-panel">
      <div className="section-heading">
        <div>
          <h2>来源拆分</h2>
          <p>各实例的贡献、指标覆盖与采集新鲜度</p>
        </div>
        <span className="section-count">{sources.length}</span>
      </div>
      {sources.length === 0 ? (
        <div className="empty-state">
          <strong>没有可用数据来源</strong>
          <span>请先添加并同步对应层级的实例</span>
        </div>
      ) : (
        <>
          <div className="usage-source-table-wrap">
            <table className="usage-source-table">
              <thead>
                <tr>
                  <th>实例 / 平台</th>
                  <th>数据状态</th>
                  <th>{layer === 'edge' ? '边缘请求' : '上游尝试'}</th>
                  <th>总 Token</th>
                  <th>预估成本</th>
                  <th>指标质量</th>
                  <th>最近数据</th>
                </tr>
              </thead>
              <tbody>
                {sources.map((source) => (
                  <UsageSourceRow source={source} primaryMetric={primaryMetric} key={source.instanceId} />
                ))}
              </tbody>
            </table>
          </div>
          <div className="usage-source-mobile-list">
            {sources.map((source) => (
              <UsageSourceMobileRow source={source} primaryMetric={primaryMetric} key={source.instanceId} />
            ))}
          </div>
        </>
      )}
    </section>
  )
}

function UsageSourceRow({ source, primaryMetric }: { source: UsageSourceReport; primaryMetric: MetricKey }) {
  const provider = providerMeta[source.kind]
  const flags = qualityFlags(source.qualityFlags)
  return (
    <tr>
      <td>
        <span className="usage-source-name">
          <i style={{ background: provider.color }} />
          <span><strong>{source.instanceName || source.name || source.instanceId}</strong><small>{provider.label}</small></span>
        </span>
      </td>
      <td><SourceState state={source.dataState} /></td>
      <td>{compactNumber(sourceMetric(source, primaryMetric))}</td>
      <td>{sourceHasMetric(source, 'total_tokens') ? compactNumber(sourceMetric(source, 'total_tokens')) : '--'}</td>
      <td>{sourceHasMetric(source, 'cost_microunits') ? formatMetric(sourceMetric(source, 'cost_microunits') / 1_000_000, 'USD', 2) : '--'}</td>
      <td><span className={`source-quality ${flags.length ? 'has-warning' : ''}`}>{flags.length ? flags.slice(0, 2).map(qualityFlagLabel).join(' · ') : '完整'}</span></td>
      <td>{formatRelative(source.lastBucketAt)}</td>
    </tr>
  )
}

function UsageSourceMobileRow({ source, primaryMetric }: { source: UsageSourceReport; primaryMetric: MetricKey }) {
  const provider = providerMeta[source.kind]
  return (
    <article className="usage-source-mobile-row">
      <span className="provider-symbol" style={{ '--provider-color': provider.color } as React.CSSProperties}>{provider.shortLabel}</span>
      <div>
        <strong>{source.instanceName || source.name || source.instanceId}</strong>
        <span>{compactNumber(sourceMetric(source, primaryMetric))} {primaryMetric === 'requests' ? '请求' : '尝试'} · {sourceHasMetric(source, 'total_tokens') ? `${compactNumber(sourceMetric(source, 'total_tokens'))} Token` : 'Token 不可用'}</span>
        <small>{formatRelative(source.lastBucketAt)}</small>
      </div>
      <SourceState state={source.dataState} />
    </article>
  )
}

function SourceState({ state = 'no_data' }: { state?: string }) {
  const normalized = state.toLowerCase()
  const tone = normalized === 'fresh' || normalized === 'current' || normalized === 'healthy' || normalized === 'available'
    ? 'healthy'
    : normalized === 'retrying'
        || normalized === 'stale'
        || normalized === 'failing'
        || normalized === 'partial'
        || normalized === 'collector_error'
      ? 'warning'
      : 'neutral'
  const labels: Record<string, string> = {
    fresh: '最新',
    current: '最新',
    healthy: '最新',
    available: '有数据',
    partial: '部分数据',
    stale: '已过期',
    retrying: '采集重试',
    failing: '采集失败',
    collector_error: '采集失败',
    never: '待首次采集',
    never_collected: '待首次采集',
    no_data: '暂无数据',
    supported_no_data: '暂无数据',
    unavailable: '不支持',
  }
  return <span className={`source-state source-state-${tone}`}>{labels[normalized] || normalized}</span>
}

function metricCoverage(report: EnhancedUsageReport | null, layer: MeasurementLayer, key: MetricKey): MetricCoverage {
  if (!report?.metricCoverage) return { layer, metric: key, state: 'complete' }
  const entry = report.metricCoverage.find((item) => item.layer === layer && normalizeMetricKey(item.metric) === key)
  return entry || { layer, metric: key, state: 'unavailable' }
}

function usageMetricValue(summary: UsageLayerSummary | undefined, key: MetricKey) {
  if (!summary) return 0
  const value = summary[summaryProperties[key]]
  return typeof value === 'number' && Number.isFinite(value) ? value : 0
}

function sourceMetric(source: UsageSourceReport, key: MetricKey) {
  const value = source.current?.[summaryProperties[key]]
  return typeof value === 'number' && Number.isFinite(value) ? value : 0
}

function sourceHasMetric(source: UsageSourceReport, key: MetricKey) {
  if (!source.availableMetrics) return source.current?.[summaryProperties[key]] != null
  return source.availableMetrics.some((value) => normalizeMetricKey(value) === key)
}

function normalizeMetricKey(value: string) {
  return metricAliases[value] || value
}

interface EfficiencyResult {
  available: boolean
  value: string
  note: string
}

function deriveEfficiency(
  report: EnhancedUsageReport | null,
  summary: UsageLayerSummary | undefined,
  layer: MeasurementLayer,
  numeratorKey: MetricKey,
  denominatorKey: MetricKey,
  formatter: (numerator: number, denominator: number) => string,
  definition: string,
): EfficiencyResult {
  const coverageStates = [
    metricCoverage(report, layer, numeratorKey).state,
    metricCoverage(report, layer, denominatorKey).state,
  ]
  if (coverageStates.includes('partial')) {
    return { available: false, value: '--', note: '部分来源未提供，暂不计算' }
  }
  if (coverageStates.some((state) => state !== 'complete' && state !== 'available')) {
    return { available: false, value: '--', note: '当前来源未提供所需指标' }
  }
  if (!summary) return { available: false, value: '--', note: '当前周期没有汇总数据' }
  const numerator = usageMetricValue(summary, numeratorKey)
  const denominator = usageMetricValue(summary, denominatorKey)
  if (denominator <= 0) return { available: false, value: '--', note: `当前周期没有${definition.split(' / ')[1]}` }
  return { available: true, value: formatter(numerator, denominator), note: definition }
}

function deriveTopConcentration(
  report: UsageBreakdownReport | null,
  dimensionLabel: string,
): EfficiencyResult {
  if (!report || report.state === 'supported_no_data') {
    return { available: false, value: '--', note: '当前周期没有维度数据' }
  }
  if (report.state !== 'available' || !report.availableMetrics.includes(report.metric)) {
    return { available: false, value: '--', note: '当前维度未提供所选指标' }
  }
  const total = breakdownMetricValue(report.currentTotal, report.metric)
  const top = report.items[0]
  if (!top || total <= 0 || !top.availableMetrics.includes(report.metric)) {
    return { available: false, value: '--', note: '当前周期没有可计算用量' }
  }
  const topValue = breakdownMetricValue(top.current, report.metric)
  return {
    available: true,
    value: formatMetric((topValue / total) * 100, '%', 1),
    note: `第一名 / ${dimensionLabel}总量`,
  }
}

function breakdownMetricValue(values: UsageMetricSet, metric: UsageBreakdownMetric) {
  const value = values[breakdownMetricProperties[metric]]
  return typeof value === 'number' && Number.isFinite(value) ? value : 0
}

function formatBreakdownMetric(value: number, metric: UsageBreakdownMetric) {
  if (metric === 'cost_microunits') return formatMetric(value / 1_000_000, 'USD', 2)
  if (metric === 'total_tokens') return `${compactNumber(value)} Token`
  return compactNumber(value)
}

function formatUsageMetric(value: number, spec: UsageMetricSpec) {
  const normalized = spec.key === 'cost_microunits' ? value / 1_000_000 : value
  return formatMetric(normalized, spec.unit, spec.precision)
}

function percentDelta(current: number, previous: number) {
  if (!Number.isFinite(current) || !Number.isFinite(previous) || previous === 0) return undefined
  return ((current - previous) / Math.abs(previous)) * 100
}

function usageSources(report: EnhancedUsageReport | null, layer: MeasurementLayer, instances: Instance[]) {
  if (report?.sources) return report.sources.filter((source) => source.layer === layer)
  return instances.map<UsageSourceReport>((instance) => ({
    instanceId: instance.id,
    instanceName: instance.name,
    kind: instance.kind,
    layer,
    current: null,
    availableMetrics: [],
    qualityFlags: [],
    dataState: 'no_data',
  }))
}

function qualityFlags(value: UsageSourceReport['qualityFlags']) {
  if (!value) return []
  if (Array.isArray(value)) return value
  return Object.entries(value).filter(([, enabled]) => enabled === true).map(([key]) => key)
}

function qualityFlagLabel(value: string) {
  const labels: Record<string, string> = {
    processLocalCounters: '滚动计数',
    processRestartMayUndercount: '重启可能少计',
    timestampsInferredFromPosition: '时间为推定值',
    errorsUnavailable: '无错误数',
    tokenBreakdownUnavailable: '无 Token 拆分',
    tokensUnavailable: '无 Token',
    costUnavailable: '无成本',
    mixedCurrency: '多币种',
  }
  return labels[value] || value
}

function usageChartConfig(metric: UsageChartMetric, layer: MeasurementLayer) {
  if (metric === 'tokens') {
    return { tab: 'Token', title: 'Token 趋势', dataKey: 'totalTokens', tickFormatter: compactNumber, valueFormatter: (value: number) => `${value.toLocaleString('zh-CN')} Token` }
  }
  if (metric === 'cost') {
    return { tab: '成本', title: '成本趋势', dataKey: 'costDisplay', tickFormatter: (value: number) => `$${compactNumber(value)}`, valueFormatter: (value: number) => formatMetric(value, 'USD', 2) }
  }
  if (metric === 'errors') {
    return { tab: '错误', title: '错误趋势', dataKey: 'errors', tickFormatter: compactNumber, valueFormatter: (value: number) => `${value.toLocaleString('zh-CN')} 次` }
  }
  return {
    tab: '调用',
    title: layer === 'edge' ? '边缘请求趋势' : '上游尝试趋势',
    dataKey: layer === 'edge' ? 'edgeRequests' : 'upstreamAttempts',
    tickFormatter: compactNumber,
    valueFormatter: (value: number) => `${value.toLocaleString('zh-CN')} 次`,
  }
}

function exportUsageCSV(report: EnhancedUsageReport, layer: MeasurementLayer) {
  const header = ['date', 'edge_requests', 'upstream_attempts', 'errors', 'total_tokens', 'cost_usd']
  const rows = report.points.map((point) => [
    point.timestamp.slice(0, 10),
    point.edgeRequests,
    point.upstreamAttempts,
    point.errors,
    point.totalTokens,
    (point.costMicrounits / 1_000_000).toFixed(6),
  ])
  const csv = [header, ...rows].map((row) => row.map(csvCell).join(',')).join('\r\n')
  const blob = new Blob([`\uFEFF${csv}`], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = `relayctl-usage-${layer}-${report.from.slice(0, 10)}-${report.to.slice(0, 10)}.csv`
  anchor.click()
  URL.revokeObjectURL(url)
}

function csvCell(value: string | number) {
  const text = String(value)
  return /[",\r\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text
}
