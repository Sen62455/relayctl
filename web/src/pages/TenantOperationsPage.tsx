import { useDeferredValue, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  AlertTriangle,
  BadgeDollarSign,
  Banknote,
  Check,
  ChevronLeft,
  ChevronRight,
  CircleDollarSign,
  Clock3,
  Eye,
  Gauge,
  KeyRound,
  LoaderCircle,
  Percent,
  ReceiptText,
  RefreshCw,
  Search,
  Settings2,
  ShieldCheck,
  TicketCheck,
  Users,
  WalletCards,
  X,
} from 'lucide-react'
import {
  CartesianGrid,
  Legend,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import {
  approveManagementApproval,
  getManagementApproval,
  getResourceDetail,
  rejectManagementApproval,
  updateTenantBudget,
} from '../api'
import { useAuth } from '../auth/AuthContext'
import { ResourceFormDialog } from '../components/ResourceFormDialog'
import { useTenantOperations } from '../hooks/useTenantOperations'
import { chartDay, compactNumber, formatDateTime, formatMetric, formatRelative } from '../lib/format'
import { providerMeta } from '../lib/providers'
import type {
  Instance,
  ManagementApproval,
  ManagementApprovalStatus,
  ResourceDetail,
  ResourceFormDefinition,
  ResourceMutationExecution,
  TenantBudget,
  TenantCatalogItem,
  TenantMoneyMetric,
  TenantOperationsTenant,
} from '../types'
import './TenantOperationsPage.css'

interface TenantOperationsPageProps {
  instances: Instance[]
  refreshEpoch: number
}

type RangeDays = 7 | 30 | 90
type CatalogKind = '' | 'tenant_user' | 'tenant_token' | 'tenant_subscription' | 'redemption_code' | 'subscription_plan' | 'platform_quota'

const rangeOptions: RangeDays[] = [7, 30, 90]
const catalogPageSize = 25
const approvalStatuses: Array<{ value: ManagementApprovalStatus | ''; label: string }> = [
  { value: '', label: '全部' },
  { value: 'pending', label: '待审批' },
  { value: 'succeeded', label: '已完成' },
  { value: 'failed', label: '失败' },
  { value: 'rejected', label: '已拒绝' },
]
const catalogKinds: Array<{ value: CatalogKind; label: string }> = [
  { value: '', label: '全部资源' },
  { value: 'tenant_user', label: '用户' },
  { value: 'tenant_token', label: 'Token / API Key' },
  { value: 'tenant_subscription', label: '订阅' },
  { value: 'redemption_code', label: '兑换码' },
  { value: 'subscription_plan', label: '套餐' },
  { value: 'platform_quota', label: '平台配额' },
]

export function TenantOperationsPage({ instances, refreshEpoch }: TenantOperationsPageProps) {
  const { can } = useAuth()
  const canManage = can('tenants.manage')
  const canApprove = can('approvals.approve')
  const [rangeDays, setRangeDays] = useState<RangeDays>(30)
  const [instanceId, setInstanceId] = useState('')
  const [search, setSearch] = useState('')
  const deferredSearch = useDeferredValue(search.trim())
  const [catalogKind, setCatalogKind] = useState<CatalogKind>('')
  const [catalogPage, setCatalogPage] = useState(0)
  const [approvalStatus, setApprovalStatus] = useState<ManagementApprovalStatus | ''>('pending')
  const [budgetTenant, setBudgetTenant] = useState<TenantOperationsTenant | null>(null)
  const [formPicker, setFormPicker] = useState<ResourceDetail | null>(null)
  const [pendingForm, setPendingForm] = useState<{ item: TenantCatalogItem; definition: ResourceFormDefinition } | null>(null)
  const [managementLoadingId, setManagementLoadingId] = useState<string | null>(null)
  const [approvalDetail, setApprovalDetail] = useState<ManagementApproval | null>(null)
  const [approvalLoadingId, setApprovalLoadingId] = useState<string | null>(null)
  const [notice, setNotice] = useState<{ tone: 'success' | 'error'; message: string } | null>(null)
  const formTriggerRef = useRef<HTMLButtonElement | null>(null)
  const state = useTenantOperations(refreshEpoch, rangeDays, instanceId, deferredSearch)
  const report = state.report

  const catalog = useMemo(
    () => (report?.catalog || []).filter((item) => !catalogKind || item.kind === catalogKind),
    [catalogKind, report?.catalog],
  )
  const catalogPageCount = Math.max(1, Math.ceil(catalog.length / catalogPageSize))
  const visibleCatalog = catalog.slice(catalogPage * catalogPageSize, (catalogPage + 1) * catalogPageSize)
  const approvals = useMemo(
    () => state.approvals.filter((approval) => !approvalStatus || approval.status === approvalStatus),
    [approvalStatus, state.approvals],
  )
  const risks = useMemo(() => (report?.tenants || []).filter((tenant) =>
    tenant.anomalyScore >= 30 || tenant.budget?.state === 'warning' || tenant.budget?.state === 'exceeded' || Boolean(tenant.estimatedExhaustionAt),
  ).slice(0, 12), [report?.tenants])
  const anomalies = useMemo(() => [...(report?.tenants || [])]
    .sort((left, right) => right.anomalyScore - left.anomalyScore || right.requests - left.requests)
    .slice(0, 12), [report?.tenants])
  const chartData = useMemo(() => (report?.points || []).map((point) => ({
    timestamp: point.timestamp,
    revenue: moneyChartValue(point.revenue),
    cost: moneyChartValue(point.cost),
    margin: moneyChartValue(point.grossMargin),
  })), [report?.points])

  useEffect(() => setCatalogPage(0), [catalogKind, deferredSearch, instanceId])
  useEffect(() => {
    if (catalogPage < catalogPageCount) return
    setCatalogPage(catalogPageCount - 1)
  }, [catalogPage, catalogPageCount])
  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setNotice(null), 5_000)
    return () => window.clearTimeout(timer)
  }, [notice])

  const openManagement = async (item: TenantCatalogItem, trigger: HTMLButtonElement) => {
    if (managementLoadingId) return
    formTriggerRef.current = trigger
    setManagementLoadingId(item.resourceId)
    setNotice(null)
    try {
      const detail = await getResourceDetail(item.resourceId)
      if (detail.forms.length === 0) {
        setNotice({ tone: 'error', message: '当前实例能力不支持管理此资源，或该上游只提供只读接口' })
      } else if (detail.forms.length === 1) {
        setPendingForm({ item, definition: detail.forms[0] })
      } else {
        setFormPicker(detail)
      }
    } catch (error) {
      setNotice({ tone: 'error', message: error instanceof Error ? error.message : '无法读取资源管理能力' })
    } finally {
      setManagementLoadingId(null)
    }
  }

  const openApproval = async (approval: ManagementApproval) => {
    if (approvalLoadingId) return
    setApprovalLoadingId(approval.id)
    try {
      setApprovalDetail(await getManagementApproval(approval.id))
    } catch (error) {
      setNotice({ tone: 'error', message: error instanceof Error ? error.message : '无法读取审批详情' })
    } finally {
      setApprovalLoadingId(null)
    }
  }

  const handleMutationExecuted = (_execution: ResourceMutationExecution) => {
    setNotice({ tone: 'success', message: '资源变更执行成功' })
    state.reload()
  }

  if (state.loading && !report) {
    return <PageState loading title="读取租户运营数据" detail="正在汇总用户、凭据、订阅、成本和审批" />
  }
  if (!report) {
    return <PageState title="租户运营数据不可用" detail={state.error || '尚未生成租户运营报告'} onRetry={state.reload} />
  }

  const summary = report.summary
  return (
    <div className="page-stack tenant-operations-workspace">
      <section className="tenant-toolbar" aria-label="租户运营筛选">
        <label className="tenant-search">
          <span>搜索租户或资源</span>
          <div><Search size={15} /><input type="search" value={search} placeholder="名称、用户 ID 或实例" onChange={(event) => setSearch(event.target.value)} /></div>
        </label>
        <label className="tenant-instance-filter">
          <span>实例</span>
          <select value={instanceId} onChange={(event) => setInstanceId(event.target.value)}>
            <option value="">全部 NewAPI / Sub2API</option>
            {instances.filter((instance) => instance.kind === 'newapi' || instance.kind === 'sub2api').map((instance) => <option value={instance.id} key={instance.id}>{instance.name}</option>)}
          </select>
        </label>
        <div className="tenant-range" role="group" aria-label="统计时间范围">
          {rangeOptions.map((days) => <button type="button" className={rangeDays === days ? 'active' : undefined} onClick={() => setRangeDays(days)} key={days}>{days} 天</button>)}
        </div>
        <button className="secondary-button" type="button" onClick={state.reload} disabled={state.refreshing} title="刷新租户运营数据">
          <RefreshCw size={15} className={state.refreshing ? 'spin' : undefined} />刷新
        </button>
      </section>

      {state.error ? <div className="tenant-inline-error" role="alert"><AlertTriangle size={15} />{state.error}</div> : null}

      <section className="tenant-kpi-band" aria-label="租户运营关键指标">
        <TenantKPI icon={Users} label="租户" value={String(summary.tenants)} detail={`${summary.activeTenants} 个活跃`} tone="edge" />
        <TenantKPI icon={KeyRound} label="凭据" value={String(summary.credentials)} detail={`${summary.activeSubscriptions} 个有效订阅`} />
        <TenantKPI icon={CircleDollarSign} label="收入" value={formatMoneyMetric(summary.revenue)} detail={summary.revenue.state} tone="healthy" />
        <TenantKPI icon={Banknote} label="上游成本" value={formatMoneyMetric(summary.cost)} detail={summary.cost.state} tone="amber" />
        <TenantKPI icon={Percent} label="毛差" value={formatMoneyMetric(summary.grossMargin)} detail={summary.grossMarginPercent === undefined ? '覆盖不足' : `${summary.grossMarginPercent.toFixed(1)}%`} tone={summary.grossMargin.microunits < 0 ? 'danger' : 'healthy'} />
        <TenantKPI icon={WalletCards} label="风险预算" value={String(summary.budgetsAtRisk)} detail="达到预警或超额" tone={summary.budgetsAtRisk ? 'danger' : undefined} />
        <TenantKPI icon={TicketCheck} label="待审批" value={String(summary.pendingApprovals)} detail="余额、配额和密钥变更" tone={summary.pendingApprovals ? 'amber' : undefined} />
      </section>

      <div className="tenant-analysis-grid">
        <section className="panel tenant-trend-panel">
          <header className="section-heading"><div><h2>收入、成本与毛差趋势</h2><p>按租户归因的逐日美元金额</p></div><span className="section-count">{chartData.length}</span></header>
          {chartData.some((point) => point.revenue !== null || point.cost !== null) ? (
            <div className="tenant-chart-frame">
              <ResponsiveContainer width="100%" height="100%">
                <LineChart data={chartData} margin={{ top: 12, right: 18, bottom: 4, left: 4 }}>
                  <CartesianGrid stroke="#e8edef" strokeDasharray="3 4" vertical={false} />
                  <XAxis dataKey="timestamp" tickFormatter={chartDay} tick={{ fontSize: 10, fill: '#7b878e' }} axisLine={false} tickLine={false} />
                  <YAxis tickFormatter={(value) => `$${compactNumber(Number(value))}`} tick={{ fontSize: 9, fill: '#7b878e' }} axisLine={false} tickLine={false} width={54} />
                  <Tooltip formatter={(value, name) => [formatMetric(Number(value), 'USD', 2), chartSeriesLabel(String(name))]} labelFormatter={(value) => chartDay(String(value))} />
                  <Legend formatter={(value) => chartSeriesLabel(String(value))} />
                  <Line type="monotone" dataKey="revenue" stroke="#087b59" strokeWidth={2} dot={false} connectNulls={false} />
                  <Line type="monotone" dataKey="cost" stroke="#ad680c" strokeWidth={2} dot={false} connectNulls={false} />
                  <Line type="monotone" dataKey="margin" stroke="#2563eb" strokeWidth={2} dot={false} connectNulls={false} />
                </LineChart>
              </ResponsiveContainer>
            </div>
          ) : <EmptyState title="暂无租户金额趋势" detail="请求日志尚未提供租户级收入或上游成本" />}
        </section>

        <section className="panel tenant-risk-panel">
          <header className="section-heading"><div><h2>预算与余额风险</h2><p>预算预警、低余额和预计耗尽时间</p></div><span className="section-count">{risks.length}</span></header>
          {risks.length ? <div className="tenant-compact-list">{risks.map((tenant) => (
            <div className="tenant-risk-row" key={tenant.resourceId}>
              <ProviderMark platform={tenant.platform} />
              <div><strong>{tenant.name}</strong><small>{tenant.instanceName} · {tenant.externalId}</small></div>
              <div><small>余额</small><strong>{formatMicrounits(tenant.balanceMicrounits, tenant.currency)}</strong></div>
              <div><small>7 日燃速</small><strong>{formatMicrounits(tenant.burnRate7dMicrounits, tenant.currency)}/天</strong></div>
              <div><small>风险</small><strong className={tenantRiskTone(tenant)}>{tenantRiskLabel(tenant)}</strong></div>
              {canManage ? <button className="icon-button" type="button" title="编辑租户预算" aria-label={`编辑 ${tenant.name} 的预算`} onClick={() => setBudgetTenant(tenant)}><WalletCards size={15} /></button> : null}
            </div>
          ))}</div> : <EmptyState title="没有预算或余额风险" detail="为租户设置预算后可持续跟踪利用率" />}
        </section>
      </div>

      <section className="panel tenant-anomaly-panel">
        <header className="section-heading"><div><h2>异常调用排行</h2><p>结合错误率和调用量生成租户异常分数</p></div><span className="section-count">{anomalies.length}</span></header>
        <div className="tenant-table-wrap">
          <table className="tenant-table">
            <thead><tr><th>租户</th><th>平台</th><th>请求</th><th>错误率</th><th>收入</th><th>毛差率</th><th>异常分</th><th>预算</th></tr></thead>
            <tbody>{anomalies.map((tenant) => <tr key={tenant.resourceId}>
              <td><strong>{tenant.name}</strong><small>{tenant.externalId}</small></td>
              <td><span className="tenant-source"><ProviderMark platform={tenant.platform} />{tenant.instanceName}</span></td>
              <td>{compactNumber(tenant.requests)}</td>
              <td>{tenant.errorRatePercent === undefined ? '--' : `${tenant.errorRatePercent.toFixed(2)}%`}</td>
              <td>{formatMoneyMetric(tenant.revenue)}</td>
              <td>{tenant.grossMarginPercent === undefined ? '--' : `${tenant.grossMarginPercent.toFixed(1)}%`}</td>
              <td><span className={`tenant-score ${tenant.anomalyScore >= 60 ? 'danger' : tenant.anomalyScore >= 30 ? 'warning' : ''}`}>{tenant.anomalyScore.toFixed(1)}</span></td>
              <td>{canManage ? <button className="text-button" type="button" onClick={() => setBudgetTenant(tenant)}><WalletCards size={14} />{tenant.budget ? `${tenant.budget.utilizationPercent?.toFixed(0) || 0}%` : '设置'}</button> : tenant.budget ? `${tenant.budget.utilizationPercent?.toFixed(0) || 0}%` : '--'}</td>
            </tr>)}</tbody>
          </table>
        </div>
      </section>

      <section className="panel tenant-catalog-panel">
        <header className="section-heading tenant-catalog-heading"><div><h2>租户与计费资源目录</h2><p>用户、Token、API Key、订阅、兑换码、套餐和平台配额</p></div><span className="section-count">{catalog.length}</span></header>
        <div className="tenant-kind-tabs" role="tablist" aria-label="资源类型">
          {catalogKinds.map((kind) => <button type="button" role="tab" aria-selected={catalogKind === kind.value} className={catalogKind === kind.value ? 'active' : undefined} onClick={() => setCatalogKind(kind.value)} key={kind.value || 'all'}>{kind.label}<span>{kind.value ? report.catalog.filter((item) => item.kind === kind.value).length : report.catalog.length}</span></button>)}
        </div>
        {visibleCatalog.length ? <div className="tenant-table-wrap">
          <table className="tenant-table tenant-catalog-table">
            <thead><tr><th>资源</th><th>租户</th><th>实例</th><th>状态</th><th>运营信息</th><th>最近采集</th><th aria-label="操作" /></tr></thead>
            <tbody>{visibleCatalog.map((item) => <tr key={item.resourceId}>
              <td><span className="tenant-catalog-resource"><span className="tenant-kind-icon">{catalogIcon(item.kind)}</span><span><strong>{item.name}</strong><small>{catalogKindLabel(item.kind)} · {item.externalId}</small></span></span></td>
              <td>{item.tenantExternalId || (item.kind === 'tenant_user' ? item.externalId : '--')}</td>
              <td><span className="tenant-source"><ProviderMark platform={item.platform} />{item.instanceName}</span></td>
              <td><StatusPill value={item.status} /></td>
              <td>{catalogSummary(item)}</td>
              <td>{formatRelative(item.lastSeenAt)}</td>
              <td>{canManage ? <button className="icon-button" type="button" title="管理资源" aria-label={`管理 ${item.name}`} disabled={managementLoadingId === item.resourceId} onClick={(event) => void openManagement(item, event.currentTarget)}>{managementLoadingId === item.resourceId ? <LoaderCircle className="spin" size={15} /> : <Settings2 size={15} />}</button> : null}</td>
            </tr>)}</tbody>
          </table>
        </div> : <EmptyState title="没有匹配的租户资源" detail="调整资源类型或搜索条件" />}
        <footer className="tenant-pagination">
          <span>{catalog.length ? `${catalogPage * catalogPageSize + 1}-${Math.min((catalogPage + 1) * catalogPageSize, catalog.length)} / ${catalog.length}` : '0 / 0'}</span>
          <button className="icon-button" type="button" title="上一页" aria-label="上一页" disabled={catalogPage === 0} onClick={() => setCatalogPage((value) => Math.max(0, value - 1))}><ChevronLeft size={16} /></button>
          <button className="icon-button" type="button" title="下一页" aria-label="下一页" disabled={catalogPage + 1 >= catalogPageCount} onClick={() => setCatalogPage((value) => Math.min(catalogPageCount - 1, value + 1))}><ChevronRight size={16} /></button>
        </footer>
      </section>

      <div className="tenant-lower-grid">
        <section className="panel tenant-approval-panel">
          <header className="section-heading"><div><h2>变更审批</h2><p>余额、额度、配额、Token、API Key 和兑换码</p></div><span className="section-count">{approvals.length}</span></header>
          <div className="tenant-approval-filters">{approvalStatuses.map((status) => <button type="button" className={approvalStatus === status.value ? 'active' : undefined} onClick={() => setApprovalStatus(status.value)} key={status.value || 'all'}>{status.label}</button>)}</div>
          {approvals.length ? <div className="tenant-approval-list">{approvals.map((approval) => <button type="button" className="tenant-approval-row" onClick={() => void openApproval(approval)} key={approval.id}>
            <ApprovalStatusIcon status={approval.status} loading={approvalLoadingId === approval.id} />
            <span><strong>{approval.formLabel}</strong><small>{approval.resourceName} · {approval.instanceName}</small></span>
            <span><small>申请时间</small><strong>{formatDateTime(approval.requestedAt)}</strong></span>
            <StatusPill value={approval.status} />
            <Eye size={15} />
          </button>)}</div> : <EmptyState title="没有匹配的审批" detail="需要审批的固定表单提交后会出现在这里" />}
        </section>

        <section className="panel tenant-coverage-panel">
          <header className="section-heading"><div><h2>数据覆盖</h2><p>按实例解释租户目录与经济指标来源</p></div><span className="section-count">{report.coverage.length}</span></header>
          <div className="tenant-coverage-list">{report.coverage.map((coverage) => <div className="tenant-coverage-row" key={coverage.instanceId}>
            <ProviderMark platform={coverage.platform} />
            <div><strong>{coverage.instanceName}</strong><small>{coverage.reason || formatRelative(coverage.lastSeenAt)}</small></div>
            <CoverageCell label="用户" value={coverage.users} />
            <CoverageCell label="凭据" value={coverage.credentials} />
            <CoverageCell label="订阅" value={coverage.subscriptions} />
            <CoverageCell label="收入" value={coverage.revenue} />
            <CoverageCell label="成本" value={coverage.cost} />
          </div>)}</div>
        </section>
      </div>

      {canManage && budgetTenant ? <BudgetDialog tenant={budgetTenant} onClose={() => setBudgetTenant(null)} onSaved={(budget) => {
        setBudgetTenant(null)
        setNotice({ tone: 'success', message: `已更新 ${budget.tenantExternalId} 的租户预算` })
        state.reload()
      }} /> : null}

      {canManage && formPicker ? <FormPicker detail={formPicker} onClose={() => setFormPicker(null)} onSelect={(definition) => {
        const item = report.catalog.find((candidate) => candidate.resourceId === formPicker.resource.id)
        setFormPicker(null)
        if (item) setPendingForm({ item, definition })
      }} /> : null}

      {canManage && pendingForm ? <ResourceFormDialog
        resourceId={pendingForm.item.resourceId}
        resourceName={pendingForm.item.name}
        definition={pendingForm.definition}
        returnFocusTo={formTriggerRef.current}
        onClose={() => setPendingForm(null)}
        onExecuted={handleMutationExecuted}
        onApprovalCreated={(approval) => {
          setNotice({ tone: 'success', message: `${approval.formLabel}已提交审批，批准后才会写入上游` })
          state.reload()
        }}
        onExecutionSettled={state.reload}
      /> : null}

      {approvalDetail ? <ApprovalDialog approval={approvalDetail} canApprove={canApprove} onClose={() => setApprovalDetail(null)} onDecided={(approval) => {
        setApprovalDetail(approval)
        setNotice({ tone: approval.status === 'failed' ? 'error' : 'success', message: approval.status === 'rejected' ? '审批已拒绝' : approval.status === 'failed' ? `审批执行失败：${approval.errorMessage || approval.errorCode || '上游拒绝变更'}` : '审批已批准并执行' })
        state.reload()
      }} /> : null}

      {notice ? <div className={`toast tenant-toast tenant-toast-${notice.tone}`} role={notice.tone === 'error' ? 'alert' : 'status'}>{notice.message}</div> : null}
    </div>
  )
}

