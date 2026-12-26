import { useEffect, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams, useSearch } from '@tanstack/react-router'
import { Collapse } from 'antd'
import { ArrowLeft, Check, ChevronRight, LoaderCircle, RefreshCw, Search, Server, Sparkles } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { Checkbox } from '@/components/ui/checkbox'
import { DataState, FilterSelect, KeyValue, PageHeader } from './common'
import { formatTime } from '@/lib/format'
import { nodeListSearch } from '@/lib/node-view'
import {
  BillingEditor,
  Field,
  InstallCommand,
  JobState,
  OnboardingHelp,
} from './node-billing-editor'
import {
  asRecord,
  defaultBilling,
  emptyDraft,
  subscriptionAddressModeOptions,
  suggestedID,
  text,
  useNodeJob,
  type Billing,
  type Draft,
} from '@/lib/node-draft'

type BootstrapTLS = NonNullable<Schema['NodeEnrollInput']['anytls']>
type BootstrapPreset = Schema['BootstrapInboundPreset']
type PresetKey = BootstrapPreset['protocol']

function EnrollmentProgress({ enrolled, onAdopt }: { enrolled: Schema['NodeEnrollResult']; onAdopt: (id: string) => void }) {
  const search = useSearch({ strict: false })
  const id = enrolled.node_id
  const node = useQuery({ queryKey: ['node', id], queryFn: ({ signal }) => api.node(id, signal), refetchInterval: 4000 })
  const config = useQuery({ queryKey: ['node-config', id], queryFn: ({ signal }) => api.nodeConfig(id, signal), refetchInterval: q => text(asRecord(q.state.data?.binding).bootstrap_inspection_id) ? false : 4000 })
  const inspectionID = text(asRecord(config.data?.binding).bootstrap_inspection_id)
  const inspection = useNodeJob(inspectionID)
  const agent = node.data?.agent_state
  const inspectReady = inspection.data?.state === 'completed'
  return <section className="panel p-6 space-y-4" aria-label="单容器部署进度"><h2>部署节点 {id}</h2>
    <p className="text-sm text-muted-foreground">在已安装 Docker Compose 的目标 VPS 上，用 root 终端粘贴一次。注册码有效期至 {formatTime(enrolled.expires_at, true)}。</p>
    {enrolled.install_command && <InstallCommand command={enrolled.install_command} />}
    <Collapse
      size="small"
      items={[{
        key: 'compose-yaml',
        label: '查看 compose.yaml',
        children: <Textarea aria-label="compose.yaml" readOnly value={enrolled.compose_yaml} rows={10} className="font-mono text-xs" />,
      }]}
    />
    {node.error || config.error || inspection.error ? <p role="alert" className="field-error">{(node.error ?? config.error ?? inspection.error)?.message}</p> : <dl>
      <KeyValue label="Agent 注册">{!node.data ? '读取中' : agent === 'online' ? '已注册，在线' : agent === 'offline' ? '已注册，当前离线' : '等待容器首次注册'}</KeyValue>
      <KeyValue label="首次检查">{inspectReady ? '已收到检查回执' : inspection.data?.state === 'failed' ? inspection.data.message : inspectionID ? '检查已排队或正在执行' : '等待注册'}</KeyValue>
      <KeyValue label="累计采样">{node.data?.quality.sampled_at ? formatTime(node.data.quality.sampled_at, true) : '等待有效采样'}</KeyValue>
      <KeyValue label="业务入口">{node.data?.protocols.length ? '已登记协议入口，请在节点详情核对授权状态' : '尚未绑定用户入口'}</KeyValue>
    </dl>}
    <div className="flex flex-wrap gap-3"><Link to="/nodes/$nodeId" params={{ nodeId: id }} search={nodeListSearch(search)} className="entity-link">查看节点详情 <ChevronRight size={16} /></Link>{agent === 'online' && <Button type="button" variant="outline" onClick={() => onAdopt(inspectReady ? inspectionID : '')}>{inspectReady ? '查看检查结果并接管' : '检查与接管'}</Button>}</div>
  </section>
}

export function NodeSetupPage() {
  const { nodeId } = useParams({ strict: false }), edit = !!nodeId
  const saved = useQuery({ queryKey: ['node-config', nodeId], queryFn: ({ signal }) => api.nodeConfig(nodeId!, signal), enabled: edit })
  if (edit && (saved.isPending || saved.error)) return <DataState loading={saved.isPending} error={saved.error} retry={() => saved.refetch()} />
  return <NodeSetup key={`${nodeId ?? 'new'}-${saved.data?.version ?? 0}`} initial={saved.data} />
}

