import {
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from 'react'
import {
  Activity,
  Archive,
  ArrowDown,
  ArrowUp,
  Boxes,
  ChevronLeft,
  ChevronRight,
  CircleGauge,
  CircleHelp,
  CircleOff,
  Clock3,
  Database,
  Eye,
  FilterX,
  History,
  LoaderCircle,
  Play,
  RefreshCw,
  Search,
  Server,
  Settings2,
  ShieldAlert,
  Timer,
  Wrench,
  X,
} from 'lucide-react'
import { executeResourceAction } from '../api'
import { useAuth } from '../auth/AuthContext'
import { ResourceFormDialog } from '../components/ResourceFormDialog'
import { useResourceDetail } from '../hooks/useResourceDetail'
import { useResources } from '../hooks/useResources'
import { formatDateTime, formatRelative } from '../lib/format'
import { providerMeta } from '../lib/providers'
import type {
  ExternalResource,
  Instance,
  ManagementOperation,
  ResourceAction,
  ResourceAssessment,
  ResourceDetail,
  ResourceFormDefinition,
  ResourceHealthFilter,
  ResourceMutationExecution,
  ResourceSort,
  ResourceSummary,
} from '../types'

const healthyResourceStatuses = new Set(['active', 'available', 'enabled', 'normal', 'ready'])
const warningResourceStatuses = new Set([
  'auto_disabled',
  'limited',
  'overloaded',
  'pending',
  'rate_limited',
  'rate-limited',
  'refreshing',
  'unavailable',
])
const neutralResourceStatuses = new Set(['disabled', 'inactive', 'unknown'])
const emptyResourceItems: ExternalResource[] = []
const emptyAssessmentReasons: string[] = []
const pageSizes = [25, 50, 100]
const managementRefreshPollIntervalMs = 1_500
const managementRefreshTimeoutMs = 45_000

interface PendingResourceRefresh {
  resourceId: string
  actionLabel: string
  scheduledAt: string
  expiresAt: number
  timedOut: boolean
}

const summaryFilters = [
  { health: '', key: 'total', label: '全部', Icon: Boxes },
  { health: 'available', key: 'available', label: '可用', Icon: CircleGauge },
  { health: 'unavailable', key: 'unavailable', label: '不可用', Icon: CircleOff },
  { health: 'unknown', key: 'unknown', label: '未知', Icon: CircleHelp },
  { health: 'attention', key: 'attention', label: '需关注', Icon: Activity },
  { health: 'stale', key: 'stale', label: '陈旧', Icon: Clock3 },
  { health: 'retired', key: 'retired', label: '已退役', Icon: Archive },
] as const

const reasonLabels: Record<string, string> = {
  disabled: '已停用',
  unavailable: '上游标记为不可用',
  unknown: '可用性尚未确认',
  stale: '资源快照已陈旧',
  retired: '资源已从上游移除',
  not_schedulable: '当前不可调度',
  recent_failures: '近期存在失败请求',
  rate_limited: '当前受到速率限制',
  overloaded: '上游处于过载窗口',
  auto_disabled: '已被上游自动停用',
}

type AttributeFormat = 'balance' | 'boolean' | 'cost_microunits' | 'date' | 'integer' | 'milliseconds' | 'usd' | 'bytes'

interface AttributeDefinition {
  key: string
  label: string
  format?: AttributeFormat
}

const safeAttributeDefinitions: Record<string, readonly AttributeDefinition[]> = {
  account: [
    { key: 'platform', label: '平台' },
    { key: 'accountType', label: '账号类型' },
    { key: 'schedulable', label: '可调度', format: 'boolean' },
    { key: 'groupCount', label: '分组数量', format: 'integer' },
    { key: 'lastUsedAt', label: '最后使用', format: 'date' },
    { key: 'rateLimitedAt', label: '限流开始', format: 'date' },
    { key: 'rateLimitResetAt', label: '限流恢复', format: 'date' },
    { key: 'overloadUntil', label: '过载结束', format: 'date' },
    { key: 'sessionWindowEnd', label: '会话窗口结束', format: 'date' },
    { key: 'sourceUpdatedAt', label: '上游更新时间', format: 'date' },
    { key: 'sessionWindowStatus', label: '会话窗口状态' },
  ],
  channel: [
    { key: 'channelTypeName', label: '渠道类型' },
    { key: 'enabled', label: '已启用', format: 'boolean' },
    { key: 'modelCount', label: '模型数量', format: 'integer' },
    { key: 'groupCount', label: '分组数量', format: 'integer' },
    { key: 'responseTimeMs', label: '响应时间', format: 'milliseconds' },
    { key: 'balance', label: '余额', format: 'balance' },
    { key: 'balanceUsd', label: '余额', format: 'usd' },
    { key: 'usedQuota', label: '已用额度', format: 'integer' },
    { key: 'multiKey', label: '多 Key', format: 'boolean' },
    { key: 'keyCount', label: 'Key 数量', format: 'integer' },
    { key: 'weight', label: '权重', format: 'integer' },
    { key: 'priority', label: '优先级', format: 'integer' },
    { key: 'tag', label: '标签' },
    { key: 'lastTestAt', label: '最后测试', format: 'date' },
  ],
  auth_file: [
    { key: 'provider', label: 'Provider' },
    { key: 'accountType', label: '凭证类型' },
    { key: 'email', label: '账号' },
    { key: 'projectId', label: '项目 ID' },
    { key: 'available', label: '可用', format: 'boolean' },
    { key: 'disabled', label: '已停用', format: 'boolean' },
    { key: 'unavailable', label: '暂不可用', format: 'boolean' },
    { key: 'runtimeOnly', label: '仅运行时', format: 'boolean' },
    { key: 'source', label: '来源' },
    { key: 'success', label: '累计成功', format: 'integer' },
    { key: 'failed', label: '累计失败', format: 'integer' },
    { key: 'recentSuccess', label: '窗口成功', format: 'integer' },
    { key: 'recentFailed', label: '窗口失败', format: 'integer' },
    { key: 'windowMinutes', label: '统计窗口（分钟）', format: 'integer' },
    { key: 'sizeBytes', label: '文件大小', format: 'bytes' },
    { key: 'priority', label: '优先级', format: 'integer' },
    { key: 'websockets', label: 'WebSocket', format: 'boolean' },
    { key: 'createdAt', label: '上游创建时间', format: 'date' },
    { key: 'updatedAt', label: '上游更新时间', format: 'date' },
    { key: 'lastRefreshAt', label: '最后刷新', format: 'date' },
    { key: 'nextRetryAfter', label: '下次重试', format: 'date' },
  ],
  group: [
    { key: 'platform', label: '平台' },
    { key: 'accountCount', label: '账号数量', format: 'integer' },
    { key: 'activeAccountCount', label: '活跃账号', format: 'integer' },
    { key: 'rateLimitedAccountCount', label: '限流账号', format: 'integer' },
    { key: 'rateMultiplier', label: '倍率' },
    { key: 'exclusive', label: '独占分组', format: 'boolean' },
    { key: 'subscriptionType', label: '订阅类型' },
    { key: 'todayCostMicrounits', label: '今日成本', format: 'cost_microunits' },
    { key: 'totalCostMicrounits', label: '累计成本', format: 'cost_microunits' },
    { key: 'concurrencyUsed', label: '并发已用', format: 'integer' },
    { key: 'concurrencyMax', label: '并发上限', format: 'integer' },
    { key: 'sessionsUsed', label: 'Session 已用', format: 'integer' },
    { key: 'sessionsMax', label: 'Session 上限', format: 'integer' },
    { key: 'rpmUsed', label: 'RPM 已用', format: 'integer' },
    { key: 'rpmMax', label: 'RPM 上限', format: 'integer' },
    { key: 'sortOrder', label: '排序', format: 'integer' },
    { key: 'sourceUpdatedAt', label: '上游更新时间', format: 'date' },
  ],
  client_key: [
    { key: 'masked', label: '已脱敏', format: 'boolean' },
  ],
  cli_config: [
    { key: 'usageStatisticsEnabled', label: '用量统计', format: 'boolean' },
    { key: 'requestRetry', label: '请求重试次数', format: 'integer' },
    { key: 'maxRetryIntervalSeconds', label: '最大重试间隔（秒）', format: 'integer' },
    { key: 'forceModelPrefix', label: '强制模型前缀', format: 'boolean' },
    { key: 'websocketAuth', label: 'WebSocket 鉴权', format: 'boolean' },
    { key: 'routingStrategy', label: '路由策略' },
    { key: 'quotaSwitchProject', label: '配额耗尽切换项目', format: 'boolean' },
    { key: 'quotaSwitchPreviewModel', label: '配额耗尽切换预览模型', format: 'boolean' },
  ],
  collector: [
    { key: 'collectorState', label: '采集状态' },
    { key: 'mode', label: '模式' },
    { key: 'transport', label: '传输方式' },
    { key: 'upstreamConfigured', label: '上游已配置', format: 'boolean' },
    { key: 'events', label: '队列事件', format: 'integer' },
    { key: 'deadLetters', label: '死信数量', format: 'integer' },
    { key: 'totalInserted', label: '累计写入', format: 'integer' },
    { key: 'totalSkipped', label: '累计跳过', format: 'integer' },
    { key: 'lastConsumedAt', label: '最后消费', format: 'date' },
    { key: 'lastInsertedAt', label: '最后写入', format: 'date' },
    { key: 'errorPresent', label: '存在错误', format: 'boolean' },
    { key: 'errorFingerprint', label: '错误指纹' },
    { key: 'todayCalls', label: '今日请求', format: 'integer' },
    { key: 'todaySuccess', label: '今日成功', format: 'integer' },
    { key: 'todayFailure', label: '今日失败', format: 'integer' },
    { key: 'todayTokens', label: '今日 Token', format: 'integer' },
    { key: 'todayCostMicrounits', label: '今日成本', format: 'cost_microunits' },
    { key: 'rolling30mCalls', label: '近 30 分钟请求', format: 'integer' },
    { key: 'rolling30mSuccess', label: '近 30 分钟成功', format: 'integer' },
    { key: 'rolling30mFailure', label: '近 30 分钟失败', format: 'integer' },
    { key: 'rolling30mTokens', label: '近 30 分钟 Token', format: 'integer' },
    { key: 'rolling30mCostMicrounits', label: '近 30 分钟成本', format: 'cost_microunits' },
    { key: 'topModelCount', label: '今日活跃模型', format: 'integer' },
    { key: 'trafficTimelinePointCount', label: '流量时间点', format: 'integer' },
    { key: 'requestHealthTimelinePointCount', label: '健康时间点', format: 'integer' },
    { key: 'channelHealthCount', label: '渠道健康样本', format: 'integer' },
    { key: 'channelHealthCalls', label: '渠道请求', format: 'integer' },
    { key: 'channelHealthSuccess', label: '渠道成功', format: 'integer' },
    { key: 'channelHealthFailure', label: '渠道失败', format: 'integer' },
    { key: 'channelHealthTokens', label: '渠道 Token', format: 'integer' },
    { key: 'channelHealthCostMicrounits', label: '渠道成本', format: 'cost_microunits' },
  ],
}

interface ResourcesPageProps {
  instances: Instance[]
  refreshEpoch: number
}

export function ResourcesPage({ instances, refreshEpoch }: ResourcesPageProps) {
	const { can } = useAuth()
	const canManage = can('resources.manage')
  const [search, setSearch] = useState('')
  const deferredSearch = useDeferredValue(search.trim())
  const [instanceId, setInstanceId] = useState('')
  const [kind, setKind] = useState('')
  const [health, setHealth] = useState<ResourceHealthFilter | ''>('')
  const [sort, setSort] = useState<ResourceSort>('lastSeenAt')
  const [direction, setDirection] = useState<'asc' | 'desc'>('desc')
  const [offset, setOffset] = useState(0)
  const [limit, setLimit] = useState(25)
  const [selectedResource, setSelectedResource] = useState<ExternalResource | null>(null)
  const [actionRefreshEpoch, setActionRefreshEpoch] = useState(0)
  const [pendingAction, setPendingAction] = useState<ResourceAction | null>(null)
  const [pendingForm, setPendingForm] = useState<ResourceFormDefinition | null>(null)
  const [executingActionId, setExecutingActionId] = useState<string | null>(null)
  const [notice, setNotice] = useState<{ tone: 'success' | 'error'; message: string } | null>(null)
  const [pendingResourceRefresh, setPendingResourceRefresh] = useState<PendingResourceRefresh | null>(null)
  const actionTriggerRef = useRef<HTMLButtonElement | null>(null)
  const formTriggerRef = useRef<HTMLButtonElement | null>(null)
  const effectiveRefreshEpoch = refreshEpoch + actionRefreshEpoch

  const query = useMemo(() => ({
    instanceId: instanceId || undefined,
    kind: kind || undefined,
    q: deferredSearch || undefined,
    health: health || undefined,
    sort,
    direction,
    offset,
    limit,
  }), [deferredSearch, direction, health, instanceId, kind, limit, offset, sort])
  const { resources, loading, error } = useResources(effectiveRefreshEpoch, query)
  const {
    detail: selectedDetail,
    loading: detailLoading,
    error: detailError,
    retry: retryDetail,
  } = useResourceDetail(selectedResource?.id ?? null, effectiveRefreshEpoch)
  const instancesById = useMemo(
    () => new Map(instances.map((instance) => [instance.id, instance])),
    [instances],
  )
  const items = resources?.items || emptyResourceItems
  const summary = useMemo(
    () => resources?.summary || legacyResourceSummary(items, resources?.total),
    [items, resources?.summary, resources?.total],
  )
  const pageTotal = resources?.pagination?.total ?? resources?.total ?? summary.total
  const pageOffset = resources?.pagination?.offset ?? offset
  const pageLimit = resources?.pagination?.limit ?? limit
  const hasMore = resources?.pagination?.hasMore ?? pageOffset + items.length < pageTotal
  const pageNumber = pageTotal === 0 ? 1 : Math.floor(pageOffset / pageLimit) + 1
  const pageCount = Math.max(1, Math.ceil(pageTotal / pageLimit))
  const rangeStart = pageTotal === 0 ? 0 : pageOffset + 1
  const rangeEnd = pageTotal === 0 ? 0 : Math.min(pageOffset + items.length, pageTotal)
  const hasFilters = Boolean(search || instanceId || kind || health)
  const selectedResourceRefresh = pendingResourceRefresh?.resourceId === selectedResource?.id
    ? pendingResourceRefresh
    : null

  useEffect(() => {
    if (!selectedResource) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (pendingAction) {
        if (!executingActionId) setPendingAction(null)
        return
      }
      if (pendingForm) return
      setSelectedResource(null)
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [executingActionId, pendingAction, pendingForm, selectedResource])

  useEffect(() => {
    if (!notice) return
    const timeout = window.setTimeout(() => setNotice(null), 5_000)
    return () => window.clearTimeout(timeout)
  }, [notice])

  useEffect(() => {
    if (!pendingResourceRefresh || pendingResourceRefresh.timedOut) return

    const scheduledAt = Date.parse(pendingResourceRefresh.scheduledAt)
    const observedAt = selectedResource?.id === pendingResourceRefresh.resourceId
      ? Date.parse(selectedDetail?.collectionStream?.lastSuccessAt ?? '')
      : Number.NaN
    if (Number.isFinite(scheduledAt) && Number.isFinite(observedAt) && observedAt >= scheduledAt) {
      const completedRefresh = pendingResourceRefresh
      setPendingResourceRefresh((current) => (
        current?.resourceId === completedRefresh.resourceId ? null : current
      ))
      setNotice({
        tone: 'success',
        message: `${completedRefresh.actionLabel}执行成功，资源状态已同步`,
      })
      return
    }

    const remaining = pendingResourceRefresh.expiresAt - Date.now()
    if (remaining <= 0) {
      const timedOutRefresh = pendingResourceRefresh
      setPendingResourceRefresh((current) => (
        current?.resourceId === timedOutRefresh.resourceId
          ? { ...current, timedOut: true }
          : current
      ))
      setNotice({
        tone: 'error',
        message: `${timedOutRefresh.actionLabel}已执行，但资源状态同步超时，请重新读取`,
      })
      return
    }

    const timeout = window.setTimeout(
      () => setActionRefreshEpoch((value) => value + 1),
      Math.min(managementRefreshPollIntervalMs, remaining),
    )
    return () => window.clearTimeout(timeout)
  }, [
    actionRefreshEpoch,
    pendingResourceRefresh,
    selectedDetail?.collectionStream?.lastSuccessAt,
    selectedResource?.id,
  ])

  const selectHealth = (value: ResourceHealthFilter | '') => {
    setHealth(value)
    setOffset(0)
  }

  const resetFilters = () => {
    setSearch('')
    setInstanceId('')
    setKind('')
    setHealth('')
    setOffset(0)
  }

  const closeResourceDetail = () => {
    if (executingActionId || pendingForm) return
    setPendingAction(null)
    setPendingForm(null)
    setSelectedResource(null)
  }

  const refreshSelectedResource = () => {
    if (selectedResourceRefresh?.timedOut) {
      setPendingResourceRefresh({
        ...selectedResourceRefresh,
        expiresAt: Date.now() + managementRefreshTimeoutMs,
        timedOut: false,
      })
    }
    setActionRefreshEpoch((value) => value + 1)
  }

  const confirmResourceAction = async () => {
    if (!selectedResource || !pendingAction || executingActionId || selectedResourceRefresh) return
    const action = pendingAction
    setExecutingActionId(action.id)
    setNotice(null)
    try {
      const execution = await executeResourceAction(selectedResource.id, action.id)
      setPendingAction(null)
      setActionRefreshEpoch((value) => value + 1)
      const failed = execution.operation.status === 'failed'
      const refreshMessage = execution.refreshScheduled ? '，资源刷新已排队' : ''
      if (!failed && execution.refreshScheduled && execution.scheduledAt) {
        setPendingResourceRefresh({
          resourceId: selectedResource.id,
          actionLabel: action.label,
          scheduledAt: execution.scheduledAt,
          expiresAt: Date.now() + managementRefreshTimeoutMs,
          timedOut: false,
        })
      }
      setNotice({
        tone: failed ? 'error' : 'success',
        message: failed
          ? `${action.label}执行失败${execution.operation.errorCode ? `：${execution.operation.errorCode}` : ''}`
          : `${action.label}执行成功${refreshMessage}`,
      })
    } catch (requestError: unknown) {
      setActionRefreshEpoch((value) => value + 1)
      setNotice({
        tone: 'error',
        message: requestError instanceof Error ? requestError.message : `${action.label}执行失败`,
      })
    } finally {
      setExecutingActionId(null)
    }
  }

  const handleResourceFormExecuted = (execution: ResourceMutationExecution) => {
    if (!selectedResource || !pendingForm) return
    const formLabel = pendingForm.label
    if (execution.refreshScheduled && execution.scheduledAt) {
      setPendingResourceRefresh({
        resourceId: selectedResource.id,
        actionLabel: formLabel,
        scheduledAt: execution.scheduledAt,
        expiresAt: Date.now() + managementRefreshTimeoutMs,
        timedOut: false,
      })
    }
    setNotice({
      tone: 'success',
      message: execution.oneTimeSecret
        ? `${formLabel}执行成功，一次性密钥已显示`
        : `${formLabel}执行成功${execution.refreshScheduled ? '，资源刷新已排队' : ''}`,
    })
  }

  return (
    <div className="page-stack">
      <section className="data-toolbar resource-toolbar" aria-label="资源筛选">
        <div className="filter-group resource-filter-group">
          <div className="filter-field resource-search-field">
            <label htmlFor="resource-search">搜索</label>
            <div className="search-input-wrap">
              <Search size={15} aria-hidden="true" />
              <input
                id="resource-search"
                type="search"
                placeholder="搜索名称或资源 ID"
                value={search}
                onChange={(event) => {
                  setSearch(event.target.value)
                  setOffset(0)
                }}
              />
              {search ? (
                <button
                  className="search-clear-button"
                  type="button"
                  title="清除搜索"
                  aria-label="清除搜索"
                  onClick={() => {
                    setSearch('')
                    setOffset(0)
                  }}
                >
                  <X size={14} />
                </button>
              ) : null}
            </div>
          </div>
          <label className="filter-field">
            <span>实例</span>
            <select value={instanceId} onChange={(event) => {
              setInstanceId(event.target.value)
              setOffset(0)
            }}>
              <option value="">全部实例</option>
              {instances.map((instance) => (
                <option value={instance.id} key={instance.id}>{instance.name}</option>
              ))}
            </select>
          </label>
          <label className="filter-field">
            <span>类型</span>
            <select value={kind} onChange={(event) => {
              setKind(event.target.value)
              setOffset(0)
            }}>
              <option value="">全部类型</option>
              <option value="account">Sub2API 账号</option>
              <option value="channel">NewAPI 渠道</option>
              <option value="auth_file">CLIProxyAPI 凭证</option>
            </select>
          </label>
          <label className="filter-field">
            <span>健康</span>
            <select value={health} onChange={(event) => selectHealth(event.target.value as ResourceHealthFilter | '')}>
              <option value="">全部健康状态</option>
              <option value="available">可用</option>
              <option value="unavailable">不可用</option>
              <option value="unknown">未知</option>
              <option value="attention">需关注</option>
              <option value="stale">陈旧快照</option>
              <option value="retired">已退役</option>
            </select>
          </label>
          <div className="filter-field resource-sort-field">
            <label htmlFor="resource-sort">排序</label>
            <div className="sort-control">
              <select id="resource-sort" value={sort} onChange={(event) => {
                setSort(event.target.value as ResourceSort)
                setOffset(0)
              }}>
                <option value="lastSeenAt">最近采集</option>
                <option value="firstSeenAt">首次采集</option>
                <option value="displayName">资源名称</option>
                <option value="status">状态</option>
              </select>
              <button
                className="icon-button sort-direction-button"
                type="button"
                title={direction === 'desc' ? '当前降序，切换为升序' : '当前升序，切换为降序'}
                aria-label={direction === 'desc' ? '切换为升序' : '切换为降序'}
                onClick={() => {
                  setDirection((value) => value === 'desc' ? 'asc' : 'desc')
                  setOffset(0)
                }}
              >
                {direction === 'desc' ? <ArrowDown size={16} /> : <ArrowUp size={16} />}
              </button>
            </div>
          </div>
        </div>
        <div className="resource-toolbar-meta">
          <span className="toolbar-state">
            <Database size={15} />
            {loading ? '读取资源快照' : `显示 ${rangeStart}-${rangeEnd} / ${pageTotal}`}
          </span>
          <button
            className="icon-button"
            type="button"
            title="清除全部筛选"
            aria-label="清除全部筛选"
            disabled={!hasFilters}
            onClick={resetFilters}
          >
            <FilterX size={16} />
          </button>
        </div>
      </section>

      {error ? <div className="inline-warning">资源刷新失败：{error}</div> : null}

      <section className="resource-summary-band" aria-label="资源健康摘要">
        {summaryFilters.map(({ health: summaryHealth, key, label, Icon }) => {
          const active = health === summaryHealth
          const actionLabel = summaryHealth ? `筛选${label}资源` : '显示全部资源'
          return (
            <button
              type="button"
              className={`resource-summary-filter ${active ? 'active' : ''}`}
              aria-pressed={active}
              aria-label={actionLabel}
              title={actionLabel}
              onClick={() => selectHealth(summaryHealth)}
              key={key}
            >
              <span className={`summary-icon summary-${key}`}><Icon size={18} /></span>
              <span><strong>{summary[key]}</strong>{label}</span>
            </button>
          )
        })}
      </section>

      <section className="panel resource-panel" aria-busy={loading}>
        <div className="section-heading">
          <div>
            <h2>外部资源</h2>
            <p>统一查看运行状态、采集记录并执行经确认的管理操作</p>
          </div>
          <span className="section-count">{pageTotal}</span>
        </div>

        {!resources && loading ? (
          <div className="resource-loading" aria-label="正在加载资源" />
        ) : items.length === 0 ? (
          <div className="empty-state">
            <strong>当前筛选下没有资源</strong>
            <span>{hasFilters ? '调整筛选条件后重试' : '在实例页执行同步后，资源快照会显示在这里'}</span>
          </div>
        ) : (
          <>
            <div className="resource-table-wrap">
              <table className="resource-table">
                <thead>
                  <tr>
                    <th>资源</th>
                    <th>来源实例</th>
                    <th>平台 / 类型</th>
                    <th>状态</th>
                    <th>可用性</th>
                    <th>活动 / 延迟</th>
                    <th>采集时间</th>
                    <th className="resource-action-heading">详情</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((resource) => (
                    <ResourceRow
                      resource={resource}
                      instance={instancesById.get(resource.instanceId)}
                      onOpen={() => setSelectedResource(resource)}
                      key={resource.id}
                    />
                  ))}
                </tbody>
              </table>
            </div>
            <div className="resource-mobile-list">
              {items.map((resource) => (
                <ResourceMobileRow
                  resource={resource}
                  instance={instancesById.get(resource.instanceId)}
                  onOpen={() => setSelectedResource(resource)}
                  key={resource.id}
                />
              ))}
            </div>
          </>
        )}

        <footer className="resource-pagination" aria-label="资源分页">
          <span className="pagination-range">第 {rangeStart}-{rangeEnd} 项，共 {pageTotal} 项</span>
          <label className="pagination-size">
            <span>每页</span>
            <select aria-label="每页数量" value={limit} onChange={(event) => {
              setLimit(Number(event.target.value))
              setOffset(0)
            }}>
              {pageSizes.map((size) => <option value={size} key={size}>{size}</option>)}
            </select>
          </label>
          <div className="pagination-controls">
            <button
              className="icon-button"
              type="button"
              title="上一页"
              aria-label="上一页"
              disabled={pageOffset === 0 || loading}
              onClick={() => setOffset(Math.max(0, pageOffset - pageLimit))}
            >
              <ChevronLeft size={17} />
            </button>
            <span>{pageNumber} / {pageCount}</span>
            <button
              className="icon-button"
              type="button"
              title="下一页"
              aria-label="下一页"
              disabled={!hasMore || loading}
              onClick={() => setOffset(pageOffset + pageLimit)}
            >
              <ChevronRight size={17} />
            </button>
          </div>
        </footer>
      </section>

      {selectedResource ? (
        <ResourceDetailDrawer
          fallbackResource={selectedResource}
          fallbackInstance={instancesById.get(selectedResource.instanceId)}
          detail={selectedDetail}
          loading={detailLoading && !selectedDetail}
          refreshing={detailLoading}
          error={detailError}
          executingActionId={executingActionId}
          refreshState={selectedResourceRefresh}
          obscured={Boolean(pendingAction || pendingForm)}
			canManage={canManage}
          onRetry={retryDetail}
          onRefresh={refreshSelectedResource}
          onRequestAction={(action, trigger) => {
            setNotice(null)
            actionTriggerRef.current = trigger
            setPendingAction(action)
          }}
          onRequestForm={(form, trigger) => {
            setNotice(null)
            formTriggerRef.current = trigger
            setPendingForm(form)
          }}
          onClose={closeResourceDetail}
        />
      ) : null}

      {selectedResource && pendingAction ? (
        <ResourceActionConfirmation
          action={pendingAction}
          resourceName={selectedResource.displayName}
          executing={executingActionId === pendingAction.id}
          returnFocusTo={actionTriggerRef.current}
          onCancel={() => {
            if (!executingActionId) setPendingAction(null)
          }}
          onConfirm={() => void confirmResourceAction()}
        />
      ) : null}

      {selectedResource && pendingForm ? (
        <ResourceFormDialog
          resourceId={selectedResource.id}
          resourceName={selectedResource.displayName}
          definition={pendingForm}
          returnFocusTo={formTriggerRef.current}
          onClose={() => setPendingForm(null)}
          onExecuted={handleResourceFormExecuted}
          onApprovalCreated={(approval) => {
            setNotice({ tone: 'success', message: `${approval.formLabel}已提交审批` })
          }}
          onExecutionSettled={() => setActionRefreshEpoch((value) => value + 1)}
        />
      ) : null}

      {notice ? (
        <div
          className={`toast management-toast management-toast-${notice.tone}`}
          role={notice.tone === 'error' ? 'alert' : 'status'}
        >
          {notice.message}
        </div>
      ) : null}
    </div>
  )
}

function ResourceRow({
  resource,
  instance,
  onOpen,
}: {
  resource: ExternalResource
  instance?: Instance
  onOpen: () => void
}) {
  const provider = instance ? providerMeta[instance.kind] : null
  const assessment = resourceAssessment(resource)
  return (
    <tr className={assessment.stale ? 'resource-row-stale' : undefined}>
      <td>
        <div className="resource-name-cell">
          <strong>{resource.displayName}</strong>
          <small>ID {resourceIdentifierLabel(resource)}</small>
        </div>
      </td>
      <td>
        <span className="resource-source">
          <i style={{ background: provider?.color || '#8b969d' }} />
          {instance?.name || '未知实例'}
        </span>
      </td>
      <td>{resourceTypeLabel(resource)}</td>
      <td><ResourceStatus value={resource.status} /></td>
      <td>
        <span
          className={`boolean-state availability-${assessment.availability}`}
          title={assessment.reasons.map(reasonLabel).join('；') || undefined}
        >
          {resourceAvailabilityLabel(resource, assessment)}
        </span>
      </td>
      <td>{resourceActivityLabel(resource)}</td>
      <td><ResourceFreshness resource={resource} /></td>
      <td className="resource-row-action">
        <button
          className="icon-button"
          type="button"
          title={`查看 ${resource.displayName} 详情`}
          aria-label={`查看 ${resource.displayName} 详情`}
          onClick={onOpen}
        >
          <Eye size={16} />
        </button>
      </td>
    </tr>
  )
}

function ResourceMobileRow({
  resource,
  instance,
  onOpen,
}: {
  resource: ExternalResource
  instance?: Instance
  onOpen: () => void
}) {
  const provider = instance ? providerMeta[instance.kind] : null
  return (
    <article className="resource-mobile-row">
      <button type="button" className="resource-mobile-open" onClick={onOpen} aria-label={`查看 ${resource.displayName} 详情`}>
        <span className="provider-symbol" style={{ '--provider-color': provider?.color || '#8b969d' } as CSSProperties}>
          {provider?.shortLabel || 'API'}
        </span>
        <span className="resource-mobile-copy">
          <strong>{resource.displayName}</strong>
          <span>{instance?.name || '未知实例'} · {resourceTypeLabel(resource)}</span>
          <small>{resourceMobileActivityLabel(resource)}</small>
        </span>
        <span className="resource-mobile-state">
          <ResourceStatus value={resource.status} />
          <ChevronRight size={15} aria-hidden="true" />
        </span>
      </button>
    </article>
  )
}

function ResourceDetailDrawer({
  fallbackResource,
  fallbackInstance,
  detail,
  loading,
  refreshing,
  error,
  executingActionId,
  refreshState,
  obscured,
	canManage,
  onRetry,
  onRefresh,
  onRequestAction,
  onRequestForm,
  onClose,
}: {
  fallbackResource: ExternalResource
  fallbackInstance?: Instance
  detail: ResourceDetail | null
  loading: boolean
  refreshing: boolean
  error: string | null
  executingActionId: string | null
  refreshState: PendingResourceRefresh | null
  obscured: boolean
	canManage: boolean
  onRetry: () => void
  onRefresh: () => void
  onRequestAction: (action: ResourceAction, trigger: HTMLButtonElement) => void
  onRequestForm: (form: ResourceFormDefinition, trigger: HTMLButtonElement) => void
  onClose: () => void
}) {
  const resource = detail?.resource || fallbackResource
  const instance = detail?.instance || fallbackInstance
  const provider = instance ? providerMeta[instance.kind] : null
  const assessment = resourceAssessment(resource)
  const attributes = safeAttributeRows(resource)
  const reasons = assessment.reasons.map(reasonLabel)
  const stream = detail?.collectionStream
  const actions = detail?.actions ?? []
  const forms = detail?.forms ?? []
  const operations = detail?.operations ?? []

  return (
    <div className="resource-detail-backdrop" onMouseDown={(event) => {
      if (event.target === event.currentTarget) onClose()
    }}>
      <aside
        className="resource-detail-drawer"
        role="dialog"
        aria-modal={obscured ? undefined : true}
        aria-hidden={obscured || undefined}
        aria-labelledby="resource-detail-title"
        aria-busy={loading || refreshing}
        inert={obscured}
      >
        <header className="resource-detail-header">
          <div>
            <span className="resource-detail-eyebrow">{resourceKindLabel(resource.kind)}</span>
            <h2 id="resource-detail-title">{resource.displayName}</h2>
          </div>
          <button className="icon-button" type="button" title="关闭详情" aria-label="关闭详情" onClick={onClose} autoFocus>
            <X size={18} />
          </button>
        </header>

        {loading ? (
          <ResourceDetailLoading />
        ) : error ? (
          <div className="resource-detail-request-state resource-detail-error" role="alert">
            <ShieldAlert size={22} aria-hidden="true" />
            <strong>资源详情读取失败</strong>
            <span>{error}</span>
            <button className="secondary-button" type="button" onClick={onRetry}>
              <RefreshCw size={15} />
              重试
            </button>
          </div>
        ) : detail ? (
        <div className="resource-detail-body">
          <section className="resource-detail-identity">
            <span className="provider-symbol" style={{ '--provider-color': provider?.color || '#8b969d' } as CSSProperties}>
              {provider?.shortLabel || 'API'}
            </span>
            <div>
              <strong>{instance?.name || '未知实例'}</strong>
              <span>{resourceTypeLabel(resource)}</span>
            </div>
            <ResourceStatus value={resource.status} />
          </section>

          <section className="resource-detail-section" aria-labelledby="resource-instance-title">
            <div className="resource-detail-section-heading">
              <Server size={16} />
              <h3 id="resource-instance-title">来源实例</h3>
            </div>
            <dl className="resource-detail-grid">
              <div><dt>实例名称</dt><dd>{instance?.name || '--'}</dd></div>
              <div><dt>平台</dt><dd>{provider?.label || instance?.kind || '--'}</dd></div>
              <div><dt>运行状态</dt><dd>{instance ? healthStatusLabel(instance.status) : '--'}</dd></div>
              <div><dt>实例开关</dt><dd>{instance?.enabled ? '已启用' : '已停用'}</dd></div>
              <div><dt>版本</dt><dd>{instance?.version || '--'}</dd></div>
              <div><dt>探测延迟</dt><dd>{instance?.latencyMs !== undefined ? `${instance.latencyMs.toLocaleString('zh-CN')} ms` : '--'}</dd></div>
              <div><dt>采集周期</dt><dd>{instance ? formatDuration(instance.collectionIntervalSeconds * 1000) : '--'}</dd></div>
              <div><dt>最近在线</dt><dd>{instance?.lastSeenAt ? `${formatDateTime(instance.lastSeenAt)} · ${formatRelative(instance.lastSeenAt)}` : '--'}</dd></div>
            </dl>
          </section>

          <section className="resource-detail-section" aria-labelledby="resource-health-title">
            <div className="resource-detail-section-heading">
              <ShieldAlert size={16} />
              <h3 id="resource-health-title">健康判断</h3>
            </div>
            <div className="resource-health-line">
              <span className={`boolean-state availability-${assessment.availability}`}>
                {availabilityLabel(assessment.availability)}
              </span>
              {assessment.needsAttention ? <span className="resource-attention-label">需关注</span> : null}
              {assessment.stale ? <span className="resource-stale-label">快照陈旧</span> : null}
            </div>
            {reasons.length > 0 ? (
              <ul className="resource-reason-list">
                {reasons.map((reason) => <li key={reason}>{reason}</li>)}
              </ul>
            ) : (
              <p className="resource-detail-muted">当前没有需要说明的健康原因</p>
            )}
          </section>

		{canManage ? <section className="resource-detail-section" aria-labelledby="resource-actions-title">
            <div className="resource-detail-section-heading">
              <Wrench size={16} />
              <h3 id="resource-actions-title">管理操作</h3>
              <button
                className="icon-button resource-detail-refresh-button"
                type="button"
                title="重新读取资源状态"
                aria-label="重新读取资源状态"
                disabled={refreshing || Boolean(executingActionId)}
                onClick={onRefresh}
              >
                <RefreshCw className={refreshing ? 'spin' : undefined} size={14} />
              </button>
            </div>
            {refreshState ? (
              <div
                className={`resource-management-sync${refreshState.timedOut ? ' resource-management-sync-timeout' : ''}`}
                role="status"
              >
                {refreshState.timedOut
                  ? <ShieldAlert size={16} aria-hidden="true" />
                  : <LoaderCircle className="spin" size={16} aria-hidden="true" />}
                <span>
                  <strong>{refreshState.timedOut ? '状态尚未同步' : '资源状态同步中'}</strong>
                  <small>{refreshState.timedOut ? '重新读取后再执行管理操作' : '等待新的资源快照落库'}</small>
                </span>
              </div>
            ) : null}
            {actions.length > 0 ? (
              <div className="resource-management-actions" aria-busy={Boolean(executingActionId || refreshState)}>
                {actions.map((action) => (
                  <button
                    className={`resource-management-action resource-management-action-${action.tone}`}
                    type="button"
                    disabled={Boolean(executingActionId || refreshState)}
                    onClick={(event) => onRequestAction(action, event.currentTarget)}
                    key={action.id}
                  >
                    {executingActionId === action.id
                      ? <LoaderCircle className="spin" size={16} aria-hidden="true" />
                      : resourceActionIcon(action.id)}
                    <span>{action.label}</span>
                  </button>
                ))}
              </div>
            ) : (
              <p className="resource-detail-muted">当前资源没有可执行的管理操作</p>
            )}
		</section> : null}

		{canManage && forms.length > 0 ? (
            <section className="resource-detail-section" aria-labelledby="resource-forms-title">
              <div className="resource-detail-section-heading">
                <Settings2 size={16} />
                <h3 id="resource-forms-title">固定表单</h3>
              </div>
              <div className="resource-fixed-form-list">
                {forms.map((form) => (
                  <button
                    className={`resource-fixed-form-entry resource-fixed-form-entry-${form.tone}`}
                    type="button"
                    disabled={refreshing || Boolean(executingActionId || refreshState)}
                    onClick={(event) => onRequestForm(form, event.currentTarget)}
                    key={form.id}
                  >
                    <Settings2 size={16} aria-hidden="true" />
                    <span><strong>{form.label}</strong><small>{form.description || '管理固定平台参数'}</small></span>
                    <ChevronRight size={15} aria-hidden="true" />
                  </button>
                ))}
              </div>
            </section>
          ) : null}

          <section className="resource-detail-section" aria-labelledby="resource-operations-title">
            <div className="resource-detail-section-heading">
              <History size={16} />
              <h3 id="resource-operations-title">最近管理记录</h3>
            </div>
            {operations.length > 0 ? (
              <ol className="resource-operation-list">
                {operations.slice(0, 10).map((operation) => (
                  <ManagementOperationItem operation={operation} key={operation.id} />
                ))}
              </ol>
            ) : (
              <p className="resource-detail-muted">尚无管理操作记录</p>
            )}
          </section>

          <section className="resource-detail-section" aria-labelledby="resource-observation-title">
            <div className="resource-detail-section-heading">
              <Clock3 size={16} />
              <h3 id="resource-observation-title">采集记录</h3>
            </div>
            <dl className="resource-detail-grid">
              <div><dt>资源标识</dt><dd className="resource-identifier-full">{resource.externalId}</dd></div>
              <div><dt>首次采集</dt><dd>{formatDateTime(resource.firstSeenAt)}</dd></div>
              <div><dt>最近采集</dt><dd>{formatDateTime(resource.lastSeenAt)} · {formatRelative(resource.lastSeenAt)}</dd></div>
              <div><dt>资源状态</dt><dd>{resource.deletedAt ? '已退役' : '在库'}</dd></div>
            </dl>
          </section>

          <section className="resource-detail-section" aria-labelledby="resource-stream-title">
            <div className="resource-detail-section-heading">
              <Timer size={16} />
              <h3 id="resource-stream-title">资源采集流</h3>
            </div>
            {stream ? (
              <>
                <div className="resource-stream-summary">
                  <span className={`collection-stream-state stream-state-${streamTone(stream.state)}`}>
                    {streamStateLabel(stream.state)}
                  </span>
                  <span>{stream.enabled ? '自动采集已启用' : '自动采集已停用'}</span>
                </div>
                <dl className="resource-detail-grid">
                  <div><dt>最近成功</dt><dd>{stream.lastSuccessAt ? `${formatDateTime(stream.lastSuccessAt)} · ${formatRelative(stream.lastSuccessAt)}` : '--'}</dd></div>
                  <div><dt>下次计划</dt><dd>{stream.nextRunAt ? `${formatDateTime(stream.nextRunAt)} · ${formatScheduleRelative(stream.nextRunAt)}` : '--'}</dd></div>
                  <div><dt>连续失败</dt><dd>{stream.failureCount.toLocaleString('zh-CN')} 次</dd></div>
                  <div><dt>最近错误码</dt><dd>{stream.lastErrorCode || '--'}</dd></div>
                </dl>
                {stream.latestRun ? (
                  <div className="resource-latest-run">
                    <div className="resource-latest-run-heading">
                      <strong>最近一次运行</strong>
                      <span className={`run-status run-status-${runTone(stream.latestRun.status)}`}>
                        {runStatusLabel(stream.latestRun.status)}
                      </span>
                    </div>
                    <dl className="resource-detail-grid">
                      <div><dt>开始时间</dt><dd>{formatDateTime(stream.latestRun.startedAt)}</dd></div>
                      <div><dt>完成时间</dt><dd>{stream.latestRun.finishedAt ? formatDateTime(stream.latestRun.finishedAt) : '运行中'}</dd></div>
                      <div><dt>运行耗时</dt><dd>{stream.latestRun.durationMs !== undefined ? formatDuration(stream.latestRun.durationMs) : '--'}</dd></div>
                      <div><dt>写入行数</dt><dd>{stream.latestRun.rowsWritten.toLocaleString('zh-CN')}</dd></div>
                      {stream.latestRun.errorCode ? <div><dt>任务错误码</dt><dd>{stream.latestRun.errorCode}</dd></div> : null}
                    </dl>
                  </div>
                ) : (
                  <p className="resource-detail-muted">尚无可显示的采集运行记录</p>
                )}
              </>
            ) : (
              <p className="resource-detail-muted">该资源尚未建立可观测的资源采集流</p>
            )}
          </section>

          {attributes.length > 0 ? (
            <section className="resource-detail-section" aria-labelledby="resource-attributes-title">
              <div className="resource-detail-section-heading">
                <Database size={16} />
                <h3 id="resource-attributes-title">安全属性</h3>
              </div>
              <dl className="resource-detail-grid">
                {attributes.map((attribute) => (
                  <div key={attribute.key}><dt>{attribute.label}</dt><dd>{attribute.value}</dd></div>
                ))}
              </dl>
            </section>
          ) : null}
        </div>
        ) : (
          <div className="resource-detail-request-state">
            <Database size={22} aria-hidden="true" />
            <strong>暂无资源详情</strong>
          </div>
        )}
      </aside>
    </div>
  )
}

function ResourceActionConfirmation({
  action,
  resourceName,
  executing,
  returnFocusTo,
  onCancel,
  onConfirm,
}: {
  action: ResourceAction
  resourceName: string
  executing: boolean
  returnFocusTo: HTMLButtonElement | null
  onCancel: () => void
  onConfirm: () => void
}) {
  const dialogRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return

    const focusableSelector = [
      'button:not([disabled])',
      '[href]',
      'input:not([disabled])',
      'select:not([disabled])',
      'textarea:not([disabled])',
      '[tabindex]:not([tabindex="-1"])',
    ].join(',')
    const focusableElements = () => Array.from(
      dialog.querySelectorAll<HTMLElement>(focusableSelector),
    ).filter((element) => element.getClientRects().length > 0)
    const initialFocus = dialog.querySelector<HTMLElement>('[data-initial-focus]')
    ;(initialFocus ?? dialog).focus()

    const trapFocus = (event: KeyboardEvent) => {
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
      if (event.shiftKey && (active === first || !dialog.contains(active))) {
        event.preventDefault()
        last.focus()
      } else if (!event.shiftKey && active === last) {
        event.preventDefault()
        first.focus()
      }
    }

    dialog.addEventListener('keydown', trapFocus)
    return () => {
      dialog.removeEventListener('keydown', trapFocus)
      if (returnFocusTo?.isConnected) returnFocusTo.focus()
    }
  }, [returnFocusTo])

  useEffect(() => {
    if (executing) dialogRef.current?.focus()
  }, [executing])

  return (
    <div className="resource-action-confirm-backdrop" onMouseDown={(event) => {
      if (event.target === event.currentTarget && !executing) onCancel()
    }}>
      <section
        ref={dialogRef}
        className={`resource-action-confirm resource-action-confirm-${action.tone}`}
        role="alertdialog"
        aria-modal="true"
        aria-labelledby="resource-action-confirm-title"
        aria-describedby="resource-action-confirm-description"
        aria-busy={executing}
        tabIndex={-1}
      >
        <header>
          <span className="resource-action-confirm-icon">{resourceActionIcon(action.id, 18)}</span>
          <div>
            <span>{resourceName}</span>
            <h2 id="resource-action-confirm-title">确认{action.label}</h2>
          </div>
        </header>
        <p id="resource-action-confirm-description">{action.confirmation}</p>
        <footer>
          <button className="secondary-button" type="button" disabled={executing} onClick={onCancel} data-initial-focus>
            取消
          </button>
          <button
            className={`primary-button resource-action-confirm-button resource-action-confirm-button-${action.tone}`}
            type="button"
            disabled={executing}
            onClick={onConfirm}
          >
            {executing ? <LoaderCircle className="spin" size={15} aria-hidden="true" /> : resourceActionIcon(action.id, 15)}
            {executing ? '正在执行' : '确认执行'}
          </button>
        </footer>
      </section>
    </div>
  )
}

