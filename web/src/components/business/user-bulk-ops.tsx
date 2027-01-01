import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { LoaderCircle, RotateCcw, ShieldCheck, ShieldOff } from 'lucide-react'
import { api } from '@/api/client'
import type { User } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { generateIdempotencyKey } from '@/lib/format'
import { toast } from '@/lib/toast'

async function runBounded<T>(
  items: T[],
  concurrency: number,
  label: (item: T) => string,
  fn: (item: T) => Promise<void>,
): Promise<{ ok: number; failed: string[] }> {
  let cursor = 0
  let ok = 0
  const failed: string[] = []
  const worker = async () => {
    while (cursor < items.length) {
      const item = items[cursor++]
      try {
        await fn(item)
        ok++
      } catch (err) {
        const msg = err instanceof Error ? err.message : '执行失败'
        failed.push(`${label(item)}（${msg}）`)
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(concurrency, items.length) }, () => worker()))
  return { ok, failed }
}

function summarizeFailures(failed: string[]): string {
  const preview = failed.slice(0, 4).join('；')
  return failed.length > 4 ? `${preview} 等共 ${failed.length} 位` : preview
}

export function BatchToggleUsersButton({
  users,
  mode,
  onDone,
}: {
  users: User[]
  mode: 'disable' | 'enable'
  onDone?: () => void
}) {
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')
  const client = useQueryClient()
  const eligible = users.filter(u => !u.archived && (mode === 'disable' ? u.status !== 'disabled' : u.status === 'disabled'))
  const isDisable = mode === 'disable'

  const mutation = useMutation({
    mutationFn: async () => {
      const text = reason.trim() || (isDisable ? '管理员批量停用' : '管理员批量重新启用')
      return runBounded(eligible, 4, u => u.display_name, async u => {
        if (isDisable) {
          await api.disableUser(u.id, { revision: u.revision, reason: text }, generateIdempotencyKey())
        } else {
          await api.enableUser(u.id, { revision: u.revision, reason: text }, generateIdempotencyKey())
        }
      })
    },
    onSuccess: async ({ ok, failed }) => {
      setOpen(false)
      if (ok > 0 && failed.length === 0) {
        toast.success(isDisable ? `已提交停用 ${ok} 位用户` : `已提交重新启用 ${ok} 位用户`)
      } else if (ok > 0) {
        toast.warning(`已处理 ${ok}/${eligible.length} 位，${failed.length} 位失败：${summarizeFailures(failed)}`)
      } else {
        toast.error(failed.length ? `批量操作失败：${summarizeFailures(failed)}` : '批量操作失败，请检查用户状态或配额/有效期')
      }
      if (ok > 0 && failed.length === 0) onDone?.()
      await Promise.all(['users', 'user', 'operations', 'overview', 'alerts'].map(k => client.invalidateQueries({ queryKey: [k] })))
    },
  })

  if (!eligible.length) return null

  return <>
    <Button
      size="sm"
      variant="outline"
      className={isDisable ? 'text-destructive' : undefined}
      onClick={() => { setReason(''); mutation.reset(); setOpen(true) }}
    >
      {isDisable ? <ShieldOff size={14} /> : <ShieldCheck size={14} />}
      {isDisable ? `批量禁用 (${eligible.length})` : `批量启用 (${eligible.length})`}
    </Button>
    <Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}>
      <DialogContent showCloseButton={!mutation.isPending}>
        <DialogHeader>
          <DialogTitle>{isDisable ? `批量禁用 ${eligible.length} 位用户？` : `批量重新启用 ${eligible.length} 位用户？`}</DialogTitle>
          <DialogDescription>
            {isDisable
              ? '将撤销所选活跃用户的全部节点访问密码并立即失效订阅。'
              : '将为所选已禁用用户签发新密码与新订阅链接（已到期或配额仍耗尽的账号将跳过并提示）。'}
          </DialogDescription>
        </DialogHeader>
        <ul className="max-h-44 overflow-auto text-sm space-y-1.5">
          {eligible.map(u => <li key={u.id} className="flex items-center justify-between gap-2">
            <span className="truncate font-medium">{u.display_name}</span>
            <code className="text-xs text-muted-foreground shrink-0">{u.id}</code>
          </li>)}
        </ul>
        <div className="field">
          <Label htmlFor={`bulk-${mode}-reason`}>操作原因 <span className="text-muted-foreground font-normal">可选</span></Label>
          <Input
            id={`bulk-${mode}-reason`}
            maxLength={160}
            placeholder={isDisable ? '默认：管理员批量停用' : '默认：管理员批量重新启用'}
            value={reason}
            onChange={e => setReason(e.target.value)}
          />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button>
          <Button
            type="button"
            variant={isDisable ? 'destructive' : 'default'}
            disabled={mutation.isPending}
            onClick={() => mutation.mutate()}
          >
            {mutation.isPending && <LoaderCircle size={14} className="animate-spin" />}
            {isDisable ? '确认批量禁用' : '确认批量启用'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </>
}

