import type { components, operations } from './generated/schema'
export type Schema = components['schemas']
export type Node = Schema['Node']
export type User = Schema['User']
export type Operation = Schema['Operation']
export type Quality = Schema['Quality']
export type UserAttentionFilter = 'expiring_7d' | 'expired' | 'quota_warning' | 'quota_exceeded' | 'ip_exceeded' | 'unlimited' | 'limited'
export type UserSubStateFilter = 'published' | 'pending' | 'revoked' | 'revoke_pending'
export type Filters = NonNullable<operations['get__nodes']['parameters']['query']> & {
  archived?: 'false' | 'true' | 'all'
  group_id?: string
  subscription_state?: UserSubStateFilter
  attention?: UserAttentionFilter
  view?: 'summary'
}
