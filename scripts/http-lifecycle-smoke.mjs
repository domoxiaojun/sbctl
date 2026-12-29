// Run: node scripts/http-lifecycle-smoke.mjs /path/to/sbctl [--browser | --upgrade CANDIDATE]
// Uses real listeners, worker, SQLite and publication store. The two Agents
// emit synthetic receipts; this does not test sing-box or proxy connections.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { fetchLocal, readJSON, syntheticAgent } from './synthetic-agent.mjs'
import { addresses, createServices } from './http-services.mjs'

const [executable, flag, ...extras] = process.argv.slice(2)
if (!executable || (flag === '--upgrade' ? extras.length !== 1 : (flag && flag !== '--browser') || extras.length)) {
  throw Error('Usage: node scripts/http-lifecycle-smoke.mjs /path/to/sbctl [--browser | --upgrade CANDIDATE]')
}
process.umask(0o077)
const bin = path.resolve(executable)
const candidate = flag === '--upgrade' ? path.resolve(extras[0]) : null
const dir = await mkdtemp(path.join(tmpdir(), 'sbctl-http-lifecycle-'))
const local = file => path.join(dir, file)
const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('SBCTL_')))
const { agents, supervise, until, stopServices } = createServices(dir, bin)
let browser

const ready = base => fetchLocal(`${base}/healthz`).then(res => res.ok, () => false)
const urlPath = url => new URL(url).pathname
const ids = items => items.map(item => item.id).sort()
const fingerprint = credential => createHash('sha256').update(`anytls:${credential.password}`).digest('hex')