function TenantKPI({ icon: Icon, label, value, detail, tone }: { icon: typeof Users; label: string; value: string; detail: string; tone?: string }) {
  return <div className={`tenant-kpi ${tone ? `tone-${tone}` : ''}`}><span><Icon size={17} /></span><div><small>{label}</small><strong title={value}>{value}</strong><em>{detail}</em></div></div>
}

function ProviderMark({ platform }: { platform: 'newapi' | 'sub2api' | 'cliproxyapi' | 'cpamp' }) {
  const provider = providerMeta[platform]
  return <span className={`tenant-provider-mark provider-${platform}`} style={{ color: provider?.color }}>{provider?.shortLabel || platform}</span>
}

function StatusPill({ value }: { value: string }) {
  const normalized = value.toLowerCase()
  const tone = ['active', 'enabled', 'succeeded', 'approved'].includes(normalized)
    ? 'healthy'
    : ['failed', 'expired', 'exhausted', 'disabled', 'rejected'].includes(normalized)
      ? 'danger'
      : ['pending', 'executing', 'warning'].includes(normalized) ? 'warning' : 'neutral'
  return <span className={`tenant-status tone-${tone}`}>{statusLabel(value)}</span>
}

function CoverageCell({ label, value }: { label: string; value: string }) {
  const healthy = ['available', 'complete', 'observed'].includes(value)
  return <span className={healthy ? 'available' : ''}><small>{label}</small><strong>{coverageLabel(value)}</strong></span>
}

