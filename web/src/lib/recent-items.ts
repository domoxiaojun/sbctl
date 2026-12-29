export type RecentItem = {
  kind: 'node' | 'user'
  id: string
  label: string
}

const STORAGE_KEY = 'sbctl-recent-items'
const MAX_RECENT = 6

export function readRecentItems(): RecentItem[] {
  try {
    if (typeof sessionStorage === 'undefined') return []
    const raw = sessionStorage.getItem(STORAGE_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter(
      (x): x is RecentItem =>
        !!x &&
        typeof x === 'object' &&
        (x.kind === 'node' || x.kind === 'user') &&
        typeof x.id === 'string' &&
        x.id.length > 0 &&
        typeof x.label === 'string' &&
        x.label.length > 0,
    ).slice(0, MAX_RECENT)
  } catch {
    return []
  }
}

export function recordRecentItem(item: RecentItem): RecentItem[] {
  if (!item.id || !item.label) return readRecentItems()
  const existing = readRecentItems().filter(x => !(x.kind === item.kind && x.id === item.id))
  const next = [item, ...existing].slice(0, MAX_RECENT)
  try {
    if (typeof sessionStorage !== 'undefined') {
      sessionStorage.setItem(STORAGE_KEY, JSON.stringify(next))
    }
  } catch {
    // Best effort session persistence.
  }
  return next
}

export function clearRecentItems() {
  try {
    if (typeof sessionStorage !== 'undefined') sessionStorage.removeItem(STORAGE_KEY)
  } catch {
    // Ignore storage errors.
  }
}
