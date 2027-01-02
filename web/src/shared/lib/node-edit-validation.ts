import { gibToQuotaBytes, quotaBytesToGib } from '@/shared/lib/quota'
import type { Billing, Draft } from '@/shared/lib/node-draft'

const IDENTITY_RE = /^[a-z][a-z0-9_-]{2,79}$/
const HOST_RE = /^[a-zA-Z0-9.:-]{1,253}$/
const V4_HOST_RE = /^[a-zA-Z0-9.-]{1,253}$/
const DATE_ONLY_RE = /^\d{4}-\d{2}-\d{2}$/
const MAX_INT64 = 9223372036854775807n

export type NodeEditTab = 'basic' | 'network' | 'billing'

export interface BillingFormInputs {
  quotaEnabled: boolean
  quotaGib: string
  resetDay: string
  warnPercent: string
  drainEnabled: boolean
  autoDrainPercent: string
  monthlyCost: string
  renewAt: string
  renewRemindDays: string
}

export function billingToFormInputs(billing: Billing): BillingFormInputs {
  const quotaBytes = billing.quota_bytes || '0'
  let hasQuota: boolean
  try { hasQuota = BigInt(quotaBytes) > 0n } catch { hasQuota = false }
  const drain = billing.auto_drain_percent ?? 0
  return {
    quotaEnabled: hasQuota,
    quotaGib: hasQuota ? quotaBytesToGib(quotaBytes) : '0',
    resetDay: String(billing.reset_day || 1),
    warnPercent: String(billing.warn_percent || 80),
    drainEnabled: drain > 0,
    autoDrainPercent: drain > 0 ? String(drain) : '95',
    monthlyCost: String(billing.monthly_cost ?? 0),
    renewAt: billing.renew_at ?? '',
    renewRemindDays: String(billing.renew_remind_days ?? 7),
  }
}

export function stripIPv6Brackets(raw: string): string {
  const s = raw.trim()
  if (s.startsWith('[') && s.endsWith(']')) return s.slice(1, -1).trim()
  return s
}

function parseIPv4Octets(raw: string): number[] | null {
  const parts = raw.split('.')
  if (parts.length !== 4) return null
  const out: number[] = []
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part)) return null
    if (part.length > 1 && part.startsWith('0')) return null
    const n = Number(part)
    if (!Number.isInteger(n) || n < 0 || n > 255) return null
    out.push(n)
  }
  return out
}

export function isIPv4Literal(raw: string): boolean {
  return parseIPv4Octets(raw.trim()) !== null
}

function expandIPv6Groups(raw: string): number[] | null {
  const s = stripIPv6Brackets(raw).toLowerCase()
  if (!s || !s.includes(':')) return null
  if (s.includes('%')) return null
  const doubleColonParts = s.split('::')
  if (doubleColonParts.length > 2) return null

  const parseSegmentList = (seg: string): number[] | null => {
    if (!seg) return []
    const tokens = seg.split(':')
    const groups: number[] = []
    for (let i = 0; i < tokens.length; i++) {
      const tok = tokens[i]
      if (tok.includes('.')) {
        if (i !== tokens.length - 1) return null
        const octets = parseIPv4Octets(tok)
        if (!octets) return null
        groups.push((octets[0] << 8) | octets[1], (octets[2] << 8) | octets[3])
      } else {
        if (!/^[0-9a-f]{1,4}$/.test(tok)) return null
        groups.push(parseInt(tok, 16))
      }
    }
    return groups
  }

  const head = parseSegmentList(doubleColonParts[0])
  if (!head) return null
  if (doubleColonParts.length === 1) {
    return head.length === 8 ? head : null
  }
  const tail = parseSegmentList(doubleColonParts[1])
  if (!tail) return null
  const missing = 8 - head.length - tail.length
  if (missing < 1) return null
  return [...head, ...Array<number>(missing).fill(0), ...tail]
}

export function isIPv6Literal(raw: string): boolean {
  return expandIPv6Groups(raw) !== null
}

