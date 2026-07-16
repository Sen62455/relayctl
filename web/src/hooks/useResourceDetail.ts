import { useCallback, useEffect, useState } from 'react'
import { getResourceDetail } from '../api'
import type { ResourceDetail } from '../types'

export function useResourceDetail(resourceId: string | null, refreshEpoch: number) {
  const [result, setResult] = useState<{ id: string; data: ResourceDetail } | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [retryEpoch, setRetryEpoch] = useState(0)

  useEffect(() => {
    if (!resourceId) {
      setLoading(false)
      setError(null)
      return
    }

    const controller = new AbortController()
    let active = true
    setLoading(true)
    setError(null)

    void getResourceDetail(resourceId, controller.signal)
      .then((data) => {
        if (!active) return
        setResult({ id: resourceId, data })
      })
      .catch((requestError: unknown) => {
        if (!active || (requestError instanceof DOMException && requestError.name === 'AbortError')) return
        setError(requestError instanceof Error ? requestError.message : '无法加载资源详情')
      })
      .finally(() => {
        if (active) setLoading(false)
      })

    return () => {
      active = false
      controller.abort()
    }
  }, [refreshEpoch, resourceId, retryEpoch])

  const retry = useCallback(() => setRetryEpoch((value) => value + 1), [])

  return {
    detail: result?.id === resourceId ? result.data : null,
    loading,
    error,
    retry,
  }
}