function ManagementOperationItem({ operation }: { operation: ManagementOperation }) {
  const resultRows: Array<{ label: string; value: string }> = []
  if (typeof operation.result?.changed === 'boolean') {
    resultRows.push({ label: '资源已变更', value: operation.result.changed ? '是' : '否' })
  }
  if (typeof operation.result?.latencyMs === 'number') {
    resultRows.push({ label: '实测延迟', value: `${operation.result.latencyMs.toLocaleString('zh-CN')} ms` })
  }
  if (typeof operation.result?.balance === 'number') {
    resultRows.push({
      label: '上游余额',
      value: formatManagementBalance(operation.result.balance, operation.result.balanceUnit),
    })
  } else if (typeof operation.result?.balanceUsd === 'number') {
    resultRows.push({ label: '上游余额', value: formatManagementBalance(operation.result.balanceUsd, 'USD') })
  }

  return (
    <li className="resource-operation-item">
      <span className={`resource-operation-marker resource-operation-marker-${operation.status}`} aria-hidden="true" />
      <div className="resource-operation-content">
        <div className="resource-operation-heading">
          <strong>{operation.actionLabel || operation.action}</strong>
          <span className={`run-status run-status-${managementOperationTone(operation.status)}`}>
            {managementOperationStatusLabel(operation.status)}
          </span>
        </div>
        <div className="resource-operation-meta">
          <span>{formatDateTime(operation.startedAt)}</span>
          <span>{operation.actor || 'system'}</span>
          {operation.durationMs !== undefined ? <span>{formatDuration(operation.durationMs)}</span> : null}
        </div>
        {(operation.httpStatus !== undefined || operation.errorCode) ? (
          <div className="resource-operation-error">
            {operation.httpStatus !== undefined ? <span>HTTP {operation.httpStatus}</span> : null}
            {operation.errorCode ? <span>{operation.errorCode}</span> : null}
          </div>
        ) : null}
        {resultRows.length > 0 ? (
          <dl className="resource-operation-result">
            {resultRows.map((row) => <div key={row.label}><dt>{row.label}</dt><dd>{row.value}</dd></div>)}
          </dl>
        ) : null}
      </div>
    </li>
  )
}

