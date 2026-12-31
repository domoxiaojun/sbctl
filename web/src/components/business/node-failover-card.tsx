import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Alert, Button, Segmented, Switch } from 'antd'
import { api } from '@/api/client'
import { DataState } from '@/components/business/common'
import { SettingsHeader } from '@/components/business/settings-system'
import { IconPulse, IconRotate, IconSave } from '@/components/ui/icons'
import { formatTime, generateIdempotencyKey } from '@/lib/format'
import { useI18n } from '@/lib/i18n'
import { toast } from '@/lib/toast'

export function NodeFailoverCard() {
  const { m } = useI18n()
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['node-failover-policy'],
    queryFn: ({ signal }) => api.failoverPolicy(signal),
  })
  const [enabledDraft, setEnabledDraft] = useState<boolean | null>(null)
  const [probeDraft, setProbeDraft] = useState<number | null>(null)
  const [offlineDraft, setOfflineDraft] = useState<number | null>(null)

  const data = query.data
  const effectiveEnabled = enabledDraft ?? (data?.enabled ?? false)
  const effectiveProbe = probeDraft ?? (data?.probe_fail_threshold ?? 2)
  const effectiveOffline = offlineDraft ?? (data?.agent_offline_minutes ?? 10)
  const dirty = !!data && (
    effectiveEnabled !== data.enabled ||
    effectiveProbe !== data.probe_fail_threshold ||
    effectiveOffline !== data.agent_offline_minutes
  )

  const saveMutation = useMutation({
    mutationFn: () => api.saveFailoverPolicy({
      enabled: effectiveEnabled,
      probe_fail_threshold: effectiveProbe,
      agent_offline_minutes: effectiveOffline,
    }, generateIdempotencyKey()),
    onSuccess: async res => {
      toast.success('故障隔离策略已保存')
      setEnabledDraft(null)
      setProbeDraft(null)
      setOfflineDraft(null)
      client.setQueryData(['node-failover-policy'], res)
      await client.invalidateQueries({ queryKey: ['nodes'] })
    },
    onError: err => toast.error(err.message),
  })

  const clearMutation = useMutation({
    mutationFn: (nodeId: string) => api.clearNodeFailover(nodeId, generateIdempotencyKey()),
    onSuccess: async res => {
      toast.success(`已恢复节点订阅分发（影响 ${res.refreshed_users} 位用户）`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-failover-policy'] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
        client.invalidateQueries({ queryKey: ['node', res.node_id] }),
      ])
    },
    onError: err => toast.error(err.message),
  })

  if (!data) {
    return (
      <section className="panel mt-6" aria-label={m.settings.failoverTitle}>
        <SettingsHeader title={m.settings.failoverTitle} description={m.settings.failoverDesc} />
        <div className="p-6">
          <DataState loading={query.isPending} error={query.error} retry={() => { void query.refetch() }} />
        </div>
      </section>
    )
  }

  return (
    <section className="panel mt-6" aria-label={m.settings.failoverTitle}>
      <SettingsHeader
        title={m.settings.failoverTitle}
        description={m.settings.failoverDesc}
        action={
          <Button
            size="small"
            type="primary"
            icon={<IconSave size={13} />}
            loading={saveMutation.isPending}
            disabled={!dirty}
            onClick={() => saveMutation.mutate()}
          >
            {m.common.savePolicy}
          </Button>
        }
      />
      <div className="panel-section-bar text-xs">
        <div className="flex flex-wrap items-center gap-x-6 gap-y-2.5">
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <Switch size="small" checked={effectiveEnabled} onChange={setEnabledDraft} aria-label="启用故障节点自动隔离" />
            <span className="font-medium text-foreground">启用自动隔离</span>
          </label>
          <div className="inline-flex items-center gap-2">
            <span className="text-muted-foreground">连续探测失败</span>
            <Segmented
              size="small"
              value={effectiveProbe}
              onChange={v => setProbeDraft(Number(v))}
              options={[
                { label: '2 次', value: 2 },
                { label: '3 次', value: 3 },
                { label: '4 次', value: 4 },
                { label: '5 次', value: 5 },
              ]}
            />
          </div>
          <div className="inline-flex items-center gap-2">
            <span className="text-muted-foreground">Agent 离线超时</span>
            <Segmented
              size="small"
              value={effectiveOffline}
              onChange={v => setOfflineDraft(Number(v))}
              options={[
                { label: '关闭', value: 0 },
                { label: '5 分', value: 5 },
                { label: '10 分', value: 10 },
                { label: '30 分', value: 30 },
              ]}
            />
          </div>
        </div>
      </div>

      <div className="px-6 py-4 text-xs space-y-3">
        {data.isolated_nodes.length > 0 ? (
          <div className="space-y-2">
            <div className="flex items-center gap-2 font-medium text-warning">
              <IconPulse size={14} />
              <span>隔离中的节点（{data.isolated_nodes.length}）</span>
            </div>
            <ul className="divide-y rounded-lg border">
              {data.isolated_nodes.map(item => (
                <li key={item.node_id} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="status-dot" data-tone="warn" />
                      <Link to="/nodes/$nodeId" params={{ nodeId: item.node_id }} search={{}} className="font-medium text-foreground hover:text-primary hover:underline">
                        {item.node_name}
                      </Link>
                      <span className="text-warning">已隔离</span>
                      <span className="text-muted-foreground tabular-nums">{formatTime(item.isolated_at, true)}</span>
                    </div>
                    <p className="mt-0.5 text-muted-foreground">{item.reason}</p>
                  </div>
                  <Button
                    size="small"
                    icon={<IconRotate size={12} />}
                    loading={clearMutation.isPending && clearMutation.variables === item.node_id}
                    onClick={() => clearMutation.mutate(item.node_id)}
                  >
                    恢复分发
                  </Button>
                </li>
              ))}
            </ul>
          </div>
        ) : (
          <p className="flex items-center gap-2 text-muted-foreground">
            <span className="status-dot" data-tone="ok" />
            <span>当前无隔离节点，所有已启用节点均正常参与订阅分发。</span>
          </p>
        )}

        {saveMutation.error && <Alert type="error" showIcon title={saveMutation.error.message} />}
      </div>
    </section>
  )
}