function NodeSetup({ initial }: { initial?: Schema['NodeConfiguration'] }) {
  const search = useSearch({ strict: false })
  const listSearch = nodeListSearch(search)
  const currentNodeSearch = { ...listSearch, node_view: search.node_view }
  const edit = !!initial
  const recoveryKey = `sbctl-node-management:${initial?.draft.id ?? 'new'}`
  const [rawRecovered] = useState(() => {
    try {
      const raw = sessionStorage.getItem(recoveryKey)
      return raw ? JSON.parse(raw) as { mode?: 'enroll' | 'adopt'; controlUrl?: string; firstTLS?: BootstrapTLS | null; presets?: BootstrapPreset[]; trafficInterface?: string; draft?: Draft; billing?: Billing; step?: number; jobId?: string; inspectionId?: string; submitKey?: string; version?: number } : null
    } catch {
      return null
    }
  })
  const recovered = edit && rawRecovered && rawRecovered.version !== initial?.version ? null : rawRecovered

  const [mode, setMode] = useState<'enroll' | 'adopt'>(edit ? 'adopt' : (recovered?.mode ?? 'enroll'))
  const [draft, setDraft] = useState<Draft>(() => {
    const saved = recovered?.draft ?? initial?.draft ?? emptyDraft()
    return { ...saved, connection: { address: saved.connection.address, version: saved.connection.version } }
  })
  const [billing, setBilling] = useState<Billing>(recovered?.billing ?? initial?.billing ?? defaultBilling)
  const [controlUrl, setControlUrl] = useState(() => recovered?.controlUrl ?? '')
  const [controlUrlTouched, setControlUrlTouched] = useState(() => recovered?.controlUrl !== undefined)
  const [trafficInterface, setTrafficInterface] = useState(recovered?.trafficInterface ?? '')
  const [firstTLS, setFirstTLS] = useState<BootstrapTLS | null>(recovered?.firstTLS ?? null)
  const [presets, setPresets] = useState<BootstrapPreset[]>(recovered?.presets ?? [])
  const updateTLS = (value: BootstrapTLS | null) => { setFirstTLS(value); setSubmitKey(crypto.randomUUID()) }
  const updatePresets = (next: BootstrapPreset[]) => { setPresets(next); setSubmitKey(crypto.randomUUID()) }
  const tlsPresetsSelected = presets.some(p => ['tuic', 'hysteria2', 'trojan', 'vmess'].includes(p.protocol))
  const [enrolled, setEnrolled] = useState<Schema['NodeEnrollResult'] | null>(null)

  const togglePreset = (protocol: PresetKey, checked: boolean) => {
    if (!checked) {
      updatePresets(presets.filter(p => p.protocol !== protocol))
      return
    }
    const defaults: Record<PresetKey, BootstrapPreset> = {
      vless_reality: { protocol: 'vless_reality', port: 443, handshake_server: 'www.microsoft.com', handshake_port: 443 },
      shadowsocks_2022: { protocol: 'shadowsocks_2022', port: 8388, method: '2022-blake3-aes-128-gcm' },
      tuic: { protocol: 'tuic', port: 4443 },
      hysteria2: { protocol: 'hysteria2', port: 8443, up_mbps: 100, down_mbps: 100 },
      trojan: { protocol: 'trojan', port: 9443 },
      vmess: { protocol: 'vmess', port: 10443, transport_type: 'ws', transport_path: '/ws' },
    }
    if (!presets.some(p => p.protocol === protocol)) {
      updatePresets([...presets, defaults[protocol]])
      if (['tuic', 'hysteria2', 'trojan', 'vmess'].includes(protocol) && !firstTLS) {
        updateTLS({ port: 0, certificate_path: '', key_path: '', mount_dir: true })
      }
    }
  }
  const patchPreset = (protocol: PresetKey, patch: Partial<BootstrapPreset>) => {
    updatePresets(presets.map(p => p.protocol === protocol ? { ...p, ...patch } : p))
  }

  const [step, setStep] = useState(recovered?.step ?? 1)
  const [jobId, setJobId] = useState(recovered?.jobId ?? '')
  const [inspectionId, setInspectionId] = useState(recovered?.inspectionId ?? '')
  const [confirmed, setConfirmed] = useState(false)
  const [error, setError] = useState('')
  const [version] = useState(recovered?.version ?? initial?.version ?? 0)
  const [submitKey, setSubmitKey] = useState(() => recovered?.submitKey ?? crypto.randomUUID())

  const client = useQueryClient()
  const discovery = useQuery({ queryKey: ['node-discovery'], queryFn: ({ signal }) => api.nodeDiscovery(signal), enabled: step === 1 })
  const job = useNodeJob(jobId), inspection = useNodeJob(inspectionId)
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: mode === 'enroll' })
  const onboarding = useQuery({ queryKey: ['node-onboarding'], queryFn: ({ signal }) => api.nodeOnboarding(signal), enabled: mode === 'enroll' })
  const defaultControlUrl = onboarding.data?.control_url || location.origin
  const resolvedControlUrl = controlUrlTouched ? controlUrl : (controlUrl || defaultControlUrl)
  const availableGroups = groups.data ?? []
  const selectHost = (address: string, name: string) => {
    setDraft(d => ({ ...d, name, id: mode === 'enroll' ? suggestedID(address) : d.id, connection: { ...d.connection, address } }))
    setSubmitKey(crypto.randomUUID())
  }

  const enrollMutation = useMutation({
    mutationFn: () => api.enrollNode({ draft, billing, control_url: resolvedControlUrl.trim() || defaultControlUrl, ...(firstTLS && { anytls: firstTLS }), ...(presets.length > 0 && { presets }), ...(trafficInterface && { traffic_interface: trafficInterface }) }, submitKey),
    onSuccess: result => {
      try { sessionStorage.removeItem(recoveryKey) } catch { /* ignore */ }
      setEnrolled(result)
      void client.invalidateQueries({ queryKey: ['nodes'] })
      void client.invalidateQueries({ queryKey: ['groups'] })
    },
  })

  const submit = useMutation({
    mutationFn: (kind: 'inspect' | 'configure') => api.submitNodeJob({ kind, draft, inspection_id: inspectionId, expected_version: version, billing }, submitKey),
    onSuccess: (r, kind) => {
      setJobId(r.job_id)
      if (kind === 'inspect') setInspectionId(r.job_id)
      setStep(kind === 'inspect' ? 2 : 3)
      setSubmitKey(crypto.randomUUID())
    },
  })
  const retry = useMutation({ mutationFn: () => api.retryNodeJob(jobId, crypto.randomUUID()), onSuccess: () => client.invalidateQueries({ queryKey: ['node-job', jobId] }) })
  const busy = submit.isPending || (job.data && ['queued', 'running'].includes(job.data.state))

  useEffect(() => {
    if (enrolled) return
    try {
      sessionStorage.setItem(recoveryKey, JSON.stringify({ mode, ...(controlUrlTouched ? { controlUrl } : {}), firstTLS, presets, trafficInterface, draft, billing, step, jobId, inspectionId, submitKey, version }))
    } catch {
      /* best effort */
    }
  }, [recoveryKey, enrolled, mode, controlUrlTouched, controlUrl, firstTLS, presets, trafficInterface, draft, billing, step, jobId, inspectionId, submitKey, version])

  useEffect(() => {
    if (job.data?.state === 'completed' && step === 3) {
      try { sessionStorage.removeItem(recoveryKey) } catch { /* ignore */ }
    }
  }, [job.data?.state, recoveryKey, step])

  const update = (key: keyof Draft, value: string) => { setDraft(d => ({ ...d, [key]: value })); setSubmitKey(crypto.randomUUID()) }
  const connection = (address: string) => { setDraft(d => ({ ...d, id: mode === 'enroll' && (!d.id || d.id === suggestedID(d.connection.address)) ? suggestedID(address) : d.id, connection: { ...d.connection, address } })); setSubmitKey(crypto.randomUUID()) }
  const inspected = asRecord(inspection.data?.result)

  const handleEnroll = (e: FormEvent) => {
    e.preventDefault()
    setError('')
    if (!draft.connection.address.trim()) { setError('请输入节点管理 IP 地址'); return }
    if (trafficInterface && (!/^[A-Za-z0-9_.-]{1,15}$/.test(trafficInterface) || ['.', '..'].includes(trafficInterface))) { setError('请填写单个 Linux 网卡名（最多 15 个字符）。'); return }
    enrollMutation.mutate()
  }
  const review = (e: FormEvent) => {
    e.preventDefault()
    setError('')
    if (!draft.connection.address.trim()) { setError('请输入节点管理 IP 地址'); return }
    submit.mutate('inspect')
  }
  const configure = (e: FormEvent) => {
    e.preventDefault()
    if (!confirmed) { setError('请确认接管范围与重连影响'); return }
    setError('')
    submit.mutate('configure')
  }

  useEffect(() => {
    if (job.data?.kind === 'configure' && job.data.state === 'completed') {
      void client.invalidateQueries({ queryKey: ['nodes'] })
      void client.invalidateQueries({ queryKey: ['node'] })
      void client.invalidateQueries({ queryKey: ['groups'] })
      void client.invalidateQueries({ queryKey: ['node-config', job.data.node_id], refetchType: 'none' })
    }
  }, [job.data, client])

  return <>
    {initial ? <Link to="/nodes/$nodeId" params={{ nodeId: initial.draft.id }} search={currentNodeSearch} className="back-link"><ArrowLeft size={16} />返回节点管理</Link> : <Link to="/nodes" search={listSearch} className="back-link"><ArrowLeft size={16} />返回节点列表</Link>}
    <PageHeader title={edit ? '更新节点绑定' : '添加节点'} description="无需 SSH 与宿主机 Agent 二进制，单个自研 sing-box 容器即可完成注册、热重载与实时统计。" />

    {!edit && <div className="mb-5 flex flex-wrap gap-2" role="group" aria-label="接入方式">
      <Button type="button" variant={mode === 'adopt' ? 'secondary' : 'outline'} onClick={() => { setMode('adopt'); setError('') }}><Search size={15} />检查与接管在线容器</Button>
      <Button type="button" variant={mode === 'enroll' ? 'secondary' : 'outline'} onClick={() => { setMode('enroll'); setError('') }}><Sparkles size={15} />新 VPS 快速部署</Button>
    </div>}

    {step === 1 && (mode !== 'enroll' || !enrolled) && <section className="panel p-6 mb-5">
      <div className="flex items-center justify-between gap-3 mb-4">
        <div><h2>已发现主机（可选）</h2><p className="text-sm text-muted-foreground mt-1">选择已发现主机，或在下方直接手动填写节点公网或内网管理 IP。</p></div>
        <Button variant="outline" aria-label="刷新发现主机" disabled={discovery.isFetching} onClick={() => discovery.refetch()}><RefreshCw className={discovery.isFetching ? 'animate-spin' : ''} /></Button>
      </div>
      {discovery.isPending ? <p role="status" className="text-sm text-muted-foreground">正在读取主机…</p> : discovery.error ? <p role="alert" className="field-error">{discovery.error.message}，仍可手动添加。</p> : <>
        <p className="text-xs text-muted-foreground mb-4">{discovery.data?.message} · {formatTime(discovery.data?.sampled_at)}</p>
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">{discovery.data?.hosts.map(host => <button key={host.address} type="button" className="rounded-xl border p-4 text-left hover:bg-muted transition-colors disabled:opacity-60" disabled={!!host.node_id && host.node_id !== initial?.draft.id} onClick={() => selectHost(host.address, host.name)}><div className="flex gap-2 items-center"><Server size={16} /><strong className="text-sm truncate">{host.name}</strong></div><div className="text-xs font-mono text-muted-foreground mt-2">{host.address}</div><div className="text-xs mt-2">{host.node_id ? '已登记' : host.online ? 'Tailscale 在线' : 'Tailscale 离线'} · {host.os}</div></button>)}</div>
        {!discovery.data?.hosts.length && <p className="text-sm text-muted-foreground">暂无发现结果，请手动输入管理地址。</p>}
      </>}
    </section>}

    {mode === 'enroll' && !edit ? (
      <div className="space-y-5">
        {!enrolled && <form className="panel p-6 space-y-5" onSubmit={handleEnroll}>
          <h2>部署到 VPS</h2>
          <div className="grid gap-5 sm:grid-cols-2">
            <Field name="enroll-address" label="节点管理 IP" value={draft.connection.address} onChange={connection} required placeholder="198.51.100.10" hint="填写节点出口公网 IP（或私网 IP），并确保已加入主控 agent_allowed_cidrs 白名单。" />
            <Field name="enroll-name" label="节点名称" value={draft.name} onChange={v => update('name', v)} required placeholder="香港 01" />
            <div className="field"><Label htmlFor="enroll-group-choice">节点组</Label><select id="enroll-group-choice" className="h-10 rounded-md border bg-background px-3 text-sm" value={draft.group_id} onChange={e => {
              const id = e.target.value
              setDraft(d => ({ ...d, group_id: id, group_name: availableGroups.find(g => g.id === id)?.name ?? '待分配' }))
              setSubmitKey(crypto.randomUUID())
            }}>{!availableGroups.some(g => g.id === draft.group_id) && <option value={draft.group_id}>{draft.group_name}</option>}{availableGroups.map(g => <option key={g.id} value={g.id}>{g.name}</option>)}</select></div>
          </div>
          <div className="space-y-4 rounded-xl border p-4">
            <div>
              <h3 className="text-sm font-medium">免 SSH 首启协议预设（可选，支持多协议开箱即用）</h3>
              <p className="text-xs text-muted-foreground mt-1">随节点首次启动写入初始 config.json，零 SSH 登录直接开放多种主流协议，无需后续手工接管。</p>
            </div>
            <div className="space-y-3">
              <div className="text-xs font-medium text-muted-foreground">免证书协议（无需域名或 TLS 证书）</div>
              <div className="grid gap-3 sm:grid-cols-2">
                {(() => {
                  const reality = presets.find(p => p.protocol === 'vless_reality')
                  return <div className="rounded-lg border p-3 space-y-2.5">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!reality} onCheckedChange={v => togglePreset('vless_reality', v === true)} />VLESS + Reality (TCP)</label>
                    {reality && <div className="grid gap-2 sm:grid-cols-2">
                      <Field name="preset-reality-port" label="端口" type="number" required value={String(reality.port)} onChange={v => patchPreset('vless_reality', { port: Math.max(1, Number(v) || 443) })} />
                      <Field name="preset-reality-sni" label="伪装目标域名" required value={reality.handshake_server ?? 'www.microsoft.com'} onChange={v => patchPreset('vless_reality', { handshake_server: v })} placeholder="www.microsoft.com" />
                      <p className="text-[11px] text-muted-foreground sm:col-span-2">自动生成 X25519 密钥对与 ShortID，须填写节点公网地址或域名。</p>
                    </div>}
                  </div>
                })()}
                {(() => {
                  const ss = presets.find(p => p.protocol === 'shadowsocks_2022')
                  return <div className="rounded-lg border p-3 space-y-2.5">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!ss} onCheckedChange={v => togglePreset('shadowsocks_2022', v === true)} />Shadowsocks 2022 (TCP+UDP)</label>
                    {ss && <div className="grid gap-2 sm:grid-cols-2">
                      <Field name="preset-ss-port" label="端口" type="number" required value={String(ss.port)} onChange={v => patchPreset('shadowsocks_2022', { port: Math.max(1, Number(v) || 8388) })} />
                      <div className="field"><Label htmlFor="preset-ss-method">加密方式</Label><select id="preset-ss-method" className="h-10 rounded-md border bg-background px-2 text-xs" value={ss.method ?? '2022-blake3-aes-128-gcm'} onChange={e => patchPreset('shadowsocks_2022', { method: e.target.value })}><option value="2022-blake3-aes-128-gcm">2022-blake3-aes-128-gcm</option><option value="2022-blake3-aes-256-gcm">2022-blake3-aes-256-gcm</option></select></div>
                    </div>}
                  </div>
                })()}
              </div>

              <div className="text-xs font-medium text-muted-foreground pt-1">共享 VPS TLS 证书协议</div>
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                {([
                  ['tuic', 'TUIC v5 (UDP)', 4443],
                  ['hysteria2', 'Hysteria2 (UDP)', 8443],
                  ['trojan', 'Trojan (TCP)', 9443],
                  ['vmess', 'VMess + TLS (TCP)', 10443],
                ] as const).map(([proto, title, defPort]) => {
                  const item = presets.find(p => p.protocol === proto)
                  return <div key={proto} className="rounded-lg border p-3 space-y-2">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!item} onCheckedChange={v => togglePreset(proto, v === true)} />{title}</label>
                    {item && <Field name={`preset-${proto}-port`} label="端口" type="number" required value={String(item.port || defPort)} onChange={v => patchPreset(proto, { port: Math.max(1, Number(v) || defPort) })} />}
                  </div>
                })}
              </div>
              {presets.some(p => p.protocol === 'vless_reality' || p.protocol === 'shadowsocks_2022') && !firstTLS && (
                <div className="pt-1">
                  <Field name="enroll-preset-public-host" label="公网 IP 或域名（首启预设必填）" required value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com 或 203.0.113.10" />
                </div>
              )}
            </div>
          </div>

          <label className="flex items-center gap-2 text-sm cursor-pointer"><Checkbox checked={!!firstTLS} disabled={tlsPresetsSelected} onCheckedChange={v => updateTLS(v === true ? { port: 443, certificate_path: '', key_path: '', mount_dir: true } : null)} />部署首个 AnyTLS 入口或配置共享 TLS 证书{tlsPresetsSelected && <span className="text-xs text-muted-foreground">（已由上方共享 TLS 预设启用）</span>}</label>
          {firstTLS && <fieldset className="grid gap-4 rounded-xl border p-4 sm:grid-cols-2"><legend className="px-1 text-sm font-medium">使用 VPS 上已有的 TLS 证书</legend>
            <Field name="enroll-anytls-host" label="对外域名" required value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com" />
            <Field name="enroll-anytls-port" label={tlsPresetsSelected ? 'AnyTLS 端口（填 0 表示仅启用其他 TLS 预设）' : 'AnyTLS 端口'} type="number" required={!tlsPresetsSelected} value={String(firstTLS.port)} onChange={v => updateTLS({ ...firstTLS, port: Number(v) || 0 })} />
            <Field name="enroll-anytls-cert" label="VPS 证书文件路径" required value={firstTLS.certificate_path} onChange={v => updateTLS({ ...firstTLS, certificate_path: v })} placeholder="/etc/letsencrypt/live/hk.example.com/fullchain.pem" />
            <Field name="enroll-anytls-key" label="VPS 私钥文件路径" required value={firstTLS.key_path} onChange={v => updateTLS({ ...firstTLS, key_path: v })} placeholder="/etc/letsencrypt/live/hk.example.com/privkey.pem" />
            <label className="flex items-center gap-2 text-sm sm:col-span-2 cursor-pointer"><Checkbox checked={!!firstTLS.mount_dir} onCheckedChange={v => updateTLS({ ...firstTLS, mount_dir: v === true })} />目录挂载（推荐：兼容 Certbot / Let&apos;s Encrypt 符号链接与 acme.sh 自动续期替换）</label>
            <p className="text-xs text-muted-foreground sm:col-span-2">证书和私钥在 VPS 上只读挂载。入口初始用户列表为空，确认接管或下发用户授权后即可使用。</p>
          </fieldset>}
          <Collapse
            size="small"
            items={[{
              key: 'advanced-settings',
              label: '高级设置',
              children: (
                <div className="space-y-4">
                  <div className="grid gap-5 sm:grid-cols-2">
                    <Field name="enroll-id" label="节点 ID" value={draft.id} onChange={v => update('id', v)} required />
                    <Field name="enroll-region" label="地区代码" value={draft.region} onChange={v => update('region', v)} required />
                    <Field name="enroll-location" label="位置" value={draft.location} onChange={v => update('location', v)} required />
                    <Field name="enroll-group" label="节点组 ID" value={draft.group_id} onChange={v => update('group_id', v)} required />
                    <Field name="enroll-group-name" label="节点组名称" value={draft.group_name} onChange={v => update('group_name', v)} required />
                    {!firstTLS && !presets.some(p => p.protocol === 'vless_reality' || p.protocol === 'shadowsocks_2022') && <Field name="enroll-public-host" label="公网主域名或地址（可选）" value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com" />}
                    <Field name="enroll-public-ipv4" label="节点 IPv4 地址 / v4 域名（可选）" value={draft.public_ipv4 ?? ''} onChange={v => update('public_ipv4', v)} placeholder="203.0.113.10 或 v4.hk.example.com" />
                    <Field name="enroll-public-ipv6" label="节点 IPv6 地址 / v6 域名（可选）" value={draft.public_ipv6 ?? ''} onChange={v => update('public_ipv6', v)} placeholder="2001:db8::1 或 v6.hk.example.com" />
                    <div className="field"><Label>订阅地址模式</Label><FilterSelect label="选择订阅地址模式" value={draft.subscription_address_mode || 'dual_stack'} onChange={v => update('subscription_address_mode', v)} options={[...subscriptionAddressModeOptions]} /></div>
                    <Field name="enroll-interface" label="VPS 公网网卡（可选）" value={trafficInterface} onChange={v => { setTrafficInterface(v); setSubmitKey(crypto.randomUUID()) }} placeholder="例如 ens3" hint="填写这台 VPS 的实际接口名。留空关闭网卡计量，使用前需选用支持网卡上报的节点镜像。" />
                    <Field name="enroll-config-dir" label="配置目录" value={draft.config_dir} onChange={v => update('config_dir', v)} required />
                    <Field name="enroll-control-url" label="主控访问地址" value={resolvedControlUrl} onChange={v => { setControlUrlTouched(true); setControlUrl(v); setSubmitKey(crypto.randomUUID()) }} required hint="公网地址必须使用 HTTPS（由 1Panel 等外部反代提供 TLS）。" />
                  </div>
                  <BillingEditor billing={billing} onChange={b => { setBilling(b); setSubmitKey(crypto.randomUUID()) }} />
                </div>
              ),
            }]}
          />
          {(error || enrollMutation.error) && <p role="alert" className="field-error">{error || enrollMutation.error?.message}</p>}
          <div className="flex justify-end"><Button type="submit" disabled={enrollMutation.isPending || onboarding.isPending}>{enrollMutation.isPending ? <LoaderCircle className="animate-spin" /> : <Sparkles />}生成部署命令</Button></div>
        </form>}
        {enrolled && <EnrollmentProgress enrolled={enrolled} onAdopt={inspectionID => {
          setMode('adopt'); setError(''); setConfirmed(false); setSubmitKey(crypto.randomUUID()); setInspectionId(inspectionID); setJobId(inspectionID); setStep(inspectionID ? 2 : 1)
        }} />}

        <OnboardingHelp />
      </div>
    ) : (
      <>
        <div className="mb-6 flex flex-wrap items-center gap-3 text-sm" aria-label="接管步骤">
          {['连接主机', '检查与确认', '执行结果'].map((label, i) => <span key={label} className={`inline-flex items-center gap-2 ${step === i + 1 ? 'font-semibold text-foreground' : 'text-muted-foreground'}`}><span className="inline-flex size-7 items-center justify-center rounded-full border">{step > i + 1 ? <Check size={14} /> : i + 1}</span>{label}{i < 2 && <ChevronRight size={14} />}</span>)}
        </div>
        {step === 1 && <div className="space-y-5">
          <form className="panel p-6 space-y-5" onSubmit={review}>
            <h2>控制通道与容器</h2>
            <div className="grid gap-5 sm:grid-cols-2">
              <Field name="node-address" label="节点管理 IP" value={draft.connection.address} onChange={connection} required placeholder="198.51.100.10" />
              <Field name="node-container" label="容器名称" value={draft.container} onChange={v => update('container', v)} placeholder="sing-box" hint="单容器默认名称为 sing-box。" />
              <Field name="node-config-dir" label="配置目录" value={draft.config_dir} onChange={v => update('config_dir', v)} required hint="支持 /etc/sing-box、/opt/sing-box、/opt/sbctl/managed 下的目录。" />
              <Field name="node-public-host" label="公网地址或域名（可选）" value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com" />
              <Field name="node-server-name" label="TLS 证书域名（可选）" value={draft.server_name ?? ''} onChange={v => update('server_name', v)} placeholder="hk.example.com" />
              <Field name="node-public-ipv4" label="节点 IPv4 地址 / v4 域名（可选）" value={draft.public_ipv4 ?? ''} onChange={v => update('public_ipv4', v)} placeholder="203.0.113.10 或 v4.hk.example.com" />
              <Field name="node-public-ipv6" label="节点 IPv6 地址 / v6 域名（可选）" value={draft.public_ipv6 ?? ''} onChange={v => update('public_ipv6', v)} placeholder="2001:db8::1 或 v6.hk.example.com" />
              <div className="field"><Label>订阅地址模式</Label><FilterSelect label="选择订阅地址模式" value={draft.subscription_address_mode || 'dual_stack'} onChange={v => update('subscription_address_mode', v)} options={[...subscriptionAddressModeOptions]} /></div>
            </div>
            {(error || submit.error) && <p role="alert" className="field-error">{error || submit.error?.message}</p>}
            <div className="flex justify-end"><Button type="submit" disabled={submit.isPending}>{submit.isPending ? <LoaderCircle className="animate-spin" /> : <Search />}检查连接与容器</Button></div>
          </form>
          <OnboardingHelp />
        </div>}
        {step === 2 && <div className="space-y-5">
          <JobState job={job.data} error={job.error ?? retry.error} retry={() => retry.mutate()} />
          {inspection.data?.state === 'completed' && <form onSubmit={configure} className="panel p-6 space-y-6">
            <div>
              <h2>实际运行信息</h2>
              <dl className="mt-4">
                <KeyValue label="容器">{text(inspected.container)}</KeyValue>
                <KeyValue label="内核报告的镜像名称"><code className="break-all">{text(inspected.image)}</code></KeyValue>
                <KeyValue label="内核构建标识"><code className="break-all text-xs">{text(inspected.engine_build_id)}</code></KeyValue>
                <KeyValue label="内核版本">{text(inspected.version)}</KeyValue>
                <KeyValue label="保留现有用户">{text(inspected.preserved_users)} 个协议凭据</KeyValue>
                <KeyValue label="入口">{Array.isArray(inspected.endpoints) ? inspected.endpoints.map(v => { const ep = asRecord(v); return `${text(ep.protocol)} :${text(ep.port)}` }).join(' / ') || '—' : '—'}</KeyValue>
              </dl>
            </div>
            <p className="text-sm text-muted-foreground">镜像和容器名称由 VPS 上的 Compose 管理。换镜像后在此重新检查并绑定。</p>
            <div>
              <h2 className="mb-4">节点信息</h2>
              <div className="grid gap-5 sm:grid-cols-2">
                <Field name="node-id" readOnly={edit} label="节点 ID" value={draft.id} onChange={v => update('id', v)} required placeholder="node_hk" hint={edit ? '已有节点 ID 必须保持一致。' : '小写字母开头，可用数字、下划线和短横线。'} />
                <Field name="node-name" label="节点名称" value={draft.name} onChange={v => update('name', v)} required placeholder="香港 01" />
                <Field name="node-region" label="地区代码" value={draft.region} onChange={v => update('region', v)} required placeholder="hk" />
                <Field name="node-location" label="位置" value={draft.location} onChange={v => update('location', v)} required placeholder="香港" />
                <Field name="node-group" label="节点组 ID" value={draft.group_id} onChange={v => update('group_id', v)} required placeholder="grp_hk" />
                <Field name="node-group-name" label="节点组名称" value={draft.group_name} onChange={v => update('group_name', v)} required placeholder="香港" />
              </div>
            </div>
            <BillingEditor billing={billing} onChange={b => { setBilling(b); setSubmitKey(crypto.randomUUID()) }} />
            <div className="notice"><p>{text(inspected.impact)}</p></div>
            <label htmlFor="confirm-adoption" className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id="confirm-adoption" checked={confirmed} onCheckedChange={value => setConfirmed(value === true)} className="mt-1" /><span>我确认接管此节点，并接受必要时的短暂重连。</span></label>
            {(error || submit.error) && <p role="alert" className="field-error">{error || submit.error?.message}</p>}
            <div className="flex justify-between gap-3"><Button variant="outline" type="button" disabled={!!busy} onClick={() => { setStep(1); setConfirmed(false); setJobId(''); setSubmitKey(crypto.randomUUID()) }}>返回修改</Button><Button type="submit" disabled={!!busy || !confirmed || inspected.can_adopt !== true}>{submit.isPending && <LoaderCircle className="animate-spin" />}{edit ? '确认更新绑定' : '确认添加节点'}</Button></div>
          </form>}
          {inspection.data?.state === 'failed' && <Button variant="outline" onClick={() => { setStep(1); setJobId(''); setSubmitKey(crypto.randomUUID()) }}>返回修改连接</Button>}
        </div>}
        {step === 3 && <section className="panel p-6 space-y-5"><h2>{job.data?.state === 'completed' ? '节点已接入' : '应用节点配置'}</h2><JobState job={job.data} error={job.error ?? retry.error} retry={() => retry.mutate()} />{job.data?.state === 'completed' && <><p className="text-sm text-muted-foreground">节点绑定已保存，可进入详情查看实际采样和协议入口状态。</p><Link to="/nodes/$nodeId" params={{ nodeId: draft.id }} search={currentNodeSearch} className="entity-link">查看节点详情 <ChevronRight size={16} /></Link></>}{job.data?.state === 'failed' && <Button variant="outline" onClick={() => { setStep(1); setConfirmed(false); setJobId(''); setSubmitKey(crypto.randomUUID()) }}>重新检查配置</Button>}</section>}
      </>
    )}
  </>
}
