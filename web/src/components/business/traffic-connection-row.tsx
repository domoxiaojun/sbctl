import { Tag } from 'antd'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, formatTime } from '@/lib/format'
import type { TrafficFilters } from '@/lib/traffic'
import { formatDuration } from '@/lib/connection-analysis'
import { formatGeoLocation, formatGeoNetwork, formatGeoSource, normalizeIpLiteral, portServiceInfo } from '@/lib/ip-geo'
import type { ConnColumnDef } from '@/lib/connection-columns'
import { IPGeoBadge } from './ip-geo-badge'
import { QuickBlockTrigger } from './traffic-quick-block'

const domainSources: Record<string, string> = { requested: '请求域名', routed: '路由域名', metadata: '连接元数据' }

export function GeoHint({ label, geo, compact = false }: { label: string; geo: Schema['IPGeolocation']; compact?: boolean }) {
  const location = formatGeoLocation(geo)
  const network = formatGeoNetwork(geo, compact)
  if (compact) {
    return <span className="text-[11px] text-muted-foreground">{[location, network].filter(Boolean).join(' · ')}</span>
  }
  const source = formatGeoSource(geo)
  return <span className="text-xs text-muted-foreground"><span className="text-foreground">{label}归属</span> {location}
    {network && <span className="ml-1 inline-block text-[11px] text-foreground/80">[{network}]</span>}
    {source && <span className="ml-1 inline-block text-[11px]">（{source}）</span>}
  </span>
}

function DrillButton({ label, value, mono = false, onClick }: { label: string; value: string; mono?: boolean; onClick: () => void }) {
  return <button
    type="button"
    onClick={onClick}
    title={`点击按${label}「${value}」筛选`}
    className={`max-w-full text-left hover:text-primary hover:underline focus-visible:outline-ring ${mono ? 'break-all font-mono text-xs' : 'break-words'}`}
  >
    {value}
  </button>
}