async function smoke() {
  const [adminAddr, agentAddr, publicAddr] = await addresses()
  const adminBase = 'http://' + adminAddr, agentBase = 'http://' + agentAddr, publicBase = 'http://' + publicAddr
  const env = { ...cleanEnv, SBCTL_CONFIG: local('server.toml'), SBCTL_PUBLIC_DIR: local('public'), SBCTL_ACCESS_DIR: local('access') }
  const web = path.resolve(import.meta.dirname, '../web/dist')
  await writeFile(env.SBCTL_CONFIG, `public_base_url = "https://subscription.test.invalid"\nallowed_origins = [${JSON.stringify(adminBase)}]\nagent_control_url = ${JSON.stringify(agentBase)}\nsecure_cookie = false\n` +
    Object.entries({ backup_dir: local('backups'), control_db: local('control.db'), traffic_db: local('traffic.db'), traffic_snapshot: local('traffic.json'), key_file: local('master.key'), public_dir: local('public'), public_access_dir: local('access'), inventory_file: local('inventory.json'), discovery_file: local('discovery.json'), web_dir: web })
      .map(([key, value]) => `${key} = ${JSON.stringify(value)}`).join('\n'))
  const password = randomUUID()
  execFileSync(bin, ['initialize', '--password-stdin'], { cwd: dir, env, input: password + '\n', stdio: ['pipe', 'ignore', 'ignore'] })
  supervise(['serve', '--listen', adminAddr, '--agent-listen', agentAddr], env)
  supervise(['subscriptions', '--listen', publicAddr], env)
  await until('three listeners', async () => (await Promise.all([adminBase, agentBase, publicBase].map(ready))).every(Boolean))
  const headers = { Origin: adminBase, 'Content-Type': 'application/json' }
  const { res, data: session } = await readJSON(adminBase, '/session', headers, { login_name: 'admin', password }, 200)
  headers.Cookie = res.headers.getSetCookie()[0].split(';')[0]
  headers['X-CSRF-Token'] = session.csrf_token
  const api = async (route, body, code = 200, key = randomUUID()) =>
    (await readJSON(adminBase, route, { ...headers, 'Idempotency-Key': key }, body, code)).data
  const operation = id => api('/operations/' + id)
  const targets = op => Object.fromEntries(op.targets.map(target => [target.node_id, target.state]))
  async function completed(label, get) {
    return until(label, async () => {
      const item = await get()
      if (item.state === 'failed' || item.state === 'superseded') throw Error(`${label} ${item.state}: ${item.error_code ?? ''} ${item.message ?? ''}`)
      return item.state === 'completed' && item
    })
  }

  for (const [index, suffix] of ['a', 'b'].entries()) {
    const id = 'node_' + suffix
    const host = suffix + '.fixture.invalid'
    const draft = { id, name: id, region: 'test', location: 'test', group_id: 'grp_' + suffix, group_name: 'Test ' + suffix.toUpperCase(),
      connection: { address: '100.64.10.' + (index + 2) }, container: 'sing-box', config_dir: '/etc/sing-box', public_host: host, server_name: host }
    const enrolled = await api('/nodes/enroll', { draft, control_url: agentBase }, 201)
    const { data: registered } = await readJSON(agentBase, '/agent/register', { 'Content-Type': 'application/json' }, {
      node_id: id, registration_code: enrolled.registration_code, public_key: randomUUID() + randomUUID(), version: 'synthetic-http-fixture',
    }, 201)
    agents.push(syntheticAgent(candidate, agentBase, id, registered.agent_token, [
      { protocol: 'anytls', tag: 'entry', server: host, port: 8443, sni: host, alpn: ['h2'], inbound_id: 'inb_' + suffix },
    ]))
    const cfg = () => api(`/nodes/${id}/config`)
    const inspection = await until(`${id} bootstrap inspection`, async () => (await cfg()).binding.bootstrap_inspection_id)
    await completed(`${id} inspection receipt`, () => api('/node-jobs/' + inspection))
    const { job_id } = await api('/node-jobs', { kind: 'configure', draft, inspection_id: inspection, expected_version: (await cfg()).version }, 202)
    await completed(`${id} configuration receipt`, () => api('/node-jobs/' + job_id))
  }
  const [a, b] = agents
  console.log('PASS enrolled two distinct synthetic Agents and used their HTTP inspection/configuration receipts')

  const display_name = 'HTTP lifecycle smoke'
  let created
  let page
  const click = name => page.getByRole('button', { name, exact: true }).click()
  async function submitInUI(route, label) {
    const [response] = await Promise.all([
      page.waitForResponse(res => urlPath(res.url()) === '/api/v1' + route && res.request().method() === 'POST'),
      click(label),
    ])
    assert.equal(response.status(), 202, 'unexpected response to ' + label)
    const result = await response.json()
    if (route === '/users') {
      await page.getByRole('dialog').getByRole('link', { name: '查看操作详情' }).waitFor()
    } else {
      await page.waitForURL(url => url.pathname === '/operations/' + result.operation_id)
    }
    return result
  }
  if (flag === '--browser') {
    const require = createRequire(path.resolve(import.meta.dirname, '../web/package.json'))
    const { chromium } = require('@playwright/test')
    browser = await chromium.launch(process.env.SBCTL_E2E_CHROME === '1' ? { channel: 'chrome' } : {})
    page = await browser.newPage({ viewport: { width: 1440, height: 1000 } })
    page.setDefaultTimeout(10000)
    await page.goto(adminBase + '/users')
    await page.getByLabel('管理员账号').fill('admin', { timeout: 10000 })
    await page.getByLabel('密码', { exact: true }).fill(password)
    await click('登录')
    await click('添加用户')
    await page.getByLabel('显示名称', { exact: true }).fill(display_name)
    for (const name of [/Test A/, /Test B/]) await page.getByRole('checkbox', { name }).check()
    created = await submitInUI('/users', '提交配置')
  } else {
    const body = { display_name, group_ids: ['grp_a', 'grp_b'] }, key = randomUUID()
    created = await api('/users', body, 202, key)
    assert.equal((await api('/users', body, 202, key)).operation_id, created.operation_id)
  }

  const createdOp = () => operation(created.operation_id)
  const applied = await until('both nodes report applied only', async () => {
    const op = await createdOp()
    return op.targets.length === 2 && op.targets.every(item => item.state === 'applied') && op
  })
  const user = '/users/' + applied.user_id
  const subscription = () => api(user + '/subscription')
  const fetchSub = async (url, code) => {
    const response = await fetchLocal(publicBase + urlPath(url), { headers: { 'User-Agent': 'Surge/5' } })
    assert.equal(response.status, code)
    return response.text()
  }
  const tokenUnavailable = await api(user + '/subscription-link', null, 409)
  assert.equal(tokenUnavailable.code, 'NOT_READY')
  assert.equal((await subscription()).state, 'pending')
  if (page) {
    await page.getByRole('link', { name: '查看用户详情 →' }).click()
    await page.getByRole('button', { name: '获取订阅链接', exact: true }).waitFor()
    assert.ok(await page.getByRole('button', { name: '获取订阅链接', exact: true }).isDisabled())
  }
  const originalA = a.latest.users.find(item => item.user_id === applied.user_id)
  const originalB = b.latest.users.find(item => item.user_id === applied.user_id)
  assert.ok(originalA && originalB && originalA.inbound_id !== originalB.inbound_id && originalA.password !== originalB.password)
  a.verify = true
  await until('A alone published', async () => (await subscription()).published_nodes === 1)
  const links = await api(user + '/subscription-link', null)
  const firstProfile = await fetchSub(links.url, 200)
  assert.ok(firstProfile.includes('a.fixture.invalid') && !firstProfile.includes('b.fixture.invalid'))
  assert.equal(targets(await createdOp())[b.id], 'applied')
  b.verify = true
  await completed('both user grants verified', createdOp)
  const full = await fetchSub(links.url, 200)
  assert.ok(full.includes('a.fixture.invalid') && full.includes('b.fixture.invalid'))
  console.log('PASS applied-only receipts do not publish; only verified nodes appear, and each has a distinct credential')

  // Stop B's polling without changing the clock or writing controller state.
  const originalRevisionB = b.latest.node_revision
  b.online = false
  await until('B last poll ended', () => !b.polling, 8000)
  const selection = { revision: (await api(user)).revision, group_ids: ['grp_a'] }
  const preview = await api(user + '/grants/preview', selection)
  assert.deepEqual(ids(preview.retained), [a.id])
  assert.deepEqual(ids(preview.removed), [b.id])
  let updated
  if (page) {
    await page.goto(adminBase + user + '?user_view=access')
    await click('调整授权')
    await page.getByRole('checkbox', { name: /Test B/ }).uncheck()
    await click('预览授权影响')
    await page.getByLabel(/^调整原因/).fill('smoke remove B')
    await page.getByLabel('授权影响预览').getByText('撤销授权', { exact: true }).waitFor()
    updated = await submitInUI(user + '/grants', '确认调整授权')
  } else {
    updated = await api(user + '/grants', { ...selection, preview_hash: preview.preview_hash, reason: 'smoke remove B' }, 202)
  }
  const grantsOp = () => operation(updated.operation_id)
  const restricted = await fetchSub(links.url, 200)
  assert.ok(restricted.includes('a.fixture.invalid') && !restricted.includes('b.fixture.invalid'))
  await until('retained node verified and disconnected node waiting', async () => {
    const update = await grantsOp()
    const states = targets(update)
    return update.state === 'partial' && states[a.id] === 'verified' && states[b.id] === 'unreachable'
  })
  if (page) await page.getByText('部分完成：仍有节点等待恢复', { exact: true }).waitFor()
  assert.equal(b.latest.node_revision, originalRevisionB)
  b.online = true
  await completed('returning node confirmed revocation', grantsOp)
  if (page) await page.getByText('已完成', { exact: true }).waitFor()
  assert.ok(b.latest.node_revision > originalRevisionB && b.latest.users.length === 0 && b.latest.revoked_credentials.includes(fingerprint(originalB)))
  assert.equal(a.latest.users[0].credential_id, originalA.credential_id)
  console.log('PASS B disconnected: published profile excludes B immediately, A stays verified, B confirms revocation after reconnect')

  let disabled
  if (page) {
    await page.getByRole('link', { name: '查看用户详情 →' }).click()
    await click('禁用用户')
    await page.getByLabel(/^停用备注/).fill('smoke disable')
    disabled = await submitInUI(user + '/disable', '确认禁用')
  } else {
    disabled = await api(user + '/disable', { revision: (await api(user)).revision, reason: 'smoke disable' }, 202)
  }
  await fetchSub(links.url, 404)
  await fetchSub(links.mihomo_url, 404)
  await completed('disable reaches both nodes', () => operation(disabled.operation_id))
  assert.equal((await subscription()).state, 'revoked')
  assert.ok(a.latest.users.length === 0 && a.latest.revoked_credentials.includes(fingerprint(originalA)))
  let enabled
  if (page) {
    await page.getByRole('link', { name: '查看用户详情 →' }).click()
    await click('重新启用')
    await page.getByLabel(/^启用原因/).fill('smoke enable')
    enabled = await submitInUI(user + '/enable', '确认重新启用')
  } else {
    enabled = await api(user + '/enable', { revision: (await api(user)).revision, reason: 'smoke enable' }, 202)
  }
  await completed('re-enable reaches retained A only', () => operation(enabled.operation_id))
  const current = await api(user + '/subscription-link', null)
  assert.notEqual(current.url, links.url)
  assert.ok(a.latest.users.length === 1 && a.latest.users[0].credential_id !== originalA.credential_id &&
    a.latest.users[0].password !== originalA.password && a.latest.revoked_credentials.includes(fingerprint(originalA)))
  assert.ok(b.latest.users.length === 0)
  await fetchSub(links.url, 404)
  const restored = await fetchSub(current.url, 200)
  assert.ok(restored.includes('a.fixture.invalid') && !restored.includes('b.fixture.invalid'))
  console.log('PASS disable, immediate public revocation, re-enable with new credential/link for A only; old link stays revoked')
  if (candidate) {
    const stamp = new Date().toISOString()
    const snapshot = {
      schema_version: 1, node_id: a.id, ledger_id: 'drill_ledger', snapshot_seq: 1,
      started_at: stamp, sampled_at: stamp, source_epoch: null, config_hash: null,
      inbounds: [{ tag: 'entry', protocol: 'anytls', port: 8443, inbound_id: 'inb_a',
        upload_bytes: '12345', download_bytes: '67890', started_at: stamp, active: true }],
      data_quality: { integrity_state: 'ok', has_historical_gap: false, gap_count: 0 },
    }
    const sorted = (_, value) => value && value.constructor === Object
      ? Object.fromEntries(Object.keys(value).sort().map(key => [key, value[key]])) : value
    // History counts deltas from a baseline, not the first cumulative sample.
    for (const seq of [1, 2]) {
      snapshot.snapshot_seq = seq
      snapshot.sampled_at = new Date().toISOString()
      snapshot.inbounds[0].upload_bytes = seq === 1 ? '0' : '12345'
      snapshot.inbounds[0].download_bytes = seq === 1 ? '0' : '67890'
      delete snapshot.checksum
      snapshot.checksum = createHash('sha256').update(JSON.stringify(snapshot, sorted)).digest('hex')
      await readJSON(agentBase, '/agent/telemetry', a.headers, { node_id: a.id, snapshot }, 200)
      if (seq === 1) await sleep(1100)
    }
    async function verifyTraffic() {
      const stats = await until('traffic export', async () => {
        const row = (await api('/traffic?scope=inbounds&node=node_a')).nodes[0]
        return row.inbound_upload_bytes === '12345' && row
      })
      assert.equal(stats.inbound_upload_bytes, '12345')
      assert.equal(stats.inbound_download_bytes, '67890')
    }
    await verifyTraffic()
    const backup = await api('/system/backup', null, 201)
    assert.ok(!backup.incomplete && backup.directory.startsWith(local('backups/sbctl-')))
    await stopServices(browser)
    for (const [phase, executable] of [['upgrade', candidate], ['rollback', bin]]) {
      const root = local(phase)
      const state = { ...cleanEnv, SBCTL_CONFIG: path.join(root, 'server.toml'),
        SBCTL_PUBLIC_DIR: path.join(root, 'publication/subscriptions'), SBCTL_ACCESS_DIR: path.join(root, 'subscription-access') }
      const run = args => execFileSync(executable, args, { cwd: dir, env: state, encoding: 'utf8' })
      run(['restore', '--from', backup.directory, '--to', root, '--key-file', local('master.key')])
      assert.equal(JSON.parse(run(['doctor'])).counts.nodes, 2)
      supervise(['serve', '--listen', adminAddr, '--agent-listen', agentAddr], state, executable)
      supervise(['subscriptions', '--listen', publicAddr], state, executable)
      await until(phase, async () => (await Promise.all([adminBase, agentBase, publicBase].map(ready))).every(Boolean))
      const login = await readJSON(adminBase, '/session', { Origin: adminBase, 'Content-Type': 'application/json' },
        { login_name: 'admin', password }, 200)
      headers.Cookie = login.res.headers.getSetCookie()[0].split(';')[0]
      headers['X-CSRF-Token'] = login.data.csrf_token
      for (const agent of [a, b]) {
        await readJSON(agentBase, '/agent/telemetry', agent.headers, { node_id: agent.id }, 200)
      }
      await verifyTraffic()
      await fetchSub(links.url, 404)
      assert.equal(await fetchSub(current.url, 200), restored)
      await stopServices(browser)
      console.log('PASS', phase, 'isolated restore, two Agent identities, traffic counters, revoked and valid links')
    }
  }
  if (page) console.log('PASS production UI signed in, created, adjusted grants, showed partial/completed receipts, disabled and re-enabled the user (no API mocks)')
}

try {
  await smoke()
} finally {
  await stopServices(browser)
  await rm(dir, { recursive: true, force: true })
}
