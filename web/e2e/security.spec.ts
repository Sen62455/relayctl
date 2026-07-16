import { expect, test } from '@playwright/test'

const viewerPassword = 'RelayCtl-viewer-password-42!'

test('owner can rotate an API Client secret with explicit confirmation', async ({ page }) => {
  const originalClient = {
    id: '70000000-0000-4000-8000-000000000001',
    name: 'E2E connector',
    tokenPrefix: 'rctl_old',
    permissions: ['dashboard.read', 'integrations.publish'],
    enabled: true,
    revision: 3,
    createdAt: '2026-07-16T08:00:00Z',
    updatedAt: '2026-07-16T08:00:00Z',
  }
  const rotatedClient = { ...originalClient, tokenPrefix: 'rctl_next', revision: 4, updatedAt: '2026-07-16T09:00:00Z' }
  let currentClient = originalClient
  let rotateRequests = 0

  await page.route('**/api/v1/security/api-clients**', async (route) => {
    const request = route.request()
    const pathname = new URL(request.url()).pathname
    if (pathname === '/api/v1/security/api-clients' && request.method() === 'GET') {
      await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: [currentClient] }) })
      return
    }
    if (pathname === `/api/v1/security/api-clients/${originalClient.id}/rotate` && request.method() === 'POST') {
      rotateRequests += 1
      expect(request.postDataJSON()).toEqual({ revision: 3 })
      currentClient = rotatedClient
      await route.fulfill({ contentType: 'application/json', body: JSON.stringify({ data: { client: rotatedClient, oneTimeSecret: 'rctl_secret_once_e2e' } }) })
      return
    }
    await route.fallback()
  })

  await page.goto('/security')
  await page.getByRole('tab', { name: 'API Client' }).click()
  await page.getByRole('button', { name: '创建 Client' }).click()
  const createDialog = page.getByRole('dialog', { name: '创建 API Client' })
  await expect(createDialog.getByText('查看总览', { exact: true })).toBeVisible()
  await expect(createDialog.getByText('推送集成事件', { exact: true })).toBeVisible()
  await expect(createDialog.getByText('查看设置', { exact: true })).toHaveCount(0)
  await expect(createDialog.getByText('查看用户', { exact: true })).toHaveCount(0)
  await createDialog.getByRole('button', { name: '关闭 API Client 表单' }).click()

  const clientRow = page.locator('.security-client-row').filter({ hasText: originalClient.name })
  await expect(clientRow).toContainText('rctl_old...')
  await clientRow.getByRole('button', { name: `轮换 ${originalClient.name} 的密钥` }).click()

  let confirmation = page.getByRole('alertdialog', { name: '轮换 API Client 密钥' })
  await expect(confirmation.getByText('旧密钥会立即失效')).toBeVisible()
  await expect(confirmation.getByRole('button', { name: '确认轮换' })).toBeDisabled()
  await confirmation.getByRole('button', { name: '取消' }).click()
  expect(rotateRequests).toBe(0)

  await clientRow.getByRole('button', { name: `轮换 ${originalClient.name} 的密钥` }).click()
  confirmation = page.getByRole('alertdialog', { name: '轮换 API Client 密钥' })
  await confirmation.getByRole('checkbox', { name: '我确认已准备好更新所有依赖连接' }).check()
  await confirmation.getByRole('button', { name: '确认轮换' }).click()

  const secretDialog = page.getByRole('dialog', { name: '保存一次性密钥' })
  await expect(secretDialog.getByText('rctl_secret_once_e2e', { exact: true })).toBeVisible()
  await expect(page.getByRole('status')).toContainText('API Client 密钥已轮换')
  await expect(clientRow).toContainText('rctl_next...')
  expect(rotateRequests).toBe(1)
  await secretDialog.getByRole('checkbox', { name: '我已安全保存此密钥' }).check()
  await secretDialog.getByRole('button', { name: '销毁显示并关闭' }).click()
  await expect(page.getByText('rctl_secret_once_e2e', { exact: true })).toHaveCount(0)
})

