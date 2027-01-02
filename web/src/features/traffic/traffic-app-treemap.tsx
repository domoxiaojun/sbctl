import { useMemo, useState } from 'react'
import { Segmented } from 'antd'
import { Layers, Sparkles } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { formatBytes } from '@/shared/lib/format'
import { identifyService, type ServiceMatch } from '@/shared/lib/service-intel'
import { sharePercent } from '@/shared/lib/connection-analysis'
import type { TrafficFilters } from '@/shared/lib/traffic'

type TreemapInput = {
  id: string
  name: string
  subtitle?: string
  categoryLabel: string
  tone: ServiceMatch['tone']
  bytes: bigint
  upload: bigint
  download: bigint
  connections: number
  value: number
  filterPatch?: TrafficFilters
  filterHint?: string
  domains: string[]
}

function truncateVisual(text: string, maxUnits: number): string {
  let width = 0
  let cut = 0
  for (const ch of text) {
    const w = ch.charCodeAt(0) > 0xff ? 1.85 : 1
    if (width + w > maxUnits) {
      return `${text.slice(0, Math.max(1, cut - 1))}…`
    }
    width += w
    cut += ch.length
  }
  return text
}

function parseBigSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

type RectNode = TreemapInput & {
  x: number
  y: number
  w: number
  h: number
}

const toneFills: Record<ServiceMatch['tone'], { bg: string; border: string; accent: string }> = {
  cyan: { bg: 'rgba(6, 182, 212, 0.22)', border: 'rgba(34, 211, 238, 0.48)', accent: '#22d3ee' },
  violet: { bg: 'rgba(139, 92, 246, 0.22)', border: 'rgba(167, 139, 250, 0.48)', accent: '#a78bfa' },
  rose: { bg: 'rgba(244, 63, 94, 0.22)', border: 'rgba(251, 113, 133, 0.48)', accent: '#fb7185' },
  emerald: { bg: 'rgba(16, 185, 129, 0.22)', border: 'rgba(52, 211, 153, 0.48)', accent: '#34d399' },
  amber: { bg: 'rgba(245, 158, 11, 0.22)', border: 'rgba(251, 191, 36, 0.48)', accent: '#fbbf24' },
  blue: { bg: 'rgba(59, 130, 246, 0.22)', border: 'rgba(96, 165, 250, 0.48)', accent: '#60a5fa' },
  slate: { bg: 'rgba(100, 116, 139, 0.20)', border: 'rgba(148, 163, 184, 0.42)', accent: '#94a3b8' },
}

/**
 * Pure squarified treemap layout (Bruls, Huizing, van Wijk) returning pixel rects
 * inside [x, y, w, h] with aspect ratios close to 1:1.
 */
function squarifyLayout(items: TreemapInput[], x: number, y: number, w: number, h: number): RectNode[] {
  const valid = items.filter(it => it.value > 0)
  if (!valid.length || w <= 0 || h <= 0) return []
  const sum = valid.reduce((a, b) => a + b.value, 0)
  const scale = (w * h) / sum
  const scaled = valid.map(it => ({ ...it, area: it.value * scale }))

  const out: RectNode[] = []
  let cx = x
  let cy = y
  let cw = w
  let ch = h
  let idx = 0

  const worstRatio = (row: Array<{ area: number }>, side: number): number => {
    if (!row.length || side <= 0) return Infinity
    let s = 0
    let maxA = 0
    let minA = Infinity
    for (const r of row) {
      s += r.area
      if (r.area > maxA) maxA = r.area
      if (r.area < minA) minA = r.area
    }
    const s2 = s * s
    const w2 = side * side
    return Math.max((w2 * maxA) / s2, s2 / (w2 * minA))
  }

  while (idx < scaled.length) {
    const shortSide = Math.min(cw, ch)
    const row = [scaled[idx]]
    idx++
    while (idx < scaled.length) {
      const next = [...row, scaled[idx]]
      if (worstRatio(next, shortSide) <= worstRatio(row, shortSide)) {
        row.push(scaled[idx])
        idx++
      } else {
        break
      }
    }

    const rowArea = row.reduce((a, b) => a + b.area, 0)
    const horizontal = cw >= ch
    if (horizontal) {
      const stripW = ch > 0 ? rowArea / ch : 0
      let ry = cy
      for (const item of row) {
        const rh = stripW > 0 ? item.area / stripW : 0
        out.push({ ...item, x: cx, y: ry, w: stripW, h: rh })
        ry += rh
      }
      cx += stripW
      cw = Math.max(0, cw - stripW)
    } else {
      const stripH = cw > 0 ? rowArea / cw : 0
      let rx = cx
      for (const item of row) {
        const rw = stripH > 0 ? item.area / stripH : 0
        out.push({ ...item, x: rx, y: cy, w: rw, h: stripH })
        rx += rw
      }
      cy += stripH
      ch = Math.max(0, ch - stripH)
    }
  }
  return out
}

