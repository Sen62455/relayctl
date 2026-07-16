import type { RuntimeStatus, StoreKind } from '../types'

const storeLabels: Record<StoreKind, string> = {
  memory: '内存',
  postgres: 'PostgreSQL',
}

const healthyStatuses = new Set(['ok', 'ready', 'healthy'])

export function formatStoreLabel(store: StoreKind) {
  return storeLabels[store]
}

export function isRuntimeHealthy(runtime: RuntimeStatus) {
  return healthyStatuses.has(runtime.status.toLowerCase())
}

export function formatRuntimeStatus(runtime: RuntimeStatus) {
  return isRuntimeHealthy(runtime) ? '运行中' : runtime.status
}

export function formatRuntimeSummary(runtime: RuntimeStatus) {
  const store = formatStoreLabel(runtime.store)
  if (runtime.store === 'postgres') return `${store} 持久化`
  return runtime.demoMode ? `${store}开发模式` : `${store}存储`
}
