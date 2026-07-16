import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react'
import {
  AlertTriangle,
  BellRing,
  Check,
  CheckCircle2,
  ChevronRight,
  Clock3,
  Edit3,
  LoaderCircle,
  Mail,
  Plus,
  RefreshCw,
  Send,
  ShieldAlert,
  Trash2,
  VolumeX,
  Webhook,
  X,
} from 'lucide-react'
import {
  acknowledgeAlertIncident,
  createAlertRule,
  createNotificationChannel,
  deleteAlertRule,
  deleteNotificationChannel,
  evaluateAlerts,
  getAlertIncidents,
  getAlertRules,
  getAlertTimeline,
  getNotificationChannels,
  getNotificationDeliveries,
  resolveAlertIncident,
  silenceAlertIncident,
  testNotificationChannel,
  updateAlertRule,
  updateNotificationChannel,
  type AlertRuleInput,
  type NotificationChannelInput,
} from '../api'
import { useAuth } from '../auth/AuthContext'
import { formatDateTime } from '../lib/format'
import type {
  AlertIncident,
  AlertIncidentPage,
  AlertRule,
  AlertRuleType,
  AlertSeverity,
  AlertTimelineEvent,
  Instance,
  NotificationChannel,
  NotificationDelivery,
} from '../types'

type EventsView = 'incidents' | 'rules' | 'notifications'

const emptyIncidentPage: AlertIncidentPage = {
  items: [],
  summary: { active: 0, open: 0, acknowledged: 0, silenced: 0, resolved: 0, critical: 0, warning: 0, info: 0 },
  pagination: { offset: 0, limit: 200, total: 0, hasMore: false },
}

interface EventsPageProps {
  instances: Instance[]
  refreshEpoch: number
  onChanged: () => void | Promise<void>
}

