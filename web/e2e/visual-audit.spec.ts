import { expect, test, type Page } from '@playwright/test'

// Override config-level reducedMotion so persistent looping CSS animations are genuinely audited.
test.use({ reducedMotion: 'no-preference' })

type FixtureState = {
  tick: number
  overviewCalls: number
  nodesCalls: number
}

function buildStressFixtures(pollTick = 0) {
  const baseMs = Date.parse('2027-01-02T02:15:00+08:00') + pollTick * 5000
  const now = new Date(baseMs).toISOString()
  const staleTime = new Date(baseMs - 45 * 60_000).toISOString()
  const expiringSoon = new Date(baseMs + 3 * 86400_000).toISOString()
  const expiredYesterday = new Date(baseMs - 1 * 86400_000).toISOString()
  const createdOld = '2026-08-15T06:00:00Z'
  const rateScale = pollTick % 2 === 0 ? 1 : 1.73
  const connDelta = pollTick % 2 === 0 ? 0 : 147
  const GiB = 1024 ** 3

  const qOk = {
    freshness: 'current',
    integrity_state: 'ok',
    has_historical_gap: false,
    gap_count: 0,
    started_at: createdOld,
    sampled_at: now,
    synced_at: now,
  }
  const qStale = {
    freshness: 'stale',
    integrity_state: 'ok',
    has_historical_gap: true,
    gap_count: 2,
    started_at: createdOld,
    sampled_at: staleTime,
    synced_at: staleTime,
  }
  const qMissing = {
    freshness: 'missing',
    integrity_state: 'ok',
    has_historical_gap: false,
    gap_count: 0,
    started_at: null,
    sampled_at: null,
    synced_at: null,
  }

  const nodes = [
    {
      id: 'hk-bgp-core-01',
      name: '香港-HK-BGP-IPLC-Enterprise-Production-Primary-01 核心生产主力转发节点（双栈高防专线）',
      location: '香港 · 葵涌 Equinix HK3',
      region: 'hk',
      enabled: true,
      protocols: ['anytls', 'vless', 'hysteria2', 'tuic'],
      status: 'online',
      agent_state: 'online',
      agent_version: '1.14.4-sbctl.15',
      agent_last_seen: now,
      management_address: '203.0.113.10',
      public_host: 'hk-core-01.edge.example.test',
      public_ipv4: '203.0.113.10',
      version: '1.14.4',
      revision: 28,
      config_event_seq: 28,
      config_semantic_hash: 'hash-hk-28',
      config_sync_state: 'synced',
      config_sync_at: now,
      config_sync_error: null,
      config_external_drift: false,
      users_count: 142,
      total_inbounds: 4,
      inbound_upload_bytes: String(Math.round(310 * GiB)),
      inbound_download_bytes: String(Math.round(1450 * GiB)),
      outbound_upload_bytes: String(Math.round(310 * GiB)),
      outbound_download_bytes: String(Math.round(1450 * GiB)),
      live_fresh: true,
      live_rate_valid: true,
      live_sampled_at: now,
      live_received_at: now,
      download_bps: Math.round(48_600_000 * rateScale),
      upload_bps: Math.round(14_200_000 * rateScale),
      active_connections: 312 + connDelta,
      quality: qOk,
      endpoint_probe: {
        node_id: 'hk-bgp-core-01',
        checked_at: now,
        status: 'ok',
        entries: [
          { tag: 'anytls-enterprise-dualstack-443-primary', protocol: 'anytls', server: 'hk-core-01.edge.example.test', port: 443, status: 'ok', reachable: true, latency_ms: 34, tls_days_remaining: 78 },
        ],
      },
      local_users: [
        { name: 'ops-monitoring-probe', active: true, upload_bytes: String(Math.round(12 * GiB)), download_bytes: String(Math.round(64 * GiB)), started_at: createdOld },
      ],
      inbounds: [
        { inbound_id: 'inb_hk_1', tag: 'anytls-enterprise-dualstack-443-primary', protocol: 'anytls', port: 443, active: true, upload_bytes: String(Math.round(180 * GiB)), download_bytes: String(Math.round(860 * GiB)), started_at: createdOld },
        { inbound_id: 'inb_hk_2', tag: 'vless-reality-vision-8443', protocol: 'vless', port: 8443, active: true, upload_bytes: String(Math.round(90 * GiB)), download_bytes: String(Math.round(420 * GiB)), started_at: createdOld },
      ],
      outbounds: [
        { tag: 'direct', active: true, upload_bytes: String(Math.round(240 * GiB)), download_bytes: String(Math.round(1120 * GiB)), started_at: createdOld },
        { tag: 'relay-jp-equinix-ty8-failover', active: true, upload_bytes: String(Math.round(70 * GiB)), download_bytes: String(Math.round(330 * GiB)), started_at: createdOld },
      ],
      billing: {
        state: 'warning',
        completeness: 'complete',
        accounting_mode: 'both',
        reset_day: 1,
        warn_percent: 80,
        source: 'inbounds',
        interface_used_bytes: '0',
        quota_bytes: String(Math.round(2000 * GiB)),
        used_bytes: String(Math.round(1760 * GiB)),
        upload_bytes: String(Math.round(310 * GiB)),
        download_bytes: String(Math.round(1450 * GiB)),
        used_percent: 88,
        cycle_from: '2027-01-01',
        cycle_to: '2027-01-31',
        cycle_timezone: 'Asia/Singapore',
        auto_drain_percent: 98,
        auto_drained: false,
        monthly_cost: 68.5,
        monthly_equivalent_cost: 68.5,
        currency: 'USD',
        billing_cycle: 'monthly',
        renew_at: '2027-01-05',
        auto_renew: false,
        days_until_renew: 3,
      },
    },
    {
      id: 'jp-tokyo-edge-02',
      name: 'tokyo-jp-equinix-ty8-ultra-low-latency-gateway-node-02 东京同步冲突节点',
      location: '日本 · 东京 Equinix TY8',
      region: 'jp',
      enabled: true,
      protocols: ['vless', 'shadowsocks'],
      status: 'degraded',
      failover_isolated: true,
      failover_reason: '连续 3 次探活失败且配置同步冲突',
      agent_state: 'online',
      agent_version: '1.14.4-sbctl.15',
      agent_last_seen: now,
      management_address: '198.51.100.22',
      public_host: 'jp-ty8.edge.example.test',
      version: '1.14.4',
      revision: 19,
      config_event_seq: 19,
      config_semantic_hash: 'hash-jp-19',
      config_sync_state: 'conflict',
      config_sync_at: staleTime,
      config_sync_error: 'ERR_ROUTE_CONFLICT: outbound tag relay-kr-01 missing',
      config_external_drift: true,
      users_count: 89,
      total_inbounds: 2,
      inbound_upload_bytes: String(Math.round(145 * GiB)),
      inbound_download_bytes: String(Math.round(620 * GiB)),
      outbound_upload_bytes: String(Math.round(145 * GiB)),
      outbound_download_bytes: String(Math.round(620 * GiB)),
      live_fresh: true,
      live_rate_valid: true,
      live_sampled_at: now,
      live_received_at: now,
      download_bps: Math.round(19_400_000 * rateScale),
      upload_bps: Math.round(6_100_000 * rateScale),
      active_connections: 118,
      quality: qStale,
      endpoint_probe: {
        node_id: 'jp-tokyo-edge-02',
        checked_at: now,
        status: 'degraded',
        entries: [
          { tag: 'vless-ty8-443', protocol: 'vless', server: 'jp-ty8.edge.example.test', port: 443, status: 'ok', reachable: true, latency_ms: 684, tls_days_remaining: 5 },
          { tag: 'ss-2022-8388', protocol: 'shadowsocks', server: 'jp-ty8.edge.example.test', port: 8388, status: 'error', reachable: false, latency_ms: null, error: 'dial tcp timeout' },
        ],
      },
      local_users: [],
      inbounds: [
        { inbound_id: 'inb_jp_1', tag: 'vless-ty8-443', protocol: 'vless', port: 443, active: true, upload_bytes: String(Math.round(105 * GiB)), download_bytes: String(Math.round(450 * GiB)), started_at: createdOld },
      ],
      outbounds: [
        { tag: 'direct', active: true, upload_bytes: String(Math.round(145 * GiB)), download_bytes: String(Math.round(620 * GiB)), started_at: createdOld },
      ],
      billing: {
        state: 'normal',
        completeness: 'partial',
        accounting_mode: 'both',
        reset_day: 15,
        warn_percent: 80,
        source: 'inbounds',
        interface_used_bytes: '0',
        quota_bytes: String(Math.round(1500 * GiB)),
        used_bytes: String(Math.round(765 * GiB)),
        upload_bytes: String(Math.round(145 * GiB)),
        download_bytes: String(Math.round(620 * GiB)),
        used_percent: 51,
        cycle_from: '2026-12-15',
        cycle_to: '2027-01-14',
        cycle_timezone: 'Asia/Tokyo',
        auto_drain_percent: 95,
        auto_drained: false,
        monthly_cost: 42,
        monthly_equivalent_cost: 42,
        currency: 'USD',
        billing_cycle: 'monthly',
        renew_at: '2026-12-31',
        auto_renew: false,
        days_until_renew: -2,
      },
    },
    {
      id: 'us-lax-cn2gia-04',
      name: '美国洛杉矶 CN2 GIA-Enterprise 配额熔断停用节点',
      location: '美国 · 洛杉矶',
      region: 'us',
      enabled: false,
      protocols: ['anytls'],
      status: 'offline',
      agent_state: 'online',
      agent_version: '1.14.4-sbctl.14',
      agent_last_seen: now,
      management_address: '192.0.2.44',
      public_host: 'us-lax.edge.example.test',
      version: '1.14.4',
      revision: 12,
      config_event_seq: 12,
      config_semantic_hash: 'hash-us-12',
      config_sync_state: 'synced',
      config_sync_at: now,
      config_sync_error: null,
      config_external_drift: false,
      users_count: 64,
      total_inbounds: 1,
      inbound_upload_bytes: String(Math.round(240 * GiB)),
      inbound_download_bytes: String(Math.round(842 * GiB)),
      outbound_upload_bytes: String(Math.round(240 * GiB)),
      outbound_download_bytes: String(Math.round(842 * GiB)),
      live_fresh: false,
      live_rate_valid: false,
      live_sampled_at: staleTime,
      live_received_at: staleTime,
      download_bps: 0,
      upload_bps: 0,
      active_connections: 0,
      quality: qOk,
      local_users: [],
      inbounds: [
        { inbound_id: 'inb_us_1', tag: 'anytls-lax-443', protocol: 'anytls', port: 443, active: true, upload_bytes: String(Math.round(240 * GiB)), download_bytes: String(Math.round(842 * GiB)), started_at: createdOld },
      ],
      outbounds: [
        { tag: 'direct', active: true, upload_bytes: String(Math.round(240 * GiB)), download_bytes: String(Math.round(842 * GiB)), started_at: createdOld },
      ],
      billing: {
        state: 'exceeded',
        completeness: 'complete',
        accounting_mode: 'both',
        reset_day: 1,
        warn_percent: 80,
        source: 'host_interface',
        interface_used_bytes: String(Math.round(1082 * GiB)),
        quota_bytes: String(Math.round(1000 * GiB)),
        used_bytes: String(Math.round(1082 * GiB)),
        upload_bytes: String(Math.round(240 * GiB)),
        download_bytes: String(Math.round(842 * GiB)),
        used_percent: 108.2,
        cycle_from: '2027-01-01',
        cycle_to: '2027-01-31',
        cycle_timezone: 'America/Los_Angeles',
        auto_drain_percent: 100,
        auto_drained: true,
        monthly_cost: 299,
        monthly_equivalent_cost: 299,
        currency: 'CNY',
        billing_cycle: 'monthly',
        renew_at: '2027-01-16',
        auto_renew: false,
        days_until_renew: 14,
      },
    },
    {
      id: 'sg-offline-03',
      name: '新加坡 SG-Equinix-SG3 失联离线节点',
      location: '新加坡',
      region: 'sg',
      enabled: true,
      protocols: ['vless'],
      status: 'offline',
      agent_state: 'offline',
      agent_version: '1.14.3-sbctl.12',
      agent_last_seen: staleTime,
      management_address: '198.51.100.88',
      public_host: 'sg-03.edge.example.test',
      version: '1.14.3',
      revision: 9,
      config_event_seq: 9,
      config_semantic_hash: 'hash-sg-9',
      config_sync_state: 'synced',
      config_sync_at: staleTime,
      config_sync_error: null,
      config_external_drift: false,
      users_count: 52,
      total_inbounds: 1,
      inbound_upload_bytes: String(Math.round(52 * GiB)),
      inbound_download_bytes: String(Math.round(218 * GiB)),
      outbound_upload_bytes: String(Math.round(52 * GiB)),
      outbound_download_bytes: String(Math.round(218 * GiB)),
      live_fresh: false,
      live_rate_valid: false,
      live_sampled_at: staleTime,
      live_received_at: staleTime,
      download_bps: 0,
      upload_bps: 0,
      active_connections: 0,
      quality: qStale,
      endpoint_probe: {
        node_id: 'sg-offline-03',
        checked_at: now,
        status: 'error',
        entries: [
          { tag: 'vless-sg-443', protocol: 'vless', server: 'sg-03.edge.example.test', port: 443, status: 'error', reachable: false, latency_ms: null, error: 'connection refused' },
        ],
      },
      local_users: [],
      inbounds: [
        { inbound_id: 'inb_sg_1', tag: 'vless-sg-443', protocol: 'vless', port: 443, active: true, upload_bytes: String(Math.round(52 * GiB)), download_bytes: String(Math.round(218 * GiB)), started_at: createdOld },
      ],
      outbounds: [
        { tag: 'direct', active: true, upload_bytes: String(Math.round(52 * GiB)), download_bytes: String(Math.round(218 * GiB)), started_at: createdOld },
      ],
      billing: {
        state: 'normal',
        completeness: 'complete',
        accounting_mode: 'both',
        reset_day: 5,
        warn_percent: 80,
        source: 'inbounds',
        interface_used_bytes: '0',
        quota_bytes: String(Math.round(1000 * GiB)),
        used_bytes: String(Math.round(270 * GiB)),
        upload_bytes: String(Math.round(52 * GiB)),
        download_bytes: String(Math.round(218 * GiB)),
        used_percent: 27,
        cycle_from: '2026-12-05',
        cycle_to: '2027-01-04',
        cycle_timezone: 'Asia/Singapore',
        auto_drain_percent: 0,
        auto_drained: false,
      },
    },
    {
      id: 'tw-hinet-nat-05',
      name: '台湾台北 HiNet 家宽直连节点',
      location: '台湾 · 台北',
      region: 'tw',
      enabled: true,
      protocols: ['anytls', 'tuic'],
      status: 'online',
      agent_state: 'online',
      agent_version: '1.14.4-sbctl.15',
      agent_last_seen: now,
      management_address: '203.0.113.55',
      public_host: 'tw-hinet.edge.example.test',
      version: '1.14.4',
      revision: 14,
      config_event_seq: 14,
      config_semantic_hash: 'hash-tw-14',
      config_sync_state: 'synced',
      config_sync_at: now,
      config_sync_error: null,
      config_external_drift: false,
      users_count: 96,
      total_inbounds: 2,
      inbound_upload_bytes: String(Math.round(96 * GiB)),
      inbound_download_bytes: String(Math.round(412 * GiB)),
      outbound_upload_bytes: String(Math.round(96 * GiB)),
      outbound_download_bytes: String(Math.round(412 * GiB)),
      live_fresh: true,
      live_rate_valid: true,
      live_sampled_at: now,
      live_received_at: now,
      download_bps: Math.round(28_900_000 * rateScale),
      upload_bps: Math.round(8_450_000 * rateScale),
      active_connections: 194,
      quality: qOk,
      endpoint_probe: {
        node_id: 'tw-hinet-nat-05',
        checked_at: now,
        status: 'ok',
        entries: [
          { tag: 'anytls-tw-443', protocol: 'anytls', server: 'tw-hinet.edge.example.test', port: 443, status: 'ok', reachable: true, latency_ms: 28, tls_days_remaining: 82 },
        ],
      },
      local_users: [],
      inbounds: [
        { inbound_id: 'inb_tw_1', tag: 'anytls-tw-443', protocol: 'anytls', port: 443, active: true, upload_bytes: String(Math.round(96 * GiB)), download_bytes: String(Math.round(412 * GiB)), started_at: createdOld },
      ],
      outbounds: [
        { tag: 'direct', active: true, upload_bytes: String(Math.round(96 * GiB)), download_bytes: String(Math.round(412 * GiB)), started_at: createdOld },
      ],
      billing: {
        state: 'unconfigured',
        completeness: 'complete',
        accounting_mode: 'both',
        reset_day: 1,
        warn_percent: 80,
        source: 'inbounds',
        interface_used_bytes: '0',
        quota_bytes: '0',
        used_bytes: String(Math.round(508 * GiB)),
        upload_bytes: String(Math.round(96 * GiB)),
        download_bytes: String(Math.round(412 * GiB)),
        used_percent: 0,
        cycle_from: '2027-01-01',
        cycle_to: '2027-01-31',
        cycle_timezone: 'Asia/Singapore',
        auto_drain_percent: 0,
        auto_drained: false,
      },
    },
    {
      id: 'de-new-06',
      name: '德国法兰克福 DE-FRA1 待接入新节点',
      location: '德国 · 法兰克福',
      region: 'de',
      enabled: true,
      protocols: [],
      status: 'offline',
      agent_state: 'unregistered',
      agent_version: '',
      agent_last_seen: null,
      management_address: '198.51.100.166',
      public_host: 'de-fra1.edge.example.test',
      version: '',
      revision: 1,
      config_event_seq: 1,
      config_semantic_hash: 'hash-de-1',
      config_sync_state: 'unknown',
      config_sync_at: null,
      config_sync_error: null,
      config_external_drift: false,
      users_count: 0,
      total_inbounds: 0,
      inbound_upload_bytes: '0',
      inbound_download_bytes: '0',
      outbound_upload_bytes: '0',
      outbound_download_bytes: '0',
      live_fresh: false,
      live_rate_valid: false,
      live_sampled_at: null,
      live_received_at: null,
      download_bps: 0,
      upload_bps: 0,
      active_connections: 0,
      quality: qMissing,
      local_users: [],
      inbounds: [],
      outbounds: [],
      billing: {
        state: 'unconfigured',
        completeness: 'unavailable',
        accounting_mode: 'both',
        reset_day: 1,
        warn_percent: 80,
        source: 'inbounds',
        interface_used_bytes: '0',
        quota_bytes: '0',
        used_bytes: '0',
        upload_bytes: '0',
        download_bytes: '0',
        used_percent: 0,
        cycle_from: '2027-01-01',
        cycle_to: '2027-01-31',
        cycle_timezone: 'Europe/Berlin',
        auto_drain_percent: 0,
        auto_drained: false,
      },
    },
  ]

  const totalDownBps = nodes.reduce((s, n) => s + n.download_bps, 0)
  const totalUpBps = nodes.reduce((s, n) => s + n.upload_bps, 0)
  const totalConns = nodes.reduce((s, n) => s + n.active_connections, 0)

  const regions = [
    { id: 'hk', name: '香港', node_count: 1, online_count: 1, snapshot: { degraded_count: 0, offline_count: 0, fresh_node_count: 1, rate_node_count: 1, upload_bps: nodes[0].upload_bps, download_bps: nodes[0].download_bps, active_connections: nodes[0].active_connections } },
    { id: 'tw', name: '台湾', node_count: 1, online_count: 1, snapshot: { degraded_count: 0, offline_count: 0, fresh_node_count: 1, rate_node_count: 1, upload_bps: nodes[4].upload_bps, download_bps: nodes[4].download_bps, active_connections: nodes[4].active_connections } },
    { id: 'jp', name: '日本', node_count: 1, online_count: 0, snapshot: { degraded_count: 1, offline_count: 0, fresh_node_count: 1, rate_node_count: 1, upload_bps: nodes[1].upload_bps, download_bps: nodes[1].download_bps, active_connections: nodes[1].active_connections } },
    { id: 'sg', name: '新加坡', node_count: 1, online_count: 0, snapshot: { degraded_count: 0, offline_count: 1, fresh_node_count: 0, rate_node_count: 0, upload_bps: 0, download_bps: 0, active_connections: 0 } },
    { id: 'us', name: '美国', node_count: 1, online_count: 0, snapshot: { degraded_count: 0, offline_count: 1, fresh_node_count: 0, rate_node_count: 0, upload_bps: 0, download_bps: 0, active_connections: 0 } },
  ]

  const alerts = [
    { id: 'alt_sync_01', category: 'config_sync', title: 'tokyo-jp-equinix-ty8-ultra-low-latency-gateway-node-02 配置同步冲突', description: '外部修改导致 outbound relay-kr-01 缺失，已暂停自动下发。', severity: 'high', state: 'open', node_id: 'jp-tokyo-edge-02', created_at: now },
    { id: 'alt_cert_02', category: 'certificate', title: 'jp-ty8.edge.example.test TLS 证书将于 5 天后过期', description: '主控巡检发现 TLS 证书剩余有效期不足 7 天。', severity: 'high', state: 'open', node_id: 'jp-tokyo-edge-02', created_at: staleTime },
    { id: 'alt_quota_03', category: 'user_quota', title: 'alexandra.k.schwarzenegger-external-contractor-2027-Q1 流量配额已用完', description: '本月已用 218.4 GiB / 200.0 GiB（109%）。', severity: 'medium', state: 'open', node_id: null, user_id: 'usr_quota_over', created_at: staleTime },
  ]

  const operations = [
    {
      id: 'op_partial_01',
      kind: 'update_grants',
      subject: '张伟明-Enterprise-CrossRegion-DevOps-Lead-2027（亚太研发主力专线账号）',
      user_id: 'usr_vip_01',
      state: 'partial',
      created_at: now,
      subscription_state: 'published',
      targets: [
        { node_id: 'hk-bgp-core-01', node_name: nodes[0].name, state: 'verified', updated_at: now },
        { node_id: 'jp-tokyo-edge-02', node_name: nodes[1].name, state: 'failed', updated_at: now },
      ],
    },
    {
      id: 'op_done_03',
      kind: 'rotate_credentials',
      subject: '陈思远 · 金融交易团队专线',
      user_id: 'usr_ip_over',
      state: 'completed',
      created_at: '2027-01-01T14:20:00Z',
      subscription_state: 'published',
      targets: [{ node_id: 'hk-bgp-core-01', node_name: nodes[0].name, state: 'verified', updated_at: '2027-01-01T14:20:10Z' }],
    },
  ]

  const groups = [
    { id: 'grp_apac_vip', name: '亚太 Enterprise 高防专线组', node_ids: ['hk-bgp-core-01', 'jp-tokyo-edge-02', 'tw-hinet-nat-05'] },
    { id: 'grp_us_backup', name: '北美 CN2 GIA 备援组', node_ids: ['us-lax-cn2gia-04', 'sg-offline-03'] },
  ]

  const users = [
    {
      id: 'usr_vip_01',
      display_name: '张伟明-Enterprise-CrossRegion-DevOps-Lead-2027（亚太研发主力专线账号）',
      note: '跨区域 SRE 团队主力账号 · 绑定香港/日本/台湾三地高防入口',
      status: 'active',
      archived: false,
      archived_at: null,
      created_at: createdOld,
      revision: 11,
      metadata_version: 5,
      node_count: 3,
      subscription_state: 'published',
      subscription_generation: 4,
      quality: qOk,
      quota_state: 'normal',
      quota_limit_bytes: String(Math.round(500 * GiB)),
      quota_used_bytes: String(Math.round(186 * GiB)),
      quota_upload_bytes: String(Math.round(42 * GiB)),
      quota_download_bytes: String(Math.round(144 * GiB)),
      quota_used_percent: 37.2,
      quota_reset_day: 1,
      max_online_ips: 5,
      online_ip_count: 2,
      ip_limit_action: 'alert',
      expires_at: null,
      group_ids: ['grp_apac_vip'],
    },
    {
      id: 'usr_quota_over',
      display_name: 'alexandra.k.schwarzenegger-external-contractor-2027-Q1 超额待续费测试',
      note: '外包视频素材同步 · 已触发 100% 配额超限且临近到期',
      status: 'active',
      archived: false,
      archived_at: null,
      created_at: createdOld,
      revision: 6,
      metadata_version: 3,
      node_count: 2,
      subscription_state: 'published',
      subscription_generation: 2,
      quality: qOk,
      quota_state: 'exceeded',
      quota_limit_bytes: String(Math.round(200 * GiB)),
      quota_used_bytes: String(Math.round(218 * GiB)),
      quota_upload_bytes: String(Math.round(64 * GiB)),
      quota_download_bytes: String(Math.round(154 * GiB)),
      quota_used_percent: 109.2,
      quota_reset_day: 1,
      max_online_ips: 3,
      online_ip_count: 3,
      ip_limit_action: 'alert',
      expires_at: expiringSoon,
      group_ids: ['grp_apac_vip', 'grp_us_backup'],
    },
    {
      id: 'usr_ip_over',
      display_name: '陈思远 · 金融交易团队专线',
      note: '多端同时登录告警：当前在线 IP 超过策略阈值',
      status: 'active',
      archived: false,
      archived_at: null,
      created_at: createdOld,
      revision: 4,
      metadata_version: 2,
      node_count: 3,
      subscription_state: 'published',
      subscription_generation: 2,
      quality: qOk,
      quota_state: 'warning',
      quota_limit_bytes: String(Math.round(300 * GiB)),
      quota_used_bytes: String(Math.round(258 * GiB)),
      quota_upload_bytes: String(Math.round(48 * GiB)),
      quota_download_bytes: String(Math.round(210 * GiB)),
      quota_used_percent: 86.0,
      quota_reset_day: 15,
      max_online_ips: 3,
      online_ip_count: 7,
      ip_limit_action: 'alert',
      expires_at: expiringSoon,
      group_ids: ['grp_apac_vip'],
    },
    {
      id: 'usr_expired_04',
      display_name: '林晓晴-Staging-QA-Temporary-Account',
      note: '测试环境临时账号（已过期且配置下发中）',
      status: 'provisioning',
      archived: false,
      archived_at: null,
      created_at: '2026-11-20T08:00:00Z',
      revision: 2,
      metadata_version: 1,
      node_count: 1,
      subscription_state: 'pending',
      subscription_generation: 1,
      quality: qOk,
      quota_state: 'unknown',
      quota_limit_bytes: String(Math.round(50 * GiB)),
      quota_used_bytes: '0',
      quota_upload_bytes: '0',
      quota_download_bytes: '0',
      quota_used_percent: 0,
      expires_at: expiredYesterday,
      group_ids: ['grp_us_backup'],
    },
  ]

  const costs = {
    as_of: now,
    has_configured: true,
    totals_by_currency: [
      { currency: 'USD', monthly_total: 196.5, node_count: 4 },
      { currency: 'CNY', monthly_total: 598.0, node_count: 3 },
    ],
    upcoming_renewals: [
      { node_id: 'jp-tokyo-edge-02', name: nodes[1].name, region: 'jp', enabled: true, monthly_cost: 42, monthly_equivalent_cost: 42, currency: 'USD', billing_cycle: 'monthly', used_bytes: nodes[1].billing.used_bytes, used_gib: 765, cost_per_gib: 0.055, completeness: 'partial', renew_at: '2026-12-31', auto_renew: false, renew_remind_days: 30, days_until_renew: -2 },
      { node_id: 'hk-bgp-core-01', name: nodes[0].name, region: 'hk', enabled: true, monthly_cost: 68.5, monthly_equivalent_cost: 68.5, currency: 'USD', billing_cycle: 'monthly', used_bytes: nodes[0].billing.used_bytes, used_gib: 1760, cost_per_gib: 0.039, completeness: 'complete', renew_at: '2027-01-05', auto_renew: false, renew_remind_days: 30, days_until_renew: 3 },
    ],
    nodes: [
      { node_id: 'hk-bgp-core-01', name: nodes[0].name, region: 'hk', enabled: true, monthly_cost: 68.5, monthly_equivalent_cost: 68.5, currency: 'USD', billing_cycle: 'monthly', used_bytes: nodes[0].billing.used_bytes, used_gib: 1760, cost_per_gib: 0.039, completeness: 'complete', renew_at: '2027-01-05', auto_renew: false, renew_remind_days: 30, days_until_renew: 3 },
      { node_id: 'jp-tokyo-edge-02', name: nodes[1].name, region: 'jp', enabled: true, monthly_cost: 42, monthly_equivalent_cost: 42, currency: 'USD', billing_cycle: 'monthly', used_bytes: nodes[1].billing.used_bytes, used_gib: 765, cost_per_gib: 0.055, completeness: 'partial', renew_at: '2026-12-31', auto_renew: false, renew_remind_days: 30, days_until_renew: -2 },
      { node_id: 'us-lax-cn2gia-04', name: nodes[2].name, region: 'us', enabled: false, monthly_cost: 299, monthly_equivalent_cost: 299, currency: 'CNY', billing_cycle: 'monthly', used_bytes: nodes[2].billing.used_bytes, used_gib: 1082, cost_per_gib: 0.276, completeness: 'complete', renew_at: '2027-01-16', auto_renew: false, renew_remind_days: 30, days_until_renew: 14 },
    ],
  }

  const trafficReport = {
    scope: 'inbounds',
    granularity: 'day',
    from: '2026-12-27',
    to: '2027-01-02',
    trend_from: '2026-12-27',
    trend_to: '2027-01-02',
    timezone: 'Asia/Shanghai',
    as_of: now,
    trend: [
      { date: '2026-12-27', upload_bytes: String(Math.round(92 * GiB)), download_bytes: String(Math.round(410 * GiB)), status: 'complete' },
      { date: '2026-12-28', upload_bytes: String(Math.round(115 * GiB)), download_bytes: String(Math.round(528 * GiB)), status: 'complete' },
      { date: '2026-12-29', upload_bytes: String(Math.round(138 * GiB)), download_bytes: String(Math.round(612 * GiB)), status: 'partial' },
      { date: '2026-12-30', upload_bytes: String(Math.round(104 * GiB)), download_bytes: String(Math.round(485 * GiB)), status: 'complete' },
      { date: '2026-12-31', upload_bytes: String(Math.round(162 * GiB)), download_bytes: String(Math.round(742 * GiB)), status: 'complete' },
      { date: '2027-01-01', upload_bytes: String(Math.round(148 * GiB)), download_bytes: String(Math.round(664 * GiB)), status: 'complete' },
      { date: '2027-01-02', upload_bytes: String(Math.round(84 * GiB)), download_bytes: String(Math.round(379 * GiB)), status: 'complete' },
    ],
    nodes,
    periods: [
      { node_id: 'hk-bgp-core-01', history_started_at: createdOld, status: 'complete' },
      { node_id: 'jp-tokyo-edge-02', history_started_at: '2026-12-29T04:00:00Z', status: 'partial' },
      { node_id: 'de-new-06', history_started_at: null, status: 'unavailable' },
    ],
  }

  const managedUsersTraffic = {
    scope: 'period',
    from: '2026-12-27',
    to: '2027-01-02',
    total_users: 4,
    sampled_nodes: 5,
    selected_nodes: 6,
    attribution_incomplete: false,
    rows: [
      { user_id: 'usr_quota_over', name: users[1].display_name, upload_bytes: String(Math.round(64 * GiB)), download_bytes: String(Math.round(154 * GiB)), status: 'active', quota_state: 'exceeded', quota_limit_bytes: users[1].quota_limit_bytes, quota_used_bytes: users[1].quota_used_bytes, quota_used_percent: 109.2 },
      { user_id: 'usr_ip_over', name: users[2].display_name, upload_bytes: String(Math.round(48 * GiB)), download_bytes: String(Math.round(210 * GiB)), status: 'active', quota_state: 'warning', quota_limit_bytes: users[2].quota_limit_bytes, quota_used_bytes: users[2].quota_used_bytes, quota_used_percent: 86.0 },
      { user_id: 'usr_vip_01', name: users[0].display_name, upload_bytes: String(Math.round(42 * GiB)), download_bytes: String(Math.round(144 * GiB)), status: 'active', quota_state: 'normal', quota_limit_bytes: users[0].quota_limit_bytes, quota_used_bytes: users[0].quota_used_bytes, quota_used_percent: 37.2 },
    ],
  }

  const liveTraffic = {
    as_of: now,
    sampled_at: now,
    fresh_node_count: 3,
    expected_node_count: 6,
    rate_node_count: 3,
    download_bps: totalDownBps,
    upload_bps: totalUpBps,
    active_connections: totalConns,
    history: [{ timestamp: now, download_bps: totalDownBps, upload_bps: totalUpBps, active_connections: totalConns, sampled_nodes: 3, rate_nodes: 3 }],
    nodes: nodes.map(n => ({ node_id: n.id, fresh: n.live_fresh, download_bps: n.download_bps, upload_bps: n.upload_bps, active_connections: n.active_connections })),
    rankings: { domains: [], destination_ips: [] },
    active_items: [],
  }

  return {
    nodes,
    groups,
    users,
    overview: {
      as_of: now,
      node_count: 6,
      online_count: 2,
      degraded_count: 1,
      offline_count: 3,
      fresh_node_count: 3,
      rate_node_count: 3,
      user_count: 4,
      active_connections: totalConns,
      download_bps: totalDownBps,
      upload_bps: totalUpBps,
      pending_count: 1,
      regions,
      alerts,
      operations,
    },
    costs,
    trafficReport,
    managedUsersTraffic,
    liveTraffic,
    systemHealth: {
      version: '0.34.0',
      sqlite: '3',
      journal: 'wal',
      uptime_seconds: 86400,
      worker_running: true,
      worker_alive: true,
      counts: { nodes: 6, users: 4, operations: 2 },
      storage: { control_db_bytes: 512000, traffic_db_bytes: 12_400_000, connection_retention_days: 90 },
      agents: { total: 6, online: 4, offline: 1, unregistered: 1 },
      open_alerts: 3,
      alert_webhook: { configured: true, pending: 0, retrying: 0, oldest_event_unix: null },
      backup_dir: '/data/backups',
      backups: [],
      operational: {
        revoke: { pending: 1 },
        backup: { latest_backup_at: '2027-01-01T00:00:00Z', latest_verified_at: null },
        disk_available_bytes: { control: 10_000_000_000, traffic: 10_000_000_000, backup: 10_000_000_000 },
      },
    },
  }
}

