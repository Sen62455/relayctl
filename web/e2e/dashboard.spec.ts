import { expect, test } from '@playwright/test'

test('dashboard loads, separates metric layers, and navigates', async ({ page }) => {
  const consoleErrors: string[] = []
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  })

  await page.goto('/')
  await expect(page).toHaveTitle(/RelayCtl/)
  await expect(page.getByRole('heading', { name: '统一总览' })).toBeVisible()
  await expect(page.getByText('全部系统运行正常')).toBeVisible()
  await expect(page.getByText('边缘请求与上游尝试分开统计')).toBeVisible()
  await expect(page.getByRole('heading', { name: '实例健康' })).toBeVisible()

  await page.locator('a[href="/usage"]:visible').click()
  await expect(page.getByRole('heading', { name: '用量与成本' })).toBeVisible()
  await page.getByRole('button', { name: '上游尝试' }).click()
  await expect(page.getByText('代理平台实际发出的调用尝试')).toBeVisible()

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})

test('instance form exposes platform-specific credentials', async ({ page }) => {
  await page.goto('/instances')
  await expect(page.getByRole('heading', { name: '实例', exact: true })).toBeVisible()
  await page.locator('button:has-text("添加实例"):visible').click()
  await expect(page.getByRole('dialog')).toBeVisible()

  await page.getByLabel('平台').selectOption('cpamp')
  await expect(page.getByLabel('Admin Key')).toBeVisible()
  await expect(page.getByText('连接管理 API 并执行一次只读测试')).toBeVisible()
  await page.getByRole('button', { name: '取消' }).click()
  await expect(page.getByRole('dialog')).toBeHidden()
})

test('settings shows the store reported by the runtime endpoint', async ({ page }) => {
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

  await page.goto('/settings')
  await expect(page.getByRole('heading', { name: '运行状态' })).toBeVisible()
  await expect(page.getByText('PostgreSQL', { exact: true })).toBeVisible()
  await expect(page.getByText('标准模式', { exact: true })).toBeVisible()
})

test('operator token stays in session storage and is attached only to writes', async ({ page }) => {
  const token = 'playwright-session-operator-token'
  const apiRequests: Array<{ method: string; path: string; token?: string }> = []
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname
    if (path.startsWith('/api/v1/')) {
      apiRequests.push({
        method: request.method(),
        path,
        token: request.headers()['x-relayctl-operator-token'],
      })
    }
  })

  await page.goto('/settings')
  const tokenInput = page.getByLabel('操作员令牌')
  await expect(tokenInput).toHaveAttribute('type', 'password')
  await tokenInput.fill(token)
  await page.getByRole('button', { name: '保存到当前会话' }).click()
  await expect(page.getByRole('status')).toContainText('操作员令牌已保存到当前会话')
  await expect(page.getByText('已配置', { exact: true })).toBeVisible()
  await expect.poll(() => page.evaluate(() => sessionStorage.getItem('relayctl.operatorToken'))).toBe(token)
  expect(await page.evaluate(() => localStorage.getItem('relayctl.operatorToken'))).toBeNull()

  const requestBaseline = apiRequests.length
  await page.getByRole('button', { name: '立即刷新' }).click()
  await expect.poll(() => apiRequests.slice(requestBaseline).filter((request) => request.method === 'GET').length).toBeGreaterThan(0)
  expect(apiRequests.filter((request) => request.method === 'GET').every((request) => request.token === undefined)).toBe(true)

  await page.goto('/instances')
  const firstSyncBaseline = apiRequests.length
  await page.locator('button:visible[aria-label^="同步 "]').first().click()
  await expect(page.getByRole('status')).toContainText('已安排健康、资源、用量、请求采集')
  await expect.poll(() => apiRequests.slice(firstSyncBaseline).filter((request) => request.method === 'POST' && request.path.endsWith('/sync')).length).toBe(1)
  const firstSync = apiRequests.slice(firstSyncBaseline).find((request) => request.method === 'POST' && request.path.endsWith('/sync'))
  expect(firstSync?.token).toBe(token)

  await page.goto('/settings')
  await expect(tokenInput).toHaveValue(token)
  await page.getByRole('button', { name: '清除' }).click()
  await expect(page.getByRole('status')).toContainText('当前会话的操作员令牌已清除')
  await expect(tokenInput).toHaveValue('')
  expect(await page.evaluate(() => sessionStorage.getItem('relayctl.operatorToken'))).toBeNull()

  await page.goto('/instances')
  const secondSyncBaseline = apiRequests.length
  await page.locator('button:visible[aria-label^="同步 "]').first().click()
  await expect(page.getByRole('status')).toContainText('已安排健康、资源、用量、请求采集')
  await expect.poll(() => apiRequests.slice(secondSyncBaseline).filter((request) => request.method === 'POST' && request.path.endsWith('/sync')).length).toBe(1)
  const secondSync = apiRequests.slice(secondSyncBaseline).find((request) => request.method === 'POST' && request.path.endsWith('/sync'))
  expect(secondSync?.token).toBeUndefined()

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})