export function EventsPage({ instances, refreshEpoch, onChanged }: EventsPageProps) {
  const { can } = useAuth()
  const canManage = can('events.manage')
  const [view, setView] = useState<EventsView>('incidents')
  const [incidents, setIncidents] = useState<AlertIncidentPage>(emptyIncidentPage)
  const [rules, setRules] = useState<AlertRule[]>([])
  const [channels, setChannels] = useState<NotificationChannel[]>([])
  const [deliveries, setDeliveries] = useState<NotificationDelivery[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'resolved'>('active')
  const [severityFilter, setSeverityFilter] = useState<'' | AlertSeverity>('')
  const [query, setQuery] = useState('')
  const [selectedIncident, setSelectedIncident] = useState<AlertIncident | null>(null)
  const [timeline, setTimeline] = useState<AlertTimelineEvent[]>([])
  const [timelineLoading, setTimelineLoading] = useState(false)
  const [busyID, setBusyID] = useState<string | null>(null)
  const [ruleDialog, setRuleDialog] = useState<{ open: boolean; rule?: AlertRule }>({ open: false })
  const [channelDialog, setChannelDialog] = useState<{ open: boolean; channel?: NotificationChannel }>({ open: false })

  const load = useCallback(async (signal?: AbortSignal, manual = false) => {
    if (manual) setRefreshing(true)
    try {
      const [incidentPage, nextRules, nextChannels, nextDeliveries] = await Promise.all([
        getAlertIncidents({ status: 'all', limit: 200 }, signal),
        getAlertRules(signal),
        getNotificationChannels(signal),
        getNotificationDeliveries(signal),
      ])
      setIncidents(incidentPage)
      setRules(nextRules)
      setChannels(nextChannels)
      setDeliveries(nextDeliveries)
      setError(null)
    } catch (requestError) {
      if (requestError instanceof DOMException && requestError.name === 'AbortError') return
      setError(requestError instanceof Error ? requestError.message : '无法加载告警中心')
    } finally {
      setLoading(false)
      if (manual) setRefreshing(false)
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [load, refreshEpoch])

  const filteredIncidents = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase()
    return incidents.items.filter((incident) => {
      if (statusFilter === 'active' && incident.status === 'resolved') return false
      if (statusFilter === 'resolved' && incident.status !== 'resolved') return false
      if (severityFilter && incident.severity !== severityFilter) return false
      if (!normalizedQuery) return true
      return [incident.title, incident.detail, incident.instanceName, incident.ruleName]
        .some((value) => value?.toLowerCase().includes(normalizedQuery))
    })
  }, [incidents.items, query, severityFilter, statusFilter])

  const openIncident = async (incident: AlertIncident) => {
    setSelectedIncident(incident)
    setTimeline([])
    setTimelineLoading(true)
    try {
      setTimeline(await getAlertTimeline(incident.id))
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '无法加载事件时间线')
    } finally {
      setTimelineLoading(false)
    }
  }

  const runIncidentAction = async (action: 'acknowledge' | 'silence-1h' | 'silence-24h' | 'resolve') => {
    if (!selectedIncident) return
    setBusyID(selectedIncident.id)
    setError(null)
    try {
      let updated: AlertIncident
      if (action === 'acknowledge') {
        updated = await acknowledgeAlertIncident(selectedIncident.id)
        setNotice('告警已确认')
      } else if (action === 'resolve') {
        updated = await resolveAlertIncident(selectedIncident.id)
        setNotice('告警已标记恢复；若条件仍成立，下一轮评估会重新触发')
      } else {
        const hours = action === 'silence-1h' ? 1 : 24
        updated = await silenceAlertIncident(selectedIncident.id, new Date(Date.now() + hours * 3_600_000).toISOString())
        setNotice(`告警已静默 ${hours} 小时`)
      }
      setSelectedIncident(updated)
      await Promise.all([load(undefined, true), openIncident(updated), onChanged()])
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '告警处置失败')
    } finally {
      setBusyID(null)
    }
  }

  const runEvaluation = async () => {
    setRefreshing(true)
    setError(null)
    try {
      const result = await evaluateAlerts()
      setNotice(result.changed.length ? `${result.changed.length} 个事件状态已更新` : '评估完成，告警状态无变化')
      await Promise.all([load(), onChanged()])
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '告警评估失败')
    } finally {
      setRefreshing(false)
    }
  }

  const toggleRule = async (rule: AlertRule) => {
    setBusyID(rule.id)
    try {
      await updateAlertRule(rule.id, { enabled: !rule.enabled })
      setNotice(`${rule.name} 已${rule.enabled ? '停用' : '启用'}`)
      await load()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '更新规则失败')
    } finally {
      setBusyID(null)
    }
  }

  const removeRule = async (rule: AlertRule) => {
    if (rule.builtin || !window.confirm(`删除规则“${rule.name}”？历史事件会保留。`)) return
    setBusyID(rule.id)
    try {
      await deleteAlertRule(rule.id)
      setNotice('规则已删除')
      await load()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '删除规则失败')
    } finally {
      setBusyID(null)
    }
  }

  const toggleChannel = async (channel: NotificationChannel) => {
    setBusyID(channel.id)
    try {
      await updateNotificationChannel(channel.id, { enabled: !channel.enabled })
      setNotice(`${channel.name} 已${channel.enabled ? '停用' : '启用'}`)
      await load()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '更新通知渠道失败')
    } finally {
      setBusyID(null)
    }
  }

  const sendTest = async (channel: NotificationChannel) => {
    setBusyID(channel.id)
    try {
      await testNotificationChannel(channel.id)
      setNotice(`测试通知已进入 ${channel.name} 的投递队列`)
      window.setTimeout(() => void load(), 2_500)
      await load()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '测试通知失败')
    } finally {
      setBusyID(null)
    }
  }

  const removeChannel = async (channel: NotificationChannel) => {
    if (!window.confirm(`删除通知渠道“${channel.name}”？`)) return
    setBusyID(channel.id)
    try {
      await deleteNotificationChannel(channel.id)
      setNotice('通知渠道已删除')
      await load()
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '删除通知渠道失败')
    } finally {
      setBusyID(null)
    }
  }

  return (
    <div className="event-workspace">
      <section className="layer-toolbar event-toolbar">
        <div className="segmented-control" role="tablist" aria-label="告警中心视图">
          <button type="button" role="tab" aria-selected={view === 'incidents'} className={view === 'incidents' ? 'active' : ''} onClick={() => setView('incidents')}>
            告警事件
          </button>
          <button type="button" role="tab" aria-selected={view === 'rules'} className={view === 'rules' ? 'active' : ''} onClick={() => setView('rules')}>
            规则
          </button>
          <button type="button" role="tab" aria-selected={view === 'notifications'} className={view === 'notifications' ? 'active' : ''} onClick={() => setView('notifications')}>
            通知
          </button>
        </div>
        <div className="event-toolbar-actions">
          {view === 'incidents' && canManage ? (
            <button className="secondary-button" type="button" onClick={() => void runEvaluation()} disabled={refreshing}>
              <RefreshCw size={16} className={refreshing ? 'spin' : undefined} />立即评估
            </button>
          ) : null}
          {view === 'rules' && canManage ? (
            <button className="primary-button" type="button" onClick={() => setRuleDialog({ open: true })}>
              <Plus size={16} />新建规则
            </button>
          ) : null}
          {view === 'notifications' && canManage ? (
            <button className="primary-button" type="button" onClick={() => setChannelDialog({ open: true })}>
              <Plus size={16} />添加渠道
            </button>
          ) : null}
        </div>
      </section>

      {notice ? <div className="success-banner" role="status">{notice}</div> : null}
      {error ? <div className="inline-warning" role="alert">{error}</div> : null}

      {loading ? <EventSkeleton /> : null}
      {!loading && view === 'incidents' ? (
        <IncidentWorkspace
          page={incidents}
          items={filteredIncidents}
          query={query}
          severity={severityFilter}
          status={statusFilter}
          onQuery={setQuery}
          onSeverity={setSeverityFilter}
          onStatus={setStatusFilter}
          onOpen={(incident) => void openIncident(incident)}
        />
      ) : null}
      {!loading && view === 'rules' ? (
        <RuleWorkspace
          rules={rules}
          busyID={busyID}
          canManage={canManage}
          onToggle={(rule) => void toggleRule(rule)}
          onEdit={(rule) => setRuleDialog({ open: true, rule })}
          onDelete={(rule) => void removeRule(rule)}
        />
      ) : null}
      {!loading && view === 'notifications' ? (
        <NotificationWorkspace
          channels={channels}
          deliveries={deliveries}
          busyID={busyID}
          canManage={canManage}
          onToggle={(channel) => void toggleChannel(channel)}
          onEdit={(channel) => setChannelDialog({ open: true, channel })}
          onTest={(channel) => void sendTest(channel)}
          onDelete={(channel) => void removeChannel(channel)}
        />
      ) : null}

      <IncidentDialog
        incident={selectedIncident}
        timeline={timeline}
        loading={timelineLoading}
        busy={busyID === selectedIncident?.id}
        canManage={canManage}
        onClose={() => setSelectedIncident(null)}
        onAction={(action) => void runIncidentAction(action)}
      />
      {canManage ? <RuleDialog
        open={ruleDialog.open}
        rule={ruleDialog.rule}
        instances={instances}
        onClose={() => setRuleDialog({ open: false })}
        onSaved={async (message) => {
          setRuleDialog({ open: false })
          setNotice(message)
          await load()
        }}
      /> : null}
      {canManage ? <ChannelDialog
        open={channelDialog.open}
        channel={channelDialog.channel}
        onClose={() => setChannelDialog({ open: false })}
        onSaved={async (message) => {
          setChannelDialog({ open: false })
          setNotice(message)
          await load()
        }}
      /> : null}
    </div>
  )
}

