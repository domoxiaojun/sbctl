import type { MouseEvent } from 'react'
import { Tag } from 'antd'
import { ChevronRight, User } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { exactBytes, formatBytes, formatTime } from '@/shared/lib/format'
import type { TrafficFilters } from '@/shared/lib/traffic'
import { formatDuration, resolveUserDisplay } from '@/shared/lib/connection-analysis'
import { formatGeoLocation, formatGeoNetwork, formatGeoSource, normalizeIpLiteral, portServiceInfo } from '@/shared/lib/ip-geo'
import { identifyService, serviceToneClass } from '@/shared/lib/service-intel'
import { explainBlockedConnection } from '@/shared/lib/block-reason'
import type { ConnColumnDef, ConnColumnId } from '@/shared/lib/connection-columns'
import { IPGeoBadge } from '@/shared/ui/ip-geo-badge'
import { QuickBlockTrigger } from './traffic-quick-block'

function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

export function GeoHint({ label, geo, compact = false }: { label: string; geo: Schema['IPGeolocation']; compact?: boolean }) {
  const location = formatGeoLocation(geo)
  const network = formatGeoNetwork(geo, compact)
  if (compact) {
    return <span className="text-xs text-muted-foreground">{[location, network].filter(Boolean).join(' · ')}</span>
  }
  const source = formatGeoSource(geo)
  return <span className="text-xs text-muted-foreground"><span className="text-foreground">{label}归属</span> {location}
    {network && <span className="ml-1 inline-block text-xs text-foreground/80">[{network}]</span>}
    {source && <span className="ml-1 inline-block text-xs">（{source}）</span>}
  </span>
}

function DrillButton({ label, value, mono = false, onClick }: { label: string; value: string; mono?: boolean; onClick: () => void }) {
  return <button
    type="button"
    onClick={e => {
      e.stopPropagation()
      onClick()
    }}
    title={`点击按${label}「${value}」筛选`}
    className={`max-w-full truncate text-left hover:text-primary hover:underline focus-visible:outline-ring ${mono ? 'font-mono text-xs' : ''}`}
  >
    {value}
  </button>
}

