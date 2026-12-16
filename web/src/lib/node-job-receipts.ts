import { ApiError } from '@/api/client'
import type { Schema } from '@/api/types'

type Job = Schema['NodeJob']

// A lost POST response is not evidence that the controller rejected the job.
export function uncertainNodeWrite(error: unknown) {
  return !(error instanceof ApiError) || error.code === 'API_UNAVAILABLE'
    || error.status < 400 || error.status === 408 || error.status >= 500
}

export function acceptedNodeJob(receipt: Schema['NodeJobAccepted'], expectedId?: string) {
  if (!receipt || typeof receipt.job_id !== 'string' || !/^[a-z][a-z0-9_-]{2,79}$/.test(receipt.job_id)
    || (expectedId !== undefined && receipt.job_id !== expectedId)) {
    throw new ApiError('JOB_RECEIPT_INVALID', '主控未返回匹配的任务编号。')
  }
  return receipt.job_id
}

export function matchesFailedJob(snapshot: Job, current?: Job) {
  return snapshot.state === 'failed' && current?.state === 'failed'
    && snapshot.id === current.id && snapshot.node_id === current.node_id
    && snapshot.kind === current.kind && !!snapshot.updated_at && snapshot.updated_at === current.updated_at
}

// The controller reuses the job ID on retry but advances updated_at on every
// transition. Keep the original precision, including microseconds. This also
// deduplicates a second click from another tab of the same admin.
export async function nodeRetryKey(snapshot: Job) {
  const identity = JSON.stringify([snapshot.node_id, snapshot.id, snapshot.kind, snapshot.updated_at])
  const hash = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(identity))
  return 'retry-' + Array.from(new Uint8Array(hash), byte => byte.toString(16).padStart(2, '0')).join('')
}
