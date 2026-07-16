import { AlertTriangle, CheckCircle2, Info, VolumeX } from 'lucide-react'
import { formatDateTime } from '../lib/format'
import type { AlertIncident } from '../types'

export function IncidentList({ incidents, compact = false }: { incidents: AlertIncident[]; compact?: boolean }) {
	const safeIncidents = incidents ?? []
	const visible = compact ? safeIncidents.slice(0, 3) : safeIncidents
  return (
    <section className={`panel incident-panel ${compact ? 'compact' : ''}`}>
      <div className="section-heading">
        <div>
          <h2>待处理告警</h2>
          <p>按严重度和最近触发时间排序</p>
        </div>
		<span className="section-count">{safeIncidents.length}</span>
      </div>
      {visible.length === 0 ? (
        <div className="empty-state">
          <CheckCircle2 size={22} />
          <strong>暂无事件</strong>
          <span>当前没有需要处置的告警</span>
        </div>
      ) : (
        <div className="incident-list">
          {visible.map((incident) => {
            const Icon = incident.status === 'silenced'
              ? VolumeX
              : incident.severity === 'info'
                ? Info
                : AlertTriangle
            return (
              <article className="incident-row" key={incident.id}>
                <span className={`incident-icon severity-${incident.severity}`}>
                  <Icon size={16} />
                </span>
                <div>
                  <div className="incident-title-line">
                    <strong>{incident.title}</strong>
                    <span className={`incident-status status-${incident.status}`}>{incidentStatusCopy(incident.status)}</span>
                  </div>
                  <p>{incident.detail}</p>
                  <time dateTime={incident.lastTriggeredAt}>{formatDateTime(incident.lastTriggeredAt)}</time>
                </div>
              </article>
            )
          })}
        </div>
      )}
    </section>
  )
}

function incidentStatusCopy(status: AlertIncident['status']) {
  switch (status) {
    case 'acknowledged': return '已确认'
    case 'silenced': return '已静默'
    case 'resolved': return '已恢复'
    default: return '待处理'
  }
}