export function ConnectionRow({
  row,
  nodeNames,
  userNames,
  auditPolicy,
  columns,
  visibleSet,
  selected = false,
  onFilter,
  onSelect,
}: {
  row: Schema['TrafficConnection']
  nodeNames: Map<string, string>
  userNames?: ReadonlyMap<string, string>
  auditPolicy?: Schema['TrafficAuditPolicy']
  columns: ConnColumnDef[]
  visibleSet: ReadonlySet<ConnColumnId>
  selected?: boolean
  onFilter: (patch: TrafficFilters) => void
  onSelect: (row: Schema['TrafficConnection']) => void
}) {
  const duration = formatDuration(row.started_at, row.closed_at)
  const nodeName = nodeNames.get(row.node_id) ?? row.node_id
  const userDisplay = resolveUserDisplay(row.user_id, row.user_name, userNames)
  const srcIp = row.source_ip || normalizeIpLiteral(row.source)
  const dstIp = row.destination_ip || normalizeIpLiteral(row.destination)
  const svc = portServiceInfo(row.destination_port)
  const appMatch = identifyService({ domain: row.domain, ip: dstIp, geo: row.destination_geo })
  const blockReason = explainBlockedConnection(row, auditPolicy)
  const blocked = blockReason.blocked
  const isL4Forward = (row.inbound_type || '').toLowerCase() === 'direct'
  const rowTotalBytes = String(parseBytesSafe(row.upload_bytes) + parseBytesSafe(row.download_bytes))

  const showInlineDuration = !visibleSet.has('duration')
  const showInlineDstGeo = !visibleSet.has('destination_geo')
  const showInlineSrcGeo = !visibleSet.has('source_geo')
  const showInlineUser = !visibleSet.has('user') && Boolean(row.user_id)
  const showInlineInbound = !visibleSet.has('inbound')
  const showInlineProtocol = !visibleSet.has('protocol')
  const showInlineRule = !visibleSet.has('rule')

  const dstGeoShort = row.destination_geo ? formatGeoLocation(row.destination_geo) : ''
  const srcGeoShort = row.source_geo ? formatGeoLocation(row.source_geo) : ''

  const handleRowClick = (e: MouseEvent<HTMLTableRowElement>) => {
    const sel = typeof window !== 'undefined' ? window.getSelection()?.toString() : ''
    if (sel) return
    if ((e.target as HTMLElement).closest('button, a, input, [role="dialog"]')) return
    onSelect(row)
  }

  const renderCell = (col: ConnColumnDef) => {
    switch (col.id) {
      case 'started_at':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 tabular-nums">
            <div className="text-xs font-medium text-foreground">{formatTime(row.started_at, true)}</div>
            {showInlineDuration && duration && (
              <div className="mt-0.5 text-xs text-muted-foreground">{duration}</div>
            )}
          </td>
        )
      case 'duration':
        return (
          <td
            key={col.id}
            className="whitespace-nowrap px-3 py-2.5 text-xs text-muted-foreground tabular-nums"
            title={row.closed_at ? `结束于 ${formatTime(row.closed_at, true)}` : '结束时间未记录'}
          >
            {duration || '—'}
          </td>
        )
      case 'closed_at':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 text-xs text-muted-foreground tabular-nums">
            {row.closed_at ? formatTime(row.closed_at, true) : '—'}
          </td>
        )
      case 'target': {
        const subParts = [
          row.destination_ip && row.domain ? row.destination_ip : '',
          row.destination_port ? `:${row.destination_port}` : '',
          showInlineDstGeo && dstGeoShort ? dstGeoShort : '',
        ].filter(Boolean)
        return (
          <td key={col.id} className="min-w-44 max-w-[19rem] px-3 py-2.5">
            <div className="flex items-center gap-1.5 font-medium">
              <span className="min-w-0 flex-1 truncate">
                {row.domain ? (
                  <DrillButton label="域名" value={row.domain} onClick={() => onFilter({ conn_domain: row.domain })} />
                ) : row.destination_ip ? (
                  <DrillButton label="目标 IP" value={row.destination_ip} mono onClick={() => onFilter({ conn_ip: row.destination_ip })} />
                ) : (
                  <span className="text-muted-foreground">未记录目标</span>
                )}
              </span>
              {appMatch && (
                <span
                  title={`${appMatch.name} · ${appMatch.categoryLabel}`}
                  className={`inline-flex shrink-0 items-center rounded-full border px-1.5 py-0 text-xs font-medium leading-4 ${serviceToneClass(appMatch.tone)}`}
                >
                  {appMatch.name}
                </span>
              )}
              {isL4Forward && (
                <Tag
                  color="orange"
                  title="端口转发（direct 入站）无法解析隧道内部流量，此处仅显示下一跳地址"
                  className="m-0 shrink-0 text-xs leading-4"
                >
                  转发
                </Tag>
              )}
              {svc && !appMatch && <Tag color={svc.sensitive ? 'error' : 'default'} className="m-0 shrink-0 text-xs leading-4">{svc.name}</Tag>}
              {svc?.sensitive && appMatch && <Tag color="error" className="m-0 shrink-0 text-xs leading-4">{svc.name}</Tag>}
              {!blocked && (
                <span
                  className="shrink-0 transition-opacity sm:opacity-0 sm:group-hover/row:opacity-100 sm:focus-within:opacity-100"
                  onClick={e => e.stopPropagation()}
                >
                  <QuickBlockTrigger domain={row.domain} destinationIp={dstIp} destinationPort={row.destination_port} nodeId={row.node_id} />
                </span>
              )}
            </div>
            {subParts.length > 0 && (
              <div className="mt-0.5 truncate text-xs text-muted-foreground tabular-nums" title={subParts.join(' · ')}>
                {subParts.join(' · ')}
              </div>
            )}
          </td>
        )
      }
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
                {svc && <Tag color={svc.sensitive ? 'error' : 'default'} className="m-0 text-xs leading-4">{svc.name}</Tag>}
              </div>
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'destination_geo':
        return (
          <td key={col.id} className="min-w-28 max-w-44 px-3 py-2.5">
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
          <td key={col.id} className="max-w-48 truncate px-3 py-2.5 font-mono text-xs text-muted-foreground" title={row.requested_destination || undefined}>
            {row.requested_destination || '—'}
          </td>
        )
      case 'source_ip':
        return (
          <td key={col.id} className="max-w-52 px-3 py-2.5">
            <div className="flex items-center gap-1.5 truncate">
              {row.source_ip ? (
                <DrillButton label="来源 IP" value={row.source_ip} mono onClick={() => onFilter({ conn_source_ip: row.source_ip })} />
              ) : srcIp ? (
                <span className="font-mono text-xs text-muted-foreground">{srcIp}</span>
              ) : (
                <span className="text-muted-foreground">—</span>
              )}
              {row.relay_node_name && (
                <Tag color="geekblue" className="m-0 shrink-0 text-xs leading-4">中转 · {row.relay_node_name}</Tag>
              )}
            </div>
            {(showInlineUser || (showInlineSrcGeo && srcGeoShort)) && (
              <div className="mt-0.5 flex items-center gap-1.5 truncate text-xs text-muted-foreground">
                {showInlineUser && row.user_id && (
                  <button
                    type="button"
                    onClick={e => {
                      e.stopPropagation()
                      onFilter({ user_id: row.user_id })
                    }}
                    title={`点击按用户「${userDisplay}」筛选`}
                    className="inline-flex max-w-28 shrink-0 items-center gap-0.5 truncate rounded bg-primary/10 px-1 py-0 text-xs font-medium text-primary hover:bg-primary/20"
                  >
                    <User size={9} className="shrink-0" aria-hidden />
                    <span className="truncate">{userDisplay}</span>
                  </button>
                )}
                {showInlineSrcGeo && srcGeoShort && (
                  <span className="truncate" title={srcGeoShort}>{srcGeoShort}</span>
                )}
              </div>
            )}
          </td>
        )
      case 'user':
        return (
          <td key={col.id} className="max-w-40 px-3 py-2.5">
            {row.user_id ? (
              <>
                <div className="flex items-center gap-1 text-xs font-medium text-foreground">
                  <User size={11} className="shrink-0 text-primary/80" aria-hidden />
                  <DrillButton label="用户" value={userDisplay} onClick={() => onFilter({ user_id: row.user_id })} />
                </div>
                {userDisplay !== row.user_id && (
                  <div className="mt-0.5 truncate pl-3.5 font-mono text-xs text-muted-foreground" title={row.user_id}>
                    {row.user_id}
                  </div>
                )}
              </>
            ) : (
              <span
                className="text-xs text-muted-foreground/80"
                title={isL4Forward ? '端口转发（direct 入站）不携带用户凭据' : '匿名、共享密码连接或节点未上报用户标识'}
              >
                {isL4Forward ? '端口转发' : '未归属'}
              </span>
            )}
          </td>
        )
      case 'source_geo':
        return (
          <td key={col.id} className="min-w-28 max-w-44 px-3 py-2.5">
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
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 font-mono text-xs text-muted-foreground">
            {row.source || '—'}
          </td>
        )
      case 'node': {
        const subMeta = [
          showInlineInbound && row.inbound ? row.inbound : '',
          showInlineProtocol && row.inbound_type ? row.inbound_type.toUpperCase() : '',
        ].filter(Boolean).join(' · ')
        return (
          <td key={col.id} className="max-w-40 px-3 py-2.5">
            <div className="truncate text-xs font-medium" data-no-i18n="">
              <DrillButton label="节点" value={nodeName} onClick={() => onFilter({ node: row.node_id })} />
            </div>
            {subMeta && (
              <div className="mt-0.5 truncate font-mono text-xs text-muted-foreground" title={subMeta}>
                {subMeta}
              </div>
            )}
          </td>
        )
      }
      case 'inbound':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 text-xs font-medium">
            {row.inbound ? (
              <DrillButton label="入站标签" value={row.inbound} onClick={() => onFilter({ conn_inbound: row.inbound })} />
            ) : (
              <span className="text-muted-foreground">—</span>
            )}
          </td>
        )
      case 'protocol':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5">
            {row.inbound_type ? (
              <button
                type="button"
                onClick={e => {
                  e.stopPropagation()
                  onFilter({ protocol: row.inbound_type })
                }}
                className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-xs uppercase hover:border-primary/40 hover:text-primary"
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
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5">
            {row.network ? (
              <button
                type="button"
                onClick={e => {
                  e.stopPropagation()
                  onFilter({ conn_network: row.network === 'udp' ? 'udp' : 'tcp' })
                }}
                className="rounded border bg-muted/40 px-1.5 py-0.5 font-mono text-xs uppercase hover:border-primary/40 hover:text-primary"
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
          <td key={col.id} className="max-w-52 px-3 py-2.5">
            <div className="flex items-center gap-1.5 text-xs">
              {row.outbound ? (
                <strong className="min-w-0 truncate"><DrillButton label="出站标签" value={row.outbound} onClick={() => onFilter({ outbound: row.outbound })} /></strong>
              ) : (
                <span className="text-muted-foreground">—</span>
              )}
              {blocked && <Tag color="error" className="m-0 shrink-0 text-xs">拦截</Tag>}
            </div>
            {blocked ? (
              <div
                className="mt-0.5 truncate text-xs font-medium text-destructive/90"
                title={blockReason.rawRule ? `${blockReason.summary}\n原始规则：${blockReason.rawRule}` : blockReason.summary}
              >
                {blockReason.summary}
              </div>
            ) : showInlineRule && row.rule ? (
              <div className="mt-0.5 truncate font-mono text-xs text-muted-foreground" title={row.rule}>
                {row.rule}
              </div>
            ) : null}
          </td>
        )
      case 'chain': {
        const chain = Array.isArray(row.chain) ? row.chain : []
        return (
          <td key={col.id} className="max-w-44 truncate px-3 py-2.5 text-xs text-muted-foreground" title={chain.join(' → ') || undefined}>
            {chain.length > 0 ? chain.join(' → ') : (row.outbound || '—')}
          </td>
        )
      }
      case 'rule':
        return (
          <td
            key={col.id}
            className="max-w-56 truncate px-3 py-2.5 text-xs text-muted-foreground"
            title={blocked ? (blockReason.rawRule ? `${blockReason.summary}\n原始规则：${blockReason.rawRule}` : blockReason.summary) : (row.rule || undefined)}
          >
            {row.rule ? (
              <div className="space-y-0.5">
                {blocked && <div className="truncate text-xs font-medium text-destructive/90">{blockReason.summary}</div>}
                <DrillButton label="命中规则" value={row.rule} mono onClick={() => onFilter({ conn_rule: row.rule })} />
              </div>
            ) : blocked ? (
              <span className="text-xs font-medium text-destructive/85">{blockReason.summary}</span>
            ) : (
              <span>—</span>
            )}
          </td>
        )
      case 'upload':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 text-right text-xs text-muted-foreground tabular-nums" title={exactBytes(row.upload_bytes)}>
            {formatBytes(row.upload_bytes)}
          </td>
        )
      case 'download':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 text-right text-xs tabular-nums" title={exactBytes(row.download_bytes)}>
            {formatBytes(row.download_bytes)}
          </td>
        )
      case 'total':
        return (
          <td key={col.id} className="whitespace-nowrap px-3 py-2.5 text-right text-xs font-semibold tabular-nums text-foreground" title={exactBytes(rowTotalBytes)}>
            {formatBytes(rowTotalBytes)}
          </td>
        )
      case 'connection_id':
        return (
          <td key={col.id} className="max-w-28 truncate px-3 py-2.5 font-mono text-xs text-muted-foreground" title={row.connection_id}>
            {row.connection_id}
          </td>
        )
    }
  }

  return (
    <tr
      onClick={handleRowClick}
      className={`group/row cursor-pointer border-b align-middle transition-colors last:border-0 ${
        selected ? 'bg-primary/[0.08]' : 'hover:bg-primary/[0.04]'
      }`}
    >
      {columns.map(renderCell)}
      <td className="w-10 whitespace-nowrap px-2 py-2.5 text-right">
        <button
          type="button"
          aria-label="连接详情"
          title="查看连接卡片详情"
          onClick={e => {
            e.stopPropagation()
            onSelect(row)
          }}
          className="inline-flex h-7 w-7 items-center justify-center rounded-lg text-muted-foreground transition-colors hover:bg-primary/12 hover:text-primary"
        >
          <ChevronRight size={15} />
        </button>
      </td>
    </tr>
  )
}
