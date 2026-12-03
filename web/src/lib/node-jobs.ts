import { useEffect, useRef, useSyncExternalStore } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'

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
  const job = useQuery({ queryKey: ['node-job', jobId], queryFn: ({ signal }) => api.nodeJob(jobId, signal), enabled: !!jobId, refetchInterval: q => ['queued', 'running'].includes(q.state.data?.state ?? '') ? 1000 : false })
  const submit = useMutation({ gcTime: 0, mutationFn: ({ input, key }: { input: Schema['NodeJobInput']; key: string }) => api.submitNodeJob(input, key), onSuccess: async result => {
    setNodeJobId(nodeId, result.job_id)
    await Promise.all([
      client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }),
      client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
    ])
  } })
  useEffect(() => {
    if (!job.data || !['completed', 'failed'].includes(job.data.state)) return
    const signature = `${job.data.id}:${job.data.state}`
    if (handled.current === signature) return
    handled.current = signature
    try { sessionStorage.removeItem(storagePrefix + nodeId) } catch { /* Best effort */ }
    for (const key of [['node-config', nodeId], ['node', nodeId], ['nodes'], ['node-jobs', nodeId]]) void client.invalidateQueries({ queryKey: key })
  }, [job.data, client, nodeId])
  return { submit, job, busy: submit.isPending || ['queued', 'running'].includes(job.data?.state ?? '') }
}
