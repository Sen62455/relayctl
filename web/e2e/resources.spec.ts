import { expect, test, type Page } from '@playwright/test'

const cpaInstance = {
  id: '00000000-0000-4000-8000-000000000103',
  kind: 'cliproxyapi',
  measurementLayer: 'upstream',
  name: 'CPA',
  baseUrl: 'https://cpa.example.test',
  enabled: true,
  verifyTls: true,
  timeoutMs: 10_000,
  collectionIntervalSeconds: 300,
  status: 'healthy',
  capabilities: ['health', 'resources', 'usage'],
  credentialConfigured: true,
  configRevision: 1,
  createdAt: '2026-07-14T08:00:00Z',
  updatedAt: '2026-07-14T08:00:00Z',
}

async function mockShell(page: Page) {
  await page.route('**/api/v1/dashboard/overview', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          generatedAt: '2026-07-14T12:00:00Z',
          demoMode: false,
          summary: { overall: 'healthy', total: 1, healthy: 1, degraded: 0, down: 0 },
          metrics: [],
          timeseries: [],
          instances: [cpaInstance],
          incidents: [],
        },
      }),
    })
  })
  await page.route('**/api/v1/system/readyz', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        status: 'ok',
        store: 'postgres',
        demoMode: false,
        checkedAt: '2026-07-14T12:00:00Z',
      }),
    })
  })
}

test('resource controls query the server and the detail panel exposes only safe attributes', async ({ page }) => {
  await mockShell(page)
  const requestedQueries: URLSearchParams[] = []
  const availableResource = {
    id: '16d64958-0f8f-4513-aa35-caf195c1018f',
    instanceId: cpaInstance.id,
    kind: 'channel',
    externalId: '7',
    displayName: 'Gateway channel',
    status: 'enabled',
    attributes: {
      channelTypeName: 'OpenAI',
      enabled: true,
      modelCount: 4,
      responseTimeMs: 280,
      accessToken: 'must-not-render',
    },
    assessment: { availability: 'available', needsAttention: false, stale: false, reasons: null },
    firstSeenAt: '2026-07-12T08:00:00Z',
    lastSeenAt: '2026-07-14T11:59:00Z',
  }
  const attentionResource = {
    id: '2d9ebde2-7246-40ae-afba-694d61a63b1a',
    instanceId: cpaInstance.id,
    kind: 'auth_file',
    externalId: 'd64abf36e7ae826b872f41af687b9a45d7f822d0207cd6e8f06dcb65e3071cd8',
    displayName: 'Risk auth file',
    status: 'unavailable',
    attributes: {
      provider: 'codex',
      accountType: 'oauth',
      email: 'operator@example.com',
      recentSuccess: 9,
      recentFailed: 2,
      windowMinutes: 200,
      accessToken: 'must-not-render',
    },
    assessment: {
      availability: 'unavailable',
      needsAttention: true,
      stale: true,
      reasons: ['recent_failures', 'stale'],
    },
    firstSeenAt: '2026-07-10T08:00:00Z',
    lastSeenAt: '2026-07-13T08:00:00Z',
  }

  await page.route('**/api/v1/resources**', async (route) => {
    const url = new URL(route.request().url())
    if (url.pathname !== '/api/v1/resources') {
      const resource = url.pathname.endsWith(attentionResource.id) ? attentionResource : availableResource
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            resource,
            instance: {
              ...cpaInstance,
              version: '6.8.2',
              latencyMs: 46,
              lastSeenAt: '2026-07-14T11:58:00Z',
            },
            collectionStream: {
              instanceId: cpaInstance.id,
              instanceName: cpaInstance.name,
              kind: cpaInstance.kind,
              stream: 'resources',
              enabled: true,
              state: 'fresh',
              lastSuccessAt: '2026-07-14T11:59:00Z',
              nextRunAt: '2026-07-14T12:04:00Z',
              failureCount: 0,
              latestRun: {
                status: 'succeeded',
                startedAt: '2026-07-14T11:58:58Z',
                finishedAt: '2026-07-14T11:59:00Z',
                durationMs: 2_000,
                rowsWritten: 18,
              },
            },
          },
        }),
      })
      return
    }
    requestedQueries.push(new URLSearchParams(url.searchParams))
    const q = url.searchParams.get('q')
    const health = url.searchParams.get('health')
    const items = q ? [availableResource] : health === 'attention' ? [attentionResource] : [availableResource, attentionResource]
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          total: items.length,
          summary: { total: 2, available: 1, unavailable: 1, unknown: 0, attention: 1, stale: 1, retired: 0 },
          pagination: {
            offset: Number(url.searchParams.get('offset') || 0),
            limit: Number(url.searchParams.get('limit') || 25),
            total: items.length,
            hasMore: false,
          },
          items,
        },
      }),
    })
  })

  await page.goto('/resources')
  await expect(page.getByText('2', { exact: true }).filter({ visible: true })).not.toHaveCount(0)
  await expect(page.getByLabel('筛选不可用资源')).toContainText('1')
  await expect(page.getByLabel('筛选需关注资源')).toContainText('1')

  await page.getByPlaceholder('搜索名称或资源 ID').fill('gateway')
  await expect.poll(() => requestedQueries.some((query) => query.get('q') === 'gateway')).toBe(true)
  await expect(page.locator('strong:visible').filter({ hasText: 'Gateway channel' })).toHaveCount(1)

  await page.getByRole('button', { name: '清除搜索' }).click()
  await page.getByLabel('筛选需关注资源').click()
  await expect.poll(() => requestedQueries.some((query) => query.get('health') === 'attention')).toBe(true)
  await expect(page.locator('strong:visible').filter({ hasText: 'Risk auth file' })).toHaveCount(1)

  await page.getByLabel('排序').selectOption('displayName')
  await page.getByRole('button', { name: '切换为升序' }).click()
  await expect.poll(() => requestedQueries.some((query) => (
    query.get('sort') === 'displayName' && query.get('direction') === 'asc'
  ))).toBe(true)

  await page.getByRole('button', { name: '查看 Risk auth file 详情' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  await expect(dialog.getByText('operator@example.com')).toBeVisible()
  await expect(dialog.getByText('近期存在失败请求')).toBeVisible()
  await expect(dialog.getByText('首次采集')).toBeVisible()
  await expect(dialog.getByText('资源采集流')).toBeVisible()
  await expect(dialog.getByText('采集正常')).toBeVisible()
  await expect(dialog.getByText('18', { exact: true })).toBeVisible()
  await expect(dialog.getByText('6.8.2')).toBeVisible()
  await expect(page.getByText('must-not-render', { exact: true })).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})

