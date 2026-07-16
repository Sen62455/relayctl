import { expect, test } from '@playwright/test'

test('topology configures, updates, disables, and deletes a route without overflow', async ({ page }, testInfo) => {
  const consoleErrors: string[] = []
  const marker = `E2E ${testInfo.project.name}`
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  })

  await page.goto('/')
  await page.locator('a[href="/topology"]:visible').first().click()
  await expect(page).toHaveURL(/\/topology$/)
  await expect(page).toHaveTitle(/RelayCtl/)
  await expect(page.getByRole('heading', { name: '拓扑与成本归因' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '路由链路' })).toBeVisible()

  const rangeResponse = page.waitForResponse((response) => {
    const url = new URL(response.url())
    return url.pathname === '/api/v1/topology' && url.searchParams.has('from') && response.status() === 200
  })
  await page.getByRole('button', { name: '30 天' }).click()
  const rangeURL = new URL((await rangeResponse).url())
  const rangeDays = (Date.parse(rangeURL.searchParams.get('to') || '') - Date.parse(rangeURL.searchParams.get('from') || '')) / 86_400_000
  expect(rangeDays).toBe(30)

  await page.getByRole('button', { name: '添加关系' }).click()
  const createDialog = page.getByRole('dialog', { name: '添加关系' })
  await expect(createDialog).toBeVisible()
  await createDialog.getByLabel('目标实例').selectOption({ label: 'CPA Node 01' })
  await createDialog.getByLabel('流量份额（%）').fill('80')
  await createDialog.getByLabel('备注').fill(`${marker} initial`)
  await createDialog.getByRole('button', { name: '保存关系' }).click()
  await expect(page.getByRole('status')).toContainText('关系已创建')

  const relationRow = page.locator('.relation-row').filter({ hasText: `${marker} initial` })
  await expect(relationRow).toContainText('NewAPI Edge → CPA Node 01')
  await relationRow.locator('.switch-control').click()
  await expect(page.getByRole('status')).toContainText('关系已停用')
  await expect(relationRow.getByRole('checkbox')).not.toBeChecked()

  await relationRow.getByRole('button', { name: '编辑 NewAPI Edge' }).click()
  const editDialog = page.getByRole('dialog', { name: '编辑关系' })
  await editDialog.getByLabel('流量份额（%）').fill('65')
  await editDialog.getByLabel('备注').fill(`${marker} updated`)
  await editDialog.getByText('启用关系', { exact: true }).click()
  await editDialog.getByRole('button', { name: '保存关系' }).click()
  await expect(page.getByRole('status')).toContainText('关系已更新')

  const updatedRow = page.locator('.relation-row').filter({ hasText: `${marker} updated` })
  await expect(updatedRow.getByRole('checkbox')).toBeChecked()
  await expect(page.locator('.chain-arrow')).toContainText('65%')

  await updatedRow.getByRole('button', { name: '删除 NewAPI Edge' }).click()
  const deleteDialog = page.getByRole('alertdialog', { name: '删除拓扑关系' })
  await expect(deleteDialog.getByText('归因历史不会被改写')).toBeVisible()
  await deleteDialog.getByRole('button', { name: '删除关系' }).click()
  await expect(page.getByRole('status')).toContainText('关系已删除')
  await expect(page.getByText(`${marker} updated`)).toHaveCount(0)

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})
