import type { Filters, Schema } from './types'
import type { TrafficFilters } from '@/shared/lib/traffic'

export class ApiError extends Error {
  constructor(public code: string, message: string, public status = 0) { super(message) }
}
let csrfToken = ''
let csrfOwner = ''
let sessionEpoch = 0
let etagEpoch = 0
let csrfRefreshPromise: Promise<Schema['Session']> | null = null
let lastExpiredAt = 0
let logoutInFlight = false
let sessionRefreshedListener: ((session: Schema['Session']) => void) | null = null

const MAX_ETAG_ENTRIES = 128
const etagCache = new Map<string, { etag: string; data: unknown }>()

export function clearEtagCache() {
  etagEpoch++
  etagCache.clear()
}

function supportsConditionalGet(path: string, method: string): boolean {
  if (method !== 'GET') return false
  if (path === '/session' || path.startsWith('/session?')) return false
  if (path.includes('/stream') || path.includes('/download') || path.includes('.csv')) return false
  return true
}

function readEtagCache(key: string): { etag: string; data: unknown } | undefined {
  const hit = etagCache.get(key)
  if (!hit) return undefined
  // Refresh LRU recency.
  etagCache.delete(key)
  etagCache.set(key, hit)
  return hit
}

function writeEtagCache(key: string, etag: string, data: unknown) {
  if (!etag) return
  etagCache.delete(key)
  etagCache.set(key, { etag, data })
  if (etagCache.size > MAX_ETAG_ENTRIES) {
    const oldest = etagCache.keys().next().value
    if (oldest !== undefined) etagCache.delete(oldest)
  }
}

export function setSessionRefreshedListener(fn: ((session: Schema['Session']) => void) | null) {
  sessionRefreshedListener = fn
}

function emitSessionExpired() {
  if (typeof window === 'undefined' || logoutInFlight) return
  const now = Date.now()
  if (now - lastExpiredAt < 50) return
  lastExpiredAt = now
  window.dispatchEvent(new Event('sbctl-session-expired'))
}

function requestTimeoutMs(path: string): number {
  if (
    path === '/system/backup' ||
    path === '/system/backup/verify' ||
    path === '/system/backup/remote/sync' ||
    path === '/system/backup/remote/pull' ||
    path === '/system/storage/retention' ||
    path === '/system/storage/compact' ||
    path === '/traffic/history/purge' ||
    path === '/settings/ip-geo/update' ||
    path === '/routing/sync' ||
    path === '/system/upgrade' ||
    path === '/node-jobs' ||
    path.endsWith('/tls-check') ||
    path.endsWith('/probe') ||
    path.endsWith('/ledger/replace')
  ) {
    return 180_000
  }
  return 25_000
}

function composeSignal(timeoutMs: number, external?: AbortSignal): { signal?: AbortSignal; isTimeout: () => boolean; cleanup: () => void } {
  let timedOut = false
  if (typeof AbortController === 'undefined') {
    return { signal: external, isTimeout: () => timedOut, cleanup: () => {} }
  }
  const controller = new AbortController()
  const timer = setTimeout(() => {
    timedOut = true
    controller.abort(new DOMException('Request timeout', 'TimeoutError'))
  }, timeoutMs)
  const onAbort = () => controller.abort(external?.reason)
  if (external) {
    if (external.aborted) controller.abort(external.reason)
    else external.addEventListener('abort', onAbort, { once: true })
  }
  return {
    signal: controller.signal,
    isTimeout: () => timedOut,
    cleanup: () => {
      clearTimeout(timer)
      external?.removeEventListener('abort', onAbort)
    },
  }
}

async function refreshSessionSingleFlight(signal?: AbortSignal): Promise<Schema['Session']> {
  // Decouple shared refresh from any individual caller's AbortSignal so one unmounting component
  // never aborts an in-flight CSRF refresh shared by sibling mutations.
  if (!csrfRefreshPromise) {
    csrfRefreshPromise = api.session().finally(() => {
      csrfRefreshPromise = null
    })
  }
  if (!signal) return csrfRefreshPromise
  if (signal.aborted) throw signal.reason ?? new DOMException('Aborted', 'AbortError')
  return new Promise<Schema['Session']>((resolve, reject) => {
    const onAbort = () => reject(signal.reason ?? new DOMException('Aborted', 'AbortError'))
    signal.addEventListener('abort', onAbort, { once: true })
    csrfRefreshPromise!.then(
      val => { signal.removeEventListener('abort', onAbort); resolve(val) },
      err => { signal.removeEventListener('abort', onAbort); reject(err) },
    )
  })
}

async function transport(request: Request): Promise<Response> {
  return fetch(request)
}

