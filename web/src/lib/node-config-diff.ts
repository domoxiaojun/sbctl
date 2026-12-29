import type { Schema } from '@/api/types'

export type HistoryItem = Schema['NodeConfigHistoryItem']
export type SectionFilter = 'all' | 'inbounds' | 'route' | 'dns' | 'log' | 'ntp'
export type RollbackSection = 'route' | 'dns' | 'log' | 'ntp'

export type DiffLine = {
  kind: 'same' | 'add' | 'del'
  leftNo: number | null
  rightNo: number | null
  text: string
}

export const SECTION_OPTIONS: { value: SectionFilter; label: string }[] = [
  { value: 'all', label: '全部配置' },
  { value: 'inbounds', label: '协议入口' },
  { value: 'route', label: '路由' },
  { value: 'dns', label: 'DNS' },
  { value: 'log', label: '日志' },
  { value: 'ntp', label: 'NTP' },
]

export function extractSectionPretty(config: Record<string, unknown>, section: SectionFilter): string {
  if (section === 'all') return JSON.stringify(config ?? {}, null, 2)
  const val = config?.[section]
  return JSON.stringify(val ?? null, null, 2)
}

export function computeLineDiff(leftText: string, rightText: string): DiffLine[] {
  const a = leftText === '' ? [] : leftText.split('\n')
  const b = rightText === '' ? [] : rightText.split('\n')

  // Guard DP memory/CPU on extraordinarily large configs (> 1200 lines each).
  if (a.length * b.length > 1_200_000) {
    const out: DiffLine[] = []
    const maxLen = Math.max(a.length, b.length)
    for (let i = 0; i < maxLen; i++) {
      if (i < a.length && i < b.length && a[i] === b[i]) {
        out.push({ kind: 'same', leftNo: i + 1, rightNo: i + 1, text: a[i] })
      } else {
        if (i < a.length) out.push({ kind: 'del', leftNo: i + 1, rightNo: null, text: a[i] })
        if (i < b.length) out.push({ kind: 'add', leftNo: null, rightNo: i + 1, text: b[i] })
      }
    }
    return out
  }

  const m = a.length
  const n = b.length
  const dp = new Int32Array((m + 1) * (n + 1))
  const stride = n + 1
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      if (a[i] === b[j]) {
        dp[i * stride + j] = dp[(i + 1) * stride + (j + 1)] + 1
      } else {
        const down = dp[(i + 1) * stride + j]
        const right = dp[i * stride + (j + 1)]
        dp[i * stride + j] = down >= right ? down : right
      }
    }
  }

  const result: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      result.push({ kind: 'same', leftNo: i + 1, rightNo: j + 1, text: a[i] })
      i++
      j++
    } else if (dp[(i + 1) * stride + j] >= dp[i * stride + (j + 1)]) {
      result.push({ kind: 'del', leftNo: i + 1, rightNo: null, text: a[i] })
      i++
    } else {
      result.push({ kind: 'add', leftNo: null, rightNo: j + 1, text: b[j] })
      j++
    }
  }
  while (i < m) {
    result.push({ kind: 'del', leftNo: i + 1, rightNo: null, text: a[i] })
    i++
  }
  while (j < n) {
    result.push({ kind: 'add', leftNo: null, rightNo: j + 1, text: b[j] })
    j++
  }
  return result
}

export function sourceLabel(source: HistoryItem['source']) {
  return source === 'controller' ? '主控下发' : '外部修改'
}

export function isRollbackSection(s: SectionFilter): s is RollbackSection {
  return s === 'route' || s === 'dns' || s === 'log' || s === 'ntp'
}

export function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}
