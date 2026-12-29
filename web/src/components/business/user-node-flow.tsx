import { useMemo } from 'react'
import type { Schema } from '@/api/types'
import { formatBytes, totalBytes } from '@/lib/format'
import { trafficFlow } from '@/lib/traffic-flow'
import type { TrafficFilters } from '@/lib/traffic'
import '@/styles/traffic-flow.css'

export type FlowFilters = {
  node?: string
  user?: string
  nodes: { id: string; name: string }[]
  update: (next: TrafficFilters) => void
}

type Detail = Schema['ManagedTrafficBreakdown']
const bytes = (n: bigint) => formatBytes(n.toString())
const colors = ['var(--primary)', 'var(--success)', 'var(--warning)', 'var(--chart-3)', 'var(--chart-5)', 'var(--muted-foreground)']

function DailyUsage({ detail, from, to }: { detail: Detail; from: string; to: string }) {
  const known = new Map(detail.daily.map(row => [row.day, row]))
  const dates: string[] = []
  for (let t = Date.parse(from); t <= Date.parse(to) && dates.length < 90; t += 86400000) dates.push(new Date(t).toISOString().slice(0, 10))
  const peak = Math.max(1, ...detail.daily.map(row => Number(totalBytes(row))))
  const span = BigInt(detail.unassigned_upload_bytes) + BigInt(detail.unassigned_download_bytes)
  return <div className="flow-days">
    <div className="flex flex-wrap justify-between gap-2"><strong>每日用量 · UTC+8</strong><span className="text-xs"><b className="text-success">↑ 上传</b> <b className="text-primary">↓ 下载</b> 虚线表示无单日记录</span></div>
    <div className="flow-chart">{dates.map(day => {
      const row = known.get(day)
      return <div key={day} className="flow-day" data-missing={!row} title={row ? `${day} ↑ ${formatBytes(row.upload_bytes)} ↓ ${formatBytes(row.download_bytes)}` : `${day} 无单日记录`}>
        {row && <><i className="bg-success" style={{ height: `${100 * Number(row.upload_bytes) / peak}%` }} /><i className="bg-primary" style={{ height: `${100 * Number(row.download_bytes) / peak}%` }} /></>}
      </div>
    })}</div>
    <div className="flex justify-between text-xs text-muted-foreground"><span>{from}</span><span>{to}</span></div>
    {span > 0n && <p className="text-xs text-warning">跨日采样 {bytes(span)} 已计入区间合计，无法拆分到单日。</p>}
    <details><summary>逐日明细</summary>{dates.map(day => {
      const row = known.get(day)
      return <div className="flex justify-between border-t py-2" key={day}><span>{day}</span><span>{row ? `↑ ${formatBytes(row.upload_bytes)} ↓ ${formatBytes(row.download_bytes)}` : '无单日记录'}</span></div>
    })}</details>
  </div>
}

export function UserNodeFlow({ report, nodes, node, user, update }: FlowFilters & { report: Schema['ManagedUserTrafficReport'] }) {
  const detail = report.breakdown
  const flow = useMemo(() => trafficFlow(detail?.links ?? []), [detail])
  const names = new Map(report.rows.map(u => [u.user_id, u.name]))
  const hosts = new Map(nodes.map(n => [n.id, n.name]))
  const name = (id: string) => id ? names.get(id) || id : '其他用户'
  const host = (id: string) => id ? hosts.get(id) || id : '其他节点'
  if (!detail || !detail.links.length) return null
  return <section className="flow-sheet" aria-label="用户与节点流量分布">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3>流量透视</h3><small className="text-muted-foreground">按上下行合计 · {report.total_users > report.rows.length ? '仅含榜单前 50 位' : '当前查询范围'} · 点选用户或节点筛选</small>
    </div>
    <div className="flow-map">
      <div>{flow.users.map(({ id, total }, i) => <button key={id} disabled={!id} aria-pressed={user === id} onClick={() => update({ managed_user: user === id ? undefined : id })}>
        <i style={{ background: colors[i] }} /><span title={name(id)}>{name(id)}</span><b>{bytes(total)}</b>
      </button>)}</div>
      <svg viewBox={`0 0 400 ${flow.height}`} height={flow.height} preserveAspectRatio="none" aria-hidden="true">{flow.ribbons.map(r =>
        <path key={`${r.i}/${r.j}`} d={r.path} fill="none" stroke={colors[r.i]} strokeWidth={Math.max(1, r.width)}>
          <title>{name(flow.users[r.i].id)} · {host(flow.nodes[r.j].id)} · {bytes(r.bytes)}</title>
        </path>)}</svg>
      <div>{flow.nodes.map(({ id, total }) => <button key={id} disabled={!id} aria-pressed={node === id} onClick={() => update({ node: node === id ? undefined : id })}>
        <span title={host(id)}>{host(id)}</span><b>{bytes(total)}</b>
      </button>)}</div>
    </div>
    <details><summary>展开 {detail.links.length} 条用户与节点明细</summary>
      <div className="max-h-72 overflow-auto">{detail.links.map(l => <button className="flex min-h-11 w-full flex-wrap items-center justify-between gap-2 border-t text-left hover:bg-muted" key={`${l.user_id}/${l.node_id}`} onClick={() => update({ node: l.node_id, managed_user: l.user_id })}>
        <span className="break-all">{name(l.user_id)} · {host(l.node_id)}</span><span>↑ {formatBytes(l.upload_bytes)} ↓ {formatBytes(l.download_bytes)}</span>
      </button>)}</div>
    </details>
    {report.scope === 'period' && <DailyUsage detail={detail} from={report.from} to={report.to} />}
  </section>
}
