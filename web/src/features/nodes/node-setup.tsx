import { useEffect, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams, useSearch } from '@tanstack/react-router'
import { Button, Collapse, Segmented, Select } from 'antd'
import { ArrowLeft, Check, ChevronRight, LoaderCircle, Search, Sparkles, Zap } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { ClusterJoinPanel } from './cluster-join-panel'
import { Label } from '@/shared/ui/label'
import { Textarea } from '@/shared/ui/textarea'
import { Checkbox } from '@/shared/ui/checkbox'
import { DataState, FilterSelect, KeyValue, PageHeader } from '@/shared/ui/common'
import { formatTime, generateIdempotencyKey } from '@/shared/lib/format'
import { nodeListSearch } from '@/shared/lib/node-view'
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
} from '@/shared/lib/node-draft'

type BootstrapTLS = NonNullable<Schema['NodeEnrollInput']['anytls']>
type BootstrapPreset = Schema['BootstrapInboundPreset']
type PresetKey = BootstrapPreset['protocol']

function EnrollmentProgress({ enrolled, onAdopt }: { enrolled: Schema['NodeEnrollResult']; onAdopt: (inspectionID: string, cfg?: Schema['NodeConfiguration']) => void }) {
  const search = useSearch({ strict: false })
  const id = enrolled.node_id
  const node = useQuery({
    queryKey: ['node', id],
    queryFn: ({ signal }) => api.node(id, signal),
    refetchInterval: q => (q.state.data?.agent_state === 'online' && q.state.data?.quality.sampled_at ? false : 4000),
  })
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
    <div className="flex flex-wrap gap-3"><Link to="/nodes/$nodeId" params={{ nodeId: id }} search={nodeListSearch(search)} className="entity-link">查看节点详情 <ChevronRight size={16} /></Link>{agent === 'online' && <Button htmlType="button" onClick={() => onAdopt(inspectReady ? inspectionID : '', config.data)}>{inspectReady ? '查看检查结果并接管' : '检查与接管'}</Button>}</div>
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
      return raw ? JSON.parse(raw) as { mode?: 'cluster' | 'enroll' | 'adopt'; controlUrl?: string; firstTLS?: BootstrapTLS | null; presets?: BootstrapPreset[]; trafficInterface?: string; draft?: Draft; billing?: Billing; step?: number; jobId?: string; inspectionId?: string; submitKey?: string; version?: number } : null
    } catch {
      return null
    }
  })
  const recovered = edit && rawRecovered && rawRecovered.version !== initial?.version ? null : rawRecovered

  const [mode, setMode] = useState<'cluster' | 'enroll' | 'adopt'>(edit ? 'adopt' : (recovered?.mode ?? 'cluster'))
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
  const updateTLS = (value: BootstrapTLS | null) => { setFirstTLS(value); setSubmitKey(generateIdempotencyKey()) }
  const updatePresets = (next: BootstrapPreset[]) => { setPresets(next); setSubmitKey(generateIdempotencyKey()) }
  const sharedTLSPresets: ReadonlySet<PresetKey> = new Set(['vless_tls', 'tuic', 'hysteria2', 'trojan', 'vmess', 'naive'])
  const tlsPresetsSelected = presets.some(p => sharedTLSPresets.has(p.protocol))
  const [enrolled, setEnrolled] = useState<Schema['NodeEnrollResult'] | null>(null)

  const togglePreset = (protocol: PresetKey, checked: boolean) => {
    if (!checked) {
      const next = presets.filter(p => p.protocol !== protocol)
      updatePresets(next)
      if (firstTLS && firstTLS.port === 0 && !next.some(p => sharedTLSPresets.has(p.protocol))) {
        updateTLS(null)
      }
      return
    }
    const defaults: Record<PresetKey, BootstrapPreset> = {
      vless_reality: { protocol: 'vless_reality', port: 443, handshake_server: 'www.microsoft.com', handshake_port: 443 },
      vless_tls: { protocol: 'vless_tls', port: 2053, transport_type: 'ws', transport_path: '/vless' },
      shadowsocks_2022: { protocol: 'shadowsocks_2022', port: 8388, method: '2022-blake3-aes-128-gcm' },
      shadowsocks_legacy: { protocol: 'shadowsocks_legacy', port: 8389, method: 'aes-256-gcm' },
      tuic: { protocol: 'tuic', port: 4443 },
      hysteria2: { protocol: 'hysteria2', port: 8443, up_mbps: 100, down_mbps: 100 },
      trojan: { protocol: 'trojan', port: 9443 },
      vmess: { protocol: 'vmess', port: 10443, transport_type: 'ws', transport_path: '/ws' },
      naive: { protocol: 'naive', port: 11443 },
      shadowtls: { protocol: 'shadowtls', port: 12443, handshake_server: 'www.microsoft.com', handshake_port: 443 },
      socks: { protocol: 'socks', port: 1080 },
      mixed: { protocol: 'mixed', port: 7890 },
    }
    if (!presets.some(p => p.protocol === protocol)) {
      updatePresets([...presets, defaults[protocol]])
      if (['vless_tls', 'tuic', 'hysteria2', 'trojan', 'vmess', 'naive'].includes(protocol) && !firstTLS) {
        updateTLS({ port: 0, tls_mode: 'acme', acme_email: '', certificate_path: '', key_path: '', mount_dir: true })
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
  const [billingErrors, setBillingErrors] = useState<Record<string, string>>({})
  const [version, setVersion] = useState(recovered?.version ?? initial?.version ?? 0)
  const [submitKey, setSubmitKey] = useState(() => recovered?.submitKey ?? generateIdempotencyKey())

  const client = useQueryClient()
  const job = useNodeJob(jobId), inspection = useNodeJob(inspectionId)
  const groups = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: mode === 'enroll' })
  const onboarding = useQuery({ queryKey: ['node-onboarding'], queryFn: ({ signal }) => api.nodeOnboarding(signal), enabled: mode === 'enroll' })
  const defaultControlUrl = onboarding.data?.control_url || location.origin
  const resolvedControlUrl = controlUrlTouched ? controlUrl : (controlUrl || defaultControlUrl)
  const availableGroups = groups.data ?? []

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
      setSubmitKey(generateIdempotencyKey())
    },
  })
  const retry = useMutation({ mutationFn: () => api.retryNodeJob(jobId, generateIdempotencyKey()), onSuccess: () => client.invalidateQueries({ queryKey: ['node-job', jobId] }) })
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

  const update = (key: keyof Draft, value: string) => { setDraft(d => ({ ...d, [key]: value })); setSubmitKey(generateIdempotencyKey()) }
  const connection = (address: string) => { setDraft(d => ({ ...d, id: mode === 'enroll' && (!d.id || d.id === suggestedID(d.connection.address)) ? suggestedID(address) : d.id, connection: { ...d.connection, address } })); setSubmitKey(generateIdempotencyKey()) }
  const inspected = asRecord(inspection.data?.result)

  const handleEnroll = (e: FormEvent) => {
    e.preventDefault()
    setError('')
    const firstBillingErr = Object.values(billingErrors)[0]
    if (firstBillingErr) { setError(firstBillingErr); return }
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
    const firstBillingErr = Object.values(billingErrors)[0]
    if (firstBillingErr) { setError(firstBillingErr); return }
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
    <PageHeader
      title={edit ? '更新节点绑定' : '添加节点'}
      description="支持集群通用接入码批量接入（推荐）、单机快速部署或接管已有容器。"
      action={!edit ? (
        <Segmented
          size="middle"
          aria-label="接入方式"
          value={mode}
          onChange={v => { setMode(v as 'cluster' | 'enroll' | 'adopt'); setError('') }}
          options={[
            { label: <span className="inline-flex items-center gap-1.5"><Zap size={14} />集群快速接入</span>, value: 'cluster' },
            { label: <span className="inline-flex items-center gap-1.5"><Sparkles size={14} />单机快速部署</span>, value: 'enroll' },
            { label: <span className="inline-flex items-center gap-1.5"><Search size={14} />接管已有容器</span>, value: 'adopt' },
          ]}
        />
      ) : undefined}
    />

    {mode === 'cluster' && !edit ? (
      <ClusterJoinPanel />
    ) : mode === 'enroll' && !edit ? (
      <div className="space-y-5">
        {!enrolled && <form className="panel p-6 flex flex-col gap-5" onSubmit={handleEnroll}>
          <div>
            <h2>单机快速部署</h2>
            <p className="mt-1 text-xs text-muted-foreground">所有项均可留空，直接点击「生成部署命令」获取带一次性 Token 的安装命令；VPS 运行后会自动连接主控并锁定来源 IP。</p>
          </div>
          <div className="grid items-start gap-5 sm:grid-cols-3">
            <Field name="enroll-name" label="节点名称（可选）" value={draft.name} onChange={v => update('name', v)} placeholder="留空自动命名，例如 香港 01" />
            <Field name="enroll-address" label="锁定来源 IP（可选）" value={draft.connection.address} onChange={connection} placeholder="留空由 VPS 接入时自动识别" hint="仅需限制特定来源 IP 时填写" />
            <div className="field">
              <Label htmlFor="enroll-group-choice">节点组（可选）</Label>
              <Select
                id="enroll-group-choice"
                size="large"
                className="w-full"
                value={draft.group_id}
                onChange={id => {
                  setDraft(d => ({ ...d, group_id: id, group_name: availableGroups.find(g => g.id === id)?.name ?? '待分配' }))
                  setSubmitKey(generateIdempotencyKey())
                }}
                options={[
                  ...(!availableGroups.some(g => g.id === draft.group_id) ? [{ value: draft.group_id, label: draft.group_name }] : []),
                  ...availableGroups.map(g => ({ value: g.id, label: g.name })),
                ]}
              />
            </div>
          </div>

          <Collapse
            items={[
              {
                key: 'presets',
                label: `初始协议预设（可选${presets.length || firstTLS ? ` · 已选 ${presets.length + (firstTLS?.port ? 1 : 0)} 个` : ''}）`,
                children: (
                  <div className="space-y-4">
                    <div className="space-y-3">
                      <div className="text-xs font-medium text-muted-foreground">免证书协议（不依赖域名与 TLS 证书）</div>
                      <div className="grid gap-3 sm:grid-cols-2">
                {(() => {
                  const reality = presets.find(p => p.protocol === 'vless_reality')
                  return <div className="rounded-lg border p-3 space-y-2.5">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!reality} onCheckedChange={v => togglePreset('vless_reality', v === true)} />VLESS + Reality (TCP)</label>
                    {reality && <div className="grid gap-2 sm:grid-cols-2">
                      <Field name="preset-reality-port" label="端口" type="number" required value={String(reality.port)} onChange={v => patchPreset('vless_reality', { port: Math.max(1, Number(v) || 443) })} />
                      <Field name="preset-reality-sni" label="伪装目标域名" required value={reality.handshake_server ?? 'www.microsoft.com'} onChange={v => patchPreset('vless_reality', { handshake_server: v })} placeholder="www.microsoft.com" />
                      <p className="text-xs text-muted-foreground sm:col-span-2">自动生成 X25519 密钥对与 ShortID，须填写节点公网地址或域名。</p>
                    </div>}
                  </div>
                })()}
                {(() => {
                  const ss = presets.find(p => p.protocol === 'shadowsocks_2022')
                  return <div className="rounded-lg border p-3 space-y-2.5">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!ss} onCheckedChange={v => togglePreset('shadowsocks_2022', v === true)} />Shadowsocks 2022 (TCP+UDP)</label>
                    {ss && <div className="grid items-start gap-2 sm:grid-cols-2">
                      <Field name="preset-ss-port" label="端口" type="number" required value={String(ss.port)} onChange={v => patchPreset('shadowsocks_2022', { port: Math.max(1, Number(v) || 8388) })} />
                      <div className="field">
                        <Label htmlFor="preset-ss-method">加密方式</Label>
                        <Select
                          id="preset-ss-method"
                          className="w-full"
                          value={ss.method ?? '2022-blake3-aes-128-gcm'}
                          onChange={val => patchPreset('shadowsocks_2022', { method: val })}
                          options={[
                            { value: '2022-blake3-aes-128-gcm', label: '2022-blake3-aes-128-gcm' },
                            { value: '2022-blake3-aes-256-gcm', label: '2022-blake3-aes-256-gcm' },
                          ]}
                        />
                      </div>
                    </div>}
                  </div>
                })()}
                {(() => {
                  const ssl = presets.find(p => p.protocol === 'shadowsocks_legacy')
                  return <div className="rounded-lg border p-3 space-y-2.5">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!ssl} onCheckedChange={v => togglePreset('shadowsocks_legacy', v === true)} />Shadowsocks 经典 (TCP+UDP)</label>
                    {ssl && <div className="grid items-start gap-2 sm:grid-cols-2">
                      <Field name="preset-ssl-port" label="端口" type="number" required value={String(ssl.port)} onChange={v => patchPreset('shadowsocks_legacy', { port: Math.max(1, Number(v) || 8389) })} />
                      <div className="field">
                        <Label htmlFor="preset-ssl-method">加密方式</Label>
                        <Select
                          id="preset-ssl-method"
                          className="w-full"
                          value={ssl.method ?? 'aes-256-gcm'}
                          onChange={val => patchPreset('shadowsocks_legacy', { method: val })}
                          options={[
                            { value: 'aes-256-gcm', label: 'aes-256-gcm' },
                            { value: 'aes-128-gcm', label: 'aes-128-gcm' },
                            { value: 'chacha20-ietf-poly1305', label: 'chacha20-ietf-poly1305' },
                          ]}
                        />
                      </div>
                    </div>}
                  </div>
                })()}
                {(() => {
                  const stls = presets.find(p => p.protocol === 'shadowtls')
                  return <div className="rounded-lg border p-3 space-y-2.5">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!stls} onCheckedChange={v => togglePreset('shadowtls', v === true)} />ShadowTLS v3 (TCP)</label>
                    {stls && <div className="grid items-start gap-2 sm:grid-cols-2">
                      <Field name="preset-stls-port" label="端口" type="number" required value={String(stls.port)} onChange={v => patchPreset('shadowtls', { port: Math.max(1, Number(v) || 12443) })} />
                      <Field name="preset-stls-sni" label="握手伪装域名" required value={stls.handshake_server ?? 'www.microsoft.com'} onChange={v => patchPreset('shadowtls', { handshake_server: v })} placeholder="www.microsoft.com" />
                    </div>}
                  </div>
                })()}
              </div>

              <div className="text-xs font-medium text-muted-foreground pt-1">共享 VPS TLS 证书协议</div>
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                {([
                  ['vless_tls', 'VLESS + TLS (WS/gRPC)', 2053],
                  ['tuic', 'TUIC v5 (UDP)', 4443],
                  ['hysteria2', 'Hysteria2 (UDP)', 8443],
                  ['trojan', 'Trojan (TCP)', 9443],
                  ['vmess', 'VMess + TLS (TCP)', 10443],
                  ['naive', 'NaiveProxy (HTTPS/2)', 11443],
                ] as const).map(([proto, title, defPort]) => {
                  const item = presets.find(p => p.protocol === proto)
                  return <div key={proto} className="rounded-lg border p-3 space-y-2">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!item} onCheckedChange={v => togglePreset(proto, v === true)} />{title}</label>
                    {item && <div className="space-y-2">
                      <Field name={`preset-${proto}-port`} label="端口" type="number" required value={String(item.port || defPort)} onChange={v => patchPreset(proto, { port: Math.max(1, Number(v) || defPort) })} />
                      {(proto === 'vless_tls' || proto === 'vmess' || proto === 'trojan') && (
                        <div className="field">
                          <Label>传输层</Label>
                          <Select
                            className="w-full"
                            value={item.transport_type || ''}
                            onChange={val => patchPreset(proto, { transport_type: val || undefined })}
                            options={[
                              { value: '', label: '原生 TCP' },
                              { value: 'ws', label: 'WebSocket (ws)' },
                              { value: 'grpc', label: 'gRPC' },
                              { value: 'httpupgrade', label: 'HTTPUpgrade' },
                              { value: 'http', label: 'HTTP/2' },
                            ]}
                          />
                        </div>
                      )}
                      {proto === 'hysteria2' && (
                        <Field name="preset-hy2-obfs" label="Salamander 混淆密钥（可选）" value={item.obfs_password ?? ''} onChange={v => patchPreset('hysteria2', { obfs_password: v })} placeholder="留空不开启混淆" />
                      )}
                    </div>}
                  </div>
                })}
              </div>

              <div className="text-xs font-medium text-muted-foreground pt-1">中转与通用代理入口</div>
              <div className="grid gap-3 sm:grid-cols-2">
                {([
                  ['socks', 'SOCKS5 (TCP+UDP)', 1080],
                  ['mixed', 'Mixed HTTP/SOCKS (TCP+UDP)', 7890],
                ] as const).map(([proto, title, defPort]) => {
                  const item = presets.find(p => p.protocol === proto)
                  return <div key={proto} className="rounded-lg border p-3 space-y-2">
                    <label className="flex items-center gap-2 text-sm font-medium cursor-pointer"><Checkbox checked={!!item} onCheckedChange={v => togglePreset(proto, v === true)} />{title}</label>
                    {item && <Field name={`preset-${proto}-port`} label="端口" type="number" required value={String(item.port || defPort)} onChange={v => patchPreset(proto, { port: Math.max(1, Number(v) || defPort) })} />}
                  </div>
                })}
              </div>
              {presets.some(p => ['vless_reality', 'shadowsocks_2022', 'shadowsocks_legacy', 'shadowtls', 'socks', 'mixed'].includes(p.protocol)) && !firstTLS && (
                <div className="pt-1">
                  <Field name="enroll-preset-public-host" label="公网 IP 或域名（首启预设必填）" required value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com 或 203.0.113.10" />
                </div>
              )}
            </div>

              <label className="flex items-center gap-2 text-sm cursor-pointer pt-1"><Checkbox checked={!!firstTLS} disabled={tlsPresetsSelected} onCheckedChange={v => updateTLS(v === true ? { port: 443, tls_mode: 'acme', acme_email: '', certificate_path: '', key_path: '', mount_dir: true } : null)} />部署首个 AnyTLS 入口或配置共享 TLS 证书{tlsPresetsSelected && <span className="text-xs text-muted-foreground">（已由上方共享 TLS 预设启用）</span>}</label>
              {firstTLS && <fieldset className="grid items-start gap-4 rounded-xl border border-[var(--soft-border)] p-4 sm:grid-cols-2"><legend className="px-1 text-sm font-medium">TLS 证书配置</legend>
                <div className="sm:col-span-2 flex flex-wrap items-center justify-between gap-2">
                  <Segmented
                    size="small"
                    value={firstTLS.tls_mode === 'files' ? 'files' : 'acme'}
                    onChange={mode => updateTLS({ ...firstTLS, tls_mode: mode as 'acme' | 'files' })}
                    options={[
                      { label: 'sing-box 原生 ACME 自动签发（推荐）', value: 'acme' },
                      { label: '使用 VPS 已有证书文件', value: 'files' },
                    ]}
                  />
                </div>
                <Field name="enroll-anytls-host" label="对外域名" required value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com" />
                <Field name="enroll-anytls-port" label={tlsPresetsSelected ? 'AnyTLS 端口（填 0 表示仅启用其他 TLS 预设）' : 'AnyTLS 端口'} type="number" required={!tlsPresetsSelected} value={String(firstTLS.port)} onChange={v => updateTLS({ ...firstTLS, port: Number(v) || 0 })} />
                {(firstTLS.tls_mode ?? 'acme') === 'acme' ? (
                  <>
                    <Field name="enroll-acme-email" label="ACME 邮箱（可选）" value={firstTLS.acme_email ?? ''} onChange={v => updateTLS({ ...firstTLS, acme_email: v })} placeholder="ops@example.com" hint="请将域名解析到本 VPS 并放行 TCP 80/443，sing-box 将自动签发并续期 Let's Encrypt 证书。" />
                    <Field name="enroll-acme-dir" label="证书持久化目录（可选）" value={firstTLS.acme_data_dir ?? ''} onChange={v => updateTLS({ ...firstTLS, acme_data_dir: v })} placeholder="/etc/sing-box/acme" />
                  </>
                ) : (
                  <>
                    <Field name="enroll-anytls-cert" label="VPS 证书文件路径" required value={firstTLS.certificate_path ?? ''} onChange={v => updateTLS({ ...firstTLS, certificate_path: v })} placeholder="/etc/letsencrypt/live/hk.example.com/fullchain.pem" />
                    <Field name="enroll-anytls-key" label="VPS 私钥文件路径" required value={firstTLS.key_path ?? ''} onChange={v => updateTLS({ ...firstTLS, key_path: v })} placeholder="/etc/letsencrypt/live/hk.example.com/privkey.pem" />
                    <label className="flex items-center gap-2 text-sm sm:col-span-2 cursor-pointer"><Checkbox checked={!!firstTLS.mount_dir} onCheckedChange={v => updateTLS({ ...firstTLS, mount_dir: v === true })} />目录挂载（兼容 Certbot / acme.sh 自动续期）</label>
                  </>
                )}
              </fieldset>}
                  </div>
                ),
              },
              {
                key: 'advanced-settings',
                label: '网络与标识（高级，默认自动填充）',
                children: (
                  <div className="grid items-start gap-4 sm:grid-cols-2">
                    <Field name="enroll-id" label="节点 ID" value={draft.id} onChange={v => update('id', v)} placeholder="留空自动生成" />
                    <Field name="enroll-region" label="地区代码" value={draft.region} onChange={v => update('region', v)} placeholder="例如 hk / jp / us" />
                    <Field name="enroll-location" label="地区名称" value={draft.location} onChange={v => update('location', v)} placeholder="例如 香港 / 东京" />
                    {!firstTLS && !presets.some(p => ['vless_reality', 'shadowsocks_2022', 'shadowsocks_legacy', 'shadowtls', 'socks', 'mixed'].includes(p.protocol)) && <Field name="enroll-public-host" label="公网主域名或地址（可选）" value={draft.public_host} onChange={v => update('public_host', v)} placeholder="hk.example.com" />}
                    <Field name="enroll-public-ipv4" label="IPv4 地址 / 域名（可选）" value={draft.public_ipv4 ?? ''} onChange={v => update('public_ipv4', v)} placeholder="203.0.113.10" />
                    <Field name="enroll-public-ipv6" label="IPv6 地址 / 域名（可选）" value={draft.public_ipv6 ?? ''} onChange={v => update('public_ipv6', v)} placeholder="2001:db8::1" />
                    <div className="field"><Label>订阅地址模式</Label><FilterSelect label="选择订阅地址模式" value={draft.subscription_address_mode || 'dual_stack'} onChange={v => update('subscription_address_mode', v)} options={[...subscriptionAddressModeOptions]} /></div>
                    <Field name="enroll-interface" label="公网网卡（可选）" value={trafficInterface} onChange={v => { setTrafficInterface(v); setSubmitKey(generateIdempotencyKey()) }} placeholder="例如 ens3" hint="留空按协议入口统计流量" />
                    <Field name="enroll-config-dir" label="配置目录" value={draft.config_dir} onChange={v => update('config_dir', v)} />
                    <Field name="enroll-control-url" label="主控访问地址" value={resolvedControlUrl} onChange={v => { setControlUrlTouched(true); setControlUrl(v); setSubmitKey(generateIdempotencyKey()) }} />
                  </div>
                ),
              },
              {
                key: 'billing-settings',
                label: '月配额与续费提醒（可选）',
                children: (
                  <BillingEditor billing={billing} onChange={b => { setBilling(b); setSubmitKey(generateIdempotencyKey()) }} onErrorsChange={setBillingErrors} />
                ),
              },
            ]}
          />
          {(error || enrollMutation.error) && <p role="alert" className="field-error">{error || enrollMutation.error?.message}</p>}
          <div className="flex justify-end border-t border-[var(--soft-border)] pt-5"><Button type="primary" htmlType="submit" disabled={enrollMutation.isPending || onboarding.isPending}>{enrollMutation.isPending ? <LoaderCircle className="animate-spin" /> : <Sparkles />}生成部署命令</Button></div>
        </form>}
        {enrolled && <EnrollmentProgress enrolled={enrolled} onAdopt={(inspectionID, cfg) => {
          if (cfg) {
            setDraft({ ...cfg.draft, connection: { address: cfg.draft.connection.address, version: cfg.draft.connection.version } })
            setBilling(cfg.billing ?? defaultBilling)
            setVersion(cfg.version ?? 0)
          } else {
            setDraft(prev => ({ ...prev, id: enrolled.node_id }))
          }
          setMode('adopt'); setError(''); setConfirmed(false); setSubmitKey(generateIdempotencyKey()); setInspectionId(inspectionID); setJobId(inspectionID); setStep(inspectionID ? 2 : 1)
        }} />}

        <OnboardingHelp />
      </div>
    ) : (
      <>
        <div className="mb-6 flex flex-wrap items-center gap-3 text-sm" aria-label="接管步骤">
          {['连接主机', '检查与确认', '执行结果'].map((label, i) => <span key={label} className={`inline-flex items-center gap-2 ${step === i + 1 ? 'font-semibold text-foreground' : 'text-muted-foreground'}`}><span className="inline-flex size-7 items-center justify-center rounded-full border">{step > i + 1 ? <Check size={14} /> : i + 1}</span>{label}{i < 2 && <ChevronRight size={14} />}</span>)}
        </div>
        {step === 1 && <div className="space-y-5">
          <form className="panel p-6 flex flex-col gap-5" onSubmit={review}>
            <h2>控制通道与容器</h2>
            <div className="grid items-start gap-5 sm:grid-cols-2">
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
            <div className="flex justify-end border-t border-[var(--soft-border)] pt-5"><Button type="primary" htmlType="submit" disabled={submit.isPending}>{submit.isPending ? <LoaderCircle className="animate-spin" /> : <Search />}检查连接与容器</Button></div>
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
            <BillingEditor billing={billing} onChange={b => { setBilling(b); setSubmitKey(generateIdempotencyKey()) }} onErrorsChange={setBillingErrors} />
            <div className="notice"><p>{text(inspected.impact)}</p></div>
            <label htmlFor="confirm-adoption" className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id="confirm-adoption" checked={confirmed} onCheckedChange={value => setConfirmed(value === true)} className="mt-1" /><span>我确认接管此节点，并接受必要时的短暂重连。</span></label>
            {(error || submit.error) && <p role="alert" className="field-error">{error || submit.error?.message}</p>}
            <div className="flex justify-between gap-3"><Button htmlType="button" disabled={!!busy} onClick={() => { setStep(1); setConfirmed(false); setJobId(''); setSubmitKey(generateIdempotencyKey()) }}>返回修改</Button><Button type="primary" htmlType="submit" disabled={!!busy || !confirmed || inspected.can_adopt !== true}>{submit.isPending && <LoaderCircle className="animate-spin" />}{edit ? '确认更新绑定' : '确认添加节点'}</Button></div>
          </form>}
          {inspection.data?.state === 'failed' && <Button onClick={() => { setStep(1); setJobId(''); setSubmitKey(generateIdempotencyKey()) }}>返回修改连接</Button>}
        </div>}
        {step === 3 && <section className="panel p-6 space-y-5"><h2>{job.data?.state === 'completed' ? '节点已接入' : '应用节点配置'}</h2><JobState job={job.data} error={job.error ?? retry.error} retry={() => retry.mutate()} />{job.data?.state === 'completed' && <><p className="text-sm text-muted-foreground">节点绑定已保存，可进入详情查看实际采样和协议入口状态。</p><Link to="/nodes/$nodeId" params={{ nodeId: draft.id }} search={currentNodeSearch} className="entity-link">查看节点详情 <ChevronRight size={16} /></Link></>}{job.data?.state === 'failed' && <Button onClick={() => { setStep(1); setConfirmed(false); setJobId(''); setSubmitKey(generateIdempotencyKey()) }}>重新检查配置</Button>}</section>}
      </>
    )}
  </>
}
