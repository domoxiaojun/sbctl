import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Segmented } from 'antd'
import { RefreshCw } from 'lucide-react'
import { api, ApiError } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { NodeConfigDiff } from './node-config-diff'
import { NodeRoutingEditor } from './node-routing-editor'
import { formatTime, generateIdempotencyKey } from '@/lib/format'

type View = Schema['NodeConfigView']
type Section = Schema['ConfigChange']['section']
const sections: [Section, string][] = [
  ['route', '路由'],
  ['dns', 'DNS'],
  ['endpoints', '端点 (WARP/TS)'],
  ['certificate', '证书'],
  ['log', '日志'],
  ['ntp', 'NTP'],
]

const SECTION_SNIPPETS: Partial<Record<Section, { label: string; value: Record<string, unknown> | Record<string, unknown>[] }[]>> = {
  dns: [
    {
      label: '+ DoH 防泄漏 + IPv4 优先',
      value: {
        servers: [
          { tag: 'cf-doh', type: 'https', server: '1.1.1.1' },
          { tag: 'google-doh', type: 'https', server: '8.8.8.8' },
        ],
        strategy: 'prefer_ipv4',
      },
    },
  ],
  endpoints: [
    {
      label: '+ Cloudflare WARP (WireGuard 端点)',
      value: [
        {
          type: 'wireguard',
          tag: 'warp-ep',
          address: ['172.16.0.2/32', '2606:4700:110:8a36:df92:102a:9602:fa18/128'],
          private_key: '<WARP_PRIVATE_KEY>',
          peers: [
            {
              address: 'engage.cloudflareclient.com',
              port: 2408,
              public_key: 'bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=',
              allowed_ips: ['0.0.0.0/0', '::/0'],
            },
          ],
          mtu: 1280,
        },
      ],
    },
    {
      label: '+ Tailscale 原生端点',
      value: [
        {
          type: 'tailscale',
          tag: 'ts-ep',
          state_directory: '/var/lib/sing-box/tailscale',
          auth_key: '<TS_AUTH_KEY>',
          hostname: 'sbctl-node',
        },
      ],
    },
  ],
  ntp: [
    {
      label: '+ Cloudflare NTP 校时',
      value: {
        enabled: true,
        server: 'time.cloudflare.com',
        server_port: 123,
        interval: '30m',
      },
    },
  ],
  certificate: [
    {
      label: '+ 系统 + Mozilla 根证书',
      value: {
        store: 'mozilla',
      },
    },
  ],
}
const pretty = (value: unknown) => JSON.stringify(value, null, 2)

// 提交节点任务并等待结束。任务保存在服务端，页面关闭后仍可在“节点管理任务”中查看。
async function runNodeJob(input: Schema['NodeJobInput'], key: string, signal?: AbortSignal) {
  const { job_id } = await api.submitNodeJob(input, key)
  for (let i = 0; i < 310; i++) {
    if (signal?.aborted) throw new DOMException('Aborted', 'AbortError')
    const job = await api.nodeJob(job_id, signal)
    if (job.state === 'completed') return job
    if (job.state === 'failed') throw new ApiError(job.error_code ?? 'NODE_JOB_FAILED', job.message ?? '节点任务失败，请在「管理任务」中查看。')
    await new Promise<void>((resolve, reject) => {
      const t = setTimeout(() => { signal?.removeEventListener('abort', onAbort); resolve() }, 1000)
      function onAbort() { clearTimeout(t); reject(new DOMException('Aborted', 'AbortError')) }
      signal?.addEventListener('abort', onAbort, { once: true })
    })
  }
  throw new ApiError('TIMEOUT', '等待节点任务超时，请在「管理任务」中查看结果。')
}
function parseSection(text: string, section: Section): { value?: Record<string, unknown> | unknown[]; problem?: string } {
  try {
    const value: unknown = JSON.parse(text)
    if (section === 'endpoints') {
      return Array.isArray(value)
        ? { value: value as unknown[] }
        : { problem: 'endpoints 片段需要一个 JSON 数组，例如 [] 或 [{"type":"wireguard",...}]。' }
    }
    return value && typeof value === 'object' && !Array.isArray(value)
      ? { value: value as Record<string, unknown> }
      : { problem: '需要一个 JSON 对象，例如 {}。' }
  } catch (error) { return { problem: `JSON 格式无效：${error instanceof Error ? error.message : '无法解析'}` } }
}

