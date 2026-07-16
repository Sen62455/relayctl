import { useEffect, useMemo, useState } from 'react'
import { getUsage } from '../api'
import type { MeasurementLayer, UsageReport } from '../types'

export function useUsageReport(
  refreshEpoch: number,
  layer: MeasurementLayer,
  instanceId: string,
  rangeDays = 30,
) {
  const range = useMemo(() => usageRange(rangeDays), [rangeDays])
  const queryKey = `${layer}\u0000${instanceId}\u0000${range.from}\u0000${range.to}`
  const [result, setResult] = useState<{ key: string; data: UsageReport } | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    void getUsage({ layer, instanceId, from: range.from, to: range.to }, controller.signal)
      .then((data) => {
        setResult({ key: queryKey, data })
        setError(null)
      })
      .catch((requestError: unknown) => {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        setError(requestError instanceof Error ? requestError.message : '无法加载用量统计')
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [instanceId, layer, queryKey, range.from, range.to, refreshEpoch])

  return {
    report: result?.key === queryKey ? result.data : null,
    loading,
    error,
    range,
  }
}

function usageRange(days: number) {
  const boundedDays = Math.min(90, Math.max(1, Math.trunc(days)))
  const now = new Date()
  const to = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + 1))
  const from = new Date(to.getTime() - boundedDays * 24 * 60 * 60 * 1000)
  return { from: from.toISOString(), to: to.toISOString() }
}
