import type { HealthStatus } from '../types'

export function overallCopy(status: HealthStatus, total: number) {
  if (total === 0) return '尚未添加实例'
  if (status === 'healthy') return '全部系统运行正常'
  if (status === 'degraded') return '部分系统性能下降'
  if (status === 'down') return '检测到不可用实例'
  return '等待首次健康检查'
}
