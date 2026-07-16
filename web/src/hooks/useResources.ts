import { useEffect, useMemo, useState } from 'react'
import { getResources } from '../api'
import type { ResourceQuery } from '../api'
import type { ResourcePage } from '../types'

export function useResources(refreshEpoch: number, query: ResourceQuery) {
  const queryKey = useMemo(() => JSON.stringify(query), [query])
  const [result, setResult] = useState<{ key: string; data: ResourcePage } | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    void getResources(query, controller.signal)
      .then((data) => {
        setResult({ key: queryKey, data })
        setError(null)
      })
      .catch((requestError: unknown) => {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        setError(requestError instanceof Error ? requestError.message : '无法加载资源清单')
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [query, queryKey, refreshEpoch])

  return {
    resources: result?.key === queryKey ? result.data : null,
    loading,
    error,
  }
}