test('resource pagination requests the next server page', async ({ page }) => {
  await mockShell(page)
  const offsets: number[] = []
  await page.route('**/api/v1/resources**', async (route) => {
    const url = new URL(route.request().url())
    const offset = Number(url.searchParams.get('offset') || 0)
    const limit = Number(url.searchParams.get('limit') || 25)
    offsets.push(offset)
    const item = {
      id: offset === 0 ? 'f59ba840-158a-4c17-8606-330e7edb65d2' : '1bb2d95a-73ab-402e-855c-03922b31101d',
      instanceId: cpaInstance.id,
      kind: 'auth_file',
      externalId: String(offset),
      displayName: offset === 0 ? 'Page 1 resource' : 'Page 2 resource',
      status: 'active',
      attributes: { provider: 'codex', available: true },
      assessment: { availability: 'available', needsAttention: false, stale: false, reasons: [] },
      firstSeenAt: '2026-07-14T08:00:00Z',
      lastSeenAt: '2026-07-14T12:00:00Z',
    }
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          total: 26,
          summary: { total: 26, available: 26, unavailable: 0, unknown: 0, attention: 0, stale: 0, retired: 0 },
          pagination: { offset, limit, total: 26, hasMore: offset === 0 },
          items: [item],
        },
      }),
    })
  })

  await page.goto('/resources')
  await expect(page.locator('strong:visible').filter({ hasText: 'Page 1 resource' })).toHaveCount(1)
  await page.getByRole('button', { name: '下一页' }).click()
  await expect.poll(() => offsets.includes(25)).toBe(true)
  await expect(page.locator('strong:visible').filter({ hasText: 'Page 2 resource' })).toHaveCount(1)
  await expect(page.getByText('2 / 2')).toBeVisible()
})

