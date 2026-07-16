import { expect, test, type Page, type Route } from '@playwright/test'

const instance = {
  id: '00000000-0000-4000-8000-000000000101',
  kind: 'newapi',
  measurementLayer: 'edge',
  name: 'NewAPI Edge',
  baseUrl: 'https://newapi.example.test',
  enabled: true,
  verifyTls: true,
  timeoutMs: 8000,
  collectionIntervalSeconds: 60,
  status: 'down',
  capabilities: ['health'],
  credentialConfigured: true,
  configRevision: 1,
  createdAt: '2026-07-14T08:00:00Z',
  updatedAt: '2026-07-14T12:00:00Z',
}

const incidentBase = {
  id: '10000000-0000-4000-8000-000000000001',
  ruleId: '00000000-0000-4000-9000-000000000901',
  ruleName: '实例离线',
  ruleType: 'instance_down',
  severity: 'critical',
  status: 'open',
  title: '实例离线：NewAPI Edge',
  detail: '最近一次健康探测失败',
  instanceId: instance.id,
  instanceName: instance.name,
  value: 1,
  threshold: 1,
  context: { status: 'down' },
  firstTriggeredAt: '2026-07-14T11:55:00Z',
  lastTriggeredAt: '2026-07-14T12:00:00Z',
  occurrenceCount: 2,
  updatedAt: '2026-07-14T12:00:00Z',
}

const rules = [
  {
    id: '00000000-0000-4000-9000-000000000901',
    name: '实例离线',
    type: 'instance_down',
    severity: 'critical',
    enabled: true,
    builtin: true,
    threshold: 0,
    windowSeconds: 0,
    consecutiveFailures: 0,
    staleAfterSeconds: 0,
    createdAt: '2026-07-14T08:00:00Z',
    updatedAt: '2026-07-14T08:00:00Z',
  },
  {
    id: '00000000-0000-4000-9000-000000000906',
    name: '月度成本预算',
    type: 'cost_budget',
    severity: 'critical',
    enabled: false,
    builtin: true,
    threshold: 100,
    windowSeconds: 2592000,
    consecutiveFailures: 0,
    staleAfterSeconds: 0,
    createdAt: '2026-07-14T08:00:00Z',
    updatedAt: '2026-07-14T08:00:00Z',
  },
]

async function fulfill(route: Route, data: unknown, status = 200) {
  await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify({ data }) })
}

