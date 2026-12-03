// Run with `node scripts/native-fleet-smoke.mjs [SBCTL_BINARY SING_BOX_BINARY]`.
// With no arguments, build both adjacent Go worktrees. All service state is temporary.
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import dgram from 'node:dgram'
import { once } from 'node:events'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import http from 'node:http'
import net from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const loopback = '127.0.0.1'
const root = path.join(import.meta.dirname, '..')
const args = process.argv.slice(2)
if (args.length !== 0 && args.length !== 2) throw Error('Expected either no arguments or two binary paths')
process.umask(0o077)
const dir = await mkdtemp(path.join(tmpdir(), 'sbctl-native-'))
const local = name => path.join(dir, name)
const children = new Set()
let relayEnabled = true
let relayPort
const channels = new Set()
const relay = net.createServer(peer => {
  if (!relayEnabled) { peer.destroy(); return }
  const upstream = net.connect(relayPort, loopback)
  channels.add(peer)
  const close = () => { peer.destroy(); upstream.destroy(); channels.delete(peer) }
  peer.on('error', close).on('close', close)
  upstream.on('error', close).on('close', close)
  peer.pipe(upstream).pipe(peer)
})
const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('SBCTL_')))
const responseBody = Buffer.alloc(8192, 'a')
const deliveredRequests = new Set()
const heldTransfers = new Map()
const routedHost = 'fleet-smoke.invalid'
const origin = http.createServer((req, res) => {
  deliveredRequests.add(req.url)
  res.setHeader('Connection', 'close')
  if (req.url.startsWith('/sample-')) {
    res.write(responseBody)
    const stream = setInterval(() => res.write(responseBody), 250)
    heldTransfers.set(req.url, () => res.end())
    res.on('close', () => { clearInterval(stream); heldTransfers.delete(req.url) })
  } else {
    res.end(responseBody)
  }
})
function run(binary, argv, env = {}) {
  const child = spawn(binary, argv, { cwd: dir, env: { ...cleanEnv, ...env }, stdio: 'ignore' })
  children.add(child)
  return child
}
async function stop(child) {
  if (child.exitCode === null && child.signalCode === null) {
    const closed = once(child, 'close')
    child.kill('SIGTERM')
    const force = setTimeout(() => child.kill('SIGKILL'), 8000)
    try { await closed } finally { clearTimeout(force) }
  }
  children.delete(child)
}
async function until(label, check, timeout = 60000, interval = 250) {
  const deadline = Date.now() + timeout
  do {
    for (const child of children) {
      if (child.exitCode !== null || child.signalCode !== null) throw Error(`${path.basename(child.spawnfile)} exited during ${label}`)
    }
    const value = await check()
    if (value) return value
    await sleep(interval)
  } while (Date.now() < deadline)
  throw Error(`Timed out waiting for ${label}`)
}
async function listen(server) {
  server.listen(0, loopback)
  await once(server, 'listening')
  return server.address().port
}
async function port() {
  const server = net.createServer()
  const number = await listen(server)
  await new Promise(resolve => server.close(resolve))
  return number
}
async function udpPort() {
  const socket = dgram.createSocket('udp4')
  socket.bind(0, loopback)
  await once(socket, 'listening')
  const number = socket.address().port
  await new Promise(resolve => socket.close(resolve))
  return number
}
async function jsonFile(name) { return JSON.parse(await readFile(local(name), 'utf8')) }
async function smoke() {
  let [sbctl, box] = args.map(file => path.resolve(file))
  if (!sbctl) {
    sbctl = local('sbctl')
    box = local('sing-box')
    execFileSync('go', ['build', '-mod=readonly', '-o', sbctl, './cmd/sbctl'], { cwd: root, stdio: 'inherit' })
    execFileSync('go', ['build', '-mod=readonly', '-tags', 'with_quic', '-o', box, './cmd/sing-box'], { cwd: path.join(root, '../sing-box'), stdio: 'inherit' })
  }
  const originPort = await listen(origin)
  const [controllerPort, publicPort] = await Promise.all([port(), port()])
  relayPort = controllerPort
  const relayBase = `http://${loopback}:${await listen(relay)}`
  const base = `http://${loopback}:${controllerPort}`
  const publicBase = `http://${loopback}:${publicPort}`
  const env = { SBCTL_CONFIG: local('server.toml'), SBCTL_PUBLIC_DIR: local('public') }
  await writeFile(env.SBCTL_CONFIG, `public_base_url = "https://test.invalid"\nallowed_origins = [${JSON.stringify(base)}]\nsecure_cookie = false\n` +
    Object.entries({ control_db: 'control.db', traffic_db: 'traffic.db', traffic_snapshot: 'traffic.json', key_file: 'master.key', public_dir: 'public', inventory_file: 'inventory.json', discovery_file: 'discovery.json', web_dir: 'web' }).map(([key, file]) => `${key} = ${JSON.stringify(local(file))}`).join('\n'))
  execFileSync(sbctl, ['initialize', '--password-file', local('admin')], { cwd: dir, env: { ...cleanEnv, ...env }, stdio: 'ignore' })
  run(sbctl, ['serve', '--listen', `${loopback}:${controllerPort}`], env)
  run(sbctl, ['subscriptions', '--listen', `${loopback}:${publicPort}`], env)
  const get = (url, init = {}) => fetch(url, { ...init, redirect: 'error', signal: AbortSignal.timeout(5000) })
  await until('controller health', () => get(`${base}/healthz`).then(res => res.ok, () => false))
  const headers = { Origin: base, 'Content-Type': 'application/json' }
  async function api(route, body) {
    const method = body === undefined ? 'GET' : 'POST'
    const res = await get(`${base}/api/v1${route}`, { method, headers: { ...headers, 'Idempotency-Key': crypto.randomUUID() }, body: body === undefined ? undefined : JSON.stringify(body) })
    const data = await res.json()
    if (!res.ok) throw Error(`${method} ${route} returned ${res.status} (${data.code ?? data.error?.code ?? 'unknown'})`)
    if (route === '/session') {
      headers.Cookie = res.headers.getSetCookie()[0].split(';')[0]
      headers['X-CSRF-Token'] = data.csrf_token
    }
    return data
  }
  async function completed(route) {
    return until(route, async () => {
      const item = await api(route)
      if (['failed', 'superseded'].includes(item.state)) throw Error(`${route} ${item.state}: ${item.error_code ?? item.targets?.[0]?.error_code ?? 'unknown'}`)
      return item.state === 'completed' && item
    })
  }
  await api('/session', { login_name: 'admin', password: (await readFile(local('admin'), 'utf8')).trim() })
  const cert = local('cert.pem'), key = local('key.pem')
  execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost', '-keyout', key, '-out', cert], { stdio: 'ignore' })
  const fleet = []
  for (const id of ['node_one', 'node_two', 'node_three']) {
    const draft = { id, name: id, region:'test', location:'test', group_id:'grp_test', group_name:'Test', connection:{address:`100.64.0.${fleet.length + 2}`}, container:'sing-box', config_dir:'/etc/sing-box', public_host:loopback, server_name:'localhost' }
    const enrolled = await api('/nodes/enroll', {draft,control_url:base})
    const serverPort = await port()
    const fixturePassword = crypto.randomUUID()
    const inbound = {type:'anytls', tag:'entry', listen:loopback, listen_port:serverPort, users:[{name:'local_fixture',password:fixturePassword}], tls:{enabled:true,server_name:'localhost',certificate_path:cert,key_path:key}}
    const inbounds = [inbound]
    let tuic
    if (id === 'node_one') {
      const fixture = {uuid: crypto.randomUUID(), password: crypto.randomUUID()}
      tuic = {port: await udpPort(), fixture}
      inbounds.push({
        type: 'tuic', tag: 'tuic-udp', listen: loopback, listen_port: tuic.port,
        users: [{name: 'local_fixture', ...fixture}],
        tls: {...inbound.tls, alpn: ['h3']},
      })
    }
    await mkdir(local(id))
    const config = local(`${id}/config.json`)
    // The dedicated test domain has an explicit routing override; no DNS resolver is needed.
    const route = {rules: [{domain: [routedHost], action: 'route', outbound: 'direct', override_address: loopback}]}
    await writeFile(config, JSON.stringify({inbounds, outbounds:[{type:'direct',tag:'direct'}], route}))
    const nodeEnv = {SBCTL_CONTROL_URL:id === 'node_three' ? relayBase : base, SBCTL_NODE_ID:id, SBCTL_STATE_DIR:local(`${id}/state`)}
    if (process.platform === 'linux' && id === 'node_one') nodeEnv.SBCTL_TRAFFIC_INTERFACE = 'lo'
    const start = extra => run(box, ['-c',config,'run'], {...nodeEnv,...extra})
    const child = start({SBCTL_REGISTRATION_CODE:enrolled.registration_code})
    const live = () => api(`/traffic/live?node=${id}`)
    await until(`fresh sample on ${id}`, async () => (await live()).nodes.some(n => n.node_id===id && n.fresh && Date.parse(n.sampled_at)>0))
    const inspect = await api('/node-jobs', {kind:'inspect',draft,inspection_id:'',expected_version:0})
    await completed(`/node-jobs/${inspect.job_id}`)
    const adopt = await api('/node-jobs', {kind:'configure',draft,inspection_id:inspect.job_id,expected_version:0})
    await completed(`/node-jobs/${adopt.job_id}`)
    fleet.push({id,serverPort,fixturePassword,tuic,start,child,live,state: name => jsonFile(`${id}/state/${name}.json`)})
  }
  const [primary, secondary, returning] = fleet
  console.log('PASS three independent agents registered, sampled, inspected and adopted')
  const created = await api('/users',{display_name:'native smoke', group_ids:['grp_test']})
  const granted = await completed(`/operations/${created.operation_id}`)
  const uid = granted.user_id
  assert.deepEqual(granted.targets.filter(t => t.state==='verified').map(t => t.node_id).sort(), fleet.map(n => n.id).sort())
  const links = await api(`/users/${uid}/subscription-link`, null)
  const publicURLs = ['url','mihomo_url'].map(key => publicBase + new URL(links[key]).pathname)
  const [surge, mihomo] = await Promise.all(publicURLs.map(url => get(url)))
  assert.equal(surge.status,200); assert.equal(mihomo.status,200)
  const profile = await surge.text()
  // Each attempt starts a new authenticated protocol session.
  async function probe(node, credentials, expectDelivery, checkTargets = false) {
    const clientPort = await port()
    const tls = {enabled: true, server_name: 'localhost', certificate_path: cert}
    const outbound = credentials.uuid
      ? {type: 'tuic', server_port: node.tuic.port, ...credentials, tls: {...tls, alpn: ['h3']}}
      : {type: 'anytls', server_port: node.serverPort, ...credentials, tls}
    const clientConfig = {
      inbounds: [{type: 'direct', tag: 'test', listen: loopback, listen_port: clientPort, network: 'tcp', override_address: checkTargets ? routedHost : loopback, override_port: originPort}],
      outbounds: [{...outbound, tag: 'node', server: loopback}],
      route: {final: 'node'},
    }
    const clientFile = local('client.json')
    await writeFile(clientFile,JSON.stringify(clientConfig))
    const client = run(box,['-c',clientFile,'run'])
    const marker = `/${checkTargets ? 'sample-' : ''}${crypto.randomUUID()}`
    try {
      await until('local client listening', () => new Promise(resolve => {
        const socket = net.connect(clientPort,loopback)
        socket.once('connect', () => {socket.destroy();resolve(true)})
        socket.once('error', () => resolve(false))
      }))
      let delivered = false
      if (checkTargets) {
        const res = await fetch(`http://${loopback}:${clientPort}${marker}`, {headers: {Connection: 'close'}, signal: AbortSignal.timeout(45_000)})
        try {
          await until('active domain/IP rows, observed target, positive sampled speed', async () => {
            const live = await node.live()
            const ranks = live.rankings
            const item = live.active_items.find(c => c.domain === routedHost && c.domain_source === 'requested' && c.requested_destination === `${routedHost}:${originPort}` && c.destination_ip === loopback && c.destination_port === originPort)
            const domain = ranks.domains.find(c => c.name === routedHost)
            const ip = ranks.destination_ips.find(c => c.name === loopback)
            return item && live.rate_node_count === 1 && live.nodes.some(n => n.node_id === node.id && n.rate_valid) &&
              ranks.sampled_nodes === 1 && ranks.rate_nodes === 1 && ranks.truncated_nodes === 0 &&
              ranks.domain_connections >= 1 && ranks.ip_connections >= 1 && domain?.download_bps > 0 && ip?.download_bps > 0 &&
              BigInt(domain.download_bytes) >= BigInt(responseBody.length) && BigInt(ip.download_bytes) >= BigInt(responseBody.length)
          }, 30_000)
        } finally { heldTransfers.get(marker)?.() }
        delivered = res.ok && (await res.arrayBuffer()).byteLength >= responseBody.length
      } else {
        try {
          const res = await get(`http://${loopback}:${clientPort}${marker}`,{headers:{Connection:'close'}})
          delivered = res.ok && Buffer.from(await res.arrayBuffer()).equals(responseBody)
        } catch { /* A revoked credential closes the client request. */ }
      }
      assert.equal(delivered,expectDelivery,`Unexpected ${outbound.type} client result on ${node.id}`)
      assert.equal(deliveredRequests.has(marker),expectDelivery,`Unexpected ${outbound.type} origin delivery on ${node.id}`)
    } finally { await stop(client) }
  }
  for (const n of fleet) {
    const line = profile.split('\n').find(line => line.startsWith(`${n.id}-ANYTLS = anytls, ${loopback}, ${n.serverPort}, `))
    n.managedPassword = /password=([^,\s]+)/.exec(line ?? '')?.[1]
    assert.ok(n.managedPassword,`Missing node credential for ${n.id}`)
    await probe(n,{password: n.managedPassword},true, n === primary)
    const record = (await n.state('state')).latest_request
    assert.equal(record.state,'verified')
    assert.ok(record.document.users.some(u => u.user_id===uid && u.password===n.managedPassword))
    if (n.tuic) {
      const tuicLine = profile.split('\n').find(line => line.startsWith(`${n.id}-TUIC = tuic-v5, ${loopback}, ${n.tuic.port}, `))
      const uuid = /uuid=([^,\s]+)/.exec(tuicLine ?? '')?.[1]
      const password = /password=([^,\s]+)/.exec(tuicLine ?? '')?.[1]
      assert.ok(uuid && password, 'Missing TUIC credentials in subscription')
      assert.ok(record.document.users.some(u => u.protocol === 'tuic' && u.user_id === uid && u.uuid === uuid && u.password === password))
      n.tuic.managed = {uuid, password}
      await probe(n, n.tuic.managed, true)
      console.log('PASS managed TUIC credential delivered 8192 bytes through the QUIC listener with verified TLS')
    }
    n.grantedRevision = record.revision
  }
  relayEnabled = false
  for (const channel of channels) channel.destroy()
  const offlineMinute = (Math.floor(Date.now()/60000) + 1) * 60000
  const offlineDate = new Date(offlineMinute).toISOString()
  const bucketFile = offlineDate.slice(0,16).replace(/[-:]/g,'') + 'Z.json'
  const minutePoint = async () => (await api(`/traffic/live/minutes?node=${returning.id}&minutes=10`)).points.find(p => Date.parse(p.timestamp) === offlineMinute)
  const history = () => api(`/traffic/connections?node=${primary.id}`)
  await until('closed connection persisted original domain, routed literal IP and port', async () => {
    const connections = await history()
    return connections.items.some(c => c.domain === routedHost && c.domain_source === 'requested' && c.requested_destination === `${routedHost}:${originPort}` && c.destination_ip === loopback && c.destination_port === originPort && BigInt(c.download_bytes) >= BigInt(responseBody.length))
  })
  console.log('PASS live rankings, measured domain/IP rates, coverage, original request and historical target fields')
  const traffic = async () => (await api(`/traffic?scope=inbounds&node=${primary.id}`)).nodes[0]
  await until('acknowledged nonzero transfer', async () => {
    const [stats, ledger, connections] = await Promise.all([traffic(),primary.state('ledger'),history()])
    return Number(stats.inbound_upload_bytes)>0 && Number(stats.inbound_download_bytes)>=responseBody.length && ledger.acked_connection_seq>0 && connections.total>0 && !connections.history_gap
  })
  const before = await primary.state('ledger')
  const previousToken = (await primary.state('agent')).agent_token
  console.log('PASS all three managed credentials transferred data, both subscriptions, positive persisted totals and connection ACK')
  if (process.platform === 'linux') {
    await until('Linux loopback interface counters observed at controller', async () => {
      const nic = await api('/traffic/interface?node=node_one')
      return nic.selected_interface === 'lo' && nic.sample_count >= 2 && BigInt(nic.observed_rx_bytes ?? 0) > 0n && BigInt(nic.observed_tx_bytes ?? 0) > 0n
    })
    console.log('PASS opted-in Linux interface RX and TX observed independently of proxy totals')
  }
  await stop(primary.child)
  const restarted = Date.now()
  primary.child = primary.start({})
  await until('new sample after process restart', async () => (await primary.live()).nodes.some(n=>n.fresh && Date.parse(n.sampled_at)>=restarted))
  const after = await primary.state('ledger')
  assert.equal(after.ledger_id,before.ledger_id)
  assert.notEqual(after.source_epoch,before.source_epoch)
  assert.ok(after.snapshot_seq>before.snapshot_seq)
  assert.ok(after.acked_connection_seq>=before.acked_connection_seq)
  assert.equal((await primary.state('agent')).agent_token===previousToken,true)
  assert.equal((await history()).history_gap,false)
  assert.equal(after.gap_count,before.gap_count)
  console.log('PASS native process restart, persistent identity, ledger and connection continuity')
  // This entire UTC minute is offline; the isolated proxy can still carry real user traffic.
  await until('start of an entirely offline UTC minute', () => Date.now() >= offlineMinute + 1000, 65000)
  await probe(returning, {password: returning.fixturePassword}, true)
  // Let the real management heartbeat expire. Neither the database nor the clock is modified.
  await until('third agent declared offline', async () => (await api(`/nodes?q=${returning.id}`)).items.some(n => n.id===returning.id && n.agent_state==='offline'), 85_000, 1000)
  const user = await api(`/users/${uid}`)
  const disabled = await api(`/users/${uid}/disable`,{revision:user.revision,reason:'native smoke complete'})
  for (const url of publicURLs) assert.equal((await get(url)).status,404)
  const operation = `/operations/${disabled.operation_id}`
  await until('two verified revocations and one unreachable target', async () => {
    const update = await api(operation)
    const states = new Map(update.targets.map(t => [t.node_id,t.state]))
    return states.size===3 && update.state==='partial' && states.get(primary.id)==='verified' && states.get(secondary.id)==='verified' && states.get(returning.id)==='unreachable'
  })
  async function verifyRevoked(n) {
    const record = (await n.state('state')).latest_request
    assert.ok(record.revision>n.grantedRevision && record.state==='verified')
    assert.ok(!record.document.users.some(u => u.user_id===uid))
    assert.ok(record.document.revoked_credentials.length>0)
    await probe(n,{password: n.fixturePassword},true)
    await probe(n,{password: n.managedPassword},false)
    if (n.tuic) {
      await probe(n, n.tuic.managed, false)
      await probe(n, n.tuic.fixture, true)
      console.log('PASS revoked TUIC credential denied, same QUIC listener delivered traffic for the retained user')
    }
  }
  await verifyRevoked(primary)
  await verifyRevoked(secondary)
  assert.equal((await returning.state('state')).latest_request.revision,returning.grantedRevision)
  console.log('PASS offline third node, immediate dual subscription 404, two reachable nodes verified revocation and refused old credentials')
  const backfill = await until('durable offline minute with measured traffic', async () => {
    try {
      const bucket = await jsonFile(`${returning.id}/state/minute-history/${bucketFile}`)
      return bucket.samples > 0 && bucket.download_peak > 0 && bucket
    } catch (err) { if (err.code !== 'ENOENT') throw err }
  }, 85000)
  assert.equal((await minutePoint())?.sample_count, 0)
  await stop(returning.child)
  const reconnected = Date.now()
  relayEnabled = true
  returning.child = returning.start({})
  await until('fresh sample from returning node', async () => (await returning.live()).nodes.some(n => n.node_id===returning.id && n.fresh && Date.parse(n.sampled_at)>=reconnected))
  const expectedSamples = backfill.samples + (backfill.baseline_samples ?? 0)
  await until('confirmed offline minute sample count after process restart', async () => (await minutePoint())?.sample_count === expectedSamples)
  const restoredPoint = await minutePoint()
  assert.equal(restoredPoint.sampled_nodes, 1)
  assert.equal(restoredPoint.rate_nodes, 1)
  assert.equal(restoredPoint.rate_sample_count, backfill.samples)
  assert.equal(restoredPoint.avg_active_connections, (backfill.active_sum + (backfill.baseline_active_sum ?? 0)) / expectedSamples)
  assert.equal(restoredPoint.peak_node_download_bps, backfill.download_peak)
  assert.equal(restoredPoint.avg_download_bps, backfill.download_sum / backfill.samples)
  await until('pruning after minute acknowledgement', async () => {
    try { await jsonFile(`${returning.id}/state/minute-history/${bucketFile}`); return false }
    catch (err) { if (err.code !== 'ENOENT') throw err; return true }
  })
  console.log('PASS network-isolated node persisted a real UTC minute of traffic, restarted, backfilled it and pruned only after acknowledgement')
  const final = await completed(operation)
  assert.deepEqual(final.targets.filter(t => t.state==='verified').map(t=>t.node_id).sort(),fleet.map(n=>n.id).sort())
  await verifyRevoked(returning)
  for (const url of publicURLs) assert.equal((await get(url)).status,404)
  console.log('PASS third node resumed its own state, applied revocation, accepted control credential and denied the revoked credential')
}
try { await smoke() } finally {
  await Promise.all([...children].map(stop))
  for (const channel of channels) channel.destroy()
  if (relay.listening) await new Promise(resolve => relay.close(resolve))
  origin.closeAllConnections()
  if (origin.listening) await new Promise(resolve => origin.close(resolve))
  await rm(dir,{recursive:true,force:true})
}