async function installStressRoutes(page: Page, state: FixtureState = { tick: 0, overviewCalls: 0, nodesCalls: 0 }) {
  await page.route('**/api/v1/**', route => {
    const url = new URL(route.request().url())
    const p = url.pathname
    const f = buildStressFixtures(state.tick)
    if (p.endsWith('/session')) return route.fulfill({ json: { admin_id: 'admin', display_name: '管理员', csrf_token: 'csrf-visual' } })
    if (p.endsWith('/overview')) {
      state.overviewCalls++
      return route.fulfill({ json: f.overview })
    }
    if (p.endsWith('/overview/costs')) return route.fulfill({ json: f.costs })
    if (p.endsWith('/nodes')) {
      state.nodesCalls++
      const status = url.searchParams.get('status')
      const items = status ? f.nodes.filter(n => n.status === status) : f.nodes
      return route.fulfill({ json: { items, total: items.length, page: 1, page_size: 20 } })
    }
    if (p.endsWith('/groups')) return route.fulfill({ json: f.groups })
    if (p.endsWith('/users')) {
      return route.fulfill({
        json: {
          items: f.users,
          total: f.users.length,
          page: 1,
          page_size: 20,
          attention_counts: { expiring_7d: 2, expired: 1, quota_warning: 2, quota_exceeded: 1, ip_exceeded: 1 },
        },
      })
    }
    if (p.endsWith('/traffic/live')) return route.fulfill({ json: f.liveTraffic })
    if (p.endsWith('/traffic/managed-users')) return route.fulfill({ json: f.managedUsersTraffic })
    if (p.endsWith('/traffic')) {
      const scope = url.searchParams.get('scope') || 'inbounds'
      return route.fulfill({ json: { ...f.trafficReport, scope } })
    }
    if (p.endsWith('/operations')) {
      const status = url.searchParams.get('status')
      const items = status ? f.overview.operations.filter(o => o.state === status) : f.overview.operations
      return route.fulfill({ json: { items, total: items.length, page: 1, page_size: 8 } })
    }
    if (p.endsWith('/alerts')) return route.fulfill({ json: { items: f.overview.alerts, total: f.overview.alerts.length, page: 1, page_size: 20 } })
    if (p.endsWith('/system/health')) return route.fulfill({ json: f.systemHealth })
    return route.fulfill({ status: 404, json: { code: 'NOT_FOUND', message: p } })
  })
  return state
}

