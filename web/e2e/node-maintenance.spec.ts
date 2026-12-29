import { expect, test } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import { createNodeManagementDemo } from '../src/demo/node-management'
import { nodePage } from './node-page'

test('协议入口编辑期间清单刷新，不得用新哈希提交原入口草稿', async ({ page }) => {
  const data = fixtures(Date.now()), node = data.nodes[0], configPath = `/nodes/${node.id}/config`
  const config = await createNodeManagementDemo(() => data)(new Request(`http://localhost${configPath}`), configPath)
  const snapshot = await config!.json()
  snapshot.protocol_catalog = { node_id: node.id, checked_at: new Date().toISOString(), hash: 'a'.repeat(64), items: [
    { tag: '原标签', inbound_id: 'old', protocol: 'vless', enabled: true, port: 443, listen: '::', tls: true },
  ] }
  let finish!: () => void
  const finished = new Promise<void>(resolve => { finish = resolve })
  const writes: unknown[] = []
  await nodePage(page, (route, path) => {
    if (path === configPath) return route.fulfill({ json: snapshot })
    if (path === '/node-jobs') {
      const req = route.request().postDataJSON()
      if (req.kind !== 'check') writes.push(req)
      return route.fulfill({ status: 202, json: { job_id: 'refresh' } })
    }
    if (path === '/node-jobs/refresh') return finished.then(() => route.fulfill({ json: {
      id: 'refresh', kind: 'check', state: 'completed', node_id: node.id, result: { ready: true },
    } }))
  })
  await page.getByRole('button', { name: '检查节点', exact: true }).click()
  const region = page.getByRole('region', { name: '协议入口', exact: true })
  await region.getByRole('button', { name: '编辑', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('监听端口', { exact: true }).fill('24000')
  snapshot.protocol_catalog.hash = 'b'.repeat(64)
  snapshot.protocol_catalog.items[0].inbound_id = 'replacement'
  snapshot.protocol_catalog.items[0].port = 8443
  finish()
  await expect(region).toContainText('8443')
  await dialog.getByLabel('监听端口', { exact: true }).press('Enter')
  await expect(dialog.getByRole('button', { name: '确认编辑' })).toBeDisabled()
  await expect(dialog.getByRole('alert')).toContainText('协议配置已变化')
  expect(writes).toEqual([])
})

test('配置片段已应用但回读失败时，不得提示重复重启', async ({ page }) => {
  const jobs: string[] = []
  await nodePage(page, (route, path) => {
    if (path === '/node-jobs') {
      const { kind } = route.request().postDataJSON()
      jobs.push(kind)
      if (jobs.length === 3) return route.fulfill({ status: 503, json: { code: 'READ_FAILED', message: '回读暂不可用' } })
    }
  })
  const panel = page.getByRole('region', { name: '配置片段' })
  await panel.getByRole('button', { name: '读取配置', exact: true }).click()
  await panel.getByRole('textbox', { name: '路由配置 JSON' }).fill('{"final":"block","rules":[]}')
  await panel.getByRole('button', { name: '保存并重启', exact: true }).click()
  await page.getByRole('button', { name: '确认保存并重启', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(panel.getByRole('status')).toContainText('路由配置已保存')
  await expect(panel.getByRole('alert')).toContainText('回读暂不可用')
  await expect(panel.getByRole('button', { name: '保存并重启', exact: true })).toHaveCount(0)
  await panel.getByRole('button', { name: /读取配置|重新读取/ }).click()
  await expect(panel.getByRole('textbox', { name: '路由配置 JSON' })).toHaveValue(/"final": "block"/)
  expect(jobs).toEqual(['config', 'config_change', 'config', 'config'])
})

test('节点月配额：非法输入不允许提交，小额配额保留到字节', async ({ page }) => {
  const quotas: string[] = []
  await nodePage(page, (route, path) => {
    if (path.endsWith('/metadata')) {
      quotas.push(route.request().postDataJSON().billing.quota_bytes)
      return route.fulfill({ status: 422, json: { code: 'TEST', message: '已记录提交内容' } })
    }
  })
  await page.getByRole('button', { name: '编辑信息', exact: true }).click()
  const dialog = page.getByRole('dialog')
  const quota = dialog.getByLabel(/代理入口月配额/), save = dialog.getByRole('button', { name: '保存信息' })
  for (const invalid of ['-1', '0.00000000001', '']) {
    await quota.fill(invalid)
    await save.click()
    expect(await quota.evaluate(field => (field as HTMLInputElement).validity.valid)).toBe(false)
  }
  await quota.fill('0.001')
  await save.click()
  await expect(dialog).toContainText('已记录提交内容')
  expect(quotas).toEqual(['1073741'])
})

test('确认重启时管理版本已变，不能重启新绑定的节点', async ({ page }) => {
  const data = fixtures(Date.now()), node = data.nodes[0], path = `/nodes/${node.id}/config`
  const config = await createNodeManagementDemo(() => data)(new Request(`http://localhost${path}`), path)
  const snapshot = await config!.json()
  let finish!: () => void
  const finished = new Promise<void>(resolve => { finish = resolve })
  const jobs: string[] = []
  await nodePage(page, (route, url) => {
    if (url === path) return route.fulfill({ json: snapshot })
    if (url === '/node-jobs') {
      jobs.push(route.request().postDataJSON().kind)
      return route.fulfill({ status: 202, json: { job_id: 'refresh' } })
    }
    if (url === '/node-jobs/refresh') return finished.then(() => route.fulfill({ json: {
      id: 'refresh', node_id: node.id, kind: 'check', state: 'completed', result: { ready: true },
    } }))
  })
  await page.getByRole('button', { name: '检查节点', exact: true }).click()
  await page.getByRole('button', { name: '重启 sing-box', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText(snapshot.draft.name)
  snapshot.version++
  snapshot.draft.name = '其他管理员的新绑定'
  finish()
  await expect(dialog.getByRole('alert')).toContainText('节点配置已变化')
  await expect(dialog.getByRole('button', { name: '确认重启' })).toBeDisabled()
  await expect(dialog).not.toContainText('其他管理员的新绑定')
  expect(jobs).toEqual(['check'])
})

for (const width of [375, 1440]) test(`重试重启先复核失败回执，丢失确认时沿用同一请求标识 ${width}px`, async ({ page }) => {
  await page.setViewportSize({ width, height: 950 })
  const stamp = '2026-10-03T10:13:55.500001Z'
  const job = { id: 'njob_restart_example', kind: 'restart', state: 'failed', node_id: 'sg-01', created_at: stamp, updated_at: stamp, message: '连接未恢复' }
  const keys: string[] = []
  await nodePage(page, (route, path) => {
    if (path.endsWith('/jobs')) return route.fulfill({ json: [job] })
    if (path === '/node-jobs/' + job.id + '/retry') {
      keys.push(route.request().headers()['idempotency-key'])
      if (keys.length === 1) return route.abort('failed')
      job.state = 'completed'
      job.message = '重启已完成'
      return route.fulfill({ status: 202, json: { job_id: job.id } })
    }
  })
  await page.getByRole('navigation', { name: '节点工作区' }).getByRole('button', { name: '管理任务' }).click()
  const tasks = page.getByRole('region', { name: '节点管理任务' })
  const open = tasks.getByRole('button', { name: '重试原任务' })
  const dialog = page.getByRole('dialog')
  const confirm = dialog.getByRole('button', { name: '确认重试' })
  await open.click()
  await expect(dialog).toContainText('重启 sing-box')
  await expect(dialog).toContainText(job.id)
  await expect(dialog).toContainText('中断现有连接')
  await dialog.getByRole('button', { name: '取消' }).click()
  expect(keys).toHaveLength(0)
  job.updated_at = '2026-10-03T10:13:55.500002Z'
  await open.click()
  await expect(dialog.getByRole('alert')).toContainText('任务状态已变化')
  await expect(confirm).toBeDisabled()
  await dialog.getByRole('button', { name: '取消' }).click()
  expect(keys).toHaveLength(0)
  await open.click()
  await confirm.click()
  await expect(tasks.getByRole('alert')).toContainText('重试结果未确认')
  expect(keys).toHaveLength(1)
  await tasks.getByRole('button', { name: '刷新任务' }).click()
  await open.click()
  await confirm.click()
  await expect(tasks).toContainText('重启已完成')
  await expect(open).toHaveCount(0)
  expect(keys).toHaveLength(2)
  expect(keys[0]).toBeTruthy()
  expect(keys[0]).toBe(keys[1])
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

test('历史检查按任务编号读取，不把其他回执或当前节点状态当成本次结果', async ({ page }) => {
  const stamp = new Date().toISOString()
  const job = { id: 'njob_old', kind: 'check', state: 'completed', node_id: 'sg-01', created_at: stamp, updated_at: stamp, message: '操作已完成' }
  let reads = 0
  await nodePage(page, (route, path) => {
    if (path.endsWith('/jobs')) return route.fulfill({ json: [job] })
    if (path === '/node-jobs/' + job.id) {
      reads++
      return route.fulfill({ json: reads === 1 ? { ...job, id: 'njob_other', result: { ready: true } }
        : { ...job, result: { ready: false, checks: [{ status: 'failed', name: '统计通道', message: '当时未上报' }] } } })
    }
  })
  await page.getByRole('navigation', { name: '节点工作区' }).getByRole('button', { name: '管理任务' }).click()
  const tasks = page.getByRole('region', { name: '节点管理任务' })
  await tasks.getByRole('button', { name: '查看本次回执' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('回执与所选检查不符')
  await expect(dialog).not.toContainText('节点检查通过')
  await dialog.getByRole('button', { name: '重试' }).click()
  await expect(dialog.getByRole('alert')).toContainText('统计通道：当时未上报')
  await dialog.getByRole('button', { name: '返回任务列表' }).click()
  await expect(dialog).toHaveCount(0)
  expect(reads).toBe(2)
})

test('重启已接收但回执暂不可读，保持锁定且只重读原任务', async ({ page }) => {
  const job = { id: 'njob_confirmed', node_id: 'sg-01', kind: 'restart', state: 'completed' }
  let submissions = 0, reads = 0
  await nodePage(page, (route, path) => {
    if (path === '/node-jobs') {
      submissions++
      return route.fulfill({ status: 202, json: { job_id: job.id } })
    }
    if (path === '/node-jobs/' + job.id) {
      reads++
      return route.fulfill({ json: reads === 1 ? { ...job, node_id: 'wrong' } : job })
    }
  })
  const panel = page.getByRole('region', { name: 'sing-box 管理' })
  const restart = panel.getByRole('button', { name: '重启 sing-box', exact: true })
  await restart.click()
  await page.getByRole('dialog').getByRole('button', { name: '确认重启' }).click()
  await expect(panel.getByRole('alert')).toContainText('暂时读不到回执')
  await expect(panel).not.toContainText('重启任务：已完成')
  await expect(restart).toBeDisabled()
  await panel.getByRole('button', { name: '重新读取回执' }).click()
  await expect(panel).toContainText('重启任务：已完成')
  await expect(restart).toBeEnabled()
  expect(submissions).toBe(1)
  expect(reads).toBe(2)
})