test('owner can inspect RBAC and operations without the settings.manage aggregate endpoint', async ({ page }) => {
  await page.goto('/security')

  await expect(page).toHaveURL(/\/security$/)
  await expect(page.getByRole('heading', { name: '安全与运维', exact: true })).toBeVisible()
  await expect(page.getByRole('tab', { name: '用户与角色' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '本地用户' })).toBeVisible()
  await expect(page.getByText('@e2e-owner', { exact: false })).toBeVisible()

  await page.getByRole('tab', { name: '数据与运维' }).click()
  await expect(page.getByRole('heading', { name: '数据保留与降采样' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '维护运行' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '版本与升级' })).toBeVisible()

	const updateRequest = page.waitForRequest((request) => request.method() === 'PUT' && request.url().endsWith('/api/v1/operations/retention'))
	await page.getByRole('button', { name: '保存策略' }).click()
	const retentionPayload = (await updateRequest).postDataJSON() as Record<string, unknown>
	expect(Object.keys(retentionPayload).sort()).toEqual([
		'collectionRunDays', 'configSnapshotDays', 'enabled', 'integrationEventDays',
		'rawRequestDays', 'revision', 'rollupDays', 'securityAuditDays',
	])
	expect(retentionPayload).not.toHaveProperty('updatedAt')
	expect(retentionPayload).not.toHaveProperty('updatedBy')
	await expect(page.getByRole('status')).toContainText('数据保留策略已更新')

  const maintenance = await page.context().request.get('/api/v1/operations/maintenance-runs?limit=100')
  expect(maintenance.status()).toBe(200)
})

test('viewer session receives only viewer routes and API permissions', async ({ page }, testInfo) => {
  const suffix = testInfo.project.name.replaceAll(/[^a-z0-9]/gi, '-').toLowerCase()
  const username = `rbac-${suffix}`
  const displayName = `RBAC ${testInfo.project.name}`
  const api = page.context().request

  const usersResponse = await api.get('/api/v1/security/users')
  expect(usersResponse.status()).toBe(200)
  const usersPayload = await usersResponse.json() as { data: Array<{ username: string }> }
  if (!usersPayload.data.some((user) => user.username === username)) {
    const createResponse = await api.post('/api/v1/security/users', {
      data: {
        username,
        displayName,
        password: viewerPassword,
        roleId: 'viewer',
        mustChangePassword: false,
      },
    })
    expect(createResponse.status()).toBe(201)
  }

  // Keep the setup project's owner session valid for the following viewport;
  // this test only switches the current isolated browser context to the viewer.
  await page.context().clearCookies({ name: 'relayctl_session' })
  await page.goto('/login')
  await page.getByPlaceholder('relayctl-admin').fill(username)
  await page.getByPlaceholder('输入密码').fill(viewerPassword)
  await page.getByRole('button', { name: '登录', exact: true }).click()

  await expect(page).toHaveURL(/\/$/)
  await expect(page.getByRole('heading', { name: '统一总览', exact: true })).toBeVisible()
  const statusResponse = await api.get('/api/v1/auth/status')
  expect(statusResponse.status()).toBe(200)
  const statusPayload = await statusResponse.json() as { data: { principal?: { displayName?: string; roleId?: string } } }
  expect(statusPayload.data.principal?.displayName).toBe(displayName)
  expect(statusPayload.data.principal?.roleId).toBe('viewer')
  await expect(page.getByRole('navigation', { name: '主导航' }).getByText('安全与运维')).toHaveCount(0)

  const dashboardResponse = await api.get('/api/v1/dashboard/overview')
  expect(dashboardResponse.status()).toBe(200)
  const usersDenied = await api.get('/api/v1/security/users')
  expect(usersDenied.status()).toBe(403)
  const maintenanceDenied = await api.get('/api/v1/operations/maintenance-runs?limit=100')
  expect(maintenanceDenied.status()).toBe(403)

  await page.goto('/security')
  await expect(page.getByRole('heading', { name: '没有访问权限' })).toBeVisible()
})
