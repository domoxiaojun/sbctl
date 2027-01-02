import { useMemo, useState } from 'react'
import { Segmented } from 'antd'
import { Flame, Moon } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { extractDateTimeParts, formatBytes } from '@/shared/lib/format'
import { useTimezone } from '@/shared/lib/timezone'

const weekdayCN = ['日', '一', '二', '三', '四', '五', '六']

function dayLabel(day: string): string {
  const dt = new Date(`${day}T12:00:00Z`)
  const wd = Number.isFinite(dt.getTime()) ? weekdayCN[dt.getUTCDay()] : ''
  return `${day.slice(5).replace('-', '/')} (${wd})`
}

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

function heatCellStyle(ratio: number, active: boolean): { background: string; borderColor: string } {
  if (active) {
    return { background: 'var(--primary)', borderColor: 'var(--primary)' }
  }
  if (ratio <= 0) {
    return { background: 'color-mix(in srgb, var(--muted) 45%, transparent)', borderColor: 'transparent' }
  }
  if (ratio < 0.2) {
    return { background: 'color-mix(in srgb, var(--chart-1) 22%, transparent)', borderColor: 'color-mix(in srgb, var(--chart-1) 28%, transparent)' }
  }
  if (ratio < 0.45) {
    return { background: 'color-mix(in srgb, var(--chart-1) 42%, transparent)', borderColor: 'color-mix(in srgb, var(--chart-1) 48%, transparent)' }
  }
  if (ratio < 0.72) {
    return { background: 'color-mix(in srgb, var(--chart-1) 68%, transparent)', borderColor: 'color-mix(in srgb, var(--chart-1) 75%, transparent)' }
  }
  return { background: 'var(--chart-1)', borderColor: 'color-mix(in srgb, var(--primary) 80%, #ffffff)' }
}

type LocalHeatCell = {
  day: string
  hour: number
  startMs: number
  bytes: bigint
  connections: number
}

