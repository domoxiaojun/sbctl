import type { Schema, Filters } from '../api/types'
import { demoPublications, recordDemoPublication } from './subscription-publications'
import { fixtures } from './fixtures'
import { demoGeoLookup, demoHostInterface, demoManagedUserTraffic, demoTraffic, demoTrafficConnections, demoTrafficLive, demoTrafficMinutes } from './traffic'
import { createNodeManagementDemo } from './node-management'
import {
  buildDemoRoutingOverview,
  demoDeleteRoutingTemplate,
  demoPreviewRoutingSync,
  demoRollbackRoutingTemplate,
  demoRoutingTemplateHistory,
  demoSaveRoutingTemplate,
  demoSyncRoutingTemplates,
  demoUpdateNodeRoutingBinding,
} from './routing-templates'
import { buildDemoUserConnectionsAudit, buildDemoUserTrafficDetail } from './user-traffic'

type DemoNotificationState = {
  enabled: boolean
  source: 'none' | 'config' | 'panel'
  format: 'json' | 'telegram' | 'slack' | 'bark'
  url: string
  chat_id: string
  secret: string
  notify_events: Schema['NotificationEventPreferences']
  digest_hour: number
  digest_timezone: string
  telegram_bot_enabled?: boolean
  last_digest_at: string | null
  subscription_naming: 'node_id' | 'node_name'
  subscription_rule_preset: 'balanced' | 'global' | 'minimal'
  subscription_node_order: 'default' | 'region' | 'latency'
  subscription_custom_rules: string
  updated_at: string | null
}
type DemoRemoteBackupState = {
  enabled: boolean
  provider: 'none' | 'telegram' | 'webdav' | 's3'
  auto_push: boolean
  use_notification_telegram: boolean
  telegram_token: string
  telegram_chat_id: string
  webdav_url: string
  webdav_username: string
  webdav_password: string
  s3_endpoint: string
  s3_region: string
  s3_bucket: string
  s3_prefix: string
  s3_access_key: string
  s3_secret_key: string
  keep_remote: number
  last_sync_at: string | null
  last_sync_snapshot: string
  last_sync_status: '' | 'ok' | 'failed'
  last_sync_error: string
  updated_at: string | null
}
type DemoFailoverState = {
  enabled: boolean
  probe_fail_threshold: number
  agent_offline_minutes: number
  isolated: Record<string, Schema['NodeFailoverState']>
  updated_at: string | null
}
type DemoSecurityState = { password: string; totpEnabled: boolean; totpPendingSecret?: string; recoveryCodes: string[]; updatedAt: string | null; otherSessions: number }
type State = { publications?: Record<string, Schema['PublicationVersion'][]>; managementRequests?: Record<string, { signature: string; result: unknown; status?: number }>; userAudits?: Record<string, Schema['UserAudit']>; nodeRoutes?: Record<string, Schema['NodeRouteItem'][]>; nodeConfigHistory?: Record<string, Schema['NodeConfigHistoryItem'][]>; nodeProbeHistory?: Record<string, Schema['NodeProbeHistoryItem'][]>; security?: DemoSecurityState; notifications?: DemoNotificationState; remoteBackup?: DemoRemoteBackupState; failover?: DemoFailoverState; backups?: Schema['SystemBackupItem'][]; backupPolicy?: Schema['BackupPolicy']; verifiedRecovery?: { backup_at: string; verified_at: string; snapshot: string } | null; nodeLedgers?: Record<string, Schema['NodeLedgerStatus']>; batchUserIds?: Record<string, string[]>; connectionRetentionDays?: number; demoTrafficDbBytes?: number; demoTrafficConnCount?: number; upgradePolicy?: Schema['UpgradePolicy']; agentAccess?: { auto_allow_registered_nodes: boolean; extra_cidrs: string[]; updated_at: string | null }; userPlans?: Schema['UserPlan'][]; globalAudit?: Schema['AuditEntry'][] } & ReturnType<typeof fixtures> & { requests: Record<string, { signature: string; operation_id: string }>; signedIn: boolean; operationRevisions?: Record<string, number>; authorizedNodes?: Record<string, string[]>; linkRevisions?: Record<string, number> }
const storageKey = 'sbctl-f0-synthetic-state-v1'
function rowTotalBytes(r: { quota_used_bytes?: string; inbound_upload_bytes?: string; inbound_download_bytes?: string; upload_bytes?: string; download_bytes?: string }) {
  if (r.quota_used_bytes !== undefined) return BigInt(r.quota_used_bytes || 0)
  if (r.inbound_upload_bytes !== undefined || r.inbound_download_bytes !== undefined) {
    return BigInt(r.inbound_upload_bytes ?? 0) + BigInt(r.inbound_download_bytes ?? 0)
  }
  return BigInt(r.upload_bytes ?? 0) + BigInt(r.download_bytes ?? 0)
}
export function paginate<T extends { id?: string; user_id?: string | null; title?: string; name?: string; display_name?: string; subject?: string; status?: string; state?: string; region?: string; quota_used_bytes?: string; inbound_upload_bytes?: string; inbound_download_bytes?: string; upload_bytes?: string; download_bytes?: string; created_at?: string }>(items: T[], f: Filters) {
  const filtered = items.filter(row => (!f.q || `${row.name ?? row.display_name ?? row.subject ?? row.title ?? ''} ${row.id ?? ''}`.toLowerCase().includes(f.q.toLowerCase())) && (!f.status || (row.status ?? row.state) === f.status) && (!f.region || row.region === f.region))
  filtered.sort((a, b) => {
    if (f.sort === 'bytes') {
      const x = rowTotalBytes(a), y = rowTotalBytes(b)
      if (x !== y) return x > y ? -1 : 1
    }
    if (f.sort === 'created' && a.created_at !== b.created_at) return (b.created_at ?? '').localeCompare(a.created_at ?? '')
    return (a.name ?? a.display_name ?? a.id ?? '').localeCompare(b.name ?? b.display_name ?? b.id ?? '', 'zh-CN') || (a.id ?? a.user_id ?? '').localeCompare(b.id ?? b.user_id ?? '')
  })
  const pageSize = Math.min(50, Math.max(1, f.page_size ?? 8)), page = Math.max(1, f.page ?? 1)
  return { items: filtered.slice((page - 1) * pageSize, page * pageSize), total: filtered.length, page, page_size: pageSize }
}
export function createDemoService(storage?: Pick<Storage, 'getItem' | 'setItem'>, now = () => Date.now()) {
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
      const eps = n.managed_endpoints?.length
        ? n.managed_endpoints.filter(ep => !ep.retiring)
        : n.inbounds.filter(i => i.active && ['anytls', 'tuic', 'vless', 'vmess', 'trojan', 'hysteria2', 'shadowsocks'].includes(i.protocol)).map(i => ({
          inbound_id: i.inbound_id || `inb_${n.id.replaceAll('-', '_')}_${i.protocol}`,
          tag: i.tag,
          protocol: i.protocol,
          port: i.port,
          server: n.public_host,
          sni: n.public_host,
          retiring: false,
          users_count: 0,
        }))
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
  state.notifications ??= { enabled: false, source: 'none', format: 'telegram', url: '', chat_id: '', secret: '', notify_events: { alerts: true, failover: true, backups: true, upgrades: true, digest: false }, digest_hour: 9, digest_timezone: 'Asia/Shanghai', last_digest_at: null, subscription_naming: 'node_id', subscription_rule_preset: 'balanced', subscription_node_order: 'default', subscription_custom_rules: '', updated_at: null }
  state.notifications.notify_events ??= { alerts: true, failover: true, backups: true, upgrades: true, digest: false }
  state.notifications.digest_hour ??= 9
  state.notifications.digest_timezone ??= 'Asia/Shanghai'
  state.notifications.last_digest_at ??= null
  state.notifications.subscription_rule_preset ??= 'balanced'
  state.notifications.subscription_node_order ??= 'default'
  state.notifications.subscription_custom_rules ??= ''
  state.remoteBackup ??= {
    enabled: false,
    provider: 'none',
    auto_push: true,
    use_notification_telegram: true,
    telegram_token: '',
    telegram_chat_id: '',
    webdav_url: '',
    webdav_username: '',
    webdav_password: '',
    s3_endpoint: '',
    s3_region: 'auto',
    s3_bucket: '',
    s3_prefix: 'sbctl-backups/',
    s3_access_key: '',
    s3_secret_key: '',
    keep_remote: 14,
    last_sync_at: null,
    last_sync_snapshot: '',
    last_sync_status: '',
    last_sync_error: '',
    updated_at: null,
  }
  state.failover ??= {
    enabled: false,
    probe_fail_threshold: 2,
    agent_offline_minutes: 10,
    isolated: {},
    updated_at: null,
  }
  const syncDemoFailoverFlags = () => {
    const iso = state.failover?.isolated ?? {}
    for (const n of state.nodes) {
      const rec = iso[n.id]
      n.failover_isolated = Boolean(rec)
      n.failover_reason = rec?.reason ?? ''
      n.failover_since = rec?.isolated_at ?? null
    }
  }
  const demoRegionGeo = (region: string): Schema['IPGeolocation'] => {
    switch (region) {
      case 'hk': return { source: 'maxmind', country_code: 'HK', country: '中国香港', accuracy_radius_km: 10, database_date: '2026-12-01' }
      case 'jp': return { source: 'maxmind', country_code: 'JP', country: '日本', subdivision: '东京都', city: '东京', accuracy_radius_km: 20, database_date: '2026-12-01' }
      case 'sg': return { source: 'maxmind', country_code: 'SG', country: '新加坡', accuracy_radius_km: 10, database_date: '2026-12-01' }
      default: return { source: 'maxmind', country_code: 'US', country: '美国', subdivision: '加利福尼亚州', city: '洛杉矶', accuracy_radius_km: 25, database_date: '2026-12-01' }
    }
  }
  for (const n of state.nodes) {
    if (n.public_ipv4 && !n.public_ipv4_geo) n.public_ipv4_geo = demoGeoLookup(n.public_ipv4) ?? demoRegionGeo(n.region)
    if (n.public_ipv6 && !n.public_ipv6_geo) n.public_ipv6_geo = demoGeoLookup(n.public_ipv6) ?? demoRegionGeo(n.region)
  }
  let demoIpGeoReloadedAt = new Date(now() - 3600_000).toISOString()
  let demoIpGeoUpdater: Schema['IPGeoUpdaterConfig'] = {
    preset: 'high_precision_bundle',
    maxmind_edition: 'geolite2',
    maxmind_account_id: '',
    has_maxmind_license_key: false,
    world_url: '',
    asn_url: '',
    china_ipv4_url: '',
    china_ipv6_url: '',
    has_auth_header: false,
    auto_update: true,
    update_interval_days: 7,
    last_update_at: new Date(now() - 3600_000).toISOString(),
    last_update_status: 'ok',
    last_update_error: '',
    updated_at: new Date(now() - 3600_000).toISOString(),
  }
  syncDemoFailoverFlags()
  let demoAuditPolicy: Schema['TrafficAuditPolicy'] = {
    block_bittorrent: true,
    block_smtp: true,
    block_private_ip: false,
    block_sensitive_ports: false,
    blocked_domains: [],
    blocked_domain_suffixes: ['ads.example.test'],
    blocked_ip_cidrs: [],
    blocked_ports: [],
    alert_blocked_threshold: 50,
    updated_at: new Date(now() - 1800_000).toISOString(),
  }
  const demoCustomTemplates: Schema['ProtocolTemplate'][] = []
  const demoBuiltInTemplates: Schema['ProtocolTemplate'][] = [
    {
      id: 'builtin-vless-reality', name: 'VLESS + Vision + Reality（免证书主力）', category: 'inbound', protocol: 'vless',
      description: '无需域名证书，强伪装抗主动探测，适合作为主节点 TCP 入口。', built_in: true,
      config: { type: 'vless', tag: 'vless-reality-in', listen: '::', listen_port: 443, users: [{ name: 'default', uuid: '<UUID>', flow: 'xtls-rprx-vision' }], tls: { enabled: true, server_name: 'www.microsoft.com', reality: { enabled: true, handshake: { server: 'www.microsoft.com', server_port: 443 }, private_key: '<REALITY_PRIVATE_KEY>', short_id: ['<REALITY_SHORT_ID>'] } } },
    },
    {
      id: 'builtin-hysteria2-acme', name: 'Hysteria2（QUIC 高吞吐 · 原生 ACME）', category: 'inbound', protocol: 'hysteria2',
      description: 'UDP/QUIC 拥塞控制，弱网高丢包链路加速首选。', built_in: true,
      config: { type: 'hysteria2', tag: 'hy2-in', listen: '::', listen_port: 8443, up_mbps: 100, down_mbps: 100, users: [{ name: 'default', password: '<PASSWORD>' }], tls: { enabled: true, server_name: 'example.com', acme: { domain: ['example.com'], data_directory: '/etc/sing-box/acme' } } },
    },
    {
      id: 'builtin-outbound-socks5', name: 'SOCKS5 住宅代理落地出站', category: 'outbound', protocol: 'socks',
      description: '将 AI / 流媒体等敏感流量转发至独立住宅 SOCKS5 落地出口。', built_in: true,
      config: { type: 'socks', tag: 'residential-socks-out', server: '127.0.0.1', server_port: 1080, version: '5', username: '<USERNAME>', password: '<PASSWORD>' },
    },
    {
      id: 'builtin-outbound-wireguard', name: 'WireGuard / WARP 落地出站', category: 'outbound', protocol: 'wireguard',
      description: '通过 WireGuard 或 Cloudflare WARP 隧道清洗出口 IP。', built_in: true,
      config: { type: 'wireguard', tag: 'warp-out', server: 'engage.cloudflareclient.com', server_port: 2408, local_address: ['172.16.0.2/32'], private_key: '<WG_PRIVATE_KEY>', peer_public_key: '<WG_PEER_PUBLIC_KEY>', mtu: 1280 },
    },
  ]
  const demoAuditPolicyView = (): Schema['TrafficAuditPolicyView'] => {
    const count = (demoAuditPolicy.block_bittorrent ? 1 : 0) + (demoAuditPolicy.block_private_ip ? 1 : 0) +
      ((demoAuditPolicy.block_smtp || demoAuditPolicy.block_sensitive_ports || demoAuditPolicy.blocked_ports.length > 0) ? 1 : 0) +
      (demoAuditPolicy.blocked_domains.length > 0 ? 1 : 0) + (demoAuditPolicy.blocked_domain_suffixes.length > 0 ? 1 : 0) +
      (demoAuditPolicy.blocked_ip_cidrs.length > 0 ? 1 : 0)
    return {
      policy: demoAuditPolicy,
      managed_rules_count: count,
      policy_hash: 'demo-audit-' + count,
      nodes: state.nodes.filter(n => n.enabled !== false).map(n => ({
        node_id: n.id, node_name: n.name, online: n.status === 'online', has_snapshot: true,
        sync_state: 'synced' as const, applied_at: demoAuditPolicy.updated_at ?? null,
      })),
    }
  }
  const demoIpGeoStatus = (): Schema['IPGeoSettingsStatus'] => ({
    enabled: true,
    world: { status: 'ready', configured: true, database_date: '2026-12-25', database_type: 'GeoLite2-City', precision: 'high', managed: true, file_size_bytes: 50331648 },
    asn: { status: 'ready', configured: true, database_date: '2026-12-25', database_type: 'GeoLite2-ASN', precision: 'asn', managed: true, file_size_bytes: 9122611 },
    china_ipv4: { status: 'ready', configured: true, database_date: '2026-12-23', database_type: 'IPDB-DualStack', precision: 'high', managed: true, file_size_bytes: 44040192 },
    china_ipv6: { status: 'ready', configured: true, database_date: '2026-12-23', database_type: 'IPDB-DualStack', precision: 'high', managed: true, file_size_bytes: 44040192 },
    reloaded_at: demoIpGeoReloadedAt,
    updater: demoIpGeoUpdater,
  })
  const remoteBackupView = (): Schema['RemoteBackupSettings'] => {
    const r = state.remoteBackup!
    return {
      enabled: r.enabled,
      provider: r.provider,
      auto_push: r.auto_push,
      use_notification_telegram: r.use_notification_telegram,
      has_telegram_token: !!r.telegram_token,
      telegram_chat_id: r.telegram_chat_id,
      webdav_url: r.webdav_url,
      webdav_username: r.webdav_username,
      has_webdav_password: !!r.webdav_password,
      s3_endpoint: r.s3_endpoint,
      s3_region: r.s3_region,
      s3_bucket: r.s3_bucket,
      s3_prefix: r.s3_prefix,
      s3_access_key: r.s3_access_key,
      has_s3_secret_key: !!r.s3_secret_key,
      keep_remote: r.keep_remote,
      last_sync_at: r.last_sync_at,
      last_sync_snapshot: r.last_sync_snapshot,
      last_sync_status: r.last_sync_status,
      last_sync_error: r.last_sync_error,
      updated_at: r.updated_at,
    }
  }
  const failoverPolicyView = (): Schema['NodeFailoverPolicy'] => {
    const f = state.failover!
    return {
      enabled: f.enabled,
      probe_fail_threshold: f.probe_fail_threshold,
      agent_offline_minutes: f.agent_offline_minutes,
      isolated_nodes: Object.values(f.isolated).sort((a, b) => a.node_id.localeCompare(b.node_id)),
      updated_at: f.updated_at,
    }
  }
  state.connectionRetentionDays ??= 90
  state.demoTrafficDbBytes ??= 4_718_592
  state.demoTrafficConnCount ??= 12_480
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
      notify_events: n.notify_events ?? { alerts: true, failover: true, backups: true, upgrades: true, digest: false },
      digest_hour: n.digest_hour ?? 9,
      digest_timezone: n.digest_timezone || 'Asia/Shanghai',
      telegram_bot_enabled: Boolean(n.telegram_bot_enabled),
      last_digest_at: n.last_digest_at ?? null,
      subscription_naming: n.subscription_naming,
      subscription_rule_preset: n.subscription_rule_preset,
      subscription_node_order: n.subscription_node_order ?? 'default',
      subscription_custom_rules: n.subscription_custom_rules ?? '',
      updated_at: n.updated_at,
    }
  }
  const recordPublication = (user: Schema['User']) => recordDemoPublication(state, user, new Date(now()).toISOString())
  for (const user of state.users) if (!state.publications?.[user.id]) recordPublication(user)
  state.security ??= { password: 'demo-password-1234', totpEnabled: false, recoveryCodes: [], updatedAt: null, otherSessions: 1 }
  state.backups ??= [
    { name: 'sbctl-20261206T030000Z-0002', path: '/data/backups/sbctl-20261206T030000Z-0002', created_at: new Date(now() - 86400_000).toISOString(), version: '0.30.0', incomplete: false, audit_sequence: 42, size_bytes: 2_480_128 },
    { name: 'sbctl-20261205T030000Z-0001', path: '/data/backups/sbctl-20261205T030000Z-0001', created_at: new Date(now() - 2 * 86400_000).toISOString(), version: '0.30.0', incomplete: false, audit_sequence: 35, size_bytes: 2_310_400 },
  ]
  state.backupPolicy ??= { interval_hours: 0, keep_count: 14, last_auto_backup_at: null, next_auto_backup_at: null }
  state.upgradePolicy ??= { enabled: false, check_interval_hours: 24, auto_verify_backup: true, last_upgrade_at: null }
  state.agentAccess ??= { auto_allow_registered_nodes: true, extra_cidrs: ['100.64.0.0/10'], updated_at: new Date(now() - 3600_000).toISOString() }
  state.userPlans ??= [
    { id: 'plan_monthly_200g', name: '月付 200GB 标准', description: '30 天有效 · 每月 1 日重置', group_ids: [state.groups[0]?.id ?? 'grp-hk'], duration_days: 30, quota_limit_bytes: String(200 * 1024 ** 3), quota_reset_day: 1, note_template: '标准月付', updated_at: new Date(now() - 86400_000).toISOString() },
    { id: 'plan_annual_1t', name: '年付 1TB 尊享', description: '365 天有效 · 全区节点', group_ids: state.groups.map(g => g.id), duration_days: 365, quota_limit_bytes: String(1024 * 1024 ** 3), quota_reset_day: 1, note_template: '尊享年付', updated_at: new Date(now() - 86400_000).toISOString() },
  ]
  state.globalAudit ??= [
    { id: 105, actor: 'admin', action: 'upgrade_inbound_users', target_id: state.nodes[0]?.id ?? 'hk-01', summary: '将节点本地密码升级为面板用户级托管', created_at: new Date(now() - 600_000).toISOString() },
    { id: 104, actor: 'admin', action: 'update_agent_access', target_id: 'controller', summary: '开启自动放行已登记节点 IP（动态白名单 1 条）', created_at: new Date(now() - 3600_000).toISOString() },
    { id: 103, actor: 'system', action: 'auto_controller_backup', target_id: 'controller', summary: '定时自动创建主控一致性备份 sbctl-20261206T030000Z-0002', created_at: new Date(now() - 86400_000).toISOString() },
    { id: 102, actor: 'admin', action: 'create_user', target_id: state.users[0]?.id ?? 'usr-01', summary: '创建独立身份并提交节点授权', created_at: new Date(now() - 2 * 86400_000).toISOString() },
    { id: 101, actor: 'admin', action: 'save_user_plan', target_id: 'plan_monthly_200g', summary: '保存用户套餐模板「月付 200GB 标准」', created_at: new Date(now() - 3 * 86400_000).toISOString() },
  ]
  const pushDemoAudit = (actor: string, action: string, target_id: string, summary: string) => {
    const nextId = (state.globalAudit?.[0]?.id ?? 100) + 1
    state.globalAudit = [{ id: nextId, actor, action, target_id, summary, created_at: new Date(now()).toISOString() }, ...(state.globalAudit ?? [])].slice(0, 200)
  }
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
  return async (req: Request): Promise<Response> => {
    advance()
    const url = new URL(req.url), p = decodeURIComponent(url.pathname.replace('/api/v1', '')), method = req.method
    const nodeRequest = req.clone()
    const body = req.body && req.headers.get('content-type')?.includes('json') ? await req.json() : undefined
    if (p === '/session') {
      if (method === 'DELETE') { state.signedIn = false; save(); return new Response(null, { status: 204 }) }
      if (method === 'POST') {
        const sec = state.security!
        if (sec.totpEnabled) {
          const code = String(body?.totp_code ?? '').trim()
          if (!code) return fail('TOTP_REQUIRED', '账号已启用两步验证，请输入动态验证码或备用恢复码', 401)
          const normalized = code.toUpperCase().replaceAll('-', '').replaceAll(' ', '')
          const recoveryIdx = sec.recoveryCodes.findIndex(rc => rc.replaceAll('-', '') === normalized)
          if (recoveryIdx >= 0) {
            sec.recoveryCodes.splice(recoveryIdx, 1)
          } else if (!/^\d{6}$/.test(code)) {
            return fail('TOTP_INVALID', '动态验证码或备用恢复码无效', 401)
          }
        }
        state.signedIn = true
      }
      if (!state.signedIn) return fail('UNAUTHENTICATED', '请登录管理后台。', 401)
      save(); return json({ admin_id: 'demo-admin', display_name: '管理员', csrf_token: 'synthetic-csrf' } satisfies Schema['Session'])
    }
    if (!state.signedIn) return fail('UNAUTHENTICATED', '请重新登录。', 401)
    if (method !== 'GET' && req.headers.get('X-CSRF-Token') !== 'synthetic-csrf') return fail('CSRF_REJECTED', '请求校验失败。', 403)
    const managed = await nodeManagement(nodeRequest, p)
    if (managed) { save(); return managed }
    const key = req.headers.get('Idempotency-Key')
    if (method === 'POST' && !p.endsWith('/grants/preview') && !p.endsWith('/tools/protocol-keygen') && !p.endsWith('/route/simulate') && !p.endsWith('/routing/preview') && !p.endsWith('/external-outbounds/parse') && !p.endsWith('/external-outbounds/probe-all') && !/^\/external-outbounds\/[^/]+\/probe$/.test(p) && !key) return fail('KEY_REQUIRED', '缺少请求标识。')
    const signature = JSON.stringify({ method, path: p, body })
    if(key && state.managementRequests?.[key]){const previous=state.managementRequests[key];return previous.signature===signature ? json(previous.result, previous.status ?? 200) : fail('HASH_CONFLICT','请求标识对应其他内容',409)}
    if (key && state.requests[key]) return state.requests[key].signature === signature ? json({ operation_id: state.requests[key].operation_id }, 202) : fail('HASH_CONFLICT', '同一请求标识不能用于不同操作。', 409)
    const f: Filters = { q: url.searchParams.get('q') ?? '', status: url.searchParams.get('status') ?? '', region: url.searchParams.get('region') ?? '', page: Number(url.searchParams.get('page') ?? 1), page_size: Number(url.searchParams.get('page_size') ?? 8), archived: (url.searchParams.get('archived') ?? 'false') as Filters['archived'], sort: (url.searchParams.get('sort') ?? 'name') as Filters['sort'] }
    if (p === '/session/security' && method === 'GET') {
      const sec = state.security!
      return json({ admin_id: 'demo-admin', login_name: 'admin', display_name: '管理员', totp_enabled: sec.totpEnabled, recovery_remaining: sec.totpEnabled ? sec.recoveryCodes.length : 0, active_sessions: 1 + sec.otherSessions, other_sessions: sec.otherSessions, updated_at: sec.updatedAt } satisfies Schema['AdminSecurity'])
    }
    if (p === '/session/password' && method === 'POST') {
      const sec = state.security!
      const cur = String(body?.current_password ?? ''), next = String(body?.new_password ?? '')
      if ([...next].length < 12 || [...next].length > 1024) return fail('INVALID_REQUEST', '新密码长度须为 12 到 1024 个字符', 422)
      if (next === cur) return fail('INVALID_REQUEST', '新密码不能与当前密码相同', 422)
      if (cur !== sec.password && cur !== 'demo') return fail('INVALID_PASSWORD', '当前密码不正确', 401)
      sec.password = next
      const revoked = sec.otherSessions
      sec.otherSessions = 0
      const result: Schema['ChangePasswordResult'] = { saved: true, revoked_other_sessions: revoked }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/session/revoke-others' && method === 'POST') {
      const sec = state.security!
      const revoked = sec.otherSessions
      sec.otherSessions = 0
      const result: Schema['RevokeOtherSessionsResult'] = { revoked_sessions: revoked }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/session/totp/setup' && method === 'POST') {
      const sec = state.security!
      const cur = String(body?.current_password ?? '')
      if (cur !== sec.password && cur !== 'demo') return fail('INVALID_PASSWORD', '当前密码不正确', 401)
      if (sec.totpEnabled) return fail('TOTP_ALREADY_ENABLED', '已开启两步验证，如需重置请先关闭', 409)
      const secret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
      sec.totpPendingSecret = secret
      const otpauth_url = `otpauth://totp/sbctl:admin?secret=${secret}&issuer=sbctl&algorithm=SHA1&digits=6&period=30`
      const result: Schema['TOTPSetupResult'] = { secret, otpauth_url, issuer: 'sbctl', account: 'admin' }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/session/totp/enable' && method === 'POST') {
      const sec = state.security!
      if (!sec.totpPendingSecret) return fail('TOTP_NOT_INITIALIZED', '请先生成两步验证密钥', 409)
      if (sec.totpEnabled) return fail('TOTP_ALREADY_ENABLED', '两步验证已处于开启状态', 409)
      const code = String(body?.code ?? '').trim()
      if (!/^\d{6}$/.test(code)) return fail('TOTP_INVALID', '动态验证码无效，请核对设备时间后重试', 422)
      const recovery_codes = Array.from({ length: 8 }, (_, idx) => `DM${String(idx + 1).padStart(2, '0')}-9A${String(10 + idx)}F`)
      sec.totpEnabled = true
      sec.totpPendingSecret = undefined
      sec.recoveryCodes = recovery_codes
      sec.updatedAt = new Date(now()).toISOString()
      const result: Schema['TOTPEnableResult'] = { enabled: true, recovery_codes }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/session/totp/disable' && method === 'POST') {
      const sec = state.security!
      const cur = String(body?.current_password ?? ''), code = String(body?.code ?? '').trim()
      if (cur !== sec.password && cur !== 'demo') return fail('INVALID_PASSWORD', '当前密码不正确', 401)
      if (!sec.totpEnabled) return fail('TOTP_NOT_ENABLED', '当前账号未启用两步验证', 409)
      const normalized = code.toUpperCase().replaceAll('-', '').replaceAll(' ', '')
      if (!/^\d{6}$/.test(code) && !sec.recoveryCodes.some(rc => rc.replaceAll('-', '') === normalized)) return fail('TOTP_INVALID', '动态验证码或备用恢复码无效', 422)
      sec.totpEnabled = false
      sec.recoveryCodes = []
      sec.updatedAt = null
      const result: Schema['TOTPDisableResult'] = { enabled: false }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/health' && method === 'GET') {
      const online = state.nodes.filter(n => n.agent_state === 'online').length
      const offline = state.nodes.filter(n => n.agent_state === 'offline').length
      const unregistered = state.nodes.filter(n => n.agent_state === 'unregistered').length
      const backups = state.backups ?? []
      const backupTotalBytes = backups.reduce((sum, item) => sum + (item.size_bytes ?? 0), 0)
      const result: Schema['SystemHealth'] = {
        version: '0.30.0',
        sqlite: '3.49.1',
        journal: 'wal',
        uptime_seconds: 86_420,
        worker_running: true,
        worker_alive: true,
        worker_last_beat: new Date(now() - 4_000).toISOString(),
        counts: { nodes: state.nodes.length, users: state.users.length, operations: state.operations.length },
        storage: {
          control_db_bytes: 1_572_864,
          traffic_db_bytes: state.demoTrafficDbBytes ?? 4_718_592,
          traffic_connections_count: state.demoTrafficConnCount ?? 12_480,
          connection_retention_days: state.connectionRetentionDays ?? 90,
          backup_total_bytes: backupTotalBytes,
        },
        agents: { total: state.nodes.length, online, offline, unregistered },
        open_alerts: state.alerts.filter(a => a.state === 'open').length,
        alert_webhook: { pending: 0, retrying: 0, oldest_event_unix: null, configured: Boolean(state.notifications?.enabled && state.notifications?.url) },
        backup_dir: '/data/backups',
        backups,
        backup_policy: state.backupPolicy ?? { interval_hours: 0, keep_count: 14, last_auto_backup_at: null, next_auto_backup_at: null },
        ...(state.verifiedRecovery ? {
          operational: {
            lifecycle: { pending: 0, oldest_seconds: null },
            revoke: { pending: 0, oldest_seconds: null },
            publication: { pending: 0, oldest_seconds: null },
            disk_available_bytes: { control: 21_474_836_480, traffic: 21_474_836_480, backup: 21_474_836_480 },
            subscription_store: { state: 'readable', sampled: true },
            restore_state: 'verified',
            last_restore_backup_at: state.verifiedRecovery.backup_at,
            last_restore_verified_at: state.verifiedRecovery.verified_at,
          },
        } : {}),
      }
      return json(result)
    }
    if (p === '/system/releases' && method === 'GET') {
      const result: Schema['SystemReleaseStatus'] = {
        current_version: '0.30.0',
        latest_version: '0.30.0',
        update_available: false,
        release_url: 'https://github.com/domoxiaojun/sbctl/releases/tag/v0.29.0',
        published_at: new Date(now() - 7200_000).toISOString(),
        controller_image: 'ghcr.io/domoxiaojun/sbctl@sha256:f538a72fe583ffad7278891f750de1d9d4ef86eca12dada7d6af1a0fbae9148d',
        agent_image: 'ghcr.io/domoxiaojun/sing-box@sha256:988128627075107b5f374e474e4114cba3f1b51627e78162ff3496acecb50d95',
        checked_at: new Date(now()).toISOString(),
        source: url.searchParams.get('refresh') === '1' ? 'github' : 'cached',
        updater_configured: true,
        policy: state.upgradePolicy!,
      }
      return json(result)
    }
    if (p === '/system/upgrade/policy' && method === 'POST') {
      const interval = Number(body?.check_interval_hours)
      if (![6, 12, 24, 168].includes(interval)) return fail('INVALID_REQUEST', '检查间隔仅支持 6、12、24 或 168 小时', 422)
      state.upgradePolicy = {
        ...state.upgradePolicy!,
        enabled: Boolean(body?.enabled),
        check_interval_hours: interval as 6 | 12 | 24 | 168,
        auto_verify_backup: body?.auto_verify_backup !== false,
      }
      pushDemoAudit('admin', 'update_upgrade_policy', 'controller', `更新自动升级策略（启用=${state.upgradePolicy.enabled}）`)
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result: state.upgradePolicy }; save(); return json(state.upgradePolicy)
    }
    if (p === '/system/upgrade' && method === 'POST') {
      const ts = new Date(now()).toISOString().replace(/[-:]/g, '').replace(/\.\d+Z$/, 'Z')
      const snapName = `sbctl-${ts}-9999`
      const snap: Schema['SystemBackupItem'] = { name: snapName, path: `/data/backups/${snapName}`, created_at: new Date(now()).toISOString(), version: '0.30.0', incomplete: false, audit_sequence: 50, size_bytes: 2_621_440 }
      state.backups = [snap, ...(state.backups ?? [])]
      const targetImage = body?.target_image || 'ghcr.io/domoxiaojun/sbctl@sha256:525b3d59a8b4d4ef03cd2c1db687da3fd15999de5fb69511519ae8c7cad0037f'
      const targetVersion = body?.target_version || '0.29.0'
      const verified = body?.verify_backup !== false
      const result: Schema['TriggerUpgradeResult'] = {
        accepted: true,
        target_image: targetImage,
        target_version: targetVersion,
        backup_snapshot: snapName,
        verified,
        message: `已创建升级前备份 ${snapName} 并向更新守护进程下发升级指令（演示模式）`,
        started_at: new Date(now()).toISOString(),
      }
      state.upgradePolicy = { ...state.upgradePolicy!, last_upgrade_at: result.started_at, last_upgrade_target: targetVersion, last_upgrade_status: 'accepted', last_upgrade_error: '' }
      pushDemoAudit('admin', 'trigger_controller_upgrade', 'controller', `触发主控自动升级至 ${targetVersion}`)
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'GET' && /^\/system\/backup\/[^/]+\/download$/.test(p)) {
      const name = p.split('/')[3]
      const found = (state.backups ?? []).find(b => b.name === name)
      if (!found) return fail('NOT_FOUND', '指定的备份快照不存在', 404)
      return new Response(new Blob([`demo-backup-archive:${name}`]), {
        status: 200,
        headers: { 'Content-Type': 'application/gzip', 'Content-Disposition': `attachment; filename="${name}.tar.gz"` },
      })
    }
    if (method === 'DELETE' && /^\/system\/backup\/[^/]+$/.test(p)) {
      const name = p.split('/')[3]
      const idx = (state.backups ?? []).findIndex(b => b.name === name)
      if (idx < 0) return fail('NOT_FOUND', '指定的备份快照不存在', 404)
      if (state.verifiedRecovery?.snapshot === name) return fail('BACKUP_PROTECTED', '当前已验证的恢复点受保护，不可直接删除；请先验证更新的备份后再删除旧快照', 409)
      state.backups!.splice(idx, 1)
      pushDemoAudit('admin', 'delete_controller_backup', 'controller', `删除旧主控备份快照 ${name}`)
      save()
      return json({ deleted: true, name } satisfies Schema['DeleteBackupResult'])
    }
    if (p === '/settings/agent-access' && method === 'GET') {
      const cur = state.agentAccess!
      const result: Schema['AgentAccessSettings'] = {
        auto_allow_registered_nodes: cur.auto_allow_registered_nodes,
        extra_cidrs: [...cur.extra_cidrs],
        static_cidrs: ['127.0.0.0/8', '::1/128'],
        registered_node_ips: [...new Set(state.nodes.filter(n => n.enabled !== false).map(n => n.management_address))].sort(),
        updated_at: cur.updated_at,
      }
      return json(result)
    }
    if (p === '/settings/agent-access' && method === 'POST') {
      const cidrs: string[] = Array.isArray(body?.extra_cidrs) ? body.extra_cidrs.map((s: string) => String(s).trim()).filter(Boolean) : []
      if (cidrs.some(c => c === '0.0.0.0/0' || c === '::/0')) {
        return fail('INVALID_REQUEST', '安全策略禁止将全网段 (0.0.0.0/0 或 ::/0) 加入 Agent 白名单', 422)
      }
      state.agentAccess = {
        auto_allow_registered_nodes: Boolean(body?.auto_allow_registered_nodes),
        extra_cidrs: [...new Set(cidrs)].sort(),
        updated_at: new Date(now()).toISOString(),
      }
      pushDemoAudit('admin', 'update_agent_access', 'controller', `更新动态 Agent 白名单（自动放行=${state.agentAccess.auto_allow_registered_nodes}，额外 ${state.agentAccess.extra_cidrs.length} 条）`)
      const result: Schema['AgentAccessSettings'] = {
        auto_allow_registered_nodes: state.agentAccess.auto_allow_registered_nodes,
        extra_cidrs: [...state.agentAccess.extra_cidrs],
        static_cidrs: ['127.0.0.0/8', '::1/128'],
        registered_node_ips: [...new Set(state.nodes.filter(n => n.enabled !== false).map(n => n.management_address))].sort(),
        updated_at: state.agentAccess.updated_at,
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/audit' && method === 'GET') {
      const qStr = (url.searchParams.get('q') ?? '').trim().toLowerCase()
      const action = (url.searchParams.get('action') ?? '').trim()
      const actor = (url.searchParams.get('actor') ?? '').trim()
      const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
      const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('page_size') ?? 20) || 20))
      const filtered = (state.globalAudit ?? []).filter(r =>
        (!action || r.action === action) &&
        (!actor || r.actor === actor) &&
        (!qStr || `${r.action} ${r.target_id} ${r.summary} ${r.actor}`.toLowerCase().includes(qStr)),
      )
      return json({ items: filtered.slice((page - 1) * pageSize, page * pageSize), total: filtered.length, page, page_size: pageSize } satisfies Schema['AuditPage'])
    }
    if (p === '/user-plans' && method === 'GET') {
      return json(state.userPlans ?? [])
    }
    if (p === '/user-plans' && method === 'POST') {
      const name = String(body?.name ?? '').trim()
      if (!name) return fail('INVALID_REQUEST', '套餐名称必填', 422)
      const id = String(body?.id ?? '').trim() || `plan_${crypto.randomUUID().replaceAll('-', '').slice(0, 12)}`
      const plan: Schema['UserPlan'] = {
        id,
        name,
        description: String(body?.description ?? '').trim(),
        group_ids: Array.isArray(body?.group_ids) ? body.group_ids : [],
        duration_days: Number(body?.duration_days ?? 0) || 0,
        quota_limit_bytes: String(body?.quota_limit_bytes || '0'),
        quota_reset_day: Number(body?.quota_reset_day ?? 0) || 0,
        note_template: String(body?.note_template ?? '').trim(),
        updated_at: new Date(now()).toISOString(),
      }
      state.userPlans = [plan, ...(state.userPlans ?? []).filter(x => x.id !== id)]
      pushDemoAudit('admin', 'save_user_plan', id, `保存用户套餐模板「${name}」`)
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result: plan }; save(); return json(plan)
    }
    if (method === 'DELETE' && /^\/user-plans\/[^/]+$/.test(p)) {
      const id = p.split('/')[2]
      const before = state.userPlans?.length ?? 0
      state.userPlans = (state.userPlans ?? []).filter(x => x.id !== id)
      if (state.userPlans.length === before) return fail('NOT_FOUND', '套餐模板不存在', 404)
      pushDemoAudit('admin', 'delete_user_plan', id, `删除用户套餐模板 ${id}`)
      save()
      return json({ deleted: true, id } satisfies Schema['DeleteUserPlanResult'])
    }
    if (method === 'POST' && /^\/operations\/[^/]+\/retry$/.test(p)) {
      const opId = p.split('/')[2]
      const op = state.operations.find(o => o.id === opId)
      if (!op) return fail('NOT_FOUND', '变更任务不存在', 404)
      if (op.state === 'completed' || op.state === 'superseded') return fail('OP_ALREADY_FINISHED', '该任务已结束，无需重新下发', 409)
      let retried = 0
      for (const t of op.targets) {
        if (t.state !== 'verified' && t.state !== 'superseded') {
          t.state = 'queued'
          t.message = '管理员手动触发立即重推'
          retried++
        }
      }
      if (retried > 0) {
        op.state = 'queued'
        op.created_at = new Date(now()).toISOString()
      }
      pushDemoAudit('admin', 'retry_operation', opId, `手动立即重推未完成变更任务（目标节点 ${retried} 台）`)
      const result: Schema['OperationRetryResult'] = { operation_id: opId, retried_targets: retried, subscription_refreshed: Boolean(op.user_id) }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/backup/policy' && method === 'POST') {
      const interval = Number(body?.interval_hours)
      const keep = Number(body?.keep_count)
      if (![0, 12, 24, 168].includes(interval) || !Number.isInteger(keep) || keep < 3 || keep > 30) {
        return fail('INVALID_REQUEST', '自动备份策略参数无效', 422)
      }
      const prev = state.backupPolicy ?? { interval_hours: 0, keep_count: 14, last_auto_backup_at: null, next_auto_backup_at: null }
      const next: Schema['BackupPolicy'] = {
        interval_hours: interval as 0 | 12 | 24 | 168,
        keep_count: keep,
        last_auto_backup_at: prev.last_auto_backup_at ?? null,
        next_auto_backup_at: interval > 0 ? new Date(now() + interval * 3600_000).toISOString() : null,
      }
      state.backupPolicy = next
      if (state.backups && state.backups.length > keep) {
        state.backups = state.backups.slice(0, keep)
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result: next }; save(); return json(next)
    }
    if (p === '/system/backup/verify' && method === 'POST') {
      const keep = state.backupPolicy?.keep_count ?? 14
      let target = (state.backups ?? []).find(b => !b.incomplete && (!body?.snapshot || b.name === body.snapshot))
      let created_new = false
      if (!target || body?.create_fresh) {
        const ts = new Date(now()).toISOString().replace(/[-:]/g, '').replace(/\.\d+Z$/, 'Z')
        const name = `sbctl-${ts}-${String((state.backups?.length ?? 0) + 1).padStart(4, '0')}`
        target = { name, path: `/data/backups/${name}`, created_at: new Date(now()).toISOString(), version: '0.30.0', incomplete: false, audit_sequence: 42 + (state.backups?.length ?? 0), size_bytes: 2_621_440 }
        state.backups = [target, ...(state.backups ?? [])].slice(0, keep)
        created_new = true
      }
      const verified_at = new Date(now()).toISOString()
      state.verifiedRecovery = { snapshot: target.name, backup_at: target.created_at, verified_at }
      const result: Schema['BackupVerifyResult'] = {
        snapshot: target.name,
        backup_at: target.created_at,
        verified_at,
        duration_millis: 184,
        recorded: true,
        created_new,
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/storage/retention' && method === 'POST') {
      const days = Number(body?.connection_retention_days)
      if (!Number.isInteger(days) || days < 7 || days > 365) {
        return fail('INVALID_REQUEST', '连接明细留存天数须在 7 至 365 天之间', 422)
      }
      const prevDays = state.connectionRetentionDays ?? 90
      const beforeBytes = state.demoTrafficDbBytes ?? 4_718_592
      const prevRows = state.demoTrafficConnCount ?? 12_480
      const deleted = days < prevDays ? Math.round(prevRows * Math.min(0.65, (prevDays - days) / prevDays)) : 0
      const afterRows = Math.max(0, prevRows - deleted)
      const afterBytes = Math.max(1_048_576, beforeBytes - deleted * 256)
      state.connectionRetentionDays = days
      state.demoTrafficConnCount = afterRows
      state.demoTrafficDbBytes = afterBytes
      const result: Schema['StorageMaintenanceResult'] = {
        connection_retention_days: days,
        deleted_connections: deleted,
        traffic_db_bytes_before: beforeBytes,
        traffic_db_bytes_after: afterBytes,
        control_db_bytes_after: 1_572_864,
        compacted_at: new Date(now()).toISOString(),
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/storage/compact' && method === 'POST') {
      const beforeBytes = state.demoTrafficDbBytes ?? 4_718_592
      const afterBytes = Math.max(1_048_576, Math.round(beforeBytes * 0.92))
      state.demoTrafficDbBytes = afterBytes
      const result: Schema['StorageMaintenanceResult'] = {
        connection_retention_days: state.connectionRetentionDays ?? 90,
        deleted_connections: 120,
        traffic_db_bytes_before: beforeBytes,
        traffic_db_bytes_after: afterBytes,
        control_db_bytes_after: 1_572_864,
        compacted_at: new Date(now()).toISOString(),
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/notifications' && method === 'GET') {
      return json(notificationView())
    }
    if (p === '/settings/notifications' && method === 'POST') {
      const cur = state.notifications!
      const next: DemoNotificationState = { ...cur, notify_events: { ...(cur.notify_events ?? { alerts: true, failover: true, backups: true, upgrades: true, digest: false }) } }
      if (body?.format && ['json', 'telegram', 'slack', 'bark'].includes(body.format)) next.format = body.format
      if (body?.clear_url) next.url = ''
      else if (typeof body?.url === 'string' && body.url.trim()) {
        const trimmed = body.url.trim()
        try {
          const parsed = new URL(trimmed)
          if (parsed.protocol !== 'https:') return fail('INVALID_REQUEST', '告警通知 Webhook 必须使用有效的 HTTPS 地址', 400)
        } catch { return fail('INVALID_REQUEST', '告警通知 Webhook 必须使用有效的 HTTPS 地址', 400) }
        next.url = trimmed
      } else if (typeof body?.bot_token === 'string' && body.bot_token.trim()) {
        const tok = body.bot_token.trim()
        if (!/^\d{5,}:[A-Za-z0-9_-]{20,}$/.test(tok)) return fail('INVALID_REQUEST', 'Telegram Bot Token 格式无效（应类似 123456789:AAH...）', 400)
        next.format = 'telegram'
        next.url = `https://api.telegram.org/bot${tok}/sendMessage`
      }
      if (typeof body?.chat_id === 'string') next.chat_id = body.chat_id.trim()
      if (body?.clear_secret) next.secret = ''
      else if (typeof body?.secret === 'string' && body.secret) next.secret = body.secret
      if (body?.notify_events && typeof body.notify_events === 'object') {
        next.notify_events = {
          alerts: Boolean(body.notify_events.alerts),
          failover: Boolean(body.notify_events.failover),
          backups: Boolean(body.notify_events.backups),
          upgrades: Boolean(body.notify_events.upgrades),
          digest: Boolean(body.notify_events.digest),
        }
      }
      if (typeof body?.digest_hour === 'number') {
        if (!Number.isInteger(body.digest_hour) || body.digest_hour < 0 || body.digest_hour > 23) return fail('INVALID_REQUEST', '每日简报推送小时必须在 0 到 23 之间', 400)
        next.digest_hour = body.digest_hour
      }
      if (typeof body?.digest_timezone === 'string' && body.digest_timezone.trim()) {
        next.digest_timezone = body.digest_timezone.trim()
      }
      if (typeof body?.telegram_bot_enabled === 'boolean') {
        next.telegram_bot_enabled = body.telegram_bot_enabled
      }
      if (typeof body?.enabled === 'boolean') next.enabled = body.enabled
      else if (body?.clear_url) next.enabled = false
      else if ((typeof body?.url === 'string' && body.url.trim()) || (typeof body?.bot_token === 'string' && body.bot_token.trim())) next.enabled = true
      if (next.enabled && !next.url) return fail('INVALID_REQUEST', '请先填写有效的 HTTPS Webhook 地址再启用告警通知', 400)
      if (next.enabled && next.format === 'telegram' && !next.chat_id) return fail('INVALID_REQUEST', 'Telegram 通知必须填写 Chat ID', 400)
      if (body?.subscription_naming === 'node_id' || body?.subscription_naming === 'node_name') {
        next.subscription_naming = body.subscription_naming
      }
      if (body?.subscription_rule_preset === 'balanced' || body?.subscription_rule_preset === 'global' || body?.subscription_rule_preset === 'minimal') {
        next.subscription_rule_preset = body.subscription_rule_preset
      }
      if (body?.subscription_node_order === 'default' || body?.subscription_node_order === 'region' || body?.subscription_node_order === 'latency') {
        next.subscription_node_order = body.subscription_node_order
      }
      if (typeof body?.subscription_custom_rules === 'string') {
        const lines = body.subscription_custom_rules.replaceAll('\r\n', '\n').split('\n').map((l: string) => l.trim()).filter(Boolean)
        for (let i = 0; i < lines.length; i++) {
          const line = lines[i]
          if (line.startsWith('#')) continue
          const parts = line.split(',').map((x: string) => x.trim())
          if (parts.length < 3 || parts.length > 4 || !['DOMAIN', 'DOMAIN-SUFFIX', 'DOMAIN-KEYWORD', 'IP-CIDR', 'IP-CIDR6', 'GEOIP'].includes(parts[0].toUpperCase())) {
            return fail('INVALID_REQUEST', `第 ${i + 1} 行自定义规则格式无效`, 400)
          }
        }
        next.subscription_custom_rules = lines.join('\n')
      }
      next.source = 'panel'
      next.updated_at = new Date(now()).toISOString()
      state.notifications = next
      const result = notificationView()
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/notifications/test' && method === 'POST') {
      const cur = state.notifications!
      if (!cur.enabled || !cur.url) return fail('WEBHOOK_NOT_CONFIGURED', '请先启用并保存有效的 HTTPS 告警通知地址，再发送测试消息', 400)
      const result: Schema['NotificationTestResult'] = {
        delivered: true,
        status_code: 200,
        message: '测试通知已成功送达（HTTP 200 · 演示模式）',
        tested_at: new Date(now()).toISOString(),
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/notifications/digest' && method === 'POST') {
      const cur = state.notifications!
      if (!cur.enabled || !cur.url) return fail('WEBHOOK_NOT_CONFIGURED', '请先启用并保存有效的 HTTPS 告警通知地址，再发送每日运维简报', 400)
      const sentAt = new Date(now()).toISOString()
      cur.last_digest_at = sentAt
      const result: Schema['NotificationTestResult'] = {
        delivered: true,
        status_code: 200,
        message: '每日运维简报已成功送达（HTTP 200 · 演示模式）',
        tested_at: sentAt,
      }
      pushDemoAudit('admin', 'send_ops_digest', 'controller', '手动推送舰队运维简报')
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/backup/remote' && method === 'GET') {
      return json(remoteBackupView())
    }
    if (p === '/system/backup/remote' && method === 'POST') {
      const cur = state.remoteBackup!
      const next: DemoRemoteBackupState = { ...cur }
      const provider = (body?.provider ?? cur.provider) as DemoRemoteBackupState['provider']
      if (!['none', 'telegram', 'webdav', 's3'].includes(provider)) return fail('INVALID_REQUEST', '不支持的异地备份目标类型', 422)
      next.provider = provider
      next.enabled = typeof body?.enabled === 'boolean' ? body.enabled && provider !== 'none' : provider !== 'none'
      if (typeof body?.auto_push === 'boolean') next.auto_push = body.auto_push
      if (typeof body?.use_notification_telegram === 'boolean') next.use_notification_telegram = body.use_notification_telegram
      if (body?.clear_telegram_token) next.telegram_token = ''
      else if (typeof body?.telegram_token === 'string' && body.telegram_token.trim()) next.telegram_token = body.telegram_token.trim()
      if (typeof body?.telegram_chat_id === 'string') next.telegram_chat_id = body.telegram_chat_id.trim()
      if (typeof body?.webdav_url === 'string') next.webdav_url = body.webdav_url.trim()
      if (typeof body?.webdav_username === 'string') next.webdav_username = body.webdav_username.trim()
      if (body?.clear_webdav_password) next.webdav_password = ''
      else if (typeof body?.webdav_password === 'string' && body.webdav_password) next.webdav_password = body.webdav_password
      if (typeof body?.s3_endpoint === 'string') next.s3_endpoint = body.s3_endpoint.trim()
      if (typeof body?.s3_region === 'string') next.s3_region = body.s3_region.trim() || 'auto'
      if (typeof body?.s3_bucket === 'string') next.s3_bucket = body.s3_bucket.trim()
      if (typeof body?.s3_prefix === 'string') next.s3_prefix = body.s3_prefix.trim()
      if (typeof body?.s3_access_key === 'string') next.s3_access_key = body.s3_access_key.trim()
      if (body?.clear_s3_secret_key) next.s3_secret_key = ''
      else if (typeof body?.s3_secret_key === 'string' && body.s3_secret_key) next.s3_secret_key = body.s3_secret_key
      if (typeof body?.keep_remote === 'number') {
        if (!Number.isInteger(body.keep_remote) || body.keep_remote < 0 || body.keep_remote > 60) return fail('INVALID_REQUEST', '远端保留份数必须在 0 到 60 之间', 422)
        next.keep_remote = body.keep_remote
      }
      if (next.enabled) {
        if (next.provider === 'telegram' && !next.use_notification_telegram && (!next.telegram_token || !next.telegram_chat_id)) {
          return fail('INVALID_REQUEST', '独立 Telegram 文件备份需要填写 Bot Token 与 Chat ID', 422)
        }
        if (next.provider === 'webdav' && (!next.webdav_url.startsWith('https://'))) {
          return fail('INVALID_REQUEST', 'WebDAV 备份地址必须是有效的 HTTPS URL', 422)
        }
        if (next.provider === 's3' && (!next.s3_endpoint.startsWith('https://') || !next.s3_bucket || !next.s3_access_key || !next.s3_secret_key)) {
          return fail('INVALID_REQUEST', 'S3 / R2 备份需要有效的 HTTPS Endpoint、Bucket、Access Key 与 Secret Key', 422)
        }
      }
      next.updated_at = new Date(now()).toISOString()
      state.remoteBackup = next
      pushDemoAudit('admin', 'update_remote_backup', 'controller', `更新异地容灾备份配置（目标=${next.provider}）`)
      const result = remoteBackupView()
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/backup/remote/sync' && method === 'POST') {
      const r = state.remoteBackup!
      if (!r.enabled || r.provider === 'none') return fail('REMOTE_BACKUP_DISABLED', '请先启用并保存异地备份配置', 409)
      if (r.provider === 'telegram' && r.use_notification_telegram && (!state.notifications?.enabled || state.notifications.format !== 'telegram' || !state.notifications.url)) {
        return fail('REMOTE_BACKUP_NOT_READY', '当前已选择复用通知通道，请先在「通知与订阅」中配置并启用 Telegram 通知', 409)
      }
      const snap = (state.backups ?? []).find(b => !b.incomplete && (!body?.snapshot || b.name === body.snapshot)) ?? state.backups?.[0]
      if (!snap) return fail('NOT_FOUND', '当前没有可推送的本地备份快照', 404)
      const syncedAt = new Date(now()).toISOString()
      const target = r.provider === 'telegram'
        ? `telegram:${r.use_notification_telegram ? state.notifications?.chat_id : r.telegram_chat_id}`
        : r.provider === 'webdav'
          ? `${r.webdav_url.replace(/\/+$/, '')}/${snap.name}.tar.gz`
          : `s3://${r.s3_bucket}/${(r.s3_prefix || '').replace(/^\/+/, '')}${snap.name}.tar.gz`
      r.last_sync_at = syncedAt
      r.last_sync_snapshot = snap.name
      r.last_sync_status = 'ok'
      r.last_sync_error = ''
      pushDemoAudit('admin', 'sync_remote_backup', 'controller', `推送快照 ${snap.name} 至异地容灾（${r.provider}）`)
      const result: Schema['RemoteBackupSyncResult'] = {
        synced: true,
        provider: r.provider,
        snapshot: snap.name,
        size_bytes: snap.size_bytes ?? 2_480_128,
        remote_target: target,
        synced_at: syncedAt,
        message: `已将加密备份快照 ${snap.name}.tar.gz 推送至 ${r.provider.toUpperCase()}（演示模式）`,
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/backup/remote/snapshots' && method === 'GET') {
      const r = state.remoteBackup!
      if (!r.enabled || (r.provider !== 's3' && r.provider !== 'webdav')) {
        return json({ provider: r.provider, enabled: r.enabled, items: [], message: '仅 S3 与 WebDAV 远端备份支持在线浏览快照清单' } satisfies Schema['RemoteBackupSnapshotList'])
      }
      const items: Schema['RemoteBackupSnapshotItem'][] = (state.backups ?? []).slice(0, 5).map(b => ({
        name: b.name,
        file_name: `${b.name}.tar.gz`,
        size_bytes: b.size_bytes ?? 2_480_128,
        modified_at: b.created_at,
      }))
      return json({ provider: r.provider, enabled: true, items } satisfies Schema['RemoteBackupSnapshotList'])
    }
    if (p === '/system/backup/remote/pull' && method === 'POST') {
      const r = state.remoteBackup!
      const fileName = String(body?.file_name ?? '').trim()
      const snapName = fileName.replace(/\.tar\.gz$/, '')
      if (!snapName) return fail('INVALID_REQUEST', '远端快照文件名无效', 422)
      return json({
        pulled: true,
        provider: r.provider || 's3',
        snapshot: snapName,
        directory: `/var/lib/sbctl/backups/${snapName}`,
        size_bytes: 2_480_128,
        verified: Boolean(body?.verify),
      } satisfies Schema['RemoteBackupPullResult'])
    }
    if (p === '/settings/failover' && method === 'GET') {
      syncDemoFailoverFlags()
      return json(failoverPolicyView())
    }
    if (p === '/settings/failover' && method === 'POST') {
      const probe = Number(body?.probe_fail_threshold ?? state.failover!.probe_fail_threshold)
      const offline = Number(body?.agent_offline_minutes ?? state.failover!.agent_offline_minutes)
      if (!Number.isInteger(probe) || probe < 2 || probe > 5) return fail('INVALID_REQUEST', '连续巡检失败阈值必须在 2 到 5 次之间', 422)
      if (!Number.isInteger(offline) || offline < 0 || offline > 60) return fail('INVALID_REQUEST', 'Agent 失联超时分钟数必须在 0 到 60 之间', 422)
      const enabled = Boolean(body?.enabled)
      const nowIso = new Date(now()).toISOString()
      state.failover!.enabled = enabled
      state.failover!.probe_fail_threshold = probe
      state.failover!.agent_offline_minutes = offline
      state.failover!.updated_at = nowIso
      if (!enabled) {
        state.failover!.isolated = {}
      } else {
        for (const n of state.nodes) {
          if (n.enabled && n.status === 'offline' && !state.failover!.isolated[n.id]) {
            state.failover!.isolated[n.id] = {
              node_id: n.id,
              node_name: n.name,
              reason: `连续 ${probe} 次入口巡检不可达且管理通道离线（自动摘除演示）`,
              isolated_at: nowIso,
            }
          }
        }
      }
      syncDemoFailoverFlags()
      pushDemoAudit('admin', 'update_failover_policy', 'controller', `更新故障节点自动订阅隔离策略（启用=${enabled}，巡检阈值=${probe}次）`)
      const result = failoverPolicyView()
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/failover\/clear$/.test(p)) {
      const id = p.split('/')[2]
      const node = state.nodes.find(n => n.id === id)
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      const had = Boolean(state.failover?.isolated?.[id])
      if (state.failover?.isolated) delete state.failover.isolated[id]
      syncDemoFailoverFlags()
      const refreshed = had ? Math.max(1, node.users_count) : 0
      pushDemoAudit('admin', 'clear_node_failover', id, `手动将节点 ${node.name} 放回用户订阅`)
      const result: Schema['ClearNodeFailoverResult'] = { node_id: id, cleared: had, refreshed_users: refreshed }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/audit-policy' && method === 'GET') {
      return json(demoAuditPolicyView())
    }
    if (p === '/settings/audit-policy' && method === 'POST') {
      const next: Schema['TrafficAuditPolicy'] = {
        ...demoAuditPolicy,
        ...(typeof body?.block_bittorrent === 'boolean' ? { block_bittorrent: body.block_bittorrent } : {}),
        ...(typeof body?.block_smtp === 'boolean' ? { block_smtp: body.block_smtp } : {}),
        ...(typeof body?.block_private_ip === 'boolean' ? { block_private_ip: body.block_private_ip } : {}),
        ...(typeof body?.block_sensitive_ports === 'boolean' ? { block_sensitive_ports: body.block_sensitive_ports } : {}),
        ...(Array.isArray(body?.blocked_domains) ? { blocked_domains: body.blocked_domains.map(String) } : {}),
        ...(Array.isArray(body?.blocked_domain_suffixes) ? { blocked_domain_suffixes: body.blocked_domain_suffixes.map(String) } : {}),
        ...(Array.isArray(body?.blocked_ip_cidrs) ? { blocked_ip_cidrs: body.blocked_ip_cidrs.map(String) } : {}),
        ...(Array.isArray(body?.blocked_ports) ? { blocked_ports: body.blocked_ports.map(Number) } : {}),
        ...(typeof body?.alert_blocked_threshold === 'number' ? { alert_blocked_threshold: body.alert_blocked_threshold } : {}),
        updated_at: new Date(now()).toISOString(),
      }
      demoAuditPolicy = next
      const scope = String(body?.apply_scope ?? '')
      const selectedIds = Array.isArray(body?.node_ids) ? new Set(body.node_ids.map(String)) : new Set<string>()
      const targetNodes = scope === 'all'
        ? state.nodes.filter(n => n.enabled !== false)
        : scope === 'selected'
          ? state.nodes.filter(n => n.enabled !== false && selectedIds.has(n.id))
          : []
      const submitted: Schema['TrafficAuditJobReceipt'][] = targetNodes.map(n => ({
        node_id: n.id,
        job_id: `job-audit-${n.id}`,
        status: 'queued' as const,
        message: `已提交路由封禁规则热更新至节点 ${n.name}`,
      }))
      pushDemoAudit('admin', 'update_audit_policy', 'controller', '更新全局流量审计封禁策略（演示模式）')
      const result: Schema['TrafficAuditPolicyView'] = { ...demoAuditPolicyView(), submitted_jobs: submitted }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/traffic/connections/block' && method === 'POST') {
      const kind = String(body?.kind ?? '')
      const val = String(body?.value ?? '').trim()
      if (!val) return fail('INVALID_REQUEST', '封禁目标不能为空', 422)
      if (kind === 'domain' && !demoAuditPolicy.blocked_domains.includes(val)) demoAuditPolicy = { ...demoAuditPolicy, blocked_domains: [...demoAuditPolicy.blocked_domains, val] }
      if (kind === 'domain_suffix' && !demoAuditPolicy.blocked_domain_suffixes.includes(val)) demoAuditPolicy = { ...demoAuditPolicy, blocked_domain_suffixes: [...demoAuditPolicy.blocked_domain_suffixes, val] }
      if (kind === 'ip_cidr' && !demoAuditPolicy.blocked_ip_cidrs.includes(val)) demoAuditPolicy = { ...demoAuditPolicy, blocked_ip_cidrs: [...demoAuditPolicy.blocked_ip_cidrs, val] }
      if (kind === 'port' && !demoAuditPolicy.blocked_ports.includes(Number(val))) demoAuditPolicy = { ...demoAuditPolicy, blocked_ports: [...demoAuditPolicy.blocked_ports, Number(val)] }
      demoAuditPolicy.updated_at = new Date(now()).toISOString()
      const scope = String(body?.scope ?? 'all')
      const targetNodes = scope === 'node' ? state.nodes.filter(n => n.id === body?.node_id) : scope === 'all' ? state.nodes.filter(n => n.enabled !== false) : []
      const submitted: Schema['TrafficAuditJobReceipt'][] = targetNodes.map(n => ({ node_id: n.id, job_id: `job-blk-${n.id}`, status: 'queued' as const, message: `已下发至节点 ${n.name}` }))
      pushDemoAudit('admin', 'quick_block_traffic', 'controller', `流量审查一键封禁 ${kind}=${val}（演示模式）`)
      const result: Schema['TrafficQuickBlockResponse'] = { ...demoAuditPolicyView(), submitted_jobs: submitted, blocked_kind: kind, blocked_value: val }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/tools/protocol-keygen' && method === 'POST') {
      const kind = String(body?.kind ?? 'reality')
      const randB64 = (n: number, urlSafe: boolean) => {
        const bytes = crypto.getRandomValues(new Uint8Array(n))
        const raw = btoa(String.fromCharCode(...bytes))
        return urlSafe ? raw.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '') : raw
      }
      if (kind === 'reality') {
        const shortId = Array.from(crypto.getRandomValues(new Uint8Array(8)), b => b.toString(16).padStart(2, '0')).join('')
        return json({ kind, private_key: randB64(32, true), public_key: randB64(32, true), short_id: shortId, uuid: crypto.randomUUID() })
      }
      if (kind === 'wireguard') return json({ kind, private_key: randB64(32, false), public_key: randB64(32, false) })
      if (kind === 'ss2022_128') return json({ kind, password: randB64(16, false) })
      if (kind === 'ss2022_256') return json({ kind, password: randB64(32, false) })
      if (kind === 'uuid') return json({ kind, uuid: crypto.randomUUID() })
      return json({ kind: 'password', password: randB64(18, true) })
    }
    if (p === '/routing/templates' && method === 'GET') {
      return json(buildDemoRoutingOverview(state.nodes))
    }
    if (p === '/routing/templates' && method === 'POST') {
      return json(demoSaveRoutingTemplate(body as unknown as Schema['RoutingTemplate'], state.nodes))
    }
    if (method === 'POST' && /^\/routing\/templates\/[^/]+\/delete$/.test(p)) {
      const id = decodeURIComponent(p.split('/')[3])
      return json(demoDeleteRoutingTemplate(id, state.nodes))
    }
    if (method === 'GET' && /^\/routing\/templates\/[^/]+\/history$/.test(p)) {
      const id = decodeURIComponent(p.split('/')[3])
      return json(demoRoutingTemplateHistory(id))
    }
    if (method === 'POST' && /^\/routing\/templates\/[^/]+\/rollback$/.test(p)) {
      const id = decodeURIComponent(p.split('/')[3])
      return json(demoRollbackRoutingTemplate(id, String(body?.revision_id ?? ''), state.nodes))
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/routing-binding$/.test(p)) {
      const nodeId = decodeURIComponent(p.split('/')[2])
      return json(demoUpdateNodeRoutingBinding(nodeId, body as unknown as Schema['NodeRoutingBindingInput'], state.nodes))
    }
    if (p === '/routing/preview' && method === 'POST') {
      return json(demoPreviewRoutingSync((body ?? {}) as unknown as Schema['RoutingSyncInput'], state.nodes))
    }
    if (p === '/routing/sync' && method === 'POST') {
      return json(demoSyncRoutingTemplates((body ?? {}) as unknown as Schema['RoutingSyncInput'], state.nodes))
    }
    if (p === '/protocol-templates' && method === 'GET') {
      return json({ items: [...demoBuiltInTemplates, ...demoCustomTemplates] })
    }
    if (p === '/protocol-templates' && method === 'POST') {
      const item: Schema['ProtocolTemplate'] = {
        id: `tpl-${Date.now()}`,
        name: String(body?.name ?? '自定义模板'),
        category: (body?.category === 'outbound' ? 'outbound' : 'inbound'),
        protocol: String(body?.protocol ?? 'vless'),
        description: String(body?.description ?? ''),
        config: (body?.config as Record<string, unknown>) ?? {},
        built_in: false,
        created_at: new Date(now()).toISOString(),
      }
      demoCustomTemplates.unshift(item)
      const result: Schema['ProtocolTemplateSaveResponse'] = { item }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'DELETE' && /^\/protocol-templates\/[^/]+$/.test(p)) {
      const id = decodeURIComponent(p.split('/')[2])
      const idx = demoCustomTemplates.findIndex(t => t.id === id)
      if (idx < 0) return fail('NOT_FOUND', '指定的自定义模板不存在', 404)
      demoCustomTemplates.splice(idx, 1)
      return json({ id, deleted: true })
    }
    if (p.startsWith('/external-outbounds')) {
      const s = state as typeof state & { externalOutbounds?: Schema['ExternalOutboundItem'][] }
      s.externalOutbounds ??= [
        {
          id: 'ext_demo_hk_home',
          name: 'HK 家宽落地',
          tag: 'hk-home-socks',
          protocol: 'socks',
          server: '203.0.113.18',
          port: 1080,
          remark: '用于 AI 与流媒体解锁中转',
          last_probe_status: 'ok',
          last_probe_latency_ms: 19,
          last_probe_error: '',
          last_probe_at: new Date(now() - 120_000).toISOString(),
          created_at: new Date(now() - 86_400_000).toISOString(),
          updated_at: new Date(now() - 120_000).toISOString(),
        },
      ]
      const parseRawDemo = (raw: string): Schema['ExternalOutboundParseResponse'] => {
        const text = raw.trim()
        const lines = text.split(/\r?\n/).map(l => l.trim()).filter(Boolean)
        const items: Schema['ParsedOutboundItem'][] = []
        const skipped: { input: string; error: string }[] = []
        if (text.startsWith('{') || text.startsWith('[')) {
          try {
            const parsed = JSON.parse(text) as Record<string, unknown> | Record<string, unknown>[]
            const obs = Array.isArray(parsed) ? parsed : Array.isArray(parsed.outbounds) ? parsed.outbounds as Record<string, unknown>[] : [parsed]
            for (const o of obs) {
              const type = String(o.type ?? '').toLowerCase()
              const server = String(o.server ?? '')
              const port = Number(o.server_port ?? 0)
              if (!type || type === 'direct' || type === 'block') continue
              if (!server || !port) { skipped.push({ input: String(o.tag ?? type), error: '缺少 server 或 server_port' }); continue }
              const tag = String(o.tag ?? `${type}-${port}`).replace(/[^a-zA-Z0-9_-]/g, '-')
              items.push({ name: String(o.tag ?? tag), tag, protocol: type, server, port, outbound: { ...o, type, tag } })
            }
            return { source_type: 'sing-box', items, skipped }
          } catch { /* fall through */ }
        }
        for (const line of lines) {
          const m = line.match(/^(vless|vmess|trojan|ss|hysteria2|hy2|hysteria|tuic|anytls|socks5|socks|http|https):\/\/([^#\s]+)(?:#(.+))?$/i)
          if (!m) { skipped.push({ input: line.slice(0, 60), error: '未识别的节点格式' }); continue }
          const proto = m[1].toLowerCase() === 'hy2' ? 'hysteria2' : m[1].toLowerCase() === 'ss' ? 'shadowsocks' : m[1].toLowerCase() === 'socks5' ? 'socks' : m[1].toLowerCase()
          const hostPort = m[2].split('@').pop()?.split('?')[0] ?? 'example.com:443'
          const [server, portStr] = hostPort.split(':')
          const port = Number(portStr) || 443
          const name = m[3] ? decodeURIComponent(m[3]) : `${proto}-${server}`
          const tag = name.replace(/[^a-zA-Z0-9_-]/g, '-').replace(/^-+|-+$/g, '') || `${proto}-${port}`
          items.push({ name, tag, protocol: proto, server: server || 'example.com', port, outbound: { type: proto, tag, server: server || 'example.com', server_port: port } })
        }
        return { source_type: text.includes('proxies:') ? 'clash' : 'uri', items, skipped }
      }
      if (p === '/external-outbounds' && method === 'GET') {
        return json({ items: s.externalOutbounds, total: s.externalOutbounds.length } satisfies Schema['ExternalOutboundListResponse'])
      }
      if (p === '/external-outbounds/parse' && method === 'POST') {
        return json(parseRawDemo(String(body?.raw ?? '')))
      }
      if (p === '/external-outbounds' && method === 'POST') {
        const parsed = body?.raw ? parseRawDemo(String(body.raw)) : {
          source_type: 'manual',
          items: Array.isArray(body?.items) ? body.items as Schema['ParsedOutboundItem'][] : [],
          skipped: [],
        }
        const ts = new Date(now()).toISOString()
        const created: Schema['ExternalOutboundItem'][] = parsed.items.map((it, idx) => ({
          id: `ext_${Date.now()}_${idx}`,
          name: it.name || it.tag,
          tag: it.tag || `ext-${idx + 1}`,
          protocol: it.protocol || String(it.outbound?.type ?? 'socks'),
          server: it.server || String(it.outbound?.server ?? ''),
          port: Number(it.port || it.outbound?.server_port || 443),
          remark: String(body?.remark ?? ''),
          last_probe_status: '',
          last_probe_latency_ms: null,
          last_probe_error: '',
          last_probe_at: null,
          created_at: ts,
          updated_at: ts,
        }))
        s.externalOutbounds = [...created, ...s.externalOutbounds]
        const result: Schema['ExternalOutboundCreateResponse'] = { created, skipped: parsed.skipped, count: created.length }
        save(); return json(result)
      }
      if (p === '/external-outbounds/probe-all' && method === 'POST') {
        const ts = new Date(now()).toISOString()
        s.externalOutbounds = s.externalOutbounds.map(it => ({ ...it, last_probe_status: 'ok', last_probe_latency_ms: 24, last_probe_error: '', last_probe_at: ts }))
        save(); return json({ items: s.externalOutbounds, total: s.externalOutbounds.length })
      }
      const probeMatch = p.match(/^\/external-outbounds\/([^/]+)\/probe$/)
      if (probeMatch && method === 'POST') {
        const id = decodeURIComponent(probeMatch[1])
        const hit = s.externalOutbounds.find(x => x.id === id)
        if (!hit) return fail('NOT_FOUND', '外部节点不存在', 404)
        hit.last_probe_status = 'ok'; hit.last_probe_latency_ms = 22; hit.last_probe_error = ''; hit.last_probe_at = new Date(now()).toISOString()
        save(); return json(hit)
      }
      const pushMatch = p.match(/^\/external-outbounds\/([^/]+)\/push$/)
      if (pushMatch && method === 'POST') {
        const id = decodeURIComponent(pushMatch[1])
        const hit = s.externalOutbounds.find(x => x.id === id)
        if (!hit) return fail('NOT_FOUND', '外部节点不存在', 404)
        const nodeIds: string[] = Array.isArray(body?.node_ids) ? (body.node_ids as unknown[]).map(String) : []
        const tag = String(body?.tag ?? '').trim() || hit.tag
        return json({
          external_outbound_id: id,
          tag,
          submitted: nodeIds.map(nid => ({ node_id: nid, job_id: `job_demo_${nid}_${Date.now()}`, tag })),
          skipped: [],
        } satisfies Schema['ExternalOutboundPushResponse'])
      }
      const idMatch = p.match(/^\/external-outbounds\/([^/]+)$/)
      if (idMatch && method === 'PATCH') {
        const id = decodeURIComponent(idMatch[1])
        const hit = s.externalOutbounds.find(x => x.id === id)
        if (!hit) return fail('NOT_FOUND', '外部节点不存在', 404)
        if (typeof body?.name === 'string') hit.name = body.name
        if (typeof body?.tag === 'string') hit.tag = body.tag
        if (typeof body?.remark === 'string') hit.remark = body.remark
        hit.updated_at = new Date(now()).toISOString()
        save(); return json(hit)
      }
      if (idMatch && method === 'DELETE') {
        const id = decodeURIComponent(idMatch[1])
        s.externalOutbounds = s.externalOutbounds.filter(x => x.id !== id)
        save(); return json({ deleted: true, id })
      }
    }
    if (p === '/overview/costs' && method === 'GET') {
      const defaults: Record<string, { cost: number; currency: string; cycle: string; daysOffset: number }> = {
        'sg-01': { cost: 12.5, currency: 'USD', cycle: 'monthly', daysOffset: 5 },
        'jp-05': { cost: 24, currency: 'USD', cycle: 'quarterly', daysOffset: 14 },
        'us-01': { cost: 48, currency: 'USD', cycle: 'annual', daysOffset: 26 },
      }
      const todayMs = now()
      const items: Schema['FleetNodeCostItem'][] = []
      const currencyMap = new Map<string, { total: number; count: number }>()
      for (const n of state.nodes) {
        const def = defaults[n.id]
        const monthlyCost = n.billing.monthly_cost ?? def?.cost ?? 0
        const currency = n.billing.currency ?? def?.currency ?? 'USD'
        const cycle = n.billing.billing_cycle ?? def?.cycle ?? 'monthly'
        const div = cycle === 'quarterly' ? 3 : cycle === 'semiannual' ? 6 : cycle === 'annual' ? 12 : 1
        const monthlyEq = Math.round((monthlyCost / div) * 100) / 100
        const renewAt = n.billing.renew_at || (def ? new Date(todayMs + def.daysOffset * 86400_000).toISOString().slice(0, 10) : '')
        if (monthlyCost <= 0 && !renewAt) continue
        const usedGib = Math.round((Number(n.billing.used_bytes || '0') / (1024 ** 3)) * 100) / 100
        const costPerGib = monthlyEq > 0 && usedGib >= 0.01 ? Math.round((monthlyEq / usedGib) * 10000) / 10000 : 0
        const daysUntil = renewAt ? Math.round((new Date(renewAt + 'T00:00:00Z').getTime() - todayMs) / 86400_000) : undefined
        if (monthlyEq > 0 && n.enabled !== false) {
          const cur = currencyMap.get(currency) ?? { total: 0, count: 0 }
          cur.total = Math.round((cur.total + monthlyEq) * 100) / 100
          cur.count++
          currencyMap.set(currency, cur)
        }
        items.push({
          node_id: n.id, name: n.name, region: n.region, enabled: n.enabled !== false,
          monthly_cost: monthlyCost, monthly_equivalent_cost: monthlyEq, currency, billing_cycle: cycle,
          used_bytes: n.billing.used_bytes, used_gib: usedGib, cost_per_gib: costPerGib,
          renew_at: renewAt, auto_renew: n.billing.auto_renew ?? false, renew_remind_days: n.billing.renew_remind_days ?? 7,
          ...(daysUntil !== undefined ? { days_until_renew: daysUntil } : {}),
        })
      }
      const totals = [...currencyMap.entries()].map(([currency, v]) => ({ currency, monthly_total: v.total, node_count: v.count }))
      const upcoming = items.filter(i => typeof i.days_until_renew === 'number' && i.days_until_renew <= 30).sort((a, b) => (a.days_until_renew ?? 99) - (b.days_until_renew ?? 99))
      return json({ as_of: new Date(todayMs).toISOString(), has_configured: items.length > 0, totals_by_currency: totals, nodes: items, upcoming_renewals: upcoming } satisfies Schema['FleetCostSummary'])
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/route\/simulate$/.test(p)) {
      const nodeId = decodeURIComponent(p.split('/')[2])
      if (!state.nodes.some(n => n.id === nodeId)) return fail('NOT_FOUND', '节点不存在', 404)
      const domain = String(body?.domain ?? '').trim().toLowerCase()
      const ip = String(body?.ip ?? '').trim()
      const port = Number(body?.port ?? 0)
      if (!domain && !ip && !port) return fail('INVALID_REQUEST', '请至少输入域名、目标 IP 或端口之一', 422)
      const blocked = demoAuditPolicy.blocked_domains.includes(domain) ||
        demoAuditPolicy.blocked_domain_suffixes.some(s => domain === s || domain.endsWith('.' + s)) ||
        (demoAuditPolicy.block_smtp && [25, 465, 587].includes(port)) ||
        demoAuditPolicy.blocked_ports.includes(port)
      const res: Schema['RouteSimulateResult'] = blocked
        ? {
            node_id: nodeId, has_snapshot: true, matched: true, rule_index: 2,
            action: 'reject', outbound: '', outbound_type: 'reject', audit_blocked: true,
            reason: port && [25, 465, 587].includes(port) ? `port=${port}（全局防垃圾邮件审计策略）` : `domain=${domain || ip}（命中全局审计封禁）`,
            matched_rule: { action: 'reject', ...(domain ? { domain: [domain] } : { port: [port] }) },
            final_outbound: 'direct',
            trace: [
              { index: 1, action: 'sniff', outbound: '', matched: true, reason: '无条件匹配（继续向下）' },
              { index: 2, action: 'reject', outbound: '', matched: true, reason: '命中全局审计封禁规则' },
            ],
            warnings: [],
          }
        : {
            node_id: nodeId, has_snapshot: true, matched: false, rule_index: -1,
            action: 'route', outbound: 'direct', outbound_type: 'direct', audit_blocked: false,
            reason: '未命中拦截或定向规则，走默认出口 final=direct',
            matched_rule: null,
            final_outbound: 'direct',
            trace: [
              { index: 1, action: 'sniff', outbound: '', matched: true, reason: '无条件匹配（继续向下）' },
            ],
            warnings: [],
            ...(ip === '1.1.1.1' ? { ip_geo: { country_code: 'US', country: '美国', asn: 13335, as_org: 'Cloudflare, Inc.', is_anycast: true, source: 'maxmind' as const } } : {}),
          }
      return json(res)
    }
    if (method === 'GET' && /^\/nodes\/[^/]+\/logs$/.test(p)) {
      const nodeId = decodeURIComponent(p.split('/')[2])
      if (!state.nodes.some(n => n.id === nodeId)) return fail('NOT_FOUND', '节点不存在', 404)
      const level = (url.searchParams.get('level') ?? '').toLowerCase()
      const q = (url.searchParams.get('q') ?? '').toLowerCase()
      const limit = Math.min(500, Math.max(1, Number(url.searchParams.get('limit') ?? 200)))
      const tNow = now()
      const sample: Schema['NodeLogLine'][] = [
        { timestamp: new Date(tNow - 45_000).toISOString(), level: 'info', message: `inbound/anytls[anytls-in]: inbound connection from 198.51.100.24:53120` },
        { timestamp: new Date(tNow - 38_000).toISOString(), level: 'info', message: `router: [usr_demo] accepted tcp://api.openai.com:443 via outbound/direct` },
        { timestamp: new Date(tNow - 24_000).toISOString(), level: 'warn', message: `router: rejected tcp://tracker.example.invalid:6881 by audit rule #2 (action=reject)` },
        { timestamp: new Date(tNow - 12_000).toISOString(), level: 'info', message: `sbctlagent: heartbeat synced (active_connections=42, rss=46MiB)` },
        { timestamp: new Date(tNow - 4_000).toISOString(), level: 'error', message: `outbound/direct: dial tcp 203.0.113.99:443: i/o timeout` },
      ]
      const filtered = sample.filter(l => (!level || l.level === level) && (!q || l.message.toLowerCase().includes(q))).slice(-limit)
      return json({ node_id: nodeId, supported: true, message: '', lines: filtered, total: filtered.length, fetched_at: new Date(tNow).toISOString() } satisfies Schema['NodeLogsResult'])
    }
    if (method === 'GET' && /^\/nodes\/[^/]+\/metrics$/.test(p)) {
      const nodeId = decodeURIComponent(p.split('/')[2])
      if (!state.nodes.some(n => n.id === nodeId)) return fail('NOT_FOUND', '节点不存在', 404)
      const tNow = now()
      const history: Schema['HostMetricsSample'][] = Array.from({ length: 12 }, (_, idx) => {
        const ts = new Date(tNow - (11 - idx) * 60_000).toISOString()
        const cpu = Math.round((14 + (idx % 5) * 3.4) * 10) / 10
        const memPct = Math.round((38 + (idx % 4) * 1.5) * 10) / 10
        const memTotal = 2 * 1024 * 1024 * 1024
        const memUsed = Math.round(memTotal * memPct / 100)
        const diskTotal = 40 * 1024 * 1024 * 1024
        const diskUsed = Math.round(diskTotal * 0.34)
        return {
          sampled_at: ts, cpu_percent: cpu, load_avg_1: Math.round((0.28 + (idx % 3) * 0.08) * 100) / 100,
          mem_used_bytes: memUsed, mem_total_bytes: memTotal, mem_percent: memPct,
          disk_used_bytes: diskUsed, disk_total_bytes: diskTotal, disk_percent: 34.0,
          process_rss_bytes: (46 + (idx % 3) * 2) * 1024 * 1024,
          open_fds: 184 + idx * 3, fd_limit: 65536, goroutines: 96 + (idx % 6) * 4,
          uptime_sec: 86400 * 14 + idx * 60,
        }
      })
      const acme_status: Schema['NodeACMECertificateStatus'][] = [
        {
          inbound_tag: 'anytls-443',
          domains: [`${nodeId}.example.com`],
          data_directory: '/var/lib/sing-box/acme',
          status: 'valid',
          subject: `${nodeId}.example.com`,
          issuer: "Let's Encrypt E6",
          not_before: new Date(tNow - 24 * 86400_000).toISOString(),
          not_after: new Date(tNow + 66 * 86400_000).toISOString(),
          days_left: 66,
        },
      ]
      return json({ node_id: nodeId, supported: true, available: true, message: '', latest: history[history.length - 1], history, acme_status } satisfies Schema['NodeHostMetricsResult'])
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/config\/history\/\d+\/rollback$/.test(p)) {
      const parts = p.split('/')
      const nodeId = decodeURIComponent(parts[2])
      const historyId = Number(parts[5])
      const section = (String(body?.section ?? 'route') as Schema['ConfigHistoryRollbackResult']['section'])
      const result: Schema['ConfigHistoryRollbackResult'] = { node_id: nodeId, history_id: historyId, event_seq: historyId, section, job_id: `njob_rb_${Date.now()}` }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result, status: 202 }; save()
      return json(result, 202)
    }
    if (p === '/settings/ip-geo' && method === 'GET') {
      return json(demoIpGeoStatus())
    }
    if (p === '/settings/ip-geo/config' && method === 'POST') {
      const next = { ...demoIpGeoUpdater }
      if (body?.preset) next.preset = body.preset as Schema['IPGeoUpdaterConfig']['preset']
      if (body?.maxmind_edition) next.maxmind_edition = body.maxmind_edition as Schema['IPGeoUpdaterConfig']['maxmind_edition']
      if (typeof body?.maxmind_account_id === 'string') next.maxmind_account_id = body.maxmind_account_id
      if (body?.clear_maxmind_key) next.has_maxmind_license_key = false
      else if (typeof body?.maxmind_license_key === 'string' && body.maxmind_license_key) next.has_maxmind_license_key = true
      if (typeof body?.world_url === 'string') next.world_url = body.world_url
      if (typeof body?.asn_url === 'string') next.asn_url = body.asn_url
      if (typeof body?.china_ipv4_url === 'string') next.china_ipv4_url = body.china_ipv4_url
      if (typeof body?.china_ipv6_url === 'string') next.china_ipv6_url = body.china_ipv6_url
      if (body?.clear_auth_header) next.has_auth_header = false
      else if (typeof body?.auth_header === 'string' && body.auth_header) next.has_auth_header = true
      if (typeof body?.auto_update === 'boolean') next.auto_update = body.auto_update
      if (typeof body?.update_interval_days === 'number') next.update_interval_days = body.update_interval_days
      next.updated_at = new Date(now()).toISOString()
      demoIpGeoUpdater = next
      pushDemoAudit('admin', 'update_ip_geo_config', 'controller', `更新高精度离线 IP 库更新配置（preset=${next.preset}，演示模式）`)
      const result = demoIpGeoStatus()
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/ip-geo/update' && method === 'POST') {
      const ts = new Date(now()).toISOString()
      demoIpGeoReloadedAt = ts
      demoIpGeoUpdater = { ...demoIpGeoUpdater, last_update_at: ts, last_update_status: 'ok', last_update_error: '' }
      pushDemoAudit('admin', 'update_ip_geo_db', 'controller', '同步高精度离线 IP 库并热重载（演示模式）')
      const result: Schema['IPGeoUpdateResponse'] = {
        status: 'ok',
        results: [
          { slot: 'world', status: 'updated', database_type: 'GeoLite2-City', database_date: '2026-12-25', file_size_bytes: 50331648, message: '已更新 GeoLite2-City' },
          { slot: 'asn', status: 'updated', database_type: 'GeoLite2-ASN', database_date: '2026-12-25', file_size_bytes: 9122611, message: '已更新 GeoLite2-ASN' },
          { slot: 'china_ipv4', status: 'updated', database_type: 'IPDB-DualStack', database_date: '2026-12-23', file_size_bytes: 44040192, message: '已更新 IPDB-DualStack' },
        ],
        settings: demoIpGeoStatus(),
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/ip-geo/reload' && method === 'POST') {
      demoIpGeoReloadedAt = new Date(now()).toISOString()
      pushDemoAudit('admin', 'reload_ip_geo', 'controller', '热重载本地离线 IP 归属地数据库（演示模式）')
      const result = demoIpGeoStatus()
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/settings/ip-geo/lookup' && method === 'POST') {
      const rawIp = String(body?.ip ?? '').trim()
      if (!rawIp || (!/^(\d{1,3}\.){3}\d{1,3}$/.test(rawIp) && !rawIp.includes(':'))) {
        return fail('INVALID_REQUEST', '请输入有效的 IPv4 或 IPv6 地址', 422)
      }
      const family: 'ipv4' | 'ipv6' = rawIp.includes(':') ? 'ipv6' : 'ipv4'
      const isLoopback = rawIp.startsWith('127.') || rawIp === '::1'
      const isCgnat = /^100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\./.test(rawIp)
      const isPrivate = rawIp.startsWith('10.') || rawIp.startsWith('192.168.') || /^172\.(1[6-9]|2\d|3[01])\./.test(rawIp) || rawIp.toLowerCase().startsWith('fd') || rawIp.toLowerCase().startsWith('fc')
      const classification: Schema['IPGeoLookupResult']['classification'] = isLoopback ? 'loopback' : isCgnat ? 'cgnat' : isPrivate ? 'private' : 'public'
      const geo = classification === 'public' ? (demoGeoLookup(rawIp) ?? { source: 'maxmind', country_code: 'US', country: '美国', city: '旧金山', accuracy_radius_km: 20, database_date: '2026-12-01' }) : null
      const label = classification === 'loopback' ? '本机回环' : classification === 'cgnat' ? 'CGNAT / 虚拟内网' : classification === 'private' ? '私有内网' : geo ? [geo.country, geo.subdivision, geo.city].filter(Boolean).join(' · ') : ''
      const result: Schema['IPGeoLookupResult'] = { ip: rawIp, normalized_ip: rawIp, family, classification, geo, label }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/system/backup' && method === 'POST') {
      const ts = new Date(now()).toISOString().replace(/[-:]/g, '').replace(/\.\d+Z$/, 'Z')
      const name = `sbctl-${ts}-${String(state.backups?.length ?? 1).padStart(4, '0')}`
      const dir = `/data/backups/${name}`
      const keep = state.backupPolicy?.keep_count ?? 14
      const item: Schema['SystemBackupItem'] = { name, path: dir, created_at: new Date(now()).toISOString(), version: '0.30.0', incomplete: false, audit_sequence: 42 + (state.backups?.length ?? 0), size_bytes: 2_621_440 }
      state.backups = [item, ...(state.backups ?? [])].slice(0, keep)
      const result: Schema['SystemBackupResult'] = { directory: dir, created_at: item.created_at, backups: state.backups }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result, status: 201 }; save(); return json(result, 201)
    }
    if (p === '/overview') {
      const reporting = state.nodes.filter(n => n.live_fresh)
      const measured = reporting.filter(n => n.live_rate_valid !== false)
      const regions = [...new Set(state.nodes.map(n => n.region))].map(id => {
        const nodes = state.nodes.filter(n => n.region === id)
        const fresh = nodes.filter(n => n.live_fresh)
        const rates = fresh.filter(n => n.live_rate_valid !== false)
        return {
          id, name: nodes[0].location, node_count: nodes.length,
          online_count: nodes.filter(n => n.status === 'online').length,
          snapshot: {
            degraded_count: nodes.filter(n => n.status === 'degraded').length,
            offline_count: nodes.filter(n => n.status === 'offline').length,
            fresh_node_count: fresh.length, rate_node_count: rates.length,
            upload_bps: rates.reduce((s, n) => s + n.upload_bps, 0),
            download_bps: rates.reduce((s, n) => s + n.download_bps, 0),
            active_connections: fresh.reduce((s, n) => s + n.active_connections, 0),
          },
        }
      })
      return json({
        fresh_node_count: reporting.length, rate_node_count: measured.length,
        node_count: state.nodes.length, online_count: state.nodes.filter(n => n.status === 'online').length,
        degraded_count: state.nodes.filter(n => n.status === 'degraded').length, offline_count: state.nodes.filter(n => n.status === 'offline').length,
        user_count: state.users.filter(u => u.status !== 'disabled').length, pending_count: state.operations.filter(op => op.state !== 'completed').length,
        upload_bps: measured.reduce((s, n) => s + n.upload_bps, 0), download_bps: measured.reduce((s, n) => s + n.download_bps, 0),
        active_connections: reporting.reduce((s, n) => s + n.active_connections, 0), regions, operations: state.operations.slice(0, 3),
        alerts: state.alerts.filter(a => a.state === 'open'), as_of: new Date(now()).toISOString(),
      } satisfies Schema['Overview'])
    }
    if (p === '/traffic') { try { return json(demoTraffic(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
    if (p === '/traffic/history/summary' && method === 'GET') {
      const node = url.searchParams.get('node') ?? ''
      const before = url.searchParams.get('before') ?? ''
      const ratio = before ? 0.6 : 1
      const nodeCount = node ? (state.nodes.some(n => n.id === node) ? 1 : 0) : state.nodes.length
      const scale = state.nodes.length ? nodeCount / state.nodes.length : 0
      const connTotal = state.demoTrafficConnCount ?? 12_480
      return json({
        traffic_db_bytes: state.demoTrafficDbBytes ?? 4_718_592,
        connections_count: Math.round(connTotal * ratio * scale),
        history_days_count: Math.round(30 * nodeCount * ratio),
        history_hours_count: Math.round(720 * nodeCount * ratio),
        managed_usage_days_count: Math.round(90 * nodeCount * ratio),
        live_minutes_count: Math.round(10_080 * nodeCount * ratio),
        snapshots_count: nodeCount,
        before,
        node,
      } satisfies Schema['TrafficHistorySummary'])
    }
    if (p === '/traffic/history/purge' && method === 'POST') {
      const scopes = Array.isArray(body?.scopes) ? body.scopes.map(String) as Schema['TrafficHistoryPurgeScope'][] : []
      if (!scopes.length) return fail('INVALID_REQUEST', '请至少选择一项要清理的历史记录类型', 422)
      const node = String(body?.node ?? '').trim()
      const before = String(body?.before ?? '').trim()
      const ratio = before ? 0.6 : 1
      const targetNodes = node ? state.nodes.filter(n => n.id === node) : state.nodes
      const scale = state.nodes.length ? targetNodes.length / state.nodes.length : 0
      const beforeBytes = state.demoTrafficDbBytes ?? 4_718_592
      const prevConns = state.demoTrafficConnCount ?? 12_480
      const deletedConnections = scopes.includes('connections') ? Math.round(prevConns * ratio * scale) : 0
      const deletedHistoryDays = scopes.includes('trends') ? Math.round(30 * targetNodes.length * ratio) : 0
      const deletedHistoryHours = scopes.includes('trends') ? Math.round(720 * targetNodes.length * ratio) : 0
      const deletedManagedRows = scopes.includes('trends') ? Math.round(90 * targetNodes.length * ratio) : 0
      const deletedLiveMinutes = scopes.includes('live_minutes') ? Math.round(10_080 * targetNodes.length * ratio) : 0
      let resetLedgerNodes = 0
      if (scopes.includes('cumulative')) {
        for (const n of targetNodes) {
          n.inbounds = n.inbounds.filter(item => item.active).map(item => ({ ...item, upload_bytes: '0', download_bytes: '0' }))
          n.outbounds = n.outbounds.filter(item => item.active).map(item => ({ ...item, upload_bytes: '0', download_bytes: '0' }))
          n.local_users = n.local_users.filter(item => item.active).map(item => ({ ...item, upload_bytes: '0', download_bytes: '0' }))
          n.inbound_upload_bytes = '0'
          n.inbound_download_bytes = '0'
          n.outbound_upload_bytes = '0'
          n.outbound_download_bytes = '0'
          resetLedgerNodes++
        }
      }
      state.demoTrafficConnCount = Math.max(0, prevConns - deletedConnections)
      const reclaimed = deletedConnections * 260 + deletedHistoryHours * 512 + deletedLiveMinutes * 64
      const afterBytes = Math.max(262_144, beforeBytes - reclaimed)
      state.demoTrafficDbBytes = afterBytes
      pushDemoAudit('admin', 'purge_traffic_history', 'controller', `手动清理流量历史（演示模式：${scopes.join(',')}）`)
      save()
      return json({
        scopes,
        node,
        before,
        deleted_connections: deletedConnections,
        deleted_history_days: deletedHistoryDays,
        deleted_history_hours: deletedHistoryHours,
        deleted_managed_usage_rows: deletedManagedRows,
        deleted_live_minutes: deletedLiveMinutes,
        reset_ledger_nodes: resetLedgerNodes,
        traffic_db_bytes_before: beforeBytes,
        traffic_db_bytes_after: afterBytes,
        purged_at: new Date(now()).toISOString(),
      } satisfies Schema['TrafficHistoryPurgeResult'])
    }
    if (p === '/traffic/interface') {
      const node = state.nodes.find(n => n.id === url.searchParams.get('node'))
      return node ? json(demoHostInterface(node, url.searchParams.get('interface'), now())) : fail('NOT_FOUND', '节点不存在', 404)
    }
    if (p === '/traffic/live/minutes') { try { return json(demoTrafficMinutes(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '分钟回看范围无效。', 422) } }
    if (p === '/traffic/live') return json(demoTrafficLive(state, url.searchParams, now()))
    if (p === '/traffic/managed-users') { try { return json(demoManagedUserTraffic(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
    if (p === '/traffic/connections') { try { return json(demoTrafficConnections(state, url.searchParams, now())) } catch { return fail('DATE_RANGE_INVALID', '日期范围无效。', 422) } }
    if (p === '/groups' && method === 'GET') return json(state.groups)
    if (p === '/groups' && method === 'POST') {
      const id = String(body?.id ?? '').trim(), name = String(body?.name ?? '').trim()
      if (!/^[a-z][a-z0-9_-]{2,79}$/.test(id) || !name || !Array.isArray(body?.node_ids)) return fail('INVALID_REQUEST', '分组参数无效', 422)
      const nodeIDs = [...new Set<string>(body.node_ids)].sort()
      const missing = nodeIDs.find(nid => !state.nodes.some(n => n.id === nid))
      if (missing) return fail('NOT_FOUND', `节点不存在: ${missing}`, 404)
      const existing = state.groups.find(g => g.id === id)
      const oldSet = new Set(existing?.node_ids ?? [])
      if (existing) { existing.name = name; existing.node_ids = nodeIDs } else state.groups.push({ id, name, node_ids: nodeIDs })
      const changed = oldSet.size !== nodeIDs.length || nodeIDs.some(nid => !oldSet.has(nid))
      const opIDs: string[] = []
      if (changed) {
        for (const u of state.users.filter(u => u.status !== 'disabled' && u.group_ids.includes(id))) {
          const covered = [...new Set(state.groups.filter(g => u.group_ids.includes(g.id)).flatMap(g => g.node_ids))]
          state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = covered
          u.node_count = covered.length; u.revision++
          opIDs.push(`op-${crypto.randomUUID()}`)
        }
      }
      const result: Schema['SaveGroupResult'] = { id, name, node_ids: nodeIDs, reconciled_users: opIDs.length, operation_ids: opIDs }
      state.managementRequests ??= {}; if (key) state.managementRequests[key] = { signature, result }
      save(); return json(result)
    }
    if (/^\/groups\/[^/]+$/.test(p) && method === 'DELETE') {
      const id = p.split('/')[2]
      const g = state.groups.find(x => x.id === id)
      if (!g) return fail('NOT_FOUND', '分组不存在', 404)
      if (state.users.some(u => u.group_ids.includes(id))) return fail('GROUP_IN_USE', '分组仍存在用户授权', 409)
      const sole = g.node_ids.find(nid => state.groups.filter(x => x.id !== id && x.node_ids.includes(nid)).length === 0)
      if (sole) return fail('GROUP_IN_USE', `节点 ${sole} 仅归属于当前分组`, 409)
      state.groups = state.groups.filter(x => x.id !== id); save(); return json({ deleted: true, id } satisfies Schema['DeleteGroupResult'])
    }
    if (method === 'GET') {
      if (p === '/nodes') return json(paginate(state.nodes, f))
      if (/^\/nodes\/[^/]+\/billing\/history$/.test(p)) {
        const node = state.nodes.find(n => n.id === p.split('/')[2])
        if (!node) return fail('NOT_FOUND', '节点不存在', 404)
        const count = Math.min(12, Math.max(1, Number(url.searchParams.get('cycles') || 6)))
        const baseMonth = Date.parse(node.billing.cycle_from + 'T00:00:00Z')
        const cycles: Schema['NodeBillingView'][] = Array.from({ length: count }, (_, i) => {
          const dt = new Date(baseMonth)
          dt.setUTCMonth(dt.getUTCMonth() - i)
          const from = dt.toISOString().slice(0, 10)
          const end = new Date(Date.UTC(dt.getUTCFullYear(), dt.getUTCMonth() + 1, 0)).toISOString().slice(0, 10)
          const factor = i === 0 ? 100n : BigInt(Math.max(20, 95 - i * 12))
          const used = (BigInt(node.billing.used_bytes) * factor / 100n).toString()
          const quota = BigInt(node.billing.quota_bytes)
          const pct = quota > 0n ? Math.round(Number(BigInt(used) * 10000n / quota)) / 100 : 0
          return { ...node.billing, used_bytes: used, upload_bytes: (BigInt(used) / 4n).toString(), download_bytes: (BigInt(used) * 3n / 4n).toString(), interface_used_bytes: (BigInt(used) * 102n / 100n).toString(), used_percent: pct, cycle_from: from, cycle_to: end, auto_drained: i === 0 ? node.billing.auto_drained : false, state: quota === 0n ? 'unconfigured' : pct >= 100 ? 'exceeded' : pct >= node.billing.warn_percent ? 'warning' : 'normal' }
        })
        return json({ node_id: node.id, cycles } satisfies Schema['NodeBillingHistory'])
      }
      if (/^\/nodes\/[^/]+\/routes$/.test(p)) {
        const id = p.split('/')[2]
        if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
        return json({ node_id: id, routes: state.nodeRoutes?.[id] ?? [] } satisfies Schema['NodeRoutes'])
      }
      if (/^\/nodes\/[^/]+\/ledger$/.test(p)) {
        const id = p.split('/')[2]
        if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
        save(); return json(getOrInitLedger(id))
      }
      if (/^\/nodes\/[^/]+\/probe\/history$/.test(p)) {
        const id = p.split('/')[2]
        const node = state.nodes.find(n => n.id === id)
        if (!node) return fail('NOT_FOUND', '节点不存在', 404)
        state.nodeProbeHistory ??= {}
        if (!state.nodeProbeHistory[id]) {
          const baseLatency = node.region === 'hk' ? 28 : node.region === 'jp' ? 52 : node.region === 'sg' ? 46 : 138
          const tcpTotal = Math.max(1, (node.managed_endpoints ?? []).filter(e => e.protocol !== 'tuic' && e.protocol !== 'hysteria2').length)
          state.nodeProbeHistory[id] = Array.from({ length: 12 }, (_, idx) => {
            const offsetMs = (11 - idx) * 2 * 3600_000
            const offline = node.status === 'offline' && idx >= 10
            const jitter = ((idx * 7 + id.length * 3) % 19) - 8
            const min = offline ? null : Math.max(8, baseLatency + jitter)
            return {
              id: idx + 1,
              checked_at: new Date(now() - offsetMs).toISOString(),
              status: offline ? 'error' : 'ok',
              reachable_count: offline ? 0 : tcpTotal,
              total_tcp_count: tcpTotal,
              min_latency_ms: min,
            }
          })
        }
        return json({ node_id: id, items: state.nodeProbeHistory[id] } satisfies Schema['NodeProbeHistory'])
      }
      if (/^\/nodes\/[^/]+\/config\/history$/.test(p)) {
        const id = p.split('/')[2]
        const node = state.nodes.find(n => n.id === id)
        if (!node) return fail('NOT_FOUND', '节点不存在', 404)
        state.nodeConfigHistory ??= {}
        if (!state.nodeConfigHistory[id]) {
          state.nodeConfigHistory[id] = [
            {
              id: 2,
              event_seq: 2,
              semantic_hash: '2'.repeat(64),
              source: 'controller',
              state: 'synced',
              summary: '主控下发配置快照（事件 #2）',
              created_at: new Date(now() - 600_000).toISOString(),
              config: {
                log: { level: 'info', timestamp: true },
                dns: { servers: [{ type: 'local', tag: 'local' }] },
                route: { rules: [{ inbound: ['anytls-in', 'tuic-in'], action: 'sniff' }], final: 'direct' },
                inbounds: node.inbounds.map(i => ({ tag: i.tag, type: i.protocol, listen: '::', listen_port: i.port, users: [{ name: 'usr_demo', password: '••••••' }] })),
              },
            },
            {
              id: 1,
              event_seq: 1,
              semantic_hash: '1'.repeat(64),
              source: 'external',
              state: 'synced',
              summary: '检测到节点外部修改（事件 #1）',
              created_at: new Date(now() - 7200_000).toISOString(),
              config: {
                log: { level: 'warn', timestamp: true },
                dns: { servers: [{ type: 'local', tag: 'local' }] },
                route: { rules: [{ inbound: ['anytls-in'], action: 'sniff' }], final: 'direct' },
                inbounds: node.inbounds.slice(0, 1).map(i => ({ tag: i.tag, type: i.protocol, listen: '::', listen_port: i.port, users: [{ name: 'local_user', password: '••••••' }] })),
              },
            },
          ]
        }
        return json({ node_id: id, items: state.nodeConfigHistory[id] } satisfies Schema['NodeConfigHistory'])
      }
      if (/^\/users\/[^/]+\/subscription-access$/.test(p)) {
        const id = p.split('/')[2]
        if (!state.users.some(u => u.id === id)) return fail('NOT_FOUND', '用户不存在', 404)
        const isRisk = id === state.users[0]?.id
        const items: Schema['SubscriptionAccessItem'][] = isRisk
          ? [
            { at: new Date(now() - 120_000).toISOString(), ip: '198.51.100.18', ip_location: '香港 (HK)', user_agent: 'Clash-Verge/2.1.0', client_name: 'Clash Verge', format: 'clash.yaml', status: 'delivered' },
            { at: new Date(now() - 900_000).toISOString(), ip: '192.0.2.77', ip_location: '日本 · 东京 (JP)', user_agent: 'Shadowrocket/2.2.58', client_name: 'Shadowrocket', format: 'v2ray.txt', status: 'delivered' },
            { at: new Date(now() - 2400_000).toISOString(), ip: '203.0.113.88', ip_location: '新加坡 (SG)', user_agent: 'SFA/1.12.0 sing-box', client_name: 'sing-box', format: 'sing-box-profile.json', status: 'delivered' },
            { at: new Date(now() - 3600_000).toISOString(), ip: '203.0.113.42', ip_location: '美国 (US)', user_agent: 'TelegramBot (like TwitterBot)', client_name: 'Telegram Bot', format: 'adaptive', status: 'blocked_bot' },
          ]
          : [
            { at: new Date(now() - 120_000).toISOString(), ip: '198.51.100.18', ip_location: '香港 (HK)', user_agent: 'Mihomo/1.18.9', client_name: 'Mihomo', format: 'mihomo.yaml', status: 'delivered' },
            { at: new Date(now() - 3600_000).toISOString(), ip: '203.0.113.42', ip_location: '美国 (US)', user_agent: 'TelegramBot (like TwitterBot)', client_name: 'Telegram Bot', format: 'adaptive', status: 'blocked_bot' },
          ]
        return json({
          user_id: id,
          unique_ips_24h: isRisk ? 3 : 2,
          unique_locations_24h: isRisk ? 3 : 1,
          blocked_count: 1,
          leak_warning: isRisk,
          anomaly_reasons: isRisk ? ['24 小时内从 3 个不同地区拉取订阅'] : [],
          items,
        } satisfies Schema['SubscriptionAccessReport'])
      }
      if (p === '/users') {
        const nowMs = now()
        const sevenDaysMs = 7 * 24 * 3600 * 1000
        const groupID = url.searchParams.get('group_id') ?? ''
        const subState = url.searchParams.get('subscription_state') ?? ''
        const attention = url.searchParams.get('attention') ?? ''
        const matchesAttention = (u: Schema['User'], kind: string): boolean => {
          const expMs = u.expires_at ? Date.parse(u.expires_at) : NaN
          const hasExp = Number.isFinite(expMs)
          switch (kind) {
            case 'expiring_7d': return hasExp && expMs > nowMs && expMs <= nowMs + sevenDaysMs
            case 'expired': return hasExp && expMs <= nowMs
            case 'quota_warning': return u.quota_state === 'warning'
            case 'quota_exceeded': return u.quota_state === 'exceeded'
            case 'ip_exceeded': return (u.max_online_ips ?? 0) > 0 && (u.online_ip_count ?? 0) > (u.max_online_ips ?? 0)
            case 'unlimited': return !u.quota_limit_bytes || u.quota_limit_bytes === '0'
            case 'limited': return !!u.quota_limit_bytes && u.quota_limit_bytes !== '0'
            default: return true
          }
        }
        const archivedScoped = state.users.filter(u => f.archived === 'all' || u.archived === (f.archived === 'true'))
        const attention_counts: Schema['UserAttentionCounts'] = {
          expiring_7d: archivedScoped.filter(u => matchesAttention(u, 'expiring_7d')).length,
          expired: archivedScoped.filter(u => matchesAttention(u, 'expired')).length,
          quota_warning: archivedScoped.filter(u => matchesAttention(u, 'quota_warning')).length,
          quota_exceeded: archivedScoped.filter(u => matchesAttention(u, 'quota_exceeded')).length,
          ip_exceeded: archivedScoped.filter(u => matchesAttention(u, 'ip_exceeded')).length,
        }
        const filteredUsers = archivedScoped.filter(u => {
          if (groupID && !(u.group_ids ?? []).includes(groupID)) return false
          if (subState && u.subscription_state !== subState) return false
          if (attention && !matchesAttention(u, attention)) return false
          return true
        })
        return json({ ...paginate(filteredUsers, f), attention_counts })
      }
      if (/^\/users\/[^/]+\/audit$/.test(p)) return json(state.userAudits?.[p.split('/')[2]] ?? [])
      if (/^\/users\/[^/]+\/traffic$/.test(p)) {
        const uid = decodeURIComponent(p.split('/')[2])
        const user = state.users.find(u => u.id === uid)
        if (!user) return fail('NOT_FOUND', '用户不存在', 404)
        const gran = url.searchParams.get('granularity') === 'hour' ? 'hour' : 'day'
        const rawDays = Number(url.searchParams.get('days') || (gran === 'hour' ? 2 : 14))
        const days = Number.isFinite(rawDays) && rawDays >= 1 ? Math.min(gran === 'hour' ? 7 : 90, Math.trunc(rawDays)) : (gran === 'hour' ? 2 : 14)
        const node = url.searchParams.get('nodes') || url.searchParams.get('node') || undefined
        const from = url.searchParams.get('from') || undefined
        const to = url.searchParams.get('to') || undefined
        return json(buildDemoUserTrafficDetail(user, state.nodes, { granularity: gran, days, node, from, to }))
      }
      if (/^\/users\/[^/]+\/connections$/.test(p)) {
        const uid = decodeURIComponent(p.split('/')[2])
        const user = state.users.find(u => u.id === uid)
        if (!user) return fail('NOT_FOUND', '用户不存在', 404)
        return json(buildDemoUserConnectionsAudit(user, state.nodes, url.searchParams))
      }
      if (p === '/operations') return json(paginate(state.operations, { ...f, sort: 'created' }))
      if (p === '/alerts') return json(paginate(state.alerts, f))
      if (p.startsWith('/requests/')) { const result = state.requests[p.split('/')[2]]; return result ? json({ operation_id: result.operation_id }) : fail('NOT_FOUND', '没有找到该请求，可检查操作列表。', 404) }
      if (/^\/users\/[^/]+\/subscription\/publications$/.test(p)) {
        const user = state.users.find(u => u.id === p.split('/')[2])
        if (!user) return fail('NOT_FOUND', '用户订阅不存在', 404)
        const values = url.searchParams.getAll('revision')
        if (values.length > 1 || (values.length && !/^[1-9]\d*$/.test(values[0]))) return fail('INVALID_REQUEST', '发布版本必须是正整数', 422)
        const result = demoPublications(state, user, values.length ? Number(values[0]) : null)
        return result ? json(result) : fail('NOT_FOUND', '该用户没有此版本的发布明细', 404)
      }
      if (/^\/users\/[^/]+\/subscription$/.test(p)) { const u = state.users.find(u => u.id === p.split('/')[2]); return u ? json({ state: u.subscription_state, published_nodes: new Set(state.publications?.[u.id]?.at(-1)?.entries.map(e => e.node_id)).size, total_nodes: u.node_count }) : fail('NOT_FOUND', '用户不存在。', 404) }
      for (const [prefix, items] of [['nodes', state.nodes], ['users', state.users], ['operations', state.operations]] as const) {
        if (p.startsWith(`/${prefix}/`)) { const item = items.find(x => x.id === p.split('/')[2]); return item ? json(item) : fail('NOT_FOUND', '记录不存在。', 404) }
      }
    }
    if (method === 'POST' && p === '/users/delete') {
      if (!Array.isArray(body?.users) || body.users.length < 1 || body.users.length > 50 || new Set(body.users.map((u: Schema['UserVersion']) => u.id)).size !== body.users.length) return fail('INVALID_REQUEST', '每次请选择 1 至 50 位不同用户', 422)
      const users: Schema['User'][] = []
      for (const item of body.users as Schema['UserVersion'][]) {
        const user = state.users.find(u => u.id === item.id)
        if (!user) return fail('NOT_FOUND', '用户不存在', 404)
        if (user.metadata_version !== item.version || user.revision !== item.revision) return fail('STALE_REVISION', '用户状态或资料已变化，请刷新后重试', 409)
        if (!user.archived || user.status !== 'disabled' || user.subscription_state !== 'revoked' || state.operations.some(o => o.user_id === user.id && !['completed','superseded'].includes(o.state))) return fail('DELETE_NOT_READY', '仅可删除已归档且撤销完成的用户', 409)
        users.push(user)
      }
      for (const user of users) {
        state.users = state.users.filter(u => u.id !== user.id)
        delete state.publications?.[user.id]
        state.operations.forEach(o => { if (o.user_id === user.id) o.user_id = null })
        state.userAudits ??= {}; (state.userAudits[user.id] ??= []).unshift({ action: 'delete_user', summary: '删除已归档用户，保留历史', created_at: new Date(now()).toISOString() })
      }
      const result = { saved: true, count: users.length }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if(method==='POST' && (p==='/users/archive' || /^\/users\/[^/]+\/(metadata|subscription-reset|quota-reset)$/.test(p))) {
      let result:unknown
      const appendAudit=(id:string,action:string,summary:string)=>{state.userAudits??={};(state.userAudits[id]??=[]).unshift({action,summary,created_at:new Date(now()).toISOString()})}
      if(p==='/users/archive'){
        const users=body.users.map((item:Schema['UserVersion'])=>({item,user:state.users.find(u=>u.id===item.id)})) as {item:Schema['UserVersion'];user:Schema['User']|undefined}[]
        for(const {item,user} of users){if(!user || user.metadata_version!==item.version || user.revision!==item.revision)return fail('STALE_REVISION','用户状态已变化，请刷新后重试',409);if(body.archived && (user.status!=='disabled' || user.subscription_state!=='revoked' || state.operations.some(op=>op.user_id===user.id && !['completed','superseded'].includes(op.state))))return fail('ARCHIVE_NOT_READY','先完成用户禁用和所有节点撤销后归档',409)}
        for(const {user} of users){user!.archived=body.archived;user!.archived_at=body.archived?new Date(now()).toISOString():null;user!.metadata_version++;appendAudit(user!.id,body.archived?'archive_user':'restore_user','更新归档状态，保留身份和历史')}
        result={saved:true,count:users.length}
      } else {
        const user=state.users.find(u=>u.id===p.split('/')[2]);if(!user)return fail('NOT_FOUND','用户不存在',404)
        const tryAutoReenableDemoUser = (u: Schema['User'], reasonText: string): string | null => {
          if (u.status !== 'disabled' || u.archived) return null
          if (u.expires_at && Date.parse(u.expires_at) <= now()) return null
          if (u.quota_state === 'exceeded') return null
          const resolved = resolveDemoEndpoints(u.group_ids, u.direct_grants ?? [])
          if (!resolved.length) return null
          const targets = new Set(resolved.map(ep => ep.node_id))
          u.status = 'provisioning'; u.revision++; u.subscription_state = 'pending'; u.subscription_generation++
          delete state.linkRevisions?.[u.id]; delete state.authorizedNodes?.[u.id]
          u.active_endpoints = resolved; u.node_count = targets.size
          refreshDemoNodeCounts()
          const opId = `op-${crypto.randomUUID()}`
          state.operations.unshift({ id: opId, kind: 'enable_user', subject: u.display_name, user_id: u.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: state.nodes.filter(n => targets.has(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })), subscription_state: 'pending' })
          state.operationRevisions ??= {}; state.operationRevisions[opId] = u.revision
          recordPublication(u)
          appendAudit(u.id, 'enable_user', reasonText)
          return opId
        }
        if(p.endsWith('/metadata')){if(user.metadata_version!==body.version)return fail('STALE_REVISION','用户资料已变化，请重新打开编辑',409);user.display_name=body.display_name.trim();user.note=body.note;user.expires_at=body.expires_at||null;user.quota_limit_bytes=body.quota_limit_bytes||'0';if(typeof body.quota_reset_day==='number')user.quota_reset_day=body.quota_reset_day;if(typeof body.max_online_ips==='number')user.max_online_ips=body.max_online_ips;if(typeof body.ip_limit_action==='string')user.ip_limit_action=body.ip_limit_action as 'alert'|'disable';recomputeUserQuota(user);user.metadata_version++;const res:Schema['UserMetadataSaveResult']={saved:true,version:user.metadata_version};if(body.auto_reenable && user.status==='disabled'){const opId=tryAutoReenableDemoUser(user,'更新有效期或配额后自动重新启用');if(opId){res.reenabled=true;res.operation_id=opId}else{res.reenabled=false}}result=res;appendAudit(user.id,'edit_user','编辑用户名称、备注与配额有效期')}
        else if(p.endsWith('/quota-reset')){if(user.metadata_version!==body?.version)return fail('STALE_REVISION','用户资料已变化，请重新打开操作',409);if(!body?.reason?.trim())return fail('INVALID_REQUEST','请填写重置原因。',422);user.quota_upload_bytes='0';user.quota_download_bytes='0';recomputeUserQuota(user);user.metadata_version++;const res:Schema['QuotaResetResult']={saved:true,version:user.metadata_version,quota_used_bytes:'0'};if(body.auto_reenable && user.status==='disabled'){const opId=tryAutoReenableDemoUser(user,'重置已用流量后自动重新启用');if(opId){res.reenabled=true;res.operation_id=opId}else{res.reenabled=false}}result=res;appendAudit(user.id,'reset_user_quota',body.reason.trim())}
        else {if(user.revision!==body.revision || user.subscription_generation!==body.generation)return fail('STALE_REVISION','订阅已变化，请刷新',409);if(user.status!=='active' || user.subscription_state!=='published')return fail('NOT_READY','订阅未发布或用户已禁用',409);user.subscription_generation++;state.linkRevisions??={};state.linkRevisions[user.id]=(state.linkRevisions[user.id]??user.revision)+1;result={saved:true,generation:user.subscription_generation};appendAudit(user.id,'reset_subscription',body.reason);recordPublication(user)}
      }
      state.managementRequests??={};state.managementRequests[key!]={signature,result};save();return json(result)
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/ledger\/replace$/.test(p)) {
      const id = p.split('/')[2]
      if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
      const prev = String(body?.previous_ledger_id ?? ''), next = String(body?.ledger_id ?? '')
      if (!prev || !next || prev === next) return fail('LEDGER_REPLACEMENT_INVALID', '新旧账本身份无效', 422)
      const ledger = getOrInitLedger(id)
      if (!ledger.pending_replacement || ledger.pending_replacement.previous_ledger_id !== prev || ledger.pending_replacement.new_ledger_id !== next) {
        return fail('LEDGER_REPLACEMENT_INVALID', '缺少匹配的待替换账本', 409)
      }
      ledger.history.unshift({ ledger_id: prev, replaced_by: next, registered_at: new Date(now()).toISOString(), source_checksum: `sha256:${next.slice(0, 8)}` })
      ledger.current_ledger_id = next
      ledger.observation_error = null
      ledger.pending_replacement = null
      const result: Schema['ReplaceNodeLedgerResult'] = { node_id: id, previous_ledger_id: prev, ledger_id: next, replaced: true }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/tls-check$/.test(p)) {
      const id = p.split('/')[2]
      const node = state.nodes.find(n => n.id === id)
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      const checkedAt = new Date(now()).toISOString()
      const entries: Schema['NodeTLSCheckEntry'][] = node.inbounds.map((inb, idx) => (
        inb.protocol === 'tuic' || inb.protocol === 'hysteria2'
          ? { inbound_id: inb.inbound_id ?? `inb_${id}_${idx}`, tag: inb.tag, protocol: inb.protocol, server: node.public_host, port: inb.port, sni: node.public_host, status: 'udp_skipped', error: 'QUIC/UDP 入口跳过 TCP TLS 握手探测' }
          : { inbound_id: inb.inbound_id ?? `inb_${id}_${idx}`, tag: inb.tag, protocol: inb.protocol, server: node.public_host, port: inb.port, sni: node.public_host, status: 'ok', trusted: true, days_remaining: 68, not_after: new Date(now() + 68 * 86400_000).toISOString(), issuer: "Let's Encrypt R11" }
      ))
      const result: Schema['NodeTLSCheck'] = { node_id: id, checked_at: checkedAt, status: 'ok', entries }
      getOrInitLedger(id).tls_check = result
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/probe$/.test(p)) {
      const id = p.split('/')[2]
      const node = state.nodes.find(n => n.id === id)
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      const checkedAt = new Date(now()).toISOString()
      const eps = node.managed_endpoints ?? []
      const entries: Schema['NodeEndpointProbeEntry'][] = eps.map((ep, idx) => {
        if (ep.protocol === 'tuic' || ep.protocol === 'hysteria2') {
          return {
            inbound_id: ep.inbound_id,
            tag: ep.tag,
            protocol: ep.protocol,
            server: ep.server || node.public_host,
            port: ep.port,
            transport: 'udp',
            status: 'udp_skipped',
            reachable: false,
            latency_ms: null,
            error: 'UDP/QUIC 入口跳过 TCP 测速',
          }
        }
        const ok = node.status !== 'offline'
        return {
          inbound_id: ep.inbound_id,
          tag: ep.tag,
          protocol: ep.protocol,
          server: ep.server || node.public_host,
          port: ep.port,
          transport: 'tcp',
          status: ok ? 'ok' : 'error',
          reachable: ok,
          latency_ms: ok ? 24 + idx * 11 : null,
          ...(ok ? { tls_days_remaining: 68 } : { error: '连接超时（演示离线节点）' }),
        }
      })
      const tcpEntries = entries.filter(e => e.transport === 'tcp')
      const tcpOk = tcpEntries.filter(e => e.reachable).length
      const status: Schema['NodeEndpointProbe']['status'] =
        entries.length === 0 ? 'empty' : tcpEntries.length > 0 && tcpOk === 0 ? 'error' : tcpOk < tcpEntries.length ? 'degraded' : 'ok'
      const result: Schema['NodeEndpointProbe'] = { node_id: id, checked_at: checkedAt, status, entries }
      node.endpoint_probe = result
      const latencies = tcpEntries.map(e => e.latency_ms).filter((v): v is number => typeof v === 'number')
      state.nodeProbeHistory ??= {}
      const prevHist = state.nodeProbeHistory[id] ?? []
      state.nodeProbeHistory[id] = [
        ...prevHist,
        {
          id: (prevHist.at(-1)?.id ?? 0) + 1,
          checked_at: checkedAt,
          status,
          reachable_count: tcpOk,
          total_tcp_count: tcpEntries.length,
          min_latency_ms: latencies.length ? Math.min(...latencies) : null,
        },
      ].slice(-48)
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'POST' && p === '/users/batch') {
      const items = Array.isArray(body?.users) ? body.users : []
      const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids)] : []
      const directGrants = normalizeDemoEndpoints(body?.endpoints)
      if (items.length < 1 || items.length > 50 || groupIDs.length + directGrants.length < 1 || !groupIDs.every((id: string) => state.groups.some(g => g.id === id))) {
        return fail('INVALID_REQUEST', '请填写 1 至 50 位用户并选择有效节点组或节点协议。', 422)
      }
      const resolved = resolveDemoEndpoints(groupIDs, directGrants)
      const targetIDs = [...new Set(resolved.map(ep => ep.node_id))]
      if (!targetIDs.length) return fail('GRANT_EMPTY', '所选节点组或协议没有可管理入口。', 409)
      const createdAt = new Date(now()).toISOString()
      const createdIDs: string[] = []
      for (const raw of items as { display_name?: string; note?: string }[]) {
        const displayName = String(raw.display_name ?? '').trim()
        if (!displayName) return fail('INVALID_REQUEST', '批量创建中的用户名不能为空。', 422)
        const u: Schema['User'] = {
          ...state.users[0],
          metadata_version: 0, archived: false, archived_at: null,
          expires_at: body.expires_at || null,
          quota_limit_bytes: body.quota_limit_bytes || '0',
          quota_reset_day: typeof body.quota_reset_day === 'number' ? body.quota_reset_day : 0,
          quota_upload_bytes: '0', quota_download_bytes: '0', quota_used_bytes: '0', quota_used_percent: 0, quota_state: 'unconfigured',
          subscription_generation: 1, id: `usr-${crypto.randomUUID()}`,
          display_name: displayName, note: String(raw.note ?? ''),
          status: 'provisioning', revision: 1, group_ids: groupIDs, direct_grants: directGrants, active_endpoints: resolved,
          node_count: targetIDs.length, subscription_state: 'pending', created_at: createdAt,
          quality: { ...state.users[0].quality, started_at: createdAt, has_historical_gap: false, gap_count: 0 },
        }
        recomputeUserQuota(u)
        state.users.unshift(u)
        state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = targetIDs
        createdIDs.push(u.id)
        recordPublication(u)
      }
      refreshDemoNodeCounts()
      const opID = `op-${crypto.randomUUID()}`
      const op: Schema['Operation'] = {
        id: opID, kind: 'batch_create_users', subject: `批量创建 ${createdIDs.length} 位用户`, user_id: null,
        state: 'queued', created_at: createdAt,
        targets: state.nodes.filter(n => targetIDs.includes(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })),
        subscription_state: 'pending',
      }
      state.batchUserIds ??= {}; state.batchUserIds[opID] = createdIDs
      state.operations.unshift(op)
      const result: Schema['BatchCreateUsersResult'] = { operation_id: opID, user_ids: createdIDs, count: createdIDs.length }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result, status: 202 }
      state.requests[key!] = { signature, operation_id: opID }; save()
      return json(result, 202)
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/routes$/.test(p)) {
      const id = p.split('/')[2]
      if (!state.nodes.some(n => n.id === id)) return fail('NOT_FOUND', '节点不存在', 404)
      const rawRoutes: Schema['NodeRouteItem'][] = Array.isArray(body?.routes) ? body.routes : []
      for (const r of rawRoutes) {
        const label = String(r.route_label ?? '').trim()
        if ([...label].length > 60 || /[,;[\]=\r\n\0]/.test(label)) {
          return fail('INVALID_REQUEST', '自定义节点名称最多 60 字且不能包含 , ; [ ] = 或控制字符', 422)
        }
      }
      const routes: Schema['NodeRouteItem'][] = rawRoutes.filter((r: Schema['NodeRouteItem']) => r.route_label || r.server_override || r.port_override)
      state.nodeRoutes ??= {}; state.nodeRoutes[id] = routes
      const result: Schema['NodeRoutes'] = { node_id: id, routes }
      state.managementRequests ??= {}; if (key) state.managementRequests[key] = { signature, result }
      save(); return json(result)
    }
    if (p === '/alerts/ack-batch' && method === 'POST') {
      const ids = Array.isArray(body?.alert_ids) ? body.alert_ids as string[] : []
      const ackAll = body?.ack_all === true
      if (!ackAll && (ids.length < 1 || ids.length > 200)) return fail('INVALID_REQUEST', '请至少选择 1 条且不超过 200 条告警进行批量确认', 422)
      let acknowledged = 0
      for (const alert of state.alerts) {
        if (alert.state === 'open' && (ackAll || ids.includes(alert.id))) {
          alert.state = 'acknowledged'
          acknowledged++
        }
      }
      const result: Schema['AckAlertsBatchResult'] = { acknowledged }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/users/batch-metadata' && method === 'POST') {
      const userIDs = Array.isArray(body?.user_ids) ? [...new Set<string>(body.user_ids as string[])] : []
      const setExpires = body?.set_expires_at === true
      const setQuota = body?.set_quota_limit === true
      const setResetDay = body?.set_quota_reset_day === true
      if (userIDs.length < 1 || userIDs.length > 100 || (!setExpires && !setQuota && !setResetDay)) {
        return fail('INVALID_REQUEST', '批量修改参数无效', 422)
      }
      const targets = userIDs.map(id => state.users.find(u => u.id === id))
      if (targets.some(u => !u)) return fail('NOT_FOUND', '用户不存在', 404)
      const reenabledOps: string[] = []
      const autoReenable = body?.auto_reenable === true
      for (const u of targets as Schema['User'][]) {
        if (setExpires) u.expires_at = (body?.expires_at as string | null) ?? null
        if (setQuota) u.quota_limit_bytes = String(body?.quota_limit_bytes || '0')
        if (setResetDay) u.quota_reset_day = Number(body?.quota_reset_day ?? 0)
        u.metadata_version = (u.metadata_version ?? 0) + 1
        recomputeUserQuota(u)
        if (autoReenable && u.status === 'disabled' && !u.archived && (!u.expires_at || Date.parse(u.expires_at) > now()) && u.quota_state !== 'exceeded') {
          const resolved = resolveDemoEndpoints(u.group_ids, u.direct_grants ?? [])
          if (resolved.length > 0) {
            const targetNodes = new Set(resolved.map(ep => ep.node_id))
            u.status = 'provisioning'; u.revision++; u.subscription_state = 'pending'; u.subscription_generation++
            delete state.linkRevisions?.[u.id]; delete state.authorizedNodes?.[u.id]
            u.active_endpoints = resolved; u.node_count = targetNodes.size
            const opId = `op-${crypto.randomUUID()}`
            state.operations.unshift({ id: opId, kind: 'enable_user', subject: u.display_name, user_id: u.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: state.nodes.filter(n => targetNodes.has(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })), subscription_state: 'pending' })
            state.operationRevisions ??= {}; state.operationRevisions[opId] = u.revision
            recordPublication(u)
            reenabledOps.push(opId)
          }
        }
      }
      if (reenabledOps.length > 0) refreshDemoNodeCounts()
      const result: Schema['BatchUserMetadataResult'] = {
        updated: userIDs.length,
        user_ids: userIDs,
        ...(autoReenable ? { reenabled_count: reenabledOps.length, reenabled_operation_ids: reenabledOps } : {}),
      }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (p === '/users/batch-grants' && method === 'POST') {
      const userIDs = Array.isArray(body?.user_ids) ? [...new Set<string>(body.user_ids as string[])] : []
      const mode = String(body?.mode ?? '')
      const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids as string[])].sort() : []
      const endpoints = normalizeDemoEndpoints(body?.endpoints)
      if (userIDs.length < 1 || userIDs.length > 100 || !['add', 'remove', 'replace'].includes(mode) || groupIDs.length + endpoints.length < 1) {
        return fail('INVALID_REQUEST', '批量授权参数无效', 422)
      }
      const targets = userIDs.map(id => state.users.find(u => u.id === id))
      if (targets.some(u => !u)) return fail('NOT_FOUND', '用户不存在', 404)
      let updated = 0, unchanged = 0
      const skipped: Schema['BatchUserGrantsSkippedItem'][] = []
      const operation_ids: string[] = []
      for (const u of targets as Schema['User'][]) {
        if (u.archived || u.status === 'disabled') {
          skipped.push({ user_id: u.id, display_name: u.display_name, reason: '用户已禁用或已归档，未调整授权' })
          continue
        }
        const curGroups = [...(u.group_ids ?? [])].sort()
        const curDirect = normalizeDemoEndpoints(u.direct_grants)
        let nextGroups: string[]
        let nextDirect: Schema['EndpointGrant'][]
        if (mode === 'add') {
          nextGroups = [...new Set([...curGroups, ...groupIDs])].sort()
          nextDirect = normalizeDemoEndpoints([...curDirect, ...endpoints])
        } else if (mode === 'remove') {
          const rmGroups = new Set(groupIDs)
          nextGroups = curGroups.filter(g => !rmGroups.has(g))
          const rmWild = new Set(endpoints.filter(e => e.inbound_id === '*').map(e => e.node_id))
          const rmExact = new Set(endpoints.filter(e => e.inbound_id !== '*').map(e => `${e.node_id}\0${e.inbound_id}`))
          nextDirect = normalizeDemoEndpoints(curDirect.filter(e => !rmWild.has(e.node_id) && !rmExact.has(`${e.node_id}\0${e.inbound_id}`)))
          if (nextGroups.length === 0 && nextDirect.length === 0) {
            skipped.push({ user_id: u.id, display_name: u.display_name, reason: '移除后将无剩余可用授权，停止全部访问请改用禁用用户' })
            continue
          }
        } else {
          nextGroups = [...groupIDs]
          nextDirect = [...endpoints]
        }
        const same = JSON.stringify(curGroups) === JSON.stringify(nextGroups) && JSON.stringify(curDirect) === JSON.stringify(nextDirect)
        if (same) {
          unchanged++
          continue
        }
        const resolved = resolveDemoEndpoints(nextGroups, nextDirect)
        if (resolved.length === 0) {
          skipped.push({ user_id: u.id, display_name: u.display_name, reason: '目标授权范围内暂无可用代理入口' })
          continue
        }
        const uniqueNodes = [...new Set(resolved.map(ep => ep.node_id))]
        u.group_ids = nextGroups
        u.direct_grants = nextDirect
        u.active_endpoints = resolved
        u.node_count = uniqueNodes.length
        u.revision++
        state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = uniqueNodes
        const opId = `op-${crypto.randomUUID()}`
        state.operations.unshift({
          id: opId,
          kind: 'update_grants',
          subject: u.display_name,
          user_id: u.id,
          state: 'completed',
          created_at: new Date(now()).toISOString(),
          targets: state.nodes.filter(n => uniqueNodes.includes(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'verified', message: '演示批量授权生效' })),
          subscription_state: 'published',
        })
        recordPublication(u)
        operation_ids.push(opId)
        updated++
      }
      if (updated > 0) refreshDemoNodeCounts()
      const result: Schema['BatchUserGrantsResult'] = { updated, unchanged, skipped, operation_ids }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (/^\/alerts\/[^/]+\/ack$/.test(p)) { const alert = state.alerts.find(a => a.id === p.split('/')[2]); if (!alert) return fail('NOT_FOUND', '告警不存在。', 404); alert.state = 'acknowledged'; save(); return json(alert) }
    if (/^\/users\/[^/]+\/subscription-link$/.test(p)) {
      const u = state.users.find(u => u.id === p.split('/')[2])
      if (!u || u.subscription_state !== 'published') return fail('NOT_READY', '订阅尚未发布，当前不能交付。', 409)
      const revision = state.linkRevisions?.[u.id] ?? u.revision
      const base = `https://subscription.example.invalid/s/DEMO-NOT-A-SECRET-${u.id}-r${revision}`
      const naming = state.notifications?.subscription_naming ?? 'node_id'
      const pubEntries = state.publications?.[u.id]?.at(-1)?.entries ?? []
      const nodes: Schema['SubscriptionNodeURI'][] = pubEntries.map((entry, idx) => {
        const label = naming === 'node_name' ? `${entry.node_name} · ${entry.protocol.toUpperCase()}` : `${entry.node_id}-${entry.protocol.toUpperCase()}`
        const scheme = entry.protocol === 'shadowsocks' ? 'ss' : entry.protocol
        const uri = `${scheme}://DEMO-NOT-A-SECRET-${idx + 1}@${entry.server}:${entry.port}?sni=${encodeURIComponent(entry.sni || entry.server)}#${encodeURIComponent(label)}`
        return { name: label, protocol: entry.protocol, uri }
      })
      return json({
        url: `${base}/surge.conf`,
        adaptive_url: base,
        mihomo_url: `${base}/mihomo.yaml`,
        clash_url: `${base}/clash.yaml`,
        proxies_url: `${base}/proxies.yaml`,
        singbox_url: `${base}/sing-box.json`,
        singbox_profile_url: `${base}/sing-box-profile.json`,
        v2ray_url: `${base}/v2ray.txt`,
        portal_url: `${base}/portal`,
        nodes,
      } satisfies Schema['SubscriptionLink'])
    }
    if (method === 'POST' && /^\/users\/[^/]+\/subscription-preview$/.test(p)) {
      const u = state.users.find(x => x.id === p.split('/')[2])
      if (!u || u.subscription_state !== 'published') return fail('NOT_READY', '订阅尚未发布，当前不能预览。', 409)
      const fmt = (['clash.yaml', 'mihomo.yaml', 'sing-box-profile.json', 'sing-box.json', 'surge.conf', 'v2ray.txt', 'proxies.yaml'].includes(body?.format) ? body.format : 'clash.yaml') as NonNullable<Schema['SubscriptionPreviewInput']['format']>
      const rulePreset = state.notifications?.subscription_rule_preset ?? 'balanced'
      const redact = body?.redact !== false
      const pubEntries = state.publications?.[u.id]?.at(-1)?.entries ?? []
      const regionFilter = String(body?.region ?? '').trim().toLowerCase().split(',').map(s => s.trim()).filter(Boolean)
      const protoFilter = String(body?.protocol ?? '').trim().toLowerCase().split(',').map(s => s.trim()).filter(Boolean)
      const stackFilter = String(body?.stack ?? '').trim().toLowerCase()
      const qFilter = String(body?.q ?? '').trim().toLowerCase()
      const naming = state.notifications?.subscription_naming ?? 'node_id'
      const enriched = pubEntries.map((entry, idx) => {
        const node = state.nodes.find(n => n.id === entry.node_id)
        const name = naming === 'node_name' ? `${entry.node_name} · ${entry.protocol.toUpperCase()}` : `${entry.node_id}-${entry.protocol.toUpperCase()}`
        const stack = entry.server.includes(':') ? 'ipv6' : 'ipv4'
        return { ...entry, name, region: (node?.region ?? '').toLowerCase(), stack, idx }
      })
      const filtered = enriched.filter(e => {
        if (regionFilter.length && !regionFilter.includes(e.region)) return false
        if (protoFilter.length && !protoFilter.includes(e.protocol.toLowerCase())) return false
        if (stackFilter && stackFilter !== 'dual' && e.stack !== stackFilter) return false
        if (qFilter && !`${e.name} ${e.node_id} ${e.node_name} ${e.protocol} ${e.region}`.toLowerCase().includes(qFilter)) return false
        return true
      })
      const secretVal = redact ? '••••••' : 'DEMO-NOT-A-SECRET'
      const params = new URLSearchParams()
      if (regionFilter.length) params.set('region', regionFilter.join(','))
      if (protoFilter.length) params.set('protocol', protoFilter.join(','))
      if (stackFilter) params.set('stack', stackFilter)
      if (qFilter) params.set('q', qFilter)
      const queryString = params.size ? `?${params.toString()}` : ''
      const names = filtered.map(e => e.name)
      let content: string
      const customRulesRaw = (state.notifications?.subscription_custom_rules ?? '').split('\n').map(l => l.trim()).filter(l => l && !l.startsWith('#'))
      if (fmt === 'clash.yaml') {
        const proxyLines = filtered.map(e => `  - name: "${e.name}"\n    type: ${e.protocol === 'shadowsocks' ? 'ss' : e.protocol}\n    server: ${e.server}\n    port: ${e.port}\n    password: "${secretVal}"\n    sni: ${e.sni || e.server}`).join('\n')
        const customClash = customRulesRaw.map(r => `  - ${r.replace(/,PROXY\b/i, ',🚀 节点选择').replace(/,DIRECT\b/i, ',🎯 全球直连')}`).join('\n')
        const baseRuleLines = rulePreset === 'global'
          ? '  - MATCH,🚀 节点选择'
          : rulePreset === 'minimal'
            ? '  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n  - IP-CIDR,192.168.0.0/16,DIRECT,no-resolve\n  - MATCH,🚀 节点选择'
            : '  - DOMAIN-SUFFIX,local,DIRECT\n  - GEOIP,LAN,DIRECT,no-resolve\n  - GEOIP,CN,DIRECT,no-resolve\n  - MATCH,🚀 节点选择'
        const ruleLines = customClash ? `${customClash}\n${baseRuleLines}` : baseRuleLines
        content = `mixed-port: 7890\nallow-lan: false\nmode: rule\nlog-level: info\nproxies:\n${proxyLines || '  []'}\nproxy-groups:\n  - name: 🚀 节点选择\n    type: select\n    proxies:\n      - ♻️ 自动选择\n${names.map(n => `      - "${n}"`).join('\n')}\n  - name: ♻️ 自动选择\n    type: url-test\n    url: https://www.gstatic.com/generate_204\n    interval: 300\n    proxies:\n${names.map(n => `      - "${n}"`).join('\n')}\nrules:\n${ruleLines}\n`
      } else if (fmt === 'sing-box-profile.json') {
        const outbounds = [
          { type: 'selector', tag: 'proxy', outbounds: ['auto', ...names, 'direct'] },
          { type: 'urltest', tag: 'auto', outbounds: names, url: 'https://www.gstatic.com/generate_204', interval: '5m' },
          ...filtered.map(e => ({ type: e.protocol, tag: e.name, server: e.server, server_port: e.port, password: secretVal })),
          { type: 'direct', tag: 'direct' },
        ]
        content = JSON.stringify({ log: { level: 'info' }, dns: { servers: [{ type: 'https', tag: 'remote', server: '1.1.1.1' }] }, inbounds: [{ type: 'mixed', tag: 'mixed-in', listen: '127.0.0.1', listen_port: 7890 }], outbounds, route: { final: 'proxy', rules: rulePreset === 'global' ? [] : [{ ip_is_private: true, outbound: 'direct' }] } }, null, 2)
      } else if (fmt === 'sing-box.json') {
        content = JSON.stringify({ outbounds: filtered.map(e => ({ type: e.protocol, tag: e.name, server: e.server, server_port: e.port, password: secretVal })) }, null, 2)
      } else if (fmt === 'mihomo.yaml' || fmt === 'proxies.yaml') {
        content = `proxies:\n${filtered.map(e => `  - name: "${e.name}"\n    type: ${e.protocol === 'shadowsocks' ? 'ss' : e.protocol}\n    server: ${e.server}\n    port: ${e.port}\n    password: "${secretVal}"`).join('\n')}\n`
      } else if (fmt === 'surge.conf') {
        content = filtered.map(e => `${e.name} = ${e.protocol}, ${e.server}, ${e.port}, password=${secretVal}, sni=${e.sni || e.server}`).join('\n') + '\n'
      } else {
        content = filtered.map(e => `${e.protocol === 'shadowsocks' ? 'ss' : e.protocol}://${secretVal}@${e.server}:${e.port}#${encodeURIComponent(e.name)}`).join('\n') + '\n'
      }
      return json({
        user_id: u.id,
        format: fmt,
        node_count: filtered.length,
        total_node_count: enriched.length,
        regions: [...new Set(enriched.map(e => e.region).filter(Boolean))].sort(),
        protocols: [...new Set(enriched.map(e => e.protocol.toLowerCase()).filter(Boolean))].sort(),
        query_string: queryString,
        redacted: redact,
        syntax_ok: filtered.length > 0,
        content: filtered.length > 0 ? content : '# 当前筛选条件未匹配任何可用节点\n',
      } satisfies Schema['SubscriptionPreview'])
    }
    if (method === 'POST' && /^\/nodes\/[^/]+\/inbounds\/[^/]+\/users$/.test(p)) {
      const parts = p.split('/')
      const nodeId = parts[2], inboundId = parts[4]
      const node = state.nodes.find(n => n.id === nodeId)
      if (!node) return fail('NOT_FOUND', '节点不存在', 404)
      if (node.enabled === false) return fail('NODE_DISABLED', '节点已暂停，请先恢复启用再管理协议用户', 409)
      const targetEp = (node.managed_endpoints ?? []).find(ep => ep.inbound_id === inboundId && !ep.retiring)
      if (!targetEp) return fail('INBOUND_NOT_GRANTABLE', '该协议入口暂不可授权、不存在或正在退役', 409)
      const addIDs = [...new Set<string>(Array.isArray(body?.add_user_ids) ? body.add_user_ids : [])]
      const removeIDs = [...new Set<string>(Array.isArray(body?.remove_user_ids) ? body.remove_user_ids : [])]
      if (addIDs.length + removeIDs.length < 1) return fail('INVALID_REQUEST', '请至少选择一位需要添加或移除的用户', 422)
      const opIDs: string[] = []
      let addedUsers = 0, removedUsers = 0
      for (const uid of addIDs) {
        const u = state.users.find(x => x.id === uid)
        if (!u) return fail('NOT_FOUND', `用户不存在: ${uid}`, 404)
        if (u.archived) return fail('USER_ARCHIVED', `用户已归档: ${u.display_name}`, 409)
        if (u.status === 'disabled') return fail('USER_DISABLED', `用户已禁用: ${u.display_name}`, 409)
        const dg = normalizeDemoEndpoints([...(u.direct_grants ?? []), { node_id: nodeId, inbound_id: inboundId }])
        u.direct_grants = dg
        const had = (u.active_endpoints ?? []).some(ep => ep.node_id === nodeId && ep.inbound_id === inboundId)
        if (!had) {
          u.active_endpoints = resolveDemoEndpoints(u.group_ids, u.direct_grants)
          const uniqueNodes = [...new Set(u.active_endpoints.map(e => e.node_id))]
          state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = uniqueNodes
          u.node_count = uniqueNodes.length
          u.revision++
          u.status = 'provisioning'
          u.subscription_state = 'pending'
          const opId = `op-${crypto.randomUUID()}`
          opIDs.push(opId)
          state.operations.unshift({ id: opId, kind: 'update_grants', subject: u.display_name, user_id: u.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: [{ node_id: node.id, name: node.name, state: 'queued', message: '等待应用授权' }], subscription_state: 'pending' })
          state.operationRevisions ??= {}; state.operationRevisions[opId] = u.revision
          recordPublication(u)
          addedUsers++
        }
      }
      for (const uid of removeIDs) {
        const u = state.users.find(x => x.id === uid)
        if (!u) return fail('NOT_FOUND', `用户不存在: ${uid}`, 404)
        const coveringGroups = state.groups.filter(g => u.group_ids.includes(g.id) && g.node_ids.includes(nodeId))
        const hasWildcard = (u.direct_grants ?? []).some(d => d.node_id === nodeId && d.inbound_id === '*')
        if (coveringGroups.length > 0 || hasWildcard) {
          const expanded = resolveDemoEndpoints(coveringGroups.map(g => g.id), hasWildcard ? [{ node_id: nodeId, inbound_id: '*' }] : [])
            .filter(ep => !(ep.node_id === nodeId && ep.inbound_id === inboundId))
            .map(ep => ({ node_id: ep.node_id, inbound_id: ep.inbound_id }))
          u.group_ids = u.group_ids.filter(gid => !coveringGroups.some(cg => cg.id === gid))
          u.direct_grants = normalizeDemoEndpoints([
            ...(u.direct_grants ?? []).filter(d => !(d.node_id === nodeId && d.inbound_id === '*')),
            ...expanded,
          ])
        }
        u.direct_grants = (u.direct_grants ?? []).filter(d => !(d.node_id === nodeId && d.inbound_id === inboundId))
        const had = (u.active_endpoints ?? []).some(ep => ep.node_id === nodeId && ep.inbound_id === inboundId)
        if (had) {
          u.active_endpoints = resolveDemoEndpoints(u.group_ids, u.direct_grants)
          const uniqueNodes = [...new Set(u.active_endpoints.map(e => e.node_id))]
          state.authorizedNodes ??= {}; state.authorizedNodes[u.id] = uniqueNodes
          u.node_count = uniqueNodes.length
          u.revision++
          if (u.status !== 'disabled') {
            u.status = 'provisioning'
            u.subscription_state = uniqueNodes.length ? 'pending' : 'revoked'
          }
          const opId = `op-${crypto.randomUUID()}`
          opIDs.push(opId)
          state.operations.unshift({ id: opId, kind: 'update_grants', subject: u.display_name, user_id: u.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: [{ node_id: node.id, name: node.name, state: 'queued', message: '等待撤销该协议入口权限' }], subscription_state: u.subscription_state })
          state.operationRevisions ??= {}; state.operationRevisions[opId] = u.revision
          recordPublication(u)
          removedUsers++
        }
      }
      refreshDemoNodeCounts()
      const result: Schema['UpdateInboundUsersResult'] = { node_id: nodeId, inbound_id: inboundId, added_users: addedUsers, removed_users: removedUsers, operation_ids: opIDs }
      state.managementRequests ??= {}; state.managementRequests[key!] = { signature, result }; save(); return json(result)
    }
    if (method === 'POST' && /^\/users\/[^/]+\/grants(?:\/preview)?$/.test(p)) {
      const user = state.users.find(u => u.id === p.split('/')[2])
      if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
      if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
      if (user.status === 'disabled') return fail('USER_DISABLED', '请先重新启用用户，再调整授权。', 409)
      const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids)].sort() : []
      const directGrants = normalizeDemoEndpoints(body?.endpoints)
      if (groupIDs.length + directGrants.length < 1 || !groupIDs.every((id: string) => state.groups.some(g => g.id === id))) return fail('INVALID_REQUEST', '请选择有效节点组或节点协议。', 422)
      const wantedEps = resolveDemoEndpoints(groupIDs, directGrants)
      if (!wantedEps.length) return fail('GRANT_EMPTY', '所选节点组或协议没有可管理入口。')
      const wantedKeySet = new Set(wantedEps.map(ep => `${ep.node_id}/${ep.inbound_id}`))
      const currentEps = user.active_endpoints ?? resolveDemoEndpoints(user.group_ids, user.direct_grants ?? [])
      const currentKeySet = new Set(currentEps.map(ep => `${ep.node_id}/${ep.inbound_id}`))
      const currentNodeSet = new Set(state.authorizedNodes?.[user.id] ?? currentEps.map(ep => ep.node_id))
      const wantedNodeSet = new Set(wantedEps.map(ep => ep.node_id))
      const pendingNodes = new Set(state.operations.filter(op => op.user_id === user.id && !['completed', 'superseded'].includes(op.state)).flatMap(op => op.targets.filter(t => t.state !== 'verified').map(t => t.node_id)))
      const toSummary = (ep: Schema['UserActiveEndpoint']): Schema['GrantEndpointSummary'] => ({ node_id: ep.node_id, node_name: ep.node_name, inbound_id: ep.inbound_id, tag: ep.tag, protocol: ep.protocol, port: ep.port })
      const added_endpoints = wantedEps.filter(ep => !currentKeySet.has(`${ep.node_id}/${ep.inbound_id}`)).map(toSummary)
      const retained_endpoints = wantedEps.filter(ep => currentKeySet.has(`${ep.node_id}/${ep.inbound_id}`)).map(toSummary)
      const removed_endpoints = currentEps.filter(ep => !wantedKeySet.has(`${ep.node_id}/${ep.inbound_id}`)).map(toSummary)
      const addedNodeSet = new Set(added_endpoints.map(e => e.node_id))
      const retainedNodeSet = new Set(retained_endpoints.map(e => e.node_id))
      const removedNodeSet = new Set(removed_endpoints.map(e => e.node_id))
      const nodes = state.nodes.map(n => ({ id: n.id, name: n.name })).sort((a, b) => a.id.localeCompare(b.id))
      const added = nodes.filter(n => addedNodeSet.has(n.id))
      const retained = nodes.filter(n => !addedNodeSet.has(n.id) && retainedNodeSet.has(n.id))
      const removed = nodes.filter(n => removedNodeSet.has(n.id) || (!wantedNodeSet.has(n.id) && (currentNodeSet.has(n.id) || pendingNodes.has(n.id))))
      const changed = JSON.stringify([...user.group_ids].sort()) !== JSON.stringify(groupIDs) || JSON.stringify(user.direct_grants ?? []) !== JSON.stringify(directGrants) || added.length + removed.length + added_endpoints.length + removed_endpoints.length > 0
      const unsigned = { revision: user.revision, group_ids: groupIDs, endpoints: directGrants, added, retained, removed, added_endpoints, retained_endpoints, removed_endpoints, changed }
      const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(JSON.stringify({ user_id: user.id, ...unsigned })))
      const preview = { ...unsigned, preview_hash: [...new Uint8Array(hash)].map(v => v.toString(16).padStart(2, '0')).join('') } satisfies Schema['GrantPreview']
      if (p.endsWith('/preview')) return json(preview)
      if (!body.reason?.trim()) return fail('INVALID_REQUEST', '请填写调整原因。', 422)
      if (body.preview_hash !== preview.preview_hash) return fail('GRANT_PREVIEW_CHANGED', '节点组或授权状态已变化，请重新预览并确认。', 409)
      if (!changed) return fail('GRANT_UNCHANGED', '授权范围没有变化。', 409)
      state.linkRevisions ??= {}; state.linkRevisions[user.id] ??= user.revision
      user.group_ids = groupIDs; user.direct_grants = directGrants; user.active_endpoints = wantedEps; user.node_count = wantedNodeSet.size; user.revision++; user.status = 'provisioning'; user.subscription_state = 'pending'
      state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = [...wantedNodeSet]
      refreshDemoNodeCounts()
      const seenTargets = new Set<string>()
      const opTargets = [...removed, ...added, ...retained].filter(n => { if (seenTargets.has(n.id)) return false; seenTargets.add(n.id); return true }).map(n => ({ node_id: n.id, name: n.name, state: 'queued' as const, message: removed.some(r => r.id === n.id) ? '等待撤销访问权限' : '等待应用授权' }))
      const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: 'update_grants', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: opTargets, subscription_state: 'pending' }
      state.operationRevisions ??= {}; state.operationRevisions[op.id] = user.revision
      state.operations.unshift(op); recordPublication(user); state.requests[key!] = { signature, operation_id: op.id }; save()
      return json({ operation_id: op.id }, 202)
    }
    if (method === 'POST' && /^\/users\/[^/]+\/rotate-credentials$/.test(p)) {
      const user = state.users.find(u => u.id === p.split('/')[2])
      if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
      if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
      if (user.archived) return fail('USER_ARCHIVED', '请先恢复归档用户，再轮换凭证。', 409)
      if (user.status === 'disabled') return fail('USER_DISABLED', '已禁用用户请使用重新启用。', 409)
      if (!body?.reason?.trim()) return fail('INVALID_REQUEST', '请填写轮换原因。', 422)
      const resetSub = body.reset_subscription !== false
      const targetSet = new Set(state.groups.filter(g => user.group_ids.includes(g.id)).flatMap(g => g.node_ids))
      const targetNodes = state.nodes.filter(n => targetSet.has(n.id) && n.enabled !== false)
      if (!targetNodes.length) return fail('GRANT_EMPTY', '所选节点组没有可用的启用节点。', 409)
      if (resetSub) {
        user.subscription_generation++
        state.linkRevisions ??= {}
        state.linkRevisions[user.id] = (state.linkRevisions[user.id] ?? user.revision) + 1
      }
      user.status = 'provisioning'; user.revision++; user.subscription_state = 'pending'; user.node_count = targetNodes.length
      state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = targetNodes.map(n => n.id)
      const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: 'rotate_credentials', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: targetNodes.map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '等待轮换节点凭证' })), subscription_state: 'pending' }
      state.operationRevisions ??= {}; state.operationRevisions[op.id] = user.revision
      state.operations.unshift(op); recordPublication(user)
      state.userAudits ??= {}; (state.userAudits[user.id] ??= []).unshift({ action: 'rotate_credentials', summary: body.reason.trim(), created_at: new Date(now()).toISOString() })
      state.requests[key!] = { signature, operation_id: op.id }; save()
      return json({ operation_id: op.id }, 202)
    }
    let user: Schema['User'] | undefined
    const isCreate = p === '/users' && method === 'POST', isDisable = /^\/users\/[^/]+\/disable$/.test(p) && method === 'POST', isEnable = /^\/users\/[^/]+\/enable$/.test(p) && method === 'POST'
    if (isCreate) {
      const groupIDs = Array.isArray(body?.group_ids) ? [...new Set<string>(body.group_ids)] : []
      const directGrants = normalizeDemoEndpoints(body?.endpoints)
      if (!body?.display_name?.trim() || groupIDs.length + directGrants.length < 1 || !groupIDs.every((id: string) => state.groups.some(g => g.id === id))) return fail('VALIDATION_ERROR', '请填写名称并选择有效节点组或节点协议。')
      const resolved = resolveDemoEndpoints(groupIDs, directGrants)
      if (!resolved.length) return fail('GRANT_EMPTY', '所选节点组或协议没有可用入口。', 409)
      const targets = new Set(resolved.map(ep => ep.node_id))
      user = { ...state.users[0], metadata_version:0,archived:false,archived_at:null,expires_at:body.expires_at||null,quota_limit_bytes:body.quota_limit_bytes||'0',quota_reset_day:typeof body.quota_reset_day==='number'?body.quota_reset_day:0,quota_upload_bytes:'0',quota_download_bytes:'0',quota_used_bytes:'0',quota_used_percent:0,quota_state:'unconfigured',subscription_generation:1,id: `usr-${crypto.randomUUID()}`, display_name: body.display_name.trim(), note: body.note ?? '', status: 'provisioning', revision: 1, group_ids: groupIDs, direct_grants: directGrants, active_endpoints: resolved, node_count: targets.size, subscription_state: 'pending', created_at: new Date(now()).toISOString(), quality: { ...state.users[0].quality, started_at: new Date(now()).toISOString(), has_historical_gap: false, gap_count: 0 } }
      recomputeUserQuota(user)
      state.users.unshift(user)
      state.authorizedNodes ??= {}; state.authorizedNodes[user.id] = [...targets]
      refreshDemoNodeCounts()
    } else if (isDisable || isEnable) {
      user = state.users.find(u => u.id === p.split('/')[2]); if (!user) return fail('NOT_FOUND', '用户不存在。', 404)
      if (user.revision !== body?.revision) return fail('STALE_REVISION', '用户状态已变化，请刷新后重试。', 409)
      if (!body?.reason?.trim()) return fail('INVALID_REQUEST', '请填写变更原因。', 422)
      if(isEnable && user.archived)return fail('USER_ARCHIVED','请先恢复归档用户',409)
      if(isEnable && user.expires_at && Date.parse(user.expires_at)<=now())return fail('USER_EXPIRED','用户有效期已届满，请先修改或清空到期时间再重新启用',409)
      if(isEnable && user.quota_state === 'exceeded')return fail('USER_QUOTA_EXCEEDED','用户流量配额已用尽，请先重置已用流量或提高配额上限后再重新启用',409)
      if (isEnable && user.status !== 'disabled') return fail('NOT_DISABLED', '只能重新启用已禁用的用户。', 409)
      if (isDisable && user.status === 'disabled') return fail('ALREADY_DISABLED', '用户已经禁用。', 409)
      user.status = isEnable ? 'provisioning' : 'disabled'; user.revision++; user.subscription_state = isEnable ? 'pending' : 'revoke_pending'
      if (isDisable) { user.active_endpoints = [] }
      if (isEnable) { user.subscription_generation++; delete state.linkRevisions?.[user.id]; delete state.authorizedNodes?.[user.id]; user.active_endpoints = resolveDemoEndpoints(user.group_ids, user.direct_grants ?? []) }
      refreshDemoNodeCounts()
    }
    if (user && key) {
      const resolved = isDisable ? resolveDemoEndpoints(user.group_ids, user.direct_grants ?? []) : (user.active_endpoints ?? resolveDemoEndpoints(user.group_ids, user.direct_grants ?? []))
      const targets = new Set(resolved.map(ep => ep.node_id))
      const op: Schema['Operation'] = { id: `op-${crypto.randomUUID()}`, kind: isCreate ? 'create_user' : isEnable ? 'enable_user' : 'disable_user', subject: user.display_name, user_id: user.id, state: 'queued', created_at: new Date(now()).toISOString(), targets: state.nodes.filter(n => targets.has(n.id)).map(n => ({ node_id: n.id, name: n.name, state: 'queued', message: '已接收，等待执行' })), subscription_state: user.subscription_state }
      user.node_count = isDisable ? 0 : targets.size
      state.operationRevisions ??= {}
      state.operationRevisions[op.id] = user.revision
      state.operations.unshift(op); recordPublication(user); state.requests[key] = { signature, operation_id: op.id }; save(); return json({ operation_id: op.id }, 202)
    }
    return fail('NOT_FOUND', '此演示接口尚未提供。', 404)
  }
}
let service: ReturnType<typeof createDemoService> | undefined
export async function demoFetch(request: Request) {
  service ??= createDemoService(sessionStorage)
  await new Promise(resolve => setTimeout(resolve, 160))
  if (request.signal.aborted) throw new DOMException('Aborted', 'AbortError')
  return service(request)
}
