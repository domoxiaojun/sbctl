import { beforeEach, describe, expect, it } from 'vitest'
import { clearRecentItems, readRecentItems, recordRecentItem } from '../src/lib/recent-items'

function createMemoryStorage(): Storage {
  const store = new Map<string, string>()
  return {
    get length() { return store.size },
    clear() { store.clear() },
    getItem(key: string) { return store.get(key) ?? null },
    key(index: number) { return [...store.keys()][index] ?? null },
    removeItem(key: string) { store.delete(key) },
    setItem(key: string, value: string) { store.set(key, value) },
  }
}

describe('recent-items session cache', () => {
  beforeEach(() => {
    Object.defineProperty(globalThis, 'sessionStorage', {
      value: createMemoryStorage(),
      configurable: true,
      writable: true,
    })
  })

  it('records, deduplicates, moves latest to top, and caps at 6 items', () => {
    for (let i = 1; i <= 7; i++) {
      recordRecentItem({ kind: 'node', id: `node_${i}`, label: `节点 ${i}` })
    }
    const items = readRecentItems()
    expect(items).toHaveLength(6)
    expect(items[0]).toEqual({ kind: 'node', id: 'node_7', label: '节点 7' })
    expect(items.some(x => x.id === 'node_1')).toBe(false)

    recordRecentItem({ kind: 'node', id: 'node_3', label: '节点 3 更新' })
    const reordered = readRecentItems()
    expect(reordered[0]).toEqual({ kind: 'node', id: 'node_3', label: '节点 3 更新' })
    expect(reordered.filter(x => x.id === 'node_3')).toHaveLength(1)
  })

  it('clears cleanly on logout and ignores corrupt JSON', () => {
    recordRecentItem({ kind: 'user', id: 'usr_1', label: '测试用户' })
    expect(readRecentItems()).toHaveLength(1)
    clearRecentItems()
    expect(readRecentItems()).toEqual([])

    sessionStorage.setItem('sbctl-recent-items', '{invalid')
    expect(readRecentItems()).toEqual([])
  })
})
