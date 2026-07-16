import { expect, test, type Page, type Route } from '@playwright/test'

const now = '2026-07-15T04:00:00Z'

const newAPIInstance = {
  id: '00000000-0000-4000-8000-000000000201',
  kind: 'newapi',
  measurementLayer: 'edge',
  name: 'NewAPI Edge',
  baseUrl: 'https://newapi.example.test',
  enabled: true,
  verifyTls: true,
  timeoutMs: 10_000,
  collectionIntervalSeconds: 300,
  status: 'healthy',
  capabilities: ['health', 'resources', 'management'],
  credentialConfigured: true,
  configRevision: 1,
  createdAt: now,
  updatedAt: now,
}

const sub2APIInstance = {
  ...newAPIInstance,
  id: '00000000-0000-4000-8000-000000000202',
  kind: 'sub2api',
  measurementLayer: 'upstream',
  name: 'Sub2API Pool',
  baseUrl: 'https://sub2api.example.test',
}

const resources = [
  {
    id: 'resource-channel-alpha',
    instanceId: newAPIInstance.id,
    kind: 'channel',
    externalId: 'channel-101',
    displayName: 'Channel Alpha',
    status: 'enabled',
    attributes: { enabled: true },
    firstSeenAt: now,
    lastSeenAt: now,
  },
  {
    id: 'resource-channel-beta',
    instanceId: newAPIInstance.id,
    kind: 'channel',
    externalId: 'channel-102',
    displayName: 'Channel Beta',
    status: 'disabled',
    attributes: { enabled: false },
    firstSeenAt: now,
    lastSeenAt: now,
  },
  {
    id: 'resource-account-gamma',
    instanceId: sub2APIInstance.id,
    kind: 'account',
    externalId: 'account-201',
    displayName: 'Account Gamma',
    status: 'active',
    attributes: { schedulable: true },
    firstSeenAt: now,
    lastSeenAt: now,
  },
  {
    id: 'resource-account-delta',
    instanceId: sub2APIInstance.id,
    kind: 'account',
    externalId: 'account-202',
    displayName: 'Account Delta',
    status: 'paused',
    attributes: { schedulable: false },
    firstSeenAt: now,
    lastSeenAt: now,
  },
]

type TaskStatus = 'queued' | 'running' | 'cancel_requested' | 'succeeded' | 'partial' | 'canceled'
type CancelableTaskStatus = 'running' | 'cancel_requested' | 'partial'

function taskSummary(status: TaskStatus) {
  if (status === 'queued') return { total: 2, queued: 2, running: 0, succeeded: 0, failed: 0, canceled: 0 }
  if (status === 'running') return { total: 2, queued: 1, running: 1, succeeded: 0, failed: 0, canceled: 0 }
  if (status === 'succeeded') return { total: 2, queued: 0, running: 0, succeeded: 2, failed: 0, canceled: 0 }
  if (status === 'partial') return { total: 2, queued: 0, running: 0, succeeded: 1, failed: 1, canceled: 0 }
  return { total: 2, queued: 0, running: 0, succeeded: 0, failed: 0, canceled: 2 }
}

function createdTask(status: TaskStatus) {
  const itemStatuses = status === 'succeeded'
    ? ['succeeded', 'succeeded']
    : status === 'running'
      ? ['running', 'queued']
      : ['queued', 'queued']
  return {
    id: 'task-created-001',
    actor: 'playwright',
    action: 'enable',
    actionLabel: '启用资源',
    status,
    concurrencyLimit: 8,
    summary: taskSummary(status),
    createdAt: now,
    startedAt: status === 'queued' ? undefined : '2026-07-15T04:00:01Z',
    finishedAt: status === 'succeeded' ? '2026-07-15T04:00:03Z' : undefined,
    items: [
      managementItem('created-item-1', 'task-created-001', resources[0], 0, itemStatuses[0], 1),
      managementItem('created-item-2', 'task-created-001', resources[2], 1, itemStatuses[1], status === 'queued' ? 0 : 1),
    ],
  }
}