export function BatchResetUsersQuotaButton({ users, onDone }: { users: User[]; onDone?: () => void }) {
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')
  const [autoReenable, setAutoReenable] = useState(false)
  const client = useQueryClient()
  const eligible = users.filter(u => !u.archived && u.quota_state !== 'unknown')
  const disabledEligible = eligible.filter(u => u.status === 'disabled')
  const hasDisabled = disabledEligible.length > 0
  const allDisabledQuotaExceeded = hasDisabled && disabledEligible.every(u => u.quota_state === 'exceeded')

  const mutation = useMutation({
    mutationFn: async () => {
      const text = reason.trim() || '管理员批量重置已用流量'
      let reenabled = 0
      const res = await runBounded(eligible, 4, u => u.display_name, async u => {
        const out = await api.resetUserQuota(u.id, {
          version: u.metadata_version,
          reason: text,
          ...(hasDisabled && autoReenable ? { auto_reenable: true } : {}),
        }, generateIdempotencyKey())
        if (out.reenabled) reenabled++
      })
      return { ...res, reenabled }
    },
    onSuccess: async ({ ok, failed, reenabled }) => {
      setOpen(false)
      if (ok > 0 && failed.length === 0) {
        toast.success(`已重置 ${ok} 位用户已用流量${reenabled > 0 ? `，并自动恢复启用 ${reenabled} 位` : ''}`)
      } else if (ok > 0) {
        toast.warning(`已重置 ${ok}/${eligible.length} 位，${failed.length} 位失败：${summarizeFailures(failed)}`)
      } else {
        toast.error(failed.length ? `批量重置失败：${summarizeFailures(failed)}` : '批量重置失败，请稍后重试')
      }
      if (ok > 0 && failed.length === 0) onDone?.()
      await Promise.all(['users', 'user', 'operations', 'overview', 'alerts', 'subscription'].map(k => client.invalidateQueries({ queryKey: [k] })))
    },
  })

  if (!eligible.length) return null

  return <>
    <Button size="sm" variant="outline" onClick={() => { setReason(''); setAutoReenable(allDisabledQuotaExceeded); mutation.reset(); setOpen(true) }}>
      <RotateCcw size={14} />批量重置流量 ({eligible.length})
    </Button>
    <Dialog open={open} onOpenChange={v => { if (!mutation.isPending) setOpen(v) }}>
      <DialogContent showCloseButton={!mutation.isPending}>
        <DialogHeader>
          <DialogTitle>批量重置 {eligible.length} 位用户的已用流量？</DialogTitle>
          <DialogDescription>重置后所选用户的已用流量将从 0 重新计算，不影响历史流量报表。</DialogDescription>
        </DialogHeader>
        <div className="field">
          <Label htmlFor="bulk-reset-quota-reason">备注 <span className="text-muted-foreground font-normal">可选</span></Label>
          <Input
            id="bulk-reset-quota-reason"
            maxLength={160}
            placeholder="默认：管理员批量重置已用流量"
            value={reason}
            onChange={e => setReason(e.target.value)}
          />
        </div>
        {hasDisabled && (
          <label className="flex items-start gap-2.5 text-sm leading-6 cursor-pointer">
            <Checkbox checked={autoReenable} onCheckedChange={v => setAutoReenable(v === true)} className="mt-1" />
            <span>重置后自动重新启用所选已禁用用户（签发新密码与订阅链接）</span>
          </label>
        )}
        <DialogFooter>
          <Button type="button" variant="outline" disabled={mutation.isPending} onClick={() => setOpen(false)}>取消</Button>
          <Button type="button" disabled={mutation.isPending} onClick={() => mutation.mutate()}>
            {mutation.isPending && <LoaderCircle size={14} className="animate-spin" />}
            确认批量重置
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </>
}
