import type { Schema, User } from '../api/types'

type Entry = Schema['PublicationEntry']
type Version = Schema['PublicationVersion']
type State = { nodes: Schema['Node'][]; groups: Schema['Group'][]; operations: Schema['Operation'][]; authorizedNodes?: Record<string, string[]>; publications?: Record<string, Version[]> }
const key = (e: Entry) => `${e.node_id}/${e.inbound_id}`

function intended(state: State, user: User): Entry[] {
  if (user.status === 'disabled') return []
  if (user.active_endpoints && user.active_endpoints.length > 0) {
    return user.active_endpoints.map(ep => {
      const node = state.nodes.find(n => n.id === ep.node_id)
      return {
        node_id: ep.node_id,
        node_name: ep.node_name || node?.name || ep.node_id,
        inbound_id: ep.inbound_id,
        tag: ep.tag,
        protocol: ep.protocol,
        client_name: `${ep.node_id}-${ep.protocol.toUpperCase()}`,
        server: node?.public_host ?? `${ep.node_id}.example.invalid`,
        port: ep.port,
        sni: node?.public_host ?? `${ep.node_id}.example.invalid`,
        alpn: ['anytls', 'tuic'].includes(ep.protocol) ? 'h3' : '',
        credential_generation: 1,
      }
    })
  }
  const nodes = new Set(state.authorizedNodes?.[user.id] ?? state.groups.filter(g => user.group_ids.includes(g.id)).flatMap(g => g.node_ids))
  const managed = new Set(['anytls', 'tuic', 'vless', 'vmess', 'trojan', 'hysteria2', 'shadowsocks'])
  return state.nodes.filter(n => nodes.has(n.id)).flatMap(n => n.inbounds.filter(i => i.active && managed.has(i.protocol)).map(i => ({
    node_id: n.id, node_name: n.name, inbound_id: i.inbound_id || i.tag, tag: i.tag, protocol: i.protocol, client_name: `${n.id}-${i.protocol.toUpperCase()}`,
    server: n.public_host, port: i.port, sni: n.public_host, alpn: ['anytls', 'tuic'].includes(i.protocol) ? 'h3' : '', credential_generation: 1,
  })))
}

export function recordDemoPublication(state: State, user: User, at: string) {
  state.publications ??= {}
  const versions = state.publications[user.id] ??= []
  const last = versions.at(-1)
  const previous = new Set(last?.entries.map(key))
  const operation = state.operations.find(op => op.user_id === user.id && ['create_user', 'enable_user', 'update_grants'].includes(op.kind))
  const waiting = new Set(operation?.targets.filter(t => t.state !== 'verified').map(t => t.node_id))
  const entries = intended(state, user).filter(e => previous.has(key(e)) || (user.subscription_state === 'published' && !waiting.has(e.node_id)))
  if (!entries.length && !last?.entries.length) return
  if (last?.generation === user.subscription_generation && JSON.stringify(last.entries) === JSON.stringify(entries)) return
  versions.push({ revision: (last?.revision ?? 0) + 1, generation: user.subscription_generation, kind: entries.length ? 'published' : 'withdrawn', published_at: at, entries })
}

export function demoPublications(state: State, user: User, revision: number | null): Schema['SubscriptionPublications'] | null {
  const versions = state.publications?.[user.id] ?? [], latest = versions.at(-1)
  const index = revision === null ? versions.length - 1 : versions.findIndex(v => v.revision === revision)
  if (revision !== null && index < 0) return null
  const version = versions[index], previous = versions[index - 1]
  const live = latest?.kind === 'published' ? latest : null
  const published = new Set(live?.entries.map(key))
  const pending = intended(state, user).filter(e => !published.has(key(e))).map(({ node_id, node_name, inbound_id, tag, protocol }) => ({ node_id, node_name, inbound_id, tag, protocol, reason: 'awaiting_verification' as const }))
  const before = new Map(previous?.entries.map(e => [key(e), e])), current = new Map(version?.entries.map(e => [key(e), e]))
  return { index_known: true, latest_revision: latest?.revision ?? 0, live_revision: live?.revision ?? null, version: version ?? null, pending,
    previous_revision: previous?.revision ?? null, next_revision: versions[index + 1]?.revision ?? null,
    diff: previous && version ? { link_reset: previous.generation !== version.generation,
      added: version.entries.filter(e => !before.has(key(e))), removed: previous.entries.filter(e => !current.has(key(e))),
      changed: version.entries.flatMap(after => { const old = before.get(key(after)); return old && JSON.stringify(old) !== JSON.stringify(after) ? [{ before: old, after }] : [] }),
    } : null }
}