function failedTask(retried: boolean) {
  const status = retried ? 'queued' : 'partial'
  return {
    id: 'task-failed-001',
    actor: 'playwright',
    action: 'disable',
    actionLabel: '停用资源',
    status,
    concurrencyLimit: 2,
    summary: retried
      ? { total: 1, queued: 1, running: 0, succeeded: 0, failed: 0, canceled: 0 }
      : taskSummary('partial'),
    createdAt: '2026-07-15T03:50:00Z',
    items: retried
      ? [managementItem('failed-item-2', 'task-failed-001', resources[1], 0, 'queued', 2)]
      : [
          managementItem('failed-item-1', 'task-failed-001', resources[0], 0, 'succeeded', 1),
          { ...managementItem('failed-item-2', 'task-failed-001', resources[1], 1, 'failed', 1), errorCode: 'remote_unavailable' },
        ],
  }
}

function completedRetryTask() {
  return {
    id: 'task-failed-001',
    actor: 'playwright',
    action: 'disable',
    actionLabel: '停用资源',
    status: 'succeeded',
    concurrencyLimit: 2,
    summary: { total: 1, queued: 0, running: 0, succeeded: 1, failed: 0, canceled: 0 },
    createdAt: '2026-07-15T03:50:00Z',
    finishedAt: '2026-07-15T04:01:00Z',
    items: [managementItem('failed-item-2', 'task-failed-001', resources[1], 0, 'succeeded', 2)],
  }
}

function cancelableTask(status: CancelableTaskStatus) {
  const summary = status === 'cancel_requested'
    ? { total: 2, queued: 0, running: 1, succeeded: 0, failed: 0, canceled: 1 }
    : status === 'partial'
      ? { total: 2, queued: 0, running: 0, succeeded: 1, failed: 0, canceled: 1 }
      : taskSummary('running')
  const itemStatuses = status === 'cancel_requested'
    ? ['running', 'canceled']
    : status === 'partial'
      ? ['succeeded', 'canceled']
      : ['running', 'queued']
  return {
    id: 'task-running-001',
    actor: 'playwright',
    action: 'refresh_balance',
    actionLabel: '刷新渠道余额',
    status,
    concurrencyLimit: 1,
    summary,
    createdAt: '2026-07-15T03:55:00Z',
    startedAt: '2026-07-15T03:55:01Z',
    finishedAt: status === 'partial' ? '2026-07-15T04:01:00Z' : undefined,
    items: [
      managementItem('running-item-1', 'task-running-001', resources[0], 0, itemStatuses[0], 1),
      managementItem('running-item-2', 'task-running-001', resources[1], 1, itemStatuses[1], 0),
    ],
  }
}

function managementItem(
  id: string,
  taskId: string,
  resource: (typeof resources)[number],
  position: number,
  status: string,
  attempts: number,
) {
  const instance = resource.instanceId === newAPIInstance.id ? newAPIInstance : sub2APIInstance
  return {
    id,
    taskId,
    resourceId: resource.id,
    resourceName: resource.displayName,
    instanceId: instance.id,
    instanceName: instance.name,
    platform: instance.kind,
    resourceKind: resource.kind,
    position,
    status,
    attempts,
    startedAt: attempts > 0 ? '2026-07-15T04:00:01Z' : undefined,
    finishedAt: status === 'succeeded' || status === 'failed' || status === 'canceled'
      ? '2026-07-15T04:00:02Z'
      : undefined,
  }
}

async function fulfillJSON(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) })
}

async function mockShell(page: Page) {
  await page.route('**/api/v1/dashboard/overview', async (route) => {
    await fulfillJSON(route, {
      data: {
        generatedAt: now,
        demoMode: false,
        summary: { overall: 'healthy', total: 2, healthy: 2, degraded: 0, down: 0 },
        metrics: [],
        timeseries: [],
        instances: [newAPIInstance, sub2APIInstance],
        incidents: [],
      },
    })
  })
  await page.route('**/api/v1/system/readyz', async (route) => {
    await fulfillJSON(route, { status: 'ok', store: 'postgres', demoMode: false, checkedAt: now })
  })
}