async function auditGeometry(page: Page) {
  return page.evaluate(() => {
    const CJK_RE = /[\u3400-\u9FFF\uF900-\uFAFF]/
    const shortSel = (el: Element | null) => {
      if (!el) return ''
      const tag = el.tagName.toLowerCase()
      const cls = typeof el.className === 'string'
        ? el.className.trim().split(/\s+/).filter(Boolean).slice(0, 2).join('.')
        : ''
      return `${tag}${cls ? '.' + cls : ''}`
    }
    const isVisible = (el: Element | null): el is HTMLElement => {
      if (!(el instanceof HTMLElement)) return false
      const cs = getComputedStyle(el)
      if (cs.display === 'none' || cs.visibility === 'hidden' || Number.parseFloat(cs.opacity) === 0) return false
      const r = el.getBoundingClientRect()
      if (r.width < 0.5 || r.height < 0.5) return false
      if (r.bottom < -50 && cs.position === 'fixed') return false
      if (el.closest('[hidden], .sr-only, .skip-link')) return false
      return true
    }

    // 1. Visible CJK text >= 12px
    const cjkUnder12: Array<{ fontSize: number; text: string; selector: string }> = []
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
    let node: Node | null
    while ((node = walker.nextNode())) {
      const txt = (node.nodeValue || '').replace(/\s+/g, ' ').trim()
      if (!txt || !CJK_RE.test(txt)) continue
      const el = node.parentElement
      if (!el || !isVisible(el)) continue
      const px = Math.round(Number.parseFloat(getComputedStyle(el).fontSize) * 10) / 10
      if (px < 12) {
        cjkUnder12.push({ fontSize: px, text: txt.slice(0, 32), selector: shortSel(el) })
      }
    }

    // 2. Sibling outer gap strictly > card inner padding
    const main = document.getElementById('main-content') || document.body
    const invertedPairs: Array<{ parent: string; pair: string; outerGap: number; innerPad: number }> = []
    const containers = [
      ...main.querySelectorAll('.atlas-overview, .atlas-followup, .atlas-kpi-strip, .atlas-cost-grid, .traffic-ledger-view, .traffic-secondary-grid, .mobile-cards, .grid'),
    ].filter((el, i, arr) => arr.indexOf(el) === i && isVisible(el))

    const getInnerPad = (el: HTMLElement) => {
      const cs = getComputedStyle(el)
      let pMax = Math.max(
        Number.parseFloat(cs.paddingTop),
        Number.parseFloat(cs.paddingRight),
        Number.parseFloat(cs.paddingBottom),
        Number.parseFloat(cs.paddingLeft),
      )
      if (pMax === 0) {
        const inner = el.querySelector('.atlas-instruments, .panel-header-band, .filter-bar, .kpi-tile, section, .panel')
        if (inner && isVisible(inner)) {
          const ics = getComputedStyle(inner)
          pMax = Math.max(
            Number.parseFloat(ics.paddingTop),
            Number.parseFloat(ics.paddingRight),
            Number.parseFloat(ics.paddingBottom),
            Number.parseFloat(ics.paddingLeft),
          )
        }
      }
      return Math.round(pMax)
    }

    for (const parent of containers) {
      const children = [...parent.children].filter(ch => isVisible(ch) && ch.getBoundingClientRect().height > 20) as HTMLElement[]
      if (children.length < 2) continue
      for (let i = 0; i < children.length - 1; i++) {
        const a = children[i]
        const b = children[i + 1]
        const ra = a.getBoundingClientRect()
        const rb = b.getBoundingClientRect()
        const sameRow = Math.abs(ra.top - rb.top) < 16
        const gap = sameRow ? Math.round(rb.left - ra.right) : Math.round(rb.top - ra.bottom)
        if (gap < 0 || gap > 120) continue
        const innerPad = Math.max(getInnerPad(a), getInnerPad(b))
        if (innerPad === 0) continue
        if (gap <= innerPad) {
          invertedPairs.push({ parent: shortSel(parent), pair: `${shortSel(a)} -> ${shortSel(b)}`, outerGap: gap, innerPad })
        }
      }
    }

    // 3. Full box border nesting depth <= 2
    const hasVisibleColor = (color: string) => {
      if (!color || color === 'transparent' || color === 'rgba(0, 0, 0, 0)') return false
      const m = color.match(/rgba?\([^,]+,[^,]+,[^,]+(?:,\s*([0-9.]+))?\)/)
      return !(m && m[1] !== undefined && Number.parseFloat(m[1]) < 0.01)
    }
    const isFramedBox = (el: Element) => {
      const tag = el.tagName.toLowerCase()
      if (['input', 'button', 'select', 'textarea', 'svg', 'path', 'table', 'thead', 'tbody', 'tr', 'th', 'td'].includes(tag)) return false
      const cs = getComputedStyle(el)
      return (
        Number.parseFloat(cs.borderTopWidth) >= 0.5 && cs.borderTopStyle !== 'none' && hasVisibleColor(cs.borderTopColor)
        && Number.parseFloat(cs.borderRightWidth) >= 0.5 && cs.borderRightStyle !== 'none' && hasVisibleColor(cs.borderRightColor)
        && Number.parseFloat(cs.borderBottomWidth) >= 0.5 && cs.borderBottomStyle !== 'none' && hasVisibleColor(cs.borderBottomColor)
        && Number.parseFloat(cs.borderLeftWidth) >= 0.5 && cs.borderLeftStyle !== 'none' && hasVisibleColor(cs.borderLeftColor)
      )
    }
    let maxBoxDepth = 0
    let maxBoxChain: string[] = []
    for (const el of main.querySelectorAll('*')) {
      if (!isVisible(el) || !isFramedBox(el)) continue
      const chain: string[] = []
      let cur: Element | null = el
      while (cur && cur !== document.body) {
        if (isFramedBox(cur)) chain.unshift(shortSel(cur))
        cur = cur.parentElement
      }
      if (chain.length > maxBoxDepth) {
        maxBoxDepth = chain.length
        maxBoxChain = chain
      }
    }

    // 4. Persistent looping CSS animations
    const infiniteAnims = document.getAnimations()
      .filter(a => a.playState === 'running' && a.effect?.getTiming?.().iterations === Infinity)
      .map(a => ({ name: (a as CSSAnimation).animationName || a.id || 'anim', target: shortSel(a.effect instanceof KeyframeEffect ? a.effect.target : null) }))

    // 5. Horizontal overflow
    const overflow = document.documentElement.scrollWidth > window.innerWidth

    return { cjkUnder12, invertedPairs, maxBoxDepth, maxBoxChain, infiniteAnims, overflow }
  })
}

