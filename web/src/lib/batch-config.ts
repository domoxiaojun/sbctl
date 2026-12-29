import type { Schema } from '@/api/types'

export type Section = Schema['ConfigChange']['section']
export type View = Schema['NodeConfigView']
export const SECTION_OPTIONS: { value: Section; label: string }[] = [
  { value: 'route', label: '路由 (route)' },
  { value: 'dns', label: 'DNS (dns)' },
  { value: 'log', label: '日志 (log)' },
  { value: 'ntp', label: 'NTP (ntp)' },
]

export function parseSectionJSON(text: string): { value?: Record<string, unknown>; error?: string } {
  try {
    const parsed: unknown = JSON.parse(text)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return { value: parsed as Record<string, unknown> }
    }
    return { error: '请输入合法的 JSON 对象（例如 {}）。' }
  } catch (err) {
    return { error: `JSON 语法错误：${err instanceof Error ? err.message : '无法解析'}` }
  }
}
