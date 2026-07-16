import { useCallback, useEffect, useState } from 'react'
import { getUsageBreakdown } from '../api'
import type {
  MeasurementLayer,
  UsageBreakdownDimension,
  UsageBreakdownMetric,
  UsageBreakdownReport,
} from '../types'

export function useUsageBreakdown(
  refreshEpoch: number,
  enabled: boolean,
  layer: MeasurementLayer,
  instanceId: string,
  from: string,
  to: string,
  dimension: UsageBreakdownDimension,
  metric: UsageBreakdownMetric,
) {
  const queryKey = `${layer}\u0000${instanceId}\u0000${from}\u0000${to}\u0000${dimension}\u0000${metric}`
  const [result, setResult] = useState<{ key: string; data: UsageBreakdownReport } | null>(null)
  const [loading, setLoading] = useState(enabled)
  const [error, setError] = useState<string | null>(null)
  const [retryEpoch, setRetryEpoch] = useState(0)
  const retry = useCallback(() => setRetryEpoch((value) => value + 1), [])

  useEffect(() => {
    if (!enabled) {
      setLoading(false)
      setError(null)
      return
    }
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    void getUsageBreakdown(
      { layer, instanceId, from, to, dimension, metric, limit: 10 },
      controller.signal,
    )
      .then((data) => setResult({ key: queryKey, data }))
      .catch((requestError: unknown) => {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        setError(requestError instanceof Error ? requestError.message : '无法加载维度排行')
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [dimension, enabled, from, instanceId, layer, metric, queryKey, refreshEpoch, retryEpoch, to])

  return {
    report: enabled && result?.key === queryKey ? result.data : null,
    loading,
    error,
    retry,
  }
}
