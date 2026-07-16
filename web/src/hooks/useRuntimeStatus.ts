import { useCallback, useEffect, useState } from 'react'
import { getRuntimeStatus } from '../api'
import type { RuntimeStatus } from '../types'

export function useRuntimeStatus() {
  const [runtime, setRuntime] = useState<RuntimeStatus | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const load = useCallback(async (signal?: AbortSignal, manual = false) => {
    if (manual) setRefreshing(true)
    try {
      const data = await getRuntimeStatus(signal)
      setRuntime(data)
      setError(null)
    } catch (requestError) {
      if (requestError instanceof DOMException && requestError.name === 'AbortError') return
      setRuntime(null)
      setError(requestError instanceof Error ? requestError.message : '无法读取运行状态')
    } finally {
      if (manual) setRefreshing(false)
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [load])

  const refresh = useCallback(() => load(undefined, true), [load])

  return { runtime, refreshing, error, refresh }
}
