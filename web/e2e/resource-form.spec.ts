import { expect, test } from '@playwright/test'

test('fixed resource form guards one-time secrets, preserves focus, and refreshes failed operations', async ({ context, page }, testInfo) => {
  const runtimeMessages: string[] = []
  const resourceId = 'cli-config-1'
  let revision = 'rev-1'
  let previewAttempts = 0
  let executeAttempts = 0
  let detailRequests = 0
  let executedValues: Record<string, unknown> | null = null
  let operationHistory: Array<Record<string, unknown>> = []

  page.on('console', (message) => {
    if (message.type() === 'error' || message.type() === 'warning') runtimeMessages.push(message.text())
  })
  page.on('pageerror', (error) => runtimeMessages.push(error.message))
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: 'http://127.0.0.1:15173' })

  const resource = {
    id: resourceId,
    instanceId: '00000000-0000-4000-8000-000000000103',
    kind: 'cli_config',
    externalId: 'configuration',
    displayName: 'CLIProxyAPI configuration',
    status: 'active',
    attributes: {
      usageStatisticsEnabled: true,
      requestRetry: 2,
      maxRetryIntervalSeconds: 30,
      forceModelPrefix: false,
      websocketAuth: true,
      routingStrategy: 'round-robin',
      quotaSwitchProject: true,
      quotaSwitchPreviewModel: false,
    },
    firstSeenAt: '2026-07-15T00:00:00Z',
    lastSeenAt: '2026-07-15T01:00:00Z',
    assessment: { availability: 'available', needsAttention: false, stale: false, reasons: [] },
  }
  const instance = {
    id: resource.instanceId,
    kind: 'cliproxyapi',
    measurementLayer: 'upstream',
    name: 'CPA Node 01',
    baseUrl: 'https://cpa.example.invalid',
    enabled: true,
    verifyTls: true,
    timeoutMs: 8000,
    collectionIntervalSeconds: 60,
    status: 'healthy',
    latencyMs: 88,
    version: '7.2.72',
    lastSeenAt: '2026-07-15T01:00:00Z',
    capabilities: ['health', 'auth_files', 'cli_config'],
    credentialConfigured: true,
    configRevision: 1,
    createdAt: '2026-07-15T00:00:00Z',
    updatedAt: '2026-07-15T00:00:00Z',
  }
  const definition = { id: 'configuration', label: '固定配置', description: '修改 CLIProxyAPI 的安全运行参数', tone: 'warning' }

  const formPayload = () => ({
    id: 'configuration',
    label: '固定配置',
    description: '覆盖数字、布尔、单选、多选与命令字段',
    revision,
    fields: [
      { id: 'weight', label: '权重', type: 'number', required: true, min: 0, max: 100 },
      { id: 'requestRetry', label: '请求重试次数', type: 'integer', required: true, min: 0, max: 10 },
      { id: 'usageStatisticsEnabled', label: '用量统计', type: 'boolean', required: true },
      { id: 'routingStrategy', label: '路由策略', type: 'select', required: true, options: [{ value: 'round-robin', label: '轮询' }, { value: 'fill-first', label: '优先填满' }] },
      { id: 'groups', label: '可用分组', type: 'select', required: true, multiple: true, options: [{ value: 'default', label: '默认组' }, { value: 'premium', label: '高级组' }] },
      { id: 'operation', label: '操作', type: 'command', required: true, options: [{ value: 'rotate', label: '轮换' }, { value: 'delete', label: '删除' }] },
    ],
    values: { weight: 10, requestRetry: 2, usageStatisticsEnabled: true, routingStrategy: 'round-robin', groups: ['default'], operation: 'rotate' },
    warnings: ['变更会立即作用于远端实例'],
  })

  await page.route('**/api/v1/resources**', async (route) => {
    const request = route.request()
    const url = new URL(request.url())
    const formPath = `/api/v1/resources/${resourceId}/forms/configuration`
    if (url.pathname === `${formPath}/preview` && request.method() === 'POST') {
      previewAttempts += 1
      if (previewAttempts === 1) {
        revision = 'rev-2'
        await route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: { code: 'revision_conflict', message: '上游资源在预览后已发生变化，请重新载入表单' } }) })
        return
      }
      const input = request.postDataJSON() as { expectedRevision: string; values: Record<string, unknown> }
      expect(input.expectedRevision).toBe('rev-2')
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ data: {
          formId: 'configuration', actionLabel: '应用固定配置', revision: 'rev-2', changed: true,
          changedFields: ['weight', 'requestRetry', 'usageStatisticsEnabled', 'routingStrategy', 'groups'],
          before: formPayload().values,
          after: input.values,
          impact: { routingChanged: true, oneTimeSecret: true },
          warnings: ['该操作会立即重载路由配置'],
        } }),
      })
      return
    }
    if (url.pathname === formPath && request.method() === 'PATCH') {
      executeAttempts += 1
      const input = request.postDataJSON() as { expectedRevision: string; values: Record<string, unknown> }
      expect(input.expectedRevision).toBe('rev-2')
      executedValues = input.values
      if (executeAttempts === 1) {
        operationHistory = [{
          id: 'operation-failed', instanceId: instance.id, resourceId, actor: 'local-operator', action: 'form:configuration', actionLabel: '固定配置', status: 'failed', startedAt: '2026-07-15T01:00:30Z', finishedAt: '2026-07-15T01:00:31Z', durationMs: 1000, httpStatus: 409, errorCode: 'conflict', result: { changed: false },
        }]
        await route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: { code: 'conflict', message: '另一个管理任务正在更新该资源' } }) })
        return
      }
      const succeededOperation = { id: 'operation-1', instanceId: instance.id, resourceId, actor: 'local-operator', action: 'form:configuration', actionLabel: '固定配置', status: 'succeeded', startedAt: '2026-07-15T01:01:00Z', finishedAt: '2026-07-15T01:01:01Z', durationMs: 1000, result: { changed: true } }
      operationHistory = [succeededOperation, ...operationHistory]
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ data: {
          operation: succeededOperation,
          refreshScheduled: false,
          oneTimeSecret: 'sk-once-only-7Yp9',
        } }),
      })
      return
    }
    if (url.pathname === formPath && request.method() === 'GET') {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: formPayload() }) })
      return
    }
    if (url.pathname === `/api/v1/resources/${resourceId}`) {
      detailRequests += 1
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { resource, instance, actions: [], forms: [definition], operations: operationHistory } }) })
      return
    }
    if (url.pathname === '/api/v1/resources') {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ data: { items: [resource], total: 1, summary: { total: 1, available: 1, unavailable: 0, unknown: 0, attention: 0, stale: 0, retired: 0 }, pagination: { offset: 0, limit: 25, total: 1, hasMore: false } } }) })
      return
    }
    await route.fallback()
  })

  await page.goto('/resources')
  await expect(page).toHaveURL(/\/resources$/)
  await expect(page).toHaveTitle(/RelayCtl/i)
  await expect(page.locator('vite-error-overlay')).toHaveCount(0)
  await page.getByRole('button', { name: '查看 CLIProxyAPI configuration 详情' }).click()
  await expect(page.getByRole('heading', { name: '固定表单' })).toBeVisible()
  await page.locator('.resource-fixed-form-entry').click()
  await expect(page.getByRole('dialog', { name: '固定配置' })).toBeVisible()
  await expect.poll(() => page.locator('#root').evaluate((element) => (element as HTMLElement).inert)).toBe(true)
  await expect(page.getByRole('button', { name: '取消' })).toBeFocused()

  await page.getByLabel(/权重/).fill('30')
  await page.getByRole('button', { name: '预览变更' }).click()
  await expect(page.getByText('远端配置已发生变化，请重新载入表单后再次预览')).toBeVisible()
  await page.getByRole('button', { name: '重新载入' }).click()
  await expect(page.getByText('rev-2')).toBeVisible()
  await expect(page.getByRole('button', { name: '取消' })).toBeFocused()

  await page.getByLabel(/权重/).fill('30')
  await page.getByLabel(/请求重试次数/).fill('4')
  await page.getByRole('switch', { name: /用量统计/ }).uncheck()
  await page.getByLabel(/路由策略/).selectOption('fill-first')
  await page.getByRole('checkbox', { name: '高级组' }).check()
  await page.getByRole('radio', { name: '轮换' }).check()
  await page.getByRole('button', { name: '预览变更' }).click()
  await expect(page.getByText('将变更 5 个字段')).toBeVisible()
  await expect(page.getByRole('button', { name: '返回编辑' })).toBeFocused()
  await expect(page.getByRole('heading', { name: '字段差异' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '影响范围' })).toBeVisible()
  await page.locator('.resource-form-dialog').screenshot({ path: `C:/Users/p/AppData/Local/Temp/resource-form-${testInfo.project.name}-preview.png` })

  await page.getByText('我已核对差异与影响，确认执行“应用固定配置”').click()
  const detailRequestsBeforeFailure = detailRequests
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect(page.getByText('另一个管理任务正在更新该资源')).toBeVisible()
  await expect(page.getByText('远端配置已发生变化，请重新载入表单后再次预览')).toHaveCount(0)
  await expect(page.getByRole('button', { name: '重新载入' })).toHaveCount(0)
  await expect.poll(() => detailRequests).toBeGreaterThan(detailRequestsBeforeFailure)

  await page.getByRole('button', { name: '确认执行' }).click()
  await expect(page.getByRole('heading', { name: '一次性密钥' })).toBeVisible()
  await expect(page.getByText('sk-once-only-7Yp9')).toBeVisible()
  await expect(page.getByRole('button', { name: '复制一次性密钥' })).toBeFocused()
  await expect(page.getByRole('button', { name: '关闭固定表单（请先确认已安全保存密钥）' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '销毁显示并关闭' })).toBeDisabled()

  await page.keyboard.press('Escape')
  await expect(page.getByText('sk-once-only-7Yp9')).toBeVisible()
  await page.locator('.resource-form-backdrop').click({ position: { x: 4, y: 4 } })
  await expect(page.getByText('sk-once-only-7Yp9')).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(page.getByRole('button', { name: '复制一次性密钥' })).toBeFocused()

  await page.getByRole('button', { name: '复制一次性密钥' }).click()
  await expect(page.getByText('已复制到剪贴板')).toBeVisible()
  expect(executedValues).toMatchObject({ weight: 30, requestRetry: 4, usageStatisticsEnabled: false, routingStrategy: 'fill-first', groups: ['default', 'premium'], operation: 'rotate' })
  await page.locator('.resource-form-dialog').screenshot({ path: `C:/Users/p/AppData/Local/Temp/resource-form-${testInfo.project.name}-secret.png` })

  await page.getByRole('checkbox', { name: '我已复制或安全保存此密钥，确认关闭后无需再次查看' }).check()
  await expect(page.getByRole('button', { name: '销毁显示并关闭' })).toBeEnabled()
  await page.getByRole('button', { name: '销毁显示并关闭' }).click()
  await expect(page.getByRole('heading', { name: '一次性密钥' })).toHaveCount(0)
  await expect.poll(() => page.locator('#root').evaluate((element) => (element as HTMLElement).inert)).toBe(false)
  await expect(page.locator('.resource-fixed-form-entry')).toBeFocused()
  await expect(page.locator('.resource-operation-list')).toContainText('HTTP 409')
  await expect(page.locator('.resource-operation-list')).toContainText('conflict')
  await page.locator('.resource-fixed-form-entry').click()
  await expect.poll(() => page.locator('#root').evaluate((element) => (element as HTMLElement).inert)).toBe(true)
  await expect(page.getByText('sk-once-only-7Yp9')).toHaveCount(0)
  await page.getByRole('button', { name: '关闭固定表单' }).click()
  await expect.poll(() => page.locator('#root').evaluate((element) => (element as HTMLElement).inert)).toBe(false)

  const bodyFitsViewport = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)
  expect(bodyFitsViewport).toBe(true)
  expect(runtimeMessages.filter((message) => !message.includes('409 (Conflict)'))).toEqual([])
  expect(runtimeMessages.filter((message) => message.includes('409 (Conflict)'))).toHaveLength(2)
})
