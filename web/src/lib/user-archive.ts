import type { User } from '@/api/types'

export function canArchive(user: User) {
  return user.status === 'disabled' && user.subscription_state === 'revoked'
}
