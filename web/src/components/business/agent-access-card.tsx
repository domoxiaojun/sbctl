import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Input, Popconfirm, Switch, Tag } from 'antd'
import { Network, Save, ShieldCheck } from 'lucide-react'
import { api } from '@/api/client'
import { SettingsHeader } from '@/components/business/settings-system'
import { formatTime, generateIdempotencyKey } from '@/lib/format'
import { toast } from '@/lib/toast'

export function AgentAccessCard() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['agent-access-settings'],
    queryFn: ({ signal }) => api.agentAccessSettings(signal),
  })
  const [allowAnyDraft, setAllowAnyDraft] = useState<boolean | null>(null)
  const [autoDraft, setAutoDraft] = useState<boolean | null>(null)
  const [cidrsDraft, setCidrsDraft] = useState<string | null>(null)

  const data = query.data
  const effectiveAllowAny = allowAnyDraft ?? (data?.allow_any_ip ?? true)
  const effectiveAuto = autoDraft ?? (data?.auto_allow_registered_nodes ?? false)
  const effectiveCidrsText = cidrsDraft ?? (data?.extra_cidrs.join('\n') ?? '')
  const dirty = !!data && (
    effectiveAllowAny !== data.allow_any_ip ||
    effectiveAuto !== data.auto_allow_registered_nodes ||
    effectiveCidrsText.trim() !== data.extra_cidrs.join('\n').trim()
  )

  const saveMutation = useMutation({
    mutationFn: () => {
      const extra_cidrs = effectiveCidrsText
        .split(/[\n,]+/)
        .map(s => s.trim())
        .filter(Boolean)
      return api.saveAgentAccessSettings({
        allow_any_ip: effectiveAllowAny,
        auto_allow_registered_nodes: effectiveAuto,
        extra_cidrs,
      }, generateIdempotencyKey())
    },
    onSuccess: async res => {
      toast.success('Agent 访问控制已热更新生效，无需重启主控')
      setAllowAnyDraft(null)
      setAutoDraft(null)
      setCidrsDraft(null)
      client.setQueryData(['agent-access-settings'], res)
    },
    onError: err => toast.error(err.message),
  })

  const switchingToStrict = Boolean(data?.allow_any_ip && !effectiveAllowAny)

  return (
    <section className="panel mt-4" aria-label="Agent 访问控制">
      <SettingsHeader
        title="Agent 访问控制与来源白名单"
        description="默认凭节点通信 Token 直接接入，无需手动维护 IP 白名单；如需额外按来源 IP 限制可在此随时切换。"
        action={
          switchingToStrict ? (
            <Popconfirm
              title="确认切换为严格 IP 白名单模式？"
              description="未出现在下方白名单（或未勾选自动放行）的节点 Agent 将立即被主控拒绝连接并离线。请确认所有在线节点出口 IP 均已覆盖。"
              okText="确认切换并生效"
              okButtonProps={{ danger: true }}
              cancelText="取消"
              disabled={!dirty || saveMutation.isPending}
              onConfirm={() => saveMutation.mutate()}
            >
              <Button
                size="small"
                type="primary"
                danger
                icon={<Save size={13} />}
                loading={saveMutation.isPending}
                disabled={!dirty}
              >
                保存并生效
              </Button>
            </Popconfirm>
          ) : (
            <Button
              size="small"
              type="primary"
              icon={<Save size={13} />}
              loading={saveMutation.isPending}
              disabled={!dirty}
              onClick={() => saveMutation.mutate()}
            >
              保存并生效
            </Button>
          )
        }
      />
      <div className="divide-y divide-[var(--soft-border)] text-xs">
        {query.error && <div className="p-4 sm:px-6"><Alert type="error" showIcon title={query.error.message} /></div>}
        {data && (
          <>
            <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-4 sm:px-6">
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                  <ShieldCheck size={15} className="text-primary" />
                  <span>允许任意来源 IP 凭 Token 接入（推荐）</span>
                </div>
                <p className="text-xs text-muted-foreground">
                  开启后，节点凭通信 Token 或集群接入码即可直接连接，更换 IP、切换双栈或新增节点都无需手动加白名单。
                </p>
              </div>
              <Switch checked={effectiveAllowAny} onChange={setAllowAnyDraft} aria-label="允许任意来源 IP 凭 Token 直连" />
            </div>

            {!effectiveAllowAny && (
              <div className="space-y-4 px-4 py-4 sm:px-6">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                      <Network size={14} className="text-primary" />
                      <span>自动放行已登记节点的管理 IP</span>
                    </div>
                    <p className="text-xs text-muted-foreground">
                      严格白名单模式下，开启后新增节点或修改管理 IP 时会自动放行该节点访问。
                    </p>
                  </div>
                  <Switch checked={effectiveAuto} onChange={setAutoDraft} aria-label="自动放行已登记节点管理 IP" />
                </div>

                {data.registered_node_ips.length > 0 && (
                  <div className="space-y-1.5">
                    <span className="text-muted-foreground">当前已登记节点管理 IP（{data.registered_node_ips.length}）：</span>
                    <div className="flex flex-wrap gap-1.5">
                      {data.registered_node_ips.map(ip => (
                        <Tag key={ip} color={effectiveAuto ? 'success' : 'default'} className="!m-0 font-mono">{ip}</Tag>
                      ))}
                    </div>
                  </div>
                )}

                <div className="space-y-1.5">
                  <label className="font-medium text-foreground block" htmlFor="agent-extra-cidrs">
                    附加允许的 IP / CIDR（每行或逗号分隔一条，禁止 0.0.0.0/0 或 ::/0）
                  </label>
                  <Input.TextArea
                    id="agent-extra-cidrs"
                    rows={4}
                    placeholder={'例如：\n100.64.0.0/10\n203.0.113.10/32'}
                    value={effectiveCidrsText}
                    onChange={e => setCidrsDraft(e.target.value)}
                    className="font-mono text-xs"
                  />
                </div>
              </div>
            )}

            <div className="flex flex-wrap items-center justify-between gap-2 bg-[var(--surface-well)] px-4 py-3 text-muted-foreground sm:px-6">
              <div className="flex flex-wrap items-center gap-1.5">
                <span>配置文件默认白名单 (server.toml)：</span>
                {data.static_cidrs.length > 0
                  ? data.static_cidrs.map(c => <code key={c} className="rounded border bg-card px-1.5 py-0.5">{c}</code>)
                  : <span>无</span>}
              </div>
              {data.updated_at && <span>最近更新：{formatTime(data.updated_at, true)}</span>}
            </div>

            {saveMutation.error && <div className="p-4 sm:px-6"><Alert type="error" showIcon title={saveMutation.error.message} /></div>}
          </>
        )}
      </div>
    </section>
  )
}