export function TrafficActivityHeatmap({
  cells,
  activeFromTs,
  activeToTs,
  onSelectHour,
}: {
  cells?: Schema['TrafficHeatmapCell'][]
  activeFromTs?: string
  activeToTs?: string
  onSelectHour: (fromIso: string, toIso: string) => void
}) {
  const { timeZone, label: tzLabel } = useTimezone()
  const [metric, setMetric] = useState<'bytes' | 'connections'>('bytes')
  const [hovered, setHovered] = useState<LocalHeatCell | null>(null)

  const model = useMemo(() => {
    const list = cells ?? []
    if (!list.length) return null
    const daySet = new Set<string>()
    const byKey = new Map<string, LocalHeatCell>()

    // Backend buckets are in UTC+8; project each 1-hour slot into the active display timezone.
    for (const c of list) {
      const hh = String(c.hour).padStart(2, '0')
      const startMs = Date.parse(`${c.day}T${hh}:00:00+08:00`)
      if (!Number.isFinite(startMs)) continue
      const parts = extractDateTimeParts(startMs, timeZone)
      const localDay = parts ? `${parts.year}-${parts.month}-${parts.day}` : c.day
      const localHour = parts ? Number(parts.hour) : c.hour
      const key = `${localDay}#${localHour}`
      const b = parseBigSafe(c.bytes)
      daySet.add(localDay)
      const existing = byKey.get(key)
      if (existing) {
        existing.bytes += b
        existing.connections += c.connections
      } else {
        byKey.set(key, { day: localDay, hour: localHour, startMs, bytes: b, connections: c.connections })
      }
    }

    let maxBytes = 0n
    let maxConns = 0
    let peakCell: LocalHeatCell | null = null
    let peakVal = 0n
    let totalBytes = 0n
    let nightBytes = 0n

    for (const c of byKey.values()) {
      totalBytes += c.bytes
      if (c.hour >= 0 && c.hour < 6) nightBytes += c.bytes
      if (c.bytes > maxBytes) maxBytes = c.bytes
      if (c.connections > maxConns) maxConns = c.connections
      const v = metric === 'bytes' ? c.bytes : BigInt(Math.max(0, c.connections))
      if (v > peakVal) {
        peakVal = v
        peakCell = c
      }
    }

    const days = [...daySet].sort()
    const nightPct = totalBytes > 0n ? Number((nightBytes * 1000n) / totalBytes) / 10 : 0
    return {
      days,
      byKey,
      maxBytes: maxBytes > 0n ? maxBytes : 1n,
      maxConns: Math.max(maxConns, 1),
      peakCell,
      nightPct,
    }
  }, [cells, metric, timeZone])

  if (!model) {
    return (
      <div className="grid h-56 place-items-center rounded-xl border border-dashed border-border/70 bg-muted/15 text-sm text-muted-foreground">
        当前时段暂无按小时分布的热力数据。
      </div>
    )
  }

  const hours = Array.from({ length: 24 }, (_, i) => i)

  const handleClickCell = (cell: LocalHeatCell) => {
    onSelectHour(new Date(cell.startMs).toISOString(), new Date(cell.startMs + 3_600_000).toISOString())
  }

  const activeStartMs = activeFromTs ? Date.parse(activeFromTs) : NaN
  const activeEndMs = activeToTs ? Date.parse(activeToTs) : (Number.isFinite(activeStartMs) ? activeStartMs + 3_600_000 : NaN)

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {hovered ? (
            <>
              <strong className="font-mono text-foreground tabular-nums">
                {`${hovered.day} ${String(hovered.hour).padStart(2, '0')}:00 ~ ${String((hovered.hour + 1) % 24).padStart(2, '0')}:00`}
              </strong>
              <span className="font-semibold text-primary tabular-nums">{formatBytes(hovered.bytes.toString())}</span>
              <span className="text-muted-foreground tabular-nums">{hovered.connections.toLocaleString()} 条连接</span>
              <span className="text-[11px] text-muted-foreground">· 点击筛选 / 再次点击取消</span>
            </>
          ) : (
            <>
              {model.peakCell && (
                <span className="inline-flex items-center gap-1 text-foreground">
                  <Flame size={12} className="text-amber-500" />
                  <span>峰值：</span>
                  <strong className="font-mono tabular-nums">
                    {`${model.peakCell.day.slice(5)} ${String(model.peakCell.hour).padStart(2, '0')}:00`}
                  </strong>
                  <span className="text-primary tabular-nums">
                    ({metric === 'bytes' ? formatBytes(model.peakCell.bytes.toString()) : `${model.peakCell.connections.toLocaleString()} 条`})
                  </span>
                </span>
              )}
              <span className="inline-flex items-center gap-1 text-muted-foreground tabular-nums">
                <Moon size={11} />
                夜间 (00–06h) 占 {model.nightPct}%
              </span>
            </>
          )}
        </div>

        <Segmented
          size="small"
          aria-label="热力矩阵指标"
          value={metric}
          onChange={v => setMetric(v as 'bytes' | 'connections')}
          options={[
            { value: 'bytes', label: '按流量' },
            { value: 'connections', label: '按连接数' },
          ]}
        />
      </div>

      <div className="text-[11px] text-muted-foreground sm:hidden">← 左右滑动查看完整 24 小时热力矩阵 →</div>
      <div className="overflow-x-auto rounded-xl border border-border/70 bg-card/50 p-3">
        <div className="min-w-[620px] space-y-1.5">
          {/* Hour header row */}
          <div className="grid grid-cols-[88px_repeat(24,minmax(0,1fr))] items-center gap-1 text-[10px] text-muted-foreground tabular-nums">
            <span className="text-left">日期 \ 时</span>
            {hours.map(h => (
              <span key={h} className="text-center font-mono">
                {h % 2 === 0 ? String(h).padStart(2, '0') : ''}
              </span>
            ))}
          </div>

          {/* Day rows */}
          {model.days.map(day => (
            <div key={day} className="grid grid-cols-[88px_repeat(24,minmax(0,1fr))] items-center gap-1">
              <span className="truncate font-mono text-[11px] text-muted-foreground tabular-nums">{dayLabel(day)}</span>
              {hours.map(hour => {
                const cell = model.byKey.get(`${day}#${hour}`)
                const rawRatio = !cell
                  ? 0
                  : metric === 'bytes'
                    ? bigRatio(cell.bytes, model.maxBytes)
                    : cell.connections / model.maxConns
                const ratio = rawRatio > 0 ? Math.max(0.08, Math.pow(rawRatio, 0.72)) : 0
                const isActive = Boolean(
                  cell &&
                  Number.isFinite(activeStartMs) &&
                  Number.isFinite(activeEndMs) &&
                  cell.startMs >= activeStartMs &&
                  cell.startMs < activeEndMs,
                )
                const st = heatCellStyle(ratio, isActive)
                return (
                  <button
                    key={hour}
                    type="button"
                    disabled={!cell}
                    onClick={() => cell && handleClickCell(cell)}
                    onMouseEnter={() => setHovered(cell ?? null)}
                    onMouseLeave={() => setHovered(null)}
                    aria-label={`${day} ${String(hour).padStart(2, '0')}:00 ${cell ? formatBytes(cell.bytes.toString()) : '无记录'}`}
                    title={cell ? `${day} ${String(hour).padStart(2, '0')}:00 · ${formatBytes(cell.bytes.toString())} · ${cell.connections} 条连接` : `${day} ${String(hour).padStart(2, '0')}:00 无记录`}
                    style={{ background: st.background, borderColor: st.borderColor }}
                    className={`h-6 w-full rounded-[5px] border transition-transform duration-150 ${
                      cell ? 'cursor-pointer hover:z-10 hover:scale-115' : 'cursor-default opacity-60'
                    }`}
                  />
                )
              })}
            </div>
          ))}

          {/* Legend */}
          <div className="flex items-center justify-between pt-1.5 text-[10.5px] text-muted-foreground">
            <span>{`${tzLabel} · 点击任意色块可直接锁定该小时连接明细`}</span>
            <div className="flex items-center gap-1">
              <span>少</span>
              {[0, 0.15, 0.35, 0.62, 0.95].map((lv, idx) => (
                <span
                  key={idx}
                  className="inline-block h-2.5 w-2.5 rounded-[3px] border"
                  style={heatCellStyle(lv, false)}
                />
              ))}
              <span>高</span>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
