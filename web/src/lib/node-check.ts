import type { Schema } from '@/api/types'

// A completed job means the diagnostic ran, not that the node is ready.
// Checks marked not_run/not_applicable don't count as passes or failures.
export function nodeCheck(result: Schema['NodeJob']['result']) {
  const checks = Array.isArray(result?.checks)
    ? result.checks.filter((v): v is Record<string, unknown> => !!v && typeof v === 'object' && !['not_run', 'not_applicable'].includes(v.status))
    : []
  const failed = checks.filter(c => c.status === 'failed' || c.ok === false)
  if (failed.length || result?.ready === false) {
    const details = failed.map(c => [c.name, c.message].filter(s => typeof s === 'string' && s).join('：')).filter(Boolean)
    return { attention: true, note: details.join('；') || '节点未就绪，请核对检查结果。' }
  }
  const passed = checks.filter(c => c.ok === true || c.status === 'passed').length
  if (!passed && result?.ready !== true) return { attention: true, note: '缺少有效检查回执，无法确认节点状态。' }
  return { attention: false, note: passed ? `${passed} 项检查通过` : '节点检查通过' }
}