function IncidentWorkspace({
  page,
  items,
  query,
  severity,
  status,
  onQuery,
  onSeverity,
  onStatus,
  onOpen,
}: {
  page: AlertIncidentPage
  items: AlertIncident[]
  query: string
  severity: '' | AlertSeverity
  status: 'all' | 'active' | 'resolved'
  onQuery: (value: string) => void
  onSeverity: (value: '' | AlertSeverity) => void
  onStatus: (value: 'all' | 'active' | 'resolved') => void
  onOpen: (incident: AlertIncident) => void
}) {
  const { summary } = page
  return (
    <>
      <section className="event-kpi-grid" aria-label="告警摘要">
        <div><span className="kpi-icon critical"><ShieldAlert size={18} /></span><strong>{summary.active}</strong><small>待处理</small></div>
        <div><span className="kpi-icon critical"><AlertTriangle size={18} /></span><strong>{summary.critical}</strong><small>严重</small></div>
        <div><span className="kpi-icon warning"><BellRing size={18} /></span><strong>{summary.warning}</strong><small>警告</small></div>
        <div><span className="kpi-icon muted"><VolumeX size={18} /></span><strong>{summary.silenced}</strong><small>静默中</small></div>
        <div><span className="kpi-icon healthy"><CheckCircle2 size={18} /></span><strong>{summary.resolved}</strong><small>历史恢复</small></div>
      </section>

      <section className="panel alert-list-panel">
        <div className="alert-filterbar">
          <div className="segmented-control compact" aria-label="事件状态">
            <button type="button" className={status === 'active' ? 'active' : ''} onClick={() => onStatus('active')}>待处理</button>
            <button type="button" className={status === 'resolved' ? 'active' : ''} onClick={() => onStatus('resolved')}>已恢复</button>
            <button type="button" className={status === 'all' ? 'active' : ''} onClick={() => onStatus('all')}>全部</button>
          </div>
          <label className="compact-field">
            <span>级别</span>
            <select value={severity} onChange={(event) => onSeverity(event.target.value as '' | AlertSeverity)}>
              <option value="">全部</option>
              <option value="critical">严重</option>
              <option value="warning">警告</option>
              <option value="info">信息</option>
            </select>
          </label>
          <label className="event-search">
            <span className="sr-only">搜索告警</span>
            <input value={query} onChange={(event) => onQuery(event.target.value)} placeholder="搜索标题、实例或规则" />
          </label>
          <span className="event-result-count">{items.length} 条</span>
        </div>
        {items.length === 0 ? (
          <div className="empty-state event-empty"><CheckCircle2 size={24} /><strong>当前筛选下没有告警</strong><span>系统会在后台持续评估规则</span></div>
        ) : (
          <div className="alert-incident-list">
            {items.map((incident) => (
              <button className="alert-incident-row" type="button" key={incident.id} onClick={() => onOpen(incident)}>
                <span className={`alert-severity-marker severity-${incident.severity}`} />
                <span className="alert-incident-main">
                  <span className="alert-title-line">
                    <strong>{incident.title}</strong>
                    <span className={`incident-status status-${incident.status}`}>{incidentStatusLabel(incident.status)}</span>
                  </span>
                  <span>{incident.detail}</span>
                </span>
                <span className="alert-incident-meta">
                  <small>{incident.ruleName}</small>
                  <time dateTime={incident.lastTriggeredAt}>{formatDateTime(incident.lastTriggeredAt)}</time>
                </span>
                <ChevronRight size={17} />
              </button>
            ))}
          </div>
        )}
      </section>
    </>
  )
}

