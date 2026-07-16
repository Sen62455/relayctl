import { AlertTriangle, Check, CircleHelp, X } from 'lucide-react'
import type { HealthStatus } from '../types'

const statusCopy: Record<HealthStatus, string> = {
  healthy: '正常',
  degraded: '降级',
  down: '不可用',
  unknown: '未检测',
}

export function StatusLabel({ status }: { status: HealthStatus }) {
  const Icon =
    status === 'healthy'
      ? Check
      : status === 'degraded'
        ? AlertTriangle
        : status === 'down'
          ? X
          : CircleHelp
  return (
    <span className={`status-label status-${status}`}>
      <Icon size={13} />
      {statusCopy[status]}
    </span>
  )
}
