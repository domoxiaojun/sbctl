import { useMutation } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { api } from '@/api/client'
import { Button } from '@/shared/ui/button'
import { clearPendingRequest, usePendingRequest } from '@/shared/lib/pending-request'

export function PendingRequestNotice() {
  const pending = usePendingRequest()
  const navigate = useNavigate()
  const lookup = useMutation({ mutationFn: () => api.findRequest(pending!.key), onSuccess: result => { clearPendingRequest(); void navigate({ to: '/operations/$operationId', params: { operationId: result.operation_id } }) } })
  if (!pending) return null
  return <div className="notice notice-warning mb-5"><div><strong>上次提交的结果尚未确认</strong><p>{lookup.error?.message ?? '先找回原操作，避免重复提交变更。'}</p></div><div className="flex flex-wrap gap-2"><Button variant="outline" disabled={lookup.isPending} onClick={() => lookup.mutate()}>找回操作</Button><Button type="button" variant="ghost" disabled={lookup.isPending} onClick={() => { lookup.reset(); clearPendingRequest() }}>放弃并重置</Button></div></div>
}
