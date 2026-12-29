import type { Schema, Filters } from '../api/types'
import { recordDemoPublication } from './subscription-publications'
import { fixtures } from './fixtures'
import { createNodeManagementDemo } from './node-management'

export type DemoNotificationState = {
  enabled: boolean
  source: 'none' | 'config' | 'panel'
  format: 'json' | 'telegram' | 'slack' | 'bark'
  url: string
  chat_id: string
  secret: string
  subscription_naming: 'node_id' | 'node_name'
  subscription_rule_preset: 'balanced' | 'global' | 'minimal'
  updated_at: string | null
}
type DemoSecurityState = { password: string; totpEnabled: boolean; totpPendingSecret?: string; recoveryCodes: string[]; updatedAt: string | null; otherSessions: number }
type State = { publications?: Record<string, Schema['PublicationVersion'][]>; managementRequests?: Record<string, { signature: string; result: unknown; status?: number }>; userAudits?: Record<string, Schema['UserAudit']>; nodeRoutes?: Record<string, Schema['NodeRouteItem'][]>; nodeConfigHistory?: Record<string, Schema['NodeConfigHistoryItem'][]>; nodeProbeHistory?: Record<string, Schema['NodeProbeHistoryItem'][]>; security?: DemoSecurityState; notifications?: DemoNotificationState; backups?: Schema['SystemBackupItem'][]; nodeLedgers?: Record<string, Schema['NodeLedgerStatus']>; batchUserIds?: Record<string, string[]> } & ReturnType<typeof fixtures> & { requests: Record<string, { signature: string; operation_id: string }>; signedIn: boolean; operationRevisions?: Record<string, number>; authorizedNodes?: Record<string, string[]>; linkRevisions?: Record<string, number> }
const storageKey = 'sbctl-f0-synthetic-state-v1'
export const demoVersion = '0.19.2'

