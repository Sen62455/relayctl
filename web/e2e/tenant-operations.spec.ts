import { expect, test } from '@playwright/test'

const now = '2026-07-15T08:00:00Z'
const tenantResourceId = '10000000-0000-4000-8000-000000000001'
const tokenResourceId = '10000000-0000-4000-8000-000000000002'
const instanceId = '00000000-0000-4000-8000-000000000101'

const budget = {
  resourceId: tenantResourceId,
  instanceId,
  tenantExternalId: '42',
  amountMicrounits: 100_000_000,
  currency: 'USD',
  period: 'monthly',
  warningPercent: 80,
  revision: 1,
  updatedBy: 'local-operator',
  updatedAt: now,
}

const pendingApproval = {
  id: '20000000-0000-4000-8000-000000000001',
  instanceId,
  instanceName: 'NewAPI Edge',
  platform: 'newapi',
  resourceId: tokenResourceId,
  resourceName: 'Alpha admin token',
  formId: 'token-quota',
  formLabel: 'Token 剩余额度',
  requestedBy: 'local-operator',
  status: 'pending',
  expectedRevision: 'token-revision-1',
  values: { quotaUsd: 50 },
  preview: {
    formId: 'token-quota',
    actionLabel: '更新 Token 剩余额度',
    revision: 'token-revision-1',
    changed: true,
    changedFields: ['quotaUsd'],
    before: { quotaUsd: 25 },
    after: { quotaUsd: 50 },
    impact: { approvalRequired: true, administratorSelfOnly: true },
    warnings: ['批准后才会写入上游'],
  },
  result: {},
  revision: 1,
  requestedAt: '2026-07-15T07:30:00Z',
  timeline: [{
    id: 1,
    approvalId: '20000000-0000-4000-8000-000000000001',
    type: 'requested',
    actor: 'local-operator',
    message: '已提交审批',
    details: {},
    occurredAt: '2026-07-15T07:30:00Z',
  }],
}

