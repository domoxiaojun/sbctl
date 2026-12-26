import { expect, test } from '@playwright/test'
import { readFileSync } from 'node:fs'
import type PaletteShape from '../src/styles/palette.json'

const palette = JSON.parse(readFileSync(new URL('../src/styles/palette.json', import.meta.url), 'utf8')) as typeof PaletteShape

const rgb = (hex: string) => `rgb(${[1, 3, 5].map(i => Number.parseInt(hex.slice(i, i + 2), 16)).join(', ')})`

for (const mode of ['light', 'dark'] as const) test(`${mode} 全站共享导航、中文字体和配色`, async ({ page }, info) => {
  await page.emulateMedia({ colorScheme: mode, reducedMotion: 'reduce' })
  await page.goto('/')
  const nav = page.getByRole('navigation', { name: '主导航' })
  const p = palette[mode]
  await expect(page.locator('.console-sidebar')).toHaveCSS('background-color', rgb(p.sidebar))
  await expect(page.locator('body')).toHaveCSS('color', rgb(p.foreground))
  const fontStatus = await page.evaluate(async () => {
    const faces = await Promise.all([
      document.fonts.load('400 14px "LXGW 975 Yuan SC"', '节点与协议'),
      document.fonts.load('600 18px "LXGW 975 Yuan SC"', '授权与订阅'),
      document.fonts.load('500 24px "Nunito"', '0.42 Mb/s'),
    ])
    return {
      loaded: faces.map(group => group.some(face => face.status === 'loaded')),
      computed: getComputedStyle(document.body).fontFamily,
    }
  })
  expect(fontStatus.loaded).toEqual([true, true, true])
  expect(fontStatus.computed).toContain('LXGW 975 Yuan SC')
  expect(fontStatus.computed).toContain('Nunito')
  await expect(page.locator('.atlas-globe')).toBeVisible()
  await page.waitForFunction(() => {
    const canvas = document.querySelector<HTMLCanvasElement>('.atlas-globe')
    return !!canvas?.getContext('2d')?.getImageData(canvas.width / 2, canvas.height / 2, 1, 1).data[3]
  })
  await expect(page.locator('.atlas-telemetry')).toHaveCSS('background-color', rgb(p.atlasInset))
  const geometry = await page.evaluate(() => ({
    page: document.querySelector('.console-shell')!.getBoundingClientRect().height,
    rail: document.querySelector('.console-sidebar')!.getBoundingClientRect().height,
    viewport: innerHeight,
  }))
  expect(geometry.page).toBeGreaterThan(geometry.viewport)
  expect(geometry.rail).toBeCloseTo(geometry.page, 0)
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
  await expect(nav.getByRole('link', { name: '总览', exact: true })).toBeInViewport()
  await expect(page.getByRole('button', { name: '退出登录' })).toBeInViewport()
  await page.evaluate(() => window.scrollTo(0, 0))
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('overview.png'), fullPage: true, animations: 'disabled' })

  for (const route of ['节点与协议', '用户与授权', '流量统计', '告警中心', '操作记录', '系统与安全']) {
    await nav.getByRole('link', { name: route, exact: true }).click()
    await expect(page.getByRole('heading', { name: route, exact: true })).toBeVisible()
    await expect(page.locator('.console-sidebar')).toHaveCSS('background-color', rgb(p.sidebar))
    await expect(page.locator('.console-nav-link[data-selected=true]')).toHaveCSS('background-color', rgb(p.sidebarAccent))
    await expect(page.getByRole('heading', { name: route, exact: true })).toHaveCSS('font-family', fontStatus.computed)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    if (route === '节点与协议') {
      await expect(page.getByRole('link', { name: '添加节点', exact: true })).toHaveCSS('background-color', rgb(p.primary))
      await expect(page.locator('.console-data-table').first()).toBeVisible()
      if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('nodes.png'), fullPage: true, animations: 'disabled' })
    } else if (route === '流量统计') {
      await expect(page.getByRole('region', { name: '实时活跃目标排行' })).toBeVisible()
      if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('traffic.png'), fullPage: true, animations: 'disabled' })
    }
  }
  await page.getByRole('link', { name: '界面偏好', exact: true }).click()
  const group = page.getByRole('group', { name: '主题偏好' })
  const next = mode === 'dark' ? '浅色' : '深色'
  await group.getByRole('button', { name: next, exact: true }).click()
  await expect(group.getByRole('button', { name: next, exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('body')).toHaveCSS('color', rgb(palette[mode === 'dark' ? 'light' : 'dark'].foreground))
  await page.reload()
  await expect(group.getByRole('button', { name: next, exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByRole('link', { name: '界面偏好', exact: true })).toHaveAttribute('aria-current', 'page')
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: info.outputPath('preferences.png'), fullPage: true, animations: 'disabled' })
})
