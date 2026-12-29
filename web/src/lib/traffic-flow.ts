import type { Schema } from '@/api/types'

export type FlowLink = Schema['ManagedTrafficBreakdown']['links'][number]
type FlowPoint = { id: string; total: bigint }
function rank(totals: Map<string, bigint>): FlowPoint[] {
  const points = Array.from(totals, ([id, total]) => ({id, total}))
  points.sort((a, b) => a.total === b.total ? a.id.localeCompare(b.id) : a.total > b.total ? -1 : 1)
  if (points.length <= 6) return points
  return [...points.slice(0, 5), {id: '', total: points.slice(5).reduce((n, p) => n + p.total, 0n)}]
}

// Cap the SVG at 36 ribbons. Remaining users and nodes retain their weight
// in explicit Other buckets. Transfer counts stay integral through grouping.
export function trafficFlow(links: FlowLink[]) {
  const user = new Map<string, bigint>(), node = new Map<string, bigint>()
  for (const l of links) {
    const bytes = BigInt(l.upload_bytes) + BigInt(l.download_bytes)
    user.set(l.user_id, (user.get(l.user_id) ?? 0n) + bytes)
    node.set(l.node_id, (node.get(l.node_id) ?? 0n) + bytes)
  }
  const users = rank(user), nodes = rank(node)
  const matrix = users.map(() => nodes.map(() => 0n))
  for (const l of links) {
    const i = users.findIndex(u => u.id === l.user_id), j = nodes.findIndex(n => n.id === l.node_id)
    matrix[i < 0 ? users.length - 1 : i][j < 0 ? nodes.length - 1 : j] += BigInt(l.upload_bytes) + BigInt(l.download_bytes)
  }
  const height = Math.max(users.length, nodes.length) * 56
  const max = Number([...users, ...nodes].map(p => p.total).reduce((v, t) => t > v ? t : v, 1n))
  const offsets = (points: FlowPoint[]) => points.map((p, i) => (height - points.length * 56) / 2 + i * 56 + 28 - 18 * Number(p.total) / max)
  const left = offsets(users), right = offsets(nodes)
  const ribbons = matrix.flatMap((row, i) => row.flatMap((bytes, j) => {
    if (!bytes) return []
    const width = 36 * Number(bytes) / max
    const y = left[i] + width / 2, z = right[j] + width / 2
    left[i] += width
    right[j] += width
    return [{ i, j, bytes, width, path: `M0 ${y} C210 ${y} 190 ${z} 400 ${z}` }]
  }))
  return { users, nodes, ribbons, height }
}
