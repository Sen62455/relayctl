import { useCallback, useEffect, useState } from 'react'
import { getManagementTask, getManagementTasks } from '../api'
import type { ManagementTask } from '../types'

const activeStatuses = new Set(['queued', 'running', 'cancel_requested'])

export function useManagementTasks(refreshEpoch: number) {
  const [tasks, setTasks] = useState<ManagementTask[]>([])
  const [selectedTaskId, setSelectedTaskId] = useState<string | null>(null)
  const [selectedTask, setSelectedTask] = useState<ManagementTask | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [localEpoch, setLocalEpoch] = useState(0)

  const reload = useCallback(() => setLocalEpoch((value) => value + 1), [])

  const upsertTask = useCallback((task: ManagementTask, select = true) => {
    setTasks((current) => {
      const remaining = current.filter((candidate) => candidate.id !== task.id)
      return [task, ...remaining].sort((left, right) => right.createdAt.localeCompare(left.createdAt))
    })
    if (select) {
      setSelectedTaskId(task.id)
      setSelectedTask(task)
    } else if (selectedTaskId === task.id) {
      setSelectedTask(task)
    }
    setLocalEpoch((value) => value + 1)
  }, [selectedTaskId])

  useEffect(() => {
    const controller = new AbortController()
    let timer: number | undefined

    async function poll() {
      setRefreshing(true)
      try {
        const taskList = await getManagementTasks(50, controller.signal)
        if (controller.signal.aborted) return
        setTasks(taskList)
        setSelectedTaskId((current) => current || taskList[0]?.id || null)

        if (selectedTaskId) {
          const detail = await getManagementTask(selectedTaskId, controller.signal)
          if (!controller.signal.aborted) setSelectedTask(detail)
        } else if (taskList.length === 0) {
          setSelectedTask(null)
        }

        setError(null)
        const hasActiveTask = taskList.some((task) => activeStatuses.has(task.status))
        timer = window.setTimeout(() => void poll(), hasActiveTask ? 2200 : 9000)
      } catch (requestError: unknown) {
        if (requestError instanceof DOMException && requestError.name === 'AbortError') return
        if (!controller.signal.aborted) {
          setError(requestError instanceof Error ? requestError.message : '无法加载批量任务')
          timer = window.setTimeout(() => void poll(), 12000)
        }
      } finally {
        if (!controller.signal.aborted) {
          setLoading(false)
          setRefreshing(false)
        }
      }
    }

    void poll()
    return () => {
      controller.abort()
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [localEpoch, refreshEpoch, selectedTaskId])

  return {
    tasks,
    selectedTask,
    selectedTaskId,
    loading,
    refreshing,
    error,
    selectTask: setSelectedTaskId,
    reload,
    upsertTask,
  }
}
