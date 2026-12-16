import { expect, test } from '@playwright/test'

const workspaces = [
  { path: '/', key: 'overview', title: '全局总览' },
  { path: '/nodes', key: 'nodes', title: '节点与协议' },
  { path: '/users', key: 'users', title: '用户与授权' },
  { path: '/usage?traffic_view=ledger&node=sg-01', key: 'ledger', title: '流量统计' },
  { path: '/alerts', key: 'alerts', title: '告警中心' },
  { path: '/operations', key: 'operations', title: '操作记录' },
  { path: '/settings?settings_view=health', key: 'settings', title: '系统与安全' },
] as const

for (const [width, scheme] of [[1440, 'light'], [375, 'dark']] as const) {
  test(`所有一级工作区首屏都能使用（${width}px / ${scheme}）`, async ({ page }, testInfo) => {
    test.setTimeout(60_000)
    const pageErrors: string[] = []
    page.on('pageerror', error => pageErrors.push(error.message))
    await page.setViewportSize({ width, height: width === 375 ? 880 : 1040 })
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' })
    for (const { path, key, title } of workspaces) {
      await page.goto(path)
      await expect(page.getByRole('main').getByRole('heading', { level: 1, name: title, exact: true })).toBeVisible()
      await expect(page.getByLabel('正在加载')).toHaveCount(0)
      await expect(page.locator('#main-content')).not.toContainText('页面暂时无法显示')
      expect(await page.evaluate(() => document.documentElement.scrollWidth), `${path} horizontal overflow`).toBeLessThanOrEqual(width)
      if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
        await page.evaluate(() => document.fonts.ready)
        await page.screenshot({ path: testInfo.outputPath(`${key}-${width}.png`), animations: 'disabled' })
      }
    }
    expect(pageErrors).toEqual([])
  })
}