function ApprovalStatusIcon({ status, loading }: { status: ManagementApprovalStatus; loading: boolean }) {
  if (loading) return <span className="tenant-approval-icon"><LoaderCircle className="spin" size={16} /></span>
  const Icon = status === 'succeeded' ? Check : status === 'failed' || status === 'rejected' ? AlertTriangle : status === 'pending' ? Clock3 : ShieldCheck
  return <span className={`tenant-approval-icon status-${status}`}><Icon size={16} /></span>
}

function BudgetDialog({ tenant, onClose, onSaved }: { tenant: TenantOperationsTenant; onClose: () => void; onSaved: (budget: TenantBudget) => void }) {
  const current = tenant.budget?.budget
  const [amount, setAmount] = useState(() => (current?.amountMicrounits ?? 100_000_000) / 1_000_000)
  const [period, setPeriod] = useState<TenantBudget['period']>(current?.period ?? 'monthly')
  const [warningPercent, setWarningPercent] = useState(current?.warningPercent ?? 80)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const submit = async () => {
    if (!Number.isFinite(amount) || amount <= 0 || !Number.isFinite(warningPercent) || warningPercent <= 0 || warningPercent > 100 || busy) return
    setBusy(true)
    setError(null)
    try {
      onSaved(await updateTenantBudget(tenant.resourceId, {
        amountMicrounits: Math.round(amount * 1_000_000), currency: tenant.currency || 'USD', period,
        warningPercent, expectedRevision: current?.revision ?? 0,
      }))
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '无法保存租户预算')
    } finally {
      setBusy(false)
    }
  }
  return createPortal(<div className="tenant-dialog-backdrop"><section className="tenant-dialog tenant-budget-dialog" role="dialog" aria-modal="true" aria-labelledby="tenant-budget-title">
    <header><span><WalletCards size={18} /></span><div><small>{tenant.name}</small><h2 id="tenant-budget-title">租户预算</h2></div><button className="icon-button" type="button" title="关闭" aria-label="关闭预算表单" onClick={onClose} disabled={busy}><X size={16} /></button></header>
    <div className="tenant-dialog-body">
      {error ? <div className="tenant-dialog-error" role="alert"><AlertTriangle size={14} />{error}</div> : null}
      <label><span>预算金额 (USD)</span><input type="number" min="0.000001" step="0.01" value={amount} onChange={(event) => setAmount(Number(event.target.value))} /></label>
      <label><span>预算周期</span><select value={period} onChange={(event) => setPeriod(event.target.value as TenantBudget['period'])}><option value="weekly">每周</option><option value="monthly">每月</option><option value="rolling_30d">滚动 30 天</option></select></label>
      <label><span>预警阈值 (%)</span><input type="number" min="1" max="100" step="1" value={warningPercent} onChange={(event) => setWarningPercent(Number(event.target.value))} /></label>
      <div className="tenant-budget-preview"><span><small>当前窗口已用</small><strong>{formatMicrounits(tenant.budget?.spentMicrounits, tenant.currency)}</strong></span><span><small>保存后预警线</small><strong>{formatMetric(amount * warningPercent / 100, 'USD', 2)}</strong></span></div>
    </div>
    <footer><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="button" onClick={() => void submit()} disabled={busy || amount <= 0 || warningPercent <= 0 || warningPercent > 100}>{busy ? <LoaderCircle className="spin" size={15} /> : <Check size={15} />}保存预算</button></footer>
  </section></div>, document.body)
}

