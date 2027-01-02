import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError } from '@/api/client'
import type { Schema } from '@/api/types'
import { acceptedNodeJob } from '@/shared/lib/node-job-receipts'

function sleepAbortable(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException('Aborted', 'AbortError'))
      return
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      clearTimeout(timer)
      reject(new DOMException('Aborted', 'AbortError'))
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

export async function waitNodeJob(
  jobId: string,
  options?: { signal?: AbortSignal; maxPolls?: number; intervalMs?: number; throwOnFailed?: boolean },
): Promise<Schema['NodeJob']> {
  const maxPolls = options?.maxPolls ?? 240
  const intervalMs = options?.intervalMs ?? 1000
  const throwOnFailed = options?.throwOnFailed ?? true
  for (let i = 0; i < maxPolls; i++) {
    if (options?.signal?.aborted) throw new DOMException('Aborted', 'AbortError')
    const job = await api.nodeJob(jobId, options?.signal)
    if (job.state === 'completed') return job
    if (job.state === 'failed') {
      if (throwOnFailed) {
        throw new ApiError(job.error_code ?? 'NODE_JOB_FAILED', job.message ?? '节点任务失败')
      }
      return job
    }
    await sleepAbortable(intervalMs, options?.signal)
  }
  throw new Error('等待节点回执超时')
}

const storagePrefix = 'sbctl-active-node-job:'
const changeEvent = 'sbctl-node-job-changed'
const activeJobs = new Map<string, string>()

function subscribe(onChange: () => void) {
  window.addEventListener(changeEvent, onChange)
  return () => window.removeEventListener(changeEvent, onChange)
}

function readNodeJobId(nodeId: string): string {
  const cached = activeJobs.get(nodeId)
  if (cached !== undefined) return cached
  try { return sessionStorage.getItem(storagePrefix + nodeId) ?? '' } catch { return '' }
}

function setNodeJobId(nodeId: string, jobId: string) {
  if (jobId) {
    activeJobs.set(nodeId, jobId)
    try { sessionStorage.setItem(storagePrefix + nodeId, jobId) } catch { /* Best effort */ }
  } else {
    activeJobs.delete(nodeId)
    try { sessionStorage.removeItem(storagePrefix + nodeId) } catch { /* Best effort */ }
  }
  window.dispatchEvent(new Event(changeEvent))
}

export function clearAllNodeJobs() {
  activeJobs.clear()
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const k = sessionStorage.key(i)
      if (k?.startsWith(storagePrefix)) sessionStorage.removeItem(k)
    }
  } catch { /* Best effort */ }
  window.dispatchEvent(new Event(changeEvent))
}

export function useNodeCommand(nodeId: string) {
  const client = useQueryClient()
  const activeJobId = useSyncExternalStore(subscribe, () => readNodeJobId(nodeId), () => '')
  const [settled, setSettled] = useState<{ nodeId: string; id: string } | null>(null)
  const displayJobId = activeJobId || (settled?.nodeId === nodeId ? settled.id : '')
  const handled = useRef('')
  const job = useQuery({
    queryKey: ['node-job', displayJobId],
    enabled: !!activeJobId,
    queryFn: async ({ signal }) => {
      const receipt = await api.nodeJob(activeJobId, signal)
      if (receipt.id !== activeJobId || receipt.node_id !== nodeId || !['queued', 'running', 'completed', 'failed'].includes(receipt.state)) {
        throw new Error('任务回执与当前节点不符或状态无效。')
      }
      return receipt
    },
    refetchInterval: q => !q.state.error && ['queued', 'running'].includes(q.state.data?.state ?? '') ? 1000 : false,
  })
  const submit = useMutation({
    gcTime: 0,
    mutationFn: async ({ input, key }: { input: Schema['NodeJobInput']; key: string }) =>
      acceptedNodeJob(await api.submitNodeJob(input, key)),
    onSuccess: async id => {
      setSettled(null)
      setNodeJobId(nodeId, id)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }),
        client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
      ])
    },
  })
  useEffect(() => {
    if (!job.data || !['completed', 'failed'].includes(job.data.state)) return
    const signature = `${job.data.id}:${job.data.state}`
    if (handled.current === signature) return
    handled.current = signature
    setSettled({ nodeId, id: job.data.id })
    activeJobs.delete(nodeId)
    try { sessionStorage.removeItem(storagePrefix + nodeId) } catch { /* Best effort */ }
    for (const key of [['node-config', nodeId], ['node', nodeId], ['nodes'], ['node-jobs', nodeId]]) void client.invalidateQueries({ queryKey: key })
  }, [job.data, client, nodeId])
  // The first GET may still be pending or have failed after an accepted POST.
  // An absent status is not permission to send the same command again.
  const pending = !!activeJobId && !['completed', 'failed'].includes(job.data?.state ?? '')
  const unreadId = pending && job.error ? activeJobId : null
  const stopTracking = () => {
    if (unreadId && readNodeJobId(nodeId) === unreadId) {
      setSettled(null)
      setNodeJobId(nodeId, '')
    }
  }
  return { submit, job, busy: submit.isPending || pending, unreadId, stopTracking }
}
