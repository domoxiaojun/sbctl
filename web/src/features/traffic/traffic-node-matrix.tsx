import { useMemo, useState } from 'react'
import { AlertTriangle, Server } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { extractDateTimeParts, formatAxisTime, formatBytes } from '@/shared/lib/format'
import { useTimezone } from '@/shared/lib/timezone'
import type { NodeRef } from './traffic-context'

function parseBigSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

function bigRatio(val: bigint, max: bigint): number {
  if (val <= 0n || max <= 0n) return 0
  return Math.min(1, Number((val * 10000n) / max) / 10000)
}

function matrixColor(ratio: number, active: boolean): string {
  if (active) return 'var(--primary)'
  if (ratio <= 0) return 'color-mix(in srgb, var(--muted) 42%, transparent)'
  if (ratio < 0.2) return 'color-mix(in srgb, var(--chart-2) 26%, transparent)'
  if (ratio < 0.45) return 'color-mix(in srgb, var(--chart-1) 46%, transparent)'
  if (ratio < 0.72) return 'color-mix(in srgb, var(--chart-1) 74%, transparent)'
  return 'var(--chart-1)'
}

export function TrafficNodeHealthMatrix({
  nodeHourly,
  nodes,
  gapNodes = [],
  rangeTo,
  activeNodeId,
  selectedNodes,
  activeFromTs,
  activeToTs,
  onSelectNodeHour,
  onSelectNode,
}: {
  nodeHourly?: Schema['TrafficNodeHourlyCell'][]
  nodes: NodeRef[]
  gapNodes?: string[]
  rangeTo?: string
  activeNodeId?: string
  selectedNodes?: string[]
  activeFromTs?: string
  activeToTs?: string
  onSelectNodeHour: (nodeId: string, fromIso: string, toIso: string) => void
  onSelectNode: (nodeId: string) => void
}) {
  const { timeZone, label: tzLabel } = useTimezone()
  const [hovered, setHovered] = useState<{ nodeName: string; slotMs: number; bytes: string; connections: number } | null>(null)
  const [fallbackNow] = useState(Date.now)
  const gapSet = useMemo(() => new Set(gapNodes), [gapNodes])
  const nodeNameMap = useMemo(() => new Map(nodes.map(n => [n.id, n.name])), [nodes])
  const selectedNodeSet = useMemo(() => {
    const list = selectedNodes && selectedNodes.length > 0
      ? selectedNodes
      : activeNodeId
        ? activeNodeId.split(',').map(s => s.trim()).filter(Boolean)
        : []
    return new Set(list)
  }, [selectedNodes, activeNodeId])

  const model = useMemo(() => {
    const cells = nodeHourly ?? []
    const endMs = rangeTo && Number.isFinite(Date.parse(rangeTo)) ? Date.parse(rangeTo) : fallbackNow
    // Build 24 consecutive hour buckets ending at endMs; key matches backend UTC+8 hour_iso while label uses active timezone.
    const offset = 8 * 3_600_000
    const endHourUTC = Math.floor((endMs - 1) / 3_600_000) * 3_600_000
    const hourSlots = Array.from({ length: 24 }, (_, idx) => {
      const slotMs = endHourUTC - (23 - idx) * 3_600_000
      const bj = new Date(slotMs + offset)
      const iso = `${bj.toISOString().slice(0, 13)}:00:00+08:00`
      const parts = extractDateTimeParts(slotMs, timeZone)
      return { slotMs, iso, label: parts ? parts.hour : iso.slice(11, 13) }
    })
    const visibleSlotSet = new Set(hourSlots.map(s => s.iso))

    const byNodeHour = new Map<string, Schema['TrafficNodeHourlyCell']>()
    const nodeTotals = new Map<string, bigint>()
    let maxCellBytes = 0n

    for (const c of cells) {
      if (!visibleSlotSet.has(c.hour_iso)) continue
      byNodeHour.set(`${c.node_id}#${c.hour_iso}`, c)
      const b = parseBigSafe(c.bytes)
      nodeTotals.set(c.node_id, (nodeTotals.get(c.node_id) ?? 0n) + b)
      if (b > maxCellBytes) maxCellBytes = b
    }

    // When the user filtered specific nodes at the top bar, show only those selected nodes so unselected nodes don't look offline.
    const allIds = selectedNodeSet.size > 0
      ? new Set<string>([...selectedNodeSet, ...nodeTotals.keys()])
      : new Set<string>([...nodeTotals.keys(), ...nodes.map(n => n.id)])
    const sortedNodes = [...allIds]
      .filter(id => selectedNodeSet.size === 0 || selectedNodeSet.has(id))
      .map(id => ({
        id,
        name: nodeNameMap.get(id) ?? id,
        total: nodeTotals.get(id) ?? 0n,
        hasGap: gapSet.has(id),
      }))
      .sort((a, b) => (b.total > a.total ? 1 : b.total < a.total ? -1 : a.name.localeCompare(b.name)))
      .slice(0, 24)

    return { hourSlots, byNodeHour, sortedNodes, maxCellBytes: maxCellBytes > 0n ? maxCellBytes : 1n }
  }, [nodeHourly, nodes, nodeNameMap, gapSet, rangeTo, fallbackNow, timeZone, selectedNodeSet])

  if (!model.sortedNodes.length) {
    return (
      <div className="grid h-48 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/15 text-sm text-muted-foreground">
        暂无节点 24 小时分时流量数据。
      </div>
    )
  }

  const activeStartMs = activeFromTs ? Date.parse(activeFromTs) : NaN
  const activeEndMs = activeToTs ? Date.parse(activeToTs) : (Number.isFinite(activeStartMs) ? activeStartMs + 3_600_000 : NaN)

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        {hovered ? (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <strong className="text-foreground">{hovered.nodeName}</strong>
            <span className="font-mono text-muted-foreground tabular-nums">{formatAxisTime(hovered.slotMs, timeZone)}</span>
            <span className="font-semibold text-primary tabular-nums">{formatBytes(hovered.bytes)}</span>
            <span className="text-muted-foreground tabular-nums">{hovered.connections.toLocaleString()} 条连接</span>
            <span className="text-[11px] text-muted-foreground">· 点击筛选 / 再次点击取消</span>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
            <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
              <Server size={12} className="text-primary" />
              节点 24 小时分时流量
            </span>
            <span>{`${tzLabel} · 暗格代表该小时无连接记录，可快速发现断流或单点异常`}</span>
          </div>
        )}
      </div>

      <div className="text-[11px] text-muted-foreground sm:hidden">← 左右滑动查看完整节点分时流量 →</div>
      <div className="overflow-x-auto rounded-xl border border-border/70 bg-card/50 p-3">
        <div className="min-w-[660px] space-y-1.5">
          <div className="grid grid-cols-[132px_repeat(24,minmax(0,1fr))_68px] items-center gap-1 text-[10px] text-muted-foreground tabular-nums">
            <span>节点</span>
            {model.hourSlots.map((slot, i) => (
              <span key={slot.iso} className="text-center font-mono">
                {i % 2 === 0 ? slot.label : ''}
              </span>
            ))}
            <span className="text-right">24h 合计</span>
          </div>

          {model.sortedNodes.map(node => {
            const isNodeSelected = selectedNodeSet.has(node.id)
            return (
              <div key={node.id} className="grid grid-cols-[132px_repeat(24,minmax(0,1fr))_68px] items-center gap-1">
                <button
                  type="button"
                  onClick={() => onSelectNode(node.id)}
                  className={`flex min-w-0 items-center gap-1 text-left text-[11.5px] font-medium hover:text-primary ${isNodeSelected ? 'text-primary' : 'text-foreground'}`}
                  title={node.hasGap ? `点击按节点「${node.name}」筛选（当前时段存在连接采集缺口）` : `点击按节点「${node.name}」筛选`}
                >
                  {node.hasGap && <AlertTriangle size={11} className="shrink-0 text-amber-500" aria-label="当前时段存在连接采集缺口" />}
                  <span className="truncate">{node.name}</span>
                </button>

                {model.hourSlots.map(slot => {
                  const cell = model.byNodeHour.get(`${node.id}#${slot.iso}`)
                  const rawRatio = cell ? bigRatio(parseBigSafe(cell.bytes), model.maxCellBytes) : 0
                  const ratio = rawRatio > 0 ? Math.max(0.1, Math.pow(rawRatio, 0.7)) : 0
                  const isCellActive =
                    Number.isFinite(activeStartMs) &&
                    Number.isFinite(activeEndMs) &&
                    slot.slotMs >= activeStartMs &&
                    slot.slotMs < activeEndMs &&
                    (selectedNodeSet.size === 0 || selectedNodeSet.has(node.id))
                  return (
                    <button
                      key={slot.iso}
                      type="button"
                      disabled={!cell}
                      onClick={() => {
                        if (!cell) return
                        onSelectNodeHour(node.id, new Date(slot.slotMs).toISOString(), new Date(slot.slotMs + 3_600_000).toISOString())
                      }}
                      onMouseEnter={() => {
                        setHovered(
                          cell
                            ? { nodeName: node.name, slotMs: slot.slotMs, bytes: cell.bytes, connections: cell.connections }
                            : { nodeName: node.name, slotMs: slot.slotMs, bytes: '0', connections: 0 },
                        )
                      }}
                      onMouseLeave={() => setHovered(null)}
                      aria-label={`${node.name} ${formatAxisTime(slot.slotMs, timeZone)} ${cell ? formatBytes(cell.bytes) : '无记录'}`}
                      style={{ background: matrixColor(ratio, isCellActive) }}
                      className={`h-5 w-full rounded-[4px] transition-transform duration-150 ${
                        cell ? 'cursor-pointer hover:z-10 hover:scale-115' : 'cursor-default opacity-65'
                      }`}
                    />
                  )
                })}

                <span className="text-right font-mono text-[11px] font-medium text-muted-foreground tabular-nums">
                  {node.total > 0n ? formatBytes(node.total.toString()) : '—'}
                </span>
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}