function resourceActionIcon(actionId: string, size = 16) {
  const normalized = actionId.toLowerCase()
  if (normalized.includes('test') || normalized.includes('probe')) return <Activity size={size} aria-hidden="true" />
  if (normalized.includes('refresh') || normalized.includes('recover') || normalized.includes('reset')) {
    return <RefreshCw size={size} aria-hidden="true" />
  }
  if (normalized.includes('disable') || normalized.includes('delete') || normalized.includes('revoke')) {
    return <CircleOff size={size} aria-hidden="true" />
  }
  if (normalized.includes('enable') || normalized.includes('restore')) return <CircleGauge size={size} aria-hidden="true" />
  return <Play size={size} aria-hidden="true" />
}

function managementOperationTone(status: ManagementOperation['status']) {
  if (status === 'succeeded') return 'healthy'
  if (status === 'failed') return 'danger'
  return 'warning'
}

function managementOperationStatusLabel(status: ManagementOperation['status']) {
  if (status === 'succeeded') return '成功'
  if (status === 'failed') return '失败'
  return '执行中'
}

function formatManagementBalance(value: number, unit?: string) {
  const normalizedUnit = unit?.trim().toUpperCase()
  if (normalizedUnit === 'USD') {
    return new Intl.NumberFormat('zh-CN', { style: 'currency', currency: 'USD' }).format(value)
  }
  if (normalizedUnit === 'CNY') {
    return new Intl.NumberFormat('zh-CN', { style: 'currency', currency: 'CNY' }).format(value)
  }
  const formatted = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 4 }).format(value)
  if (normalizedUnit === 'POINTS') return `${formatted} 积分`
  if (!normalizedUnit || normalizedUnit === 'NATIVE') return `${formatted}（上游原生单位）`
  return `${formatted} ${normalizedUnit}`
}