function RuleWorkspace({ rules, busyID, canManage, onToggle, onEdit, onDelete }: {
  rules: AlertRule[]
  busyID: string | null
  canManage: boolean
  onToggle: (rule: AlertRule) => void
  onEdit: (rule: AlertRule) => void
  onDelete: (rule: AlertRule) => void
}) {
  return (
    <section className="panel alert-rules-panel">
      <div className="section-heading">
        <div><h2>告警规则</h2><p>系统每 30 秒评估一次；预算规则在设置阈值后启用</p></div>
        <span className="section-count">{rules.filter((rule) => rule.enabled).length}/{rules.length}</span>
      </div>
      <div className="alert-rule-list">
        {rules.map((rule) => (
          <article className="alert-rule-row" key={rule.id}>
            <span className={`rule-type-icon severity-${rule.severity}`}><RuleIcon type={rule.type} /></span>
            <div className="rule-main">
              <div><strong>{rule.name}</strong>{rule.builtin ? <span className="builtin-label">内置</span> : null}</div>
              <p>{ruleDescription(rule)}</p>
              <small>{rule.instanceName || '全部实例'} · {ruleThresholdLabel(rule)}</small>
            </div>
            {canManage ? <label className="switch-control" title={rule.enabled ? '停用规则' : '启用规则'}>
              <input type="checkbox" checked={rule.enabled} disabled={busyID === rule.id} onChange={() => onToggle(rule)} />
              <span />
            </label> : null}
            {canManage ? <button className="icon-button" type="button" title="编辑规则" aria-label={`编辑 ${rule.name}`} onClick={() => onEdit(rule)}><Edit3 size={16} /></button> : null}
            {canManage && !rule.builtin ? <button className="icon-button danger-icon" type="button" title="删除规则" aria-label={`删除 ${rule.name}`} onClick={() => onDelete(rule)}><Trash2 size={16} /></button> : null}
          </article>
        ))}
      </div>
    </section>
  )
}

function NotificationWorkspace({ channels, deliveries, busyID, canManage, onToggle, onEdit, onTest, onDelete }: {
  channels: NotificationChannel[]
  deliveries: NotificationDelivery[]
  busyID: string | null
  canManage: boolean
  onToggle: (channel: NotificationChannel) => void
  onEdit: (channel: NotificationChannel) => void
  onTest: (channel: NotificationChannel) => void
  onDelete: (channel: NotificationChannel) => void
}) {
  return (
    <div className="notification-stack">
      <section className="panel notification-channel-panel">
        <div className="section-heading">
          <div><h2>通知渠道</h2><p>事件触发和恢复时自动投递；配置内容已加密保存</p></div>
          <span className="section-count">{channels.filter((channel) => channel.enabled).length}</span>
        </div>
        {channels.length === 0 ? (
          <div className="empty-state"><BellRing size={23} /><strong>尚未配置通知渠道</strong><span>可接入 Webhook、Telegram 或 SMTP 邮件</span></div>
        ) : (
          <div className="notification-channel-list">
            {channels.map((channel) => (
              <article className="notification-channel-row" key={channel.id}>
                <span className="channel-icon"><ChannelIcon type={channel.type} /></span>
                <div><strong>{channel.name}</strong><p>{channel.target}</p><small>{channelTypeLabel(channel.type)} · {channel.configured ? '配置已加密' : '未配置'}</small></div>
                {canManage ? <label className="switch-control" title={channel.enabled ? '停用渠道' : '启用渠道'}>
                  <input type="checkbox" checked={channel.enabled} disabled={busyID === channel.id} onChange={() => onToggle(channel)} /><span />
                </label> : null}
                {canManage ? <button className="secondary-button compact-button" type="button" disabled={busyID === channel.id || !channel.enabled} onClick={() => onTest(channel)}><Send size={15} />测试</button> : null}
                {canManage ? <button className="icon-button" type="button" title="编辑通知渠道" aria-label={`编辑 ${channel.name}`} onClick={() => onEdit(channel)}><Edit3 size={16} /></button> : null}
                {canManage ? <button className="icon-button danger-icon" type="button" title="删除通知渠道" aria-label={`删除 ${channel.name}`} onClick={() => onDelete(channel)}><Trash2 size={16} /></button> : null}
              </article>
            ))}
          </div>
        )}
      </section>

      <section className="panel delivery-history-panel">
        <div className="section-heading">
          <div><h2>投递历史</h2><p>最多重试 3 次，不保留远端响应正文</p></div>
          <span className="section-count">{deliveries.length}</span>
        </div>
        {deliveries.length === 0 ? (
          <div className="empty-state compact-empty"><Send size={21} /><strong>暂无投递记录</strong></div>
        ) : (
          <div className="delivery-list">
            {deliveries.map((delivery) => (
              <article className="delivery-row" key={delivery.id}>
                <span className={`delivery-state state-${delivery.status}`}>{deliveryStatusLabel(delivery.status)}</span>
                <div><strong>{delivery.channelName}</strong><small>{deliveryEventLabel(delivery.eventType)} · 第 {delivery.attemptCount} 次</small></div>
                <time dateTime={delivery.updatedAt}>{formatDateTime(delivery.updatedAt)}</time>
                <span className="delivery-code">{delivery.errorCode || (delivery.responseStatus ? `HTTP ${delivery.responseStatus}` : '')}</span>
              </article>
            ))}
          </div>
        )}
      </section>
    </div>
  )
}

