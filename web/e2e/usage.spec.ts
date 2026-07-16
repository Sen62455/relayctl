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

const sub2Instance = {
  ...cpaInstance,
  id: '00000000-0000-4000-8000-000000000104',
  kind: 'sub2api',
  name: 'YesSub',
  baseUrl: 'https://sub2api.example.test',
}

const newAPIInstance = {
  ...cpaInstance,
  id: '00000000-0000-4000-8000-000000000101',
  kind: 'newapi',
  measurementLayer: 'edge',
  name: 'YesAPI',
  baseUrl: 'https://newapi.example.test',
}

async function mockShell(page: Page) {
  await page.route('**/api/v1/dashboard/overview', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          generatedAt: '2026-07-14T12:00:00Z',
          demoMode: false,
          summary: { overall: 'healthy', total: 3, healthy: 3, degraded: 0, down: 0 },
          metrics: [],
          timeseries: [],
          instances: [newAPIInstance, cpaInstance, sub2Instance],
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

function enhancedUsagePayload(from: string, to: string) {
  const span = Date.parse(to) - Date.parse(from)
  const previousTo = from
  const previousFrom = new Date(Date.parse(from) - span).toISOString()
  return {
    generatedAt: '2026-07-14T12:00:00Z',
    from,
    to,
    previousFrom,
    previousTo,
    summaries: [
      { layer: 'edge', requests: 120, attempts: 0, successes: 114, errors: 6, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 2_400, costMicrounits: 1_800_000, currency: 'USD' },
      { layer: 'upstream', requests: 0, attempts: 100, successes: 90, errors: 10, inputTokens: 1_000, outputTokens: 500, cachedTokens: 200, totalTokens: 1_700, costMicrounits: 0, currency: 'USD' },
    ],
    previousSummaries: [
      { layer: 'edge', requests: 100, attempts: 0, successes: 92, errors: 8, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 1_800, costMicrounits: 1_200_000, currency: 'USD' },
      { layer: 'upstream', requests: 0, attempts: 80, successes: 74, errors: 6, inputTokens: 600, outputTokens: 300, cachedTokens: 100, totalTokens: 1_000, costMicrounits: 0, currency: 'USD' },
    ],
    points: [
      { timestamp: '2026-07-13T00:00:00Z', edgeRequests: 50, upstreamAttempts: 40, errors: 4, inputTokens: 400, outputTokens: 200, cachedTokens: 80, totalTokens: 680, costMicrounits: 700_000 },
      { timestamp: '2026-07-14T00:00:00Z', edgeRequests: 70, upstreamAttempts: 60, errors: 6, inputTokens: 600, outputTokens: 300, cachedTokens: 120, totalTokens: 1_020, costMicrounits: 1_100_000 },
    ],
    sources: [
      {
        instanceId: newAPIInstance.id,
        instanceName: newAPIInstance.name,
        kind: newAPIInstance.kind,
        layer: 'edge',
        current: { requests: 120, attempts: 0, successes: 114, errors: 6, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 2_400, costMicrounits: 1_800_000 },
        previous: { requests: 100, attempts: 0, successes: 92, errors: 8, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 1_800, costMicrounits: 1_200_000 },
        availableMetrics: ['requests', 'successes', 'errors', 'total_tokens', 'cost_microunits'],
        qualityFlags: {},
        lastBucketAt: '2026-07-14T00:00:00Z',
        dataState: 'available',
      },
      {
        instanceId: cpaInstance.id,
        instanceName: cpaInstance.name,
        kind: cpaInstance.kind,
        layer: 'upstream',
        current: { requests: 0, attempts: 40, successes: 35, errors: 5, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 0, costMicrounits: 0 },
        previous: { requests: 0, attempts: 30, successes: 27, errors: 3, inputTokens: 0, outputTokens: 0, cachedTokens: 0, totalTokens: 0, costMicrounits: 0 },
        availableMetrics: ['attempts', 'successes', 'errors'],
        qualityFlags: { tokensUnavailable: true, costUnavailable: true, processRestartMayUndercount: true },
        lastBucketAt: '2026-07-14T11:50:00Z',
        dataState: 'partial',
      },
      {
        instanceId: sub2Instance.id,
        instanceName: sub2Instance.name,
        kind: sub2Instance.kind,
        layer: 'upstream',
        current: { requests: 0, attempts: 60, successes: 0, errors: 0, inputTokens: 1_000, outputTokens: 500, cachedTokens: 200, totalTokens: 1_700, costMicrounits: 0 },
        previous: { requests: 0, attempts: 50, successes: 0, errors: 0, inputTokens: 600, outputTokens: 300, cachedTokens: 100, totalTokens: 1_000, costMicrounits: 0 },
        availableMetrics: ['attempts', 'input_tokens', 'output_tokens', 'cached_tokens', 'total_tokens'],
        qualityFlags: { costUnavailable: true },
        lastBucketAt: '2026-07-14T00:00:00Z',
        dataState: 'available',
      },
    ],
    metricCoverage: [
      { layer: 'edge', metric: 'requests', state: 'available', availableSources: 1, totalSources: 1, availableBuckets: 2, totalBuckets: 2 },
      { layer: 'edge', metric: 'successes', state: 'available', availableSources: 1, totalSources: 1, availableBuckets: 2, totalBuckets: 2 },
      { layer: 'edge', metric: 'errors', state: 'available', availableSources: 1, totalSources: 1, availableBuckets: 2, totalBuckets: 2 },
      { layer: 'edge', metric: 'total_tokens', state: 'available', availableSources: 1, totalSources: 1, availableBuckets: 2, totalBuckets: 2 },
      { layer: 'edge', metric: 'cost_microunits', state: 'available', availableSources: 1, totalSources: 1, availableBuckets: 2, totalBuckets: 2 },
      { layer: 'upstream', metric: 'attempts', state: 'available', availableSources: 2, totalSources: 2, availableBuckets: 4, totalBuckets: 4 },
      { layer: 'upstream', metric: 'successes', state: 'partial', availableSources: 1, totalSources: 2, availableBuckets: 2, totalBuckets: 4 },
      { layer: 'upstream', metric: 'errors', state: 'partial', availableSources: 1, totalSources: 2, availableBuckets: 2, totalBuckets: 4 },
      { layer: 'upstream', metric: 'input_tokens', state: 'partial', availableSources: 1, totalSources: 2, availableBuckets: 2, totalBuckets: 4 },
      { layer: 'upstream', metric: 'output_tokens', state: 'partial', availableSources: 1, totalSources: 2, availableBuckets: 2, totalBuckets: 4 },
      { layer: 'upstream', metric: 'cached_tokens', state: 'partial', availableSources: 1, totalSources: 2, availableBuckets: 2, totalBuckets: 4 },
      { layer: 'upstream', metric: 'total_tokens', state: 'partial', availableSources: 1, totalSources: 2, availableBuckets: 2, totalBuckets: 4 },
      { layer: 'upstream', metric: 'cost_microunits', state: 'unavailable', availableSources: 0, totalSources: 2, availableBuckets: 0, totalBuckets: 4 },
    ],
  }
}

function metricSet(values: Partial<Record<'requests' | 'attempts' | 'successes' | 'errors' | 'totalTokens' | 'costMicrounits', number>> = {}) {
  return {
    requests: 0,
    attempts: 0,
    successes: 0,
    errors: 0,
    inputTokens: 0,
    outputTokens: 0,
    cachedTokens: 0,
    totalTokens: 0,
    costMicrounits: 0,
    ...values,
  }
}

function usageBreakdownPayload(url: URL, state: 'available' | 'supported_no_data' | 'unavailable' = 'available') {
  const dimension = url.searchParams.get('dimension') || 'provider'
  const metric = url.searchParams.get('metric') || 'attempts'
  const edge = ['channel', 'model', 'group'].includes(dimension)
  const labels: Record<string, [string, string]> = {
    channel: ['主渠道', '备用渠道'],
    model: ['gpt-5', 'claude-sonnet-4'],
    group: ['default', 'batch'],
    provider: ['OpenAI', 'Anthropic'],
    upstream_host: ['api.openai.com', 'api.anthropic.com'],
    api_key: ['sk-...7A2F', 'sk-...91BC'],
  }
  const currentTotal = edge
    ? metricSet({ requests: 120, totalTokens: 2_400, costMicrounits: 1_800_000 })
    : metricSet({ attempts: 100, successes: 90, errors: 10 })
  const previousTotal = edge
    ? metricSet({ requests: 100, totalTokens: 1_800, costMicrounits: 1_200_000 })
    : metricSet({ attempts: 80, successes: 74, errors: 6 })
  const items = edge
    ? [
        {
          key: `${dimension}-one`,
          label: labels[dimension][0],
          instanceId: newAPIInstance.id,
          instanceName: newAPIInstance.name,
          kind: 'newapi',
          current: metricSet({ requests: 72, totalTokens: 1_440, costMicrounits: 1_080_000 }),
          previous: metricSet({ requests: 60, totalTokens: 1_080, costMicrounits: 720_000 }),
          availableMetrics: ['requests', 'total_tokens', 'cost_microunits'],
          currentBuckets: 2,
          previousBuckets: 2,
          internalSourceKey: 'DO_NOT_RENDER_INTERNAL_SOURCE',
        },
        {
          key: `${dimension}-two`,
          label: labels[dimension][1],
          instanceId: newAPIInstance.id,
          instanceName: newAPIInstance.name,
          kind: 'newapi',
          current: metricSet({ requests: 48, totalTokens: 960, costMicrounits: 720_000 }),
          previous: metricSet({ requests: 40, totalTokens: 720, costMicrounits: 480_000 }),
          availableMetrics: ['requests', 'total_tokens', 'cost_microunits'],
          currentBuckets: 2,
          previousBuckets: 2,
        },
      ]
    : [
        {
          key: `${dimension}-one`,
          label: labels[dimension][0],
          instanceId: cpaInstance.id,
          instanceName: cpaInstance.name,
          kind: 'cliproxyapi',
          current: metricSet({ attempts: 60, successes: 55, errors: 6 }),
          previous: metricSet({ attempts: 40, successes: 37, errors: 4 }),
          availableMetrics: ['attempts', 'successes', 'errors'],
          currentBuckets: 2,
          previousBuckets: 2,
          internalSourceKey: 'DO_NOT_RENDER_INTERNAL_SOURCE',
        },
        {
          key: `${dimension}-two`,
          label: labels[dimension][1],
          instanceId: cpaInstance.id,
          instanceName: cpaInstance.name,
          kind: 'cliproxyapi',
          current: metricSet({ attempts: 40, successes: 35, errors: 4 }),
          previous: metricSet({ attempts: 40, successes: 37, errors: 2 }),
          availableMetrics: ['attempts', 'successes', 'errors'],
          currentBuckets: 2,
          previousBuckets: 2,
        },
      ]
  return {
    generatedAt: '2026-07-14T12:00:00Z',
    from: url.searchParams.get('from'),
    to: url.searchParams.get('to'),
    previousFrom: '2026-05-16T00:00:00Z',
    previousTo: '2026-06-15T00:00:00Z',
    dimension,
    metric,
    state,
    availableMetrics: edge
      ? ['requests', 'total_tokens', 'cost_microunits']
      : ['attempts', 'successes', 'errors'],
    currentTotal,
    previousTotal,
    totalItems: state === 'available' ? items.length : 0,
    items: state === 'available' ? items : [],
  }
}

async function mockUsageBreakdowns(page: Page, requestedQueries: URL[] = []) {
  await page.route(/\/api\/v1\/usage\/breakdowns(?:\?.*)?$/, async (route) => {
    const url = new URL(route.request().url())
    requestedQueries.push(url)
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ data: usageBreakdownPayload(url) }),
    })
  })
}

