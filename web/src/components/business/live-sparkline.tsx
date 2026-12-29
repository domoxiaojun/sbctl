import { useMemo, useState } from 'react'
import type { Schema } from '@/api/types'
import { formatRate, formatTime } from '@/lib/format'

export function Sparkline({ history, asOf, expected }: { history: Schema['LivePoint'][]; asOf: string; expected: number }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null)
  const { end, start, maxRate, parsedPoints, segments } = useMemo(() => {
    const endTs = Math.max(Date.parse(asOf), Date.parse(history.at(-1)?.timestamp ?? asOf))
    const pts = history
      .map(p => ({ point: p, ts: Date.parse(p.timestamp) }))
      .filter(item => item.ts >= endTs - 300_000)
    const maxR = Math.max(1024, ...pts.map(({ point: p }) => Math.max(p.download_bps, p.upload_bps)))
    const startTs = pts.length ? Math.min(pts[0].ts, endTs - 5_000) : endTs - 5_000
    const segs: Array<Array<{ point: Schema['LivePoint']; ts: number }>> = []
    let seg: Array<{ point: Schema['LivePoint']; ts: number }> | undefined
    for (const item of pts) {
      const rateNodes = item.point.rate_nodes ?? item.point.sampled_nodes
      if (rateNodes === 0) { seg = undefined; continue }
      const previous = seg?.at(-1)
      if (!seg || !previous || rateNodes !== (previous.point.rate_nodes ?? previous.point.sampled_nodes) || item.ts - previous.ts > 10_000) {
        seg = []
        segs.push(seg)
      }
      seg.push(item)
    }
    return { end: endTs, start: startTs, maxRate: maxR, parsedPoints: pts, segments: segs }
  }, [history, asOf])

  if (!parsedPoints.some(({ point: p }) => (p.rate_nodes ?? p.sampled_nodes) > 0)) {
    return <div className="h-24 grid place-items-center text-xs text-muted-foreground rounded-lg bg-muted/30">最近五分钟暂无有效速率</div>
  }
  const width = 600, height = 148, pad = 8
  const x = (ts: number) => pad + (ts - start) / Math.max(1, end - start) * (width - 2 * pad)
  const y = (rate: number) => height - pad - rate / maxRate * (height - 2 * pad)
  const hovered = hoverIdx !== null && hoverIdx >= 0 && hoverIdx < parsedPoints.length ? parsedPoints[hoverIdx] : null
  const hoveredX = hovered ? x(hovered.ts) : 0
  const tooltipLeft = hovered ? hoveredX > width * 0.62 : false

  return (
    <div className="relative">
      <div className="pointer-events-none absolute top-1 left-1.5 z-10 flex flex-col justify-between h-[calc(100%-16px)] text-[10px] tabular-nums text-muted-foreground/80">
        <span>{formatRate(maxRate)}</span>
        <span>{formatRate(maxRate * 0.5)}</span>
      </div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        preserveAspectRatio="none"
        className="h-36 w-full overflow-visible select-none"
        role="img"
        aria-label="实时上下行速率脉冲曲线"
        onMouseMove={event => {
          const rect = event.currentTarget.getBoundingClientRect()
          if (!rect.width || !parsedPoints.length) return
          const ratio = Math.max(0, Math.min(1, (event.clientX - rect.left) / rect.width))
          const targetTs = start + ratio * (end - start)
          let closest = 0
          let minDiff = Math.abs(parsedPoints[0].ts - targetTs)
          for (let i = 1; i < parsedPoints.length; i++) {
            const diff = Math.abs(parsedPoints[i].ts - targetTs)
            if (diff < minDiff) { minDiff = diff; closest = i }
          }
          setHoverIdx(closest)
        }}
        onMouseLeave={() => setHoverIdx(null)}
      >
        <defs>
          <linearGradient id="sbctl-live-dl-fill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--chart-1)" stopOpacity="0.24" />
            <stop offset="100%" stopColor="var(--chart-1)" stopOpacity="0.01" />
          </linearGradient>
          <linearGradient id="sbctl-live-ul-fill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--chart-2)" stopOpacity="0.16" />
            <stop offset="100%" stopColor="var(--chart-2)" stopOpacity="0.01" />
          </linearGradient>
        </defs>
        {[0.25, 0.5, 0.75, 1].map(scale => <line key={scale} x1={pad} x2={width - pad} y1={y(maxRate * scale)} y2={y(maxRate * scale)} stroke="var(--border)" strokeDasharray={scale === 1 ? undefined : '3 3'} />)}
        {segments.map(segment => {
          const dlPts = segment.map(item => `${x(item.ts).toFixed(1)},${y(item.point.download_bps).toFixed(1)}`).join(' ')
          const ulPts = segment.map(item => `${x(item.ts).toFixed(1)},${y(item.point.upload_bps).toFixed(1)}`).join(' ')
          const firstX = x(segment[0].ts).toFixed(1)
          const lastX = x(segment[segment.length - 1].ts).toFixed(1)
          const baseY = (height - pad).toFixed(1)
          return <g key={segment[0].point.timestamp} opacity={(segment[0].point.rate_nodes ?? segment[0].point.sampled_nodes) < expected ? 0.65 : 1}>
            <title>速率覆盖 {segment[0].point.rate_nodes ?? segment[0].point.sampled_nodes}/{expected} 台</title>
            {segment.length > 1 && <polygon points={`${firstX},${baseY} ${dlPts} ${lastX},${baseY}`} fill="url(#sbctl-live-dl-fill)" />}
            {segment.length > 1 && <polygon points={`${firstX},${baseY} ${ulPts} ${lastX},${baseY}`} fill="url(#sbctl-live-ul-fill)" />}
            {segment.length === 1 ? <>
              <circle cx={x(segment[0].ts)} cy={y(segment[0].point.download_bps)} r="2.5" fill="var(--chart-1)" />
              <circle cx={x(segment[0].ts)} cy={y(segment[0].point.upload_bps)} r="2.5" fill="var(--chart-2)" />
            </> : <>
              <polyline fill="none" stroke="var(--chart-1)" strokeWidth="2" vectorEffect="non-scaling-stroke" points={dlPts} />
              <polyline fill="none" stroke="var(--chart-2)" strokeWidth="1.75" vectorEffect="non-scaling-stroke" strokeDasharray="4 3" points={ulPts} />
            </>}
          </g>
        })}
        {hovered && <>
          <line x1={hoveredX} x2={hoveredX} y1={pad} y2={height - pad} stroke="var(--primary)" strokeOpacity="0.45" strokeDasharray="3 3" vectorEffect="non-scaling-stroke" />
          <circle cx={hoveredX} cy={y(hovered.point.download_bps)} r="3.5" fill="var(--chart-1)" stroke="var(--card)" strokeWidth="1.5" />
          <circle cx={hoveredX} cy={y(hovered.point.upload_bps)} r="3" fill="var(--chart-2)" stroke="var(--card)" strokeWidth="1.5" />
        </>}
      </svg>
      {hovered && (
        <div
          className={`pointer-events-none absolute top-2 z-20 rounded-lg border bg-popover/95 px-2.5 py-1.5 text-[11px] shadow-md backdrop-blur-sm tabular-nums ${tooltipLeft ? 'left-12' : 'right-2'}`}
        >
          <div className="mb-1 font-medium text-foreground">{formatTime(hovered.point.timestamp, true)}</div>
          <div className="flex items-center justify-between gap-3"><span className="inline-flex items-center gap-1.5 text-muted-foreground"><i className="legend-dot download" />下载</span><strong className="text-foreground">{formatRate(hovered.point.download_bps)}</strong></div>
          <div className="flex items-center justify-between gap-3"><span className="inline-flex items-center gap-1.5 text-muted-foreground"><i className="legend-dot upload" />上传</span><strong className="text-foreground">{formatRate(hovered.point.upload_bps)}</strong></div>
          <div className="mt-1 border-t pt-1 text-[10px] text-muted-foreground">覆盖 {hovered.point.rate_nodes ?? hovered.point.sampled_nodes}/{expected} 台 · {hovered.point.active_connections} 活跃连接</div>
        </div>
      )}
    </div>
  )
}