export function NodeConfigSections({ nodeId }: { nodeId: string }) {
  const client = useQueryClient()
  const abortRef = useRef<AbortController | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    abortRef.current = controller
    return () => controller.abort()
  }, [nodeId])
  const config = useQuery({ queryKey: ['node-config', nodeId], queryFn: ({ signal }) => api.nodeConfig(nodeId, signal) })
  const [panelTab, setPanelTab] = useState<'edit' | 'visual' | 'history'>('edit')
  const [snapshot, setSnapshot] = useState<{ view: View; version: number } | null>(null)
  const [section, setSection] = useState<Section>('route'), [drafts, setDrafts] = useState<Partial<Record<Section, string>>>({})
  const [open, setOpen] = useState(false), [key, setKey] = useState(''), [saved, setSaved] = useState('')
  const view = snapshot?.view
  const stale = !!snapshot && (snapshot.version !== config.data?.version || !!config.error)
  const refresh = () => { for (const query of [['node-jobs', nodeId], ['node-config', nodeId], ['node-config-history', nodeId], ['node', nodeId]]) void client.invalidateQueries({ queryKey: query }) }
  const read = useMutation({
    gcTime: 0,
    mutationFn: async () => {
      const signal = abortRef.current?.signal
      const current = await config.refetch({ throwOnError: true })
      if (!current.data || signal?.aborted) throw new DOMException('Aborted', 'AbortError')
      const { draft, version } = current.data
      const job = await runNodeJob({ kind: 'config', draft, expected_version: version, inspection_id: '' }, generateIdempotencyKey(), signal)
      const next = job.result as View | null
      if (!next || next.node_id !== nodeId || !next.hash || !next.sections || !Array.isArray(next.inbound_tags) || !Array.isArray(next.outbounds)) {
        throw new Error('配置回执不完整或与当前节点不符，请重新读取。')
      }
      return { view: next, version }
    },
    onSuccess: next => { setSnapshot(next); setDrafts({}) },
    onSettled: refresh,
  })
  const save = useMutation({
    gcTime: 0,
    mutationFn: (change: Schema['ConfigChange']) => {
      if (!snapshot || !config.data || stale) throw new Error('节点配置已变化，请重新读取。')
      return runNodeJob({ kind: 'config_change', config_change: change, draft: config.data.draft, expected_version: snapshot.version, inspection_id: '' }, key, abortRef.current?.signal)
    },
    onSuccess: () => {
      // A completed write remains successful even if the independent read fails.
      // Discard the stale base before offering a read-only retry.
      setSnapshot(null)
      setDrafts({})
      setOpen(false)
      setSaved(label)
      if (!abortRef.current?.signal.aborted) read.mutate()
    },
    onError: refresh,
  })
  const outboundMutation = useMutation({
    gcTime: 0,
    mutationFn: (change: Schema['OutboundChange']) => {
      if (!snapshot || !config.data || stale) throw new Error('节点配置已变化，请重新读取。')
      return runNodeJob({ kind: 'outbound_change', outbound_change: change, draft: config.data.draft, expected_version: snapshot.version, inspection_id: '' }, generateIdempotencyKey(), abortRef.current?.signal)
    },
    onSuccess: (_job, change) => {
      setSnapshot(null)
      setDrafts({})
      setSaved(change.action === 'delete' ? `已删除出站 ${change.tag}，` : `出站 ${change.tag}`)
      if (!abortRef.current?.signal.aborted) read.mutate()
    },
    onError: refresh,
  })
  const label = sections.find(([id]) => id === section)![1], busy = read.isPending || save.isPending || outboundMutation.isPending
  const original = view ? pretty(view.sections[section] ?? (section === 'endpoints' ? [] : {})) : '', text = drafts[section] ?? original, parsed = parseSection(text, section)
  const changed = (id: Section) => { if (!view || drafts[id] === undefined) return false; const draft = parseSection(drafts[id], id); return !draft.value || JSON.stringify(draft.value) !== JSON.stringify(view.sections[id] ?? (id === 'endpoints' ? [] : {})) }
  const dirty = changed(section), error = config.error ?? read.error ?? (open ? null : save.error ?? outboundMutation.error)
  return <section className="panel p-5 sm:p-6 space-y-4" aria-labelledby="node-config-heading">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 id="node-config-heading">配置片段</h2>
        <p className="text-sm text-muted-foreground mt-1.5">在线编辑路由、DNS、日志与 NTP 配置，或按历史版本可视化对比配置差异。</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Segmented
          value={panelTab}
          onChange={v => {
            const next = v as 'edit' | 'visual' | 'history'
            setPanelTab(next)
            if (next === 'visual') setSection('route')
          }}
          options={[
            { label: '在线编辑', value: 'edit' },
            { label: '可视化分流', value: 'visual' },
            { label: '历史对比 (Diff)', value: 'history' },
          ]}
        />
        {panelTab !== 'history' && (
          <Button size="sm" variant="outline" disabled={!config.data || busy} onClick={() => { save.reset(); setSaved(''); read.mutate() }}><RefreshCw size={14} />{read.isPending ? '正在读取…' : view ? '重新读取' : '读取配置'}</Button>
        )}
      </div>
    </div>
    {panelTab === 'history' ? (
      <NodeConfigDiff nodeId={nodeId} />
    ) : panelTab === 'visual' ? (
      <>
        {error && <p role="alert" className="field-error">{saved && read.error && '更新后的配置回读失败，请重新读取，无需重复重启。'}{error.message}</p>}
        {stale && !open && !error && <p role="alert" className="field-error">节点配置已变化，请重新读取。</p>}
        {saved && <p role="status" className="text-sm text-muted-foreground">{saved}配置已保存，sing-box 已重启并通过检查。</p>}
        {!view ? (
          <p className="text-sm text-muted-foreground">点击右上角「读取配置」拉取节点当前出站与分流规则（只读操作，不会重启节点），即可可视化编排出站绑定与分流优先级。</p>
        ) : (
          <NodeRoutingEditor
            view={view}
            routeValue={(parseSection(drafts.route ?? pretty(view.sections.route), 'route').value as Record<string, unknown> | undefined) ?? view.sections.route}
            onChangeRoute={nextRoute => {
              setSaved('')
              setSection('route')
              setDrafts(old => ({ ...old, route: pretty(nextRoute) }))
            }}
            onSaveRequest={() => {
              setSection('route')
              save.reset()
              setKey(generateIdempotencyKey())
              setOpen(true)
            }}
            onPushOutbound={(tag, outbound) => {
              setSaved('')
              outboundMutation.reset()
              outboundMutation.mutate({ action: 'upsert', base_hash: view.hash, tag, outbound })
            }}
            onDeleteOutbound={tag => {
              setSaved('')
              outboundMutation.reset()
              outboundMutation.mutate({ action: 'delete', base_hash: view.hash, tag })
            }}
            outboundBusy={outboundMutation.isPending}
            dirty={changed('route')}
            busy={busy}
            stale={stale}
          />
        )}
      </>
    ) : (
      <>
        {error && <p role="alert" className="field-error">{saved && read.error && '更新后的配置回读失败，请重新读取，无需重复重启。'}{error.message}</p>}
        {stale && !open && !error && <p role="alert" className="field-error">节点配置已变化，请重新读取。</p>}
        {saved && <p role="status" className="text-sm text-muted-foreground">{saved}配置已保存，sing-box 已重启并通过检查。</p>}
        {!view ? <p className="text-sm text-muted-foreground">点击右上角「读取配置」拉取节点当前 JSON（只读操作，不会重启节点）。</p> : <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div role="group" aria-label="配置片段" className="flex flex-wrap gap-1">{sections.map(([id, name]) => <Button key={id} variant={section === id ? 'secondary' : 'ghost'} aria-pressed={section === id} onClick={() => setSection(id)}>{name}{changed(id) && <span aria-label="有未保存的修改"> •</span>}</Button>)}</div>
            {(SECTION_SNIPPETS[section]?.length ?? 0) > 0 && (
              <div className="flex flex-wrap items-center gap-1.5">
                {SECTION_SNIPPETS[section]!.map(tpl => (
                  <Button
                    key={tpl.label}
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => { setSaved(''); setDrafts(old => ({ ...old, [section]: pretty(tpl.value) })) }}
                  >
                    {tpl.label}
                  </Button>
                ))}
              </div>
            )}
          </div>
          <Textarea aria-label={`${label}配置 JSON`} aria-invalid={!!parsed.problem} className="font-mono text-xs min-h-72" spellCheck={false} value={text} onChange={e => { setSaved(''); setDrafts(old => ({ ...old, [section]: e.target.value })) }} />
          {parsed.problem && <p role="alert" className="field-error">{parsed.problem}</p>}
          <div className="flex flex-wrap gap-2"><Button disabled={stale || !dirty || !parsed.value || busy} onClick={() => { save.reset(); setKey(generateIdempotencyKey()); setOpen(true) }}>保存并重启</Button><Button variant="outline" disabled={!parsed.value} onClick={() => setDrafts(old => ({ ...old, [section]: pretty(parsed.value) }))}>格式化</Button><Button variant="ghost" disabled={drafts[section] === undefined} onClick={() => setDrafts(old => { const next = { ...old }; delete next[section]; return next })}>还原</Button></div>
          <p className="text-xs text-muted-foreground break-all">读取于 {formatTime(view.checked_at, true)} · 可引用入口：{view.inbound_tags.join('、') || '无'} · 出站：{view.outbounds.map(o => `${o.tag || '未命名'}（${o.type}）`).join('、') || '无'}。每次仅保存当前标签页。</p>
        </>}
      </>
    )}
    <Dialog open={open} onOpenChange={next => { if (!save.isPending) setOpen(next) }}><DialogContent><DialogHeader><DialogTitle>保存{label}配置并重启 sing-box？</DialogTitle><DialogDescription>将更新「{config.data?.draft.name}」的{label}配置并重启 sing-box，现有连接短暂中断；验证失败会自动回滚，用户和流量统计不受影响。</DialogDescription></DialogHeader>{stale ? <p role="alert" className="field-error">节点配置已变化或读取失败，请取消后重新读取。</p> : save.error && <p role="alert" className="field-error">{save.error.message}</p>}<DialogFooter><Button variant="outline" disabled={save.isPending} onClick={() => setOpen(false)}>取消</Button><Button disabled={stale || save.isPending || !view || !parsed.value} onClick={() => save.mutate({ base_hash: view!.hash, section, content: parsed.value! })}>{save.isPending ? '正在保存并验证…' : '确认保存并重启'}</Button></DialogFooter></DialogContent></Dialog>
  </section>
}
