import { expect, test } from '@playwright/test'
import path from 'node:path'

test('governance keeps suggestion submission and explicit approval as separate safe steps', async ({ page }, testInfo) => {
  const consoleErrors: string[] = []
  const consoleWarnings: string[] = []
  const writes: string[] = []
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
    if (message.type() === 'warning') consoleWarnings.push(message.text())
  })
  const screenshotDir = process.env.GOVERNANCE_SCREENSHOT_DIR
  const screenshot = async (state: string) => {
    if (!screenshotDir) return
    await page.screenshot({
      path: path.join(screenshotDir, `governance-${testInfo.project.name}-${state}.png`),
      fullPage: false,
    })
  }

  const suggestion = {
    id: '00000000-0000-4000-9000-000000007701',
    sourceType: 'config_drift',
    sourceId: '00000000-0000-4000-9000-000000007702',
    instanceId: '00000000-0000-4000-8000-000000000101',
    instanceName: 'NewAPI Edge',
    platform: 'newapi',
    resourceId: '00000000-0000-4000-9000-000000007703',
    resourceName: 'Primary OpenAI channel',
    resourceKind: 'channel',
    actionType: 'resource_form',
    formId: 'channel-routing',
    title: '修复配置漂移：Primary OpenAI channel',
    reason: '字段 weight 与期望状态不一致',
    proposedValues: { weight: 20, priority: 0, models: ['gpt-4.1'], groups: ['default'] },
    confidence: 'exact',
    status: 'suggested',
    createdAt: '2026-07-15T08:00:00Z',
    updatedAt: '2026-07-15T08:00:00Z',
  }
  const drift = {
    id: suggestion.sourceId,
    templateId: '00000000-0000-4000-9000-000000007704',
    templateName: 'NewAPI 标准路由',
    snapshotId: '00000000-0000-4000-9000-000000007705',
    instanceId: suggestion.instanceId,
    instanceName: suggestion.instanceName,
    platform: 'newapi',
    resourceId: suggestion.resourceId,
    resourceName: suggestion.resourceName,
    resourceKind: 'channel',
    formId: 'channel-routing',
    fieldPath: 'weight',
    severity: 'warning',
    status: 'open',
    expectedValue: 20,
    actualValue: 10,
    firstDetectedAt: '2026-07-15T08:00:00Z',
    lastDetectedAt: '2026-07-15T08:00:00Z',
    updatedAt: '2026-07-15T08:00:00Z',
  }
  const snapshot = {
    id: drift.snapshotId,
    instanceId: suggestion.instanceId,
    instanceName: suggestion.instanceName,
    platform: 'newapi',
    resourceId: suggestion.resourceId,
    resourceName: suggestion.resourceName,
    resourceKind: 'channel',
    formId: 'channel-routing',
    source: 'collection',
    values: { weight: 10, priority: 0, models: ['gpt-4.1'], groups: ['default'] },
    checksum: '0'.repeat(64),
    fieldCoverage: ['groups', 'models', 'priority', 'weight'],
    missingFields: [],
    observedAt: '2026-07-15T08:00:00Z',
    createdAt: '2026-07-15T08:00:00Z',
  }
  const window = {
    id: '00000000-0000-4000-9000-000000007706',
    name: '工作日低峰维护',
    instanceId: suggestion.instanceId,
    instanceName: suggestion.instanceName,
    timezone: 'Asia/Hong_Kong',
    weekdays: [1, 2, 3, 4, 5],
    startMinute: 120,
    durationMinutes: 60,
    enabled: true,
    revision: 1,
    createdBy: 'local-operator',
    updatedBy: 'local-operator',
    createdAt: '2026-07-15T07:00:00Z',
    updatedAt: '2026-07-15T07:00:00Z',
  }
  let suggestionStatus = 'suggested'
  let change: Record<string, unknown> | null = null

  function overview() {
    const changes = change ? [change] : []
    return {
      generatedAt: '2026-07-15T08:05:00Z',
      summary: {
        snapshots24h: 1,
        openDrifts: 1,
        criticalDrifts: 0,
        suggestions: suggestionStatus === 'suggested' ? 1 : 0,
        pendingApprovals: change?.status === 'pending_approval' ? 1 : 0,
        scheduledChanges: change?.status === 'approved' ? 1 : 0,
        failedChanges: 0,
      },
      snapshots: [snapshot],
      drifts: [drift],
      templates: [],
      suggestions: [{ ...suggestion, status: suggestionStatus, changeId: change?.id }],
      changes,
      maintenanceWindows: [window],
      runbooks: [],
    }
  }

  await page.route('**/api/v1/governance/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    if (request.method() === 'GET' && path === '/api/v1/governance/overview') {
      await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: overview() }) })
      return
    }
    if (request.method() === 'POST' && path.endsWith(`/suggestions/${suggestion.id}/submit`)) {
      writes.push(path)
      const input = request.postDataJSON() as { maintenanceWindowId?: string; autoRollback?: boolean }
      expect(input).toEqual({ maintenanceWindowId: window.id, autoRollback: true })
      suggestionStatus = 'submitted'
      change = {
        id: '00000000-0000-4000-9000-000000007707',
        suggestionId: suggestion.id,
        instanceId: suggestion.instanceId,
        instanceName: suggestion.instanceName,
        platform: suggestion.platform,
        resourceId: suggestion.resourceId,
        resourceName: suggestion.resourceName,
        resourceKind: suggestion.resourceKind,
        actionType: suggestion.actionType,
        formId: suggestion.formId,
        actionLabel: '更新渠道路由',
        expectedRevision: 'revision-1',
        values: { weight: 20, priority: 0, models: ['gpt-4.1'], groups: ['default'] },
        beforeValues: { weight: 10, priority: 0, models: ['gpt-4.1'], groups: ['default'] },
        afterValues: { weight: 20, priority: 0, models: ['gpt-4.1'], groups: ['default'] },
        rollbackValues: { weight: 10, priority: 0, models: ['gpt-4.1'], groups: ['default'] },
        status: 'pending_approval',
        maintenanceWindowId: window.id,
        autoRollback: true,
        requestedBy: 'local-operator',
        revision: 1,
        result: {},
        requestedAt: '2026-07-15T08:06:00Z',
        updatedAt: '2026-07-15T08:06:00Z',
        timeline: [{
          id: 1,
          changeId: '00000000-0000-4000-9000-000000007707',
          type: 'requested',
          actor: 'local-operator',
          message: '自动化建议已提交审批',
          details: {},
          occurredAt: '2026-07-15T08:06:00Z',
        }],
      }
      await route.fulfill({ status: 201, contentType: 'application/json', body: JSON.stringify({ data: change }) })
      return
    }
    if (request.method() === 'POST' && change && path.endsWith(`/changes/${change.id}/approve`)) {
      writes.push(path)
      change = {
        ...change,
        status: 'approved',
        approvedBy: 'local-operator',
        revision: 2,
        decidedAt: '2026-07-15T08:07:00Z',
        updatedAt: '2026-07-15T08:07:00Z',
        timeline: [
          ...(change.timeline as object[]),
          {
            id: 2,
            changeId: change.id,
            type: 'approved',
            actor: 'local-operator',
            message: '治理变更已批准，等待执行窗口',
            details: {},
            occurredAt: '2026-07-15T08:07:00Z',
          },
        ],
      }
      await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: change }) })
      return
    }
    await route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: { code: 'not_found' } }) })
  })

  await page.goto('/governance')
  await expect(page).toHaveURL(/\/governance$/)
  await expect(page).toHaveTitle(/RelayCtl/)
  await expect(page.getByRole('heading', { name: '配置治理与自动化' })).toBeVisible()
  await expect(page.getByText('建议优先模式')).toBeVisible()
  await expect(page.getByText('修复配置漂移：Primary OpenAI channel')).toBeVisible()
  await screenshot('suggestion')

  await page.getByRole('button', { name: '提交审批', exact: true }).click()
  const submitDialog = page.getByRole('dialog', { name: '提交治理审批' })
  await expect(submitDialog).toBeVisible()
  await submitDialog.getByLabel('维护窗口').selectOption(window.id)
  await submitDialog.getByRole('checkbox').nth(1).check()
  await submitDialog.getByRole('button', { name: '提交审批', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('建议已提交审批，尚未执行')
  await expect(page.getByRole('tab', { name: /变更与审批/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('.governance-change-row .change-status')).toHaveText('待审批')
  expect(writes).toEqual([`/api/v1/governance/suggestions/${suggestion.id}/submit`])

  await page.locator('.governance-change-row').click()
  const approveDialog = page.getByRole('dialog', { name: '更新渠道路由' })
  await expect(approveDialog.getByText('自动化建议已提交审批')).toBeVisible()
  await expect(page.getByRole('status')).toBeHidden()
  const approveButton = approveDialog.getByRole('button', { name: '明确批准' })
  await expect(approveButton).toBeDisabled()
  await approveDialog.getByRole('checkbox').check()
  await expect(approveButton).toBeEnabled()
  await screenshot('approval')
  await approveButton.click()
  await expect(page.getByRole('status')).toContainText('变更已明确批准并进入计划队列')
  await expect(page.locator('.governance-change-row .change-status')).toHaveText('已批准')
  expect(writes).toEqual([
    `/api/v1/governance/suggestions/${suggestion.id}/submit`,
    `/api/v1/governance/changes/${change?.id}/approve`,
  ])
  await screenshot('approved')

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
  expect(consoleWarnings).toEqual([])
})