test('resource detail shows loading, supports retry, keeps cached detail, and ignores a closed request', async ({ page }) => {
  await mockShell(page)
  const retryResource = {
    id: '67619c9b-b773-4ced-861e-2b924835d939',
    instanceId: cpaInstance.id,
    kind: 'auth_file',
    externalId: 'retry-resource',
    displayName: 'Retry auth file',
    status: 'active',
    attributes: {
      provider: 'codex',
      available: true,
      email: 'safe@example.com',
      refreshToken: 'must-not-render-after-retry',
    },
    assessment: { availability: 'available', needsAttention: false, stale: false, reasons: [] },
    firstSeenAt: '2026-07-14T08:00:00Z',
    lastSeenAt: '2026-07-14T12:00:00Z',
  }
  const secondResource = {
    ...retryResource,
    id: '84d21653-bd23-49e3-9afc-d829504a9d77',
    externalId: 'second-resource',
    displayName: 'Current auth file',
    attributes: { provider: 'gemini', available: true, email: 'current@example.com' },
  }
  let detailAttempts = 0
  let releaseFirstRequest = () => {}
  const firstRequestGate = new Promise<void>((resolve) => {
    releaseFirstRequest = resolve
  })
  let releaseClosedRequest = () => {}
  const closedRequestGate = new Promise<void>((resolve) => {
    releaseClosedRequest = resolve
  })

  await page.route('**/api/v1/resources**', async (route) => {
    const url = new URL(route.request().url())
    if (url.pathname === '/api/v1/resources') {
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            total: 2,
            summary: { total: 2, available: 2, unavailable: 0, unknown: 0, attention: 0, stale: 0, retired: 0 },
            pagination: { offset: 0, limit: 25, total: 2, hasMore: false },
            items: [retryResource, secondResource],
          },
        }),
      })
      return
    }

    if (url.pathname.endsWith(retryResource.id)) {
      detailAttempts += 1
      if (detailAttempts === 1) {
        await firstRequestGate
        await route.fulfill({
          status: 503,
          contentType: 'application/json',
          body: JSON.stringify({ error: { code: 'temporarily_unavailable', message: '详情服务暂时不可用' } }),
        })
        return
      }
      if (detailAttempts === 3) await closedRequestGate
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({ data: { resource: retryResource, instance: cpaInstance } }),
      })
      return
    }

    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ data: { resource: secondResource, instance: cpaInstance } }),
    })
  })

  await page.goto('/resources')
  await page.getByRole('button', { name: '查看 Retry auth file 详情' }).click()
  await expect(page.getByLabel('正在加载资源详情')).toBeVisible()
  releaseFirstRequest()
  const errorState = page.getByRole('alert')
  await expect(errorState).toContainText('详情服务暂时不可用')
  await errorState.getByRole('button', { name: '重试' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('safe@example.com')).toBeVisible()
  await expect(dialog.getByText('该资源尚未建立可观测的资源采集流')).toBeVisible()
  await expect(page.getByText('must-not-render-after-retry', { exact: true })).toHaveCount(0)

  await page.getByRole('button', { name: '关闭详情' }).click()
  await page.getByRole('button', { name: '查看 Retry auth file 详情' }).click()
  const refreshingDialog = page.getByRole('dialog')
  await expect(refreshingDialog).toHaveAttribute('aria-busy', 'true')
  await expect(refreshingDialog.getByText('safe@example.com')).toBeVisible()
  await expect(refreshingDialog.getByRole('button', { name: '重新读取资源状态' })).toBeDisabled()
  await page.getByRole('button', { name: '关闭详情' }).click()
  await page.getByRole('button', { name: '查看 Current auth file 详情' }).click()
  await expect(page.getByRole('dialog').getByText('current@example.com')).toBeVisible()
  releaseClosedRequest()
  await expect(page.getByRole('dialog').getByText('current@example.com')).toBeVisible()
  await expect(page.getByRole('dialog').getByText('safe@example.com')).toHaveCount(0)
})

