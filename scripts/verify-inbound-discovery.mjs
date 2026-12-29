import assert from 'node:assert/strict'
import { readFile, writeFile } from 'node:fs/promises'
import { port } from './fleet-runtime.mjs'

export async function verifyInboundDiscovery({ secondary, uid, stop, jsonFile, local, until, api, completed, probe }) {
  // Add a local listener outside the panel, as on an existing installation.
  await stop(secondary.child)
  const extraPort = await port(), extraPassword = crypto.randomUUID()
  const filename = secondary.id + '/config.json'
  const liveCfg = await jsonFile(filename)
  liveCfg.inbounds.push({ ...liveCfg.inbounds[0], tag:'local-only', listen_port:extraPort, users:[{ name:'local_seed', password:extraPassword }] })
  const beforeDiscovery = JSON.stringify(liveCfg)
  await writeFile(local(filename), beforeDiscovery)
  secondary.child = secondary.start({})
  const discovered = await until('local listener automatically available', async () => {
    const config = await api('/nodes/' + secondary.id + '/config')
    return config.protocol_catalog?.items.find(item => item.tag === 'local-only' && item.managed)
  })
  assert.equal((await readFile(local(filename), 'utf8')) === beforeDiscovery, true, 'discovery rewrote local listener')
  assert.equal(discovered.managed_users.length,0)
  assert.deepEqual(discovered.local_users,['local_seed'])
  assert.equal((await api('/users/' + uid)).active_endpoints.some(ep => ep.inbound_id === discovered.inbound_id),false)
  const batch = await api('/users/batch',{ users:[{display_name:'direct one'},{display_name:'direct two'}], endpoints:[{node_id:secondary.id,inbound_id:discovered.inbound_id}] })
  await completed('/operations/' + batch.operation_id)
  const appliedCfg = await jsonFile(filename)
  const extra = appliedCfg.inbounds.find(item => item.tag === 'local-only')
  assert.equal(extra.users.length,3)
  assert.equal(new Set(extra.users.map(u => u.password)).size,3)
  for (const id of batch.user_ids) {
    assert.deepEqual((await api('/users/' + id)).active_endpoints.map(ep => ep.inbound_id),[discovered.inbound_id])
    assert.ok(extra.users.some(u => u.name === id))
  }
  await probe({...secondary,serverPort:extraPort}, { password:extraPassword },true)
  console.log('PASS automatic discovery without config rewrite, no group expansion, two direct grants and original local user still connected')
}
