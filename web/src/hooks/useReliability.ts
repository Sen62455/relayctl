import { useCallback, useEffect, useRef, useState } from 'react'
import { getReliability } from '../api'
import type { ReliabilityReport } from '../types'

export function useReliability(refreshEpoch: number, rangeHours: number, instanceId: string) {
  const [report, setReport] = useState<ReliabilityReport | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const requestId = useRef(0)

  const load = useCallback(async (background = false, signal?: AbortSignal) => {
    const currentRequest = ++requestId.current
    if (background) setRefreshing(true)
    else setLoading(true)
    setError(null)
    const to = new Date()
    const from = new Date(to.getTime() - rangeHours * 60 * 60 * 1000)
    try {
      const next = await getReliability({ instanceId, from: from.toISOString(), to: to.toISOString() }, signal)
      if (currentRequest === requestId.current) setReport(next)
    } catch (requestError) {
      if (signal?.aborted) return
      if (currentRequest === requestId.current) {
        setError(requestError instanceof Error ? requestError.message : '无法读取请求可靠性报告')
      }
    } finally {
      if (currentRequest === requestId.current) {
        setLoading(false)
        setRefreshing(false)
      }
    }
  }, [instanceId, rangeHours])

  useEffect(() => {
    const controller = new AbortController()
    void load(Boolean(report), controller.signal)
    return () => controller.abort()
    // report is intentionally excluded so a completed request does not trigger another load.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [load, refreshEpoch])

  return { report, loading, refreshing, error, reload: () => void load(true) }
}