test('resource actions require confirmation and refresh the resource views after success', async ({ page }) => {
  await mockShell(page)
  const resource = {
    id: 'f1a953d4-90ba-4d93-a91d-d01c03e925f1',
    instanceId: cpaInstance.id,
    kind: 'channel',
    externalId: '21',
    displayName: 'Managed channel',
    status: 'enabled',
    attributes: {
      channelTypeName: 'OpenAI',
      enabled: true,
      responseTimeMs: 180,
      balance: 88.5,
      balanceUnit: 'CNY',
      balanceUsd: 88.5,
      accessToken: 'must-not-render-action-attribute',
    },
    assessment: { availability: 'available', needsAttention: false, stale: false, reasons: [] },
    firstSeenAt: '2026-07-14T08:00:00Z',
    lastSeenAt: '2026-07-14T12:00:00Z',
  }
  const action = {
    id: 'test-channel',
    label: '测试渠道',
    confirmation: '将调用 NewAPI 官方测试接口并更新该渠道的延迟与状态。',
    tone: 'default',
  }
  const operation = {
    id: 'operation-success',
    instanceId: cpaInstance.id,
    resourceId: resource.id,
    actor: 'admin',
    action: action.id,
    actionLabel: action.label,
    status: 'succeeded',
    httpStatus: 200,
    startedAt: '2026-07-14T12:01:00Z',
    finishedAt: '2026-07-14T12:01:00Z',
    durationMs: 240,
    result: { changed: true, latencyMs: 172, token: 'must-not-render-action-result' },
  }
  let listRequests = 0
  let detailRequests = 0
  let postRequests = 0
  let executed = false
  let actionDetailRequests = 0
  let releaseAction!: () => void
  const actionGate = new Promise<void>((resolve) => {
    releaseAction = resolve
  })

  await page.route('**/api/v1/resources**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const actionPath = `/api/v1/resources/${resource.id}/actions/${action.id}`
    if (request.method() === 'POST' && url.pathname === actionPath) {
      postRequests += 1
      await actionGate
      executed = true
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            operation,
            refreshScheduled: true,
            scheduledAt: '2026-07-14T12:01:01Z',
          },
        }),
      })
      return
    }
    if (request.method() === 'GET' && url.pathname === `/api/v1/resources/${resource.id}`) {
      detailRequests += 1
      if (executed) actionDetailRequests += 1
      const synchronized = actionDetailRequests >= 3
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            resource,
            instance: cpaInstance,
            collectionStream: {
              instanceId: cpaInstance.id,
              instanceName: cpaInstance.name,
              kind: cpaInstance.kind,
              stream: 'resources',
              enabled: true,
              state: 'healthy',
              lastSuccessAt: synchronized ? '2026-07-14T12:01:02Z' : '2026-07-14T12:00:00Z',
              nextRunAt: '2026-07-14T12:05:00Z',
              failureCount: 0,
            },
            actions: [action],
            operations: executed ? [operation] : [],
          },
        }),
      })
      return
    }
    if (request.method() === 'GET' && url.pathname === '/api/v1/resources') {
      listRequests += 1
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            total: 1,
            summary: { total: 1, available: 1, unavailable: 0, unknown: 0, attention: 0, stale: 0, retired: 0 },
            pagination: { offset: 0, limit: 25, total: 1, hasMore: false },
            items: [resource],
          },
        }),
      })
      return
    }
    await route.fallback()
  })

  await page.goto('/resources')
  await page.getByRole('button', { name: `查看 ${resource.displayName} 详情` }).first().click()
  let drawer = page.getByRole('dialog', { name: resource.displayName })
  await expect(drawer).toBeVisible()
  const balanceRows = drawer.locator('.resource-detail-grid > div').filter({ hasText: '余额' })
  await expect(balanceRows).toHaveCount(1)
  await expect(balanceRows).toContainText('¥88.50')

  await drawer.getByRole('button', { name: action.label }).click()
  let confirmation = page.getByRole('alertdialog')
  await expect(confirmation).toBeVisible()
  await expect(page.locator('.resource-detail-drawer')).toHaveAttribute('aria-hidden', 'true')
  await expect.poll(() => page.locator('.resource-detail-drawer').evaluate((element) => (
    element instanceof HTMLElement && element.inert
  ))).toBe(true)
  await expect(confirmation.getByText(action.confirmation, { exact: true })).toBeVisible()
  const cancelButton = confirmation.getByRole('button', { name: '取消' })
  const confirmButton = confirmation.getByRole('button', { name: '确认执行' })
  await expect(cancelButton).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(confirmButton).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(cancelButton).toBeFocused()
  await cancelButton.click()
  await expect(confirmation).toBeHidden()
  await expect(drawer.getByRole('button', { name: action.label })).toBeFocused()
  expect(postRequests).toBe(0)
  await expect(drawer).toBeVisible()

  await drawer.getByRole('button', { name: action.label }).click()
  confirmation = page.getByRole('alertdialog')
  await page.keyboard.press('Escape')
  await expect(confirmation).toBeHidden()
  await expect(drawer).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(drawer).toBeHidden()

  await page.getByRole('button', { name: `查看 ${resource.displayName} 详情` }).first().click()
  drawer = page.getByRole('dialog', { name: resource.displayName })
  await expect(drawer.getByRole('button', { name: action.label })).toBeVisible()
  const listBaseline = listRequests
  const detailBaseline = detailRequests
  await drawer.getByRole('button', { name: action.label }).click()
  confirmation = page.getByRole('alertdialog')
  const actionRequestPromise = page.waitForRequest((request) => (
    request.method() === 'POST'
      && new URL(request.url()).pathname === `/api/v1/resources/${resource.id}/actions/${action.id}`
  ))
  await confirmation.getByRole('button', { name: '确认执行' }).click()
  const actionRequest = await actionRequestPromise
  expect(actionRequest.postData()).toBeNull()
  await expect(confirmation.getByRole('button', { name: '正在执行' })).toBeDisabled()
  await expect(confirmation).toBeFocused()
  await expect(page.locator('.resource-management-action', { hasText: action.label })).toBeDisabled()

  releaseAction()
  await expect(confirmation).toBeHidden()
  await expect(page.locator('.management-toast')).toContainText('测试渠道执行成功，资源刷新已排队')
  await expect(page.getByText('资源状态同步中', { exact: true })).toBeVisible()
  await expect(drawer.getByRole('button', { name: action.label })).toBeDisabled()
  await expect.poll(() => listRequests > listBaseline && detailRequests > detailBaseline + 1).toBe(true)
  await expect(page.locator('.management-toast')).toContainText('测试渠道执行成功，资源状态已同步')
  await expect(page.getByText('资源状态同步中', { exact: true })).toHaveCount(0)
  await expect(drawer.getByRole('button', { name: action.label })).toBeEnabled()
  const operations = drawer.locator('section[aria-labelledby="resource-operations-title"]')
  await expect(operations.getByText(action.label, { exact: true })).toBeVisible()
  await expect(operations.getByText('成功', { exact: true })).toBeVisible()
  await expect(operations.getByText('172 ms', { exact: true })).toBeVisible()
  expect(postRequests).toBe(1)
  expect(actionDetailRequests).toBeGreaterThanOrEqual(3)
  await expect(page.getByText('must-not-render-action-attribute', { exact: true })).toHaveCount(0)
  await expect(page.getByText('must-not-render-action-result', { exact: true })).toHaveCount(0)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})

