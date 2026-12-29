import type { Node } from '@/api/types'
import { grantableNodeEndpoints, normalizeEndpointGrants, type EndpointGrant } from './grants'

// Keep node visibility separate from write targets. A matching endpoint never
// grants its siblings, and a region snapshot never grants future inbounds.
export function grantScope(nodes: Node[], region: string, protocol: string, search: string) {
  const q = search.trim().toLowerCase()
  const targets: EndpointGrant[] = []
  const filteredNodes = nodes.filter(n => {
    if (region && n.region !== region) return false
    const whole = !q || [n.name, n.id, n.location, n.region].some(v => v?.toLowerCase().includes(q))
    const matches = grantableNodeEndpoints(n).filter(ep =>
      (!protocol || ep.protocol === protocol) && (whole || `${ep.tag} ${ep.protocol} ${ep.port}`.toLowerCase().includes(q)))
    if (n.enabled !== false) {
      for (const ep of matches) targets.push({ node_id: n.id, inbound_id: ep.inbound_id })
    }
    return (whole && !protocol) || matches.length > 0
  })
  return { filteredNodes, targets: normalizeEndpointGrants(targets) }
}

export function selectionSize(nodes: Node[], groups: ReadonlyMap<string, string[]>, direct: ReadonlyMap<string, Set<string>>) {
  let count = 0, entries = 0
  for (const n of nodes) {
    if (n.enabled === false) continue
    const ids = direct.get(n.id)
    const full = groups.has(n.id) || ids?.has('*')
    const selected = grantableNodeEndpoints(n).filter(ep => full || ids?.has(ep.inbound_id)).length
    if (selected) count++
    entries += selected
  }
  return { nodes: count, entries }
}