function ResourceDetailLoading() {
  return (
    <div className="resource-detail-loading" aria-label="正在加载资源详情">
      <div className="resource-detail-skeleton resource-detail-skeleton-identity" />
      {[0, 1, 2, 3].map((item) => (
        <div className="resource-detail-skeleton-section" key={item}>
          <span className="resource-detail-skeleton resource-detail-skeleton-title" />
          <div className="resource-detail-skeleton-grid">
            <span className="resource-detail-skeleton" />
            <span className="resource-detail-skeleton" />
            <span className="resource-detail-skeleton" />
            <span className="resource-detail-skeleton" />
          </div>
        </div>
      ))}
    </div>
  )
}

function ResourceStatus({ value = '' }: { value?: string }) {
  const normalized = value.trim().toLowerCase()
  const tone = healthyResourceStatuses.has(normalized)
    ? 'healthy'
    : warningResourceStatuses.has(normalized)
      ? 'warning'
      : neutralResourceStatuses.has(normalized)
        ? 'neutral'
        : 'danger'
  return <span className={`resource-status resource-status-${tone}`}>{value || 'unknown'}</span>
}

function ResourceFreshness({ resource }: { resource: ExternalResource }) {
  const assessment = resourceAssessment(resource)
  return (
    <span className={assessment.stale ? 'resource-freshness stale' : 'resource-freshness'}>
      {assessment.stale ? <Clock3 size={13} aria-hidden="true" /> : null}
      {formatRelative(resource.lastSeenAt)}
    </span>
  )
}