test('enhanced usage supports range comparison, coverage states, and source breakdowns', async ({ page }) => {
  await mockShell(page)
  const requestedRanges: number[] = []
  const requestedBreakdowns: URL[] = []
  const consoleErrors: string[] = []
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  })
  await page.route(/\/api\/v1\/usage(?:\?.*)?$/, async (route) => {
    const url = new URL(route.request().url())
    const from = url.searchParams.get('from') || '2026-06-15T00:00:00.000Z'
    const to = url.searchParams.get('to') || '2026-07-15T00:00:00.000Z'
    requestedRanges.push(Math.round((Date.parse(to) - Date.parse(from)) / 86_400_000))
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: enhancedUsagePayload(from, to) }) })
  })
  await mockUsageBreakdowns(page, requestedBreakdowns)

  await page.goto('/usage')
  await expect.poll(() => requestedRanges.includes(30)).toBe(true)

  const attemptsCard = page.locator('.usage-metric-card').filter({ hasText: '上游尝试' })
  await expect(attemptsCard.getByText('100', { exact: true })).toBeVisible()
  await expect(attemptsCard).toContainText('较上期 25.0%')

  const tokensCard = page.locator('.usage-metric-card').filter({ hasText: '总 Token' })
  await expect(tokensCard.getByText('部分覆盖', { exact: true })).toBeVisible()

  const costCard = page.locator('.usage-metric-card').filter({ hasText: '预估成本' })
  await expect(costCard.getByText('不可用', { exact: true })).toBeVisible()
  await expect(costCard.locator('strong')).toHaveText('--')
  await expect(costCard.getByText('0', { exact: true })).toHaveCount(0)

  const cpaSource = page.locator('.usage-source-table tr:visible, .usage-source-mobile-row:visible').filter({ hasText: 'CPA' })
  const sub2Source = page.locator('.usage-source-table tr:visible, .usage-source-mobile-row:visible').filter({ hasText: 'YesSub' })
  await expect(cpaSource).toContainText('部分数据')
  await expect(cpaSource).toContainText((page.viewportSize()?.width || 0) <= 720 ? 'Token 不可用' : '--')
  await expect(sub2Source).toContainText('有数据')

  const successEfficiency = page.locator('.usage-efficiency-item').filter({ hasText: '成功率' })
  await expect(successEfficiency.locator('strong')).toHaveText('--')
  await expect(successEfficiency).toContainText('部分来源未提供，暂不计算')
  const concentration = page.locator('.usage-efficiency-item').filter({ hasText: 'Top 1 集中度' })
  await expect(concentration.locator('strong')).toHaveText('60.0%')

  const breakdownPanel = page.locator('.usage-breakdown-panel')
  await expect(breakdownPanel.getByRole('tab', { name: '供应商' })).toHaveAttribute('aria-selected', 'true')
  const openAIRow = breakdownPanel.locator('.usage-breakdown-row').filter({ hasText: 'OpenAI' })
  await expect(openAIRow).toContainText('60.0%')
  await expect(openAIRow).toContainText('+50.0%')
  await expect(page.getByText('DO_NOT_RENDER_INTERNAL_SOURCE')).toHaveCount(0)

  await breakdownPanel.getByRole('tab', { name: '上游主机' }).click()
  await expect(breakdownPanel.getByText('api.openai.com', { exact: true })).toBeVisible()
  await breakdownPanel.getByRole('tab', { name: 'API Key' }).click()
  await expect(breakdownPanel.getByText('sk-...7A2F', { exact: true })).toBeVisible()
  await breakdownPanel.getByRole('tab', { name: '成功数' }).click()
  await expect.poll(() => requestedBreakdowns.some((url) => url.searchParams.get('dimension') === 'api_key' && url.searchParams.get('metric') === 'successes')).toBe(true)
  await breakdownPanel.getByRole('tab', { name: '错误数' }).click()
  await expect.poll(() => requestedBreakdowns.some((url) => url.searchParams.get('metric') === 'errors')).toBe(true)

  const compareToggle = page.getByRole('checkbox', { name: '对比上一周期' })
  await compareToggle.uncheck()
  await expect(attemptsCard).not.toContainText('较上期')
  await expect(breakdownPanel.getByText('较上期', { exact: true })).toHaveCount(0)
  await compareToggle.check()
  await expect(attemptsCard).toContainText('较上期 25.0%')
  await expect(breakdownPanel.getByText('较上期', { exact: true })).toBeVisible()

  await page.getByRole('button', { name: '7 天' }).click()
  await expect.poll(() => requestedRanges.includes(7)).toBe(true)
  await expect(page.getByText('最近 7 天，按日聚合（UTC）')).toBeVisible()
  await page.getByRole('button', { name: '90 天' }).click()
  await expect.poll(() => requestedRanges.includes(90)).toBe(true)
  await expect.poll(() => requestedBreakdowns.some((url) => {
    const from = url.searchParams.get('from') || ''
    const to = url.searchParams.get('to') || ''
    return Math.round((Date.parse(to) - Date.parse(from)) / 86_400_000) === 90
  })).toBe(true)
  await expect(page.getByText('最近 90 天，按日聚合（UTC）')).toBeVisible()

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})

