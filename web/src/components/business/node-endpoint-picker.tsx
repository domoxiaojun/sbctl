import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Button as AntButton, Checkbox as AntCheckbox, Empty, Input as AntInput, Space, Tag, Select } from 'antd'
import { ArrowUpRight, Search, Server } from 'lucide-react'
import type { Node, Schema } from '@/api/types'
import { grantableNodeEndpoints, normalizeEndpointGrants, type EndpointGrant } from '@/lib/grants'
import { grantScope, selectionSize } from '@/lib/grant-scope'

export function NodeEndpointPicker({
  nodes,
  groups,
  selectedGroups,
  selectedEndpoints,
  disabled,
  onChange,
  onNavigateAway,
}: {
  nodes: Node[]
  groups: Schema['Group'][]
  selectedGroups: string[]
  selectedEndpoints: EndpointGrant[]
  disabled?: boolean
  onChange: (nextGroups: string[], nextEndpoints: EndpointGrant[]) => void
  onNavigateAway?: () => void
}) {
  const [searchText, setSearchText] = useState('')

  const groupCoveredNodes = useMemo(() => {
    const map = new Map<string, string[]>()
    for (const g of groups) {
      if (!selectedGroups.includes(g.id)) continue
      for (const nid of g.node_ids) {
        const list = map.get(nid) ?? []
        list.push(g.id)
        map.set(nid, list)
      }
    }
    return map
  }, [groups, selectedGroups])

  const directByNode = useMemo(() => {
    const map = new Map<string, Set<string>>()
    for (const ep of selectedEndpoints) {
      const set = map.get(ep.node_id) ?? new Set<string>()
      set.add(ep.inbound_id || '*')
      map.set(ep.node_id, set)
    }
    return map
  }, [selectedEndpoints])

  const regionNames = useMemo(() => new Intl.DisplayNames(['zh-CN'], { type: 'region' }), [])
  const regionTitle = (code: string) => /^[a-z]{2}$/i.test(code) ? regionNames.of(code.toUpperCase()) || code : code
  const [region, setRegion] = useState('')
  const [protocol, setProtocol] = useState('')
  const regions = [...new Set(nodes.map(n => n.region).filter(Boolean))].sort()
  const protocols = [...new Set(nodes.flatMap(n => grantableNodeEndpoints(n).map(ep => ep.protocol)))].sort()
  const { filteredNodes, targets } = useMemo(() => grantScope(nodes, region, protocol, searchText), [nodes, region, protocol, searchText])
  const scoped = Boolean(protocol || searchText.trim())
  const visibleIds = new Set(targets.map(ep => ep.node_id + '/' + ep.inbound_id))
  const visibleEntries = (n: Node) => grantableNodeEndpoints(n).filter(ep => !scoped || n.enabled === false || visibleIds.has(n.id + '/' + ep.inbound_id))
  const selected = selectionSize(nodes, groupCoveredNodes, directByNode)
  const label = [regionTitle(region), protocol.toUpperCase(), searchText.trim() && '搜索结果'].filter(Boolean).join(' · ') || '全网'
  const appendScope = () => onChange(selectedGroups, normalizeEndpointGrants([
    ...selectedEndpoints, ...targets.filter(t => !groupCoveredNodes.has(t.node_id)),
  ]))

  // Expand groups covering a node into explicit per-endpoint direct grants so
  // the administrator can uncheck a single node or a single protocol seamlessly.
  const detachCoveringGroups = (targetNodeId: string): { nextGroups: string[]; baseDirect: EndpointGrant[] } => {
    const covering = new Set(groupCoveredNodes.get(targetNodeId) ?? [])
    if (covering.size === 0) {
      return { nextGroups: selectedGroups, baseDirect: [...selectedEndpoints] }
    }
    const nextGroups = selectedGroups.filter(gid => !covering.has(gid))
    const stillGroupCovered = new Set(
      groups.filter(g => nextGroups.includes(g.id)).flatMap(g => g.node_ids),
    )
    const expanded: EndpointGrant[] = [...selectedEndpoints]
    for (const g of groups) {
      if (!covering.has(g.id)) continue
      for (const nid of g.node_ids) {
        if (stillGroupCovered.has(nid)) continue
        const node = nodes.find(n => n.id === nid)
        if (!node || node.enabled === false) continue
        for (const ep of grantableNodeEndpoints(node)) {
          expanded.push({ node_id: nid, inbound_id: ep.inbound_id })
        }
      }
    }
    return { nextGroups, baseDirect: normalizeEndpointGrants(expanded) }
  }

  const toggleNode = (node: Node, check: boolean) => {
    const grantable = visibleEntries(node)
    if (scoped) {
      const visible = new Set(grantable.map(ep => ep.inbound_id))
      if (check) {
        onChange(selectedGroups, normalizeEndpointGrants([...selectedEndpoints, ...targets.filter(ep => ep.node_id === node.id)]))
        return
      }
      const { nextGroups, baseDirect } = detachCoveringGroups(node.id)
      const remaining = baseDirect.filter(ep => ep.node_id !== node.id || (ep.inbound_id !== '*' && !visible.has(ep.inbound_id)))
      if (baseDirect.some(ep => ep.node_id === node.id && ep.inbound_id === '*')) {
        for (const ep of grantableNodeEndpoints(node)) {
          if (!visible.has(ep.inbound_id)) remaining.push({node_id: node.id, inbound_id: ep.inbound_id})
        }
      }
      onChange(nextGroups, normalizeEndpointGrants(remaining))
      return
    }
    if (check) {
      if (grantable.length === 0) return
      const next = normalizeEndpointGrants([
        ...selectedEndpoints.filter(ep => ep.node_id !== node.id),
        { node_id: node.id, inbound_id: '*' },
      ])
      onChange(selectedGroups, next)
      return
    }
    const { nextGroups, baseDirect } = detachCoveringGroups(node.id)
    const nextDirect = baseDirect.filter(ep => ep.node_id !== node.id)
    onChange(nextGroups, normalizeEndpointGrants(nextDirect))
  }

  const toggleInbound = (node: Node, inboundId: string, check: boolean) => {
    const grantable = grantableNodeEndpoints(node)
    if (check) {
      const next = normalizeEndpointGrants([...selectedEndpoints, { node_id: node.id, inbound_id: inboundId }])
      onChange(selectedGroups, next)
      return
    }
    const { nextGroups, baseDirect } = detachCoveringGroups(node.id)
    const hadWildcard = baseDirect.some(ep => ep.node_id === node.id && ep.inbound_id === '*')
    let nextDirect = baseDirect.filter(ep => !(ep.node_id === node.id && (ep.inbound_id === inboundId || ep.inbound_id === '*')))
    if (hadWildcard) {
      for (const ep of grantable) {
        if (ep.inbound_id !== inboundId) {
          nextDirect.push({ node_id: node.id, inbound_id: ep.inbound_id })
        }
      }
    }
    nextDirect = normalizeEndpointGrants(nextDirect)
    onChange(nextGroups, nextDirect)
  }

  return (
    <div className="space-y-3" aria-label="按节点与协议直选">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm font-medium">按节点与协议精细勾选</div>
        <span role="status" className="text-xs tabular-nums text-primary">已选 {selected.nodes} 台 · {selected.entries} 个可用入口</span>
      </div>
      <div className="grid grid-cols-2 gap-2">
        <Select virtual={false} aria-label="授权地区" value={region} disabled={disabled} onChange={setRegion} options={[{ value: '', label: '全部地区' }, ...regions.map(value => ({value, label: regionTitle(value)}))]} />
        <Select virtual={false} aria-label="授权协议" value={protocol} disabled={disabled} onChange={setProtocol} options={[{ value: '', label: '全部协议' }, ...protocols.map(value => ({value, label: value.toUpperCase()}))]} />
      </div>
      <AntInput
        size="small"
        allowClear
        prefix={<Search size={13} className="text-muted-foreground" />}
        placeholder="搜索节点名称、地区或协议…"
        value={searchText}
        disabled={disabled}
        onChange={e => setSearchText(e.target.value)}
      />
      <div className="rounded-lg bg-muted/60 p-3 space-y-2">
        <div className="flex flex-wrap items-center gap-2">
          <AntButton disabled={disabled || !targets.length} onClick={() => onChange([], targets)}>仅选{label} · {targets.length} 个入口</AntButton>
          <AntButton disabled={disabled || !targets.length} onClick={appendScope}>追加所选范围</AntButton>
          <AntButton type="link" disabled={disabled || !selectedEndpoints.length} onClick={() => onChange(selectedGroups, [])}>清空直选</AntButton>
        </div>
        <p className="text-xs text-muted-foreground">仅选会替换已有节点组与直选。{scoped ? '勾选节点只影响当前匹配的入口。' : '批量操作仅选当前入口，单独勾选整台节点会包含后续新建的协议入口。'}</p>
      </div>
      {filteredNodes.length === 0 ? (
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="暂无匹配节点" className="!my-4" />
      ) : (
        <div className="max-h-72 space-y-2.5 overflow-y-auto pr-1">
          {filteredNodes.map(node => {
            const grantable = visibleEntries(node)
            const isPaused = node.enabled === false
            const coveredByGroup = !isPaused && groupCoveredNodes.has(node.id)
            const directSet = directByNode.get(node.id) ?? new Set<string>()
            const hasWildcard = directSet.has('*')
            const checkedIds = new Set<string>()
            if (!isPaused) {
              for (const ep of grantable) {
                if (coveredByGroup || hasWildcard || directSet.has(ep.inbound_id)) {
                  checkedIds.add(ep.inbound_id)
                }
              }
            }
            const allChecked = grantable.length > 0 && checkedIds.size === grantable.length
            const partialChecked = checkedIds.size > 0 && checkedIds.size < grantable.length
            return (
              <div
                key={node.id}
                className={`rounded-lg border p-3 transition-colors ${checkedIds.size > 0 ? 'border-primary/50 bg-primary/[0.03]' : 'bg-background'} ${isPaused ? 'opacity-65' : ''}`}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <AntCheckbox
                    checked={allChecked}
                    indeterminate={partialChecked}
                    disabled={disabled || isPaused || grantable.length === 0}
                    onChange={e => toggleNode(node, e.target.checked)}
                  >
                    <span className="inline-flex flex-wrap items-center gap-1.5 text-sm font-medium">
                      <Server size={13} className="text-muted-foreground" />
                      <span>{node.name}</span>
                      <code className="text-[11px] font-normal text-muted-foreground">{node.id}</code>
                    </span>
                  </AntCheckbox>
                  <Space size={4} wrap>
                    {isPaused && <Tag className="!m-0">已暂停</Tag>}
                    {!isPaused && node.status === 'offline' && <Tag color="warning" className="!m-0">离线</Tag>}
                    {coveredByGroup && grantable.length > 0 && <Tag color="cyan" className="!m-0">随组授权</Tag>}
                    {!coveredByGroup && hasWildcard && grantable.length > 0 && <Tag color="blue" className="!m-0">整节点直选</Tag>}
                    {!coveredByGroup && !hasWildcard && checkedIds.size > 0 && (
                      <Tag color="geekblue" className="!m-0">已选 {checkedIds.size}/{grantable.length}</Tag>
                    )}
                  </Space>
                </div>

                {grantable.length > 0 ? (
                  <div className="mt-2.5 flex flex-wrap gap-2 pl-6">
                    {grantable.map(ep => {
                      const isChecked = checkedIds.has(ep.inbound_id)
                      return (
                        <AntCheckbox
                          key={ep.inbound_id}
                          checked={isChecked}
                          disabled={disabled || isPaused}
                          onChange={e => toggleInbound(node, ep.inbound_id, e.target.checked)}
                        >
                          <span className="inline-flex items-center gap-1 text-xs">
                            <Tag color={isChecked ? 'blue' : 'default'} className="!m-0 !px-1.5 !text-[11px]">{ep.protocol.toUpperCase()}</Tag>
                            <span className="font-mono">{ep.tag}</span>
                            {ep.port > 0 && <span className="text-muted-foreground tabular-nums">:{ep.port}</span>}
                          </span>
                        </AntCheckbox>
                      )
                    })}
                  </div>
                ) : (
                  <div className="mt-2 flex flex-wrap items-center justify-between gap-2 pl-6 text-xs text-muted-foreground">
                    <span>
                      {isPaused
                        ? '节点已暂停，恢复启用后方可授权。'
                        : node.config_external_drift ? '等待节点配置同步后即可授权。' : '该节点暂无可授权的协议入口。'}
                    </span>
                    {!isPaused && (
                      <Link
                        to="/nodes/$nodeId"
                        params={{ nodeId: node.id }}
                        search={{ node_view: 'config' }}
                        onClick={onNavigateAway}
                        className="inline-flex items-center gap-0.5 font-medium text-primary hover:underline"
                      >
                        查看协议入口 <ArrowUpRight size={12} />
                      </Link>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
