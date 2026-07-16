import { useCallback, useEffect, useMemo, useState } from 'react'
import { getTopology } from '../api'
import type { TopologyReport } from '../types'

export function useTopology(refreshEpoch: number, rangeDays: number) {
  const range = useMemo(() => topologyRange(rangeDays), [rangeDays])
  const queryKey = `${range.from}\u0000${range.to}`
  const [result, setResult] = useState<{ key: string; data: TopologyReport } | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [localEpoch, setLocalEpoch] = useState(0)

  const reload = useCallback(() => setLocalEpoch((value) => value + 1), [])

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setRefreshing(true)
    void getTopology(range, controller.signal)
      .then((data) => {
        setResult({ key: queryKey, data })
        setError(null)
      })
      .catch((requestError: unknown) => {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        setError(requestError instanceof Error ? requestError.message : '无法加载拓扑归因数据')
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setLoading(false)
          setRefreshing(false)
        }
      })
    return () => controller.abort()
  }, [localEpoch, queryKey, range, refreshEpoch])

  return { report: result?.key === queryKey ? result.data : null, loading, refreshing, error, reload }
}

function topologyRange(days: number) {
  const boundedDays = Math.min(366, Math.max(1, Math.trunc(days)))
  const now = new Date()
  const to = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + 1))
  const from = new Date(to.getTime() - boundedDays * 24 * 60 * 60 * 1000)
  return { from: from.toISOString(), to: to.toISOString() }
}
