import { test, expect } from '@playwright/test'
import { fixtures } from '../src/demo/fixtures'
import { pick, bar, progress, line, saved, script, type Reply } from './node-batch-helpers'

test('配置指向错误的节点时不提交，其他节点照常完成', async ({ page }) => {
  // Even a valid other node must never receive a restart meant for sg-02.
  await page.addInitScript(() => { if (!sessionStorage.getItem('sbctl-demo-node-management-v1')) sessionStorage.setItem('sbctl-demo-node-management-v1', JSON.stringify({ jobs: [], requests: [], configurations: [['sg-02', { draft: { id: 'sg-03', name: '新加坡 02' }, version: 4, binding: {}, checked_at: null, last_check: null, protocol_catalog: null }]] })) })
  await page.goto('/nodes?region=sg')
  await pick(page, '新加坡 01', 'sg-01').check()
  await pick(page, '新加坡 02', 'sg-02').check()
  await bar(page).getByRole('button', { name: '批量重启所选节点', exact: true }).click()
  await page.getByRole('dialog').getByRole('button', { name: '确认重启', exact: true }).click()
  await expect(line(page, '新加坡 01')).toContainText('已完成')
  await expect(line(page, '新加坡 02')).toContainText('失败')
  await expect(line(page, '新加坡 02')).toContainText('读取的配置与所选节点不符或版本无效，未提交任务')
  await expect(progress(page).getByRole('status')).toHaveText('已全部结束：1 台完成，1 台失败。')
  expect((await saved(page)).jobs).toEqual(['restart:sg-01'])
})

