import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Filters, Node, Schema } from '@/api/types'

export type EndpointGrant = Schema['EndpointGrant']

export async function fetchAllNodes(signal?: AbortSignal, options?: { sort?: Filters['sort'] }): Promise<Node[]> {
  const base = { page_size: 50, ...(options?.sort ? { sort: options.sort } : {}) }
  const first = await api.nodes({ ...base, page: 1 }, signal)
  const items = [...first.items]
  const pageSize = first.page_size || 50
  const totalPages = Math.min(10, Math.ceil(first.total / pageSize))
  for (let p = 2; p <= totalPages; p++) {
    const next = await api.nodes({ ...base, page: p }, signal)
    if (!next.items.length) break
    items.push(...next.items)
  }
  const seen = new Set<string>()
  return items.filter(n => !seen.has(n.id) && seen.add(n.id))
}

export function useAllNodesForGrants(enabled: boolean) {
  return useQuery({
    queryKey: ['nodes', 'all-for-grants'],
    queryFn: ({ signal }) => fetchAllNodes(signal),
    enabled,
    staleTime: 15_000,
    retry: false,
  })
}

export function normalizeEndpointGrants(items: EndpointGrant[]): EndpointGrant[] {
  const wildcards = new Set<string>()
  for (const it of items) {
    if (!it.inbound_id || it.inbound_id === '*') wildcards.add(it.node_id)
  }
  const seen = new Set<string>()
  const out: EndpointGrant[] = []
  for (const it of items) {
    const inbound_id = it.inbound_id || '*'
    if (wildcards.has(it.node_id) && inbound_id !== '*') continue
    const key = `${it.node_id}/${inbound_id}`
    if (seen.has(key)) continue
    seen.add(key)
    out.push({ node_id: it.node_id, inbound_id })
  }
  return out.sort((a, b) => a.node_id.localeCompare(b.node_id) || a.inbound_id.localeCompare(b.inbound_id))
}

export function grantableNodeEndpoints(node: Node): Schema['NodeManagedEndpoint'][] {
  return (node.managed_endpoints ?? []).filter(ep => !ep.retiring)
}

export function unmanagedProxyInboundsCount(node: Node): number {
  const managedTags = new Set((node.managed_endpoints ?? []).map(ep => ep.tag))
  const managedIds = new Set((node.managed_endpoints ?? []).map(ep => ep.inbound_id))
  return node.inbounds.filter(i =>
    i.active &&
    i.protocol !== 'direct' &&
    !(i.inbound_id && managedIds.has(i.inbound_id)) &&
    !managedTags.has(i.tag),
  ).length
}