test('resources page renders accounts, channels, and CPA auth files and follows the global refresh', async ({ page }) => {
  let displayName = 'Alpha account'
  await page.route('**/api/v1/resources*', async (route) => {
    const kind = new URL(route.request().url()).searchParams.get('kind')
    const resource = kind === 'channel'
      ? {
          id: '16d64958-0f8f-4513-aa35-caf195c1018f',
          instanceId: '00000000-0000-4000-8000-000000000101',
          kind: 'channel',
          externalId: '7',
          displayName: 'NewAPI channel',
          status: 'enabled',
          attributes: {
            channelType: 1,
            channelTypeName: 'OpenAI',
            enabled: true,
            modelCount: 4,
            responseTimeMs: 280,
          },
          firstSeenAt: '2026-07-14T08:00:00Z',
          lastSeenAt: new Date().toISOString(),
        }
      : kind === 'auth_file'
        ? {
            id: '2d9ebde2-7246-40ae-afba-694d61a63b1a',
            instanceId: '00000000-0000-4000-8000-000000000103',
            kind: 'auth_file',
            externalId: 'd64abf36e7ae826b872f41af687b9a45d7f822d0207cd6e8f06dcb65e3071cd8',
            displayName: 'operator@example.com / project-a',
            status: 'active',
            attributes: {
              provider: 'codex',
              accountType: 'oauth',
              available: true,
              disabled: false,
              unavailable: false,
              recentSuccess: 9,
              recentFailed: 1,
            },
            firstSeenAt: '2026-07-14T08:00:00Z',
            lastSeenAt: new Date().toISOString(),
          }
      : {
          id: '9f4ee3ac-fc45-45d4-b7ef-4e89fa2f317a',
          instanceId: '00000000-0000-4000-8000-000000000104',
          kind: 'account',
          externalId: '42',
          displayName,
          status: 'active',
          attributes: {
            platform: 'anthropic',
            accountType: 'oauth',
            schedulable: true,
            groupCount: 2,
            lastUsedAt: '2026-07-14T08:30:00Z',
          },
          firstSeenAt: '2026-07-14T08:00:00Z',
          lastSeenAt: new Date().toISOString(),
        }
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          total: 1,
          items: [resource],
        },
      }),
    })
  })

  await page.goto('/resources')
  await expect(page.getByRole('heading', { name: '资源', exact: true })).toBeVisible()
  await expect(page.locator('strong:visible').filter({ hasText: 'Alpha account' })).toHaveCount(1)
  await expect(page.getByLabel('显示全部资源')).toContainText('1')

  await page.getByLabel('类型').selectOption('channel')
  await expect(page.locator('strong:visible').filter({ hasText: 'NewAPI channel' })).toHaveCount(1)
  const visibleChannelRow = page
    .locator('.resource-table tr:visible, .resource-mobile-row:visible')
    .filter({ hasText: 'NewAPI channel' })
  await expect(visibleChannelRow).toContainText('OpenAI')

  await page.getByLabel('类型').selectOption('auth_file')
  const visibleAuthFileRow = page
    .locator('.resource-table tr:visible, .resource-mobile-row:visible')
    .filter({ hasText: 'operator@example.com' })
  await expect(visibleAuthFileRow).toContainText('codex / oauth')
  await expect(visibleAuthFileRow).toContainText('9 成功 / 1 失败')

  await page.getByLabel('类型').selectOption('')

  displayName = 'Alpha account updated'
  await page.getByRole('button', { name: '立即刷新' }).click()
  await expect(page.locator('strong:visible').filter({ hasText: 'Alpha account updated' })).toHaveCount(1)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})

