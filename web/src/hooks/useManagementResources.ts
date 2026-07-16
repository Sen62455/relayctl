import { useCallback, useEffect, useState } from 'react'
import { getResources } from '../api'
import type { ExternalResource } from '../types'

const pageSize = 500

export function useManagementResources(refreshEpoch: number) {
  const [resources, setResources] = useState<ExternalResource[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [localEpoch, setLocalEpoch] = useState(0)
  const reload = useCallback(() => setLocalEpoch((value) => value + 1), [])

  useEffect(() => {
    const controller = new AbortController()

    async function loadAllResources() {
      setLoading(true)
      const collected: ExternalResource[] = []
      let offset = 0

      try {
        while (!controller.signal.aborted) {
          const page = await getResources(
            { limit: pageSize, offset, sort: 'displayName', direction: 'asc' },
            controller.signal,
          )
          collected.push(...page.items)
          const pagination = page.pagination
          if (!pagination?.hasMore || page.items.length === 0) break
          offset += page.items.length
        }
        if (!controller.signal.aborted) {
          setResources(collected)
          setError(null)
        }
      } catch (requestError: unknown) {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        if (!controller.signal.aborted) {
          setError(requestError instanceof Error ? requestError.message : '无法加载管理资源')
        }
      } finally {
        if (!controller.signal.aborted) setLoading(false)
      }
    }

    void loadAllResources()
    return () => controller.abort()
  }, [localEpoch, refreshEpoch])

  return { resources, loading, error, reload }
}
