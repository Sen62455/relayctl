import { useCallback, useEffect, useRef, useState } from 'react'
import { getManagementApprovals, getTenantOperations } from '../api'
import type { ManagementApproval, TenantOperationsReport } from '../types'

export function useTenantOperations(
  refreshEpoch: number,
  rangeDays: number,
  instanceId: string,
  query: string,
) {
  const [report, setReport] = useState<TenantOperationsReport | null>(null)
  const [approvals, setApprovals] = useState<ManagementApproval[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [localEpoch, setLocalEpoch] = useState(0)
  const requestId = useRef(0)

  const reload = useCallback(() => setLocalEpoch((value) => value + 1), [])

  useEffect(() => {
    const controller = new AbortController()
    const currentRequest = ++requestId.current
    const background = report !== null
    if (background) setRefreshing(true)
    else setLoading(true)
    setError(null)

    const to = new Date()
    const from = new Date(to.getTime() - rangeDays * 24 * 60 * 60 * 1000)
    void Promise.all([
      getTenantOperations({
        instanceId: instanceId || undefined,
        query: query || undefined,
        from: from.toISOString(),
        to: to.toISOString(),
      }, controller.signal),
      getManagementApprovals({ instanceId: instanceId || undefined, limit: 200 }, controller.signal),
    ]).then(([nextReport, nextApprovals]) => {
      if (controller.signal.aborted || currentRequest !== requestId.current) return
      setReport(nextReport)
      setApprovals(nextApprovals)
    }).catch((requestError: unknown) => {
      if (controller.signal.aborted || currentRequest !== requestId.current) return
      setError(requestError instanceof Error ? requestError.message : '无法读取租户运营数据')
    }).finally(() => {
      if (controller.signal.aborted || currentRequest !== requestId.current) return
      setLoading(false)
      setRefreshing(false)
    })

    return () => controller.abort()
    // report only selects foreground/background loading and must not retrigger the request.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [instanceId, localEpoch, query, rangeDays, refreshEpoch])

  return { report, approvals, loading, refreshing, error, reload }
}
