import { expect, test } from '@playwright/test'
import { readFileSync } from 'node:fs'
import type PaletteShape from '../src/styles/palette.json'
import { fixtures } from '../src/demo/fixtures'

const palette = JSON.parse(readFileSync(new URL('../src/styles/palette.json', import.meta.url), 'utf8')) as typeof PaletteShape
const rgb = (hex: string) => `rgb(${[1, 3, 5].map(i => Number.parseInt(hex.slice(i, i + 2), 16)).join(', ')})`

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
    await expect(monitor.locator('.atlas-health-figure')).toHaveText(`${data.nodes.filter(n => n.status === 'online').length}/${data.nodes.length}`)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('overview.png'), fullPage: true, animations: 'disabled' })

    await monitor.getByRole('link', { name: `需关注 ${degraded.length}`, exact: true }).click()
    await expect(page).toHaveURL(/\/nodes\?status=degraded$/)
    const directory = page.getByRole('region', { name: '节点目录' })
    await expect(directory.locator('.directory-count')).toHaveText(`匹配 ${degraded.length} 台`)
    if (width >= 1200) {
      await expect(page.getByRole('button', { name: '退出登录', exact: true }).locator('svg')).toHaveCSS('stroke', rgb(palette.light.sidebarMuted))
    }
    if (degraded.length) {
      await directory.getByRole('link', { name: new RegExp(degraded[0].name) }).click()
      await expect(page.getByRole('heading', { name: degraded[0].name, exact: true })).toBeVisible()
      await page.getByRole('link', { name: '返回节点列表' }).click()
      await expect(page).toHaveURL(/\/nodes\?status=degraded$/)
    }
    await page.goto('/nodes')
    await expect(directory.locator('.directory-count')).toHaveText(`匹配 ${data.nodes.length} 台`)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
    if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('nodes.png'), fullPage: true, animations: 'disabled' })
  })
}

test('地区地球可旋转、选择跨洲地区，并有等价列表和未定位降级', async ({ page }) => {
  const data = fixtures(Date.now())
  data.nodes[0].region = 'custom-edge'
  data.nodes[0].location = '自定义机房'
  await page.addInitScript(value => sessionStorage.setItem('sbctl-f0-synthetic-state-v1', JSON.stringify({
    ...value, requests: {}, signedIn: true,
  })), data)
  await page.goto('/')
  const canvas = page.locator('.atlas-globe')
  await expect(canvas).toBeVisible()
  const snapshot = () => canvas.evaluate((element: HTMLCanvasElement) => element.toDataURL())
  await expect.poll(() => canvas.evaluate((element: HTMLCanvasElement) =>
    element.getContext('2d')?.getImageData(element.width / 2, element.height / 2, 1, 1).data[3] ?? 0)).toBeGreaterThan(0)
  const initial = await snapshot()
  await page.getByRole('button', { name: '向右转动地球' }).click()
  await expect.poll(snapshot).not.toBe(initial)
  await page.getByRole('button', { name: '重置地球视角' }).click()
  await expect.poll(snapshot).toBe(initial)
  const bounds = (await canvas.boundingBox())!
  await page.mouse.move(bounds.x + bounds.width * .52, bounds.y + bounds.height * .50)
  await page.mouse.down()
  await page.mouse.move(bounds.x + bounds.width * .64, bounds.y + bounds.height * .50, { steps: 6 })
  await page.mouse.up()
  await expect.poll(snapshot).not.toBe(initial)

  const select = page.getByRole('combobox', { name: '选择地区' })
  await select.selectOption('us')
  await expect(page.getByRole('link', { name: '查看节点', exact: true })).toHaveAttribute('href', '/nodes?region=us')
  await expect.poll(snapshot).not.toBe(initial)
  await select.selectOption('custom-edge')
  await expect(page.getByText('未标注地理位置')).toBeVisible()
  await expect(page.getByRole('link', { name: '查看节点', exact: true })).toHaveAttribute('href', '/nodes?region=custom-edge')

  await page.getByRole('button', { name: '列表', exact: true }).click()
  await expect(canvas).toHaveCount(0)
  await page.locator('.atlas-region-list').getByRole('link', { name: /美国/ }).click()
  await expect(page).toHaveURL(/\/nodes\?region=us$/)
  await expect(page.getByRole('region', { name: '节点目录' })).toContainText('匹配 3 台')
})