function FormPicker({ detail, onClose, onSelect }: { detail: ResourceDetail; onClose: () => void; onSelect: (form: ResourceFormDefinition) => void }) {
  return createPortal(<div className="tenant-dialog-backdrop"><section className="tenant-dialog tenant-form-picker" role="dialog" aria-modal="true" aria-labelledby="tenant-picker-title">
    <header><span><Settings2 size={18} /></span><div><small>{detail.resource.displayName}</small><h2 id="tenant-picker-title">选择固定管理表单</h2></div><button className="icon-button" type="button" title="关闭" aria-label="关闭表单选择" onClick={onClose}><X size={16} /></button></header>
    <div className="tenant-form-options">{detail.forms.map((form) => <button type="button" onClick={() => onSelect(form)} key={form.id}><span><strong>{form.label}</strong><small>{form.description}</small></span>{form.requiresApproval ? <em><ShieldCheck size={13} />需审批</em> : null}<ChevronRight size={16} /></button>)}</div>
  </section></div>, document.body)
}

function ApprovalDialog({ approval, canApprove, onClose, onDecided }: { approval: ManagementApproval; canApprove: boolean; onClose: () => void; onDecided: (approval: ManagementApproval) => void }) {
  const [confirmed, setConfirmed] = useState(false)
  const [busy, setBusy] = useState<'approve' | 'reject' | null>(null)
  const [error, setError] = useState<string | null>(null)
  const decide = async (decision: 'approve' | 'reject') => {
    if (!confirmed || busy || approval.status !== 'pending') return
    setBusy(decision)
    setError(null)
    try {
      onDecided(decision === 'approve' ? await approveManagementApproval(approval.id) : await rejectManagementApproval(approval.id))
      setConfirmed(false)
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '审批操作失败')
    } finally {
      setBusy(null)
    }
  }
  return createPortal(<div className="tenant-dialog-backdrop"><section className="tenant-dialog tenant-approval-dialog" role="dialog" aria-modal="true" aria-labelledby="tenant-approval-title">
    <header><span><TicketCheck size={18} /></span><div><small>{approval.resourceName} · {approval.instanceName}</small><h2 id="tenant-approval-title">{approval.formLabel}</h2></div><button className="icon-button" type="button" title="关闭" aria-label="关闭审批详情" onClick={onClose} disabled={Boolean(busy)}><X size={16} /></button></header>
    <div className="tenant-dialog-body">
      <div className="tenant-approval-summary"><StatusPill value={approval.status} /><span>申请人 {approval.requestedBy}</span><time>{formatDateTime(approval.requestedAt)}</time></div>
      {error ? <div className="tenant-dialog-error" role="alert"><AlertTriangle size={14} />{error}</div> : null}
      <section className="tenant-approval-diff"><h3>字段差异</h3>{approval.preview.changedFields.map((field) => <div key={field}><strong>{fieldLabel(field)}</strong><span><small>原值</small>{previewValue(approval.preview.before[field])}</span><span><small>新值</small>{previewValue(approval.preview.after[field])}</span></div>)}</section>
      <section className="tenant-approval-impact"><h3>影响范围</h3><dl>{Object.entries(approval.preview.impact).map(([key, value]) => <div key={key}><dt>{fieldLabel(key)}</dt><dd>{previewValue(value)}</dd></div>)}</dl></section>
      <section className="tenant-approval-timeline"><h3>审批时间线</h3>{approval.timeline.map((event) => <div key={event.id}><i /><span><strong>{statusLabel(event.type)}</strong><small>{event.actor} · {formatDateTime(event.occurredAt)}</small>{event.message ? <p>{event.message}</p> : null}</span></div>)}</section>
      {approval.errorMessage ? <div className="tenant-dialog-error" role="alert"><AlertTriangle size={14} />{approval.errorMessage}</div> : null}
      {approval.status === 'pending' && canApprove ? <label className="tenant-approval-confirm"><input type="checkbox" checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} /><span>我已核对字段差异和影响范围，确认作出审批决定</span></label> : null}
    </div>
    <footer>{approval.status === 'pending' && canApprove ? <><button className="secondary-button tenant-reject-button" type="button" disabled={!confirmed || Boolean(busy)} onClick={() => void decide('reject')}>{busy === 'reject' ? <LoaderCircle className="spin" size={15} /> : <X size={15} />}拒绝</button><button className="primary-button" type="button" disabled={!confirmed || Boolean(busy)} onClick={() => void decide('approve')}>{busy === 'approve' ? <LoaderCircle className="spin" size={15} /> : <ShieldCheck size={15} />}批准并执行</button></> : <button className="primary-button" type="button" onClick={onClose}>关闭</button>}</footer>
  </section></div>, document.body)
}

