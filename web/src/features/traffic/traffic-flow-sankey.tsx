import { useId, useMemo, useState } from 'react'
import { ArrowRight, Sparkles } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { formatBytes } from '@/shared/lib/format'
import { formatGeoLocation } from '@/shared/lib/ip-geo'
import { identifyService } from '@/shared/lib/service-intel'
import type { TrafficFilters } from '@/shared/lib/traffic'

type FlowStage = Schema['TrafficFlowLink']['stage']
type ColIndex = 0 | 1 | 2 | 3

type SankeyNode = {
  uid: string
  col: ColIndex
  rawKey: string
  label: string
  hoverTitle?: string
  subLabel?: string
  value: number
  bytes: bigint
  connections: number
  x: number
  y: number
  height: number
  color: string
  filterable: boolean
}

type SankeyEdge = {
  id: string
  stage: FlowStage
  srcUid: string
  dstUid: string
  bytes: bigint
  connections: number
  value: number
  path: string
  strokeWidth: number
  srcColor: string
  dstColor: string
  srcLabel: string
  dstLabel: string
}

const colTitles: Record<ColIndex, string> = {
  0: '发起来源 IP',
  1: '代理节点',
  2: '出站 / 策略',
  3: '目标域名 / 服务',
}

const colColors: Record<ColIndex, string[]> = {
  0: ['#0ea5e9', '#38bdf8', '#06b6d4', '#22d3ee', '#0284c7', '#67e8f9'],
  1: ['#6366f1', '#818cf8', '#4f46e5', '#a5b4fc', '#3b82f6', '#60a5fa'],
  2: ['#10b981', '#34d399', '#14b8a6', '#2dd4bf', '#059669', '#6ee7b7'],
  3: ['#f59e0b', '#fbbf24', '#fb7185', '#f472b6', '#a78bfa', '#c084fc'],
}

const OTHER_KEY = '__other__'
const UNKNOWN_KEY = '__unknown__'

function isSpecialKey(k: string): boolean {
  return k === OTHER_KEY || k === UNKNOWN_KEY
}

function isBlockedKey(k: string): boolean {
  const low = k.toLowerCase()
  return low === 'block' || low === 'reject'
}

function parseBigSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

function truncateText(text: string, max: number): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text
}

export type SankeySourceUserInfo = {
  label: string
  fullLabel: string
  count: number
}