function isUnicastIPv4(octets: number[]): boolean {
  const [a, b] = octets
  if (a === 0 && octets[1] === 0 && octets[2] === 0 && octets[3] === 0) return false
  if (a === 127) return false
  if (a === 169 && b === 254) return false
  if (a >= 224 && a <= 239) return false
  return true
}

export function isValidUnicastIP(raw: string): boolean {
  const trimmed = stripIPv6Brackets(raw)
  if (!trimmed) return false
  const v4 = parseIPv4Octets(trimmed)
  if (v4) return isUnicastIPv4(v4)
  const v6 = expandIPv6Groups(trimmed)
  if (!v6) return false
  const isV4Mapped = v6[0] === 0 && v6[1] === 0 && v6[2] === 0 && v6[3] === 0 && v6[4] === 0 && v6[5] === 0xffff
  if (isV4Mapped) {
    const mapped = [(v6[6] >> 8) & 0xff, v6[6] & 0xff, (v6[7] >> 8) & 0xff, v6[7] & 0xff]
    return isUnicastIPv4(mapped)
  }
  const allZero = v6.every(g => g === 0)
  if (allZero) return false
  const isLoopback = v6.slice(0, 7).every(g => g === 0) && v6[7] === 1
  if (isLoopback) return false
  if ((v6[0] & 0xff00) === 0xff00) return false
  if ((v6[0] & 0xffc0) === 0xfe80) return false
  return true
}

function hasControlChars(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i)
    if (code < 32 || code === 127) return true
  }
  return false
}

function validateLabelText(value: string, label: string): string | null {
  const trimmed = value.trim()
  if (!trimmed) return `${label}不能为空`
  if ([...value].length > 80) return `${label}最多 80 个字符`
  if (hasControlChars(value)) return `${label}不能包含控制字符`
  return null
}

export function validateNodeDraft(
  draft: Draft,
  options: { checkGroupFields?: boolean } = {},
): Record<string, string> {
  const errors: Record<string, string> = {}

  const nameErr = validateLabelText(draft.name, '节点名称')
  if (nameErr) errors.name = nameErr
  const regionErr = validateLabelText(draft.region, '地区代码')
  if (regionErr) errors.region = regionErr
  const locErr = validateLabelText(draft.location, '位置描述')
  if (locErr) errors.location = locErr

  if (options.checkGroupFields !== false) {
    if (!IDENTITY_RE.test(draft.group_id.trim())) {
      errors.group_id = '节点组 ID 须为小写字母开头，3–80 位，仅限小写字母、数字、下划线和短横线'
    }
    const gnErr = validateLabelText(draft.group_name, '节点组名称')
    if (gnErr) errors.group_name = gnErr
  }

  const mgmt = draft.connection.address.trim()
  if (mgmt && !isValidUnicastIP(mgmt)) {
    errors.management_ip = '管理地址须为有效的单播 IPv4 或 IPv6 地址（不可填域名、回环或保留地址）'
  }

  const publicHost = stripIPv6Brackets(draft.public_host)
  if (publicHost && !isIPv4Literal(publicHost) && !isIPv6Literal(publicHost) && !HOST_RE.test(publicHost)) {
    errors.public_host = '公网主域名或地址格式无效（最多 253 字符）'
  }

  const ipv4 = (draft.public_ipv4 ?? '').trim()
  if (ipv4) {
    if (isIPv6Literal(ipv4)) {
      errors.public_ipv4 = '节点 IPv4 地址栏不能填写 IPv6 地址'
    } else if (!isIPv4Literal(ipv4) && (ipv4.includes(':') || !V4_HOST_RE.test(ipv4))) {
      errors.public_ipv4 = '节点 IPv4 地址或 v4 域名格式无效'
    }
  }

  const ipv6 = stripIPv6Brackets(draft.public_ipv6 ?? '')
  if (ipv6) {
    if (isIPv4Literal(ipv6)) {
      errors.public_ipv6 = '节点 IPv6 地址栏不能填写 IPv4 地址'
    } else if (!isIPv6Literal(ipv6) && (ipv6.includes(':') || !V4_HOST_RE.test(ipv6))) {
      errors.public_ipv6 = '节点 IPv6 地址或 v6 域名格式无效'
    }
  }

  const mode = draft.subscription_address_mode || 'dual_stack'
  if (mode === 'ipv4_only' && !ipv4 && !errors.public_ipv4) {
    errors.public_ipv4 = '仅 IPv4 订阅模式必须填写节点 IPv4 地址或 v4 域名'
  } else if (mode === 'ipv6_only' && !ipv6 && !errors.public_ipv6) {
    errors.public_ipv6 = '仅 IPv6 订阅模式必须填写节点 IPv6 地址或 v6 域名'
  } else if (mode === 'split_v4_v6' && !ipv4 && !ipv6) {
    if (!errors.public_ipv4) errors.public_ipv4 = '双栈拆分模式至少需要填写 IPv4 或 IPv6 地址之一'
    if (!errors.public_ipv6) errors.public_ipv6 = '双栈拆分模式至少需要填写 IPv4 或 IPv6 地址之一'
  }

  return errors
}

