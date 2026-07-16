import { useCallback, useEffect, useState } from 'react'
import { getOverview } from '../api'
import type { DashboardOverview } from '../types'

export function useOverview(enabled = true) {
  const [overview, setOverview] = useState<DashboardOverview | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const load = useCallback(async (signal?: AbortSignal, manual = false) => {
		if (!enabled) {
			setLoading(false)
			return
		}
    if (manual) setRefreshing(true)
    try {
      const data = await getOverview(signal)
      setOverview(data)
      setError(null)
    } catch (requestError) {
      if (requestError instanceof DOMException && requestError.name === 'AbortError') return
      setError(requestError instanceof Error ? requestError.message : '无法加载控制台数据')
    } finally {
      setLoading(false)
      if (manual) setRefreshing(false)
    }
	}, [enabled])

  useEffect(() => {
    const controller = new AbortController()
		if (enabled) void load(controller.signal)
		else setLoading(false)
    return () => controller.abort()
	}, [enabled, load])

  const refresh = useCallback(() => load(undefined, true), [load])

  return { overview, loading, refreshing, error, refresh }
}
