import { useSyncExternalStore } from 'react'
import { api, ApiError } from '@/api/client'
import { generateIdempotencyKey } from '@/shared/lib/format'

// The controller remembers a POST by admin + key for seven days. Offer a
// shorter, explicit retry window. Never persist paths, receipts or credentials.
const storageKey = 'sbctl-pending-backup'
const changeEvent = 'sbctl-backup-request-changed'
type PendingBackup = { adminId: string; key: string; startedAt: number }

function snapshot() {
  try { return sessionStorage.getItem(storageKey) } catch { return null }
}
function subscribe(listener: () => void) {
  window.addEventListener(changeEvent, listener)
  return () => window.removeEventListener(changeEvent, listener)
}
function parse(raw: string | null, adminId: string): PendingBackup | null {
  if (!raw || !adminId) return null
  try {
    const value = JSON.parse(raw)
    return value?.adminId === adminId && typeof value.key === 'string' && /^[a-z0-9_-]{16,128}$/i.test(value.key)
      && Number.isSafeInteger(value.startedAt) && value.startedAt > 0 && Number.isFinite(new Date(value.startedAt).getTime()) ? value : null
  } catch { return null }
}
export function usePendingBackup(adminId: string) {
  return parse(useSyncExternalStore(subscribe, snapshot, () => null), adminId)
}

export function clearPendingBackup(request?: PendingBackup) {
  // A late response must not clear a newer request after re-login.
  if (request && parse(snapshot(), request.adminId)?.key !== request.key) return
  try { sessionStorage.removeItem(storageKey) } catch { /* Keep the original key if storage is unavailable. */ }
  window.dispatchEvent(new Event(changeEvent))
}

export function canRetryBackup(startedAt: number, now: number) {
  return now >= startedAt && now - startedAt < 24 * 3600_000
}

export async function submitBackup(adminId: string, retry: PendingBackup | null) {
  const previous = parse(snapshot(), adminId)
  if (!adminId || previous?.key !== retry?.key || (previous && !canRetryBackup(previous.startedAt, Date.now()))) {
    throw new Error('备份请求已变化或超过重试时限，请先核对最新记录。')
  }
  const request = previous ?? { adminId, key: generateIdempotencyKey(), startedAt: Date.now() }
  try {
    sessionStorage.setItem(storageKey, JSON.stringify(request))
  } catch {
    throw new Error('浏览器无法保存请求标识，未发送备份请求。请检查会话存储设置。')
  }
  window.dispatchEvent(new Event(changeEvent))
  try {
    const result = await api.triggerBackup(request.key, adminId)
    if (typeof result.directory !== 'string' || !result.directory.trim() || typeof result.created_at !== 'string'
      || !Number.isFinite(Date.parse(result.created_at)) || !Array.isArray(result.backups)) {
      throw new Error('备份回执不完整，请先核对最新记录。')
    }
    clearPendingBackup(request)
    return result
  } catch (error) {
    // A rejected retry says nothing about an earlier ambiguous result.
    if (!previous && error instanceof ApiError && error.status >= 400 && error.status < 500
      && error.status !== 408 && error.code !== 'API_UNAVAILABLE') clearPendingBackup(request)
    throw error
  }
}