function PageState({ loading = false, title, detail, onRetry }: { loading?: boolean; title: string; detail: string; onRetry?: () => void }) {
  return <section className="tenant-page-state">{loading ? <LoaderCircle className="spin" size={22} /> : <AlertTriangle size={22} />}<h2>{title}</h2><p>{detail}</p>{onRetry ? <button className="secondary-button" type="button" onClick={onRetry}><RefreshCw size={15} />重试</button> : null}</section>
}

function EmptyState({ title, detail }: { title: string; detail: string }) {
  return <div className="tenant-empty-state"><strong>{title}</strong><span>{detail}</span></div>
}

function formatMoneyMetric(metric: TenantMoneyMetric) {
  return metric.state === 'unavailable' ? '--' : formatMicrounits(metric.microunits, metric.currency)
}

function formatMicrounits(value: number | undefined, currency = 'USD') {
  if (value === undefined) return '--'
  return formatMetric(value / 1_000_000, currency || 'USD', 2)
}

function moneyChartValue(metric: TenantMoneyMetric) {
  return metric.state === 'unavailable' ? null : metric.microunits / 1_000_000
}

function chartSeriesLabel(value: string) {
  return ({ revenue: '收入', cost: '上游成本', margin: '毛差' } as Record<string, string>)[value] || value
}

