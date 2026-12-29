import type { Filters, Node } from '@/api/types'

export function controlState(node: Node) {
  return node.agent_state === 'online' ? '管理通道在线' : node.agent_state === 'offline' ? '管理通道失联' : '管理通道未登记'
}

// Keep only inventory context on links into and out of node routes.
// Local selections and node/traffic tabs must not leak into the first page back.
export function nodeListSearch({ q, status, region, sort, page, page_size }: Filters): Filters {
  return { q, status, region, sort, page, page_size }
}
