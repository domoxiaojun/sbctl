import { expect, test, type Page, type Route } from '@playwright/test'
import type { Schema } from '../src/api/types'
import { fixtures } from '../src/demo/fixtures'
import { createNodeManagementDemo } from '../src/demo/node-management'

// Use the production client and stub only the controller; the dialog must not
// infer an empty configuration or a successful check from an incomplete read.
async function nodePage(page: Page, handle: (route: Route, path: string) => Promise<void> | undefined, view: 'status' | 'config' = 'config') {
  const data = fixtures(Date.now()), node = data.nodes[0]
  const management = createNodeManagementDemo(() => data)
  await page.route('**/api/v1/**', async route => {
    const req = route.request(), path = new URL(req.url()).pathname.slice('/api/v1'.length)
    const handled = handle(route, path)
    if (handled) return handled
    if (path === '/session') return route.fulfill({ json: { admin_id: 'test', display_name: '测试', csrf_token: 'csrf-test' } })
    if (path === '/groups') return route.fulfill({ json: data.groups })
    if (path === `/nodes/${node.id}`) return route.fulfill({ json: node })
    const response = await management(new Request(req.url(), { method: req.method(), headers: req.headers(), body: req.postData() }), path)
    return response ? route.fulfill({ status: response.status, contentType: 'application/json', body: await response.text() }) : route.fulfill({ status: 404, json: {} })
  })
  await page.goto(`http://127.0.0.1:14186/nodes/${node.id}?node_view=${view}`)
  await expect(page.getByRole('heading', { name: view === 'config' ? 'sing-box 管理' : node.name, exact: true })).toBeVisible()
  return node
}

test('订阅路由全量保存前必须读取成功，重开失败也不沿用旧草稿', async ({ page }) => {
  const previous = { inbound_id: '*', route_label: '原有线路', server_override: 'relay.example.test', port_override: 8443 }
  const writes: unknown[] = []
  let unavailable = true
  await nodePage(page, (route, path) => {
    if (!path.endsWith('/routes')) return
    if (route.request().method() === 'POST') writes.push(route.request().postDataJSON())
    if (unavailable) return route.fulfill({ status: 500, json: { code: 'READ_FAILED', message: '读取路由失败' } })
    return route.fulfill({ json: { node_id: path.split('/')[2], routes: [previous] } })
  })
  const open = page.getByRole('button', { name: '订阅路由', exact: true })
  const dialog = page.getByRole('dialog'), save = dialog.getByRole('button', { name: '保存路由并刷新订阅' })
  await open.click()
  await expect(dialog.getByRole('alert')).toContainText('读取路由失败')
  await expect(save).toHaveCount(0)
  await expect(dialog).not.toContainText('当前未配置路由覆盖')
  unavailable = false
  await dialog.getByRole('button', { name: '重试' }).click()
  const label = dialog.getByLabel('自定义节点名')
  await expect(label).toHaveValue(previous.route_label)
  await label.fill('更新线路名')
  await save.click()
  await expect(dialog).toHaveCount(0)
  expect(writes).toEqual([{ routes: [{ ...previous, route_label: '更新线路名' }] }])
  unavailable = true
  await open.click()
  await expect(dialog.getByRole('alert')).toContainText('读取路由失败')
  await expect(save).toHaveCount(0)
  expect(writes).toHaveLength(1)
})

