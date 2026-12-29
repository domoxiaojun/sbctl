import type { Schema } from '../api/types'
type NodeState = { nodes: Schema['Node'][]; groups: Schema['Group'][]; users?: Schema['User'][]; operations?: Schema['Operation'][]; authorizedNodes?: Record<string, string[]>; nodeConfigHistory?: Record<string, Schema['NodeConfigHistoryItem'][]> }
const demoImage = 'ghcr.io/domoxiaojun/sing-box@sha256:08665846f88a6a63dc085ade8e13a420eb1da287b804a9e7292b88f2118082d8'
const demoInstallCommand = "printf '%s\\n' '演示模式：请在真实主控的快速部署页生成目标 VPS 的部署命令。'"
const defaultBilling = (): Schema['NodeBilling'] => ({ quota_bytes: '0', reset_day: 1, accounting_mode: 'both', warn_percent: 80, source: 'inbounds', cycle_timezone: 'Asia/Singapore', auto_drain_percent: 0, monthly_cost: 0, currency: 'USD', billing_cycle: 'monthly', renew_at: '', auto_renew: false, renew_remind_days: 7 })
export function createNodeManagementDemo(state: () => NodeState, storage?: Pick<Storage, 'getItem' | 'setItem'>) {
  const jobs = new Map<string, Schema['NodeJob']>(), configurations = new Map<string, Schema['NodeConfiguration']>(), requests = new Map<string, { input: string; result: unknown }>(), sections = new Map<string, { hash: string; sections: Schema['NodeConfigView']['sections']; outbounds?: Schema['NodeConfigView']['outbounds'] }>()
  const storageKey = 'sbctl-demo-node-management-v1'
  try { const saved = JSON.parse(storage?.getItem(storageKey) ?? '{}');for (const [k,v] of saved.jobs ?? []) jobs.set(k,v);for (const [k,v] of saved.configurations ?? []) configurations.set(k,v);for (const [k,v] of saved.requests ?? []) requests.set(k,v);for (const [k,v] of saved.sections ?? []) sections.set(k,v) } catch { /* synthetic state may reset */ }
  const json = (body: unknown, status = 200) => { try { storage?.setItem(storageKey, JSON.stringify({jobs:[...jobs], configurations:[...configurations],requests:[...requests],sections:[...sections]})) } catch { /* synthetic storage unavailable */ }; return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }) }
  const failure = (message: string) => json({ code: 'NODE_INVALID', message }, 409)
  const applyBillingView = (n: Schema['Node'], b: Schema['NodeBilling']) => {
    const src = b.source || 'inbounds'
    const tz = b.cycle_timezone || 'Asia/Singapore'
    const drainPct = b.auto_drain_percent ?? 0
    const ifaceUsed = BigInt(n.billing.interface_used_bytes || n.billing.used_bytes || '0')
    const inboundUsed = BigInt(n.billing.upload_bytes || '0') + BigInt(n.billing.download_bytes || '0')
    const quota = BigInt(b.quota_bytes || '0')
    const used = src === 'host_interface' ? ifaceUsed : (inboundUsed > 0n ? inboundUsed : BigInt(n.billing.used_bytes || '0'))
    const pct = quota > 0n ? Math.round(Number(used * 10000n / quota)) / 100 : 0
    n.billing = {
      ...n.billing,
      quota_bytes: quota.toString(),
      used_bytes: used.toString(),
      interface_used_bytes: ifaceUsed.toString(),
      reset_day: b.reset_day,
      accounting_mode: b.accounting_mode,
      warn_percent: b.warn_percent,
      source: src,
      cycle_timezone: tz,
      auto_drain_percent: drainPct,
      auto_drained: n.billing.auto_drained ?? false,
      monthly_cost: b.monthly_cost ?? 0,
      monthly_equivalent_cost: (() => {
        const c = b.monthly_cost ?? 0
        const div = b.billing_cycle === 'quarterly' ? 3 : b.billing_cycle === 'semiannual' ? 6 : b.billing_cycle === 'annual' ? 12 : 1
        return Math.round((c / div) * 100) / 100
      })(),
      currency: b.currency ?? 'USD',
      billing_cycle: b.billing_cycle ?? 'monthly',
      renew_at: b.renew_at ?? '',
      auto_renew: b.auto_renew ?? false,
      renew_remind_days: b.renew_remind_days ?? 7,
      used_percent: pct,
      state: quota === 0n ? 'unconfigured' : pct >= 100 ? 'exceeded' : pct >= b.warn_percent ? 'warning' : n.billing.completeness === 'complete' ? 'normal' : 'unknown',
    }
  }
  const hydrateCatalogUsers = (nodeId: string, cat: Schema['ProtocolCatalog'] | null): Schema['ProtocolCatalog'] | null => {
    if (!cat) return null
    const allUsers = state().users ?? []
    return {
      ...cat,
      items: cat.items.map(item => {
        const iid = item.inbound_id
        const managed_users = iid
          ? allUsers
            .filter(u => u.status !== 'disabled' && (u.active_endpoints ?? []).some(ep => ep.node_id === nodeId && ep.inbound_id === iid))
            .map(u => ({ id: u.id, display_name: u.display_name, status: u.status }))
          : []
        const localEntries: Schema['ProtocolLocalEntry'][] = item.local_entries ?? (item.local_users ?? []).map((name, idx) => ({
          index: idx,
          name,
          kind: name.startsWith('未命名') ? 'unnamed' : name === '单密码入口' ? 'single_password' : 'named',
          has_password: true,
          has_uuid: item.protocol === 'vless' || item.protocol === 'vmess' || item.protocol === 'tuic',
          bytes_24h: idx === 0 ? '52428800' : '0',
          bytes_7d: idx === 0 ? '419430400' : '0',
          last_seen_at: idx === 0 ? new Date(Date.now() - 1800_000).toISOString() : null,
          activity_state: idx === 0 ? 'active' : 'idle',
        }))
        const upgrade_capability: Schema['ProtocolItem']['upgrade_capability'] = item.upgrade_capability ?? (
          !item.enabled || item.protocol === 'direct' || item.retirement
            ? 'none'
            : item.managed
              ? (localEntries.length > 0 ? 'ready_to_promote' : 'none')
              : (item.protocol === 'shadowsocks' && item.method && !item.method.startsWith('2022-') ? 'needs_multiuser_config' : 'auto_join_and_promote')
        )
        return { ...item, managed_users, local_entries: localEntries, upgrade_capability }
      }),
    }
  }
  const config = (id: string): Schema['NodeConfiguration'] | null => {
    if (configurations.has(id)) {
      const saved = configurations.get(id)!
      return { ...saved, protocol_catalog: hydrateCatalogUsers(id, saved.protocol_catalog) }
    }
    const n = state().nodes.find(n => n.id === id); if (!n) return null
    const group = state().groups.find(g => g.node_ids.includes(id)) ?? state().groups[0]
    const billing: Schema['NodeBilling'] = {
      quota_bytes: n.billing.quota_bytes, reset_day: n.billing.reset_day, accounting_mode: n.billing.accounting_mode, warn_percent: n.billing.warn_percent,
      source: n.billing.source, cycle_timezone: n.billing.cycle_timezone, auto_drain_percent: n.billing.auto_drain_percent,
      monthly_cost: n.billing.monthly_cost ?? 0, currency: n.billing.currency ?? 'USD', billing_cycle: n.billing.billing_cycle ?? 'monthly',
      renew_at: n.billing.renew_at ?? '', auto_renew: n.billing.auto_renew ?? false, renew_remind_days: n.billing.renew_remind_days ?? 7,
    }
    return { protocol_catalog: null, version: 0, billing, draft: { id, name: n.name, region: n.region, location: n.location, public_host: n.public_host, public_ipv4: n.public_ipv4 ?? '', public_ipv6: n.public_ipv6 ?? '', subscription_address_mode: n.subscription_address_mode ?? 'dual_stack', config_dir: '/etc/sing-box', container: 'sing-box', group_id: group.id, group_name: group.name, connection: { address: n.management_address, version: n.version } }, binding: { container: 'sing-box', image: 'ghcr.io/domoxiaojun/sing-box:latest', engine_build_id: 'a'.repeat(64) }, checked_at: null, last_check: null }
  }
  const editable = (id: string) => {
    if (!sections.has(id)) sections.set(id, {
      hash: 'c'.repeat(64),
      sections: { log: { level: 'info', timestamp: true }, dns: { servers: [{ type: 'local', tag: 'local' }] }, ntp: {}, route: { rules: [{ inbound: ['anytls-in', 'tuic-in'], action: 'sniff' }], final: 'direct' } },
      outbounds: [{ tag: 'direct', type: 'direct', server: '', server_port: 0 }],
    })
    return sections.get(id)!
  }
  const reconcileDemoUsers = (id: string) => {
    const cur = state(), n = cur.nodes.find(x => x.id === id)
    if (!n || n.enabled === false) return []
    const coveredGroups = new Set(cur.groups.filter(g => g.node_ids.includes(id)).map(g => g.id))
    const opIDs: string[] = []
    const stamp = new Date().toISOString()
    for (const u of cur.users ?? []) {
      if (u.status === 'disabled') continue
      if (!u.group_ids.some(gid => coveredGroups.has(gid))) continue
      const auth = cur.authorizedNodes?.[u.id] ?? cur.groups.filter(g => u.group_ids.includes(g.id)).flatMap(g => g.node_ids)
      if (auth.includes(id)) continue
      cur.authorizedNodes ??= {}
      cur.authorizedNodes[u.id] = [...new Set([...auth, id])]
      u.revision++
      u.node_count = cur.authorizedNodes[u.id].length
      n.users_count++
      const opId = `op-${crypto.randomUUID()}`
      opIDs.push(opId)
      cur.operations?.unshift({
        id: opId,
        kind: 'update_grants',
        subject: u.display_name,
        user_id: u.id,
        state: 'queued',
        created_at: stamp,
        targets: [{ node_id: n.id, name: n.name, state: 'queued', message: '等待应用授权' }],
        subscription_state: u.subscription_state,
      })
    }
    return opIDs
  }
  return async (req: Request, path: string): Promise<Response | null> => {
    if (!(path.startsWith('/node-') || path === '/nodes/enroll' || /^\/nodes\/[^/]+\/(config|metadata|jobs|agent-registration|disable|enable|delete|reconcile)$/.test(path))) return null
    if (path === '/node-discovery') return json({ available: true, sampled_at: new Date().toISOString(), message: '演示主机发现', hosts: [{ name: '香港新节点', address: '100.70.0.99', online: true, os: 'linux', node_id: '' }, { name: '暂离线主机', address: '100.70.0.98', online: false, os: 'linux', node_id: '' }] } satisfies Schema['NodeDiscovery'])
    if (path === '/node-onboarding') return json({ keys: { publish: '', stats: '' }, instructions: ['填写节点出口公网 IP 与节点组，并将该 IP 加入主控 agent_allowed_cidrs 白名单后生成部署命令。', '在目标 Linux VPS 执行一次命令，随后查看注册、检查与采样。'], release: '1.14.4-sbctl.6' } satisfies Schema['NodeOnboarding'])
    const body = req.method === 'GET' ? null : await req.json().catch(() => null)
    const key = req.headers.get('Idempotency-Key'), input = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(JSON.stringify({path,body}))))).map(v => v.toString(16).padStart(2, '0')).join('')
    if (key && requests.has(key)) { const old = requests.get(key)!; return old.input === input ? json(old.result, (path === '/node-jobs' || /^\/node-jobs\/[^/]+\/retry$/.test(path)) ? 202 : (path.endsWith('/agent-registration') || path === '/nodes/enroll') ? 201 : 200) : failure('请求标识内容不一致') }
    if (req.method === 'POST' && path === '/nodes/enroll') {
      if (!key) return failure('缺少请求标识')
      const enroll = body as Schema['NodeEnrollInput'], rawD = enroll.draft, bill = enroll.billing ?? defaultBilling()
      const autoId = rawD.id?.trim() || `node-${crypto.randomUUID().slice(0, 8)}`
      const d = { ...rawD, id: autoId, name: rawD.name?.trim() || autoId, region: rawD.region?.trim() || 'unassigned', location: rawD.location?.trim() || '待识别' }
      if (state().nodes.some(n => n.id === d.id || (d.connection.address && n.management_address === d.connection.address))) return failure('该节点 ID 或管理地址已登记')
      if (enroll.traffic_interface && (!/^[A-Za-z0-9_.-]{1,15}$/.test(enroll.traffic_interface) || ['.', '..'].includes(enroll.traffic_interface))) return failure('网卡名无效')
      const regCode = `DEMO_REG_${crypto.randomUUID().replaceAll('-', '')}`
      const anytlsTlsMounts = enroll.anytls && enroll.anytls.tls_mode !== 'acme' && enroll.anytls.certificate_path && enroll.anytls.key_path
        ? (enroll.anytls.mount_dir
          ? (enroll.anytls.certificate_path.startsWith('/etc/letsencrypt/') && enroll.anytls.key_path.startsWith('/etc/letsencrypt/')
            ? '      - /etc/letsencrypt:/etc/letsencrypt:ro\n'
            : `      - ${enroll.anytls.certificate_path.replace(/\/[^/]+$/, '')}:/run/sbctl-tls:ro\n`)
          : `      - ${enroll.anytls.certificate_path}:/run/sbctl-tls/cert.pem:ro\n      - ${enroll.anytls.key_path}:/run/sbctl-tls/key.pem:ro\n`)
        : ''
      const compose_yaml = `services:\n  sing-box:\n    image: ${demoImage}\n    container_name: ${d.container || 'sing-box'}\n    network_mode: host\n    restart: unless-stopped\n    environment:\n      SBCTL_CONTROL_URL: ${enroll.control_url || 'https://panel.example.invalid'}\n      SBCTL_NODE_ID: ${d.id}\n      SBCTL_REGISTRATION_CODE: ${regCode}\n${enroll.traffic_interface ? `      SBCTL_TRAFFIC_INTERFACE: ${JSON.stringify(enroll.traffic_interface)}\n` : ''}    volumes:\n      - ${d.config_dir || '/etc/sing-box'}:/etc/sing-box\n      - /var/lib/sing-box/sbctl:/var/lib/sing-box/sbctl\n${anytlsTlsMounts}    command: ["-c", "/etc/sing-box/config.json", "run"]\n`
      const stamp = new Date().toISOString()
      const created: Schema['Node'] = {
        ...state().nodes[0], id: d.id, name: d.name, region: d.region, location: d.location,
        management_address: d.connection.address, public_host: d.public_host,
        public_ipv4: d.public_ipv4 ?? '', public_ipv6: d.public_ipv6 ?? '',
        subscription_address_mode: d.subscription_address_mode ?? 'dual_stack',
        enabled: true, users_count: 0, revision: 0,
        status: 'offline', agent_state: 'unregistered', agent_version: '', agent_last_seen: null,
        config_event_seq: 0, config_semantic_hash: '', config_sync_state: 'unknown', config_sync_at: null, config_sync_error: null, config_external_drift: false,
        quality: { freshness: 'unknown', integrity_state: 'ok', has_historical_gap: false, gap_count: 0, started_at: stamp, sampled_at: null, synced_at: null },
        protocols: [], inbounds: [], outbounds: [], local_users: [], total_inbounds: 0,
        inbound_upload_bytes: '0', inbound_download_bytes: '0', outbound_upload_bytes: '0', outbound_download_bytes: '0',
        upload_bps: 0, download_bps: 0, active_connections: 0, live_fresh: false, live_rate_valid: false, live_sampled_at: null, live_received_at: null,
      }
      created.billing = { ...created.billing, upload_bytes: '0', download_bytes: '0', used_bytes: '0', completeness: 'unavailable' }
      applyBillingView(created, bill)
      state().nodes.unshift(created)
      const existingGroup = state().groups.find(g => g.id === d.group_id)
      if (existingGroup) { if (!existingGroup.node_ids.includes(d.id)) existingGroup.node_ids.push(d.id) }
      else state().groups.push({ id: d.group_id, name: d.group_name, node_ids: [d.id] })
      configurations.set(d.id, { protocol_catalog: null, version: 0, billing: bill, draft: d, binding: { bootstrap_anytls: enroll.anytls ?? null, bootstrap_presets: enroll.presets ?? [] }, checked_at: null, last_check: null })
      const result: Schema['NodeEnrollResult'] = { node_id: d.id, registration_code: regCode, expires_at: new Date(Date.now() + 15 * 60_000).toISOString(), compose_yaml, install_command: demoInstallCommand }
      requests.set(key, { input, result })
      return json(result, 201)
    }
    if (req.method === 'POST' && /^\/nodes\/[^/]+\/agent-registration$/.test(path)) {
      if (!key) return failure('缺少请求标识')
      const id = path.split('/')[2]
      if (!state().nodes.some(n => n.id === id)) return json({ code: 'NOT_FOUND', message: '节点不存在' }, 404)
      const result: Schema['AgentRegistration'] = { node_id: id, registration_code: `DEMO_REG_${crypto.randomUUID().replaceAll('-', '')}`, expires_at: new Date(Date.now() + 15 * 60_000).toISOString() }
      requests.set(key, { input, result })
      return json(result, 201)
    }
    if (req.method === 'POST' && /^\/nodes\/[^/]+\/disable$/.test(path)) {
      if (!key) return failure('缺少请求标识')
      const id = path.split('/')[2], saved = config(id), n = state().nodes.find(x => x.id === id)
      if (!saved || !n) return json({ code: 'NOT_FOUND', message: '节点不存在' }, 404)
      if (saved.version !== body?.version) return json({ code: 'STALE_REVISION', message: '节点信息已变化，请刷新后重试' }, 409)
      if (!n.enabled) return json({ code: 'ALREADY_DISABLED', message: '节点已处于暂停排空状态' }, 409)
      if (!body?.reason?.trim()) return json({ code: 'INVALID_REQUEST', message: '请填写暂停原因' }, 422)
      let revokedUsers = 0
      n.enabled = false
      n.users_count = 0
      const authMap = state().authorizedNodes
      for (const u of state().users ?? []) {
        if (u.status === 'disabled') continue
        const before = authMap?.[u.id] ?? state().groups.filter(g => u.group_ids.includes(g.id)).flatMap(g => g.node_ids)
        if (before.includes(id)) {
          revokedUsers++
          if (authMap) authMap[u.id] = before.filter(x => x !== id)
          else { state().authorizedNodes ??= {}; state().authorizedNodes![u.id] = before.filter(x => x !== id) }
          u.node_count = state().authorizedNodes![u.id].length
        }
      }
      saved.version++
      configurations.set(id, saved)
      const result: Schema['NodeLifecycleResult'] = { saved: true, version: saved.version, revoked_users: revokedUsers, reconciled_users: 0, operation_ids: [] }
      requests.set(key, { input, result }); return json(result)
    }
    if (req.method === 'POST' && /^\/nodes\/[^/]+\/enable$/.test(path)) {
      if (!key) return failure('缺少请求标识')
      const id = path.split('/')[2], saved = config(id), n = state().nodes.find(x => x.id === id)
      if (!saved || !n) return json({ code: 'NOT_FOUND', message: '节点不存在' }, 404)
      if (saved.version !== body?.version) return json({ code: 'STALE_REVISION', message: '节点信息已变化，请刷新后重试' }, 409)
      if (n.enabled) return json({ code: 'NOT_DISABLED', message: '节点当前已处于启用状态' }, 409)
      if (!body?.reason?.trim()) return json({ code: 'INVALID_REQUEST', message: '请填写启用原因' }, 422)
      n.enabled = true
      n.billing.auto_drained = false
      saved.version++
      configurations.set(id, saved)
      const opIDs = body.reconcile_grants ? reconcileDemoUsers(id) : []
      const result: Schema['NodeLifecycleResult'] = { saved: true, version: saved.version, revoked_users: 0, reconciled_users: opIDs.length, operation_ids: opIDs }
      requests.set(key, { input, result }); return json(result)
    }
    if (req.method === 'POST' && /^\/nodes\/[^/]+\/reconcile$/.test(path)) {
      if (!key) return failure('缺少请求标识')
      const id = path.split('/')[2], n = state().nodes.find(x => x.id === id)
      if (!n) return json({ code: 'NOT_FOUND', message: '节点不存在' }, 404)
      if (!n.enabled) return json({ code: 'NODE_DISABLED', message: '节点已暂停，请先恢复启用后再同步授权' }, 409)
      const opIDs = reconcileDemoUsers(id)
      const result: Schema['GrantReconcileResult'] = { saved: true, node_id: id, reconciled_users: opIDs.length, operation_ids: opIDs }
      requests.set(key, { input, result }); return json(result)
    }
    if (req.method === 'POST' && /^\/nodes\/[^/]+\/delete$/.test(path)) {
      if (!key) return failure('缺少请求标识')
      const id = path.split('/')[2], saved = config(id), n = state().nodes.find(x => x.id === id)
      if (!saved || !n) return json({ code: 'NOT_FOUND', message: '节点不存在' }, 404)
      if (saved.version !== body?.version) return json({ code: 'STALE_REVISION', message: '节点信息已变化，请刷新后重试' }, 409)
      if (n.enabled) return json({ code: 'DELETE_NOT_READY', message: '请先暂停并排空节点，再移除节点' }, 409)
      if (!body?.reason?.trim()) return json({ code: 'INVALID_REQUEST', message: '请填写移除原因' }, 422)
      const hasPending = (state().operations ?? []).some(op => !['completed', 'superseded'].includes(op.state) && op.targets.some(t => t.node_id === id && t.state !== 'verified'))
      if (hasPending && !body.force_offline) return json({ code: 'NODE_REVOKE_PENDING', message: '节点仍有未确认的凭据撤销任务；若 VPS 已永久销毁，请勾选强制移除离线节点' }, 409)
      state().nodes = state().nodes.filter(x => x.id !== id)
      for (const g of state().groups) g.node_ids = g.node_ids.filter(x => x !== id)
      configurations.delete(id); sections.delete(id)
      const result: Schema['NodeDeleteResult'] = { deleted: true, node_id: id }
      requests.set(key, { input, result }); return json(result)
    }
    if (/^\/nodes\/[^/]+\/jobs$/.test(path)) return json([...jobs.values()].filter(j => j.node_id === path.split('/')[2]).reverse().slice(0,20).map(j=>({...j,result:null})))
    if (/^\/nodes\/[^/]+\/config$/.test(path)) { const value = config(path.split('/')[2]);return value ? json(value) : failure('节点不存在') }
    if (/^\/nodes\/[^/]+\/metadata$/.test(path)) {
      const id = path.split('/')[2], saved = config(id);if (!saved || saved.version !== body.version) return failure('节点配置已变化')
      const draft = body.draft as Schema['NodeDraft'];const n = state().nodes.find(n => n.id === id)!
      const nodeGroups = state().groups.filter(g => g.node_ids.includes(id))
      if (nodeGroups.length > 1 && !nodeGroups.some(g => g.id === draft.group_id)) {
        return json({ code: 'GROUP_IN_USE', message: '该节点已归属多个分组，请通过「分组编排」调整组成员关系' }, 409)
      }
      if (nodeGroups.length <= 1 && draft.group_id && draft.group_id !== saved.draft.group_id) {
        const g = state().groups.find(x => x.id === draft.group_id)
        for (const x of state().groups) x.node_ids = x.node_ids.filter(nid => nid !== id)
        if (g) g.node_ids.push(id)
        else state().groups.push({ id: draft.group_id, name: draft.group_name, node_ids: [id] })
      }
      if (draft.connection?.address && state().nodes.some(other => other.id !== id && other.management_address === draft.connection.address)) {
        return json({ code: 'NODE_EXISTS', message: '该管理地址已绑定其他节点' }, 409)
      }
      const mode = draft.subscription_address_mode ?? 'dual_stack'
      if (mode === 'ipv4_only' && !draft.public_ipv4?.trim()) return json({ code: 'INVALID_REQUEST', message: '仅 IPv4 订阅模式需要填写节点 IPv4 地址或 v4 域名' }, 422)
      if (mode === 'ipv6_only' && !draft.public_ipv6?.trim()) return json({ code: 'INVALID_REQUEST', message: '仅 IPv6 订阅模式需要填写节点 IPv6 地址或 v6 域名' }, 422)
      if (mode === 'split_v4_v6' && !draft.public_ipv4?.trim() && !draft.public_ipv6?.trim()) return json({ code: 'INVALID_REQUEST', message: '双栈拆分模式至少需要填写 IPv4 或 IPv6 地址之一' }, 422)
      Object.assign(n, { name: draft.name, region: draft.region, location: draft.location, public_host: draft.public_host, public_ipv4: draft.public_ipv4 ?? '', public_ipv6: draft.public_ipv6 ?? '', subscription_address_mode: mode, ...(draft.connection?.address ? { management_address: draft.connection.address } : {}) });saved.draft = { ...draft, subscription_address_mode: mode };saved.version++
      if (body.billing) { saved.billing = body.billing as Schema['NodeBilling']; applyBillingView(n, saved.billing) }
      configurations.set(id,saved)
      const result = { saved: true, version: saved.version };if (key) requests.set(key,{input,result});return json(result)
    }
    if (path === '/node-jobs' && req.method === 'POST') {
      if (body?.desired_container || body?.desired_image) return json({ code: 'COMPOSE_CHANGE_REQUIRED', message: '镜像和容器名称由 VPS 上的 Compose 管理' }, 422)
      const submission = body as Schema['NodeJobInput'], d = submission.draft, id = `njob_${crypto.randomUUID().replaceAll('-','')}`, stamp = new Date().toISOString()
      const result: Record<string, unknown> = submission.kind === 'inspect' ? { container: d.container || 'sing-box', config_dir: d.config_dir, image: 'ghcr.io/domoxiaojun/sing-box:latest', engine_build_id: 'a'.repeat(64), can_adopt: true, preserved_users: 1, version: 'sing-box 1.14.4-sbctl.3', impact: '演示接管：内嵌监管器支持进程内零停机热重载。', endpoints: [{protocol:'anytls',port:5443},{protocol:'tuic',port:4443}] } : submission.kind === 'check' ? { ready: true, checks: [{name:'运行绑定',ok:true,message:'演示单容器内嵌监管器与配置一致'}] } : { node_id: d.id, container: d.container || 'sing-box', config_dir:d.config_dir, image:'sing-box:1.14.4-sbctl.3', ready:true }
      if (submission.kind === 'config' || submission.kind === 'config_change' || submission.kind === 'outbound_change') {
        const saved=config(d.id), n=state().nodes.find(n=>n.id===d.id)
        if(!saved || !n)return failure('节点不存在')
        const current=editable(d.id)
        current.outbounds ??= [{ tag: 'direct', type: 'direct', server: '', server_port: 0 }]
        if(submission.kind==='config_change') {
          const change=submission.config_change!
          if(current.hash!==change.base_hash || saved.version!==submission.expected_version)return failure('配置已变化，请重新读取后操作')
          if(JSON.stringify(change.content).includes('demo-preflight-failure'))return failure('候选配置预检失败')
          current.sections={...current.sections,[change.section]:change.content}
          current.hash=crypto.randomUUID().replaceAll('-','').repeat(2)
          const curState = state()
          curState.nodeConfigHistory ??= {}
          const prevHist = curState.nodeConfigHistory[d.id] ?? []
          const nextId = (prevHist[0]?.id ?? 0) + 1
          const nextSeq = (prevHist[0]?.event_seq ?? 0) + 1
          curState.nodeConfigHistory[d.id] = [{
            id: nextId,
            event_seq: nextSeq,
            semantic_hash: current.hash.slice(0, 64),
            source: 'controller',
            state: 'synced',
            summary: `主控下发 ${change.section} 配置变更（事件 #${nextSeq}）`,
            created_at: stamp,
            config: {
              ...current.sections,
              inbounds: n.inbounds.map(i => ({ tag: i.tag, type: i.protocol, listen: '::', listen_port: i.port })),
            },
          }, ...prevHist].slice(0, 20)
        } else if (submission.kind === 'outbound_change') {
          const change = submission.outbound_change!
          if (current.hash !== change.base_hash || saved.version !== submission.expected_version) return failure('配置已变化，请重新读取后操作')
          if (change.action === 'delete') {
            if (change.tag === 'direct' || change.tag === 'block') return failure('内置出站不可删除')
            current.outbounds = current.outbounds.filter(o => o.tag !== change.tag)
          } else {
            const ob = change.outbound ?? {}
            const summary = { tag: change.tag, type: String(ob.type ?? 'socks'), server: String(ob.server ?? ''), server_port: Number(ob.server_port ?? 0) }
            const idx = current.outbounds.findIndex(o => o.tag === change.tag)
            if (idx >= 0) current.outbounds[idx] = summary
            else current.outbounds.push(summary)
          }
          current.hash = crypto.randomUUID().replaceAll('-', '').repeat(2)
        } else {
          for (const key of Object.keys(result)) delete result[key]
          Object.assign(result,{node_id:d.id,hash:current.hash,checked_at:stamp,sections:current.sections,outbounds:current.outbounds,inbound_tags:n.inbounds.filter(i=>i.active).map(i=>i.tag)} satisfies Schema['NodeConfigView'])
        }
      }
      if (['protocols','protocol_change','config_change','outbound_change','restart'].includes(submission.kind)) {
        const saved=config(d.id), n=state().nodes.find(n=>n.id===d.id)
        if(!saved || !n)return failure('节点不存在')
        const catalog: Schema['ProtocolCatalog']=saved.protocol_catalog ?? {node_id:d.id,hash:'b'.repeat(64),checked_at:stamp,items:n.inbounds.filter(i=>i.active).map(i=>({inbound_id:i.inbound_id||`inb_${d.id.replaceAll('-','_')}_${i.protocol}`,tag:i.tag,protocol:i.protocol,listen:'::',port:i.port,enabled:true,managed:['anytls','tuic','vless','vmess','trojan','hysteria2','shadowsocks'].includes(i.protocol),user_count:1,tls:i.protocol!=='direct',method:i.protocol==='shadowsocks'?'2022-blake3-aes-128-gcm':'',target_host:i.protocol==='direct'?'example.test':'',target_port:i.protocol==='direct'?443:0,local_users:i.protocol==='direct'?[]:['legacy_alice','未命名 #1'],managed_users:[]}))}
        if(submission.kind==='protocol_change') {
          const change=submission.protocol_change!, existing=catalog.items.find(i=>i.tag===change.tag)
          if(catalog.hash!==change.base_hash || saved.version!==submission.expected_version)return failure('协议配置已变化，请重新读取')
          if(existing?.referenced && ['disable','delete'].includes(change.action))return failure('入口仍被路由规则引用')
          if(change.action==='create') {
            if(existing)return failure('入口标签已经使用')
            const source=catalog.items.find(i=>i.tag===change.source_tag);if(!source)return failure('配置模板不存在')
            const inbound_id='inb_'+crypto.randomUUID().replaceAll('-','')
            catalog.items.push({...source,inbound_id,tag:change.tag,listen:change.listen!,port:change.port!,managed:!!change.subscription_host,target_host:change.target_host??'',target_port:change.target_port??0})
            n.inbounds.push({inbound_id,tag:change.tag,protocol:source.protocol,port:change.port!,active:true,upload_bytes:'0',download_bytes:'0',started_at:stamp})
          } else if (change.action === 'create_raw') {
            if (existing) return failure('入口标签已经使用')
            const raw = change.raw_inbound ?? {}
            const proto = String(raw.type ?? 'vless')
            const port = Number(raw.listen_port ?? 443)
            const listen = String(raw.listen ?? '::')
            const inbound_id = 'inb_' + crypto.randomUUID().replaceAll('-', '')
            catalog.items.push({ inbound_id, tag: change.tag, protocol: proto, listen, port, enabled: true, managed: !!change.subscription_host, user_count: 0, tls: !!raw.tls, method: String(raw.method ?? ''), target_host: '', target_port: 0, local_users: [], managed_users: [] })
            n.inbounds.push({ inbound_id, tag: change.tag, protocol: proto, port, active: true, upload_bytes: '0', download_bytes: '0', started_at: stamp })
          } else if(!existing)return failure('入口不存在')
          else if(change.action==='edit'){existing.listen=change.listen!;existing.port=change.port!;existing.target_host=change.target_host??'';existing.target_port=change.target_port??0;const counter=n.inbounds.find(i=>existing.inbound_id ? i.inbound_id===existing.inbound_id : i.active && i.tag===change.tag);if(counter){counter.port=change.port!;counter.tag=change.new_tag??change.tag}existing.tag=change.new_tag??change.tag;existing.managed=existing.managed||!!change.subscription_host}
          else {existing.enabled=change.action==='enable';const counter=n.inbounds.find(i=>existing.inbound_id ? i.inbound_id===existing.inbound_id : i.tag===change.tag && !i.inbound_id);if(counter)counter.active=existing.enabled;if(change.action==='delete')catalog.items=catalog.items.filter(i=>i.tag!==change.tag)}
          catalog.hash=crypto.randomUUID().replaceAll('-','').repeat(2)
        }
        if(submission.kind!=='protocols')saved.version++
        catalog.checked_at=stamp;saved.protocol_catalog=catalog;configurations.set(d.id,saved)
        Object.assign(result,submission.kind==='protocols'?catalog:{node_id:d.id,ready:true,catalog,template_hash:'b'.repeat(64),endpoints:[]})
        n.total_inbounds=n.inbounds.filter(i=>i.active).length
      }
      if (submission.kind === 'verify_inbounds') {
        const saved=config(d.id)
        if(!saved)return failure('节点不存在')
        for(const item of saved.protocol_catalog?.items??[])if(item.managed&&item.enabled)item.probe_state='passed'
        configurations.set(d.id,saved)
      }
      if (submission.kind === 'configure') {
        const bill = submission.billing ?? config(d.id)?.billing ?? defaultBilling()
        configurations.set(d.id,{protocol_catalog:null,version:submission.expected_version+1,billing:bill,draft:d,binding:result,checked_at:stamp,last_check:result})
        const existing = state().nodes.find(n => n.id === d.id)
        if (existing) { Object.assign(existing,{enabled:true,name:d.name,region:d.region,location:d.location,management_address:d.connection.address,public_host:d.public_host,public_ipv4:d.public_ipv4??'',public_ipv6:d.public_ipv6??'',subscription_address_mode:d.subscription_address_mode??'dual_stack'}); applyBillingView(existing, bill) }
        else { const created = {...state().nodes[0],enabled:true,id:d.id,name:d.name,region:d.region,location:d.location,management_address:d.connection.address,public_host:d.public_host,public_ipv4:d.public_ipv4??'',public_ipv6:d.public_ipv6??'',subscription_address_mode:d.subscription_address_mode??'dual_stack',users_count:0,status:'online' as const}; applyBillingView(created, bill); state().nodes.unshift(created) }
      }
      if (submission.kind === 'check') { const saved = config(d.id);if (saved) configurations.set(d.id,{...saved,checked_at:stamp,last_check:result}) }
      if (submission.kind === 'configure') d.container = String(result.container)
      jobs.set(id,{id,kind:submission.kind,node_id:d.id,state:'completed',result,error_code:null,message:'演示操作已完成',created_at:stamp,updated_at:stamp})
      const response={job_id:id};if(key)requests.set(key,{input,result:response});return json(response,202)
    }
    if (/^\/node-jobs\/[^/]+\/retry$/.test(path) && req.method === 'POST') {
      if (!key) return json({ code: 'KEY_REQUIRED', message: '请求标识无效' }, 400)
      const id = path.split('/')[2], job = jobs.get(id)
      if (!job) return json({ code: 'NOT_FOUND', message: '节点任务不存在' }, 404)
      if (job.state !== 'failed') return json({ code: 'JOB_NOT_FAILED', message: '仅可重试失败状态的节点任务' }, 409)
      job.state = 'completed'; job.error_code = null; job.message = '演示操作已完成'; job.updated_at = new Date().toISOString()
      jobs.set(id, job)
      const result = { job_id: id }
      requests.set(key, { input, result })
      return json(result, 202)
    }
    if (/^\/node-jobs\/[^/]+$/.test(path)) { const job=jobs.get(path.split('/')[2]);return job?json(job):failure('节点任务不存在') }
    return failure('演示操作不可用')
  }
}
