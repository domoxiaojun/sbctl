import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Collapse, Input, Popconfirm, Select, Switch } from 'antd'
import { Check, Copy, RefreshCw, Save, Zap } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from '@/shared/ui/common'
import { copyText, formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

const regionOptions = [
  { value: 'zz', label: '自动识别（按 IP / 主机名，未知归 ZZ）' },
  { value: 'hk', label: '中国香港 (HK)' },
  { value: 'jp', label: '日本 (JP)' },
  { value: 'sg', label: '新加坡 (SG)' },
  { value: 'us', label: '美国 (US)' },
  { value: 'tw', label: '中国台湾 (TW)' },
  { value: 'kr', label: '韩国 (KR)' },
  { value: 'uk', label: '英国 (UK)' },
  { value: 'de', label: '德国 (DE)' },
  { value: 'nl', label: '荷兰 (NL)' },
]

export function ClusterJoinPanel() {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['cluster-join-settings'],
    queryFn: ({ signal }) => api.clusterJoinSettings(signal),
  })
  const groups = useQuery({
    queryKey: ['groups'],
    queryFn: ({ signal }) => api.groups(signal),
  })

  const [enabledDraft, setEnabledDraft] = useState<boolean | null>(null)
  const [groupDraft, setGroupDraft] = useState<string | null>(null)
  const [regionDraft, setRegionDraft] = useState<string | null>(null)
  const [controlUrlDraft, setControlUrlDraft] = useState<string | null>(null)
  const [copiedKey, setCopiedKey] = useState('')

  const data = query.data
  const availableGroups = groups.data ?? []
  const effectiveEnabled = enabledDraft ?? (data?.enabled ?? false)
  const effectiveGroupId = groupDraft ?? (data?.default_group_id ?? 'grp_default')
  const effectiveRegion = regionDraft ?? (data?.default_region ?? 'zz')
  const effectiveControlUrl = controlUrlDraft ?? (data?.control_url ?? location.origin)

  const dirty = !!data && (
    effectiveEnabled !== data.enabled ||
    effectiveGroupId !== data.default_group_id ||
    effectiveRegion !== data.default_region ||
    effectiveControlUrl.trim() !== data.control_url.trim()
  )

  const buildPayload = (overrides?: Partial<Schema['ClusterJoinSettingsInput']>): Schema['ClusterJoinSettingsInput'] => {
    const pickedGroup = availableGroups.find(g => g.id === effectiveGroupId)
    return {
      enabled: effectiveEnabled,
      default_group_id: effectiveGroupId,
      default_group_name: pickedGroup?.name ?? (effectiveGroupId === data?.default_group_id ? data.default_group_name : '默认分组'),
      default_region: effectiveRegion,
      control_url: effectiveControlUrl.trim(),
      ...overrides,
    }
  }

  const saveMutation = useMutation({
    mutationFn: (overrides?: Partial<Schema['ClusterJoinSettingsInput']>) =>
      api.saveClusterJoinSettings(buildPayload(overrides), generateIdempotencyKey()),
    onSuccess: (res, overrides) => {
      setEnabledDraft(null)
      setGroupDraft(null)
      setRegionDraft(null)
      setControlUrlDraft(null)
      client.setQueryData(['cluster-join-settings'], res)
      if (overrides?.rotate) toast.success('集群通用接入码已重置，旧码立即失效（已接入节点不受影响）')
      else if (res.enabled) toast.success('集群快速接入已保存并开启')
      else toast.success('已暂停集群快速接入')
    },
    onError: err => toast.error(err.message),
  })

  const copy = (key: string, text: string, label: string) => {
    void copyText(text).then(ok => {
      if (ok) {
        setCopiedKey(key)
        toast.success(`已复制${label}`)
        window.setTimeout(() => setCopiedKey(cur => (cur === key ? '' : cur)), 1800)
      } else {
        toast.warning('复制失败，请手动选中复制')
      }
    })
  }

  if (!data) {
    return <section className="panel p-6"><DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /></section>
  }

  return (
    <section className="panel p-6 space-y-5" aria-label="集群快速接入">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <h2 className="flex items-center gap-2 text-base font-semibold">
            <Zap size={16} className="text-primary" />
            <span>集群快速接入（免逐台预建与绑定）</span>
          </h2>
          <p className="text-xs text-muted-foreground">
            开启后获得一把可复用的集群通用接入码。任意装有定制 <code>sing-box</code> 镜像的 VPS 只需填入主控地址与接入码并重启容器，3 秒内自动注册、发现已有协议并在线纳管。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Switch
            checked={effectiveEnabled}
            disabled={saveMutation.isPending}
            loading={saveMutation.isPending}
            onChange={checked => {
              if (saveMutation.isPending) return
              setEnabledDraft(checked)
              saveMutation.mutate({ enabled: checked })
            }}
            aria-label="启用集群通用接入码"
          />
          {data.enabled && (
            <Popconfirm
              title="确认重置集群通用接入码？"
              description="旧接入码将立即失效，但已注册接入的节点不受影响。"
              okText="立即重置"
              cancelText="取消"
              onConfirm={() => saveMutation.mutate({ enabled: true, rotate: true })}
            >
              <Button size="small" icon={<RefreshCw size={13} />} loading={saveMutation.isPending}>
                重置接入码
              </Button>
            </Popconfirm>
          )}
          <Button
            size="small"
            type="primary"
            icon={<Save size={13} />}
            loading={saveMutation.isPending}
            disabled={!dirty}
            onClick={() => saveMutation.mutate(undefined)}
          >
            保存配置
          </Button>
        </div>
      </div>

      <div className="grid gap-4 sm:grid-cols-3">
        <div className="field">
          <label htmlFor="join-control-url" className="text-xs font-medium text-foreground">主控 HTTPS 访问地址</label>
          <Input
            id="join-control-url"
            value={effectiveControlUrl}
            onChange={e => setControlUrlDraft(e.target.value)}
            placeholder="https://panel.example.com"
          />
        </div>
        <div className="field">
          <label htmlFor="join-default-group" className="text-xs font-medium text-foreground">自动接入默认节点组</label>
          <Select
            id="join-default-group"
            className="w-full"
            value={effectiveGroupId}
            onChange={v => setGroupDraft(v)}
            options={[
              ...(!availableGroups.some(g => g.id === effectiveGroupId) ? [{ value: effectiveGroupId, label: data.default_group_name || '默认分组' }] : []),
              ...availableGroups.map(g => ({ value: g.id, label: g.name })),
            ]}
          />
        </div>
        <div className="field">
          <label htmlFor="join-default-region" className="text-xs font-medium text-foreground">默认地区（节点未指定时使用）</label>
          <Select
            id="join-default-region"
            className="w-full"
            value={effectiveRegion}
            onChange={v => setRegionDraft(v)}
            options={regionOptions}
          />
        </div>
      </div>

      {!data.enabled ? (
        <Alert
          type="info"
          showIcon
          title="集群快速接入当前未开启"
          description="打开右上角开关即可生成通用接入码；全部机器接入完毕后，你也可以随时关闭或重置接入码。"
        />
      ) : (
        <div className="space-y-4">
          <div className="rounded-xl border border-primary/25 bg-primary/5 p-4 space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-semibold text-foreground">集群通用接入码（SBCTL_JOIN_TOKEN）</span>
              <Button
                size="small"
                type="primary"
                icon={copiedKey === 'token' ? <Check size={13} /> : <Copy size={13} />}
                onClick={() => copy('token', data.join_token, '集群接入码')}
              >
                {copiedKey === 'token' ? '已复制' : '复制接入码'}
              </Button>
            </div>
            <code className="block break-all rounded-lg border bg-card/85 px-3 py-2 font-mono text-xs text-foreground">
              {data.join_token}
            </code>
          </div>

          <div className="rounded-xl border bg-muted/20 p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <div className="text-sm font-semibold text-foreground">方式 A：已有定制 sing-box 容器快速接入（最常用）</div>
                <p className="text-xs text-muted-foreground">
                  把下面 3 行加到现有机器的 <code>docker-compose.yml</code> 中，执行 <code>docker compose up -d</code> 即可自动上线并识别已有协议（无需填写 <code>SBCTL_NODE_ID</code>）。
                </p>
              </div>
              <Button
                size="small"
                icon={copiedKey === 'env' ? <Check size={13} /> : <Copy size={13} />}
                onClick={() => copy('env', data.compose_env_snippet, '环境变量片段')}
              >
                {copiedKey === 'env' ? '已复制' : '复制片段'}
              </Button>
            </div>
            <pre className="overflow-x-auto rounded-lg border bg-card/90 p-3 font-mono text-xs leading-relaxed text-foreground">
              {data.compose_env_snippet}
            </pre>
          </div>

          <Collapse
            size="small"
            items={[{
              key: 'full-compose',
              label: '方式 B：全新机器完整 docker-compose.yml 模板（含最新定制镜像）',
              extra: (
                <Button
                  size="small"
                  type="text"
                  icon={copiedKey === 'compose' ? <Check size={13} /> : <Copy size={13} />}
                  onClick={e => {
                    e.stopPropagation()
                    copy('compose', data.compose_yaml, '完整 compose.yaml')
                  }}
                >
                  {copiedKey === 'compose' ? '已复制' : '复制'}
                </Button>
              ),
              children: (
                <pre className="overflow-x-auto rounded-lg border bg-card/90 p-3 font-mono text-xs leading-relaxed text-foreground">
                  {data.compose_yaml}
                </pre>
              ),
            }]}
          />

          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
            <span>配套定制镜像：<code className="break-all">{data.agent_image}</code></span>
            {data.updated_at && <span>最近更新：{formatTime(data.updated_at, true)}</span>}
          </div>
        </div>
      )}
    </section>
  )
}