for (const width of [375, 1440]) test(`轮询到全部结束，单台失败不影响其它节点 ${width}px`, async ({ page }, testInfo) => {
  await page.setViewportSize({ width, height: 1000 })
  const stamp = new Date().toISOString(), refuse = (code: string, message: string, status = 409): Reply => ({ error: { code, message, status } })
  const jobs: Record<string, { id: string; kind: string; node_id: string; state: string; result: null; error_code: string | null; message: string | null; created_at: string; updated_at: string }> = {}
  const submits: { id: string; key: string; kind: string; version: number; inspection: string }[] = [], polls: Record<string, number[]> = {}
  let listed = 0
  await script(page, (name, ...args) => {
    if (name === 'nodes') { listed++; return {} }
    if (name === 'config') { const id = String(args[0]); return id === 'sg-03' ? refuse('API_UNAVAILABLE', '无法连接管理服务，请稍后重试。', 0) : { value: { draft: { id }, version: Number(id.slice(-1)) + 10 } } }
    if (name === 'submit') {
      const body = args[0] as { kind: string; draft: { id: string }; expected_version: number; inspection_id: string }, id = body.draft.id
      submits.push({ id, key: String(args[1]), kind: body.kind, version: body.expected_version, inspection: body.inspection_id })
      if (id === 'sg-02') return refuse('NODE_BUSY', '节点仍有配置或授权任务，请完成后操作')
      if (id === 'sg-05') return refuse('STALE_REVISION', '节点管理版本已变化，请重新读取')
      if (id === 'sg-06') return refuse('API_UNAVAILABLE', '无法连接管理服务，请稍后重试。', 0)
      jobs[`njob_${id}`] = { id: `njob_${id}`, kind: body.kind, node_id: id, state: 'queued', result: null, error_code: null, message: null, created_at: stamp, updated_at: stamp }
      return { value: { job_id: `njob_${id}` } }
    }
    const id = String(args[0]); (polls[id] ??= []).push(Date.now())
    return { value: jobs[id] }
  })
  await page.goto('http://127.0.0.1:14186/nodes?region=sg')
  await expect(page.getByText('共 6 条记录')).toBeVisible()
  await page.getByRole('checkbox', { name: '全选本页节点', exact: true }).check()
  const check = bar(page).getByRole('button', { name: '批量检查所选节点', exact: true }), restart = bar(page).getByRole('button', { name: '批量重启所选节点', exact: true }), clear = progress(page).getByRole('button', { name: '清除批量任务结果', exact: true })
  await restart.click()
  await page.getByRole('dialog').getByRole('button', { name: '确认重启', exact: true }).click()
  await expect(progress(page).getByRole('listitem')).toHaveCount(6)
  for (const [name, reason] of [['新加坡 02', '节点仍有配置或授权任务，请完成后操作'], ['新加坡 03', '无法连接管理服务，请稍后重试。'], ['新加坡 05', '节点管理版本已变化，请重新读取']]) { await expect(line(page, name)).toContainText('失败'); await expect(line(page, name)).toContainText(reason) }
  for (const name of ['新加坡 01', '新加坡 04']) { await expect(line(page, name)).toContainText('排队'); await expect(line(page, name)).toContainText('任务已保存，等待执行') }
  await expect(line(page, '新加坡 06')).toContainText('待核对')
  await expect(line(page, '新加坡 06')).toContainText('提交结果未确认，任务可能已经保存。')
  await expect(progress(page).getByRole('status')).toHaveText('正在执行，3/6 台已结束。另有 1 台待核对。')
  for (const button of [check, restart, clear]) await expect(button).toBeDisabled()
  expect(submits.map(s => s.id).sort()).toEqual(['sg-01', 'sg-02', 'sg-04', 'sg-05', 'sg-06'])
  for (const s of submits) expect(s).toMatchObject({ kind: 'restart', version: Number(s.id.slice(-1)) + 10, inspection: '' })
  expect(new Set(submits.map(s => s.key)).size).toBe(5)
  jobs['njob_sg-01'].state = jobs['njob_sg-04'].state = 'running'
  for (const name of ['新加坡 01', '新加坡 04']) await expect(line(page, name)).toContainText('执行中')
  Object.assign(jobs['njob_sg-04'], { state: 'failed', error_code: 'NODE_UNREACHABLE', message: '节点连接失败，请恢复后重试' })
  await expect(line(page, '新加坡 04')).toContainText('失败')
  await expect(line(page, '新加坡 04')).toContainText('节点连接失败，请恢复后重试')
  await expect(progress(page).getByRole('status')).toHaveText('正在执行，4/6 台已结束。另有 1 台待核对。')
  await expect(line(page, '新加坡 01')).toContainText('执行中')
  for (const button of [check, restart, clear]) await expect(button).toBeDisabled()
  // Begin just after a regular 5s inventory poll so it cannot race the
  // one explicit invalidation we're about to assert when the last job settles.
  await page.waitForResponse(res => new URL(res.url()).pathname.endsWith('/api/v1/nodes') && res.ok(), { timeout: 8_000 })
  const before = listed
  Object.assign(jobs['njob_sg-01'], { state: 'completed', message: '操作已完成' })
  await expect(line(page, '新加坡 01')).toContainText('已完成')
  await expect(line(page, '新加坡 01')).toContainText('操作已完成')
  await expect(progress(page).getByRole('status')).toHaveText('1 台完成，4 台失败，1 台待核对。')
  await expect.poll(() => listed).toBe(before + 1)
  for (const button of [check, restart]) await expect(button).toBeDisabled()
  await expect(clear).toBeEnabled()
  // Polling stops with the last job, and until then it runs about once a second for each job.
  const counted = JSON.stringify(polls)
  await page.waitForTimeout(2500)
  expect(JSON.stringify(polls)).toBe(counted)
  expect(listed).toBe(before + 1)
  expect(Object.keys(polls).sort()).toEqual(['njob_sg-01', 'njob_sg-04'])
  for (const times of Object.values(polls)) { expect(times.length).toBeGreaterThanOrEqual(3); for (let i = 1; i < times.length; i++) expect(times[i] - times[i - 1]).toBeGreaterThan(700) }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.evaluate(() => window.scrollTo(0, 0))
  if (process.env.SBCTL_CAPTURE_CONSOLE === '1') await page.screenshot({ path: testInfo.outputPath(`node-batch-failures-${width}.png`), fullPage: true })
  await clear.click()
  await expect(progress(page)).toHaveCount(0)
  for (const button of [check, restart]) await expect(button).toBeEnabled()
})

test('批量检查区分执行完成和节点就绪，不把失联节点计入通过数', async ({ page }) => {
  await script(page, (name, arg) => {
    if (name === 'config') return { value: { draft: { id: arg }, version: 1 } }
    if (name === 'submit') return { value: { job_id: (arg as { draft: { id: string } }).draft.id } }
    if (name === 'job') {
      const ready = arg === 'sg-01'
      return { value: { id: arg, node_id: arg, kind: 'check', state: 'completed', result: { ready, checks: [
        { name: '管理通道', ok: ready, message: ready ? '在线' : '节点未连接' },
        { name: '客户端互通', status: 'not_run' },
      ] } } }
    }
    return {}
  })
  await page.goto('http://127.0.0.1:14186/nodes?region=sg')
  await pick(page, '新加坡 01', 'sg-01').check()
  await pick(page, '新加坡 02', 'sg-02').check()
  await bar(page).getByRole('button', { name: '批量检查所选节点' }).click()
  await expect(line(page, '新加坡 01')).toContainText('1 项检查通过')
  await expect(line(page, '新加坡 02')).toContainText('管理通道：节点未连接')
  await expect(line(page, '新加坡 02')).not.toContainText('已完成')
  await expect(progress(page).getByRole('status')).toHaveText('已全部结束：1 台完成，1 台需处理。')
})