function tenantRiskLabel(tenant: TenantOperationsTenant) {
  if (tenant.budget?.state === 'exceeded') return '预算超额'
  if (tenant.budget?.state === 'warning') return `预算 ${tenant.budget.utilizationPercent?.toFixed(0) || 0}%`
  if (tenant.estimatedExhaustionAt) return `${formatRelative(tenant.estimatedExhaustionAt)}耗尽`
  return `异常 ${tenant.anomalyScore.toFixed(0)}`
}

function tenantRiskTone(tenant: TenantOperationsTenant) {
  return tenant.budget?.state === 'exceeded' || tenant.anomalyScore >= 60 ? 'danger' : 'warning'
}

function catalogKindLabel(kind: string) {
  return ({ tenant_user: '用户', tenant_token: 'Token / API Key', tenant_subscription: '订阅', redemption_code: '兑换码', subscription_plan: '套餐', platform_quota: '平台配额' } as Record<string, string>)[kind] || kind
}

function catalogIcon(kind: string) {
  const Icon = kind === 'tenant_user' ? Users : kind === 'tenant_token' ? KeyRound : kind === 'tenant_subscription' ? ReceiptText : kind === 'redemption_code' ? TicketCheck : kind === 'subscription_plan' ? BadgeDollarSign : Gauge
  return <Icon size={15} />
}

