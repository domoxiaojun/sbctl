import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Filters, Node, Schema } from '@/api/types'

export type EndpointGrant = Schema['EndpointGrant']

export async function fetchGrantInventory<T extends { id: string }>(load: (page: number) => Promise<{ items: T[]; total: number; page_size: number }>): Promise<T[]> {
  const first = await load(1)
  const items = [...first.items]
  const totalPages = Math.ceil(first.total / (first.page_size || 50))
  for (let start = 2; start <= totalPages; start += 4) {
    const pages = await Promise.all(Array.from({ length: Math.min(4, totalPages - start + 1) }, (_, i) => load(start + i)))
    for (const next of pages) items.push(...next.items)
  }
  const seen = new Set<string>()
  return items.filter(item => !seen.has(item.id) && seen.add(item.id))
}

export function fetchAllNodes(signal?: AbortSignal, options?: { sort?: Filters['sort'] }): Promise<Node[]> {
  return fetchGrantInventory(page => api.nodes({ page_size: 50, page, ...options }, signal))
}

export function useAllNodesForGrants(enabled: boolean) {
  return useQuery({
    queryKey: ['nodes', 'all', 'default'],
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
  if (node.config_external_drift) return []
  return (node.managed_endpoints ?? []).filter(ep => !ep.retiring)
}