function IncidentDialog({ incident, timeline, loading, busy, canManage, onClose, onAction }: {
  incident: AlertIncident | null
  timeline: AlertTimelineEvent[]
  loading: boolean
  busy: boolean
  canManage: boolean
  onClose: () => void
  onAction: (action: 'acknowledge' | 'silence-1h' | 'silence-24h' | 'resolve') => void
}) {
  if (!incident) return null
  const active = incident.status !== 'resolved'
  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.currentTarget === event.target) onClose() }}>
      <section className="dialog incident-dialog" role="dialog" aria-modal="true" aria-labelledby="incident-dialog-title">
        <header className="dialog-header">
          <div><span className={`incident-eyebrow severity-${incident.severity}`}>{severityLabel(incident.severity)} · {incidentStatusLabel(incident.status)}</span><h2 id="incident-dialog-title">{incident.title}</h2><p>{incident.detail}</p></div>
          <button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭"><X size={18} /></button>
        </header>
        <div className="incident-facts">
          <div><span>规则</span><strong>{incident.ruleName}</strong></div>
          <div><span>实例</span><strong>{incident.instanceName || '全局'}</strong></div>
          <div><span>首次触发</span><strong>{formatDateTime(incident.firstTriggeredAt)}</strong></div>
          <div><span>重复次数</span><strong>{incident.occurrenceCount}</strong></div>
        </div>
        {active && canManage ? (
          <div className="incident-actions">
            <button className="secondary-button" type="button" disabled={busy || incident.status === 'acknowledged'} onClick={() => onAction('acknowledge')}><Check size={16} />确认</button>
            <button className="secondary-button" type="button" disabled={busy} onClick={() => onAction('silence-1h')}><VolumeX size={16} />静默 1 小时</button>
            <button className="secondary-button" type="button" disabled={busy} onClick={() => onAction('silence-24h')}><Clock3 size={16} />静默 24 小时</button>
            <button className="secondary-button resolve-button" type="button" disabled={busy} onClick={() => onAction('resolve')}>{busy ? <LoaderCircle size={16} className="spin" /> : <CheckCircle2 size={16} />}标记恢复</button>
          </div>
        ) : null}
        <section className="incident-timeline-section">
          <div className="section-heading"><div><h3>事件时间线</h3><p>触发、处置、恢复和通知投递</p></div></div>
          {loading ? <div className="timeline-loading"><LoaderCircle size={18} className="spin" />加载时间线</div> : (
            <div className="incident-timeline">
              {timeline.map((event) => (
                <article key={event.id}><span className={`timeline-dot event-${event.type}`} /><div><strong>{timelineTypeLabel(event.type)}</strong><p>{event.message}</p><small>{event.actor} · {formatDateTime(event.occurredAt)}</small></div></article>
              ))}
            </div>
          )}
        </section>
      </section>
    </div>
  )
}

