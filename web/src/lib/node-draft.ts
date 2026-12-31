import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'

export type Draft = Schema['NodeDraft']
export type Billing = Schema['NodeBilling']
export type Job = Schema['NodeJob']
export type RecordValue = Record<string, unknown>

export const asRecord = (v: unknown): RecordValue => v && typeof v === 'object' ? v as RecordValue : {}
export const text = (v: unknown) => typeof v === 'string' || typeof v === 'number' ? String(v) : ''

export const emptyDraft = (): Draft => ({
  id: '',
  name: '',
  region: 'unassigned',
  location: '待设置',
  group_id: 'grp_unassigned',
  group_name: '待分配',
  connection: { address: '', version: '1.14.4-sbctl.13' },
  container: '',
  config_dir: '/etc/sing-box',
  public_host: '',
  public_ipv4: '',
  public_ipv6: '',
  subscription_address_mode: 'dual_stack',
  server_name: '',
})

export const subscriptionAddressModeOptions = [
  { value: 'dual_stack', label: '双栈主域名（默认，单条节点）' },
  { value: 'split_v4_v6', label: 'IPv4 / IPv6 拆条（复用凭据）' },
  { value: 'ipv4_only', label: '仅 IPv4 接入' },
  { value: 'ipv6_only', label: '仅 IPv6 接入' },
] as const

export const defaultBilling = (): Billing => ({
  quota_bytes: '0',
  reset_day: 1,
  accounting_mode: 'both',
  warn_percent: 80,
  source: 'inbounds',
  cycle_timezone: 'Asia/Singapore',
  auto_drain_percent: 0,
})

export function suggestedID(address: string) {
  return address.trim() ? 'node_' + address.trim().toLowerCase().replace(/[^a-z0-9]/g, '_') : ''
}

export function useNodeJob(id: string) {
  return useQuery({
    queryKey: ['node-job', id],
    queryFn: ({ signal }) => api.nodeJob(id, signal),
    enabled: !!id,
    refetchInterval: query => ['queued', 'running'].includes(query.state.data?.state ?? '') ? 1000 : false,
  })
}