export function TrafficAppTreemap({
  domains,
  destinationIps,
  onFilter,
}: {
  domains?: Schema['TrafficConnectionSummary'][]
  destinationIps?: Schema['TrafficConnectionSummary'][]
  onFilter: (patch: TrafficFilters) => void
}) {
  const [groupMode, setGroupMode] = useState<'app' | 'domain'>('app')
  const [hoveredId, setHoveredId] = useState<string | null>(null)

  const { rects, totalBytesBig, categoryBreakdown } = useMemo(() => {
    const sourceRows = (domains && domains.length > 0 ? domains : destinationIps) ?? []
    const isIpFallback = !(domains && domains.length > 0)
    const buckets = new Map<string, TreemapInput>()

    for (const row of sourceRows) {
      if (!row.name) continue
      const up = parseBigSafe(row.upload_bytes)
      const down = parseBigSafe(row.download_bytes)
      const tot = up + down
      const svc = isIpFallback
        ? identifyService({ ip: row.name, geo: row.geo })
        : identifyService({ domain: row.name })

      let key: string
      let name: string
      let categoryLabel: string
      let tone: ServiceMatch['tone']
      let filterPatch: TrafficFilters | undefined
      let filterHint: string | undefined

      if (groupMode === 'app' && svc) {
        key = `svc:${svc.id}`
        name = svc.name
        categoryLabel = svc.categoryLabel
        tone = svc.tone
        filterPatch = isIpFallback ? { conn_ip: row.name } : { conn_domain: row.name }
        filterHint = `点击筛选主力目标 ${row.name}`
      } else {
        key = `raw:${row.name}`
        name = row.name
        categoryLabel = svc ? svc.categoryLabel : isIpFallback ? '直连 IP' : '其他域名'
        tone = svc ? svc.tone : 'slate'
        filterPatch = isIpFallback ? { conn_ip: row.name } : { conn_domain: row.name }
        filterHint = `点击筛选 ${row.name}`
      }

      const prev = buckets.get(key)
      if (prev) {
        prev.bytes += tot
        prev.upload += up
        prev.download += down
        prev.connections += row.connections
        if (!prev.domains.includes(row.name)) prev.domains.push(row.name)
      } else {
        buckets.set(key, {
          id: key,
          name,
          subtitle: svc && groupMode === 'domain' ? svc.name : undefined,
          categoryLabel,
          tone,
          bytes: tot,
          upload: up,
          download: down,
          connections: row.connections,
          value: 0,
          filterPatch,
          filterHint,
          domains: [row.name],
        })
      }
    }

    // For multi-domain app buckets, if all domains share a recognizable brand token (e.g. "tiktok"),
    // use fuzzy query so clicking filters all domains of that app; otherwise clarify filtering the primary domain.
    if (groupMode === 'app' && !isIpFallback) {
      for (const b of buckets.values()) {
        if (b.domains.length > 1 && b.id.startsWith('svc:')) {
          const token = b.id.slice(4)
          if (token.length >= 3 && b.domains.every(d => d.toLowerCase().includes(token))) {
            b.filterPatch = { conn_q: token }
            b.filterHint = `点击按关键词 "${token}" 筛选全部 ${b.domains.length} 个域名`
          } else {
            b.filterHint = `点击筛选主力域名 ${b.domains[0]}（共含 ${b.domains.length} 个域名）`
          }
        }
      }
    }

    const sorted = [...buckets.values()].sort((a, b) => (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : b.connections - a.connections))
    const anyBytes = sorted.some(b => b.bytes > 0n)
    const grandTotal = sorted.reduce((acc, b) => acc + b.bytes, 0n)

    // Keep top 16 tiles and fold long tail into a single crisp tile.
    const top = sorted.slice(0, 16)
    const rest = sorted.slice(16)
    if (rest.length > 0) {
      const restBytes = rest.reduce((a, b) => a + b.bytes, 0n)
      const restUp = rest.reduce((a, b) => a + b.upload, 0n)
      const restDown = rest.reduce((a, b) => a + b.download, 0n)
      const restConns = rest.reduce((a, b) => a + b.connections, 0)
      top.push({
        id: '__tail__',
        name: `其他 ${rest.length} 项`,
        categoryLabel: '长尾汇总',
        tone: 'slate',
        bytes: restBytes,
        upload: restUp,
        download: restDown,
        connections: restConns,
        value: 0,
        domains: rest.slice(0, 5).map(r => r.name),
      })
    }

    const weighted = top.map(it => ({
      ...it,
      value: anyBytes ? Number(it.bytes) : it.connections,
    }))

    // Category summary strip
    const catMap = new Map<string, { label: string; tone: ServiceMatch['tone']; bytes: bigint }>()
    for (const it of sorted) {
      const cur = catMap.get(it.categoryLabel)
      if (cur) cur.bytes += it.bytes
      else catMap.set(it.categoryLabel, { label: it.categoryLabel, tone: it.tone, bytes: it.bytes })
    }
    const catList = [...catMap.values()].sort((a, b) => (b.bytes > a.bytes ? 1 : b.bytes < a.bytes ? -1 : 0))

    return {
      rects: squarifyLayout(weighted, 0, 0, 960, 290),
      totalBytesBig: grandTotal,
      categoryBreakdown: catList,
    }
  }, [domains, destinationIps, groupMode])

  const hovered = rects.find(r => r.id === hoveredId)

  if (!rects.length) {
    return (
      <div className="grid h-64 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/15 text-sm text-muted-foreground">
        当前筛选条件下暂无可绘制的应用/域名矩形树图数据。
      </div>
    )
  }

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2 text-xs">
          {hovered ? (
            <>
              <span className="font-semibold text-foreground">{hovered.name}</span>
              <span className="rounded-full bg-muted px-2 py-0.5 text-[10.5px] text-muted-foreground">{hovered.categoryLabel}</span>
              <span className="font-semibold text-primary tabular-nums">
                {formatBytes(hovered.bytes.toString())} ({sharePercent(hovered.bytes, totalBytesBig)}%)
              </span>
              <span className="text-muted-foreground tabular-nums">
                ↓ {formatBytes(hovered.download.toString())} · ↑ {formatBytes(hovered.upload.toString())} · {hovered.connections.toLocaleString()} 条
              </span>
              {hovered.domains.length > 1 && (
                <span className="hidden text-[11px] text-muted-foreground md:inline">
                  含 {hovered.domains.slice(0, 3).join('、')}{hovered.domains.length > 3 ? ` 等 ${hovered.domains.length} 个域名` : ''}
                </span>
              )}
              {hovered.filterHint && (
                <span className="hidden text-[11px] text-primary/90 lg:inline">· {hovered.filterHint}</span>
              )}
            </>
          ) : (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
              <span className="inline-flex items-center gap-1 font-medium text-foreground">
                <Sparkles size={12} className="text-primary" />
                应用流量版图
              </span>
              {categoryBreakdown.slice(0, 5).map(cat => (
                <span key={cat.label} className="inline-flex items-center gap-1.5 text-[11px] tabular-nums">
                  <span className="h-2 w-2 rounded-sm" style={{ background: toneFills[cat.tone].accent }} />
                  <span>{cat.label}</span>
                  <strong className="text-foreground">{sharePercent(cat.bytes, totalBytesBig)}%</strong>
                </span>
              ))}
            </div>
          )}
        </div>

        <Segmented
          size="small"
          aria-label="树图聚类模式"
          value={groupMode}
          onChange={v => setGroupMode(v as 'app' | 'domain')}
          options={[
            { value: 'app', label: <span className="inline-flex items-center gap-1"><Layers size={11} />按应用聚合</span> },
            { value: 'domain', label: '按原始域名' },
          ]}
        />
      </div>

      <div className="text-[11px] text-muted-foreground sm:hidden">← 左右滑动查看完整矩形树图，点击色块下钻筛选 →</div>
      <div className="overflow-x-auto rounded-xl border border-border/70 bg-card/50 p-1.5">
        <svg viewBox="0 0 960 290" className="h-[250px] w-full min-w-[540px] select-none sm:h-[290px]" role="img" aria-label="应用与域名流量矩形树图">
          {rects.map(tile => {
            const pad = 2.5
            const tx = tile.x + pad
            const ty = tile.y + pad
            const tw = Math.max(0, tile.w - pad * 2)
            const th = Math.max(0, tile.h - pad * 2)
            if (tw < 2 || th < 2) return null
            const palette = toneFills[tile.tone]
            const pct = sharePercent(tile.bytes, totalBytesBig)
            const isHovered = hoveredId === tile.id
            const dimmed = Boolean(hoveredId && !isHovered)
            const showLarge = tw >= 120 && th >= 58
            const showMedium = !showLarge && tw >= 70 && th >= 36
            const maxUnits = Math.max(4, Math.floor((tw - 18) / (showLarge ? 7.6 : 6.8)))
            const label = truncateVisual(tile.name, maxUnits)
            const interactive = Boolean(tile.filterPatch)
            return (
              <g
                key={tile.id}
                role={interactive ? 'button' : undefined}
                tabIndex={interactive ? 0 : undefined}
                aria-label={interactive ? `${tile.name} ${formatBytes(tile.bytes.toString())} (${pct}%)，${tile.filterHint ?? '点击筛选'}` : undefined}
                className={interactive ? 'cursor-pointer outline-none focus-visible:opacity-100' : 'cursor-default'}
                style={{ opacity: dimmed ? 0.45 : 1, transition: 'opacity 160ms ease' }}
                onMouseEnter={() => setHoveredId(tile.id)}
                onMouseLeave={() => setHoveredId(null)}
                onFocus={() => setHoveredId(tile.id)}
                onBlur={() => setHoveredId(null)}
                onKeyDown={e => {
                  if (interactive && (e.key === 'Enter' || e.key === ' ')) {
                    e.preventDefault()
                    onFilter(tile.filterPatch!)
                  }
                }}
                onClick={() => {
                  if (tile.filterPatch) onFilter(tile.filterPatch)
                }}
              >
                <rect
                  x={tx}
                  y={ty}
                  width={tw}
                  height={th}
                  rx={8}
                  fill={palette.bg}
                  stroke={isHovered ? palette.accent : palette.border}
                  strokeWidth={isHovered ? 1.8 : 1}
                />
                {showLarge && (
                  <>
                    <text x={tx + 10} y={ty + 22} className="fill-foreground text-[13px] font-semibold">
                      {label}
                    </text>
                    <text x={tx + 10} y={ty + 39} className="fill-foreground/90 text-[11.5px] font-medium tabular-nums">
                      {`${formatBytes(tile.bytes.toString())} · ${pct}%`}
                    </text>
                    {th >= 76 && (
                      <text x={tx + 10} y={ty + 55} className="fill-muted-foreground text-[10.5px]">
                        {`${tile.categoryLabel} · ${tile.connections.toLocaleString()} 连接`}
                      </text>
                    )}
                  </>
                )}
                {showMedium && (
                  <>
                    <text x={tx + 8} y={ty + 17} className="fill-foreground text-[11px] font-semibold">
                      {label}
                    </text>
                    <text x={tx + 8} y={ty + 31} className="fill-muted-foreground text-[10px] tabular-nums">
                      {`${pct}%`}
                    </text>
                  </>
                )}
                <title>{`${tile.name} (${tile.categoryLabel}) · ${formatBytes(tile.bytes.toString())} (${pct}%) · ${tile.connections} 条连接`}</title>
              </g>
            )
          })}
        </svg>
      </div>
    </div>
  )
}
