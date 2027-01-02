import { useMemo, useSyncExternalStore } from 'react'
import { ApiError } from '@/api/client'
import { generateIdempotencyKey } from '@/shared/lib/format'

const storageKey = 'sbctl-pending-create'
const changeEvent = 'sbctl-pending-request-changed'
type PendingRequest = { key: string; kind: 'create_user' | 'batch_create_users' | 'disable_user' | 'enable_user' | 'update_grants' | 'rotate_credentials'; target_id?: string }

function snapshot() { try { return sessionStorage.getItem(storageKey) } catch { return null } }
function subscribe(onChange: () => void) {
  window.addEventListener(changeEvent, onChange)
  return () => window.removeEventListener(changeEvent, onChange)
}
export function usePendingRequest() {
  const raw = useSyncExternalStore(subscribe, snapshot, () => null)
  return useMemo(() => {
    try { return raw ? JSON.parse(raw) as PendingRequest : null } catch { return null }
  }, [raw])
}
export function clearPendingRequest() {
  try { sessionStorage.removeItem(storageKey) } catch { /* Best effort when storage is restricted */ }
  try {
    if (typeof window !== 'undefined') window.dispatchEvent(new Event(changeEvent))
  } catch { /* Best effort */ }
}
export async function submitUserRequest<T extends { operation_id: string }>(kind: PendingRequest['kind'], send: (key: string) => Promise<T>, targetId?: string): Promise<T> {
  if (snapshot()) throw new ApiError('PENDING_REQUEST', '请先找回上次提交的操作，再开始新的变更。')
  const pending: PendingRequest = { key: generateIdempotencyKey(), kind, ...(targetId ? { target_id: targetId } : {}) }
  // Persist before sending; storage failure must not send an untraceable request.
  try {
    sessionStorage.setItem(storageKey, JSON.stringify(pending))
  } catch {
    throw new ApiError('STORAGE_UNAVAILABLE', '当前浏览器会话存储不可用，无法安全追踪变更请求，请检查隐私设置。')
  }
  try {
    if (typeof window !== 'undefined') window.dispatchEvent(new Event(changeEvent))
  } catch { /* Best effort */ }
  try {
    const result = await send(pending.key)
    clearPendingRequest()
    return result
  } catch (error) {
    // Network/server failures may have committed. Keep the original key for lookup.
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) clearPendingRequest()
    throw error
  }
}