const TARGET_PAGES = [
  { key: 'overview', path: '/', waitText: '全局总览' },
  { key: 'nodes', path: '/nodes', waitText: '节点与协议' },
  { key: 'users', path: '/users', waitText: '用户与授权' },
  { key: 'traffic', path: '/usage?traffic_view=ledger&from=2026-12-27&to=2027-01-02', waitText: '用量明细' },
] as const

const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1024, height: 768 },
  { width: 375, height: 812 },
] as const

for (const target of TARGET_PAGES) {
  test(`视觉与几何审计：${target.key} 在 1440/1024/375 × Light/Dark 下全部达标`, async ({ page }, info) => {
    await installStressRoutes(page)
    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' })
      for (const vp of VIEWPORTS) {
        await page.setViewportSize(vp)
        await page.addInitScript(t => {
          localStorage.setItem('sbctl-theme', t)
          localStorage.setItem('sbctl-locale', 'zh-CN')
          localStorage.removeItem('sbctl-overview-globe-collapsed')
        }, theme)
        await page.goto(`http://127.0.0.1:14186${target.path}`, { waitUntil: 'networkidle' })
        await expect(page.getByText(target.waitText).first()).toBeVisible()
        await page.waitForTimeout(300)

        const metrics = await auditGeometry(page)
        const tag = `${target.key} ${vp.width}x${vp.height} ${theme}`
        expect(metrics.cjkUnder12, `${tag} should have zero visible CJK nodes < 12px`).toEqual([])
        expect(metrics.invertedPairs, `${tag} should keep outerGap > innerPad`).toEqual([])
        expect(metrics.maxBoxDepth, `${tag} border nesting <= 2 (${metrics.maxBoxChain.join(' > ')})`).toBeLessThanOrEqual(2)
        expect(metrics.infiniteAnims, `${tag} should have zero persistent infinite CSS animations`).toEqual([])
        expect(metrics.overflow, `${tag} should have zero horizontal overflow`).toBe(false)

        if (process.env.SBCTL_CAPTURE_CONSOLE === '1') {
          await page.screenshot({ path: info.outputPath(`audit-${target.key}-${vp.width}x${vp.height}-${theme}.png`), fullPage: true })
        }
      }
    }
  })
}