test('超过 20 台时提示并禁用批量操作', async ({ page }) => {
  const nodes = fixtures(Date.now()).nodes
  nodes.push({ ...nodes[0], id: 'sg-21', name: '新加坡 21' })
  await script(page, (name, filters) => name === 'nodes' && (filters as { q?: string }).q === '全部' ? { value: { items: nodes, total: nodes.length, page: 1, page_size: nodes.length } } : {})
  await page.goto('http://127.0.0.1:14186/nodes')
  await expect(page.getByText('共 20 条记录')).toBeVisible()
  await page.getByRole('textbox', { name: '搜索节点名称或编号…' }).fill('全部')
  await expect(page.getByText('共 21 条记录')).toBeVisible()
  await page.getByRole('checkbox', { name: '全选本页节点', exact: true }).check()
  const check = bar(page).getByRole('button', { name: '批量检查所选节点', exact: true }), restart = bar(page).getByRole('button', { name: '批量重启所选节点', exact: true })
  await expect(bar(page).getByRole('status')).toHaveText('已选 21 台')
  await expect(page.getByRole('alert').filter({ hasText: '最多同时选择 20 台节点' })).toBeVisible()
  await expect(check).toBeDisabled()
  await expect(restart).toBeDisabled()
  await pick(page, '新加坡 21', 'sg-21').uncheck()
  await expect(bar(page).getByRole('status')).toHaveText('已选 20 台')
  await expect(page.getByRole('alert').filter({ hasText: '最多同时选择 20 台节点' })).toHaveCount(0)
  await expect(check).toBeEnabled()
  await expect(restart).toBeEnabled()
})

test('管理接口丢回执或返回其他节点时，核对只重读已知任务，不重发重启', async ({ page }) => {
  let recovered = false
  const reads: string[] = [], submits: string[] = []
  await script(page, (name, arg) => {
    if (name === 'config') return { value: { draft: { id: arg }, version: 0 } }
    if (name === 'submit') {
      const id = (arg as { draft: { id: string } }).draft.id
      submits.push(id)
      if (id === 'sg-01') return { value: {} }
      if (id === 'sg-02') return { error: { code: 'UPSTREAM', status: 500, message: '写入结果未知' } }
      return { value: { job_id: id } }
    }
    if (name === 'job') {
      reads.push(String(arg))
      if (!recovered && arg === 'sg-03') return { error: { code: 'NOT_FOUND', status: 404, message: '读不到回执' } }
      return { value: { id: arg, node_id: recovered ? arg : 'other', kind: 'restart', state: 'completed', message: '重启完成' } }
    }
    return {}
  })
  await page.goto('http://127.0.0.1:14186/nodes?region=sg')
  for (const i of ['01', '02', '03', '04']) await pick(page, '新加坡 ' + i, 'sg-' + i).check()
  const restart = bar(page).getByRole('button', { name: '批量重启所选节点' })
  await restart.click()
  await page.getByRole('dialog').getByRole('button', { name: '确认重启' }).click()
  await expect(progress(page).getByRole('status')).toHaveText('0 台完成，4 台待核对。')
  await expect(restart).toBeDisabled()
  expect(reads.sort()).toEqual(['sg-03', 'sg-04'])
  recovered = true
  await progress(page).getByRole('button', { name: '重新读取回执' }).click()
  await expect(progress(page).getByRole('status')).toHaveText('2 台完成，2 台待核对。')
  await expect(progress(page).getByRole('button', { name: '重新读取回执' })).toHaveCount(0)
  await expect(restart).toBeDisabled()
  expect(submits.sort()).toEqual(['sg-01', 'sg-02', 'sg-03', 'sg-04'])
  expect(reads.sort()).toEqual(['sg-03', 'sg-03', 'sg-04', 'sg-04'])
})
