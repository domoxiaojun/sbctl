import type { Filters } from '@/api/types'

export type NodeListSearch = Filters & { nodes_view?: 'directory' | 'matrix' | 'routing' | 'outbounds' }

// Keep only inventory context on links into and out of node routes.
// Local selections and node/traffic tabs must not leak into the first page back.
export function nodeListSearch({ q, status, region, sort, page, page_size, nodes_view }: NodeListSearch): NodeListSearch {
  return { q, status, region, sort, page, page_size, ...(nodes_view === 'matrix' || nodes_view === 'routing' || nodes_view === 'outbounds' ? { nodes_view } : {}) }
}
