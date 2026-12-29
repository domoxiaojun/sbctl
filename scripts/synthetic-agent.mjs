import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { setTimeout as sleep } from 'node:timers/promises'

export const fetchLocal = (url, options = {}) => fetch(url, { signal: AbortSignal.timeout(6000), redirect: 'error', ...options })
export async function readJSON(base, route, headers, body, expected) {
  const method = body === undefined ? 'GET' : 'POST'
  const res = await fetchLocal(`${base}/api/v1${route}`, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) })
  const data = await res.json()
  if (res.status !== expected) throw Error(`${method} ${route}: expected ${expected}, got ${res.status} (${data.code ?? 'no code'})`)
  return { res, data }
}

export function syntheticAgent(candidate, agentBase, id, token, endpoints) {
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
      if (command.action === 'inspect' || command.action === 'diagnose') result = configuration
      else if (command.action === 'configure') {
        assert.equal(req.node_id, id)
        result = configuration
      } else if (command.action === 'config_snapshot') {
        // v0.13.5 omitted node_id in config_snapshot requests.
        if (!candidate || req.node_id !== undefined) assert.equal(req.node_id, id)
        result = { ...observed, node_id: id, config, template_hash: template, config_hash: template,
          applied: true, external: false, node_revision: agent.latest?.node_revision ?? 0 }
      } else if (command.action === 'protocols') {
        if (req.discovery) {
          assert.equal(req.discovery.semantic_hash, observed.semantic_hash)
          assert.equal(req.discovery.template_hash, template)
          for (const tag of req.discovery.tags) {
            const inbound = config.inbounds.find(item => item.tag === tag)
            assert.ok(inbound && req.discovery.server)
            if (!endpoints.some(ep => ep.tag === tag)) endpoints.push({ tag, inbound_id: 'inb_' + tag, protocol: inbound.type, port: inbound.listen_port, server: req.discovery.server })
          }
        }
        result = {
          ...(req.include_features ? { supports_presets: false } : {}),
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
      } else if (command.action === 'submit') {
        const document = req.request
        assert.equal(document.node_id, id)
        assert.equal(document.template_hash, template)
        assert.equal(document.engine_build_id, engine)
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
