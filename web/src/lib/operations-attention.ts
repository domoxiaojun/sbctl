import type { Node, Operation, Schema } from '@/api/types'

export type OperationalHealth = Schema['SystemOperationalHealth']

export function knownCount(value: number | null | undefined): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export const restorePointHours = 24
const staleSyncMs = 5 * 60 * 1000

const clockDriftToleranceMs = 60_000

export type RestorePoint = { state: 'unknown' | 'unverified' } | { state: 'verified' | 'old'; verifiedAt: string; backupAt: string }
export function restorePoint(health: OperationalHealth | undefined, asOf: number): RestorePoint {
  if (health?.restore_state === 'unverified') return { state: 'unverified' }
  const verifiedAt = health?.last_restore_verified_at, backupAt = health?.last_restore_backup_at
  if (health?.restore_state !== 'verified' || !verifiedAt || !backupAt) return { state: 'unknown' }
  const verification = Date.parse(verifiedAt), backup = Date.parse(backupAt)
  if (![asOf, verification, backup].every(Number.isFinite) || backup > verification + clockDriftToleranceMs || verification > asOf + clockDriftToleranceMs) return { state: 'unknown' }
  return { state: asOf - backup > restorePointHours * 3600_000 ? 'old' : 'verified', verifiedAt, backupAt }
}

const revokeMissing = new Set(['queued', 'applied', 'unreachable', 'failed', 'revoke_blocked'])

export function pendingRevocations(operations: Operation[]): { operation: Operation; pending: number }[] {
  const result = []
  const seen = new Set<string>()
  // Pass newest observations first, before older filtered copies.
  for (const operation of operations) {
    if (seen.has(operation.id)) continue
    seen.add(operation.id)
    if (!['queued', 'running', 'partial', 'failed'].includes(operation.state)) continue
    // A generic grant change can add access. Only use ordinary pending
    // targets for a disable, or the explicit revocation-blocked state.
    const pending = operation.targets.filter(target => target.state === 'revoke_blocked' ||
      (operation.kind === 'disable_user' && revokeMissing.has(target.state))).length
    if (pending > 0 || operation.kind === 'disable_user' && operation.subscription_state === 'revoke_pending') {
      result.push({ operation, pending })
    }
  }
  return result.sort((a, b) => Date.parse(a.operation.created_at) - Date.parse(b.operation.created_at))
}

export function syncConcern(node: Node, asOf: number): string | undefined {
  if (node.config_sync_state === 'conflict') return '节点配置冲突，自动写入暂停'
  if (node.config_sync_state === 'pending_restart') return '已检测到改动，尚未在节点生效'
  if (node.config_sync_error) return '上次配置同步有错误'
  if (node.config_sync_state === 'pending_sync' && asOf - Date.parse(node.config_sync_at ?? '') >= staleSyncMs) return '配置同步已等待至少 5 分钟'
}