test('确认暂停时节点已被其他管理员排空，不得把确认切换成恢复授权', async ({ page }) => {
  const writes: string[] = []
  await page.clock.install()
  const node = await nodePage(page, (route, path) => {
    if (route.request().method() === 'POST') writes.push(path)
    return undefined
  })
  await page.getByRole('button', { name: '暂停排空', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('确认暂停排空')
  node.enabled = false
  await page.clock.fastForward(5_500)
  await expect(dialog.getByRole('alert')).toContainText('节点状态或版本已变化')
  await expect(dialog.getByRole('button', { name: '确认暂停排空' })).toBeDisabled()
  await expect(dialog).not.toContainText('确认恢复启用')
  await dialog.getByLabel('暂停原因').press('Enter')
  await dialog.getByRole('button', { name: '取消' }).click()
  await expect(page.getByRole('button', { name: '恢复启用', exact: true })).toBeVisible()
  expect(writes).toEqual([])
})

test('编辑期间的后台刷新不能用新版本提交旧草稿', async ({ page }) => {
  let finish!: () => void
  const finished = new Promise<void>(resolve => { finish = resolve })
  const data = fixtures(Date.now()), node = data.nodes[0]
  const configPath = `/nodes/${node.id}/config`
  const config = await createNodeManagementDemo(() => data)(new Request(`http://localhost${configPath}`), configPath)
  const snapshot = await config!.json()
  let writes = 0
  await nodePage(page, (route, path) => {
    if (path === configPath) return route.fulfill({ json: snapshot })
    if (path.endsWith('/metadata')) writes++
    if (path === '/node-jobs') return route.fulfill({ status: 202, json: { job_id: 'refresh' } })
    if (path === '/node-jobs/refresh') return finished.then(() => route.fulfill({ json: {
      id: 'refresh', node_id: node.id, kind: 'check', state: 'completed', result: { ready: true },
    } }))
  })
  await page.getByRole('button', { name: '检查节点', exact: true }).click()
  await page.getByRole('button', { name: '编辑信息', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('节点名称').fill('我的未提交草稿')
  snapshot.version++
  snapshot.draft.name = '其他管理员的新版本'
  finish()
  await expect(dialog.getByRole('alert')).toContainText('节点状态或版本已变化')
  await expect(dialog.getByRole('button', { name: '保存信息' })).toBeDisabled()
  await dialog.getByRole('button', { name: '取消' }).click()
  await page.getByRole('button', { name: '编辑信息', exact: true }).click()
  await expect(dialog.getByLabel('节点名称')).toHaveValue('其他管理员的新版本')
  expect(writes).toBe(0)
})

test('管理通道失联的检查虽已结束，节点详情不能报告通过或把目标版本当成已应用', async ({ page }) => {
  const stamp = new Date().toISOString()
  const job = { id: 'check_1', node_id: 'sg-01', kind: 'check', state: 'completed', error_code: null, message: '操作已完成', created_at: stamp, updated_at: stamp }
  const result = { ready: false, checks: [{ name: '管理通道', status: 'failed', ok: false, message: '节点未连接' }, { name: '统计通道', status: 'passed', ok: true }] }
  await nodePage(page, (route, path) => {
    if (path === '/node-jobs') return route.fulfill({ status: 202, json: { job_id: job.id } })
    if (path === `/node-jobs/${job.id}`) return route.fulfill({ json: { ...job, result } })
    if (path.endsWith('/jobs')) return route.fulfill({ json: [{ ...job, result: null }] })
  })
  const panel = page.getByRole('region', { name: 'sing-box 管理' })
  await panel.getByRole('button', { name: '检查节点', exact: true }).click()
  await expect(panel.getByRole('alert')).toContainText('管理通道：节点未连接')
  await expect(panel).not.toContainText('操作已完成')
  const views = page.getByRole('navigation', { name: '节点工作区' })
  await views.getByRole('button', { name: '管理任务', exact: true }).click()
  const history = page.getByRole('region', { name: '节点管理任务' })
  await expect(history).toContainText('检查结束')
  await expect(history).not.toContainText('操作已完成')
  await views.getByRole('button', { name: '运行状态', exact: true }).click()
  await expect(page.getByText('目标版本', { exact: true })).toBeVisible()
  await expect(page.getByText('已应用版本', { exact: true })).toHaveCount(0)
})

test('详情、绑定和返回列表保留库存分页，页面刷新后保持节点分区', async ({ page }) => {
  await page.goto('/nodes?status=online&sort=name&page=2&page_size=8')
  const inventory = page.getByRole('region', { name: '节点目录' })
  await expect(inventory).toContainText('2 / 3 页')
  await inventory.getByRole('link').filter({ visible: true }).first().click()
  const views = page.getByRole('navigation', { name: '节点工作区' })
  await expect(views.getByRole('button', { name: '运行状态' })).toHaveAttribute('aria-current', 'page')
  await views.getByRole('button', { name: '配置与协议' }).click()
  await expect(page).toHaveURL(url => url.searchParams.get('node_view') === 'config' && url.searchParams.get('page') === '2')
  await page.reload()
  await expect(views.getByRole('button', { name: '配置与协议' })).toHaveAttribute('aria-current', 'page')
  await page.getByRole('button', { name: '更新绑定', exact: true }).click()
  await expect(page).toHaveURL(url => /\/setup$/.test(url.pathname) && url.searchParams.get('node_view') === 'config')
  await page.getByRole('link', { name: '返回节点管理', exact: true }).click()
  await expect(views.getByRole('button', { name: '配置与协议' })).toHaveAttribute('aria-current', 'page')
  await page.getByRole('link', { name: '返回节点列表', exact: true }).click()
  await expect(page).toHaveURL(url => url.pathname === '/nodes'
    && url.searchParams.get('page') === '2' && url.searchParams.get('page_size') === '8'
    && url.searchParams.get('status') === 'online' && url.searchParams.get('sort') === 'name'
    && !url.searchParams.has('node_view'))
  await expect(inventory).toContainText('2 / 3 页')
})

test('账本换代确认锁定前后身份，有新回执时必须重新核对', async ({ page }) => {
  await page.clock.install()
  const stamp = new Date().toISOString()
  const requestBodies: Schema['ReplaceNodeLedgerInput'][] = []
  let current = 'ledger-a', next = 'ledger-b'
  await nodePage(page, (route, path) => {
    const node_id = path.split('/')[2]
    if (path.endsWith('/ledger')) return route.fulfill({ json: {
      node_id, current_ledger_id: current, history: [], tls_check: null,
      observation_error: next ? 'LEDGER_CHANGED' : null,
      pending_replacement: next ? { previous_ledger_id: current, new_ledger_id: next, detected_at: stamp, sampled_at: stamp } : null,
    } satisfies Schema['NodeLedgerStatus'] })
    if (path.endsWith('/ledger/replace')) {
      const body: Schema['ReplaceNodeLedgerInput'] = route.request().postDataJSON()
      requestBodies.push(body)
      expect(route.request().headers()['idempotency-key']).toBeTruthy()
      current = body.ledger_id
      next = ''
      return route.fulfill({ json: { node_id, ...body, replaced: true } satisfies Schema['ReplaceNodeLedgerResult'] })
    }
  }, 'status')
  const warning = page.getByRole('region', { name: '账本换代待确认' })
  const begin = warning.getByRole('button', { name: '核对并更换账本' })
  const dialog = page.getByRole('dialog')
  const confirm = dialog.getByRole('button', { name: '确认更换账本并续接历史' })
  await begin.click()
  await expect(dialog).toContainText('ledger-b')
  expect(requestBodies).toHaveLength(0)
  next = 'ledger-c'
  await page.clock.fastForward(11_000)
  await expect(dialog.getByRole('alert')).toContainText('账本状态已变化')
  await expect(confirm).toBeDisabled()
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  expect(requestBodies).toHaveLength(0)
  await begin.click()
  await expect(dialog).toContainText('ledger-c')
  await confirm.click()
  await expect(page.getByText('账本换代已登记', { exact: true })).toBeVisible()
  await expect(warning).toHaveCount(0)
  expect(requestBodies).toEqual([{ previous_ledger_id: 'ledger-a', ledger_id: 'ledger-c' }])
})
