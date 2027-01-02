import { useId, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button, Modal } from 'antd'
import { ApiError, api } from '@/api/client'
import type { User } from '@/api/types'
import { generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'
import { KeyRound } from '@/shared/ui/icons'
import { Input } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'

export function ResetSubscriptionButton({ user, onResetStart }: { user: User; onResetStart?: () => void }) {
  const [open, setOpen] = useState(false)
  const [key, setKey] = useState('')
  const [reason, setReason] = useState('')
  const client = useQueryClient()
  const id = useId()
  const refresh = () =>
    Promise.all([
      client.invalidateQueries({ queryKey: ['users'] }),
      client.invalidateQueries({ queryKey: ['user', user.id] }),
      client.invalidateQueries({ queryKey: ['user-audit', user.id] }),
      client.invalidateQueries({ queryKey: ['subscription', user.id] }),
      client.invalidateQueries({ queryKey: ['subscription-publications', user.id] }),
      client.invalidateQueries({ queryKey: ['subscription-access', user.id] }),
      client.invalidateQueries({ queryKey: ['overview'] }),
    ])

  const mutation = useMutation({
    mutationFn: () =>
      api.resetSubscription(
        user.id,
        { revision: user.revision, generation: user.subscription_generation, reason: reason.trim() || '管理员重置订阅链接' },
        key,
      ),
    onMutate: onResetStart,
    onSuccess: async () => {
      toast.success('已重置订阅链接，旧链接已失效')
      await refresh()
      setOpen(false)
    },
    onError: err => {
      if (err instanceof ApiError && (err.status === 409 || err.code === 'STALE_REVISION' || err.code === 'CONFLICT')) {
        void refresh()
      }
    },
  })

  return (
    <>
      <Button
        disabled={user.status !== 'active' || user.subscription_state !== 'published'}
        onClick={() => {
          setReason('')
          setKey(generateIdempotencyKey())
          mutation.reset()
          setOpen(true)
        }}
      >
        <KeyRound size={14} />重置订阅链接
      </Button>
      <Modal
        open={open}
        onCancel={() => {
          if (!mutation.isPending) setOpen(false)
        }}
        footer={null}
        centered
        destroyOnHidden
        width={440}
        closable={{ 'aria-label': '关闭' }}
      >
        <div className="console-modal-body">
          <div className="console-modal-header">
            <h2 className="console-modal-title">重置订阅链接？</h2>
            <p className="console-modal-desc">
              旧链接立即失效，生成新链接后需重新发给用户。代理凭据和已有连接不变，不会重启节点。
            </p>
          </div>
          <div className="field">
            <Label htmlFor={id}>
              备注 <span className="font-normal text-muted-foreground">可选</span>
            </Label>
            <Input
              id={id}
              placeholder="默认：管理员重置订阅链接"
              value={reason}
              maxLength={160}
              onChange={e => {
                setReason(e.target.value)
                setKey(generateIdempotencyKey())
              }}
            />
          </div>
          {mutation.error && (
            <p role="alert" className="field-error">
              {mutation.error.message}
            </p>
          )}
          <div className="console-modal-footer">
            <Button disabled={mutation.isPending} onClick={() => setOpen(false)}>
              取消
            </Button>
            <Button type="primary" disabled={mutation.isPending} onClick={() => mutation.mutate()}>
              确认重置
            </Button>
          </div>
        </div>
      </Modal>
    </>
  )
}