function readText(resource: ExternalResource, key: string) {
  const value = resource.attributes[key]
  return typeof value === 'string' ? value : ''
}

function readBoolean(resource: ExternalResource, key: string) {
  return resource.attributes[key] === true
}

function readNumber(resource: ExternalResource, key: string) {
  const value = resource.attributes[key]
  return typeof value === 'number' && Number.isFinite(value) ? value : 0
}

function resourceAssessment(resource: ExternalResource): ResourceAssessment {
  if (resource.assessment) {
    if (Array.isArray(resource.assessment.reasons)) return resource.assessment
    return { ...resource.assessment, reasons: emptyAssessmentReasons }
  }
  const rawAvailability = resource.kind === 'channel'
    ? resource.attributes.enabled
    : resource.kind === 'auth_file'
      ? resource.attributes.available
      : resource.attributes.schedulable
  const status = (resource.status || '').trim().toLowerCase()
  const availability = typeof rawAvailability === 'boolean'
    ? rawAvailability ? 'available' : 'unavailable'
    : healthyResourceStatuses.has(status)
      ? 'available'
      : status === 'unknown' || !status
        ? 'unknown'
        : 'unavailable'
  const reasons: string[] = []
  if (resource.deletedAt) reasons.push('retired')
  if (status === 'auto_disabled') reasons.push('auto_disabled')
  if (status === 'unavailable') reasons.push('unavailable')
  if (resource.kind === 'auth_file' && readNumber(resource, 'recentFailed') > 0) reasons.push('recent_failures')
  if (readText(resource, 'rateLimitedAt')) reasons.push('rate_limited')
  if (readText(resource, 'overloadUntil')) reasons.push('overloaded')
  return {
    availability,
    needsAttention: warningResourceStatuses.has(status) || status === 'error' || reasons.some((reason) => reason !== 'retired'),
    stale: false,
    reasons,
  }
}

