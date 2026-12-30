import type { Node, Schema } from '@/api/types'

type RoutingTemplate = Schema['RoutingTemplate']
type NodeRoutingBinding = Schema['NodeRoutingBinding']
type RoutingTemplatesOverview = Schema['RoutingTemplatesOverview']

const DEMO_RULE_SET_CATALOG: Schema['RoutingRuleSetCatalogItem'][] = [
  { tag: 'geosite-openai', name: 'OpenAI / ChatGPT', category: 'AI', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs', description: 'OpenAI、ChatGPT 及相关 API 域名规则集' },
  { tag: 'geosite-anthropic', name: 'Anthropic / Claude', category: 'AI', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs', description: 'Anthropic / Claude 域名规则集' },
  { tag: 'geosite-google-gemini', name: 'Google Gemini', category: 'AI', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-google-gemini.srs', description: 'Google Gemini / AI Studio 域名规则集' },
  { tag: 'geosite-netflix', name: 'Netflix', category: '流媒体', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-netflix.srs', description: 'Netflix 流媒体解锁域名规则集' },
  { tag: 'geosite-disney', name: 'Disney+', category: '流媒体', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-disney.srs', description: 'Disney+ 流媒体解锁域名规则集' },
  { tag: 'geosite-youtube', name: 'YouTube', category: '流媒体', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-youtube.srs', description: 'YouTube 域名规则集' },
  { tag: 'geosite-category-ads-all', name: '常见广告拦截', category: '拦截', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs', description: '主流广告与追踪域名规则集' },
  { tag: 'geosite-cn', name: '中国大陆常见域名', category: '直连', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs', description: '中国大陆常用网站域名规则集' },
  { tag: 'geoip-cn', name: '中国大陆 IP 网段', category: '直连', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs', description: '中国大陆 IP 段规则集' },
]

const initialTemplates: RoutingTemplate[] = [
  {
    id: 'tpl-standard',
    name: '标准出海分流',
    description: '私有地址防回流 + 常见广告拦截基础模板，适合大多数直出节点。',
    builtin: true,
    rule_sets: [
      { tag: 'geosite-category-ads-all', type: 'remote', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs', download_detour: 'direct', update_interval: '1d' },
    ],
    rules: [
      { id: 'std-private-direct', name: '拦截私有与局域网 IP 回流', enabled: true, match_type: 'ip_is_private', action: 'reject' },
      { id: 'std-ads-reject', name: '屏蔽常见广告域名', enabled: true, match_type: 'rule_set', values: ['geosite-category-ads-all'], action: 'reject' },
    ],
    final_outbound: 'direct',
    updated_at: '2026-12-29T04:00:00Z',
  },
  {
    id: 'tpl-ai-unlock',
    name: 'AI 与流媒体落地分流',
    description: '将 OpenAI、Claude、Netflix 流量导向 {{unlock}} 槽位，可在单节点映射到 WARP 或家宽落地。',
    builtin: true,
    rule_sets: [
      { tag: 'geosite-openai', type: 'remote', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs', download_detour: 'direct', update_interval: '1d' },
      { tag: 'geosite-anthropic', type: 'remote', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs', download_detour: 'direct', update_interval: '1d' },
      { tag: 'geosite-netflix', type: 'remote', format: 'binary', url: 'https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-netflix.srs', download_detour: 'direct', update_interval: '1d' },
    ],
    rules: [
      { id: 'ai-openai-claude', name: 'AI 平台走解锁落地', enabled: true, match_type: 'rule_set', values: ['geosite-openai', 'geosite-anthropic'], action: 'route', outbound: '{{unlock}}' },
      { id: 'media-netflix', name: 'Netflix 走解锁落地', enabled: true, match_type: 'rule_set', values: ['geosite-netflix'], action: 'route', outbound: '{{unlock}}' },
    ],
    updated_at: '2026-12-29T04:00:00Z',
  },
  {
    id: 'tpl-abuse-shield',
    name: '防滥用与邮件端口拦截',
    description: '阻断 BitTorrent 协议及 SMTP 垃圾邮件端口，降低 VPS 封机风险。',
    builtin: true,
    rule_sets: [],
    rules: [
      { id: 'shield-bt', name: '拦截 BitTorrent', enabled: true, match_type: 'protocol', values: ['bittorrent'], action: 'reject' },
      { id: 'shield-smtp', name: '拦截 SMTP 端口', enabled: true, match_type: 'port', values: ['25', '465', '587'], action: 'reject' },
    ],
    updated_at: '2026-12-29T04:00:00Z',
  },
]

let demoTemplates: RoutingTemplate[] = structuredClone(initialTemplates)
const demoTemplateHistory: Record<string, Schema['RoutingTemplateRevision'][]> = Object.fromEntries(
  initialTemplates.map(t => [
    t.id,
    [{
      revision_id: `rtrev_init_${t.id}`,
      template_id: t.id,
      saved_at: t.updated_at ?? '2026-12-29T04:00:00Z',
      saved_by: 'admin',
      note: '初始内置版本',
      rule_count: t.rules.length,
      set_count: t.rule_sets.length,
      snapshot: structuredClone(t),
    }],
  ]),
)
const demoBindings: Record<string, NodeRoutingBinding> = {
  'de-01': { node_id: 'de-01', template_ids: ['tpl-standard', 'tpl-ai-unlock'], outbound_map: { unlock: 'warp-out' }, disabled_rule_ids: [], custom_rules: [], final_outbound: 'direct', updated_at: '2026-12-29T04:10:00Z' },
  'us-01': { node_id: 'us-01', template_ids: ['tpl-standard', 'tpl-abuse-shield'], outbound_map: {}, disabled_rule_ids: [], custom_rules: [{ id: 'us-01-c1', name: '内部监控直连', enabled: true, match_type: 'domain_suffix', values: ['internal.example'], action: 'route', outbound: 'direct' }], final_outbound: 'direct', updated_at: '2026-12-29T04:10:00Z' },
  'jp-01': { node_id: 'jp-01', template_ids: ['tpl-standard', 'tpl-ai-unlock'], outbound_map: { unlock: 'jp-residential' }, disabled_rule_ids: ['media-netflix'], custom_rules: [], final_outbound: 'direct', updated_at: '2026-12-29T04:10:00Z' },
  'sg-01': { node_id: 'sg-01', template_ids: ['tpl-standard'], outbound_map: {}, disabled_rule_ids: [], custom_rules: [], final_outbound: 'direct', updated_at: '2026-12-29T04:10:00Z' },
}
const demoAppliedHash: Record<string, { hash: string; at: string }> = {}

function hashBinding(b: NodeRoutingBinding): string {
  const tpls = b.template_ids.map(id => demoTemplates.find(t => t.id === id)).filter(Boolean)
  return JSON.stringify({ b, tpls })
}

// Seed de-01 and sg-01 as synced, leaving us-01 and jp-01 drifted for realistic demo preview.
demoAppliedHash['de-01'] = { hash: hashBinding(demoBindings['de-01']), at: '2026-12-29T04:15:00Z' }
demoAppliedHash['sg-01'] = { hash: hashBinding(demoBindings['sg-01']), at: '2026-12-29T04:15:00Z' }

export function buildDemoRoutingOverview(nodes: Node[]): RoutingTemplatesOverview {
  let drifted = 0
  const node_bindings: Schema['NodeRoutingBindingView'][] = nodes.map(n => {
    const b: NodeRoutingBinding = demoBindings[n.id] ?? {
      node_id: n.id,
      template_ids: [],
      outbound_map: {},
      disabled_rule_ids: [],
      custom_rules: [],
    }
    const tpls = b.template_ids.map(id => demoTemplates.find(t => t.id === id)).filter((t): t is RoutingTemplate => !!t)
    const disabled = new Set(b.disabled_rule_ids)
    const rsTags = new Set<string>()
    const slots = new Set<string>()
    let ruleCount = b.custom_rules.filter(r => r.enabled).length
    for (const t of tpls) {
      for (const rs of t.rule_sets) rsTags.add(rs.tag)
      for (const r of t.rules) {
        if (!r.enabled || disabled.has(r.id)) continue
        ruleCount++
        if (r.outbound?.startsWith('{{') && r.outbound.endsWith('}}')) {
          slots.add(r.outbound.slice(2, -2).trim())
        }
      }
    }
    const hasConfig = b.template_ids.length > 0 || b.custom_rules.length > 0 || !!b.final_outbound
    const curHash = hashBinding(b)
    const applied = demoAppliedHash[n.id]
    const sync_state: 'unbound' | 'synced' | 'drifted' = !hasConfig ? 'unbound' : applied?.hash === curHash ? 'synced' : 'drifted'
    if (sync_state === 'drifted') drifted++
    return {
      node_id: n.id,
      node_name: n.name,
      region: n.region,
      location: n.location,
      enabled: n.enabled,
      agent_state: n.agent_state,
      binding: structuredClone(b),
      sync_state,
      compiled_rule_count: ruleCount,
      rule_set_count: rsTags.size,
      active_slots: [...slots].sort(),
      applied_at: applied?.at ?? '',
    }
  })
  return {
    templates: structuredClone(demoTemplates),
    node_bindings,
    drifted_count: drifted,
    rule_set_catalog: DEMO_RULE_SET_CATALOG,
  }
}

export function demoSaveRoutingTemplate(input: RoutingTemplate, nodes: Node[]): RoutingTemplatesOverview {
  const id = input.id?.trim() || `tpl-${Date.now()}`
  const existing = demoTemplates.find(t => t.id === id)
  const saved: RoutingTemplate = {
    ...input,
    id,
    builtin: existing?.builtin ?? false,
    rule_sets: input.rule_sets ?? [],
    rules: input.rules ?? [],
    updated_at: new Date().toISOString(),
  }
  if (existing) {
    demoTemplates = demoTemplates.map(t => (t.id === id ? saved : t))
  } else {
    demoTemplates = [...demoTemplates, saved]
  }
  const rev: Schema['RoutingTemplateRevision'] = {
    revision_id: `rtrev_${Date.now()}`,
    template_id: id,
    saved_at: saved.updated_at ?? new Date().toISOString(),
    saved_by: 'admin',
    note: existing ? '编辑保存' : '新建模板',
    rule_count: saved.rules.length,
    set_count: saved.rule_sets.length,
    snapshot: structuredClone(saved),
  }
  demoTemplateHistory[id] = [rev, ...(demoTemplateHistory[id] ?? [])].slice(0, 20)
  return { ...buildDemoRoutingOverview(nodes), saved_template: saved }
}

export function demoRoutingTemplateHistory(id: string): Schema['RoutingTemplateHistoryResult'] {
  return { template_id: id, revisions: structuredClone(demoTemplateHistory[id] ?? []) }
}

export function demoRollbackRoutingTemplate(id: string, revisionId: string, nodes: Node[]): RoutingTemplatesOverview {
  const list = demoTemplateHistory[id] ?? []
  const found = list.find(r => r.revision_id === revisionId)
  if (!found) return buildDemoRoutingOverview(nodes)
  const restored: RoutingTemplate = { ...structuredClone(found.snapshot), id, updated_at: new Date().toISOString() }
  demoTemplates = demoTemplates.some(t => t.id === id)
    ? demoTemplates.map(t => (t.id === id ? restored : t))
    : [...demoTemplates, restored]
  demoTemplateHistory[id] = [
    {
      revision_id: `rtrev_rb_${Date.now()}`,
      template_id: id,
      saved_at: restored.updated_at!,
      saved_by: 'admin',
      note: `回滚至版本 ${revisionId}`,
      rule_count: restored.rules.length,
      set_count: restored.rule_sets.length,
      snapshot: structuredClone(restored),
    },
    ...list,
  ].slice(0, 20)
  return { ...buildDemoRoutingOverview(nodes), restored_template: restored }
}

export function demoPreviewRoutingSync(input: Schema['RoutingSyncInput'], nodes: Node[]): Schema['RoutingSyncPreviewResult'] {
  const overview = buildDemoRoutingOverview(nodes)
  const targetIds = input.node_ids?.length
    ? input.node_ids
    : overview.node_bindings.filter(b => b.binding.template_ids.length > 0 || b.binding.custom_rules.length > 0).map(b => b.node_id)
  const previews: Schema['RoutingSyncPreviewItem'][] = targetIds.map(nid => {
    const view = overview.node_bindings.find(b => b.node_id === nid)
    const node = nodes.find(n => n.id === nid)
    const changed = view?.sync_state === 'drifted'
    const ruleAfter = view?.compiled_rule_count ?? 0
    const ruleBefore = changed ? Math.max(0, ruleAfter - 1) : ruleAfter
    return {
      node_id: nid,
      node_name: node?.name ?? nid,
      agent_online: node?.agent_state === 'online',
      has_snapshot: true,
      changed,
      rule_count_before: ruleBefore,
      rule_count_after: ruleAfter,
      rule_set_count: view?.rule_set_count ?? 0,
      added_rules: changed ? ['rule_set=geosite-openai ⇒ route→warp-out'] : [],
      removed_rules: [],
      current_route: { final: view?.binding.final_outbound || 'direct', rules: [] },
      next_route: { final: view?.binding.final_outbound || 'direct', rules: [{ rule_set: ['geosite-openai'], outbound: 'warp-out' }] },
    }
  })
  return { previews }
}

export function demoDeleteRoutingTemplate(id: string, nodes: Node[]): RoutingTemplatesOverview {
  demoTemplates = demoTemplates.filter(t => t.id !== id)
  for (const b of Object.values(demoBindings)) {
    b.template_ids = b.template_ids.filter(tid => tid !== id)
  }
  return buildDemoRoutingOverview(nodes)
}

export function demoUpdateNodeRoutingBinding(nodeId: string, input: Schema['NodeRoutingBindingInput'], nodes: Node[]): RoutingTemplatesOverview {
  const saved: NodeRoutingBinding = {
    node_id: nodeId,
    template_ids: input.template_ids ?? [],
    outbound_map: input.outbound_map ?? {},
    disabled_rule_ids: input.disabled_rule_ids ?? [],
    custom_rules: input.custom_rules ?? [],
    final_outbound: input.final_outbound ?? '',
    updated_at: new Date().toISOString(),
  }
  demoBindings[nodeId] = saved
  let apply_result: Schema['RoutingSyncResultItem'] | undefined
  if (input.apply) {
    demoAppliedHash[nodeId] = { hash: hashBinding(saved), at: new Date().toISOString() }
    apply_result = { node_id: nodeId, status: 'queued', job_id: `job-routing-${Date.now()}`, message: '已提交分流配置预检与热生效任务' }
  }
  return { ...buildDemoRoutingOverview(nodes), binding: saved, ...(apply_result ? { apply_result } : {}) }
}

export function demoSyncRoutingTemplates(input: Schema['RoutingSyncInput'], nodes: Node[]): RoutingTemplatesOverview {
  const overview = buildDemoRoutingOverview(nodes)
  const targets = input.node_ids?.length
    ? input.node_ids
    : overview.node_bindings.filter(b => b.sync_state === 'drifted').map(b => b.node_id)
  const sync_results: Schema['RoutingSyncResultItem'][] = targets.map(nodeId => {
    const node = nodes.find(n => n.id === nodeId)
    if (!node) return { node_id: nodeId, status: 'failed', message: '节点不存在' }
    if (node.agent_state !== 'online') return { node_id: nodeId, status: 'skipped', message: '节点 Agent 离线，上线后可再次同步' }
    const b = demoBindings[nodeId] ?? { node_id: nodeId, template_ids: [], outbound_map: {}, disabled_rule_ids: [], custom_rules: [] }
    demoAppliedHash[nodeId] = { hash: hashBinding(b), at: new Date().toISOString() }
    return { node_id: nodeId, status: 'queued', job_id: `job-routing-${nodeId}-${Date.now()}`, message: '已提交分流配置预检与热生效任务' }
  })
  return { ...buildDemoRoutingOverview(nodes), sync_results }
}