export function validateBillingInputs(inputs: BillingFormInputs): Record<string, string> {
  const errors: Record<string, string> = {}

  if (inputs.quotaEnabled) {
    const rawGib = inputs.quotaGib.trim()
    if (!rawGib) {
      errors.quota_gib = '开启月流量配额后请填写大于 0 的数值，或关闭上方开关'
    } else {
      try {
        const bytes = BigInt(gibToQuotaBytes(rawGib))
        if (bytes <= 0n) {
          errors.quota_gib = '月流量配额须大于 0 GiB（如需不限请关闭配额开关）'
        } else if (bytes > MAX_INT64) {
          errors.quota_gib = '月配额超出节点计数上限'
        }
      } catch (err) {
        errors.quota_gib = err instanceof Error ? err.message : '月配额格式无效'
      }
    }

    const resetNum = Number(inputs.resetDay.trim())
    if (!inputs.resetDay.trim() || !Number.isInteger(resetNum) || resetNum < 1 || resetNum > 31) {
      errors.reset_day = '账单重置日须为 1 到 31 之间的整数'
    }

    const warnNum = Number(inputs.warnPercent.trim())
    if (!inputs.warnPercent.trim() || !Number.isInteger(warnNum) || warnNum < 1 || warnNum > 100) {
      errors.warn_percent = '预警阈值须为 1 到 100 之间的整数'
    }

    if (inputs.drainEnabled) {
      const drainNum = Number(inputs.autoDrainPercent.trim())
      if (!inputs.autoDrainPercent.trim() || !Number.isInteger(drainNum) || drainNum < 50 || drainNum > 100) {
        errors.auto_drain_percent = '自动熔断阈值须为 50 到 100 之间的整数（或关闭熔断开关）'
      }
    }
  }

  const costRaw = inputs.monthlyCost.trim()
  if (costRaw !== '') {
    const costNum = Number(costRaw)
    if (!Number.isFinite(costNum) || costNum < 0 || costNum > 1000000) {
      errors.monthly_cost = '周期费用须在 0 到 1,000,000 之间'
    }
  }

  const renewAt = inputs.renewAt.trim()
  if (renewAt && !DATE_ONLY_RE.test(renewAt)) {
    errors.renew_at = '下次续费日期格式须为 YYYY-MM-DD'
  }

  const remindRaw = inputs.renewRemindDays.trim()
  if (remindRaw !== '') {
    const remindNum = Number(remindRaw)
    if (!Number.isInteger(remindNum) || remindNum < 0 || remindNum > 60) {
      errors.renew_remind_days = '提前提醒天数须为 0 到 60 之间的整数'
    }
  }

  return errors
}

export interface NodeEditImpact {
  isDirty: boolean
  basicChanged: boolean
  groupChanged: boolean
  mgmtIpChanged: boolean
  subscriptionChanged: boolean
  billingChanged: boolean
}