function legacyResourceSummary(items: ExternalResource[], total = items.length): ResourceSummary {
  const summary: ResourceSummary = {
    total,
    available: 0,
    unavailable: 0,
    unknown: 0,
    attention: 0,
    stale: 0,
    retired: 0,
  }
  for (const resource of items) {
    const assessment = resourceAssessment(resource)
    summary[assessment.availability] += 1
    if (assessment.needsAttention) summary.attention += 1
    if (assessment.stale) summary.stale += 1
    if (resource.deletedAt) summary.retired += 1
  }
  return summary
}

function resourceTypeLabel(resource: ExternalResource) {
  if (resource.kind === 'channel') {
    return readText(resource, 'channelTypeName') || `类型 ${readNumber(resource, 'channelType')}`
  }
  if (resource.kind === 'auth_file') {
    const provider = readText(resource, 'provider') || '--'
    const accountType = readText(resource, 'accountType') || (readBoolean(resource, 'runtimeOnly') ? 'runtime' : 'credential')
    return `${provider} / ${accountType}`
  }
  if (resource.kind === 'group') {
    return `${readText(resource, 'platform') || 'Sub2API'} / 调度分组`
  }
  if (resource.kind === 'client_key') return 'CLIProxyAPI / 客户端 Key'
  if (resource.kind === 'cli_config') return 'CLIProxyAPI / 固定配置'
  if (resource.kind === 'collector') {
    const mode = readText(resource, 'mode') || 'collector'
    const transport = readText(resource, 'transport')
    return transport ? `${mode} / ${transport}` : mode
  }
  const platform = readText(resource, 'platform') || '--'
  const accountType = readText(resource, 'accountType') || '--'
  return `${platform} / ${accountType}`
}

