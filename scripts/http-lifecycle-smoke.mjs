// Run: node scripts/http-lifecycle-smoke.mjs /path/to/sbctl [--browser | --upgrade CANDIDATE]
// Uses real listeners, worker, SQLite and publication store. The two Agents
// emit synthetic receipts; this does not test sing-box or proxy connections.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import net from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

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
const loopback = '127.0.0.1'
const children = []
const agents = []
let browser

async function addresses() {
  // Reserve all ports at once to ensure they are distinct.
  const sockets = Array.from({ length: 3 }, () => net.createServer().listen(0, loopback))
  try {
    await Promise.all(sockets.map(socket => once(socket, 'listening')))
    return sockets.map(socket => `${loopback}:${socket.address().port}`)
  } finally {
    await Promise.all(sockets.map(socket => new Promise(resolve => socket.close(resolve))))
  }
}

function supervise(args, env, executable = bin) {
  const child = spawn(executable, args, { cwd: dir, env, stdio: ['ignore', 'ignore', 'pipe'] })
  const proc = { child, service: args[0], failure: null }
  // The test never prints request bodies, keys, tokens or subscription URLs.
  child.stderr.resume()
  child.on('error', error => { proc.failure = error.code ?? 'spawn error' })
  children.push(proc)
}

async function until(label, test, timeout = 45000) {
  const deadline = Date.now() + timeout
  do {
    for (const { child, service, failure } of children) {
      if (failure || child.exitCode !== null || child.signalCode !== null) {
        throw Error(`${service} stopped during ${label}: ${failure ?? child.exitCode ?? child.signalCode}`)
      }
    }
    for (const agent of agents) if (agent.failure) throw agent.failure
    const result = await test()
    if (result) return result
    await sleep(200)
  } while (Date.now() < deadline)
  throw Error(`Timed out waiting for ${label}`)
}

