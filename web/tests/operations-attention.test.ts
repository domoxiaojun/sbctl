import { describe, expect, test } from 'vitest'
import type { Node, Operation, Schema } from '../src/api/types'
import { pendingRevocations, restorePoint, syncConcern } from '@/shared/lib/operations-attention'

const stamp = Date.parse('2026-12-16T11:00:00Z')
const ago = (seconds: number) => new Date(stamp - 1000 * seconds).toISOString()

const baseOp: Operation = {
  id: 'op-test-001',
  kind: 'disable_user',
  subject: '陈同学',
  user_id: 'usr-1',
  state: 'partial',
  created_at: ago(120),
  targets: [{ node_id: 'a', name: 'A', state: 'unreachable', message: '等待回执' }],
  subscription_state: 'revoke_pending',
}

const baseNode = {
  id: 'sg-01',
  name: '新加坡 01',
  region: 'sg',
  location: '新加坡',
  status: 'online',
  enabled: true,
  config_sync_state: 'pending_sync',
  config_sync_error: null,
  config_sync_at: ago(60),
} as unknown as Node

describe('只对当前、有确切证据的状态提示运维动作', () => {
  test('不把尚未验证的新增授权误报为待撤销，不复活旧的部分完成快照', () => {
    const op: Operation = { ...baseOp }
    expect(pendingRevocations([op, op])).toMatchObject([{ operation: { id: op.id }, pending: 1 }])
    expect(pendingRevocations([{ ...op, state: 'completed' }, op])).toEqual([])
    expect(pendingRevocations([{ ...op, kind: 'update_grants' }])).toEqual([])
    expect(pendingRevocations([{ ...op, kind: 'update_grants', targets: [{ ...op.targets[0], state: 'revoke_blocked' }] }])).toHaveLength(1)
    expect(pendingRevocations([{ ...op, targets: [], subscription_state: 'revoke_pending' }])).toMatchObject([{ pending: 0 }])
  })

  test('过期依据备份数据时刻，不是最近跑完验证的时间；未知不冒充已验证', () => {
    const evidence: Schema['SystemOperationalHealth'] = {
      lifecycle: null, revoke: null, publication: null,
      disk_available_bytes: { control: null, traffic: null, backup: null }, subscription_store: { state: 'unknown', sampled: false },
      restore_state: 'verified', last_restore_verified_at: ago(10), last_restore_backup_at: ago(25 * 3600),
    }
    expect(restorePoint(undefined, stamp).state).toBe('unknown')
    expect(restorePoint({ ...evidence, last_restore_backup_at: null }, stamp).state).toBe('unknown')
    expect(restorePoint({ ...evidence, restore_state: 'unverified' }, stamp).state).toBe('unverified')
    expect(restorePoint({ ...evidence, restore_state: 'unknown' }, stamp).state).toBe('unknown')
    expect(restorePoint({ ...evidence, last_restore_verified_at: ago(-60) }, stamp).state).toBe('unknown')
    expect(restorePoint(evidence, stamp).state).toBe('old')
    expect(restorePoint({ ...evidence, last_restore_backup_at: ago(23 * 3600) }, stamp).state).toBe('verified')
    expect(restorePoint({ ...evidence, last_restore_backup_at: ago(1) }, stamp).state).toBe('unknown')
  })

  test('正在进行的新同步和更新时间不明的同步不误报停滞', () => {
    const node: Node = { ...baseNode, config_sync_state: 'pending_sync', config_sync_error: null }
    expect(syncConcern({ ...node, config_sync_at: null }, stamp)).toBeUndefined()
    expect(syncConcern({ ...node, config_sync_at: ago(299) }, stamp)).toBeUndefined()
    expect(syncConcern({ ...node, config_sync_at: ago(300) }, stamp)).toContain('5 分钟')
    expect(syncConcern({ ...node, config_sync_state: 'pending_restart' }, stamp)).toContain('尚未在节点生效')
  })
})
