import { expect, test, type Page } from '@playwright/test'

const cpa = {
  id: '00000000-0000-4000-8000-000000000401', kind: 'cliproxyapi', measurementLayer: 'upstream',
  name: 'CPA Node', baseUrl: 'https://cpa.example.test', enabled: true, verifyTls: true,
  timeoutMs: 10_000, collectionIntervalSeconds: 300, status: 'healthy', version: 'v7.2.77',
  capabilities: ['cliproxyapi.plugins.read'], credentialConfigured: true, configRevision: 1,
  createdAt: '2026-07-15T08:00:00Z', updatedAt: '2026-07-15T08:00:00Z',
}

const plugin = {
  id: '00000000-0000-4000-8000-000000000402', instanceId: cpa.id, kind: 'plugin', externalId: 'cpamp',
  displayName: 'CPA Manager Plus', status: 'active', firstSeenAt: '2026-07-15T08:00:00Z', lastSeenAt: '2026-07-15T09:00:00Z',
  attributes: { pluginId: 'cpamp', recognizedCPAMP: true, version: '1.2.3', author: 'router-for-me' },
}

async function mockDiagnostics(page: Page) {
  await page.route('**/api/v1/dashboard/overview', (route) => route.fulfill({
    contentType: 'application/json', body: JSON.stringify({ data: {
      generatedAt: '2026-07-15T09:00:00Z', demoMode: false,
      summary: { overall: 'healthy', total: 1, healthy: 1, degraded: 0, down: 0 },
      metrics: [], timeseries: [], instances: [cpa], incidents: [],
    } }),
  }))
  await page.route('**/api/v1/system/readyz', (route) => route.fulfill({
    contentType: 'application/json', body: JSON.stringify({ status: 'ok', store: 'postgres', demoMode: false, checkedAt: '2026-07-15T09:00:00Z' }),
  }))
  await page.route('**/api/v1/diagnostics', (route) => route.fulfill({
    contentType: 'application/json', body: JSON.stringify({ data: {
      generatedAt: '2026-07-15T09:00:00Z',
      summary: { instances: 1, criticalFindings: 0, warningFindings: 1, unsupportedCapabilities: 1, plugins: 1, cpampPlugins: 1 },
      instances: [{
        instance: cpa,
        capabilities: [
          { instanceId: cpa.id, id: 'cliproxyapi.plugins.read', label: '插件清单读取', category: 'plugins', state: 'supported', access: 'read', method: 'GET', endpoint: '/v0/management/plugins', reason: '只读端点探测成功', evidence: 'HTTP 200', probedAt: '2026-07-15T09:00:00Z' },
          { instanceId: cpa.id, id: 'cliproxyapi.future.read', label: '未来端点', category: 'resources', state: 'missing', access: 'read', method: 'GET', endpoint: '/v0/management/future', reason: '当前实例未提供该端点', evidence: 'HTTP 404', probedAt: '2026-07-15T09:00:00Z' },
        ],
        streams: [
          { instanceId: cpa.id, instanceName: cpa.name, kind: 'cliproxyapi', stream: 'health', enabled: true, state: 'fresh', nextRunAt: '2026-07-15T09:05:00Z', failureCount: 0, lastSuccessAt: '2026-07-15T09:00:00Z', latestRun: { status: 'succeeded', startedAt: '2026-07-15T09:00:00Z', finishedAt: '2026-07-15T09:00:01Z', durationMs: 1000, rowsWritten: 1 } },
          { instanceId: cpa.id, instanceName: cpa.name, kind: 'cliproxyapi', stream: 'usage', enabled: true, state: 'fresh', nextRunAt: '2026-07-15T09:05:00Z', failureCount: 0, lastSuccessAt: '2026-07-15T09:00:00Z', latestRun: { status: 'succeeded', startedAt: '2026-07-15T09:00:00Z', finishedAt: '2026-07-15T09:00:01Z', durationMs: 1000, rowsWritten: 0 } },
        ],
        findings: [{ severity: 'warning', code: 'cpa_usage_zero_rows', title: 'CLIProxyAPI 用量专项诊断', detail: '滚动窗口内未观察到请求流量', recommendation: '确认近期流量', stream: 'usage' }],
        plugins: [plugin], managementLinks: [],
        cpaUsage: { state: 'needs_attention', summary: 'CPA 用量为 0 行：滚动窗口内未观察到请求流量', checks: [
          { id: 'statistics_enabled', label: '用量统计开关', state: 'pass', detail: 'usage-statistics-enabled=true' },
          { id: 'recent_traffic', label: '凭证近期请求', state: 'warning', detail: '3 个凭证共记录 0 次近期请求' },
        ] },
      }],
    } }),
  }))
  await page.route(`**/api/v1/resources/${plugin.id}/cpamp-link`, async (route) => {
    const body = route.request().postDataJSON()
    expect(body.mode).toBe('create')
    expect(body.adminKey).toBe('cpamp-admin-secret')
    await route.fulfill({ contentType: 'application/json', status: 201, body: JSON.stringify({ data: {
      plugin, cpaInstance: cpa,
      cpampInstance: { ...cpa, id: '00000000-0000-4000-8000-000000000403', kind: 'cpamp', name: 'CPA Manager Plus CPAMP' },
      relation: { id: '00000000-0000-4000-8000-000000000404', type: 'manages', sourceInstanceId: '00000000-0000-4000-8000-000000000403', sourceInstanceName: 'CPA Manager Plus CPAMP', sourceKind: 'cpamp', targetInstanceId: cpa.id, targetInstanceName: cpa.name, targetKind: 'cliproxyapi', enabled: true, trafficSharePercent: 100, createdAt: '2026-07-15T09:00:00Z', updatedAt: '2026-07-15T09:00:00Z' },
      created: true,
    } }) })
  })
}

test('diagnostics explains zero rows and creates a CPAMP relationship without overflow', async ({ page }) => {
  const consoleErrors: string[] = []
  page.on('console', (message) => { if (message.type() === 'error') consoleErrors.push(message.text()) })
  await mockDiagnostics(page)
  await page.goto('/diagnostics')

  await expect(page.getByRole('heading', { name: '能力发现与采集诊断' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'CLIProxyAPI 用量 0 行专项诊断' })).toBeVisible()
  await expect(page.getByText('滚动窗口内未观察到请求流量', { exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '实例能力矩阵' })).toBeVisible()
  await expect(page.getByText('当前实例未提供该端点')).toBeVisible()

  await page.getByRole('button', { name: '创建或关联' }).click()
  const dialog = page.getByRole('dialog', { name: 'CPA Manager Plus' })
  await dialog.getByLabel('CPAMP 管理密钥').fill('cpamp-admin-secret')
  await dialog.getByRole('button', { name: '创建并关联' }).click()
  await expect(page.getByRole('status')).toContainText('建立父子关系')
  await expect(page.getByText('cpamp-admin-secret')).toHaveCount(0)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})
