import type { Filters } from '@/api/types'

// Keep only inventory context on links into and out of node routes.
// Local selections and node/traffic tabs must not leak into the first page back.
export function nodeListSearch({ q, status, region, sort, page, page_size }: Filters): Filters {
  return { q, status, region, sort, page, page_size }
}