export function TrafficFlowSankey({
  links,
  nodeNames,
  sourceGeoMap,
  sourceUserMap,
  onFilter,
}: {
  links: Schema['TrafficFlowLink'][]
  nodeNames: Map<string, string>
  sourceGeoMap?: Map<string, Schema['IPGeolocation']>
  sourceUserMap?: ReadonlyMap<string, SankeySourceUserInfo>
  onFilter: (patch: TrafficFilters) => void
}) {
  const gradPrefix = useId().replace(/:/g, '')
  const [hoveredNodeUid, setHoveredNodeUid] = useState<string | null>(null)
  const [hoveredEdgeId, setHoveredEdgeId] = useState<string | null>(null)

  const layout = useMemo(() => {
    if (!links.length) return null

    const W = 980
    const H = 330
    const padTop = 34
    const padBottom = 14
    const padX = 16
    const nodeW = 14
    const usableH = H - padTop - padBottom
    const colXs: Record<ColIndex, number> = {
      0: padX,
      1: Math.round(padX + (W - padX * 2 - nodeW) * 0.33),
      2: Math.round(padX + (W - padX * 2 - nodeW) * 0.66),
      3: W - padX - nodeW,
    }

    const stageToCols: Record<FlowStage, [ColIndex, ColIndex]> = {
      source_node: [0, 1],
      node_outbound: [1, 2],
      outbound_target: [2, 3],
    }

    type NodeAgg = {
      col: ColIndex
      rawKey: string
      inBytes: bigint
      outBytes: bigint
      inConns: number
      outConns: number
    }
    const nodeMap = new Map<string, NodeAgg>()
    const ensureNode = (col: ColIndex, rawKey: string) => {
      const uid = `${col}:${rawKey}`
      let n = nodeMap.get(uid)
      if (!n) {
        n = { col, rawKey, inBytes: 0n, outBytes: 0n, inConns: 0, outConns: 0 }
        nodeMap.set(uid, n)
      }
      return n
    }

    // Use bytes when available, fall back to connections so 0-byte blocked flows still draw cleanly.
    const anyBytes = links.some(l => parseBigSafe(l.bytes) > 0n)
    const parsedLinks = links.map((l, idx) => {
      const bytes = parseBigSafe(l.bytes)
      const weight = anyBytes ? Number(bytes) : l.connections
      const [c1, c2] = stageToCols[l.stage]
      const src = ensureNode(c1, l.source)
      const dst = ensureNode(c2, l.target)
      src.outBytes += bytes
      src.outConns += l.connections
      dst.inBytes += bytes
      dst.inConns += l.connections
      return { idx, ...l, bytes, weight: Math.max(0, weight), c1, c2 }
    })

    const totalFlowBytes = parsedLinks
      .filter(l => l.stage === 'source_node')
      .reduce((acc, l) => acc + l.bytes, 0n)

    const formatNodeDisplay = (col: ColIndex, rawKey: string): { label: string; hoverTitle?: string; subLabel?: string } => {
      if (rawKey === OTHER_KEY) return { label: '其余项汇总' }
      if (rawKey === UNKNOWN_KEY) {
        return { label: col === 0 ? '未记录来源' : col === 3 ? '未记录目标' : '未记录' }
      }
      if (col === 0) {
        const geo = sourceGeoMap?.get(rawKey)
        const geoShort = geo ? formatGeoLocation(geo) : undefined
        const userInfo = sourceUserMap?.get(rawKey)
        if (userInfo) {
          return {
            label: `${userInfo.label} · ${rawKey}`,
            hoverTitle: `${rawKey} · 用户：${userInfo.fullLabel}`,
            subLabel: geoShort || (userInfo.count > 1 ? userInfo.fullLabel : undefined),
          }
        }
        return { label: rawKey, subLabel: geoShort }
      }
      if (col === 1) {
        return { label: nodeNames.get(rawKey) ?? rawKey }
      }
      if (col === 3) {
        const svc = identifyService({ domain: rawKey.includes(':') ? undefined : rawKey, ip: rawKey })
        return { label: rawKey, subLabel: svc ? svc.name : undefined }
      }
      return { label: rawKey }
    }

    const nodesByCol: Record<ColIndex, SankeyNode[]> = { 0: [], 1: [], 2: [], 3: [] }
    const nodeByUid = new Map<string, SankeyNode>()

    for (const col of [0, 1, 2, 3] as ColIndex[]) {
      const colRaw = [...nodeMap.values()]
        .filter(n => n.col === col)
        .map(n => {
          const bytes = n.inBytes > n.outBytes ? n.inBytes : n.outBytes
          const connections = Math.max(n.inConns, n.outConns)
          const val = anyBytes ? Number(bytes) : connections
          return { ...n, bytes, connections, val }
        })
        .sort((a, b) => {
          if (a.rawKey === OTHER_KEY) return 1
          if (b.rawKey === OTHER_KEY) return -1
          if (b.val !== a.val) return b.val - a.val
          return b.connections - a.connections
        })

      const sumVal = colRaw.reduce((acc, n) => acc + n.val, 0) || 1
      const gap = colRaw.length > 1 ? Math.min(12, Math.max(6, Math.floor(48 / colRaw.length))) : 0
      const totalGap = gap * Math.max(0, colRaw.length - 1)
      const availH = Math.max(40, usableH - totalGap)

      // Guarantee a readable minimum height per node, then rescale if needed.
      const minH = 12
      const rawHeights = colRaw.map(n => Math.max(minH, (n.val / sumVal) * availH))
      const sumHeights = rawHeights.reduce((a, b) => a + b, 0)
      const scaleH = sumHeights > availH ? availH / sumHeights : 1

      let curY = padTop + Math.max(0, (usableH - (sumHeights * scaleH + totalGap)) / 2)
      colRaw.forEach((n, idx) => {
        const h = Math.max(6, rawHeights[idx] * scaleH)
        const disp = formatNodeDisplay(col, n.rawKey)
        let color = colColors[col][idx % colColors[col].length]
        if (n.rawKey === OTHER_KEY || n.rawKey === UNKNOWN_KEY) {
          color = '#64748b'
        } else if (col === 2 && isBlockedKey(n.rawKey)) {
          color = '#ef4444'
        }
        const node: SankeyNode = {
          uid: `${col}:${n.rawKey}`,
          col,
          rawKey: n.rawKey,
          label: disp.label,
          hoverTitle: disp.hoverTitle,
          subLabel: disp.subLabel,
          value: n.val,
          bytes: n.bytes,
          connections: n.connections,
          x: colXs[col],
          y: curY,
          height: h,
          color,
          filterable: !isSpecialKey(n.rawKey),
        }
        nodesByCol[col].push(node)
        nodeByUid.set(node.uid, node)
        curY += h + gap
      })
    }

    // Track cumulative vertical offsets for outgoing/incoming ribbons at each node.
    const outOffset = new Map<string, number>()
    const inOffset = new Map<string, number>()
    const outTotal = new Map<string, number>()
    const inTotal = new Map<string, number>()
    for (const l of parsedLinks) {
      const sUid = `${l.c1}:${l.source}`
      const dUid = `${l.c2}:${l.target}`
      outTotal.set(sUid, (outTotal.get(sUid) ?? 0) + l.weight)
      inTotal.set(dUid, (inTotal.get(dUid) ?? 0) + l.weight)
    }

    // Sort edges by source Y then destination Y to minimize ribbon crossings.
    const sortedLinks = [...parsedLinks].sort((a, b) => {
      const sA = nodeByUid.get(`${a.c1}:${a.source}`)?.y ?? 0
      const sB = nodeByUid.get(`${b.c1}:${b.source}`)?.y ?? 0
      if (a.c1 !== b.c1) return a.c1 - b.c1
      if (sA !== sB) return sA - sB
      const dA = nodeByUid.get(`${a.c2}:${a.target}`)?.y ?? 0
      const dB = nodeByUid.get(`${b.c2}:${b.target}`)?.y ?? 0
      return dA - dB
    })

    const edges: SankeyEdge[] = []
    for (const l of sortedLinks) {
      const sUid = `${l.c1}:${l.source}`
      const dUid = `${l.c2}:${l.target}`
      const sNode = nodeByUid.get(sUid)
      const dNode = nodeByUid.get(dUid)
      if (!sNode || !dNode) continue

      const sDenom = outTotal.get(sUid) || 1
      const dDenom = inTotal.get(dUid) || 1
      const sBand = (l.weight / sDenom) * sNode.height
      const dBand = (l.weight / dDenom) * dNode.height
      const thickness = Math.max(1.5, Math.min(sBand, dBand))

      const sOff = outOffset.get(sUid) ?? 0
      const dOff = inOffset.get(dUid) ?? 0
      outOffset.set(sUid, sOff + sBand)
      inOffset.set(dUid, dOff + dBand)

      const x0 = sNode.x + nodeW
      const y0 = sNode.y + sOff + sBand / 2
      const x1 = dNode.x
      const y1 = dNode.y + dOff + dBand / 2
      const mx = (x0 + x1) / 2
      const path = `M ${x0} ${y0} C ${mx} ${y0}, ${mx} ${y1}, ${x1} ${y1}`

      edges.push({
        id: `${l.stage}:${l.source}->${l.target}`,
        stage: l.stage,
        srcUid: sUid,
        dstUid: dUid,
        bytes: l.bytes,
        connections: l.connections,
        value: l.weight,
        path,
        strokeWidth: thickness,
        srcColor: sNode.color,
        dstColor: dNode.color,
        srcLabel: sNode.label,
        dstLabel: dNode.label,
      })
    }

    return {
      W,
      H,
      nodeW,
      colXs,
      nodes: [...nodeByUid.values()],
      edges,
      nodeByUid,
      totalFlowBytes,
      hasSourceUsers: Boolean(sourceUserMap && sourceUserMap.size > 0),
    }
  }, [links, nodeNames, sourceGeoMap, sourceUserMap])

  // Compute connected upstream + downstream subgraph for the hovered node or edge.
  const activeHighlight = useMemo(() => {
    if (!layout || (!hoveredNodeUid && !hoveredEdgeId)) return null
    const litNodes = new Set<string>()
    const litEdges = new Set<string>()

    const walkUpstream = (uid: string) => {
      for (const e of layout.edges) {
        if (e.dstUid === uid && !litEdges.has(e.id)) {
          litEdges.add(e.id)
          if (!litNodes.has(e.srcUid)) {
            litNodes.add(e.srcUid)
            walkUpstream(e.srcUid)
          }
        }
      }
    }
    const walkDownstream = (uid: string) => {
      for (const e of layout.edges) {
        if (e.srcUid === uid && !litEdges.has(e.id)) {
          litEdges.add(e.id)
          if (!litNodes.has(e.dstUid)) {
            litNodes.add(e.dstUid)
            walkDownstream(e.dstUid)
          }
        }
      }
    }

    if (hoveredEdgeId) {
      const edge = layout.edges.find(e => e.id === hoveredEdgeId)
      if (edge) {
        litEdges.add(edge.id)
        litNodes.add(edge.srcUid)
        litNodes.add(edge.dstUid)
        walkUpstream(edge.srcUid)
        walkDownstream(edge.dstUid)
      }
    } else if (hoveredNodeUid) {
      litNodes.add(hoveredNodeUid)
      walkUpstream(hoveredNodeUid)
      walkDownstream(hoveredNodeUid)
    }

    return { litNodes, litEdges }
  }, [layout, hoveredNodeUid, hoveredEdgeId])

  const hoveredInfo = useMemo(() => {
    if (!layout) return null
    if (hoveredEdgeId) {
      const e = layout.edges.find(item => item.id === hoveredEdgeId)
      if (!e) return null
      const pct = layout.totalFlowBytes > 0n ? Math.min(100, Number((e.bytes * 1000n) / layout.totalFlowBytes) / 10) : 0
      return {
        title: `${e.srcLabel} → ${e.dstLabel}`,
        bytes: e.bytes,
        connections: e.connections,
        pct,
        hint: '悬停流带已高亮端到端完整路径',
      }
    }
    if (hoveredNodeUid) {
      const n = layout.nodeByUid.get(hoveredNodeUid)
      if (!n) return null
      const pct = layout.totalFlowBytes > 0n ? Math.min(100, Number((n.bytes * 1000n) / layout.totalFlowBytes) / 10) : 0
      const baseTitle = n.hoverTitle || n.label
      return {
        title: n.subLabel ? `${baseTitle}（${n.subLabel}）` : baseTitle,
        bytes: n.bytes,
        connections: n.connections,
        pct,
        hint: n.filterable ? '点击此节点块可立即筛选下方连接明细' : '其余项汇总',
      }
    }
    return null
  }, [layout, hoveredNodeUid, hoveredEdgeId])

  const handleClickNode = (node: SankeyNode) => {
    if (!node.filterable) return
    if (node.col === 0) {
      onFilter({ conn_source_ip: node.rawKey })
    } else if (node.col === 1) {
      onFilter({ node: node.rawKey })
    } else if (node.col === 2) {
      onFilter({ outbound: node.rawKey })
    } else if (node.col === 3) {
      // Distinguish IP literal vs domain
      const isIp = /^(\d{1,3}\.){3}\d{1,3}$/.test(node.rawKey) || node.rawKey.includes(':')
      onFilter(isIp ? { conn_ip: node.rawKey } : { conn_domain: node.rawKey })
    }
  }

  if (!layout) {
    return (
      <div className="grid h-64 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/15 text-sm text-muted-foreground">
        当前筛选条件下暂无可绘制的端到端流量路径。
      </div>
    )
  }

  return (
    <div className="space-y-2.5">
      <div className="flex min-h-8 flex-wrap items-center justify-between gap-2 rounded-lg border border-border/60 bg-muted/20 px-3 py-1.5 text-xs">
        {hoveredInfo ? (
          <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
            <span className="truncate font-semibold text-foreground">{hoveredInfo.title}</span>
            <span className="tabular-nums font-medium text-primary">
              {formatBytes(hoveredInfo.bytes.toString())} ({hoveredInfo.pct}%)
            </span>
            <span className="tabular-nums text-muted-foreground">
              {hoveredInfo.connections.toLocaleString()} 条连接
            </span>
            <span className="hidden text-[11px] text-muted-foreground sm:inline">· {hoveredInfo.hint}</span>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
            <Sparkles size={13} className="shrink-0 text-primary" aria-hidden />
            <span>端到端流量路径：</span>
            <span className="inline-flex items-center gap-1 font-medium text-foreground">
              发起来源 <ArrowRight size={11} className="text-muted-foreground" />
              节点 <ArrowRight size={11} className="text-muted-foreground" />
              出站策略 <ArrowRight size={11} className="text-muted-foreground" />
              目标服务
            </span>
            <span className="hidden text-[11px] sm:inline">· 悬停追踪整条链路，点击节点块即刻筛选</span>
          </div>
        )}
      </div>

      <div className="text-[11px] text-muted-foreground sm:hidden">← 左右滑动查看完整 4 阶流向图，点击节点筛选 →</div>
      <div className="overflow-x-auto rounded-xl border border-border/70 bg-card/60 p-2">
        <svg
          viewBox={`0 0 ${layout.W} ${layout.H}`}
          className="h-[310px] w-full min-w-[680px] select-none"
          role="img"
          aria-label="端到端流量路径桑基流向图"
        >
          <defs>
            {layout.edges.map((edge, idx) => (
              <linearGradient
                key={edge.id}
                id={`${gradPrefix}-e-${idx}`}
                gradientUnits="userSpaceOnUse"
                x1={layout.nodeByUid.get(edge.srcUid)?.x ?? 0}
                x2={layout.nodeByUid.get(edge.dstUid)?.x ?? layout.W}
              >
                <stop offset="0%" stopColor={edge.srcColor} />
                <stop offset="100%" stopColor={edge.dstColor} />
              </linearGradient>
            ))}
          </defs>

          {/* Column headers */}
          {([0, 1, 2, 3] as ColIndex[]).map(col => {
            const rightAligned = col === 2 || col === 3
            const headerLabel = col === 0 && layout.hasSourceUsers ? '发起来源（用户 / IP）' : colTitles[col]
            return (
              <text
                key={`hdr-${col}`}
                x={rightAligned ? layout.colXs[col] + layout.nodeW : layout.colXs[col]}
                y={18}
                textAnchor={rightAligned ? 'end' : 'start'}
                className="fill-muted-foreground text-[11px] font-medium"
              >
                {headerLabel}
              </text>
            )
          })}

          {/* Flow ribbons */}
          <g>
            {layout.edges.map((edge, idx) => {
              const isLit = !activeHighlight || activeHighlight.litEdges.has(edge.id)
              const isDirect = hoveredEdgeId === edge.id
              return (
                <path
                  key={edge.id}
                  d={edge.path}
                  fill="none"
                  stroke={`url(#${gradPrefix}-e-${idx})`}
                  strokeWidth={edge.strokeWidth}
                  strokeOpacity={isDirect ? 0.82 : isLit ? (activeHighlight ? 0.58 : 0.32) : 0.06}
                  className="cursor-pointer transition-[stroke-opacity] duration-200"
                  onMouseEnter={() => {
                    setHoveredNodeUid(null)
                    setHoveredEdgeId(edge.id)
                  }}
                  onMouseLeave={() => setHoveredEdgeId(null)}
                />
              )
            })}
          </g>

          {/* Nodes & labels */}
          <g>
            {layout.nodes.map(node => {
              const isLit = !activeHighlight || activeHighlight.litNodes.has(node.uid)
              const isRightAligned = node.col === 2 || node.col === 3
              const labelX = isRightAligned ? node.x - 8 : node.x + layout.nodeW + 8
              const midY = node.y + node.height / 2
              const showLabel = node.height >= 13
              const showSub = Boolean(node.subLabel && node.height >= 26)
              const maxChars = node.col === 0 ? 28 : node.col === 3 ? 22 : 16
              return (
                <g
                  key={node.uid}
                  role={node.filterable ? 'button' : undefined}
                  tabIndex={node.filterable ? 0 : undefined}
                  aria-label={node.filterable ? `按 ${node.hoverTitle || node.label} 筛选连接` : undefined}
                  className={node.filterable ? 'cursor-pointer outline-none' : 'cursor-default'}
                  style={{ opacity: isLit ? 1 : 0.22, transition: 'opacity 180ms ease' }}
                  onMouseEnter={() => {
                    setHoveredEdgeId(null)
                    setHoveredNodeUid(node.uid)
                  }}
                  onMouseLeave={() => setHoveredNodeUid(null)}
                  onFocus={() => {
                    setHoveredEdgeId(null)
                    setHoveredNodeUid(node.uid)
                  }}
                  onBlur={() => setHoveredNodeUid(null)}
                  onKeyDown={e => {
                    if (node.filterable && (e.key === 'Enter' || e.key === ' ')) {
                      e.preventDefault()
                      handleClickNode(node)
                    }
                  }}
                  onClick={() => handleClickNode(node)}
                >
                  <title>{`${node.hoverTitle || node.label}${node.subLabel ? ` (${node.subLabel})` : ''} · ${formatBytes(node.bytes.toString())} · ${node.connections} 条连接`}</title>
                  <rect
                    x={node.x}
                    y={node.y}
                    width={layout.nodeW}
                    height={node.height}
                    rx={4}
                    fill={node.color}
                  />
                  {showLabel && (
                    <text
                      x={labelX}
                      y={showSub ? midY - 4 : midY + 4}
                      textAnchor={isRightAligned ? 'end' : 'start'}
                      className="fill-foreground text-[11.5px] font-medium"
                    >
                      {truncateText(node.label, maxChars)}
                    </text>
                  )}
                  {showSub && (
                    <text
                      x={labelX}
                      y={midY + 10}
                      textAnchor={isRightAligned ? 'end' : 'start'}
                      className="fill-muted-foreground text-[10px]"
                    >
                      {truncateText(`${node.subLabel} · ${formatBytes(node.bytes.toString())}`, maxChars + 4)}
                    </text>
                  )}
                </g>
              )
            })}
          </g>
        </svg>
      </div>
    </div>
  )
}