test('resource action failures remain retryable and operation details stay safe', async ({ page }) => {
  await mockShell(page)
  const resource = {
    id: 'cce046b0-a98e-45a7-b9da-9e0e0e6842b4',
    instanceId: cpaInstance.id,
    kind: 'channel',
    externalId: '32',
    displayName: 'Failure channel',
    status: 'enabled',
    attributes: {
      channelTypeName: 'OpenAI',
      enabled: true,
      accessToken: 'must-not-render-failure-attribute',
    },
    assessment: { availability: 'available', needsAttention: false, stale: false, reasons: [] },
    firstSeenAt: '2026-07-14T08:00:00Z',
    lastSeenAt: '2026-07-14T12:00:00Z',
  }
  const action = {
    id: 'disable-channel',
    label: '停用渠道',
    confirmation: '停用后 NewAPI 将不再把请求调度到该渠道。',
    tone: 'danger',
  }
  const failedOperation = {
    id: 'operation-failed',
    instanceId: cpaInstance.id,
    resourceId: resource.id,
    actor: 'admin',
    action: 'test-channel',
    actionLabel: '测试渠道',
    status: 'failed',
    httpStatus: 502,
    startedAt: '2026-07-14T11:58:00Z',
    finishedAt: '2026-07-14T11:58:01Z',
    durationMs: 1_020,
    errorCode: 'UPSTREAM_TIMEOUT',
    result: { changed: false, token: 'must-not-render-failure-result' },
  }
  const latestFailedOperation = {
    ...failedOperation,
    id: 'operation-latest-failed',
    actor: 'operator-with-a-very-long-unbroken-identity-000000000000000000000000000000000000000000000000000000000000000000000000000000000000',
    action: action.id,
    actionLabel: action.label,
    httpStatus: 503,
    startedAt: '2026-07-14T12:02:00Z',
    finishedAt: '2026-07-14T12:02:01Z',
    errorCode: 'upstream_rejected',
  }
  let postRequests = 0
  let detailRequests = 0
  let executed = false

  await page.route('**/api/v1/resources**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const actionPath = `/api/v1/resources/${resource.id}/actions/${action.id}`
    if (request.method() === 'POST' && url.pathname === actionPath) {
      postRequests += 1
      executed = true
      await route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ error: { code: 'upstream_rejected', message: '上游拒绝执行管理操作' } }),
      })
      return
    }
    if (request.method() === 'GET' && url.pathname === `/api/v1/resources/${resource.id}`) {
      detailRequests += 1
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            resource,
            instance: cpaInstance,
            actions: [action],
            operations: executed ? [latestFailedOperation, failedOperation] : [failedOperation],
          },
        }),
      })
      return
    }
    if (request.method() === 'GET' && url.pathname === '/api/v1/resources') {
      await route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          data: {
            total: 1,
            summary: { total: 1, available: 1, unavailable: 0, unknown: 0, attention: 0, stale: 0, retired: 0 },
            pagination: { offset: 0, limit: 25, total: 1, hasMore: false },
            items: [resource],
          },
        }),
      })
      return
    }
    await route.fallback()
  })

  await page.goto('/resources')
  await page.getByRole('button', { name: `查看 ${resource.displayName} 详情` }).first().click()
  const drawer = page.getByRole('dialog', { name: resource.displayName })
  const operations = drawer.locator('section[aria-labelledby="resource-operations-title"]')
  await expect(operations.getByText('失败', { exact: true })).toBeVisible()
  await expect(operations.getByText('HTTP 502', { exact: true })).toBeVisible()
  await expect(operations.getByText('UPSTREAM_TIMEOUT', { exact: true })).toBeVisible()
  await expect(page.getByText('must-not-render-failure-attribute', { exact: true })).toHaveCount(0)
  await expect(page.getByText('must-not-render-failure-result', { exact: true })).toHaveCount(0)

  const actionButton = drawer.getByRole('button', { name: action.label })
  const detailBaseline = detailRequests
  await actionButton.click()
  const confirmation = page.getByRole('alertdialog')
  await expect(confirmation.getByText(action.confirmation, { exact: true })).toBeVisible()
  await confirmation.getByRole('button', { name: '确认执行' }).click()
  await expect(page.getByRole('alert')).toContainText('上游拒绝执行管理操作')
  await expect(confirmation).toBeVisible()
  await expect(confirmation.getByRole('button', { name: '确认执行' })).toBeEnabled()
  await expect.poll(() => detailRequests > detailBaseline).toBe(true)
  await confirmation.getByRole('button', { name: '取消' }).click()
  await expect(actionButton).toBeEnabled()
  await expect(operations.getByText(action.label, { exact: true })).toBeVisible()
  await expect(operations.getByText('upstream_rejected', { exact: true })).toBeVisible()
  expect(postRequests).toBe(1)

  await page.setViewportSize({ width: 320, height: 800 })
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})
