import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'

for (const width of [375, 1440]) {
  test(`网络状态可筛选节点、返回保留来源视图，布局适配 ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: width < 600 ? 850 : 1024 })
    await page.emulateMedia({ colorScheme: width < 600 ? 'dark' : 'light' })
    const data = fixtures(Date.now())
    await page.addInitScript(value => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({
      ...value, requests: {}, signedIn: true,
    })), data)
    await page.goto('/')
    const monitor = page.getByRole('region', { name: '网络状态', exact: true })
    const degraded = data.nodes.filter(node => node.status === 'degraded')
    await expect(monitor.getByRole('link', { name: `需关注 ${degraded.length}`, exact: true })).toBeVisible()
    await expect(monitor.locator('.signal-dial-number')).toHaveText(`${data.nodes.filter(n => n.status === 'online').length}/${data.nodes.length}`)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    await page.screenshot({ path: info.outputPath('overview.png'), fullPage: true, animations: 'disabled' })

    await monitor.getByRole('link', { name: `需关注 ${degraded.length}`, exact: true }).click()
    await expect(page).toHaveURL(/\/nodes\?status=degraded$/)
    const directory = page.getByRole('region', { name: '节点目录' })
    await expect(directory.locator('.signal-node-count')).toHaveText(`匹配 ${degraded.length} 台`)
    if (width >= 1200) {
      await expect(page.getByRole('button', { name: '退出登录', exact: true }).locator('svg')).toHaveCSS('stroke', 'rgb(186, 199, 189)')
    }
    if (degraded.length) {
      await directory.getByRole('link', { name: new RegExp(degraded[0].name) }).click()
      await expect(page.getByRole('heading', { name: degraded[0].name, exact: true })).toBeVisible()
      await page.getByRole('link', { name: '返回节点列表' }).click()
      await expect(page).toHaveURL(/\/nodes\?status=degraded$/)
    }
    await page.goto('/nodes')
    await expect(directory.locator('.signal-node-count')).toHaveText(`匹配 ${data.nodes.length} 台`)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    await page.screenshot({ path: info.outputPath('nodes.png'), fullPage: true, animations: 'disabled' })
  })
}