const report = {
  generatedAt: now,
  from: '2026-06-15T08:00:00Z',
  to: now,
  summary: {
    tenants: 2,
    activeTenants: 2,
    credentials: 2,
    activeSubscriptions: 1,
    pendingApprovals: 1,
    budgetsAtRisk: 1,
    requests: 320,
    errors: 18,
    errorRatePercent: 5.625,
    revenue: { state: 'available', microunits: 40_000_000, currency: 'USD' },
    cost: { state: 'available', microunits: 28_000_000, currency: 'USD' },
    grossMargin: { state: 'available', microunits: 12_000_000, currency: 'USD' },
    grossMarginPercent: 30,
  },
  points: [
    { timestamp: '2026-07-13T00:00:00Z', revenue: { state: 'available', microunits: 11_000_000, currency: 'USD' }, cost: { state: 'available', microunits: 8_000_000, currency: 'USD' }, grossMargin: { state: 'available', microunits: 3_000_000, currency: 'USD' } },
    { timestamp: '2026-07-14T00:00:00Z', revenue: { state: 'available', microunits: 14_000_000, currency: 'USD' }, cost: { state: 'available', microunits: 10_000_000, currency: 'USD' }, grossMargin: { state: 'available', microunits: 4_000_000, currency: 'USD' } },
    { timestamp: '2026-07-15T00:00:00Z', revenue: { state: 'available', microunits: 15_000_000, currency: 'USD' }, cost: { state: 'available', microunits: 10_000_000, currency: 'USD' }, grossMargin: { state: 'available', microunits: 5_000_000, currency: 'USD' } },
  ],
  tenants: [
    {
      resourceId: tenantResourceId,
      instanceId,
      instanceName: 'NewAPI Edge',
      platform: 'newapi',
      externalId: '42',
      name: 'Tenant Alpha',
      status: 'active',
      balanceMicrounits: 24_000_000,
      currency: 'USD',
      credentialCount: 1,
      activeSubscriptionCount: 1,
      requests: 220,
      errors: 16,
      errorRatePercent: 7.27,
      revenue: { state: 'available', microunits: 30_000_000, currency: 'USD' },
      cost: { state: 'available', microunits: 22_000_000, currency: 'USD' },
      grossMargin: { state: 'available', microunits: 8_000_000, currency: 'USD' },
      grossMarginPercent: 26.67,
      burnRate7dMicrounits: 4_000_000,
      estimatedExhaustionAt: '2026-07-21T08:00:00Z',
      budget: { budget, spentMicrounits: 84_000_000, utilizationPercent: 84, state: 'warning', windowFrom: '2026-07-01T00:00:00Z', windowTo: '2026-08-01T00:00:00Z' },
      anomalyScore: 72,
      lastActivityAt: '2026-07-15T07:55:00Z',
      coverage: ['revenue', 'cost', 'requests'],
    },
    {
      resourceId: '10000000-0000-4000-8000-000000000010',
      instanceId: '00000000-0000-4000-8000-000000000104',
      instanceName: 'Sub2API HK',
      platform: 'sub2api',
      externalId: '84',
      name: 'Tenant Beta',
      status: 'active',
      balanceMicrounits: 90_000_000,
      currency: 'USD',
      credentialCount: 1,
      activeSubscriptionCount: 0,
      requests: 100,
      errors: 2,
      errorRatePercent: 2,
      revenue: { state: 'available', microunits: 10_000_000, currency: 'USD' },
      cost: { state: 'available', microunits: 6_000_000, currency: 'USD' },
      grossMargin: { state: 'available', microunits: 4_000_000, currency: 'USD' },
      grossMarginPercent: 40,
      burnRate7dMicrounits: 1_000_000,
      anomalyScore: 18,
      lastActivityAt: '2026-07-15T07:50:00Z',
      coverage: ['revenue', 'cost', 'requests'],
    },
  ],
  catalog: [
    { resourceId: tenantResourceId, instanceId, instanceName: 'NewAPI Edge', platform: 'newapi', kind: 'tenant_user', externalId: '42', name: 'Tenant Alpha', status: 'active', attributes: { balanceMicrounits: 24_000_000, currency: 'USD' }, lastSeenAt: now },
    { resourceId: tokenResourceId, instanceId, instanceName: 'NewAPI Edge', platform: 'newapi', kind: 'tenant_token', externalId: '7', tenantExternalId: '42', name: 'Alpha admin token', status: 'enabled', attributes: { balanceMicrounits: 25_000_000, currency: 'USD', maskedKey: 'sk-a********0001' }, lastSeenAt: now },
    { resourceId: '10000000-0000-4000-8000-000000000003', instanceId, instanceName: 'NewAPI Edge', platform: 'newapi', kind: 'tenant_subscription', externalId: '13', tenantExternalId: '42', name: 'Alpha Pro subscription', status: 'active', attributes: { planId: 3, amountTotalMicrounits: 100_000_000, amountUsedMicrounits: 40_000_000, currency: 'USD' }, lastSeenAt: now },
    { resourceId: '10000000-0000-4000-8000-000000000004', instanceId, instanceName: 'NewAPI Edge', platform: 'newapi', kind: 'redemption_code', externalId: '21', name: 'July campaign', status: 'enabled', attributes: { maskedCode: 'ABCD********WXYZ', amountMicrounits: 10_000_000, currency: 'USD' }, lastSeenAt: now },
    { resourceId: '10000000-0000-4000-8000-000000000005', instanceId, instanceName: 'NewAPI Edge', platform: 'newapi', kind: 'subscription_plan', externalId: '3', name: 'Pro monthly', status: 'enabled', attributes: { priceMicrounits: 20_000_000, currency: 'USD' }, lastSeenAt: now },
    { resourceId: '10000000-0000-4000-8000-000000000006', instanceId: '00000000-0000-4000-8000-000000000104', instanceName: 'Sub2API HK', platform: 'sub2api', kind: 'tenant_user', externalId: '84', name: 'Tenant Beta', status: 'active', attributes: { balanceMicrounits: 90_000_000, rpmEffectiveLimit: 120, currency: 'USD' }, lastSeenAt: now },
    { resourceId: '10000000-0000-4000-8000-000000000007', instanceId: '00000000-0000-4000-8000-000000000104', instanceName: 'Sub2API HK', platform: 'sub2api', kind: 'platform_quota', externalId: '84:openai', tenantExternalId: '84', name: 'OpenAI quota', status: 'configured', attributes: { platform: 'openai', dailyLimitUsd: 30, weeklyLimitUsd: 150 }, lastSeenAt: now },
  ],
  coverage: [
    { instanceId, instanceName: 'NewAPI Edge', platform: 'newapi', users: 'complete', credentials: 'partial', subscriptions: 'complete', revenue: 'observed', cost: 'observed', reason: 'Token 仅覆盖当前管理员', lastSeenAt: now },
    { instanceId: '00000000-0000-4000-8000-000000000104', instanceName: 'Sub2API HK', platform: 'sub2api', users: 'complete', credentials: 'complete', subscriptions: 'complete', revenue: 'observed', cost: 'observed', lastSeenAt: now },
  ],
}

