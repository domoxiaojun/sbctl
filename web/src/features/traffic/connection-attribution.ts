import type { Schema } from '@/api/types'
import { formatUserRefsCompact, formatUserRefsFull } from '@/shared/lib/connection-analysis'
import { formatBytes, totalBytes } from '@/shared/lib/format'
import type { DimensionCandidate } from './traffic-connection-filters'
import type { UserRef } from './traffic-context'
import type { SankeySourceUserInfo } from './traffic-flow-sankey'

export function parseBytesSafe(raw?: string): bigint {
  try {
    return BigInt(raw || '0')
  } catch {
    return 0n
  }
}

export function buildConnectionUserNames(
  users: UserRef[],
  report: Schema['TrafficConnectionReport'] | undefined,
  items: Schema['TrafficConnection'][],
): Map<string, string> {
  const map = new Map<string, string>()
  for (const u of users) {
    if (u.id && u.display_name) map.set(u.id, u.display_name)
  }
  for (const row of report?.summary.users ?? []) {
    if (row.name && row.label && !map.has(row.name)) map.set(row.name, row.label)
  }
  for (const row of report?.summary.source_ips ?? []) {
    for (const u of row.users ?? []) {
      if (u.id && u.name && !map.has(u.id)) map.set(u.id, u.name)
    }
  }
  for (const reg of report?.source_ip_regions ?? []) {
    for (const entry of reg.top_ips ?? []) {
      for (const u of entry.users ?? []) {
        if (u.id && u.name && !map.has(u.id)) map.set(u.id, u.name)
      }
    }
  }
  for (const item of items) {
    if (item.user_id && item.user_name && !map.has(item.user_id)) map.set(item.user_id, item.user_name)
  }
  return map
}

export function buildSourceIpOptions(
  cached: Schema['TrafficConnectionSummary'][],
  liveSourceIps: Schema['TrafficConnectionSummary'][] | undefined,
  items: Schema['TrafficConnection'][],
  userNames: ReadonlyMap<string, string>,
): Schema['TrafficConnectionSummary'][] {
  const map = new Map<string, Schema['TrafficConnectionSummary']>()
  for (const row of cached) if (row.name) map.set(row.name, row)
  for (const row of liveSourceIps ?? []) {
    if (!row.name) continue
    const existing = map.get(row.name)
    if (!existing || (!existing.users?.length && row.users?.length)) {
      map.set(row.name, row)
    }
  }
  const itemUsersByIp = new Map<string, Map<string, Schema['TrafficConnectionUserRef']>>()
  for (const item of items) {
    if (item.source_ip && item.user_id) {
      let uMap = itemUsersByIp.get(item.source_ip)
      if (!uMap) {
        uMap = new Map()
        itemUsersByIp.set(item.source_ip, uMap)
      }
      if (!uMap.has(item.user_id)) {
        const name = item.user_name || userNames.get(item.user_id)
        uMap.set(item.user_id, name ? { id: item.user_id, name } : { id: item.user_id })
      }
    }
  }
  for (const item of items) {
    const ip = item.source_ip
    if (!ip) continue
    const existing = map.get(ip)
    const fallbackUsers = itemUsersByIp.get(ip)
    if (!existing) {
      const userList = fallbackUsers ? [...fallbackUsers.values()].slice(0, 5) : undefined
      map.set(ip, {
        name: ip,
        upload_bytes: item.upload_bytes,
        download_bytes: item.download_bytes,
        connections: 1,
        geo: item.source_geo,
        ...(userList?.length ? { users: userList, user_count: fallbackUsers!.size } : {}),
      })
    } else if (!existing.users?.length && fallbackUsers?.size) {
      map.set(ip, {
        ...existing,
        users: [...fallbackUsers.values()].slice(0, 5),
        user_count: fallbackUsers.size,
      })
    }
  }
  return [...map.values()]
}