test('usage trend switches between calls, tokens, unavailable cost, and errors', async ({ page }) => {
  await mockShell(page)
  const consoleErrors: string[] = []
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  })
  await page.route(/\/api\/v1\/usage(?:\?.*)?$/, async (route) => {
    const url = new URL(route.request().url())
    const from = url.searchParams.get('from') || '2026-06-15T00:00:00.000Z'
    const to = url.searchParams.get('to') || '2026-07-15T00:00:00.000Z'
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: enhancedUsagePayload(from, to) }) })
  })
  await mockUsageBreakdowns(page)

  await page.goto('/usage')
  await expect(page.getByRole('heading', { name: '上游尝试趋势' })).toBeVisible()

  await page.getByRole('tab', { name: 'Token' }).click()
  await expect(page.getByRole('heading', { name: 'Token 趋势' })).toBeVisible()
  await expect(page.getByLabel('Token 趋势图')).toBeVisible()

  await page.getByRole('tab', { name: '成本' }).click()
  await expect(page.getByRole('heading', { name: '成本趋势' })).toBeVisible()
  await expect(page.getByText('此指标不可用')).toBeVisible()

  await page.getByRole('tab', { name: '错误', exact: true }).click()
  await expect(page.getByRole('heading', { name: '错误趋势' })).toBeVisible()
  await expect(page.getByLabel('错误趋势图')).toBeVisible()
  await expect(page.getByText('此指标不可用')).toHaveCount(0)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})