const fetchLocal = (url, options = {}) => fetch(url, { signal: AbortSignal.timeout(6000), redirect: 'error', ...options })
async function readJSON(base, route, headers, body, expected) {
  const method = body === undefined ? 'GET' : 'POST'
  const res = await fetchLocal(`${base}/api/v1${route}`, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
  const data = await res.json()
  if (res.status !== expected) throw Error(`${method} ${route}: expected ${expected}, got ${res.status} (${data.code ?? 'no code'})`)
  return { res, data }
}

function syntheticAgent(agentBase, id, token, endpoints) {
  const headers = { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` }
  const engine = 'a'.repeat(64), template = 'b'.repeat(64)
  const configuration = { node_id: id, ready: true, can_adopt: true, template_hash: template, engine_build_id: engine, endpoints }
  const config = { log: { level: 'info' } }
  const observed = {
    event_seq: 1, runtime_epoch: id + '@fixture', semantic_hash: createHash('sha256').update(JSON.stringify(config)).digest('hex'),
  }
  const agent = { id, headers, online: true, verify: false, latest: null, failure: null }
  agent.done = (async () => {
    await readJSON(agentBase, '/agent/telemetry', headers, {
      node_id: id, config_event_seq: observed.event_seq, runtime_epoch: observed.runtime_epoch, semantic_hash: observed.semantic_hash,
    }, 200)
    while (!agent.stopped) {
      if (!agent.online) { await sleep(100); continue }
      let data
      agent.polling = true
      try {
        data = (await readJSON(agentBase, '/agent/poll?wait=1', headers, undefined, 200)).data
      } finally {
        agent.polling = false
      }
      assert.equal(data.node_id, id)
      const command = data.command
      if (!command) continue
      const req = command.request.body
      let result
      if (command.action === 'inspect' || command.action === 'diagnose') {
        result = req?.stats
          ? { ...configuration, stats: { sampled_at: new Date().toISOString(), inbounds: [], outbounds: [], users: [] } }
          : configuration
      } else if (command.action === 'stats') {
        result = { node_id: id, sampled_at: new Date().toISOString(), inbounds: [], outbounds: [], users: [] }
      } else if (command.action === 'connections') {
        result = { node_id: id, ledger_id: id + '-ledger', after: req?.after ?? 0, next: req?.after ?? 0, items: [], gap: false }
      } else if (command.action === 'configure' || command.action === 'adopt_config') {
        assert.equal(req.node_id, id)
        result = configuration
      } else if (command.action === 'config') {
        result = {
          node_id: id,
          hash: observed.semantic_hash,
          checked_at: new Date().toISOString(),
          sections: { log: config.log ?? {}, dns: {}, ntp: {}, route: {}, endpoints: [], certificate: {} },
          outbounds: [],
          inbound_tags: endpoints.map(ep => ep.tag),
        }
      } else if (command.action === 'config_change') {
        if (req?.section && req?.content !== undefined) config[req.section] = req.content
        observed.event_seq++
        observed.semantic_hash = createHash('sha256').update(JSON.stringify(config)).digest('hex')
        result = {
          node_id: id,
          hash: observed.semantic_hash,
          checked_at: new Date().toISOString(),
          sections: { log: config.log ?? {}, dns: config.dns ?? {}, ntp: config.ntp ?? {}, route: config.route ?? {}, endpoints: config.endpoints ?? [], certificate: config.certificate ?? {} },
          outbounds: [],
          inbound_tags: endpoints.map(ep => ep.tag),
        }
      } else if (command.action === 'config_snapshot') {
        // v0.13.5 omitted node_id in config_snapshot requests.
        if (!candidate || req.node_id !== undefined) assert.equal(req.node_id, id)
        result = { ...observed, node_id: id, config, template_hash: template, config_hash: template,
          applied: true, external: false, node_revision: agent.latest?.node_revision ?? 0 }
      } else if (command.action === 'protocols') {
        result = {
          node_id: id,
          hash: observed.semantic_hash,
          items: endpoints.map(ep => ({
            inbound_id: ep.inbound_id,
            tag: ep.tag,
            protocol: ep.protocol,
            listen: '::',
            port: ep.port,
            managed: true,
            enabled: true,
            tls: true,
          })),
        }
      } else if (command.action === 'protocol_change' || command.action === 'outbound_change') {
        result = {
          node_id: id,
          template_hash: template,
          endpoints,
          ready: true,
          catalog: {
            node_id: id,
            hash: observed.semantic_hash,
            items: endpoints.map(ep => ({
              inbound_id: ep.inbound_id, tag: ep.tag, protocol: ep.protocol, listen: '::', port: ep.port, managed: true, enabled: true, tls: true,
            })),
          },
        }
      } else if (command.action === 'verify_inbounds') {
        result = {
          node_id: id,
          checked_at: new Date().toISOString(),
          items: endpoints.map(ep => ({
            inbound_id: ep.inbound_id, tag: ep.tag, protocol: ep.protocol, port: ep.port, ok: true, latency_ms: 1,
          })),
        }
      } else if (command.action === 'restart') {
        result = { node_id: id, restarted: true, ready: true, checked_at: new Date().toISOString() }
      } else if (command.action === 'maintenance_receipt') {
        result = { node_id: id, request_id: req?.request_id ?? '', state: 'verified', ready: true }
      } else if (command.action === 'logs') {
        result = { lines: [{ timestamp: new Date().toISOString(), level: 'info', message: 'synthetic agent ready' }], total: 1 }
      } else if (command.action === 'host_metrics') {
        result = {
          sampled_at: new Date().toISOString(),
          cpu_percent: 5.2, load_avg_1: 0.12,
          mem_used_bytes: 256 * 1024 * 1024, mem_total_bytes: 1024 * 1024 * 1024, mem_percent: 25,
          disk_used_bytes: 2 * 1024 * 1024 * 1024, disk_total_bytes: 20 * 1024 * 1024 * 1024, disk_percent: 10,
          process_rss_bytes: 32 * 1024 * 1024, open_fds: 64, fd_limit: 65536, goroutines: 32, uptime_sec: 3600,
          acme_status: { enabled: false, state: 'disabled', domains: [] },
        }
      } else if (command.action === 'submit') {
        const document = req.request
        assert.equal(document.node_id, id)
        assert.equal(document.template_hash, template)
        assert.ok(document.engine_build_id === '' || document.engine_build_id === engine, `unexpected engine_build_id: ${document.engine_build_id}`)
        if (agent.latest) {
          assert.ok(document.node_revision >= agent.latest.node_revision, 'request revisions cannot go backward')
          if (document.node_revision === agent.latest.node_revision) assert.equal(document.request_id, agent.latest.request_id)
        }
        agent.latest = document
        result = { node_id: id, latest: {
          id: document.request_id, revision: document.node_revision, payload_hash: document.payload_hash,
          state: agent.verify ? 'verified' : 'applied',
        } }
      } else {
        throw Error('Unexpected synthetic Agent command: ' + command.action)
      }
      await readJSON(agentBase, '/agent/receipt', headers, { command_id: command.id, result }, 200)
    }
  })().catch(error => { agent.failure = error })
  return agent
}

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
    agents.push(syntheticAgent(agentBase, id, registered.agent_token, [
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
    await page.waitForURL(`**/operations/${result.operation_id}`)
    return result
  }
  if (flag === '--browser') {
    const require = createRequire(path.resolve(import.meta.dirname, '../web/package.json'))
    const { chromium } = require('@playwright/test')
    browser = await chromium.launch()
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
    await page.getByLabel('调整原因', { exact: true }).fill('smoke remove B')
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
    await page.getByText('凭证与停用', { exact: true }).click()
    await click('禁用用户')
    await page.getByLabel('停用原因', { exact: true }).fill('smoke disable')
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
    await page.getByLabel('启用原因', { exact: true }).fill('smoke enable')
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
    await stopServices()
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
      const afterRestore = await fetchSub(current.url, 200)
      if (phase === 'upgrade' && afterRestore !== restored) {
        // Newer controller releases emit explicit Surge ALPN for AnyTLS endpoints when configured.
        assert.equal(afterRestore.replace(/, alpn=h2(?=, skip-cert-verify=false)/g, ''), restored)
      } else {
        assert.equal(afterRestore, restored)
      }
      await stopServices()
      console.log('PASS', phase, 'isolated restore, two Agent identities, traffic counters, revoked and valid links')
    }
  }
  if (page) console.log('PASS production UI signed in, created, adjusted grants, showed partial/completed receipts, disabled and re-enabled the user (no API mocks)')
}

async function stopServices() {
  for (const agent of agents) agent.stopped = true
  await Promise.all(agents.map(agent => agent.done))
  await browser?.close()
  await Promise.all(children.splice(0).map(async ({ child }) => {
    if (child.pid && child.exitCode === null && child.signalCode === null) {
      const closed = once(child, 'close')
      child.kill('SIGTERM')
      const timer = setTimeout(() => child.kill('SIGKILL'), 5000)
      try { await closed } finally { clearTimeout(timer) }
    }
  }))
  agents.length = 0
}

try {
  await smoke()
} finally {
  await stopServices()
  await rm(dir, { recursive: true, force: true })
}