export function buildSourceUserMap(
  sourceIpOptions: Schema['TrafficConnectionSummary'][],
  userNames: ReadonlyMap<string, string>,
): Map<string, SankeySourceUserInfo> {
  const map = new Map<string, SankeySourceUserInfo>()
  for (const row of sourceIpOptions) {
    if (row.name && row.users?.length) {
      const label = formatUserRefsCompact(row.users, row.user_count, userNames)
      const fullLabel = formatUserRefsFull(row.users, row.user_count, userNames)
      if (label) {
        map.set(row.name, { label, fullLabel, count: Math.max(row.user_count ?? 0, row.users.length) })
      }
    }
  }
  return map
}

export function buildDimensionCandidates(
  summary: Schema['TrafficConnectionReport']['summary'] | undefined,
  items: Schema['TrafficConnection'][],
  sourceIpOptions: Schema['TrafficConnectionSummary'][],
  userNames: ReadonlyMap<string, string>,
) {
  const fromSummary = (rows?: Schema['TrafficConnectionSummary'][]): DimensionCandidate[] =>
    (rows ?? []).filter(r => r.name).map(r => ({
      value: r.name,
      label: r.label ? `${r.name} (${r.label})` : r.name,
      sub: `${formatBytes(totalBytes(r))} · ${r.connections} 条`,
    }))
  const uniqueValues = (vals: (string | undefined)[]): DimensionCandidate[] => {
    const set = new Set<string>()
    const out: DimensionCandidate[] = []
    for (const v of vals) {
      if (v && !set.has(v)) {
        set.add(v)
        out.push({ value: v, label: v })
      }
    }
    return out
  }
  const mergeUnique = (primary: DimensionCandidate[], extra: DimensionCandidate[]): DimensionCandidate[] => {
    const seen = new Set(primary.map(p => p.value))
    return [...primary, ...extra.filter(e => !seen.has(e.value))]
  }
  return {
    source_ips: sourceIpOptions.map(r => ({
      value: r.name,
      label: r.name,
      sub: `${formatBytes(totalBytes(r))} · ${r.connections} 条`,
    })),
    users: (summary?.users ?? []).filter(r => r.name).map(r => ({
      value: r.name,
      label: r.label || userNames.get(r.name) || r.name,
      sub: `${formatBytes(totalBytes(r))} · ${r.connections} 条`,
    })),
    domains: mergeUnique(fromSummary(summary?.domains), uniqueValues(items.map(i => i.domain))),
    destination_ips: mergeUnique(fromSummary(summary?.destination_ips), uniqueValues(items.map(i => i.destination_ip))),
    destination_ports: mergeUnique(fromSummary(summary?.destination_ports), uniqueValues(items.map(i => i.destination_port ? String(i.destination_port) : undefined))),
    inbounds: mergeUnique(fromSummary(summary?.inbounds), uniqueValues(items.map(i => i.inbound))),
    protocols: mergeUnique(fromSummary(summary?.protocols), uniqueValues(items.map(i => i.inbound_type))),
    outbounds: mergeUnique(fromSummary(summary?.outbounds), uniqueValues(items.map(i => i.outbound))),
    outbound_types: mergeUnique(fromSummary(summary?.outbound_types), uniqueValues(items.map(i => i.outbound_type))),
    rules: mergeUnique(fromSummary(summary?.rules), uniqueValues(items.map(i => i.rule))),
    source_countries: fromSummary(summary?.source_countries),
    destination_countries: fromSummary(summary?.destination_countries),
    source_asns: fromSummary(summary?.source_asns),
    destination_asns: fromSummary(summary?.destination_asns),
  }
}

export function mergeAuditInsights(
  base: Schema['TrafficConnectionReport']['audit_insights'],
  heavy: Schema['TrafficConnectionReport']['audit_insights'],
): Schema['TrafficConnectionReport']['audit_insights'] {
  if (!heavy) return base
  if (!base) return heavy
  return {
    ...base,
    ...heavy,
    unique_source_ips: heavy.unique_source_ips || base.unique_source_ips,
    unique_domains: heavy.unique_domains || base.unique_domains,
    unique_destination_ips: heavy.unique_destination_ips || base.unique_destination_ips,
    unique_users: heavy.unique_users ?? base.unique_users,
    relay_connections: heavy.relay_connections ?? base.relay_connections,
  }
}
