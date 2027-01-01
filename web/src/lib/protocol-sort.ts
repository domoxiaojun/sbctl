export type SortableProtocolInbound = {
  tag: string
  protocol: string
  port?: number
  enabled?: boolean
  retiring?: boolean
  manageable?: boolean
}

const naturalCompare = (a: string, b: string): number =>
  a.localeCompare(b, 'en', { numeric: true, sensitivity: 'base' }) || a.localeCompare(b, 'en')

export function isForwardProtocol(protocol: string): boolean {
  return protocol.trim().toLowerCase() === 'direct'
}

/**
 * Default display tier for node protocol inbounds:
 *   0: active proxy protocols (A-Z)
 *   1: active port-forwarding protocols (`direct`)
 *   2: disabled / retiring proxy protocols
 *   3: disabled / retiring port-forwarding protocols (`direct`)
 */
export function protocolInboundTier(item: Pick<SortableProtocolInbound, 'protocol' | 'enabled' | 'retiring'>): number {
  const inactive = item.enabled === false || Boolean(item.retiring)
  const forward = isForwardProtocol(item.protocol)
  return (inactive ? 2 : 0) + (forward ? 1 : 0)
}

export function compareProtocolNames(a: string, b: string): number {
  const forwardDiff = Number(isForwardProtocol(a)) - Number(isForwardProtocol(b))
  if (forwardDiff !== 0) return forwardDiff
  return naturalCompare(a.trim().toLowerCase(), b.trim().toLowerCase())
}

export function compareProtocolInbounds(a: SortableProtocolInbound, b: SortableProtocolInbound): number {
  const tierDiff = protocolInboundTier(a) - protocolInboundTier(b)
  if (tierDiff !== 0) return tierDiff

  const protoDiff = naturalCompare(a.protocol.trim().toLowerCase(), b.protocol.trim().toLowerCase())
  if (protoDiff !== 0) return protoDiff

  if (typeof a.manageable === 'boolean' && typeof b.manageable === 'boolean') {
    const manageableDiff = Number(!a.manageable) - Number(!b.manageable)
    if (manageableDiff !== 0) return manageableDiff
  }

  const tagDiff = naturalCompare(a.tag, b.tag)
  if (tagDiff !== 0) return tagDiff

  return (a.port ?? 0) - (b.port ?? 0)
}