async function request<T>(path: string, method = 'GET', body?: unknown, key?: string, signal?: AbortSignal, retriedCsrf = false, expectedAdmin?: string): Promise<T> {
  // Never silently replay a mutation under a different administrator after another tab changes accounts.
  const ownerAtStart = expectedAdmin || (method !== 'GET' ? csrfOwner : '')
  if (expectedAdmin && expectedAdmin !== csrfOwner) {
    throw new ApiError('SESSION_CHANGED', '管理员账号已更换，请刷新页面后核对操作。', 409)
  }
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (method !== 'GET') headers['X-CSRF-Token'] = csrfToken
  if (key) headers['Idempotency-Key'] = key

  const cacheable = supportsConditionalGet(path, method)
  const cached = cacheable ? readEtagCache(path) : undefined
  if (cached) headers['If-None-Match'] = cached.etag

  const composed = composeSignal(requestTimeoutMs(path), signal)
  const sessionAtStart = csrfToken
  const reqSessionEpoch = sessionEpoch
  const reqEtagEpoch = etagEpoch
  let response: Response | undefined
  let result: { code?: string; message?: string }
  try {
    response = await transport(new Request(new URL(`/api/v1${path}`, location.origin), {
      method,
      headers,
      credentials: 'same-origin',
      cache: 'no-store',
      signal: composed.signal,
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    }))
    // fetch() resolves at the headers. Keep both cancellation and the deadline
    // active until the response body has actually been consumed.
    if (response.status === 204 && path === '/session' && method === 'DELETE') return undefined as T
    if (response.status === 304 && cached) {
      const nextEtag = response.headers.get('etag')
      if (nextEtag && reqEtagEpoch === etagEpoch) writeEtagCache(path, nextEtag, cached.data)
      return cached.data as T
    }
    if (!response.headers.get('content-type')?.includes('application/json')) {
      const statusHint = response.status ? ` (HTTP ${response.status})` : ''
      throw new ApiError('API_UNAVAILABLE', `管理 API 返回非 JSON 响应${statusHint}，请检查反代或服务状态。`, response.status)
    }
    result = await response.json()
    if (!result || typeof result !== 'object') {
      const statusHint = response.status ? ` (HTTP ${response.status})` : ''
      throw new ApiError('API_UNAVAILABLE', `管理 API 返回异常响应${statusHint}，请检查反代或服务状态。`, response.status)
    }
  } catch (error) {
    if (composed.isTimeout() || (error instanceof Error && error.name === 'TimeoutError')) {
      throw new ApiError('REQUEST_TIMEOUT', '请求超时，请检查主控负载或网络连接。', 0)
    }
    if (error instanceof ApiError || (error instanceof Error && error.name === 'AbortError')) throw error
    if (response) throw new ApiError('API_UNAVAILABLE', '管理 API 返回异常响应，请检查反代或服务状态。', response.status)
    throw new ApiError('API_UNAVAILABLE', '无法连接管理服务，请稍后重试。')
  } finally {
    composed.cleanup()
  }

  if (!response.ok) {
    // Logout is complete if this session has already expired. Let the normal
    // success handler discard cached data, drafts and in-flight query state.
    if (path === '/session' && method === 'DELETE' && response.status === 401 && result.code === 'UNAUTHENTICATED') {
      return undefined as T
    }
    const recheckingSession = path === '/session' && method === 'GET' && !!sessionAtStart
    if (response.status === 401 && reqSessionEpoch === sessionEpoch && sessionAtStart === csrfToken && (path !== '/session' || recheckingSession)
      && !['INVALID_PASSWORD', 'TOTP_REQUIRED', 'TOTP_INVALID'].includes(result.code ?? '')) {
      sessionEpoch++
      csrfOwner = ''
      csrfToken = ''
      clearEtagCache()
      emitSessionExpired()
    }
    if (response.status === 403 && result.code === 'CSRF_REJECTED' && !retriedCsrf && method !== 'GET'
      && !(path === '/session' && (method === 'POST' || method === 'DELETE'))) {
      try {
        await refreshSessionSingleFlight(signal)
      } catch (refreshError) {
        if (refreshError instanceof ApiError && refreshError.status === 401 && reqSessionEpoch === sessionEpoch && sessionAtStart === csrfToken) {
          sessionEpoch++
          csrfOwner = ''
          csrfToken = ''
          clearEtagCache()
          emitSessionExpired()
        }
        throw refreshError
      }
      if (ownerAtStart && csrfOwner && ownerAtStart !== csrfOwner) {
        throw new ApiError('SESSION_CHANGED', '管理员账号已更换，请刷新页面后重新确认操作。', 409)
      }
      return request<T>(path, method, body, key, signal, true, ownerAtStart || expectedAdmin)
    }
    throw new ApiError(result.code ?? 'REQUEST_FAILED', result.message ?? '请求失败，请重试。', response.status)
  }
  if (method !== 'GET') {
    clearEtagCache()
  } else if (cacheable && reqEtagEpoch === etagEpoch) {
    const etag = response.headers.get('etag')
    if (etag) writeEtagCache(path, etag, result)
  }
  return result as T
}

function query(filters: Filters | Record<string, string | number | boolean | undefined> = {}) {
  const params = new URLSearchParams()
  Object.entries(filters).forEach(([key, value]) => { if (value !== undefined && value !== '') params.set(key, String(value)) })
  return params.size ? `?${params}` : ''
}