function RuleDialog({ open, rule, instances, onClose, onSaved }: {
  open: boolean
  rule?: AlertRule
  instances: Instance[]
  onClose: () => void
  onSaved: (message: string) => void | Promise<void>
}) {
  const [type, setType] = useState<AlertRuleType>('instance_down')
  const [name, setName] = useState('实例离线')
  const [severity, setSeverity] = useState<AlertSeverity>('critical')
  const [enabled, setEnabled] = useState(true)
  const [instanceId, setInstanceId] = useState('')
  const [stream, setStream] = useState<'' | 'health' | 'resources' | 'usage' | 'requests'>('')
  const [resourceKind, setResourceKind] = useState('')
  const [metric, setMetric] = useState<'requests' | 'attempts' | 'errors' | 'total_tokens'>('requests')
  const [threshold, setThreshold] = useState(1)
  const [windowHours, setWindowHours] = useState(24)
  const [failures, setFailures] = useState(3)
  const [staleMinutes, setStaleMinutes] = useState(15)
  const [submitting, setSubmitting] = useState(false)
  const [formError, setFormError] = useState<string | null>(null)

  useEffect(() => {
    if (!open) return
    const selectedType = rule?.type || 'instance_down'
    setType(selectedType)
    setName(rule?.name || defaultRuleName(selectedType))
    setSeverity(rule?.severity || (selectedType === 'instance_down' ? 'critical' : 'warning'))
    setEnabled(rule?.enabled ?? true)
    setInstanceId(rule?.instanceId || '')
    setStream(rule?.stream || '')
    setResourceKind(rule?.resourceKind || '')
    setMetric(rule?.metric || 'requests')
    setThreshold(rule?.threshold || (selectedType === 'cost_budget' ? 100 : selectedType === 'usage_threshold' ? 1_000_000 : 1))
    setWindowHours((rule?.windowSeconds || (selectedType === 'cost_budget' ? 2_592_000 : 86_400)) / 3600)
    setFailures(rule?.consecutiveFailures || 3)
    setStaleMinutes((rule?.staleAfterSeconds || 900) / 60)
    setFormError(null)
  }, [open, rule])

  if (!open) return null

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setSubmitting(true)
    setFormError(null)
    const input: AlertRuleInput = {
      name: name.trim(), type, severity, enabled, instanceId,
      stream: type === 'collector_stale' || type === 'collection_failures' ? stream : '',
      resourceKind: type === 'resource_unavailable' ? resourceKind : '',
      metric: type === 'usage_threshold' ? metric : undefined,
      threshold: type === 'resource_unavailable' || type === 'usage_threshold' || type === 'cost_budget' ? threshold : undefined,
      windowSeconds: type === 'usage_threshold' || type === 'cost_budget' ? Math.round(windowHours * 3600) : undefined,
      consecutiveFailures: type === 'collection_failures' ? failures : undefined,
      staleAfterSeconds: type === 'collector_stale' ? Math.round(staleMinutes * 60) : undefined,
    }
    try {
      if (rule) {
        const { type: _type, ...update } = input
        await updateAlertRule(rule.id, update)
        await onSaved('规则已更新')
      } else {
        await createAlertRule(input)
        await onSaved('规则已创建')
      }
    } catch (requestError) {
      setFormError(requestError instanceof Error ? requestError.message : '保存规则失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.currentTarget === event.target) onClose() }}>
      <section className="dialog alert-config-dialog" role="dialog" aria-modal="true" aria-labelledby="rule-dialog-title">
        <header className="dialog-header"><div><h2 id="rule-dialog-title">{rule ? '编辑规则' : '新建规则'}</h2><p>同一规则和作用域的活动告警会自动去重</p></div><button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭"><X size={18} /></button></header>
        <form className="instance-form" onSubmit={submit}>
          <div className="form-grid">
            <label className="form-field"><span>规则类型</span><select value={type} disabled={Boolean(rule)} onChange={(event) => { const next = event.target.value as AlertRuleType; setType(next); setName(defaultRuleName(next)); setSeverity(next === 'instance_down' || next === 'collection_failures' || next === 'cost_budget' ? 'critical' : 'warning') }}><RuleTypeOptions /></select></label>
            <label className="form-field"><span>规则名称</span><input required value={name} onChange={(event) => setName(event.target.value)} /></label>
            <label className="form-field"><span>严重度</span><select value={severity} onChange={(event) => setSeverity(event.target.value as AlertSeverity)}><option value="critical">严重</option><option value="warning">警告</option><option value="info">信息</option></select></label>
            <label className="form-field"><span>实例范围</span><select value={instanceId} onChange={(event) => setInstanceId(event.target.value)}><option value="">全部实例</option>{instances.map((instance) => <option key={instance.id} value={instance.id}>{instance.name}</option>)}</select></label>
            {(type === 'collector_stale' || type === 'collection_failures') ? <label className="form-field"><span>采集流</span><select value={stream} onChange={(event) => setStream(event.target.value as typeof stream)}><option value="">全部采集流</option><option value="health">健康</option><option value="resources">资源</option><option value="usage">用量</option><option value="requests">请求</option></select></label> : null}
            {type === 'collector_stale' ? <label className="form-field"><span>陈旧阈值（分钟）</span><input type="number" min="1" max="43200" required value={staleMinutes} onChange={(event) => setStaleMinutes(Number(event.target.value))} /></label> : null}
            {type === 'collection_failures' ? <label className="form-field"><span>连续失败次数</span><input type="number" min="1" max="100" required value={failures} onChange={(event) => setFailures(Number(event.target.value))} /></label> : null}
            {type === 'resource_unavailable' ? <><label className="form-field"><span>资源类型</span><select value={resourceKind} onChange={(event) => setResourceKind(event.target.value)}><option value="">全部类型</option><option value="account">账号</option><option value="channel">渠道</option><option value="auth_file">认证文件</option></select></label><label className="form-field"><span>不可用数量阈值</span><input type="number" min="1" required value={threshold} onChange={(event) => setThreshold(Number(event.target.value))} /></label></> : null}
            {type === 'usage_threshold' ? <><label className="form-field"><span>用量指标</span><select value={metric} onChange={(event) => setMetric(event.target.value as typeof metric)}><option value="requests">边缘请求</option><option value="attempts">上游尝试</option><option value="errors">错误数</option><option value="total_tokens">Token</option></select></label><label className="form-field"><span>阈值</span><input type="number" min="1" required value={threshold} onChange={(event) => setThreshold(Number(event.target.value))} /></label></> : null}
            {type === 'cost_budget' ? <label className="form-field"><span>成本预算（USD）</span><input type="number" min="0.01" step="0.01" required value={threshold} onChange={(event) => setThreshold(Number(event.target.value))} /></label> : null}
            {(type === 'usage_threshold' || type === 'cost_budget') ? <label className="form-field"><span>统计窗口（小时）</span><input type="number" min="1" max="8760" required value={windowHours} onChange={(event) => setWindowHours(Number(event.target.value))} /></label> : null}
          </div>
          <label className="check-field"><input type="checkbox" checked={enabled} onChange={(event) => setEnabled(event.target.checked)} /><span><strong>启用规则</strong><small>保存后进入下一轮后台评估</small></span></label>
          {formError ? <div className="form-error">{formError}</div> : null}
          <footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose}>取消</button><button className="primary-button" type="submit" disabled={submitting}>{submitting ? <LoaderCircle size={17} className="spin" /> : null}保存规则</button></footer>
        </form>
      </section>
    </div>
  )
}