function catalogSummary(item: TenantCatalogItem) {
  const attributes = item.attributes
  if (item.kind === 'tenant_user') {
    return [moneyAttribute(attributes, 'balanceMicrounits'), numericAttribute(attributes, 'rpmEffectiveLimit', 'RPM')].filter(Boolean).join(' · ') || '--'
  }
  if (item.kind === 'tenant_token') {
    return [textAttribute(attributes, 'maskedKey'), moneyAttribute(attributes, 'balanceMicrounits')].filter(Boolean).join(' · ') || '--'
  }
  if (item.kind === 'tenant_subscription') return dateAttribute(attributes, 'expiresAt') || textAttribute(attributes, 'source') || '--'
  if (item.kind === 'redemption_code') return [textAttribute(attributes, 'maskedCode'), moneyAttribute(attributes, 'amountMicrounits')].filter(Boolean).join(' · ') || '--'
  if (item.kind === 'subscription_plan') return moneyAttribute(attributes, 'priceMicrounits') || textAttribute(attributes, 'durationUnit') || '--'
  if (item.kind === 'platform_quota') return [moneyAttribute(attributes, 'dailyLimitMicrounits'), moneyAttribute(attributes, 'monthlyLimitMicrounits')].filter(Boolean).join(' / ') || '无限额'
  return '--'
}