test('tenant operations renders economics and routes protected changes through approval', async ({ page }) => {
  const consoleErrors: string[] = []
  let approvalCreated = false
  let budgetUpdated = false
  let directMutationAttempted = false
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  })

  await page.route(/\/api\/v1\/tenant-operations(?:\?.*)?$/, async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: report }) })
  })
  await page.route(/\/api\/v1\/management\/approvals(?:\?.*)?$/, async (route) => {
    if (route.request().method() === 'POST') {
      approvalCreated = true
      await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify({ data: pendingApproval }) })
      return
    }
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: [pendingApproval] }) })
  })
  await page.route(`**/api/v1/management/approvals/${pendingApproval.id}`, async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: pendingApproval }) })
  })
  await page.route(`**/api/v1/resources/${tokenResourceId}`, async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ data: {
        resource: { id: tokenResourceId, instanceId, kind: 'tenant_token', externalId: '7', displayName: 'Alpha admin token', status: 'enabled', attributes: {}, firstSeenAt: now, lastSeenAt: now },
        instance: { id: instanceId, kind: 'newapi', measurementLayer: 'edge', name: 'NewAPI Edge', baseUrl: 'https://newapi.example.invalid', enabled: true, verifyTls: true, timeoutMs: 8000, collectionIntervalSeconds: 60, status: 'healthy', capabilities: [], credentialConfigured: true, configRevision: 1, createdAt: now, updatedAt: now },
        actions: [],
        forms: [{ id: 'token-quota', label: 'Token 剩余额度', description: '固定字段并强制审批', tone: 'warning', requiresApproval: true }],
        operations: [],
      } }),
    })
  })
  await page.route(`**/api/v1/resources/${tokenResourceId}/forms/token-quota`, async (route) => {
    if (route.request().method() === 'PATCH') {
      directMutationAttempted = true
      await route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ error: { code: 'unexpected_write', message: 'direct mutation must not run' } }) })
      return
    }
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: {
      id: 'token-quota',
      label: 'Token 剩余额度',
      description: '固定字段并强制审批',
      revision: 'token-revision-1',
      requiresApproval: true,
      fields: [{ id: 'quotaUsd', label: '剩余额度 (USD)', type: 'number', required: true, min: 0, max: 1_000_000 }],
      values: { quotaUsd: 25 },
      warnings: ['批准后才会写入上游'],
    } }) })
  })
  await page.route(`**/api/v1/resources/${tokenResourceId}/forms/token-quota/preview`, async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: pendingApproval.preview }) })
  })
  await page.route(`**/api/v1/tenant-budgets/${tenantResourceId}`, async (route) => {
    budgetUpdated = true
    const body = route.request().postDataJSON()
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: { ...budget, ...body, revision: 2, updatedAt: now } }) })
  })

  await page.goto('/tenant-operations')
  await expect(page).toHaveTitle(/RelayCtl/)
  await expect(page.getByRole('heading', { name: '租户、令牌与计费运营' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '收入、成本与毛差趋势' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '异常调用排行' })).toBeVisible()
  await expect(page.locator('.tenant-kpi').filter({ hasText: '毛差' })).toContainText('$12.00')
  await expect(page.getByText('Tenant Alpha', { exact: true }).first()).toBeVisible()

  await page.getByRole('tab', { name: /Token \/ API Key/ }).click()
  await expect(page.getByText('Alpha admin token', { exact: true })).toBeVisible()
  await expect(page.getByText('Pro monthly', { exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '管理 Alpha admin token' }).click()
  const formDialog = page.getByRole('dialog', { name: 'Token 剩余额度' })
  await expect(formDialog).toBeVisible()
  await formDialog.getByLabel('剩余额度 (USD)').fill('50')
  await formDialog.getByRole('button', { name: '预览变更' }).click()
  await expect(formDialog.getByText('将变更 1 个字段')).toBeVisible()
  await formDialog.getByLabel(/确认提交审批/).check()
  await formDialog.getByRole('button', { name: '提交审批' }).click()
  await expect(page.getByRole('status')).toContainText('已提交审批')
  expect(approvalCreated).toBe(true)
  expect(directMutationAttempted).toBe(false)

  await page.getByRole('button', { name: '编辑 Tenant Alpha 的预算' }).click()
  const budgetDialog = page.getByRole('dialog', { name: '租户预算' })
  await expect(budgetDialog).toBeVisible()
  await budgetDialog.getByLabel('预算金额 (USD)').fill('150')
  await budgetDialog.getByRole('button', { name: '保存预算' }).click()
  await expect(page.getByRole('status')).toContainText('已更新 42 的租户预算')
  expect(budgetUpdated).toBe(true)

  await page.locator('.tenant-approval-row').first().click()
  const approvalDialog = page.getByRole('dialog', { name: 'Token 剩余额度' })
  await expect(approvalDialog.getByRole('heading', { name: '字段差异' })).toBeVisible()
  await expect(approvalDialog.getByRole('heading', { name: '审批时间线' })).toBeVisible()
  await approvalDialog.getByRole('button', { name: '关闭审批详情' }).click()

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})