function ChannelDialog({ open, channel, onClose, onSaved }: {
  open: boolean
  channel?: NotificationChannel
  onClose: () => void
  onSaved: (message: string) => void | Promise<void>
}) {
  const [type, setType] = useState<NotificationChannel['type']>('webhook')
  const [name, setName] = useState('Webhook')
  const [enabled, setEnabled] = useState(true)
  const [replaceConfig, setReplaceConfig] = useState(true)
  const [values, setValues] = useState<Record<string, string>>({ encryption: 'starttls', smtpPort: '587' })
  const [submitting, setSubmitting] = useState(false)
  const [formError, setFormError] = useState<string | null>(null)

  useEffect(() => {
    if (!open) return
    setType(channel?.type || 'webhook')
    setName(channel?.name || channelTypeLabel(channel?.type || 'webhook'))
    setEnabled(channel?.enabled ?? true)
    setReplaceConfig(!channel)
    setValues({ encryption: 'starttls', smtpPort: '587' })
    setFormError(null)
  }, [channel, open])

  if (!open) return null

  const setValue = (key: string, value: string) => setValues((current) => ({ ...current, [key]: value }))
  const buildConfig = (): Record<string, unknown> => {
    if (type === 'webhook') return { url: values.url || '', secret: values.secret || '' }
    if (type === 'telegram') return { botToken: values.botToken || '', chatId: values.chatId || '' }
    return {
      smtpHost: values.smtpHost || '', smtpPort: Number(values.smtpPort || 587), encryption: values.encryption || 'starttls',
      username: values.username || '', password: values.password || '', from: values.from || '',
      to: (values.to || '').split(',').map((value) => value.trim()).filter(Boolean),
    }
  }
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setSubmitting(true)
    setFormError(null)
    try {
      if (channel) {
        await updateNotificationChannel(channel.id, { name: name.trim(), enabled, ...(replaceConfig ? { config: buildConfig() } : {}) })
        await onSaved('通知渠道已更新')
      } else {
        const input: NotificationChannelInput = { name: name.trim(), type, enabled, config: buildConfig() }
        await createNotificationChannel(input)
        await onSaved('通知渠道已创建')
      }
    } catch (requestError) {
      setFormError(requestError instanceof Error ? requestError.message : '保存通知渠道失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.currentTarget === event.target) onClose() }}>
      <section className="dialog alert-config-dialog" role="dialog" aria-modal="true" aria-labelledby="channel-dialog-title">
        <header className="dialog-header"><div><h2 id="channel-dialog-title">{channel ? '编辑通知渠道' : '添加通知渠道'}</h2><p>连接配置使用主密钥加密，列表仅显示脱敏目标</p></div><button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭"><X size={18} /></button></header>
        <form className="instance-form" onSubmit={submit}>
          <div className="form-grid">
            <label className="form-field"><span>渠道类型</span><select value={type} disabled={Boolean(channel)} onChange={(event) => { const next = event.target.value as NotificationChannel['type']; setType(next); setName(channelTypeLabel(next)) }}><option value="webhook">Webhook</option><option value="telegram">Telegram</option><option value="email">SMTP 邮件</option></select></label>
            <label className="form-field"><span>渠道名称</span><input required value={name} onChange={(event) => setName(event.target.value)} /></label>
          </div>
          {channel ? <label className="check-field"><input type="checkbox" checked={replaceConfig} onChange={(event) => setReplaceConfig(event.target.checked)} /><span><strong>重新配置连接信息</strong><small>开启后需要完整填写，不会回显已有密钥</small></span></label> : null}
          {replaceConfig ? (
            <div className="credential-section notification-config-fields">
              {type === 'webhook' ? <div className="form-grid"><label className="form-field"><span>Webhook URL</span><input type="url" required value={values.url || ''} onChange={(event) => setValue('url', event.target.value)} placeholder="https://hooks.example.com/relayctl" /></label><label className="form-field"><span>HMAC Secret（可选）</span><input type="password" autoComplete="off" value={values.secret || ''} onChange={(event) => setValue('secret', event.target.value)} /></label></div> : null}
              {type === 'telegram' ? <div className="form-grid"><label className="form-field"><span>Bot Token</span><input type="password" required autoComplete="off" value={values.botToken || ''} onChange={(event) => setValue('botToken', event.target.value)} /></label><label className="form-field"><span>Chat ID</span><input required value={values.chatId || ''} onChange={(event) => setValue('chatId', event.target.value)} /></label></div> : null}
              {type === 'email' ? <div className="form-grid"><label className="form-field"><span>SMTP Host</span><input required value={values.smtpHost || ''} onChange={(event) => setValue('smtpHost', event.target.value)} /></label><label className="form-field"><span>端口</span><input type="number" min="1" max="65535" required value={values.smtpPort || '587'} onChange={(event) => setValue('smtpPort', event.target.value)} /></label><label className="form-field"><span>加密</span><select value={values.encryption || 'starttls'} onChange={(event) => setValue('encryption', event.target.value)}><option value="starttls">STARTTLS</option><option value="tls">TLS</option><option value="none">无</option></select></label><label className="form-field"><span>用户名（可选）</span><input value={values.username || ''} onChange={(event) => setValue('username', event.target.value)} /></label><label className="form-field"><span>密码（可选）</span><input type="password" autoComplete="off" value={values.password || ''} onChange={(event) => setValue('password', event.target.value)} /></label><label className="form-field"><span>发件人</span><input type="email" required value={values.from || ''} onChange={(event) => setValue('from', event.target.value)} /></label><label className="form-field form-field-wide"><span>收件人（逗号分隔）</span><input required value={values.to || ''} onChange={(event) => setValue('to', event.target.value)} /></label></div> : null}
            </div>
          ) : null}
          <label className="check-field"><input type="checkbox" checked={enabled} onChange={(event) => setEnabled(event.target.checked)} /><span><strong>启用渠道</strong><small>触发和恢复事件会自动加入投递队列</small></span></label>
          {formError ? <div className="form-error">{formError}</div> : null}
          <footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose}>取消</button><button className="primary-button" type="submit" disabled={submitting}>{submitting ? <LoaderCircle size={17} className="spin" /> : null}保存渠道</button></footer>
        </form>
      </section>
    </div>
  )
}