function norm(s: string | undefined | null): string {
  return (s ?? '').trim()
}

export function computeNodeEditImpact(
  initialDraft: Draft,
  currentDraft: Draft,
  initialBilling: Billing,
  currentBilling: Billing,
): NodeEditImpact {
  const basicChanged =
    norm(initialDraft.name) !== norm(currentDraft.name) ||
    norm(initialDraft.region) !== norm(currentDraft.region) ||
    norm(initialDraft.location) !== norm(currentDraft.location)

  const groupChanged =
    norm(initialDraft.group_id) !== norm(currentDraft.group_id) ||
    norm(initialDraft.group_name) !== norm(currentDraft.group_name)

  const mgmtIpChanged =
    stripIPv6Brackets(initialDraft.connection.address) !== stripIPv6Brackets(currentDraft.connection.address)

  const initMode = initialDraft.subscription_address_mode || 'dual_stack'
  const curMode = currentDraft.subscription_address_mode || 'dual_stack'
  const subscriptionChanged =
    stripIPv6Brackets(initialDraft.public_host) !== stripIPv6Brackets(currentDraft.public_host) ||
    norm(initialDraft.public_ipv4) !== norm(currentDraft.public_ipv4) ||
    stripIPv6Brackets(initialDraft.public_ipv6 ?? '') !== stripIPv6Brackets(currentDraft.public_ipv6 ?? '') ||
    initMode !== curMode

  const billingChanged =
    (initialBilling.quota_bytes || '0') !== (currentBilling.quota_bytes || '0') ||
    (initialBilling.reset_day || 1) !== (currentBilling.reset_day || 1) ||
    (initialBilling.accounting_mode || 'both') !== (currentBilling.accounting_mode || 'both') ||
    (initialBilling.warn_percent || 80) !== (currentBilling.warn_percent || 80) ||
    (initialBilling.source || 'inbounds') !== (currentBilling.source || 'inbounds') ||
    (initialBilling.cycle_timezone || 'Asia/Singapore') !== (currentBilling.cycle_timezone || 'Asia/Singapore') ||
    (initialBilling.auto_drain_percent ?? 0) !== (currentBilling.auto_drain_percent ?? 0) ||
    (initialBilling.monthly_cost ?? 0) !== (currentBilling.monthly_cost ?? 0) ||
    (initialBilling.currency ?? 'USD') !== (currentBilling.currency ?? 'USD') ||
    (initialBilling.billing_cycle ?? 'monthly') !== (currentBilling.billing_cycle ?? 'monthly') ||
    norm(initialBilling.renew_at) !== norm(currentBilling.renew_at) ||
    (initialBilling.auto_renew ?? false) !== (currentBilling.auto_renew ?? false) ||
    (initialBilling.renew_remind_days ?? 7) !== (currentBilling.renew_remind_days ?? 7)

  return {
    isDirty: basicChanged || groupChanged || mgmtIpChanged || subscriptionChanged || billingChanged,
    basicChanged,
    groupChanged,
    mgmtIpChanged,
    subscriptionChanged,
    billingChanged,
  }
}

const BASIC_ERROR_KEYS = new Set(['name', 'region', 'location', 'group_id', 'group_name', 'management_ip'])
const NETWORK_ERROR_KEYS = new Set(['public_host', 'public_ipv4', 'public_ipv6'])

export function tabErrorCounts(errors: Record<string, string>): Record<NodeEditTab, number> {
  const counts: Record<NodeEditTab, number> = { basic: 0, network: 0, billing: 0 }
  for (const key of Object.keys(errors)) {
    if (BASIC_ERROR_KEYS.has(key)) counts.basic += 1
    else if (NETWORK_ERROR_KEYS.has(key)) counts.network += 1
    else counts.billing += 1
  }
  return counts
}

export function firstErrorTab(errors: Record<string, string>): NodeEditTab | null {
  const counts = tabErrorCounts(errors)
  if (counts.basic > 0) return 'basic'
  if (counts.network > 0) return 'network'
  if (counts.billing > 0) return 'billing'
  return null
}
