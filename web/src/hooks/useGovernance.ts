import { useCallback, useEffect, useState } from 'react'
import { getGovernanceOverview } from '../api'
import type { GovernanceOverview } from '../types'

const activeChangeStatuses = new Set(['approved', 'scheduled', 'executing', 'rollback_pending'])

export function useGovernance(refreshEpoch: number) {
  const [overview, setOverview] = useState<GovernanceOverview | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [localEpoch, setLocalEpoch] = useState(0)
  const reload = useCallback(() => setLocalEpoch((value) => value + 1), [])

  useEffect(() => {
    const controller = new AbortController()
    let timer: number | undefined

    async function load() {
      setRefreshing(true)
      try {
        const data = await getGovernanceOverview(controller.signal)
        if (controller.signal.aborted) return
        setOverview(data)
        setError(null)
        const active = data.changes.some((change) => activeChangeStatuses.has(change.status))
        timer = window.setTimeout(() => void load(), active ? 2500 : 12000)
      } catch (requestError: unknown) {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        if (!controller.signal.aborted) {
          setError(requestError instanceof Error ? requestError.message : '无法加载配置治理数据')
          timer = window.setTimeout(() => void load(), 15000)
        }
      } finally {
        if (!controller.signal.aborted) {
          setLoading(false)
          setRefreshing(false)
        }
      }
    }

    void load()
    return () => {
      controller.abort()
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [localEpoch, refreshEpoch])

  return { overview, loading, refreshing, error, reload }
}