test('deep management previews guarded batches and resumes task operations', async ({ page }) => {
  const runtimeErrors: string[] = []
  const previewInputs: Array<{ action: string; resourceIds: string[] }> = []
  let created = false
  let createdListCalls = 0
  let createdStatus: TaskStatus = 'queued'
  let retried = false
  let retryCompleted = false
  let cancelStatus: CancelableTaskStatus = 'running'
  let cancelListCalls = 0
  let retryRequests = 0
  let cancelRequests = 0
  let createInput: { action: string; resourceIds: string[]; concurrencyLimit: number; confirmed: boolean } | null = null
  let releaseCreateResponse!: () => void
  const createResponseGate = new Promise<void>((resolve) => { releaseCreateResponse = resolve })

  page.on('console', (message) => {
    if (message.type() === 'error') runtimeErrors.push(`console: ${message.text()}`)
  })
  page.on('pageerror', (error) => runtimeErrors.push(`page: ${error.message}`))

  await mockShell(page)
  await page.route(/\/api\/v1\/resources(?:\?.*)?$/, async (route) => {
    await fulfillJSON(route, {
      data: {
        items: resources,
        total: resources.length,
        summary: { total: resources.length, available: 3, unavailable: 1, unknown: 0, attention: 1, stale: 0, retired: 0 },
        pagination: { offset: 0, limit: 500, total: resources.length, hasMore: false },
      },
    })
  })
  await page.route('**/api/v1/management/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname

    if (path === '/api/v1/management/previews' && request.method() === 'POST') {
      const input = request.postDataJSON() as { action: string; resourceIds: string[] }
      previewInputs.push(input)
      const selectedResources = input.resourceIds.map((id) => resources.find((resource) => resource.id === id)!).filter(Boolean)
      const items = selectedResources.map((resource) => {
        const instance = resource.instanceId === newAPIInstance.id ? newAPIInstance : sub2APIInstance
        const blocked = resource.id === 'resource-channel-beta'
        return {
          resourceId: resource.id,
          resourceName: resource.displayName,
          instanceId: instance.id,
          instanceName: instance.name,
          platform: instance.kind,
          resourceKind: resource.kind,
          eligible: !blocked,
          reason: blocked ? 'action_unavailable' : undefined,
        }
      })
      const eligible = items.filter((item) => item.eligible).length
      const instanceCount = new Set(items.map((item) => item.instanceId)).size
      await fulfillJSON(route, {
        data: {
          action: input.action,
          actionLabel: '启用资源',
          eligible,
          blocked: items.length - eligible,
          impact: {
            resourceCount: items.length,
            instanceCount,
            platforms: { newapi: items.filter((item) => item.platform === 'newapi').length, sub2api: items.filter((item) => item.platform === 'sub2api').length },
            resourceKinds: { channel: items.filter((item) => item.resourceKind === 'channel').length, account: items.filter((item) => item.resourceKind === 'account').length },
          },
          items,
        },
      })
      return
    }

    if (path === '/api/v1/management/tasks' && request.method() === 'POST') {
      createInput = request.postDataJSON() as typeof createInput
      await createResponseGate
      created = true
      createdListCalls = 0
      createdStatus = 'queued'
      await fulfillJSON(route, { data: createdTask('queued') }, 201)
      return
    }

    if (path === '/api/v1/management/tasks' && request.method() === 'GET') {
      if (created) {
        createdListCalls += 1
        createdStatus = createdListCalls === 1 ? 'queued' : createdListCalls === 2 ? 'running' : 'succeeded'
      }
      if (cancelStatus === 'cancel_requested') {
        retryCompleted = true
        cancelListCalls += 1
        if (cancelListCalls >= 2) cancelStatus = 'partial'
      }
      const tasks = [
        ...(created ? [createdTask(createdStatus)] : []),
        retryCompleted ? completedRetryTask() : failedTask(retried),
        cancelableTask(cancelStatus),
      ]
      await fulfillJSON(route, { data: tasks })
      return
    }

    const taskMatch = path.match(/^\/api\/v1\/management\/tasks\/([^/]+)(?:\/(retry|cancel))?$/)
    if (!taskMatch) {
      await fulfillJSON(route, { error: { code: 'not_found', message: 'unexpected management route' } }, 404)
      return
    }
    const [, taskId, operation] = taskMatch
    if (request.method() === 'POST' && operation === 'retry' && taskId === 'task-failed-001') {
      retryRequests += 1
      retried = true
      await fulfillJSON(route, { data: failedTask(true) })
      return
    }
    if (request.method() === 'POST' && operation === 'cancel' && taskId === 'task-running-001') {
      cancelRequests += 1
      cancelStatus = 'cancel_requested'
      cancelListCalls = 0
      await fulfillJSON(route, { data: cancelableTask('cancel_requested') })
      return
    }
    if (request.method() === 'GET' && !operation) {
      if (taskId === 'task-created-001') await fulfillJSON(route, { data: createdTask(createdStatus) })
      else if (taskId === 'task-failed-001') await fulfillJSON(route, { data: retryCompleted ? completedRetryTask() : failedTask(retried) })
      else if (taskId === 'task-running-001') await fulfillJSON(route, { data: cancelableTask(cancelStatus) })
      else await fulfillJSON(route, { error: { code: 'not_found', message: 'task not found' } }, 404)
      return
    }
    await fulfillJSON(route, { error: { code: 'not_found', message: 'unexpected task operation' } }, 404)
  })

  await page.goto('/management')
  await expect(page).toHaveURL(/\/management$/)
  await expect(page).toHaveTitle(/RelayCtl/i)
  await expect(page.getByRole('heading', { name: '批量操作工作台' })).toBeVisible()

  const filterbar = page.locator('.management-filterbar')
  const visibleResourceRows = page.locator('.management-resource-table tbody tr:visible, .management-resource-mobile-row:visible')
  await expect(visibleResourceRows).toHaveCount(4)
  await filterbar.getByLabel('平台').selectOption('newapi')
  await expect(visibleResourceRows).toHaveCount(2)
  await filterbar.getByLabel('实例').selectOption(newAPIInstance.id)
  await filterbar.getByLabel('资源类型').selectOption('channel')
  await filterbar.getByLabel('状态').selectOption('disabled')
  await expect(visibleResourceRows).toHaveCount(1)
  await filterbar.getByLabel('状态').selectOption('')
  await page.getByPlaceholder('资源、实例或外部 ID').fill('beta')
  await expect(visibleResourceRows).toHaveCount(1)
  await page.getByRole('button', { name: '清除搜索' }).click()
  await expect(visibleResourceRows).toHaveCount(2)
  await page.getByRole('checkbox', { name: '选择当前筛选结果' }).check()
  await expect(page.locator('.management-selection-count')).toContainText('已选 2 / 100')

  await filterbar.getByLabel('平台').selectOption('sub2api')
  await filterbar.getByLabel('资源类型').selectOption('account')
  await filterbar.getByLabel('状态').selectOption('active')
  await expect(visibleResourceRows).toHaveCount(1)
  await page.getByRole('checkbox', { name: '选择当前筛选结果' }).check()
  await expect(page.locator('.management-selection-count')).toContainText('已选 3 / 100')

  const concurrency = page.locator('.management-stepper')
  await expect(concurrency.locator('output')).toHaveText('2')
  await concurrency.getByRole('button', { name: '降低并发' }).click()
  await expect(concurrency.locator('output')).toHaveText('1')
  await expect(concurrency.getByRole('button', { name: '降低并发' })).toBeDisabled()
  for (let value = 2; value <= 8; value += 1) {
    await concurrency.getByRole('button', { name: '提高并发' }).click()
  }
  await expect(concurrency.locator('output')).toHaveText('8')
  await expect(concurrency.getByRole('button', { name: '提高并发' })).toBeDisabled()

  await page.getByRole('button', { name: '预览影响' }).click()
  const previewBand = page.locator('.management-preview-band')
  await expect(page.getByText('1 项被阻止，任务尚不可提交')).toBeVisible()
  await expect(previewBand).toBeFocused()
  await expect(previewBand).toHaveAttribute('role', 'status')
  await expect(previewBand.getByText('Channel Beta', { exact: true })).toBeVisible()
  await expect(page.getByText('当前资源状态不支持此动作')).toBeVisible()
  await expect(page.getByRole('button', { name: '创建任务' })).toBeDisabled()
  const previewPrecedesResources = await previewBand.evaluate((element) => {
    const resourceList = document.querySelector('.management-resource-table-wrap, .management-resource-mobile-list')
    return Boolean(resourceList && (element.compareDocumentPosition(resourceList) & Node.DOCUMENT_POSITION_FOLLOWING))
  })
  expect(previewPrecedesResources).toBe(true)
  await page.getByRole('button', { name: '仅保留可执行项' }).click()
  await expect(page.locator('.management-selection-count')).toContainText('已选 2 / 100')
  await expect(page.locator('.management-preview-band')).toHaveCount(0)

  await page.getByRole('button', { name: '预览影响' }).click()
  await expect(page.getByText('影响范围已通过校验')).toBeVisible()
  await expect(previewBand).toBeFocused()
  await page.getByText('确认对 2 个资源执行“启用资源”').click()
  await page.getByRole('button', { name: '创建任务' }).click()
  await expect.poll(() => createInput).not.toBeNull()
  expect(createInput).toEqual({
    action: 'enable',
    resourceIds: ['resource-channel-alpha', 'resource-account-gamma'],
    concurrencyLimit: 8,
    confirmed: true,
  })

  await expect(page.getByLabel('执行动作')).toBeDisabled()
  await expect(concurrency.getByRole('button', { name: '降低并发' })).toBeDisabled()
  await expect(concurrency.getByRole('button', { name: '提高并发' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '预览影响' })).toBeDisabled()
  await expect(page.getByPlaceholder('资源、实例或外部 ID')).toBeDisabled()
  await expect(filterbar.getByLabel('平台')).toBeDisabled()
  await expect(filterbar.getByLabel('实例')).toBeDisabled()
  await expect(filterbar.getByLabel('资源类型')).toBeDisabled()
  await expect(filterbar.getByLabel('状态')).toBeDisabled()
  await expect(page.getByRole('checkbox', { name: '选择当前筛选结果' })).toBeDisabled()
  await expect(page.getByRole('checkbox', { name: '确认对 2 个资源执行“启用资源”' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '清空选择' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '刷新资源' })).toBeDisabled()
  await expect(page.locator('.management-resource-table-wrap:visible input[type="checkbox"], .management-resource-mobile-list:visible input[type="checkbox"]').first()).toBeDisabled()

  releaseCreateResponse()
  await expect(page.locator('.toast')).toContainText('批量任务已创建，共 2 项')
  await expect(page.locator('.management-selection-count')).toContainText('已选 0 / 100')
  expect(previewInputs).toHaveLength(2)
  expect(previewInputs[0].resourceIds).toEqual([
    'resource-channel-alpha',
    'resource-channel-beta',
    'resource-account-gamma',
  ])
  expect(previewInputs[1].resourceIds).toEqual(['resource-channel-alpha', 'resource-account-gamma'])

  await expect.poll(() => createdListCalls, { timeout: 10_000 }).toBeGreaterThanOrEqual(3)
  const createdTaskDetail = page.locator('.management-detail-panel')
  await expect(createdTaskDetail.getByText('已成功', { exact: true }).first()).toBeVisible()
  await expect(createdTaskDetail).toContainText('Channel Alpha')
  await expect(createdTaskDetail).toContainText('Account Gamma')
  await expect(createdTaskDetail).toContainText('总计 2')
  await expect(createdTaskDetail).toContainText('成功 2')

  await page.locator('.management-task-name:visible, .management-task-mobile-row:visible').filter({ hasText: '停用资源' }).click()
  await expect(page.getByRole('button', { name: '重试失败项' })).toBeVisible()
  await expect(page.locator('.management-detail-panel')).toContainText('远端不可用')
  await page.getByRole('button', { name: '重试失败项' }).click()
  await expect(page.locator('.toast')).toContainText('失败项已重新进入队列')
  await expect.poll(() => retryRequests).toBe(1)
  await expect(page.locator('.management-detail-panel').getByText('等待中', { exact: true }).first()).toBeVisible()

  await page.locator('.management-task-name:visible, .management-task-mobile-row:visible').filter({ hasText: '刷新渠道余额' }).click()
  await expect(page.getByRole('button', { name: '取消任务' })).toBeVisible()
  await page.getByRole('button', { name: '取消任务' }).click()
  await expect(page.locator('.toast')).toContainText('已请求取消，运行中的项目将完成当前请求')
  await expect.poll(() => cancelRequests).toBe(1)
  await expect(page.locator('.management-detail-panel').getByText('取消中', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '取消任务' })).toHaveCount(0)
  await expect.poll(() => cancelListCalls, { timeout: 6_000 }).toBeGreaterThanOrEqual(2)
  await expect(page.locator('.management-detail-panel').getByText('部分成功', { exact: true })).toBeVisible()
  await expect(page.locator('.management-detail-panel')).toContainText('成功 1')
  await expect(page.locator('.management-detail-panel')).toContainText('取消 1')
  expect(cancelRequests).toBe(1)

  const hasHorizontalOverflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(hasHorizontalOverflow).toBe(false)
  expect(runtimeErrors).toEqual([])
})
