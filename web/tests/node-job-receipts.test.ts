import { describe, expect, it } from 'vitest'
import { ApiError } from '../src/api/client'
import type { Schema } from '../src/api/types'
import { acceptedNodeJob, matchesFailedJob, nodeRetryKey, uncertainNodeWrite } from '@/shared/lib/node-job-receipts'

const job: Schema['NodeJob'] = {
  id: 'njob_one', node_id: 'sg-01', kind: 'restart', state: 'failed', result: null, message: null, error_code: null,
  created_at: '2026-11-02T12:00:00.000000Z', updated_at: '2026-11-02T12:00:00.123456Z',
}

describe('节点任务回执', () => {
  it('同一条失败回执复用重试标识，其他节点、任务和下一次失败独立', async () => {
    const key = await nodeRetryKey(job)
    expect(key).toMatch(/^[A-Za-z0-9_-]{16,128}$/)
    expect(await nodeRetryKey({ ...job })).toBe(key)
    expect(matchesFailedJob(job, { ...job })).toBe(true)
    for (const next of [{ ...job, node_id: 'sg-02' }, { ...job, id: 'njob_two' }, { ...job, kind: 'configure' }, { ...job, updated_at: '2026-11-02T12:00:00.123457Z' }]) {
      expect(matchesFailedJob(job, next)).toBe(false)
      expect(await nodeRetryKey(next)).not.toBe(key)
    }
    expect(matchesFailedJob(job, { ...job, state: 'running' })).toBe(false)
    expect(matchesFailedJob(job, undefined)).toBe(false)
  })
  it('无回执、超时和服务异常不算明确拒绝；明确的业务拒绝仍可识别', () => {
    for (const status of [0, 408, 500, 502, 504]) expect(uncertainNodeWrite(new ApiError('ERR', '', status))).toBe(true)
    expect(uncertainNodeWrite(new ApiError('API_UNAVAILABLE', '', 404))).toBe(true)
    expect(uncertainNodeWrite(new Error('network'))).toBe(true)
    expect(uncertainNodeWrite(new ApiError('NODE_BUSY', '', 409))).toBe(false)
    expect(acceptedNodeJob({ job_id: 'njob_one' }, job.id)).toBe(job.id)
    for (const id of ['', '   ', 'njob_two']) expect(() => acceptedNodeJob({ job_id: id }, job.id)).toThrow('匹配的任务编号')
  })
})
