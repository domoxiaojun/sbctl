import { getActiveLocale } from '@/shared/lib/i18n'

export type SortDir = 'asc' | 'desc'
export type SortState<K extends string = string> = { key: K; dir: SortDir }
export type SortableValue = string | number | bigint

export function compareSortValues(a: SortableValue, b: SortableValue): number {
  if (typeof a === 'bigint' && typeof b === 'bigint') return a < b ? -1 : a > b ? 1 : 0
  if (typeof a === 'number' && typeof b === 'number') {
    const an = Number.isFinite(a) ? a : -Infinity
    const bn = Number.isFinite(b) ? b : -Infinity
    return an < bn ? -1 : an > bn ? 1 : 0
  }
  return String(a).localeCompare(String(b), getActiveLocale(), { numeric: true, sensitivity: 'base' })
}

export function toggleSort<K extends string>(
  current: SortState<K> | null,
  key: K,
  defaultDir: SortDir = 'desc',
): SortState<K> {
  if (current && current.key === key) {
    return { key, dir: current.dir === 'asc' ? 'desc' : 'asc' }
  }
  return { key, dir: defaultDir }
}

export function sortRows<T, K extends string>(
  rows: readonly T[],
  state: SortState<K> | null,
  getters: Partial<Record<K, (row: T) => SortableValue>>,
  tieBreak?: (row: T) => string,
): T[] {
  if (!state) return [...rows]
  const getter = getters[state.key]
  if (!getter) return [...rows]
  const factor = state.dir === 'asc' ? 1 : -1
  return [...rows].sort((a, b) => {
    const diff = compareSortValues(getter(a), getter(b))
    if (diff !== 0) return diff * factor
    return tieBreak ? compareSortValues(tieBreak(a), tieBreak(b)) : 0
  })
}