export function createDemoState(storage?: Pick<Storage, 'getItem' | 'setItem'>, now = () => Date.now()) {
  let state: State = { ...fixtures(now()), requests: {}, signedIn: true }
  try { const saved = storage?.getItem(storageKey); if (saved) { const parsed = JSON.parse(saved) as State; if (parsed.marker === state.marker) state = parsed } } catch { /* Synthetic demo can reset if browser storage is unavailable. */ }
  const recomputeUserQuota = (user: Schema['User']) => {
    const up = BigInt(user.quota_upload_bytes || '0')
    const down = BigInt(user.quota_download_bytes || '0')
    const used = up + down
    const limit = BigInt(user.quota_limit_bytes || '0')
    user.quota_upload_bytes = up.toString()
    user.quota_download_bytes = down.toString()
    user.quota_used_bytes = used.toString()
    if (limit <= 0n) {
      user.quota_used_percent = 0
      user.quota_state = 'unconfigured'
      return
    }
    user.quota_used_percent = Math.round(Number(used * 10000n / limit)) / 100
    user.quota_state = used >= limit ? 'exceeded' : used * 100n >= limit * 80n ? 'warning' : 'normal'
  }
  const normalizeDemoEndpoints = (raw: unknown): Schema['EndpointGrant'][] => {
    if (!Array.isArray(raw)) return []
    const wildcards = new Set<string>()
    const cleaned: Schema['EndpointGrant'][] = []
    for (const item of raw as Partial<Schema['EndpointGrant']>[]) {
      const nid = String(item?.node_id ?? '').trim()
      const iid = String(item?.inbound_id ?? '*').trim() || '*'
      if (!nid) continue
      if (iid === '*') wildcards.add(nid)
      cleaned.push({ node_id: nid, inbound_id: iid })
    }
    const seen = new Set<string>()
    return cleaned
      .filter(it => !(wildcards.has(it.node_id) && it.inbound_id !== '*'))
      .filter(it => { const k = `${it.node_id}/${it.inbound_id}`; if (seen.has(k)) return false; seen.add(k); return true })
      .sort((a, b) => a.node_id.localeCompare(b.node_id) || a.inbound_id.localeCompare(b.inbound_id))
  }
  const resolveDemoEndpoints = (groupIDs: string[], direct: Schema['EndpointGrant'][]): Schema['UserActiveEndpoint'][] => {
    const picked = new Map<string, Schema['UserActiveEndpoint']>()
    const addNodeEps = (n: Schema['Node'], filterInbound?: string) => {
      if (n.enabled === false) return
      const eps = (n.managed_endpoints ?? []).filter(ep => !ep.retiring)
      for (const ep of eps) {
        if (filterInbound && filterInbound !== '*' && ep.inbound_id !== filterInbound) continue
        picked.set(`${n.id}/${ep.inbound_id}`, {
          node_id: n.id,
          node_name: n.name,
          inbound_id: ep.inbound_id,
          tag: ep.tag,
          protocol: ep.protocol,
          port: ep.port,
          verified: n.status !== 'offline',
        })
      }
    }
    for (const gid of groupIDs) {
      const g = state.groups.find(x => x.id === gid)
      if (!g) continue
      for (const nid of g.node_ids) {
        const n = state.nodes.find(x => x.id === nid)
        if (n) addNodeEps(n)
      }
    }
    for (const d of direct) {
      const n = state.nodes.find(x => x.id === d.node_id)
      if (n) addNodeEps(n, d.inbound_id)
    }
    return [...picked.values()].sort((a, b) => a.node_id.localeCompare(b.node_id) || a.inbound_id.localeCompare(b.inbound_id))
  }
  const refreshDemoNodeCounts = () => {
    for (const n of state.nodes) {
      const nodeUsers = new Set<string>()
      const byInbound = new Map<string, Set<string>>()
      for (const u of state.users) {
        if (u.status === 'disabled') continue
        for (const ep of u.active_endpoints ?? []) {
          if (ep.node_id !== n.id) continue
          nodeUsers.add(u.id)
          const set = byInbound.get(ep.inbound_id) ?? new Set<string>()
          set.add(u.id)
          byInbound.set(ep.inbound_id, set)
        }
      }
      n.users_count = nodeUsers.size
      for (const ep of n.managed_endpoints ?? []) {
        ep.users_count = byInbound.get(ep.inbound_id)?.size ?? 0
      }
    }
  }
  for (const n of state.nodes) {n.enabled??=true;n.managed_endpoints??=n.inbounds.filter(i=>i.active && ['anytls','tuic','vless','vmess','trojan','hysteria2','shadowsocks'].includes(i.protocol)).map(i=>({inbound_id:i.inbound_id||`inb_${n.id.replaceAll('-','_')}_${i.protocol}`,tag:i.tag,protocol:i.protocol,port:i.port,server:n.public_host,sni:n.public_host,retiring:false,users_count:0}));n.config_event_seq??=0;n.config_semantic_hash??='';n.config_sync_state??='unknown';n.config_sync_at??=null;n.config_sync_error??=null;n.config_external_drift??=false;n.agent_state??='unregistered';n.agent_version??='';n.agent_last_seen??=null;n.live_fresh??=(n.agent_state==='online' && n.status==='online');n.live_sampled_at??=null;n.live_received_at??=null;n.outbounds??=[];n.outbound_upload_bytes??='0';n.outbound_download_bytes??='0';n.upload_bps??=0;n.download_bps??=0;n.active_connections??=0;n.billing??={quota_bytes:'0',used_bytes:'0',upload_bytes:'0',download_bytes:'0',interface_used_bytes:'0',used_percent:0,reset_day:1,accounting_mode:'both',warn_percent:80,source:'inbounds',cycle_timezone:'Asia/Singapore',auto_drain_percent:0,auto_drained:false,cycle_from:'2026-11-01',cycle_to:'2026-11-30',state:'unconfigured',completeness:'unavailable'};n.billing.interface_used_bytes??='0';n.billing.source??='inbounds';n.billing.cycle_timezone??='Asia/Singapore';n.billing.auto_drain_percent??=0;n.billing.auto_drained??=false}
  for (const u of state.users) {u.metadata_version??=0;u.archived??=false;u.archived_at??=null;u.expires_at??=null;u.quota_limit_bytes??='0';u.quota_reset_day??=0;u.quota_upload_bytes??='0';u.quota_download_bytes??='0';recomputeUserQuota(u);u.subscription_generation??=1;u.direct_grants??=[];u.active_endpoints??=(u.status==='disabled'?[]:resolveDemoEndpoints(u.group_ids,u.direct_grants))}
  refreshDemoNodeCounts()
  state.notifications ??= { enabled: false, source: 'none', format: 'telegram', url: '', chat_id: '', secret: '', subscription_naming: 'node_id', subscription_rule_preset: 'balanced', updated_at: null }
  state.notifications.subscription_rule_preset ??= 'balanced'
  const maskDemoUrl = (raw: string) => {
    const trimmed = raw.trim()
    if (!trimmed) return ''
    try {
      const parsed = new URL(trimmed)
      if (!parsed.pathname || parsed.pathname === '/') return `${parsed.protocol}//${parsed.host}${parsed.pathname}`
      if (parsed.pathname.startsWith('/bot')) {
        const rest = parsed.pathname.slice(4)
        const slash = rest.indexOf('/')
        return `${parsed.protocol}//${parsed.host}/bot••••••${slash >= 0 ? rest.slice(slash) : ''}`
      }
      return `${parsed.protocol}//${parsed.host}/••••••`
    } catch { return '••••••' }
  }
  const notificationView = (): Schema['NotificationSettings'] => {
    const n = state.notifications!
    return {
      enabled: n.enabled && !!n.url,
      source: n.source,
      format: n.format,
      url_masked: maskDemoUrl(n.url),
      has_url: !!n.url,
      chat_id: n.chat_id,
      has_secret: !!n.secret,
      subscription_naming: n.subscription_naming,
      subscription_rule_preset: n.subscription_rule_preset,
      updated_at: n.updated_at,
    }
  }
  const recordPublication = (user: Schema['User']) => recordDemoPublication(state, user, new Date(now()).toISOString())
  for (const user of state.users) if (!state.publications?.[user.id]) recordPublication(user)
  state.security ??= { password: 'demo-password-1234', totpEnabled: false, recoveryCodes: [], updatedAt: null, otherSessions: 1 }
  state.backups ??= [{ name: 'sbctl-20261206T030000Z-0001', path: '/data/backups/sbctl-20261206T030000Z-0001', created_at: new Date(now() - 86400_000).toISOString(), version: demoVersion, incomplete: false, audit_sequence: 42, size_bytes: 2_480_128 }]
  state.nodeLedgers ??= {
    'jp-05': {
      node_id: 'jp-05',
      current_ledger_id: 'ledger_jp05_v1',
      observation_error: 'LEDGER_CHANGED',
      pending_replacement: { previous_ledger_id: 'ledger_jp05_v1', new_ledger_id: 'ledger_jp05_v2', detected_at: new Date(now() - 900_000).toISOString(), sampled_at: new Date(now() - 120_000).toISOString() },
      history: [{ ledger_id: 'ledger_jp05_v0', replaced_by: 'ledger_jp05_v1', registered_at: new Date(now() - 14 * 86400_000).toISOString(), source_checksum: 'sha256:demo0' }],
      tls_check: {
        node_id: 'jp-05',
        checked_at: new Date(now() - 1800_000).toISOString(),
        status: 'expiring',
        entries: [
          { inbound_id: 'inb_jp05_anytls', tag: 'anytls-in', protocol: 'anytls', server: 'jp-05.example.invalid', port: 5443, sni: 'jp-05.example.invalid', status: 'expiring', trusted: true, days_remaining: 9, not_after: new Date(now() + 9 * 86400_000).toISOString(), issuer: "Let's Encrypt R11" },
          { inbound_id: 'inb_jp05_tuic', tag: 'tuic-in', protocol: 'tuic', server: 'jp-05.example.invalid', port: 4443, sni: 'jp-05.example.invalid', status: 'udp_skipped', error: 'QUIC/UDP 入口跳过 TCP TLS 握手探测' },
        ],
      },
    },
  }
  const getOrInitLedger = (nodeId: string): Schema['NodeLedgerStatus'] => {
    state.nodeLedgers ??= {}
    if (!state.nodeLedgers[nodeId]) {
      state.nodeLedgers[nodeId] = { node_id: nodeId, current_ledger_id: `ledger_${nodeId.replaceAll('-', '')}_v1`, observation_error: null, pending_replacement: null, history: [], tls_check: null }
    }
    return state.nodeLedgers[nodeId]
  }
  const nodeManagement = createNodeManagementDemo(() => state, storage)
  const save = () => { try { storage?.setItem(storageKey, JSON.stringify(state)) } catch { /* In-memory demo still works. */ } }
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' } })
  const fail = (code: string, message: string, status = 400) => json({ code, message }, status)
  function advance() {
    for (const op of state.operations.filter(op => op.state === 'queued' || op.state === 'running')) {
      const user = state.users.find(u => u.id === op.user_id)
      const revision = state.operationRevisions?.[op.id]
      if (user && revision !== undefined && revision !== user.revision) {
        op.state = 'superseded'
        op.targets.forEach(target => { if (target.state !== 'verified') { target.state = 'superseded'; target.message = '已由后续用户变更替代' } })
        continue
      }
      const age = now() - Date.parse(op.created_at)
      if (age < 1000) continue
      op.state = 'running'
      op.targets.forEach(t => { const online = state.nodes.find(n => n.id === t.node_id)?.status !== 'offline'; t.state = !online ? 'unreachable' : age > 4000 ? 'verified' : 'applied'; t.message = !online ? '等待管理链路恢复' : age > 4000 ? '演示验证完成' : '演示配置已应用，等待验证' })
      if (age > 4000) {
        op.state = op.targets.some(t => t.state === 'unreachable') ? 'partial' : 'completed'
        op.subscription_state = op.kind === 'disable_user' ? 'revoked' : 'published'
        if (user) { user.subscription_state = op.subscription_state; if (['create_user', 'enable_user', 'update_grants', 'rotate_credentials'].includes(op.kind)) user.status = 'active'; recordPublication(user) }
        if (op.kind === 'batch_create_users') {
          for (const uid of state.batchUserIds?.[op.id] ?? []) {
            const bu = state.users.find(x => x.id === uid)
            if (bu) { bu.subscription_state = 'published'; bu.status = 'active'; recordPublication(bu) }
          }
        }
      }
    }
    save()
  }

  return { state, now, recomputeUserQuota, normalizeDemoEndpoints, resolveDemoEndpoints, refreshDemoNodeCounts, notificationView, recordPublication, getOrInitLedger, nodeManagement, save, json, fail, advance }
}

export type DemoRequest = ReturnType<typeof createDemoState> & {
  req: Request
  url: URL
  p: string
  method: string
  body: Awaited<ReturnType<Request['json']>>
  key: string | null
  signature: string
  f: Filters
}
