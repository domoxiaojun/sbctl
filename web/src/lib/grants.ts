import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Filters, Node, Schema, User } from '@/api/types'

export type EndpointGrant = Schema['EndpointGrant']

export async function fetchAllNodes(
  signal?: AbortSignal,
  options?: { sort?: Filters['sort']; view?: 'summary' | 'full' },
): Promise<Node[]> {
  const isSummary = options?.view !== 'full'
  const limit = isSummary ? 200 : 50
  const base: Filters = {
    page_size: limit,
    ...(isSummary ? { view: 'summary' } : {}),
    ...(options?.sort ? { sort: options.sort } : {}),
  }
  const first = await api.nodes({ ...base, page: 1 }, signal)
  const items = [...first.items]
  const pageSize = first.page_size || limit
  const totalPages = Math.min(10, Math.ceil(first.total / pageSize))
  if (totalPages > 1) {
    const rest = await Promise.all(
      Array.from({ length: totalPages - 1 }, (_, i) => api.nodes({ ...base, page: i + 2 }, signal)),
    )
    for (const next of rest) items.push(...next.items)
  }
  const seen = new Set<string>()
  return items.filter(n => !seen.has(n.id) && seen.add(n.id))
}

export async function fetchAllUsers(
  signal?: AbortSignal,
  options?: { archived?: Filters['archived']; view?: 'summary' | 'full' },
): Promise<User[]> {
  const isSummary = options?.view !== 'full'
  const limit = isSummary ? 200 : 50
  const base: Filters = {
    page_size: limit,
    ...(isSummary ? { view: 'summary' } : {}),
    ...(options?.archived ? { archived: options.archived } : {}),
  }
  const first = await api.users({ ...base, page: 1 }, signal)
  const items = [...first.items]
  const pageSize = first.page_size || limit
  const totalPages = Math.min(10, Math.ceil(first.total / pageSize))
  if (totalPages > 1) {
    const rest = await Promise.all(
      Array.from({ length: totalPages - 1 }, (_, i) => api.users({ ...base, page: i + 2 }, signal)),
    )
    for (const next of rest) items.push(...next.items)
  }
  const seen = new Set<string>()
  return items.filter(u => !seen.has(u.id) && seen.add(u.id))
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
