import { expect, test } from '@playwright/test'

test('unified request analysis renders metrics, correlations, risks, and editable SLO without overflow', async ({ page }) => {
  const consoleErrors: string[] = []
  page.on('console', (message) => {
    if (message.type() === 'error') consoleErrors.push(message.text())
  })

  await page.goto('/reliability')
  await expect(page).toHaveTitle(/RelayCtl/)
  await expect(page.getByRole('heading', { name: '统一请求分析与 SLO' })).toBeVisible()
  await expect(page.getByText('请求观测', { exact: true })).toBeVisible()
  await expect(page.getByText('边缘主口径', { exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '统一错误分类' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '跨平台请求关联' })).toBeVisible()
  await expect(page.getByText(/条精确/)).toBeVisible()
  await expect(page.getByRole('heading', { name: '异常检测' })).toBeVisible()
  await expect(page.getByRole('heading', { name: '故障时间线' })).toBeVisible()

  await page.getByRole('button', { name: '延迟', exact: true }).click()
  await expect(page.getByLabel('P95 延迟趋势图')).toBeVisible()
  await page.getByRole('button', { name: '错误率', exact: true }).click()
  await expect(page.getByLabel('错误率趋势图')).toBeVisible()
  await page.getByRole('button', { name: '6 小时' }).click()
  await expect(page.getByRole('button', { name: '6 小时' })).toHaveClass(/active/)

  await page.getByLabel('实例').selectOption('00000000-0000-4000-8000-000000000103')
  await expect(page.getByText('上游退化口径', { exact: true })).toBeVisible()
  await expect(page.locator('.reliability-source-row')).toHaveCount(1)
  await expect(page.locator('.reliability-source-row')).toContainText('CPA Node 01')
  await page.getByLabel('实例').selectOption('')
  await expect(page.getByText('边缘主口径', { exact: true })).toBeVisible()

  await page.getByRole('button', { name: '策略', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'SLO 策略' })
  await expect(dialog).toBeVisible()
  const target = dialog.getByLabel('成功率目标 (%)')
  await target.fill('89')
  expect(await target.evaluate((input: HTMLInputElement) => input.checkValidity())).toBe(false)
  await target.fill('99.5')
  await dialog.getByLabel('延迟目标 (ms)').fill('2500')
  await dialog.getByLabel('滚动窗口 (天)').fill('7')
  await dialog.getByRole('button', { name: '保存策略' }).click()
  await expect(page.getByRole('status')).toContainText('SLO 策略已更新')
  await expect(dialog).toBeHidden()
  await expect(page.locator('.slo-panel')).toContainText('7 天窗口')

  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
  expect(overflow).toBe(false)
  expect(consoleErrors).toEqual([])
})