test('总览页与节点页轮询动态重绘 CLS 严格为 0', async ({ page }) => {
  test.setTimeout(60_000)
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.addInitScript(() => {
    localStorage.setItem('sbctl-theme', 'dark')
    localStorage.setItem('sbctl-locale', 'zh-CN')
    ;(window as unknown as { __auditCls?: Array<{ value: number; startTime: number; hadRecentInput: boolean }> }).__auditCls = []
    new PerformanceObserver(list => {
      for (const entry of list.getEntries()) {
        const shift = entry as PerformanceEntry & { value: number; hadRecentInput: boolean }
        ;(window as unknown as { __auditCls: Array<{ value: number; startTime: number; hadRecentInput: boolean }> }).__auditCls.push({
          value: shift.value,
          startTime: shift.startTime,
          hadRecentInput: shift.hadRecentInput,
        })
      }
    }).observe({ type: 'layout-shift', buffered: true })
  })
  const state = await installStressRoutes(page)

  // 1. Overview 5s poll
  await page.goto('http://127.0.0.1:14186/', { waitUntil: 'networkidle' })
  await expect(page.getByRole('heading', { name: '全局总览' })).toBeVisible()
  await page.waitForTimeout(500)
  const overviewBefore = state.overviewCalls
  const t0 = await page.evaluate(() => performance.now())
  state.tick = 1
  await expect.poll(() => state.overviewCalls, { timeout: 20_000 }).toBeGreaterThan(overviewBefore)
  await page.waitForTimeout(300)
  const overviewPollCls = await page.evaluate(mark => {
    const entries = ((window as unknown as { __auditCls?: Array<{ value: number; startTime: number; hadRecentInput: boolean }> }).__auditCls ?? [])
      .filter(e => e.startTime >= mark && !e.hadRecentInput)
    return entries.reduce((sum, e) => sum + e.value, 0)
  }, t0)
  expect(overviewPollCls, 'Overview 5s polling CLS must be 0').toBe(0)

  // 2. Nodes 5s poll
  await page.goto('http://127.0.0.1:14186/nodes', { waitUntil: 'networkidle' })
  await expect(page.getByRole('heading', { name: '节点与协议' })).toBeVisible()
  await page.waitForTimeout(500)
  const nodesBefore = state.nodesCalls
  const t1 = await page.evaluate(() => performance.now())
  state.tick = 2
  await expect.poll(() => state.nodesCalls, { timeout: 20_000 }).toBeGreaterThan(nodesBefore)
  await page.waitForTimeout(300)
  const nodesPollCls = await page.evaluate(mark => {
    const entries = ((window as unknown as { __auditCls?: Array<{ value: number; startTime: number; hadRecentInput: boolean }> }).__auditCls ?? [])
      .filter(e => e.startTime >= mark && !e.hadRecentInput)
    return entries.reduce((sum, e) => sum + e.value, 0)
  }, t1)
  expect(nodesPollCls, 'Nodes 5s polling CLS must be 0').toBe(0)
})