export function ConnectionRow({
  row,
  nodeNames,
  columns,
  onFilter,
}: {
  row: Schema['TrafficConnection']
  nodeNames: Map<string, string>
  columns: ConnColumnDef[]
  onFilter: (patch: TrafficFilters) => void
}) {
  const duration = formatDuration(row.started_at, row.closed_at)
  const nodeName = nodeNames.get(row.node_id) ?? row.node_id
  const srcIp = row.source_ip || normalizeIpLiteral(row.source)
  const dstIp = row.destination_ip || normalizeIpLiteral(row.destination)
  const svc = portServiceInfo(row.destination_port)
  const targetMeta = [
    row.domain_source ? (domainSources[row.domain_source] ?? row.domain_source) : '',
    row.destination_ip ? `IP ${row.destination_ip}` : '',
    row.destination_port ? `:${row.destination_port}` : '',
  ].filter(Boolean).join(' · ')
  const blocked = row.outbound_type === 'block' || row.outbound_type === 'reject' || row.outbound === 'block' || row.outbound === 'reject'
  const isL4Forward = (row.inbound_type || '').toLowerCase() === 'direct'
  const rowTotalBytes = String(BigInt(row.upload_bytes || '0') + BigInt(row.download_bytes || '0'))

  const renderCell = (col: ConnColumnDef) => {
    switch (col.id) {
      case 'started_at':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 tabular-nums">
            {formatTime(row.started_at, true)}
          </td>
        )
      case 'duration':
        return (
          <td
            key={col.id}
            className="whitespace-nowrap px-2 py-2.5 text-muted-foreground tabular-nums"
            title={row.closed_at ? `结束于 ${formatTime(row.closed_at, true)}` : '结束时间未记录'}
          >
            {duration || '—'}
          </td>
        )
      case 'closed_at':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-muted-foreground tabular-nums">
            {row.closed_at ? formatTime(row.closed_at, true) : '—'}
          </td>
        )
      case 'target':
        return (
          <td key={col.id} className="min-w-40 max-w-64 break-words px-2 py-2.5">
            <div className="flex flex-wrap items-center gap-1.5 font-medium">
              {row.domain ? (
                <DrillButton label="域名" value={row.domain} onClick={() => onFilter({ conn_domain: row.domain })} />
              ) : row.destination_ip ? (
                <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
              ) : (
                <span className="text-muted-foreground">未记录目标</span>
              )}
              {isL4Forward && (
                <Tag
                  color="orange"
                  title="L4 端口转发（direct 入站）无法解密隧道内部载荷，此处仅可见下一跳 / 落地服务器地址"
                  className="!m-0 text-[10px] leading-4"
                >
                  L4 转发
                </Tag>
              )}
              {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
              {!blocked && <QuickBlockTrigger domain={row.domain} destinationIp={dstIp} destinationPort={row.destination_port} nodeId={row.node_id} />}
            </div>
            {targetMeta && <small className="block break-all text-muted-foreground">{targetMeta}</small>}
            <details className="mt-0.5">
              <summary className="cursor-pointer py-0.5 text-[11px] text-primary">连接详情</summary>
              <p className="mt-0.5 space-y-0.5 break-all text-xs text-muted-foreground">
                原始请求 {row.requested_destination || '未记录'}<br />
                路由目标 {row.destination || '未记录'}<br />
                目标 IP {row.destination_ip || '未记录'}{row.destination_geo ? `（${formatGeoLocation(row.destination_geo)}${formatGeoSource(row.destination_geo) ? ` · ${formatGeoSource(row.destination_geo)}` : ''}）` : ''}<br />
                来源 IP {row.source_ip || '未记录'}{row.source_geo ? `（${formatGeoLocation(row.source_geo)}${formatGeoSource(row.source_geo) ? ` · ${formatGeoSource(row.source_geo)}` : ''}）` : ''}<br />
                原始来源 {row.source || '未记录'}<br />
                路由规则 {row.rule || '未记录'}
                {row.chain.length > 1 && <><br />代理链 {row.chain.join(' → ')}</>}
                {isL4Forward && <><br /><span className="text-warning">L4 转发说明：direct 端口转发仅可见下一跳/落地服务器。</span></>}
              </p>
            </details>
          </td>
        )
      case 'destination_ip':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5">
            {row.destination_ip ? (
              <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
            ) : dstIp ? (
              <span className="font-mono text-xs text-muted-foreground">{dstIp}</span>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'destination_port':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 tabular-nums">
            {row.destination_port ? (
              <div className="inline-flex items-center gap-1.5">
                <DrillButton label="目标端口" value={String(row.destination_port)} mono onClick={() => onFilter({ conn_port: String(row.destination_port) })} />
                {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="!m-0 text-[10px] leading-4">{svc.name}</Tag>}
              </div>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'destination_geo':
        return (
          <td key={col.id} className="min-w-28 max-w-44 px-2 py-2.5">
            {row.destination_geo ? (
              <GeoHint label="目标 IP" geo={row.destination_geo} compact />
            ) : dstIp ? (
              <IPGeoBadge ip={dstIp} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'requested_destination':
        return (
          <td key={col.id} className="max-w-48 truncate px-2 py-2.5 font-mono text-xs text-muted-foreground" title={row.requested_destination || undefined}>
            {row.requested_destination || '—'}
          </td>
        )
      case 'source_ip':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            {row.source_ip ? (
              <DrillButton label="来源 IP" value={row.source_ip} mono onClick={() => onFilter({ conn_source_ip: row.source_ip })} />
            ) : srcIp ? (
              <span className="font-mono text-xs text-muted-foreground">{srcIp}</span>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'source_geo':
        return (
          <td key={col.id} className="min-w-28 max-w-44 px-2 py-2.5">
            {row.source_geo ? (
              <GeoHint label="来源 IP" geo={row.source_geo} compact />
            ) : srcIp ? (
              <IPGeoBadge ip={srcIp} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'source':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 font-mono text-xs text-muted-foreground">
            {row.source || '—'}
          </td>
        )
      case 'node':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            <DrillButton label="节点" value={nodeName} onClick={() => onFilter({ node: row.node_id })} />
          </td>
        )
      case 'inbound':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 font-medium">
            {row.inbound ? (
              <DrillButton label="入站标签" value={row.inbound} onClick={() => onFilter({ conn_inbound: row.inbound })} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'protocol':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            {row.inbound_type ? (
              <button
                type="button"
                onClick={() => onFilter({ protocol: row.inbound_type })}
                className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] uppercase hover:border-primary/40 hover:text-primary"
              >
                {row.inbound_type}
              </button>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'network':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            {row.network ? (
              <button
                type="button"
                onClick={() => onFilter({ conn_network: row.network === 'udp' ? 'udp' : 'tcp' })}
                className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] uppercase hover:border-primary/40 hover:text-primary"
              >
                {row.network}
              </button>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'outbound':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5">
            <div className="inline-flex items-center gap-1.5">
              {row.outbound ? (
                <strong><DrillButton label="出站标签" value={row.outbound} onClick={() => onFilter({ outbound: row.outbound })} /></strong>
              ) : (
                <span className="text-muted-foreground">—</span>
              )}
              {blocked && <Tag color="error" className="!m-0 text-[10px]">已拦截</Tag>}
            </div>
            {row.outbound_type && row.outbound_type !== row.outbound && (
              <small className="block text-[11px] text-muted-foreground">{row.outbound_type}</small>
            )}
          </td>
        )
      case 'chain':
        return (
          <td key={col.id} className="max-w-44 truncate px-2 py-2.5 text-xs text-muted-foreground" title={row.chain.join(' → ') || undefined}>
            {row.chain.length > 0 ? row.chain.join(' → ') : (row.outbound || '—')}
          </td>
        )
      case 'rule':
        return (
          <td key={col.id} className="max-w-36 truncate px-2 py-2.5 text-xs text-muted-foreground" title={row.rule || undefined}>
            {row.rule ? (
              <DrillButton label="命中规则" value={row.rule} onClick={() => onFilter({ conn_rule: row.rule })} />
            ) : (
              <span>—</span>
            )}
          </td>
        )
      case 'upload':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-right tabular-nums" title={exactBytes(row.upload_bytes)}>
            {formatBytes(row.upload_bytes)}
          </td>
        )
      case 'download':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-right tabular-nums" title={exactBytes(row.download_bytes)}>
            {formatBytes(row.download_bytes)}
          </td>
        )
      case 'total':
        return (
          <td key={col.id} className="whitespace-nowrap px-2 py-2.5 text-right font-semibold tabular-nums" title={exactBytes(rowTotalBytes)}>
            {formatBytes(rowTotalBytes)}
          </td>
        )
      case 'connection_id':
        return (
          <td key={col.id} className="max-w-28 truncate px-2 py-2.5 font-mono text-[11px] text-muted-foreground" title={row.connection_id}>
            {row.connection_id}
          </td>
        )
    }
  }

  return <tr className="border-b align-top hover:bg-muted/25 last:border-0">{columns.map(renderCell)}</tr>
}