test('breakdowns follow layer and instance filters and expose only supported controls', async ({ page }) => {
  await mockShell(page)
  const requestedBreakdowns: URL[] = []
  await page.route(/\/api\/v1\/usage(?:\?.*)?$/, async (route) => {
    const url = new URL(route.request().url())
    const from = url.searchParams.get('from') || '2026-06-15T00:00:00.000Z'
    const to = url.searchParams.get('to') || '2026-07-15T00:00:00.000Z'
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: enhancedUsagePayload(from, to) }) })
  })
  await mockUsageBreakdowns(page, requestedBreakdowns)

  await page.goto('/usage')
  await page.getByRole('button', { name: '边缘请求' }).click()
  const breakdownPanel = page.locator('.usage-breakdown-panel')
  await expect(breakdownPanel.getByRole('tab', { name: '渠道' })).toHaveAttribute('aria-selected', 'true')
  await expect(breakdownPanel.getByRole('tab', { name: '请求数' })).toHaveAttribute('aria-selected', 'true')
  await expect(breakdownPanel.getByText('主渠道', { exact: true })).toBeVisible()

  const successEfficiency = page.locator('.usage-efficiency-item').filter({ hasText: '成功率' })
  const tokenEfficiency = page.locator('.usage-efficiency-item').filter({ hasText: '单次请求 Token' })
  const costEfficiency = page.locator('.usage-efficiency-item').filter({ hasText: '单次请求成本' })
  await expect(successEfficiency.locator('strong')).toHaveText('95.0%')
  await expect(tokenEfficiency.locator('strong')).toHaveText('20')
  await expect(costEfficiency.locator('strong')).toHaveText(/0\.0150$/)

  await breakdownPanel.getByRole('tab', { name: '模型' }).click()
  await breakdownPanel.getByRole('tab', { name: 'Token' }).click()
  await expect(breakdownPanel.getByText('gpt-5', { exact: true })).toBeVisible()
  await expect.poll(() => requestedBreakdowns.some((url) => (
    url.searchParams.get('layer') === 'edge'
    && url.searchParams.get('dimension') === 'model'
    && url.searchParams.get('metric') === 'total_tokens'
  ))).toBe(true)

  await breakdownPanel.getByRole('tab', { name: '用户组' }).click()
  await breakdownPanel.getByRole('tab', { name: '成本' }).click()
  await expect(breakdownPanel.getByText('default', { exact: true })).toBeVisible()
  await expect.poll(() => requestedBreakdowns.some((url) => url.searchParams.get('dimension') === 'group' && url.searchParams.get('metric') === 'cost_microunits')).toBe(true)

  await page.getByRole('button', { name: '上游尝试' }).click()
  await page.getByLabel('实例').selectOption(sub2Instance.id)
  await expect(breakdownPanel.getByText('当前实例没有细分数据', { exact: true })).toBeVisible()
  await expect(breakdownPanel).toContainText('YesSub 暂不提供这些维度')
  await expect(breakdownPanel.getByRole('tab', { name: '供应商' })).toBeDisabled()
  expect(requestedBreakdowns.some((url) => url.searchParams.get('instanceId') === sub2Instance.id)).toBe(false)

  await page.getByLabel('实例').selectOption(cpaInstance.id)
  await expect(breakdownPanel.getByRole('tab', { name: '供应商' })).toBeEnabled()
  await expect(breakdownPanel.getByText('OpenAI', { exact: true })).toBeVisible()
  await expect.poll(() => requestedBreakdowns.some((url) => (
    url.searchParams.get('layer') === 'upstream'
    && url.searchParams.get('instanceId') === cpaInstance.id
  ))).toBe(true)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})