test('4 个核心页面交互与三语（简/繁/英）零回退', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await installStressRoutes(page)

  // 1. Overview: globe collapse persistence & node cost details expand/collapse
  await page.goto('http://127.0.0.1:14186/', { waitUntil: 'networkidle' })
  await page.evaluate(() => {
    localStorage.setItem('sbctl-locale', 'zh-CN')
    localStorage.removeItem('sbctl-overview-globe-collapsed')
  })
  await page.reload({ waitUntil: 'networkidle' })
  await expect(page.locator('canvas.atlas-globe')).toBeVisible()
  await page.getByRole('button', { name: '收起地球' }).click()
  await expect(page.locator('canvas.atlas-globe')).toHaveCount(0)
  await page.reload({ waitUntil: 'networkidle' })
  await expect(page.locator('canvas.atlas-globe')).toHaveCount(0)
  await page.getByRole('button', { name: '展开地球' }).click()
  await expect(page.locator('canvas.atlas-globe')).toBeVisible()

  await expect(page.locator('.atlas-cost-grid')).toHaveCount(0)
  await page.getByRole('button', { name: /查看各节点费用/ }).click()
  await expect(page.locator('.atlas-cost-grid')).toBeVisible()
  await page.getByRole('button', { name: '收起费用明细' }).click()
  await expect(page.locator('.atlas-cost-grid')).toHaveCount(0)

  // 2. Nodes: preview drawer works cleanly
  await page.goto('http://127.0.0.1:14186/nodes', { waitUntil: 'networkidle' })
  await page.getByRole('button', { name: /快速预览节点：香港-HK-BGP/ }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
  await page.keyboard.press('Escape')

  // 3. Users: attention chip filter + more menu popover (traffic link & edit dialog)
  await page.goto('http://127.0.0.1:14186/users', { waitUntil: 'networkidle' })
  await page.getByRole('button', { name: /配额已用完/ }).click()
  await expect(page).toHaveURL(/attention=quota_exceeded/)
  await page.getByRole('button', { name: /更多操作：张伟明/ }).click()
  await expect(page.getByRole('link', { name: '查看流量' })).toBeVisible()
  await page.getByRole('button', { name: /编辑用户：张伟明/ }).click()
  await expect(page.getByRole('heading', { name: '编辑用户资料' })).toBeVisible()
  await page.keyboard.press('Escape')

  // 4. Traffic: collapsed incomplete-period details toggle & unified scope switch
  await page.goto('http://127.0.0.1:14186/usage?traffic_view=ledger&from=2026-12-27&to=2027-01-02', { waitUntil: 'networkidle' })
  await expect(page.getByText('当前区间有 2 台节点明细不完整')).toBeVisible()
  await page.getByRole('button', { name: '查看节点明细' }).click()
  await expect(page.getByText('该时段无日期明细，不能按零流量判断。')).toBeVisible()
  await page.getByRole('button', { name: '收起节点明细' }).click()
  await page.getByText('出站分流').click()
  await expect(page.getByRole('heading', { name: '出站分流用量排行' })).toBeVisible()

  // 5. Trilingual check across all 4 pages
  const locales = [
    { code: 'zh-CN', headings: ['全局总览', '节点与协议', '用户与授权', '流量统计'] },
    { code: 'zh-TW', headings: ['全域總覽', '節點與協定', '使用者與授權', '流量統計'] },
    { code: 'en-US', headings: ['Overview', 'Nodes & Protocols', 'Users & Access', 'Traffic Analytics'] },
  ] as const
  const routes = ['/', '/nodes', '/users', '/usage?traffic_view=ledger&from=2026-12-27&to=2027-01-02'] as const

  for (const loc of locales) {
    await page.evaluate(code => localStorage.setItem('sbctl-locale', code), loc.code)
    for (let i = 0; i < routes.length; i++) {
      await page.goto(`http://127.0.0.1:14186${routes[i]}`, { waitUntil: 'networkidle' })
      await expect(page.getByRole('heading', { name: loc.headings[i] }).first()).toBeVisible()
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
      expect(overflow, `${loc.code} ${routes[i]} should not overflow`).toBe(false)
    }
  }
})