test('usage page renders persisted daily usage without fake deltas', async ({ page }) => {
  await page.route(/\/api\/v1\/usage\/breakdowns(?:\?.*)?$/, async (route) => {
    const url = new URL(route.request().url())
    const emptyMetrics = {
      requests: 0,
      attempts: 0,
      successes: 0,
      errors: 0,
      inputTokens: 0,
      outputTokens: 0,
      cachedTokens: 0,
      totalTokens: 0,
      costMicrounits: 0,
    }
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          generatedAt: '2026-07-14T12:00:00Z',
          from: url.searchParams.get('from'),
          to: url.searchParams.get('to'),
          previousFrom: '2026-05-16T00:00:00Z',
          previousTo: '2026-06-15T00:00:00Z',
          dimension: url.searchParams.get('dimension'),
          metric: url.searchParams.get('metric'),
          state: 'unavailable',
          availableMetrics: [],
          currentTotal: emptyMetrics,
          previousTotal: emptyMetrics,
          totalItems: 0,
          items: [],
        },
      }),
    })
  })
  await page.route(/\/api\/v1\/usage(?:\?.*)?$/, async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          generatedAt: '2026-07-14T12:00:00Z',
          from: '2026-06-15T00:00:00Z',
          to: '2026-07-15T00:00:00Z',
          summaries: [
            { layer: 'edge', requests: 0, attempts: 0, successes: 0, errors: 0, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 0, costMicrounits: 0, currency: 'USD' },
            { layer: 'upstream', requests: 0, attempts: 17, successes: 0, errors: 0, inputTokens: 100, outputTokens: 40, cachedTokens: 12, totalTokens: 152, costMicrounits: 1_234_567, currency: 'USD' },
          ],
          points: [{
            timestamp: '2026-07-13T00:00:00Z',
            edgeRequests: 0,
            upstreamAttempts: 17,
            errors: 0,
            inputTokens: 100,
            outputTokens: 40,
            cachedTokens: 12,
            totalTokens: 152,
            costMicrounits: 1_234_567,
          }],
        },
      }),
    })
  })

  await page.goto('/usage')
  await expect(page.getByRole('button', { name: '上游尝试' })).toHaveClass(/active/)
  await expect(page.getByText('最近 30 天，按日聚合')).toBeVisible()
  const attemptsMetric = page.locator('.metric-tile').filter({ hasText: '上游尝试' })
  await expect(attemptsMetric.getByText('17', { exact: true })).toBeVisible()
  await expect(attemptsMetric.getByText('0.0%')).toHaveCount(0)
})

test('instance rows expose separate sync and connection-test actions', async ({ page }) => {
  let requestedPath = ''
  await page.route('**/api/v1/instances/*/sync', async (route) => {
    requestedPath = new URL(route.request().url()).pathname
    await route.fulfill({
      status: 202,
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          instanceId: '00000000-0000-4000-8000-000000000104',
          streams: ['health', 'resources', 'usage'],
          scheduledAt: '2026-07-14T12:00:00Z',
        },
      }),
    })
  })

  await page.goto('/instances')
  const syncButton = page.locator('button:visible[aria-label="同步 Sub2API HK 数据"]')
  const probeButton = page.locator('button:visible[aria-label="测试 Sub2API HK 连接"]')
  await expect(syncButton).toBeVisible()
  await expect(probeButton).toBeVisible()
  await syncButton.click()
  await expect(page.getByRole('status')).toContainText('已安排健康、资源、用量采集')
  expect(requestedPath).toContain('/api/v1/instances/00000000-0000-4000-8000-000000000104/sync')
})