function EventSkeleton() {
  return <div className="event-skeleton" aria-label="正在加载告警中心"><div className="skeleton skeleton-metric" /><div className="skeleton skeleton-metric" /><div className="skeleton skeleton-metric" /><div className="skeleton skeleton-chart" /></div>
}

function RuleTypeOptions() {
  return <><option value="instance_down">实例离线</option><option value="collector_stale">采集陈旧</option><option value="resource_unavailable">资源不可用</option><option value="collection_failures">连续采集失败</option><option value="usage_threshold">用量阈值</option><option value="cost_budget">成本预算</option></>
}

function RuleIcon({ type }: { type: AlertRuleType }) {
  if (type === 'cost_budget' || type === 'usage_threshold') return <BellRing size={17} />
  if (type === 'collector_stale') return <Clock3 size={17} />
  return <AlertTriangle size={17} />
}

function ChannelIcon({ type }: { type: NotificationChannel['type'] }) {
  if (type === 'email') return <Mail size={18} />
  if (type === 'webhook') return <Webhook size={18} />
  return <Send size={18} />
}

function defaultRuleName(type: AlertRuleType) {
  return ({ instance_down: '实例离线', collector_stale: '采集数据陈旧', resource_unavailable: '资源不可用', collection_failures: '连续采集失败', usage_threshold: '用量阈值', cost_budget: '成本预算' } satisfies Record<AlertRuleType, string>)[type]
}

function ruleDescription(rule: AlertRule) {
  return ({ instance_down: '实例健康状态变为不可用时触发', collector_stale: '采集流长时间没有成功数据时触发', resource_unavailable: '按实例和资源类型聚合，避免逐资源告警风暴', collection_failures: '采集流连续失败达到指定次数时触发', usage_threshold: '滚动窗口内的请求、尝试、错误或 Token 超限', cost_budget: '滚动窗口内的预估美元成本超过预算' } satisfies Record<AlertRuleType, string>)[rule.type]
}

function ruleThresholdLabel(rule: AlertRule) {
  if (rule.type === 'instance_down') return '状态为 down 时触发'
  if (rule.type === 'collector_stale') return `${Math.round(rule.staleAfterSeconds / 60)} 分钟未成功`
  if (rule.type === 'collection_failures') return `连续 ${rule.consecutiveFailures} 次失败`
  if (rule.type === 'resource_unavailable') return `${rule.threshold} 个不可用资源`
  if (rule.type === 'cost_budget') return `$${rule.threshold.toFixed(2)} / ${Math.round(rule.windowSeconds / 86400)} 天`
  return `${rule.threshold.toLocaleString()} ${rule.metric || ''} / ${Math.round(rule.windowSeconds / 3600)} 小时`
}

function incidentStatusLabel(status: AlertIncident['status']) {
  return ({ open: '待处理', acknowledged: '已确认', silenced: '已静默', resolved: '已恢复' } satisfies Record<AlertIncident['status'], string>)[status]
}

function severityLabel(severity: AlertSeverity) {
  return ({ critical: '严重', warning: '警告', info: '信息' } satisfies Record<AlertSeverity, string>)[severity]
}

function timelineTypeLabel(type: string) {
  return ({ opened: '告警触发', repeated: '条件持续', acknowledged: '已确认', silenced: '已静默', unsilenced: '静默结束', resolved: '告警恢复', notification_delivered: '通知送达', notification_failed: '通知失败' } as Record<string, string>)[type] || type
}

function channelTypeLabel(type: NotificationChannel['type']) {
  return ({ webhook: 'Webhook', telegram: 'Telegram', email: 'SMTP 邮件' } satisfies Record<NotificationChannel['type'], string>)[type]
}

function deliveryStatusLabel(status: NotificationDelivery['status']) {
  return ({ pending: '等待', sending: '投递中', delivered: '已送达', failed: '失败' } satisfies Record<NotificationDelivery['status'], string>)[status]
}

function deliveryEventLabel(event: NotificationDelivery['eventType']) {
  return ({ opened: '告警触发', resolved: '告警恢复', test: '测试通知' } satisfies Record<NotificationDelivery['eventType'], string>)[event]
}