test('breakdown exposes loading, error retry, and supported empty states', async ({ page }) => {
  await mockShell(page)
  await page.route(/\/api\/v1\/usage(?:\?.*)?$/, async (route) => {
    const url = new URL(route.request().url())
    const from = url.searchParams.get('from') || '2026-06-15T00:00:00.000Z'
    const to = url.searchParams.get('to') || '2026-07-15T00:00:00.000Z'
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: enhancedUsagePayload(from, to) }) })
  })
  let attempts = 0
  let initialRequestsReleased = false
  let releaseFirstResponse!: () => void
  const firstResponseGate = new Promise<void>((resolve) => {
    releaseFirstResponse = resolve
  })
  await page.route(/\/api\/v1\/usage\/breakdowns(?:\?.*)?$/, async (route) => {
    attempts += 1
    const url = new URL(route.request().url())
    if (!initialRequestsReleased) {
      await firstResponseGate
      await route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ error: { message: 'breakdown collector unavailable' } }),
      })
      return
    }
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ data: usageBreakdownPayload(url, 'supported_no_data') }),
    })
  })

  await page.goto('/usage')
  try {
    await expect(page.getByLabel('正在加载维度排行')).toBeVisible()
  } finally {
    initialRequestsReleased = true
    releaseFirstResponse()
  }
  await expect(page.getByText('维度排行加载失败', { exact: true })).toBeVisible()
  await expect(page.getByText('breakdown collector unavailable', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '重试' }).click()
  await expect(page.getByText('暂无维度数据', { exact: true })).toBeVisible()
  await expect(page.getByText('所选范围内没有供应商尝试数记录', { exact: true })).toBeVisible()
  expect(attempts).toBeGreaterThanOrEqual(2)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
})
