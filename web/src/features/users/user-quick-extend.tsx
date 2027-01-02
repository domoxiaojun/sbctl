import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Checkbox as AntCheckbox, Popconfirm } from 'antd'
import { CalendarPlus, DatabaseZap } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { User } from '@/api/types'
import { formatBytes, formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

const GIB = 1024n * 1024n * 1024n

function computeExtendedExpiry(currentExpiresAt: string | null | undefined, days: number, nowMs: number): string {
  const parsed = currentExpiresAt ? Date.parse(currentExpiresAt) : NaN
  const baseMs = Number.isFinite(parsed) && parsed > nowMs ? parsed : nowMs
  return new Date(baseMs + days * 24 * 3600 * 1000).toISOString()
}

function computeAddedQuotaBytes(currentLimit: string, addGib: number): string {
  let cur: bigint
  try {
    cur = BigInt(currentLimit || '0')
  } catch {
    cur = 0n
  }
  const add = BigInt(addGib) * GIB
  return (cur + add).toString()
}

function defaultQuickReenable(user: User): boolean {
  if (user.status !== 'disabled' || user.archived) return false
  if (user.quota_state === 'exceeded') return true
  if (user.expires_at) {
    const ms = Date.parse(user.expires_at)
    if (Number.isFinite(ms) && ms <= Date.now()) return true
  }
  return false
}

export function UserQuickExtendBar({ user, compact = false }: { user: User; compact?: boolean }) {
  const client = useQueryClient()
  const [anchorMs, setAnchorMs] = useState(() => Date.now())
  const [reenableState, setReenableState] = useState<{ userId: string; value: boolean }>(() => ({
    userId: user.id,
    value: defaultQuickReenable(user),
  }))
  const autoReenable = reenableState.userId === user.id ? reenableState.value : defaultQuickReenable(user)
  const canAutoReenable = user.status === 'disabled' && !user.archived

  const mutation = useMutation({
    mutationFn: async (opts: { expiresAt?: string; quotaLimitBytes?: string; label: string }) => {
      const nextExpires = opts.expiresAt !== undefined ? opts.expiresAt : (user.expires_at ?? '')
      const nextQuota = opts.quotaLimitBytes !== undefined ? opts.quotaLimitBytes : user.quota_limit_bytes
      const res = await api.editUser(user.id, {
        version: user.metadata_version,
        display_name: user.display_name,
        note: user.note,
        expires_at: nextExpires,
        quota_limit_bytes: nextQuota,
        quota_reset_day: user.quota_reset_day ?? 0,
        max_online_ips: user.max_online_ips ?? 0,
        ip_limit_action: user.ip_limit_action ?? 'alert',
        ...(canAutoReenable && autoReenable ? { auto_reenable: true } : {}),
      }, generateIdempotencyKey())
      return { res, label: opts.label }
    },
    onSuccess: async ({ res, label }) => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ['user', user.id] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
        client.invalidateQueries({ queryKey: ['overview'] }),
      ])
      toast.success(res.reenabled ? `${label}完成，并已自动恢复启用用户` : `${label}完成`)
    },
    onError: err => toast.error(err.message),
  })

  if (user.archived) return null

  const refreshAnchor = (open: boolean) => {
    if (open) setAnchorMs(Date.now())
  }

  const renewOptions = [
    { days: 30, label: '+30天' },
    { days: 90, label: '+90天' },
    { days: 365, label: '+1年' },
  ]
  const quotaOptions = [
    { gib: 50, label: '+50 GiB' },
    { gib: 100, label: '+100 GiB' },
  ]

  return (
    <div className={`flex flex-wrap items-center gap-1.5 ${compact ? '' : 'border-t pt-3 mt-3'}`} aria-label="快捷续期与流量加包">
      <span className="inline-flex items-center gap-1 text-xs text-muted-foreground mr-0.5">
        <CalendarPlus size={13} />续期
      </span>
      {renewOptions.map(opt => {
        const nextIso = computeExtendedExpiry(user.expires_at, opt.days, anchorMs)
        return (
          <Popconfirm
            key={opt.days}
            title={`确认给「${user.display_name}」续期 ${opt.label}？`}
            description={`新到期时间：${formatTime(nextIso, true)}${canAutoReenable ? (autoReenable ? '（满足条件将自动恢复启用）' : '（保持禁用状态，如需启用请勾选自动恢复）') : ''}`}
            okText="确认续期"
            cancelText="取消"
            onOpenChange={refreshAnchor}
            onConfirm={() => mutation.mutate({ expiresAt: nextIso, label: `续期 ${opt.label}` })}
          >
            <AntButton size="small" loading={mutation.isPending}>{opt.label}</AntButton>
          </Popconfirm>
        )
      })}
      <span className="inline-flex items-center gap-1 text-xs text-muted-foreground ml-1 mr-0.5">
        <DatabaseZap size={13} />增加配额
      </span>
      {quotaOptions.map(opt => {
        const nextBytes = computeAddedQuotaBytes(user.quota_limit_bytes, opt.gib)
        const isUnlimited = user.quota_limit_bytes === '0'
        return (
          <Popconfirm
            key={opt.gib}
            title={`确认给「${user.display_name}」增加 ${opt.label} 配额？`}
            description={isUnlimited
              ? `当前为不限流量，将改为有限配额 ${formatBytes(nextBytes)}。`
              : `新配额上限：${formatBytes(nextBytes)}${canAutoReenable ? (autoReenable ? '（满足条件将自动恢复启用）' : '（保持禁用状态，如需启用请勾选自动恢复）') : ''}`}
            okText="确认增加"
            cancelText="取消"
            onConfirm={() => mutation.mutate({ quotaLimitBytes: nextBytes, label: `增额 ${opt.label}` })}
          >
            <AntButton size="small" loading={mutation.isPending}>{opt.label}</AntButton>
          </Popconfirm>
        )
      })}
      {canAutoReenable && (
        <AntCheckbox
          className="!ml-1 text-xs"
          checked={autoReenable}
          disabled={mutation.isPending}
          onChange={e => setReenableState({ userId: user.id, value: e.target.checked })}
        >
          <span className="text-xs text-muted-foreground">续期/加包后自动恢复启用</span>
        </AntCheckbox>
      )}
    </div>
  )
}
