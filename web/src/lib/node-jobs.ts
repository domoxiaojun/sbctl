import { useEffect, useRef, useSyncExternalStore } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { acceptedNodeJob } from './node-job-receipts'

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
  const jobId = useSyncExternalStore(subscribe, () => readNodeJobId(nodeId), () => '')
  const handled = useRef('')
  const job = useQuery({
    queryKey: ['node-job', jobId],
    enabled: !!jobId,
    queryFn: async ({ signal }) => {
      const receipt = await api.nodeJob(jobId, signal)
      if (receipt.id !== jobId || receipt.node_id !== nodeId || !['queued', 'running', 'completed', 'failed'].includes(receipt.state)) {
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
    try { sessionStorage.removeItem(storagePrefix + nodeId) } catch { /* Best effort */ }
    for (const key of [['node-config', nodeId], ['node', nodeId], ['nodes'], ['node-jobs', nodeId]]) void client.invalidateQueries({ queryKey: key })
  }, [job.data, client, nodeId])
  // The first GET may still be pending or have failed after an accepted POST.
  // An absent status is not permission to send the same command again.
  const pending = !!jobId && !['completed', 'failed'].includes(job.data?.state ?? '')
  const unreadId = pending && job.error ? jobId : null
  const stopTracking = () => {
    if (unreadId && readNodeJobId(nodeId) === unreadId) setNodeJobId(nodeId, '')
  }
  return { submit, job, busy: submit.isPending || pending, unreadId, stopTracking }
}