function textAttribute(attributes: Record<string, unknown>, key: string) {
  return typeof attributes[key] === 'string' ? String(attributes[key]) : ''
}

function numericAttribute(attributes: Record<string, unknown>, key: string, suffix: string) {
  return typeof attributes[key] === 'number' ? `${compactNumber(Number(attributes[key]))} ${suffix}` : ''
}

function moneyAttribute(attributes: Record<string, unknown>, key: string) {
  return typeof attributes[key] === 'number' ? formatMicrounits(Number(attributes[key]), String(attributes.currency || 'USD')) : ''
}

function dateAttribute(attributes: Record<string, unknown>, key: string) {
  return typeof attributes[key] === 'string' ? `至 ${formatDateTime(String(attributes[key]))}` : ''
}

function statusLabel(value: string) {
  return ({ pending: '待审批', approved: '已批准', rejected: '已拒绝', executing: '执行中', succeeded: '已完成', failed: '失败', requested: '已申请', active: '启用', enabled: '启用', disabled: '停用', inactive: '停用', expired: '已过期', exhausted: '额度耗尽', used: '已使用' } as Record<string, string>)[value.toLowerCase()] || value
}

function coverageLabel(value: string) {
  return ({ available: '可用', complete: '完整', partial: '部分', unavailable: '不可用', observed: '已观测', estimated: '估算', missing: '缺失', unknown: '未知' } as Record<string, string>)[value] || value
}

function fieldLabel(value: string) {
  return ({ amountUsd: '金额 (USD)', quotaUsd: '额度 (USD)', unlimitedQuota: '无限额度', expiresAt: '到期时间', status: '状态', rpmLimit: 'RPM 上限', groupId: '固定分组', command: '操作', dailyLimitUsd: '每日上限', weeklyLimitUsd: '每周上限', monthlyLimitUsd: '每月上限', approvalRequired: '需要审批', operation: '调整方式', deltaUsd: '金额变化', requestLimitPerMinute: '每分钟上限', windowsReset: '重置窗口', platform: '平台', replacementScope: '替换范围', expires: '设置到期时间' } as Record<string, string>)[value] || value
}

function previewValue(value: unknown): string {
  if (value === null || value === undefined || value === '') return '无限制 / 无'
  if (typeof value === 'boolean') return value ? '是' : '否'
  if (Array.isArray(value)) return value.map(previewValue).join('、')
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}