function resourceAvailabilityLabel(resource: ExternalResource, assessment: ResourceAssessment) {
  if (assessment.availability === 'unknown') return '待确认'
  if (assessment.availability === 'unavailable') {
    if (resource.deletedAt) return '已退役'
    if (readBoolean(resource, 'disabled') || resource.status === 'disabled' || resource.status === 'inactive') return '已停用'
    return '不可用'
  }
  if (resource.kind === 'channel') return `${readNumber(resource, 'modelCount')} 个模型`
  return resource.kind === 'account' ? '可调度' : '可用'
}

function resourceActivityLabel(resource: ExternalResource) {
  if (resource.kind === 'channel') {
    const responseTime = readNumber(resource, 'responseTimeMs')
    return responseTime > 0 ? `${responseTime} ms` : formatDateTime(readText(resource, 'lastTestAt'))
  }
  if (resource.kind === 'auth_file') {
    const success = readNumber(resource, 'recentSuccess')
    const failed = readNumber(resource, 'recentFailed')
    if (success > 0 || failed > 0) return `${success} 成功 / ${failed} 失败`
    const lastRefreshAt = readText(resource, 'lastRefreshAt')
    return lastRefreshAt ? formatDateTime(lastRefreshAt) : '--'
  }
  if (resource.kind === 'group') return formatDateTime(readText(resource, 'sourceUpdatedAt'))
  if (resource.kind === 'collector') {
    const calls = readNumber(resource, 'todayCalls')
    const failures = readNumber(resource, 'todayFailure')
    if (calls > 0 || failures > 0) return `${calls} 请求 / ${failures} 失败`
    return formatDateTime(readText(resource, 'lastInsertedAt'))
  }
  return formatDateTime(readText(resource, 'lastUsedAt'))
}