export const api = {
  session: async (signal?: AbortSignal) => {
    const reqEpoch = sessionEpoch
    const session = await request<Schema['Session']>('/session', 'GET', undefined, undefined, signal)
    if (reqEpoch === sessionEpoch && !logoutInFlight) {
      if (csrfOwner && csrfOwner !== session.admin_id) clearEtagCache()
      csrfOwner = session.admin_id
      csrfToken = session.csrf_token
      sessionRefreshedListener?.(session)
    }
    return session
  },
  login: async (body: Schema['Login']) => {
    sessionEpoch++
    const loginEpoch = sessionEpoch
    logoutInFlight = false
    clearEtagCache()
    const session = await request<Schema['Session']>('/session', 'POST', body)
    if (loginEpoch === sessionEpoch) {
      csrfOwner = session.admin_id
      csrfToken = session.csrf_token
    }
    return session
  },
  logout: async () => {
    sessionEpoch++
    logoutInFlight = true
    clearEtagCache()
    let succeeded = false
    try {
      await request<void>('/session', 'DELETE')
      succeeded = true
      csrfOwner = ''
      csrfToken = ''
      clearEtagCache()
    } finally {
      if (succeeded) {
        setTimeout(() => { logoutInFlight = false }, 200)
      } else {
        logoutInFlight = false
      }
    }
  },
  sessionSecurity: (signal?: AbortSignal) => request<Schema['AdminSecurity']>('/session/security', 'GET', undefined, undefined, signal),
  updateSessionPolicy: (body: Schema['SessionPolicyInput'], key: string) => request<Schema['SessionPolicyResult']>('/session/policy', 'POST', body, key),
  changePassword: (body: Schema['ChangePasswordInput'], key: string) => request<Schema['ChangePasswordResult']>('/session/password', 'POST', body, key),
  revokeOtherSessions: (key: string) => request<Schema['RevokeOtherSessionsResult']>('/session/revoke-others', 'POST', undefined, key),
  setupTotp: (body: Schema['TOTPSetupInput'], key: string) => request<Schema['TOTPSetupResult']>('/session/totp/setup', 'POST', body, key),
  enableTotp: (body: Schema['TOTPEnableInput'], key: string) => request<Schema['TOTPEnableResult']>('/session/totp/enable', 'POST', body, key),
  disableTotp: (body: Schema['TOTPDisableInput'], key: string) => request<Schema['TOTPDisableResult']>('/session/totp/disable', 'POST', body, key),
  systemHealth: (signal?: AbortSignal) => request<Schema['SystemHealth']>('/system/health', 'GET', undefined, undefined, signal),
  systemReleases: (refresh = false, signal?: AbortSignal) => request<Schema['SystemReleaseStatus']>(`/system/releases${refresh ? '?refresh=1' : ''}`, 'GET', undefined, undefined, signal),
  updateUpgradePolicy: (body: Schema['UpgradePolicyInput'], key: string) => request<Schema['UpgradePolicy']>('/system/upgrade/policy', 'POST', body, key),
  triggerUpgrade: (body: Schema['TriggerUpgradeInput'], key: string) => request<Schema['TriggerUpgradeResult']>('/system/upgrade', 'POST', body, key),
  triggerBackup: (key: string, adminId: string) => request<Schema['SystemBackupResult']>('/system/backup', 'POST', undefined, key, undefined, false, adminId),
  updateBackupPolicy: (body: Schema['BackupPolicyInput'], key: string) => request<Schema['BackupPolicy']>('/system/backup/policy', 'POST', body, key),
  verifyBackup: (body: Schema['BackupVerifyInput'], key: string) => request<Schema['BackupVerifyResult']>('/system/backup/verify', 'POST', body, key),
  deleteBackup: (name: string) => request<Schema['DeleteBackupResult']>(`/system/backup/${encodeURIComponent(name)}`, 'DELETE'),
  remoteBackupSettings: (signal?: AbortSignal) => request<Schema['RemoteBackupSettings']>('/system/backup/remote', 'GET', undefined, undefined, signal),
  saveRemoteBackupSettings: (body: Schema['RemoteBackupSettingsInput'], key: string) => request<Schema['RemoteBackupSettings']>('/system/backup/remote', 'POST', body, key),
  syncRemoteBackup: (body: Schema['RemoteBackupSyncInput'], key: string) => request<Schema['RemoteBackupSyncResult']>('/system/backup/remote/sync', 'POST', body, key),
  remoteBackupSnapshots: (signal?: AbortSignal) => request<Schema['RemoteBackupSnapshotList']>('/system/backup/remote/snapshots', 'GET', undefined, undefined, signal),
  pullRemoteBackupSnapshot: (body: Schema['RemoteBackupPullInput'], key: string) => request<Schema['RemoteBackupPullResult']>('/system/backup/remote/pull', 'POST', body, key),
  failoverPolicy: (signal?: AbortSignal) => request<Schema['NodeFailoverPolicy']>('/settings/failover', 'GET', undefined, undefined, signal),
  saveFailoverPolicy: (body: Schema['NodeFailoverPolicyInput'], key: string) => request<Schema['NodeFailoverPolicy']>('/settings/failover', 'POST', body, key),
  clearNodeFailover: (nodeId: string, key: string) => request<Schema['ClearNodeFailoverResult']>(`/nodes/${encodeURIComponent(nodeId)}/failover/clear`, 'POST', {}, key),
  downloadBackup: async (name: string, signal?: AbortSignal) => {
    // Verify the session is still valid before triggering native streaming download,
    // avoiding buffering huge .tar.gz archives in browser JS memory or saving a 401 JSON body.
    const startEpoch = sessionEpoch
    const startToken = csrfToken
    try {
      await api.session(signal)
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        if (startEpoch === sessionEpoch && startToken === csrfToken) {
          sessionEpoch++
          csrfOwner = ''
          csrfToken = ''
          clearEtagCache()
          emitSessionExpired()
        }
        throw new ApiError('UNAUTHORIZED', '登录状态已失效，请重新登录后再下载备份。', 401)
      }
      throw err
    }
    const url = new URL(`/api/v1/system/backup/${encodeURIComponent(name)}/download`, location.origin).toString()
    const a = document.createElement('a')
    a.href = url
    a.download = `${name}.tar.gz`
    a.rel = 'noopener'
    document.body.appendChild(a)
    a.click()
    a.remove()
  },
  updateStorageRetention: (body: Schema['StorageRetentionInput'], key: string) => request<Schema['StorageMaintenanceResult']>('/system/storage/retention', 'POST', body, key),
  compactStorage: (key: string) => request<Schema['StorageMaintenanceResult']>('/system/storage/compact', 'POST', undefined, key),
  notificationSettings: (signal?: AbortSignal) => request<Schema['NotificationSettings']>('/settings/notifications', 'GET', undefined, undefined, signal),
  saveNotificationSettings: (body: Schema['NotificationSettingsInput'], key: string) => request<Schema['NotificationSettings']>('/settings/notifications', 'POST', body, key),
  testNotificationSettings: (key: string) => request<Schema['NotificationTestResult']>('/settings/notifications/test', 'POST', undefined, key),
  sendNotificationDigest: (key: string) => request<Schema['NotificationTestResult']>('/settings/notifications/digest', 'POST', {}, key),
  agentAccessSettings: (signal?: AbortSignal) => request<Schema['AgentAccessSettings']>('/settings/agent-access', 'GET', undefined, undefined, signal),
  saveAgentAccessSettings: (body: Schema['AgentAccessSettingsInput'], key: string) => request<Schema['AgentAccessSettings']>('/settings/agent-access', 'POST', body, key),
  clusterJoinSettings: (signal?: AbortSignal) => request<Schema['ClusterJoinSettings']>('/cluster/join-token', 'GET', undefined, undefined, signal),
  saveClusterJoinSettings: (body: Schema['ClusterJoinSettingsInput'], key: string) => request<Schema['ClusterJoinSettings']>('/cluster/join-token', 'POST', body, key),
  auditLog: (f: { q?: string; action?: string; actor?: string; page?: number; page_size?: number } = {}, signal?: AbortSignal) => request<Schema['AuditPage']>(`/audit${query(f)}`, 'GET', undefined, undefined, signal),
  userPlans: (signal?: AbortSignal) => request<Schema['UserPlan'][]>('/user-plans', 'GET', undefined, undefined, signal),
  saveUserPlan: (body: Schema['UserPlanInput'], key: string) => request<Schema['UserPlan']>('/user-plans', 'POST', body, key),
  deleteUserPlan: (id: string) => request<Schema['DeleteUserPlanResult']>(`/user-plans/${encodeURIComponent(id)}`, 'DELETE'),
  overview: (signal?: AbortSignal) => request<Schema['Overview']>('/overview', 'GET', undefined, undefined, signal),
  overviewCosts: (signal?: AbortSignal) => request<Schema['FleetCostSummary']>('/overview/costs', 'GET', undefined, undefined, signal),
  overviewDailyTraffic: (days = 7, signal?: AbortSignal) => request<Schema['OverviewDailyTraffic']>(`/overview/daily-traffic${query({ days })}`, 'GET', undefined, undefined, signal),
  nodes: (f?: Filters, signal?: AbortSignal) => request<Schema['NodePage']>(`/nodes${query(f)}`, 'GET', undefined, undefined, signal),
  node: (id: string, signal?: AbortSignal) => request<Schema['Node']>(`/nodes/${encodeURIComponent(id)}`, 'GET', undefined, undefined, signal),
  nodeOnboarding: (signal?: AbortSignal) => request<Schema['NodeOnboarding']>('/node-onboarding', 'GET', undefined, undefined, signal),
  autoDetectNodeRegions: (key: string) => request<Schema['AutoDetectRegionsResult']>('/nodes/auto-regions', 'POST', {}, key),
  enrollNode: (body: Schema['NodeEnrollInput'], key: string) => request<Schema['NodeEnrollResult']>('/nodes/enroll', 'POST', body, key),
  agentRegistration: (id: string, key: string) => request<Schema['AgentRegistration']>(`/nodes/${encodeURIComponent(id)}/agent-registration`, 'POST', undefined, key),
  nodeConfig: (id: string, signal?: AbortSignal) => request<Schema['NodeConfiguration']>(`/nodes/${encodeURIComponent(id)}/config`, 'GET', undefined, undefined, signal),
  submitNodeJob: (body: Schema['NodeJobInput'], key: string) => request<Schema['NodeJobAccepted']>('/node-jobs', 'POST', body, key),
  nodeJobs: (id: string, signal?: AbortSignal) => request<Schema['NodeJobs']>(`/nodes/${encodeURIComponent(id)}/jobs`, 'GET', undefined, undefined, signal),
  nodeJob: (id: string, signal?: AbortSignal) => request<Schema['NodeJob']>(`/node-jobs/${encodeURIComponent(id)}`, 'GET', undefined, undefined, signal),
  retryNodeJob: (id: string, key: string) => request<Schema['NodeJobAccepted']>(`/node-jobs/${encodeURIComponent(id)}/retry`, 'POST', undefined, key),
  updateNodeMetadata: (id: string, body: Schema['NodeMetadata'], key: string) => request<Schema['NodeSaved']>(`/nodes/${encodeURIComponent(id)}/metadata`, 'POST', body, key),
  disableNode: (id: string, body: Schema['NodeDisableInput'], key: string) => request<Schema['NodeLifecycleResult']>(`/nodes/${encodeURIComponent(id)}/disable`, 'POST', body, key),
  enableNode: (id: string, body: Schema['NodeEnableInput'], key: string) => request<Schema['NodeLifecycleResult']>(`/nodes/${encodeURIComponent(id)}/enable`, 'POST', body, key),
  deleteNode: (id: string, body: Schema['NodeDeleteInput'], key: string) => request<Schema['NodeDeleteResult']>(`/nodes/${encodeURIComponent(id)}/delete`, 'POST', body, key),
  reconcileNodeGrants: (id: string, body: Schema['NodeReconcileInput'], key: string) => request<Schema['GrantReconcileResult']>(`/nodes/${encodeURIComponent(id)}/reconcile`, 'POST', body, key),
  nodeBillingHistory: (id: string, cycles = 6, signal?: AbortSignal) => request<Schema['NodeBillingHistory']>(`/nodes/${encodeURIComponent(id)}/billing/history${query({ cycles })}`, 'GET', undefined, undefined, signal),
  nodeRoutes: (id: string, signal?: AbortSignal) => request<Schema['NodeRoutes']>(`/nodes/${encodeURIComponent(id)}/routes`, 'GET', undefined, undefined, signal),
  saveNodeRoutes: (id: string, body: Schema['SaveNodeRoutesInput'], key: string) => request<Schema['NodeRoutes']>(`/nodes/${encodeURIComponent(id)}/routes`, 'POST', body, key),
  nodeLedger: (id: string, signal?: AbortSignal) => request<Schema['NodeLedgerStatus']>(`/nodes/${encodeURIComponent(id)}/ledger`, 'GET', undefined, undefined, signal),
  replaceNodeLedger: (id: string, body: Schema['ReplaceNodeLedgerInput'], key: string) => request<Schema['ReplaceNodeLedgerResult']>(`/nodes/${encodeURIComponent(id)}/ledger/replace`, 'POST', body, key),
  checkNodeTls: (id: string, key: string) => request<Schema['NodeTLSCheck']>(`/nodes/${encodeURIComponent(id)}/tls-check`, 'POST', undefined, key),
  probeNodeEndpoints: (id: string, key: string) => request<Schema['NodeEndpointProbe']>(`/nodes/${encodeURIComponent(id)}/probe`, 'POST', undefined, key),
  nodeProbeHistory: (id: string, signal?: AbortSignal) => request<Schema['NodeProbeHistory']>(`/nodes/${encodeURIComponent(id)}/probe/history`, 'GET', undefined, undefined, signal),
  nodeConfigHistory: (id: string, signal?: AbortSignal) => request<Schema['NodeConfigHistory']>(`/nodes/${encodeURIComponent(id)}/config/history`, 'GET', undefined, undefined, signal),
  rollbackNodeConfigHistory: (id: string, historyId: number, body: Schema['ConfigHistoryRollbackInput'], key: string) => request<Schema['ConfigHistoryRollbackResult']>(`/nodes/${encodeURIComponent(id)}/config/history/${historyId}/rollback`, 'POST', body, key),
  simulateNodeRoute: (id: string, body: Schema['RouteSimulateInput']) => request<Schema['RouteSimulateResult']>(`/nodes/${encodeURIComponent(id)}/route/simulate`, 'POST', body),
  nodeLogs: (id: string, f: { limit?: number; level?: string; q?: string } = {}, signal?: AbortSignal) => request<Schema['NodeLogsResult']>(`/nodes/${encodeURIComponent(id)}/logs${query(f)}`, 'GET', undefined, undefined, signal),
  nodeHostMetrics: (id: string, refresh = false, signal?: AbortSignal) => request<Schema['NodeHostMetricsResult']>(`/nodes/${encodeURIComponent(id)}/metrics${refresh ? '?refresh=1' : ''}`, 'GET', undefined, undefined, signal),
  updateInboundUsers: (nodeId: string, inboundId: string, body: Schema['UpdateInboundUsersInput'], key: string) => request<Schema['UpdateInboundUsersResult']>(`/nodes/${encodeURIComponent(nodeId)}/inbounds/${encodeURIComponent(inboundId)}/users`, 'POST', body, key),
  users: (f?: Filters, signal?: AbortSignal) => request<Schema['UserPage']>(`/users${query(f)}`, 'GET', undefined, undefined, signal),
  user: (id: string, signal?: AbortSignal) => request<Schema['User']>(`/users/${encodeURIComponent(id)}`, 'GET', undefined, undefined, signal),
  editUser: (id: string, body: Schema['UserMetadata'], key: string) => request<Schema['UserMetadataSaveResult']>(`/users/${encodeURIComponent(id)}/metadata`, 'POST', body, key),
  batchEditUsers: (body: Schema['BatchUserMetadataInput'], key: string) => request<Schema['BatchUserMetadataResult']>('/users/batch-metadata', 'POST', body, key),
  batchUpdateGrants: (body: Schema['BatchUserGrantsInput'], key: string) => request<Schema['BatchUserGrantsResult']>('/users/batch-grants', 'POST', body, key),
  archiveUsers: (body: Schema['ArchiveUsers'], key: string) => request<Schema['ArchiveResult']>('/users/archive', 'POST', body, key),
  deleteUsers: (body: Schema['DeleteUsers'], key: string) => request<Schema['ArchiveResult']>('/users/delete', 'POST', body, key),
  resetSubscription: (id: string, body: Schema['ResetSubscription'], key: string) => request<Schema['SubscriptionResetResult']>(`/users/${encodeURIComponent(id)}/subscription-reset`, 'POST', body, key),
  resetUserQuota: (id: string, body: Schema['ResetUserQuota'], key: string) => request<Schema['QuotaResetResult']>(`/users/${encodeURIComponent(id)}/quota-reset`, 'POST', body, key),
  userAudit: (id: string, signal?: AbortSignal) => request<Schema['UserAudit']>(`/users/${encodeURIComponent(id)}/audit`, 'GET', undefined, undefined, signal),
  userSubscriptionAccess: (id: string, signal?: AbortSignal) => request<Schema['SubscriptionAccessReport']>(`/users/${encodeURIComponent(id)}/subscription-access`, 'GET', undefined, undefined, signal),
  groups: (signal?: AbortSignal) => request<Schema['Group'][]>('/groups', 'GET', undefined, undefined, signal),
  saveGroup: (body: Schema['SaveGroupInput'], key: string) => request<Schema['SaveGroupResult']>('/groups', 'POST', body, key),
  deleteGroup: (id: string) => request<Schema['DeleteGroupResult']>(`/groups/${encodeURIComponent(id)}`, 'DELETE'),
  traffic: (f: TrafficFilters = {}, signal?: AbortSignal) => request<Schema['TrafficReport']>(`/traffic${query(f)}`, 'GET', undefined, undefined, signal),
  trafficHistorySummary: (f: { node?: string; before?: string } = {}, signal?: AbortSignal) => request<Schema['TrafficHistorySummary']>(`/traffic/history/summary${query(f)}`, 'GET', undefined, undefined, signal),
  purgeTrafficHistory: (body: Schema['TrafficHistoryPurgeInput'], key: string) => request<Schema['TrafficHistoryPurgeResult']>('/traffic/history/purge', 'POST', body, key),
  trafficLive: (node?: string, signal?: AbortSignal, userId?: string) => request<Schema['LiveTraffic']>(`/traffic/live${query({ node, user_id: userId })}`, 'GET', undefined, undefined, signal),
  hostInterface: (node: string, iface?: string, signal?: AbortSignal) => request<Schema['HostInterfaceReport']>(`/traffic/interface${query({ node, interface: iface })}`, 'GET', undefined, undefined, signal),
  trafficMinutes: (f: { node?: string; minutes: number; to?: string }, signal?: AbortSignal) => request<Schema['LiveMinuteReport']>(`/traffic/live/minutes${query(f)}`, 'GET', undefined, undefined, signal),
  managedUserTraffic: (f: { node?: string; from?: string; to?: string; q?: string } = {}, signal?: AbortSignal) => request<Schema['ManagedUserTrafficReport']>(`/traffic/managed-users${query(f)}`, 'GET', undefined, undefined, signal),
  trafficConnections: (f: Record<string, string | number | boolean | undefined> = {}, signal?: AbortSignal) => request<Schema['TrafficConnectionReport']>(`/traffic/connections${query(f)}`, 'GET', undefined, undefined, signal),
  trafficConnectionsCsvUrl: (f: Record<string, string | number | undefined> = {}) => `/api/v1/traffic/connections/export.csv${query(f)}`,
  downloadTrafficConnectionsCsv: async (f: Record<string, string | number | undefined> = {}, signal?: AbortSignal): Promise<{ truncated: boolean; limit: number }> => {
    const composed = composeSignal(120_000, signal)
    const startEpoch = sessionEpoch
    const startToken = csrfToken
    try {
      const res = await transport(new Request(new URL(`/api/v1/traffic/connections/export.csv${query(f)}`, location.origin), {
        method: 'GET',
        credentials: 'same-origin',
        cache: 'no-store',
        signal: composed.signal,
      }))
      if (res.status === 401) {
        if (startEpoch === sessionEpoch && startToken === csrfToken) {
          sessionEpoch++
          csrfOwner = ''
          csrfToken = ''
          clearEtagCache()
          emitSessionExpired()
        }
        throw new ApiError('UNAUTHORIZED', '登录状态已失效，请重新登录后再导出明细。', 401)
      }
      if (!res.ok) {
        const data = await res.json().catch(() => ({})) as { code?: string; message?: string }
        throw new ApiError(data.code ?? 'EXPORT_FAILED', data.message ?? `导出连接明细失败 (HTTP ${res.status})`, res.status)
      }
      const truncated = res.headers.get('x-export-truncated') === 'true'
      const limit = Number(res.headers.get('x-export-limit')) || 10000
      const disposition = res.headers.get('content-disposition') || ''
      const match = /filename="([^"]+)"/.exec(disposition)
      const filename = match?.[1] || `sbctl-connections-${Date.now()}.csv`
      const blob = await res.blob()
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = filename
      document.body.appendChild(a)
      a.click()
      a.remove()
      setTimeout(() => URL.revokeObjectURL(url), 1000)
      return { truncated, limit }
    } catch (err) {
      if (composed.isTimeout()) {
        throw new ApiError('REQUEST_TIMEOUT', '导出连接明细超时，请缩小查询范围后重试。', 408)
      }
      throw err
    } finally {
      composed.cleanup()
    }
  },
  ipGeoSettings: (signal?: AbortSignal) => request<Schema['IPGeoSettingsStatus']>('/settings/ip-geo', 'GET', undefined, undefined, signal),
  saveIpGeoConfig: (body: Schema['IPGeoUpdaterConfigInput'], key: string) => request<Schema['IPGeoSettingsStatus']>('/settings/ip-geo/config', 'POST', body, key),
  updateIpGeoNow: (key: string) => request<Schema['IPGeoUpdateResponse']>('/settings/ip-geo/update', 'POST', undefined, key),
  reloadIpGeo: (key: string) => request<Schema['IPGeoSettingsStatus']>('/settings/ip-geo/reload', 'POST', undefined, key),
  lookupIpGeo: (ip: string, key: string) => request<Schema['IPGeoLookupResult']>('/settings/ip-geo/lookup', 'POST', { ip }, key),
  auditPolicy: (signal?: AbortSignal) => request<Schema['TrafficAuditPolicyView']>('/settings/audit-policy', 'GET', undefined, undefined, signal),
  saveAuditPolicy: (body: Schema['TrafficAuditPolicyInput'], key: string) => request<Schema['TrafficAuditPolicyView']>('/settings/audit-policy', 'POST', body, key),
  quickBlockTraffic: (body: Schema['TrafficQuickBlockInput'], key: string) => request<Schema['TrafficQuickBlockResponse']>('/traffic/connections/block', 'POST', body, key),
  ackTrafficConnectionGaps: (body: Schema['TrafficConnectionGapAckInput'], key: string) => request<Schema['TrafficConnectionGapAckResult']>('/traffic/connections/gaps/ack', 'POST', body, key),
  protocolKeygen: (body: Schema['ProtocolKeygenInput']) => request<Schema['ProtocolKeygenResult']>('/tools/protocol-keygen', 'POST', body),
  protocolTemplates: (signal?: AbortSignal) => request<Schema['ProtocolTemplateListResponse']>('/protocol-templates', 'GET', undefined, undefined, signal),
  saveProtocolTemplate: (body: Schema['SaveProtocolTemplateInput'], key: string) => request<Schema['ProtocolTemplateSaveResponse']>('/protocol-templates', 'POST', body, key),
  deleteProtocolTemplate: (id: string) => request<Schema['DeleteProtocolTemplateResponse']>(`/protocol-templates/${encodeURIComponent(id)}`, 'DELETE'),
  routingTemplates: (signal?: AbortSignal) => request<Schema['RoutingTemplatesOverview']>('/routing/templates', 'GET', undefined, undefined, signal),
  saveRoutingTemplate: (body: Schema['RoutingTemplate'], key: string) => request<Schema['RoutingTemplatesOverview']>('/routing/templates', 'POST', body, key),
  deleteRoutingTemplate: (id: string, key: string) => request<Schema['RoutingTemplatesOverview']>(`/routing/templates/${encodeURIComponent(id)}/delete`, 'POST', {}, key),
  routingTemplateHistory: (id: string, signal?: AbortSignal) => request<Schema['RoutingTemplateHistoryResult']>(`/routing/templates/${encodeURIComponent(id)}/history`, 'GET', undefined, undefined, signal),
  rollbackRoutingTemplate: (id: string, revisionId: string, key: string) => request<Schema['RoutingTemplatesOverview']>(`/routing/templates/${encodeURIComponent(id)}/rollback`, 'POST', { revision_id: revisionId }, key),
  updateNodeRoutingBinding: (nodeId: string, body: Schema['NodeRoutingBindingInput'], key: string) => request<Schema['RoutingTemplatesOverview']>(`/nodes/${encodeURIComponent(nodeId)}/routing-binding`, 'POST', body, key),
  previewRoutingSync: (body: Schema['RoutingSyncInput']) => request<Schema['RoutingSyncPreviewResult']>('/routing/preview', 'POST', body),
  syncRoutingTemplates: (body: Schema['RoutingSyncInput'], key: string) => request<Schema['RoutingTemplatesOverview']>('/routing/sync', 'POST', body, key),
  operations: (f?: Filters, signal?: AbortSignal) => request<Schema['OperationPage']>(`/operations${query(f)}`, 'GET', undefined, undefined, signal),
  operation: (id: string, signal?: AbortSignal) => request<Schema['Operation']>(`/operations/${encodeURIComponent(id)}`, 'GET', undefined, undefined, signal),
  retryOperation: (id: string, key: string) => request<Schema['OperationRetryResult']>(`/operations/${encodeURIComponent(id)}/retry`, 'POST', {}, key),
  createUser: (body: Schema['CreateUser'], key: string) => request<Schema['Accepted']>('/users', 'POST', body, key),
  batchCreateUsers: (body: Schema['BatchCreateUsersInput'], key: string) => request<Schema['BatchCreateUsersResult']>('/users/batch', 'POST', body, key),
  disableUser: (id: string, body: Schema['DisableUser'], key: string) => request<Schema['Accepted']>(`/users/${encodeURIComponent(id)}/disable`, 'POST', body, key),
  enableUser: (id: string, body: Schema['EnableUser'], key: string) => request<Schema['Accepted']>(`/users/${encodeURIComponent(id)}/enable`, 'POST', body, key),
  rotateCredentials: (id: string, body: Schema['RotateCredentials'], key: string) => request<Schema['Accepted']>(`/users/${encodeURIComponent(id)}/rotate-credentials`, 'POST', body, key),
  previewGrants: (id: string, body: Schema['GrantSelection']) => request<Schema['GrantPreview']>(`/users/${encodeURIComponent(id)}/grants/preview`, 'POST', body),
  updateGrants: (id: string, body: Schema['UpdateGrants'], key: string) => request<Schema['Accepted']>(`/users/${encodeURIComponent(id)}/grants`, 'POST', body, key),
  findRequest: (key: string) => request<Schema['Accepted']>(`/requests/${encodeURIComponent(key)}`),
  alerts: (f?: Filters, signal?: AbortSignal) => request<Schema['AlertPage']>(`/alerts${query(f)}`, 'GET', undefined, undefined, signal),
  acknowledge: (id: string, key: string) => request<Schema['Alert']>(`/alerts/${encodeURIComponent(id)}/ack`, 'POST', undefined, key),
  acknowledgeAlertsBatch: (body: Schema['AckAlertsBatchInput'], key: string) => request<Schema['AckAlertsBatchResult']>('/alerts/ack-batch', 'POST', body, key),
  subscription: (id: string, signal?: AbortSignal) => request<Schema['Subscription']>(`/users/${encodeURIComponent(id)}/subscription`, 'GET', undefined, undefined, signal),
  subscriptionPublications: (id: string, revision?: number, signal?: AbortSignal) => request<Schema['SubscriptionPublications']>(`/users/${encodeURIComponent(id)}/subscription/publications${query({ revision })}`, 'GET', undefined, undefined, signal),
  subscriptionLink: (id: string, key: string) => request<Schema['SubscriptionLink']>(`/users/${encodeURIComponent(id)}/subscription-link`, 'POST', undefined, key),
  previewSubscription: (id: string, body: Schema['SubscriptionPreviewInput'], key: string) => request<Schema['SubscriptionPreview']>(`/users/${encodeURIComponent(id)}/subscription-preview`, 'POST', body, key),
  userTraffic: (id: string, params: { granularity?: 'day' | 'hour'; days?: number; from?: string; to?: string; node?: string; nodes?: string; exclude_direct?: boolean }, signal?: AbortSignal) => {
    const qs = new URLSearchParams()
    if (params.granularity) qs.set('granularity', params.granularity)
    if (params.days) qs.set('days', String(params.days))
    if (params.from) qs.set('from', params.from)
    if (params.to) qs.set('to', params.to)
    if (params.nodes) qs.set('nodes', params.nodes)
    else if (params.node) qs.set('node', params.node)
    if (params.exclude_direct) qs.set('exclude_direct', 'true')
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return request<Schema['UserTrafficDetail']>(`/users/${encodeURIComponent(id)}/traffic${suffix}`, 'GET', undefined, undefined, signal)
  },
  userConnections: (
    id: string,
    params: {
      days?: number
      q?: string
      node?: string
      protocol?: string
      network?: string
      domain?: string
      source_ip?: string
      destination_ip?: string
      port?: string
      outbound?: string
      rule?: string
      blocked?: boolean
      exclude_direct?: boolean
      sort?: 'started_at' | 'bytes' | 'download' | 'upload'
      page?: number
      page_size?: number
    },
    signal?: AbortSignal,
  ) => {
    const qs = new URLSearchParams()
    if (params.days) qs.set('days', String(params.days))
    if (params.q) qs.set('q', params.q)
    if (params.node) qs.set('node', params.node)
    if (params.protocol) qs.set('protocol', params.protocol)
    if (params.network) qs.set('network', params.network)
    if (params.domain) qs.set('domain', params.domain)
    if (params.source_ip) qs.set('source_ip', params.source_ip)
    if (params.destination_ip) qs.set('destination_ip', params.destination_ip)
    if (params.port) qs.set('port', params.port)
    if (params.outbound) qs.set('outbound', params.outbound)
    if (params.rule) qs.set('rule', params.rule)
    if (params.blocked) qs.set('blocked', 'true')
    if (params.exclude_direct) qs.set('exclude_direct', 'true')
    if (params.sort) qs.set('sort', params.sort)
    if (params.page) qs.set('page', String(params.page))
    if (params.page_size) qs.set('page_size', String(params.page_size))
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return request<Schema['UserConnectionsAuditPage']>(`/users/${encodeURIComponent(id)}/connections${suffix}`, 'GET', undefined, undefined, signal)
  },
  userConnectionsExportUrl: (
    id: string,
    params: {
      days?: number
      q?: string
      node?: string
      protocol?: string
      network?: string
      domain?: string
      source_ip?: string
      destination_ip?: string
      port?: string
      outbound?: string
      rule?: string
      blocked?: boolean
      exclude_direct?: boolean
      sort?: string
    },
  ) => {
    const qs = new URLSearchParams()
    if (params.days) qs.set('days', String(params.days))
    if (params.q) qs.set('q', params.q)
    if (params.node) qs.set('node', params.node)
    if (params.protocol) qs.set('protocol', params.protocol)
    if (params.network) qs.set('network', params.network)
    if (params.domain) qs.set('domain', params.domain)
    if (params.source_ip) qs.set('source_ip', params.source_ip)
    if (params.destination_ip) qs.set('destination_ip', params.destination_ip)
    if (params.port) qs.set('port', params.port)
    if (params.outbound) qs.set('outbound', params.outbound)
    if (params.rule) qs.set('rule', params.rule)
    if (params.blocked) qs.set('blocked', 'true')
    if (params.exclude_direct) qs.set('exclude_direct', 'true')
    if (params.sort) qs.set('sort', params.sort)
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return `/api/v1/users/${encodeURIComponent(id)}/connections/export${suffix}`
  },
  externalOutbounds: (signal?: AbortSignal) =>
    request<Schema['ExternalOutboundListResponse']>('/external-outbounds', 'GET', undefined, undefined, signal),
  parseExternalOutbounds: (raw: string, signal?: AbortSignal) =>
    request<Schema['ExternalOutboundParseResponse']>('/external-outbounds/parse', 'POST', { raw }, undefined, signal),
  createExternalOutbounds: (input: Schema['ExternalOutboundCreateInput'], key: string) =>
    request<Schema['ExternalOutboundCreateResponse']>('/external-outbounds', 'POST', input, key),
  updateExternalOutbound: (id: string, input: Schema['ExternalOutboundUpdateInput'], key: string) =>
    request<Schema['ExternalOutboundItem']>(`/external-outbounds/${encodeURIComponent(id)}`, 'PATCH', input, key),
  deleteExternalOutbound: (id: string, key: string) =>
    request<Schema['ExternalOutboundDeleteResponse']>(`/external-outbounds/${encodeURIComponent(id)}`, 'DELETE', undefined, key),
  probeExternalOutbound: (id: string) =>
    request<Schema['ExternalOutboundItem']>(`/external-outbounds/${encodeURIComponent(id)}/probe`, 'POST'),
  probeAllExternalOutbounds: () =>
    request<Schema['ExternalOutboundListResponse']>('/external-outbounds/probe-all', 'POST'),
  pushExternalOutbound: (id: string, input: Schema['ExternalOutboundPushInput'], key: string) =>
    request<Schema['ExternalOutboundPushResponse']>(`/external-outbounds/${encodeURIComponent(id)}/push`, 'POST', input, key),
}