async function mockAlertCenter(page: Page) {
  let incident = { ...incidentBase }
  const currentRules = rules.map((rule) => ({ ...rule }))
  const channels: Array<Record<string, unknown>> = []
  const deliveries: Array<Record<string, unknown>> = []
  const timeline: Array<Record<string, unknown>> = [{
    id: 1,
    incidentId: incident.id,
    type: 'opened',
    actor: 'system',
    message: '检测到告警条件，事件已创建',
    details: {},
    occurredAt: '2026-07-14T11:55:00Z',
  }]

  await page.route('**/api/v1/alerts/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    if (url.pathname === '/api/v1/alerts/incidents' && request.method() === 'GET') {
      await fulfill(route, {
        items: [incident],
        summary: {
          active: incident.status === 'resolved' ? 0 : 1,
          open: incident.status === 'open' ? 1 : 0,
          acknowledged: incident.status === 'acknowledged' ? 1 : 0,
          silenced: incident.status === 'silenced' ? 1 : 0,
          resolved: incident.status === 'resolved' ? 1 : 0,
          critical: incident.status === 'resolved' ? 0 : 1,
          warning: 0,
          info: 0,
        },
        pagination: { offset: 0, limit: 200, total: 1, hasMore: false },
      })
      return
    }
    if (url.pathname.endsWith('/timeline') && request.method() === 'GET') {
      await fulfill(route, timeline)
      return
    }
    if (url.pathname.endsWith('/acknowledge') && request.method() === 'POST') {
      incident = { ...incident, status: 'acknowledged', acknowledgedAt: '2026-07-14T12:02:00Z', acknowledgedBy: 'local-operator' }
      timeline.unshift({ id: 2, incidentId: incident.id, type: 'acknowledged', actor: 'local-operator', message: '告警已确认，等待条件恢复', details: {}, occurredAt: '2026-07-14T12:02:00Z' })
      await fulfill(route, incident)
      return
    }
    if (url.pathname === '/api/v1/alerts/rules' && request.method() === 'GET') {
      await fulfill(route, currentRules)
      return
    }
    if (url.pathname.startsWith('/api/v1/alerts/rules/') && request.method() === 'PATCH') {
      const id = url.pathname.split('/').at(-1)
      const index = currentRules.findIndex((rule) => rule.id === id)
      const input = request.postDataJSON()
      currentRules[index] = { ...currentRules[index], ...input }
      await fulfill(route, currentRules[index])
      return
    }
    if (url.pathname === '/api/v1/alerts/evaluate' && request.method() === 'POST') {
      await fulfill(route, { changed: [], evaluatedAt: '2026-07-14T12:03:00Z' })
      return
    }
    await route.fallback()
  })

  await page.route('**/api/v1/notifications/**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    if (url.pathname === '/api/v1/notifications/channels' && request.method() === 'GET') {
      await fulfill(route, channels)
      return
    }
    if (url.pathname === '/api/v1/notifications/channels' && request.method() === 'POST') {
      const input = request.postDataJSON()
      channels.push({
        id: '20000000-0000-4000-8000-000000000001',
        name: input.name,
        type: input.type,
        enabled: input.enabled,
        configured: true,
        target: 'hooks.example.test',
        createdAt: '2026-07-14T12:05:00Z',
        updatedAt: '2026-07-14T12:05:00Z',
      })
      await fulfill(route, channels[0], 201)
      return
    }
    if (url.pathname.endsWith('/test') && request.method() === 'POST') {
      const delivery = {
        id: '30000000-0000-4000-8000-000000000001',
        channelId: channels[0].id,
        channelName: channels[0].name,
        channelType: channels[0].type,
        eventType: 'test',
        status: 'pending',
        attemptCount: 0,
        nextAttemptAt: '2026-07-14T12:06:00Z',
        createdAt: '2026-07-14T12:06:00Z',
        updatedAt: '2026-07-14T12:06:00Z',
      }
      deliveries.unshift(delivery)
      await fulfill(route, delivery, 202)
      return
    }
    if (url.pathname === '/api/v1/notifications/deliveries' && request.method() === 'GET') {
      await fulfill(route, deliveries)
      return
    }
    await route.fallback()
  })
}

test('alert center handles incidents, rules, and notification configuration', async ({ page }) => {
  const consoleErrors: string[] = []
  page.on('console', (message) => { if (message.type() === 'error') consoleErrors.push(message.text()) })
  await mockAlertCenter(page)
  await page.goto('/events')

  await expect(page.getByRole('heading', { name: '告警与事件' })).toBeVisible()
  await expect(page.getByText('实例离线：NewAPI Edge')).toBeVisible()
  await page.locator('.alert-incident-row').click()
  await expect(page.getByRole('dialog').getByRole('heading', { name: '实例离线：NewAPI Edge' })).toBeVisible()
  await expect(page.getByText('检测到告警条件，事件已创建')).toBeVisible()
  await page.getByRole('button', { name: '确认', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('告警已确认')
  await expect(page.getByRole('dialog').getByText('严重 · 已确认', { exact: true })).toBeVisible()
  await page.getByRole('button', { name: '关闭' }).click()

  await page.getByRole('tab', { name: '规则' }).click()
  const budgetRule = page.locator('.alert-rule-row').filter({ hasText: '月度成本预算' })
  await expect(budgetRule).toContainText('$100.00')
  await budgetRule.locator('.switch-control').click()
  await expect(page.getByRole('status')).toContainText('月度成本预算 已启用')

  await page.getByRole('tab', { name: '通知' }).click()
  await page.getByRole('button', { name: '添加渠道' }).click()
  const channelDialog = page.getByRole('dialog')
  await channelDialog.getByLabel('渠道名称').fill('Ops webhook')
  await channelDialog.getByLabel('Webhook URL').fill('https://hooks.example.test/relayctl')
  await channelDialog.getByLabel('HMAC Secret（可选）').fill('browser-only-secret')
  await channelDialog.getByRole('button', { name: '保存渠道' }).click()
  await expect(page.getByText('hooks.example.test')).toBeVisible()
  await expect(page.getByText('browser-only-secret')).toHaveCount(0)
  await page.locator('.notification-channel-row').getByRole('button', { name: '测试' }).click()
  await expect(page.getByRole('status')).toContainText('测试通知已进入')
  await expect(page.getByText('测试通知 · 第 0 次')).toBeVisible()

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})