function resourceIdentifierLabel(resource: ExternalResource) {
  if (!['auth_file', 'client_key'].includes(resource.kind) || resource.externalId.length <= 16) return resource.externalId
  return `${resource.externalId.slice(0, 12)}...`
}

function resourceMobileActivityLabel(resource: ExternalResource) {
  const collectedAt = formatRelative(resource.lastSeenAt)
  const activity = resourceActivityLabel(resource)
  return activity === '--' ? collectedAt : `${activity} · ${collectedAt}`
}

function resourceKindLabel(kind: string) {
  if (kind === 'account') return 'Sub2API 账号'
  if (kind === 'group') return 'Sub2API 分组'
  if (kind === 'channel') return 'NewAPI 渠道'
  if (kind === 'auth_file') return 'CLIProxyAPI 凭证'
  if (kind === 'client_key') return 'CLIProxyAPI 客户端 Key'
  if (kind === 'cli_config') return 'CLIProxyAPI 固定配置'
  if (kind === 'collector') return 'CPAMP 采集器'
  return kind || '外部资源'
}

function availabilityLabel(value: ResourceAssessment['availability']) {
  if (value === 'available') return '可用'
  if (value === 'unavailable') return '不可用'
  return '未知'
}

function healthStatusLabel(value: Instance['status']) {
  const labels: Record<Instance['status'], string> = {
    healthy: '健康',
    degraded: '性能下降',
    down: '不可达',
    unknown: '未知',
  }
  return labels[value] || value
}

function streamStateLabel(value: string) {
  const labels: Record<string, string> = {
    disabled: '已停用',
    fresh: '采集正常',
    never: '尚未采集',
    retrying: '等待重试',
    running: '采集中',
    stale: '采集滞后',
  }
  return labels[value] || value.replaceAll('_', ' ')
}

function streamTone(value: string) {
  if (value === 'fresh') return 'healthy'
  if (value === 'running' || value === 'never') return 'neutral'
  if (value === 'retrying' || value === 'stale') return 'warning'
  return 'danger'
}

function runStatusLabel(value: string) {
  const labels: Record<string, string> = {
    failed: '失败',
    pending: '等待中',
    running: '运行中',
    succeeded: '成功',
    success: '成功',
  }
  return labels[value] || value.replaceAll('_', ' ')
}

function runTone(value: string) {
  if (value === 'succeeded' || value === 'success') return 'healthy'
  if (value === 'running' || value === 'pending') return 'neutral'
  return 'danger'
}

function formatDuration(milliseconds: number) {
  if (!Number.isFinite(milliseconds) || milliseconds < 0) return '--'
  if (milliseconds < 1000) return `${Math.round(milliseconds)} ms`
  const seconds = milliseconds / 1000
  if (seconds < 60) return `${seconds < 10 ? seconds.toFixed(1) : Math.round(seconds)} 秒`
  const minutes = seconds / 60
  if (minutes < 60) return `${minutes < 10 ? minutes.toFixed(1) : Math.round(minutes)} 分钟`
  const hours = minutes / 60
  return `${hours < 10 ? hours.toFixed(1) : Math.round(hours)} 小时`
}

function formatScheduleRelative(value: string) {
  const milliseconds = new Date(value).getTime() - Date.now()
  if (!Number.isFinite(milliseconds) || milliseconds <= 0) return formatRelative(value)
  const seconds = Math.ceil(milliseconds / 1000)
  if (seconds < 60) return `${seconds} 秒后`
  if (seconds < 3600) return `${Math.ceil(seconds / 60)} 分钟后`
  if (seconds < 86400) return `${Math.ceil(seconds / 3600)} 小时后`
  return `${Math.ceil(seconds / 86400)} 天后`
}

function reasonLabel(reason: string) {
  return reasonLabels[reason] || reason.replaceAll('_', ' ')
}

function safeAttributeRows(resource: ExternalResource) {
  const definitions = safeAttributeDefinitions[resource.kind] || []
  return definitions.flatMap((definition) => {
    if (definition.key === 'balanceUsd' && typeof resource.attributes.balance === 'number') return []
    const rawValue = resource.attributes[definition.key]
    if (rawValue === undefined || rawValue === null || rawValue === '') return []
    return [{
      key: definition.key,
      label: definition.label,
      value: formatAttributeValue(
        rawValue,
        definition.format,
        resource.attributes.balanceUnit ?? resource.attributes.currency,
      ),
    }]
  })
}

function formatAttributeValue(value: unknown, format?: AttributeFormat, balanceUnit?: unknown) {
  if (format === 'boolean') return value === true ? '是' : '否'
  if (format === 'date') return typeof value === 'string' ? formatDateTime(value) : '--'
  if (format === 'milliseconds') return typeof value === 'number' ? `${value.toLocaleString('zh-CN')} ms` : String(value)
  if (format === 'balance') {
    return typeof value === 'number'
      ? formatManagementBalance(value, typeof balanceUnit === 'string' ? balanceUnit : undefined)
      : String(value)
  }
  if (format === 'usd') {
    return typeof value === 'number'
      ? new Intl.NumberFormat('zh-CN', { style: 'currency', currency: 'USD', maximumFractionDigits: 4 }).format(value)
      : String(value)
  }
  if (format === 'cost_microunits') {
    if (typeof value !== 'number') return String(value)
    const currency = typeof balanceUnit === 'string' && balanceUnit.trim() ? balanceUnit.trim().toUpperCase() : 'USD'
    return new Intl.NumberFormat('zh-CN', {
      style: 'currency',
      currency,
      minimumFractionDigits: 2,
      maximumFractionDigits: 6,
    }).format(value / 1_000_000)
  }
  if (format === 'bytes') {
    if (typeof value !== 'number') return String(value)
    if (value < 1024) return `${value} B`
    if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
    return `${(value / 1024 / 1024).toFixed(1)} MB`
  }
  if (format === 'integer' && typeof value === 'number') return value.toLocaleString('zh-CN')
  return typeof value === 'string' || typeof value === 'number' ? String(value) : '--'
}
