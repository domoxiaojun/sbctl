import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Input, Switch, Tag } from 'antd'
import { Network, Save } from 'lucide-react'
import { api } from '@/api/client'
import { SettingsHeader } from '@/components/business/settings-system'
import { formatTime } from '@/lib/format'
import { toast } from '@/lib/toast'

export function AgentAccessCard() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['agent-access-settings'],
    queryFn: ({ signal }) => api.agentAccessSettings(signal),
  })
  const [autoDraft, setAutoDraft] = useState<boolean | null>(null)
  const [cidrsDraft, setCidrsDraft] = useState<string | null>(null)

  const data = query.data
  const effectiveAuto = autoDraft ?? (data?.auto_allow_registered_nodes ?? false)
  const effectiveCidrsText = cidrsDraft ?? (data?.extra_cidrs.join('\n') ?? '')
  const dirty = !!data && (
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
        auto_allow_registered_nodes: effectiveAuto,
        extra_cidrs,
      }, crypto.randomUUID())
    },
    onSuccess: async res => {
      toast.success('Agent 来源白名单已热更新生效，无需重启主控')
      setAutoDraft(null)
      setCidrsDraft(null)
      client.setQueryData(['agent-access-settings'], res)
    },
    onError: err => toast.error(err.message),
  })

  return (
    <section className="panel mt-4" aria-label="Agent 来源白名单">
      <SettingsHeader
        title="Agent 来源动态白名单"
        description="在线维护允许接入主控控制通道的节点 IP / 网段，热更新立即生效，告别 SSH 修改 server.toml。"
        action={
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
        }
      />
      <div className="space-y-4 p-4 sm:p-5 text-xs">
        {query.error && <Alert type="error" showIcon title={query.error.message} />}
        {data && (
          <>
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/15 px-3.5 py-3">
              <div className="space-y-1">
                <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                  <Network size={14} className="text-primary" />
                  <span>自动放行所有已登记启用节点的管理 IP</span>
                </div>
                <p className="text-xs text-muted-foreground">
                  开启后，通过控制台「接入新节点」或修改节点管理 IP 时会自动放行该节点访问 Agent API，无需重复手动加白。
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
                动态附加白名单 IP / CIDR（每行或逗号分隔一条，禁止 0.0.0.0/0 或 ::/0）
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

            <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground">
              <div className="flex flex-wrap items-center gap-1.5">
                <span>静态配置基线 (server.toml)：</span>
                {data.static_cidrs.map(c => <code key={c} className="rounded border bg-muted/40 px-1.5 py-0.5">{c}</code>)}
              </div>
              {data.updated_at && <span>最近更新：{formatTime(data.updated_at, true)}</span>}
            </div>

            {saveMutation.error && <Alert type="error" showIcon title={saveMutation.error.message} />}
          </>
        )}
      </div>
    </section>
  )
}
