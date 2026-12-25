import { useEffect, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { ArrowLeft, Check, ChevronRight, Copy, LoaderCircle, PauseCircle, PlayCircle, Plus, Search, Server, Sparkles, Terminal, RefreshCw, Pencil, Trash2, Users, ArrowLeftRight } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DataState, FilterSelect, KeyValue, PageHeader } from './common'
import { StatusBadge } from './status'
import { RestartNodeButton } from './node-tasks'
import { copyText, formatTime } from '@/lib/format'
import { gibToQuotaBytes, quotaBytesToGib } from '@/lib/quota'
import { nodeCheck } from '@/lib/node-check'
import { nodeListSearch } from '@/lib/node-view'

type Draft = Schema['NodeDraft']
type BootstrapTLS = NonNullable<Schema['NodeEnrollInput']['anytls']>
type BootstrapPreset = Schema['BootstrapInboundPreset']
type PresetKey = BootstrapPreset['protocol']
type Billing = Schema['NodeBilling']
type Job = Schema['NodeJob']
type NodeIntent = { kind: 'edit' | 'lifecycle' | 'delete'; enabled: boolean; version: number; name: string }
type RecordValue = Record<string, unknown>

const asRecord = (v: unknown): RecordValue => v && typeof v === 'object' ? v as RecordValue : {}
const text = (v: unknown) => typeof v === 'string' || typeof v === 'number' ? String(v) : ''
const emptyDraft = (): Draft => ({
  id: '',
  name: '',
  region: 'unassigned',
  location: '待设置',
  group_id: 'grp_unassigned',
  group_name: '待分配',
  connection: { address: '', version: '1.14.4-sbctl.3' },
  container: '',
  config_dir: '/etc/sing-box',
  public_host: '',
  public_ipv4: '',
  public_ipv6: '',
  subscription_address_mode: 'dual_stack',
  server_name: '',
})
const subscriptionAddressModeOptions = [
  { value: 'dual_stack', label: '双栈主域名（默认，单条节点）' },
  { value: 'split_v4_v6', label: 'IPv4 / IPv6 拆条（复用凭据）' },
  { value: 'ipv4_only', label: '仅 IPv4 接入' },
  { value: 'ipv6_only', label: '仅 IPv6 接入' },
] as const
const defaultBilling = (): Billing => ({
  quota_bytes: '0',
  reset_day: 1,
  accounting_mode: 'both',
  warn_percent: 80,
  source: 'inbounds',
  cycle_timezone: 'Asia/Singapore',
  auto_drain_percent: 0,
})

function useNodeJob(id: string) {
  return useQuery({
    queryKey: ['node-job', id],
    queryFn: ({ signal }) => api.nodeJob(id, signal),
    enabled: !!id,
    refetchInterval: query => ['queued', 'running'].includes(query.state.data?.state ?? '') ? 1000 : false,
  })
}

function Field({ name, label, value, onChange, onBlur, required = false, hint, placeholder, readOnly = false, type = 'text' }: { name: string; label: string; value: string; onChange: (value: string) => void; onBlur?: () => void; required?: boolean; hint?: string; placeholder?: string; readOnly?: boolean; type?: string }) {
  return <div className="field"><Label htmlFor={name}>{label}{required && <span aria-hidden="true" className="text-destructive"> *</span>}</Label><Input id={name} type={type} value={value} onChange={e => onChange(e.target.value)} onBlur={onBlur} required={required} readOnly={readOnly} placeholder={placeholder} autoComplete="off" />{hint && <p className="text-xs text-muted-foreground leading-5">{hint}</p>}</div>
}

function BillingEditor({ billing, onChange }: { billing: Billing; onChange: (next: Billing) => void }) {
  const [gibInput, setGibInput] = useState(() => quotaBytesToGib(billing.quota_bytes))
  const [warnInput, setWarnInput] = useState(() => String(billing.warn_percent))
  const [drainInput, setDrainInput] = useState(() => String(billing.auto_drain_percent ?? 0))
  const [resetInput, setResetInput] = useState(() => String(billing.reset_day))
  return <div className="space-y-4 rounded-xl border p-4">
    <div>
      <h3 className="text-sm font-medium">代理入口月配额（可选）</h3>
      <p className="text-xs text-muted-foreground mt-1">按 sing-box 入口累计字节计算用量，达到阈值时提醒。填 0 可关闭配额提醒。</p>
    </div>
    <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
      <div className="field">
        <Label htmlFor="billing-quota-gib">代理入口月配额 (GiB)</Label>
        <Input id="billing-quota-gib" type="number" min="0" step="any" required value={gibInput}
          onChange={event => {
            const input = event.currentTarget
            setGibInput(input.value)
            input.setCustomValidity('')
            if (!input.value) return
            try {
              const bytes = gibToQuotaBytes(input.value)
              if (BigInt(bytes) > 9223372036854775807n) throw new Error('月配额超出节点计数范围。')
              onChange({ ...billing, quota_bytes: bytes })
            } catch (error) {
              input.setCustomValidity(error instanceof Error ? error.message : '月配额无效。')
            }
          }} />
        <p className="text-xs text-muted-foreground">1024 GiB = 1 TiB，按整字节向下取整。输入 0 关闭提醒。</p>
      </div>
      <Field
        name="billing-reset-day"
        label="每月重置日 (1-31)"
        type="number"
        value={resetInput}
        onChange={val => {
          setResetInput(val)
          const parsed = Math.trunc(Number(val))
          if (val.trim() !== '' && Number.isFinite(parsed)) {
            onChange({ ...billing, reset_day: Math.min(31, Math.max(1, parsed)) })
          }
        }}
        onBlur={() => setResetInput(String(billing.reset_day))}
        hint="大小月与二月自动对齐月末"
      />
      <div className="field">
        <Label>计费方向</Label>
        <FilterSelect
          label="选择计费方向"
          value={billing.accounting_mode}
          onChange={val => onChange({ ...billing, accounting_mode: val as Billing['accounting_mode'] })}
          options={[
            { value: 'both', label: '双向合计（上传+下载）' },
            { value: 'download_only', label: '仅计下载（节点出站）' },
            { value: 'upload_only', label: '仅计上传（节点入站）' },
            { value: 'max_direction', label: '单向取最大值' },
          ]}
        />
      </div>
      <Field
        name="billing-warn-percent"
        label="预警阈值 (%)"
        type="number"
        value={warnInput}
        onChange={val => {
          setWarnInput(val)
          const parsed = Math.trunc(Number(val))
          if (val.trim() !== '' && Number.isFinite(parsed)) {
            onChange({ ...billing, warn_percent: Math.min(100, Math.max(1, parsed)) })
          }
        }}
        onBlur={() => setWarnInput(String(billing.warn_percent))}
        hint="达到百分比时触发告警"
      />
    </div>
    <div className="grid gap-4 sm:grid-cols-3 pt-2 border-t">
      <div className="field">
        <Label>计费数据源</Label>
        <FilterSelect
          label="计费数据源"
          value={billing.source ?? 'inbounds'}
          onChange={val => onChange({ ...billing, source: val as Billing['source'] })}
          options={[
            { value: 'inbounds', label: '代理入口统计（sing-box）' },
            { value: 'host_interface', label: '宿主机物理网卡（RX/TX）' },
          ]}
        />
      </div>
      <div className="field">
        <Label>结算周期时区</Label>
        <FilterSelect
          label="结算周期时区"
          value={billing.cycle_timezone || 'Asia/Singapore'}
          onChange={val => onChange({ ...billing, cycle_timezone: val })}
          options={(() => {
            const base = [
              { value: 'Asia/Singapore', label: 'Asia/Singapore (UTC+8)' },
              { value: 'UTC', label: 'UTC (标准协调时)' },
              { value: 'Asia/Tokyo', label: 'Asia/Tokyo (UTC+9)' },
              { value: 'America/Los_Angeles', label: 'America/Los_Angeles' },
              { value: 'Europe/London', label: 'Europe/London' },
            ]
            const cur = billing.cycle_timezone || 'Asia/Singapore'
            return base.some(o => o.value === cur) ? base : [{ value: cur, label: cur }, ...base]
          })()}
        />
      </div>
      <Field
        name="billing-auto-drain"
        label="超额自动熔断阈值 (%)"
        type="number"
        value={drainInput}
        onChange={val => {
          setDrainInput(val)
          const n = Math.trunc(Number(val))
          if (val.trim() !== '' && Number.isFinite(n)) {
            onChange({ ...billing, auto_drain_percent: n <= 0 ? 0 : Math.min(100, Math.max(50, n)) })
          }
        }}
        onBlur={() => setDrainInput(String(billing.auto_drain_percent ?? 0))}
        hint="0 关闭；设 50~100 时达标自动排空凭据，新周期自动恢复"
      />
    </div>
  </div>
}

function JobState({ job, error, retry }: { job?: Job; error?: Error | null; retry?: () => void }) {
  if (error) return <p role="alert" className="field-error">{error.message}</p>
  if (!job) return null
  if (job.kind === 'check' && job.state === 'completed') {
    const { attention, note } = nodeCheck(job.result)
    return <div className={`notice ${attention ? 'notice-warning' : ''}`} role={attention ? 'alert' : 'status'}>
      <StatusBadge status={attention ? '需处理' : 'completed'} /><p>{note}</p>
    </div>
  }
  return <div className={`notice ${job.state === 'failed' ? 'notice-warning' : ''}`} role={job.state === 'failed' ? 'alert' : 'status'}><div><div className="flex items-center gap-2"><StatusBadge status={job.state} /><span className="text-sm">{job.state === 'running' ? '正在经内嵌控制通道与节点通信，请稍候…' : job.state === 'queued' ? '任务已保存，等待执行' : job.message}</span></div>{job.error_code && <p className="text-xs mt-2">{job.error_code === 'NODE_UNREACHABLE' ? '节点自研 sing-box 容器尚未连接主控：可先切换到“单容器快速登记”生成 compose.yaml 启动容器，确认 Tailscale 连通后再试。' : job.error_code === 'INSPECTION_CHANGED' || job.error_code === 'INSPECTION_EXPIRED' ? '节点配置已变化。返回上一步重新检查，再确认新的结果。' : '可修正节点配置后重试原任务，或返回上一步重新检查。'}</p>}</div>{job.state === 'failed' && retry && <Button variant="outline" onClick={retry}>重试原任务</Button>}</div>
}

function OnboardingHelp() {
  const [open, setOpen] = useState(false)
  const query = useQuery({ queryKey: ['node-onboarding'], queryFn: ({ signal }) => api.nodeOnboarding(signal), enabled: open })
  return <details className="panel p-5" open={open} onToggle={e => setOpen(e.currentTarget.open)}><summary className="cursor-pointer text-sm font-medium flex items-center gap-2"><Terminal size={16} />部署步骤说明</summary>{open && <div className="mt-5 space-y-3">{query.isPending || query.error ? <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} /> : <><ol className="list-decimal pl-5 space-y-2 text-sm text-muted-foreground">{query.data.instructions.map(item => <li key={item}>{item}</li>)}</ol><p className="text-xs text-muted-foreground">无需配置 SSH 或安装额外 Agent，单个 sing-box 容器自动完成配置同步与流量统计。</p></>}</div>}</details>
}

function suggestedID(address: string) {
  return address.trim() ? 'node_' + address.trim().toLowerCase().replace(/[^a-z0-9]/g, '_') : ''
}

function InstallCommand({ command }: { command: string }) {
  const [copyState, setCopyState] = useState('')
  const copy = async () => {
    setCopyState(await copyText(command) ? '已复制' : '请在下方文本框全选复制。')
  }
  return <div className="space-y-2"><Button type="button" variant="outline" onClick={() => { void copy() }}><Copy size={14} />复制部署命令</Button><span role="status" className="ml-2 text-xs">{copyState}</span><details open={copyState.startsWith('请') || undefined}><summary className="cursor-pointer text-sm">查看部署命令</summary><Textarea aria-label="部署命令" readOnly value={command} rows={8} className="font-mono text-xs" /></details></div>
}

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
    <details><summary className="cursor-pointer text-sm">查看 compose.yaml</summary><Textarea aria-label="compose.yaml" readOnly value={enrolled.compose_yaml} rows={10} className="font-mono text-xs" /></details>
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
          <details><summary className="cursor-pointer text-sm font-medium">高级设置</summary><div className="mt-4 grid gap-5 sm:grid-cols-2">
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
          </div><div className="mt-4"><BillingEditor billing={billing} onChange={b => { setBilling(b); setSubmitKey(crypto.randomUUID()) }} /></div></details>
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

export function NodeManagementPanel({ nodeId, node: propNode }: { nodeId: string; node?: Schema['Node'] }) {
  const search = useSearch({ strict: false })
  const listSearch = nodeListSearch(search)
  const client = useQueryClient(), navigate = useNavigate(), config = useQuery({ queryKey: ['node-config', nodeId], queryFn: ({ signal }) => api.nodeConfig(nodeId, signal) })
  const nodeQuery = useQuery({ queryKey: ['node', nodeId], queryFn: ({ signal }) => api.node(nodeId, signal), enabled: !propNode })
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal) })
  const nodeGroups = (groupsQuery.data ?? []).filter(g => g.node_ids.includes(nodeId))
  const multiGroup = nodeGroups.length > 1
  const currentNode = propNode ?? nodeQuery.data
  const enabled = currentNode?.enabled ?? true
  const [intent, setIntent] = useState<NodeIntent | null>(null)
  const [jobId, setJobId] = useState(''), [draft, setDraft] = useState<Draft | null>(null), [billing, setBilling] = useState<Billing>(defaultBilling)
  const [metadataKey, setMetadataKey] = useState(() => crypto.randomUUID()), [agentRegistration, setAgentRegistration] = useState<Schema['AgentRegistration'] | null>(null)
  const [reconcileOpen, setReconcileOpen] = useState(false), [reconcileReason, setReconcileReason] = useState(''), [reconcileKey, setReconcileKey] = useState(() => crypto.randomUUID()), [reconcileNotice, setReconcileNotice] = useState<Schema['GrantReconcileResult'] | null>(null)
  const [routesOpen, setRoutesOpen] = useState(false), [routeDrafts, setRouteDrafts] = useState<Schema['NodeRouteItem'][] | null>(null), [routesKey, setRoutesKey] = useState(() => crypto.randomUUID())
  // Saving replaces every override. Only a successful read for this opening may
  // seed a draft; neither an old cached response nor a failed read means [].
  const routesQuery = useQuery({
    queryKey: ['node-routes', nodeId],
    enabled: false,
    queryFn: async ({ signal }) => {
      const snapshot = await api.nodeRoutes(nodeId, signal)
      if (snapshot?.node_id !== nodeId || !Array.isArray(snapshot.routes)) throw new Error('路由回执与当前节点不符，请重新读取。')
      return snapshot
    },
  })
  const editRoutes = (next: Schema['NodeRouteItem'][]) => {
    setRouteDrafts(next)
    setRoutesKey(crypto.randomUUID())
  }
  const loadRoutes = async () => {
    setRouteDrafts(null)
    const snapshot = await routesQuery.refetch()
    if (snapshot.isSuccess && !snapshot.isFetching) editRoutes(snapshot.data.routes)
  }
  const [lifecycleReason, setLifecycleReason] = useState(''), [reconcileOnEnable, setReconcileOnEnable] = useState(true), [lifecycleKey, setLifecycleKey] = useState(() => crypto.randomUUID())
  const [deleteReason, setDeleteReason] = useState(''), [deleteConfirm, setDeleteConfirm] = useState(''), [forceOffline, setForceOffline] = useState(false), [deleteKey, setDeleteKey] = useState(() => crypto.randomUUID())
  const job = useNodeJob(jobId)
  const check = useMutation({ mutationFn: () => api.submitNodeJob({ kind: 'check', draft: config.data!.draft, inspection_id: '', expected_version: config.data!.version }, crypto.randomUUID()), onSuccess: r => { setJobId(r.job_id); void client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }) } })
  const save = useMutation({
    mutationFn: ({ version }: NodeIntent) => api.updateNodeMetadata(nodeId, { draft: draft!, version, billing }, metadataKey),
    onSuccess: async () => {
      setIntent(null)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        client.invalidateQueries({ queryKey: ['nodes'] }),
      ])
    },
  })
  const reconcile = useMutation({
    mutationFn: () => api.reconcileNodeGrants(nodeId, { reason: reconcileReason.trim() || undefined }, reconcileKey),
    onSuccess: async res => {
      setReconcileOpen(false)
      setReconcileNotice(res)
      await Promise.all(['node', 'nodes', 'users', 'operations', 'overview'].map(k => client.invalidateQueries({ queryKey: [k] })))
    },
  })
  const saveRoutes = useMutation({
    mutationFn: (routes: Schema['NodeRouteItem'][]) => api.saveNodeRoutes(nodeId, { routes }, routesKey),
    onSuccess: async () => {
      setRoutesOpen(false)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-routes', nodeId] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
      ])
    },
  })
  const toggleLifecycle = useMutation({
    mutationFn: ({ enabled, version }: NodeIntent) => enabled
      ? api.disableNode(nodeId, { version, reason: lifecycleReason.trim() || '管理员暂停节点维护' }, lifecycleKey)
      : api.enableNode(nodeId, { version, reason: lifecycleReason.trim() || '节点恢复上线启用', reconcile_grants: reconcileOnEnable }, lifecycleKey),
    onSuccess: async () => {
      setIntent(null)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        ...['nodes', 'users', 'operations', 'overview', 'alerts'].map(k => client.invalidateQueries({ queryKey: [k] })),
      ])
    },
  })
  const removeNode = useMutation({
    mutationFn: ({ version }: NodeIntent) => api.deleteNode(nodeId, { version, reason: deleteReason.trim() || '下线并移除节点', force_offline: forceOffline }, deleteKey),
    onSuccess: async () => {
      setIntent(null)
      client.removeQueries({ queryKey: ['node', nodeId], exact: true })
      client.removeQueries({ queryKey: ['node-config', nodeId], exact: true })
      await Promise.all(['nodes', 'groups', 'operations', 'overview', 'alerts'].map(k => client.invalidateQueries({ queryKey: [k] })))
      await navigate({ to: '/nodes', search: listSearch })
    },
  })
  const registerAgent = useMutation({ mutationFn: () => api.agentRegistration(nodeId, crypto.randomUUID()), onSuccess: result => setAgentRegistration(result) })
  useEffect(() => { if (job.data && ['completed', 'failed'].includes(job.data.state)) void client.invalidateQueries({ queryKey: ['node-config', nodeId] }) }, [job.data, client, nodeId])
  if (config.isPending || config.error) return <DataState loading={config.isPending} error={config.error} retry={() => config.refetch()} />
  const binding = asRecord(config.data.binding), last = asRecord(config.data.last_check), busy = check.isPending || ['queued', 'running'].includes(job.data?.state ?? '')

  // A refresh can arrive while an operator is confirming an action. Never
  // switch disable to enable, or stamp an old edit with the refreshed version.
  const begin = (kind: NodeIntent['kind']) => setIntent({ kind, enabled, version: config.data.version, name: config.data.draft.name })
  const stale = !!intent && (intent.enabled !== enabled || intent.version !== config.data.version)
  const staleNotice = stale && <p role="alert" className="field-error">节点状态或版本已变化，请取消后重新打开核对。</p>
  const cancel = () => {
    setIntent(null)
    if (stale) void client.invalidateQueries({ queryKey: ['node-config', nodeId] })
  }
  const pausing = intent?.enabled
  return <section className="panel p-5 sm:p-6 space-y-5" aria-label="sing-box 管理">
    <header className="flex flex-wrap items-start justify-between gap-3">
      <div><h2>sing-box 管理</h2><p className="mt-1 text-sm text-muted-foreground">维护节点绑定、月度配额和订阅路由。</p></div>
      <div className="flex flex-wrap gap-2" role="group" aria-label="节点与订阅设置">
        <Button variant="outline" onClick={() => { setDraft(config.data.draft); setBilling(config.data.billing); setMetadataKey(crypto.randomUUID()); save.reset(); begin('edit') }}><Pencil size={14} />编辑信息</Button>
        <Button variant="outline" onClick={() => { saveRoutes.reset(); setRoutesOpen(true); void loadRoutes() }}><ArrowLeftRight size={14} />订阅路由</Button>
        <Button onClick={() => navigate({ to: '/nodes/$nodeId/setup', params: { nodeId }, search: { ...listSearch, node_view: search.node_view } })}>更新绑定</Button>
      </div>
    </header>
    {!enabled && <div className="notice notice-warning" role="status"><p>该节点已暂停，不再分配给用户。如节点当前离线，旧密码将在重新上线后自动清理。</p></div>}
    <dl>
      <KeyValue label="容器名称">{text(binding.container) || '单容器（待首次绑定检查）'}</KeyValue>
      <KeyValue label="容器镜像"><code className="break-all">{text(binding.image) || '等待确认镜像'}</code></KeyValue>
      <KeyValue label="配置目录">{config.data.draft.config_dir}</KeyValue>
      <KeyValue label="节点组">{nodeGroups.length ? nodeGroups.map(g => g.name || g.id).join('、') : (config.data.draft.group_name || config.data.draft.group_id || '—')}</KeyValue>
      <KeyValue label="最近检查">{formatTime(config.data.checked_at)}{config.data.last_check && nodeCheck(config.data.last_check).attention && <span className="ml-2 text-warning">检查需处理</span>}</KeyValue>
    </dl>
    <section className="space-y-3 border-t pt-4" aria-labelledby="node-maintenance-actions">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h3 id="node-maintenance-actions">检查与维护</h3>
        <Link to="/nodes/$nodeId" params={{ nodeId }} search={{ ...listSearch, node_view: 'tasks' }} className="text-sm text-primary hover:underline">查看管理任务</Link>
      </header>
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" disabled={busy} onClick={() => check.mutate()}>{busy ? <LoaderCircle className="animate-spin" /> : <RefreshCw />}检查节点</Button>
        <Button variant="outline" disabled={!enabled || busy} onClick={() => { setReconcileReason(''); setReconcileKey(crypto.randomUUID()); reconcile.reset(); setReconcileOpen(true) }}><Users size={14} />同步分组授权</Button>
        <Button variant="outline" disabled={registerAgent.isPending} onClick={() => registerAgent.mutate()}>{registerAgent.isPending ? '正在生成…' : '重签容器注册码'}</Button>
        <RestartNodeButton config={config.data} />
      </div>
      {reconcileNotice && <div className="notice" role="status"><p>{reconcileNotice.reconciled_users > 0 ? <>已为 <strong>{reconcileNotice.reconciled_users}</strong> 位同分组活跃用户创建节点授权任务。<Link to="/operations" search={{}} className="underline ml-2">查看操作记录</Link></> : '本次未创建授权任务，请核对分组成员和可授权入口。'}</p></div>}
      {registerAgent.error && <p role="alert" className="field-error">{registerAgent.error.message}</p>}
      {agentRegistration && <div className="notice space-y-2"><p>单容器注册码有效期至 {formatTime(agentRegistration.expires_at, true)}</p>{agentRegistration.install_command ? <InstallCommand command={agentRegistration.install_command} /> : <code className="block break-all text-xs">{agentRegistration.registration_code}</code>}</div>}
      <JobState job={job.data} error={job.error ?? check.error} />
      {Array.isArray(last.checks) && <details key={job.data?.state === 'completed' ? jobId : 'saved'} open={job.data?.state === 'completed' || undefined}><summary className="cursor-pointer text-sm min-h-11 flex items-center">查看检查结果（{last.checks.length} 项）</summary><div className="space-y-2"><p className="text-xs text-muted-foreground">{formatTime(text(last.checked_at))}{text(last.template_hash) && ` · 配置 ${text(last.template_hash).slice(0, 12)}`}</p>{last.checks.map((v, i) => { const c = asRecord(v); return <div key={i} className="rounded-lg bg-muted p-3 text-sm"><strong>{c.status === 'not_applicable' ? '不适用' : c.status === 'not_run' ? '未执行' : c.ok ? '通过' : '需处理'} · {text(c.name)}</strong><p className="text-muted-foreground mt-1">{text(c.message)}</p></div> })}</div></details>}
    </section>
    <section className="space-y-3 border-t pt-4" aria-labelledby="node-lifecycle-actions">
      <div><h3 id="node-lifecycle-actions">节点停用与移除</h3><p className="mt-1 text-xs text-muted-foreground">暂停会从订阅中移除此节点；暂停后才可永久移除。</p></div>
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" disabled={busy} onClick={() => { setLifecycleReason(''); setReconcileOnEnable(true); setLifecycleKey(crypto.randomUUID()); toggleLifecycle.reset(); begin('lifecycle') }}>{enabled ? <PauseCircle size={14} /> : <PlayCircle size={14} />}{enabled ? '暂停节点' : '恢复启用'}</Button>
        {!enabled && <Button variant="outline" className="text-destructive" disabled={busy} onClick={() => { setDeleteReason(''); setDeleteConfirm(''); setForceOffline(false); setDeleteKey(crypto.randomUUID()); removeNode.reset(); begin('delete') }}><Trash2 size={14} />移除节点</Button>}
      </div>
    </section>
    <Dialog open={intent?.kind === 'edit'} onOpenChange={v => { if (!v && !save.isPending) cancel() }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader><DialogTitle>编辑节点信息与月度配额</DialogTitle><DialogDescription>调整节点标签、所属分组和代理入口月配额。</DialogDescription></DialogHeader>
        {draft && <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (intent?.kind === 'edit' && !stale && !save.isPending) save.mutate(intent) }}>
          <div className="grid gap-4 sm:grid-cols-2">
            {([['name', '节点名称'], ['region', '地区代码'], ['location', '位置'], ['group_id', '节点组 ID'], ['group_name', '节点组名称']] as const).map(([key, label]) => {
              const readOnly = multiGroup && (key === 'group_id' || key === 'group_name')
              return <Field key={key} name={`edit-${key}`} label={label} value={draft[key]} readOnly={readOnly} hint={readOnly && key === 'group_id' ? '该节点已归属多个分组，请在节点列表页「分组编排」中调整组成员关系' : undefined} onChange={value => { setDraft(d => d ? { ...d, [key]: value } : d); setMetadataKey(crypto.randomUUID()) }} required />
            })}
            <Field name="edit-management-address" label="节点管理 IP" value={draft.connection.address} hint="VPS 更换出口公网 IP 时可在此同步更新，并记得在主控 agent_allowed_cidrs 中放行新 IP。" onChange={value => { setDraft(d => d ? { ...d, connection: { ...d.connection, address: value } } : d); setMetadataKey(crypto.randomUUID()) }} required />
          </div>
          <div className="space-y-3 rounded-xl border p-4">
            <div>
              <h3 className="text-sm font-medium">公网地址与订阅双栈策略</h3>
              <p className="text-xs text-muted-foreground mt-1">支持同时维护主域名、IPv4 与 IPv6 地址；切换为 IPv4/IPv6 拆条或单栈接入时自动保留 TLS SNI，且复用同一用户凭据与流量统计。</p>
            </div>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field name="edit-public-host" label="公网主域名 / 地址" value={draft.public_host} placeholder="hk.example.com" hint="双栈模式默认使用的连接地址，也可作为 TLS 域名参考。" onChange={value => { setDraft(d => d ? { ...d, public_host: value } : d); setMetadataKey(crypto.randomUUID()) }} />
              <div className="field">
                <Label>订阅地址模式</Label>
                <FilterSelect
                  label="选择订阅地址模式"
                  value={draft.subscription_address_mode || 'dual_stack'}
                  onChange={value => { setDraft(d => d ? { ...d, subscription_address_mode: value as Draft['subscription_address_mode'] } : d); setMetadataKey(crypto.randomUUID()) }}
                  options={[...subscriptionAddressModeOptions]}
                />
                <p className="text-xs text-muted-foreground leading-5">中转覆盖（订阅路由）仍优先生效。</p>
              </div>
              <Field name="edit-public-ipv4" label="节点 IPv4 地址 / v4 域名" value={draft.public_ipv4 ?? ''} placeholder="203.0.113.10 或 v4.hk.example.com" onChange={value => { setDraft(d => d ? { ...d, public_ipv4: value } : d); setMetadataKey(crypto.randomUUID()) }} />
              <Field name="edit-public-ipv6" label="节点 IPv6 地址 / v6 域名" value={draft.public_ipv6 ?? ''} placeholder="2001:db8::1 或 v6.hk.example.com" onChange={value => { setDraft(d => d ? { ...d, public_ipv6: value } : d); setMetadataKey(crypto.randomUUID()) }} />
            </div>
          </div>
          <BillingEditor key={nodeId + String(intent?.version)} billing={billing} onChange={b => { setBilling(b); setMetadataKey(crypto.randomUUID()) }} />
          {staleNotice}
          {save.error && <p role="alert" className="field-error">{save.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={save.isPending} onClick={cancel}>取消</Button><Button type="submit" disabled={stale || save.isPending}>保存信息</Button></DialogFooter>
        </form>}
      </DialogContent>
    </Dialog>
    <Dialog open={reconcileOpen} onOpenChange={v => { if (!reconcile.isPending) setReconcileOpen(v) }}>
      <DialogContent>
        <DialogHeader><DialogTitle>同步分组用户授权？</DialogTitle><DialogDescription>为分组「{config.data.draft.group_name || config.data.draft.group_id}」中尚未获取此节点权限的活跃用户自动补发密码并更新订阅，不影响已有连接。</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); reconcile.mutate() }}>
          <Field name="reconcile-reason" label="备注（可选）" placeholder="默认：同步分组用户节点授权" value={reconcileReason} onChange={v => { setReconcileReason(v); setReconcileKey(crypto.randomUUID()) }} />
          {reconcile.error && <p role="alert" className="field-error">{reconcile.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={reconcile.isPending} onClick={() => setReconcileOpen(false)}>取消</Button><Button type="submit" disabled={reconcile.isPending}>{reconcile.isPending && <LoaderCircle className="animate-spin" />}确认同步</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
    <Dialog open={intent?.kind === 'lifecycle'} onOpenChange={v => { if (!v && !toggleLifecycle.isPending) cancel() }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{pausing ? `暂停节点「${intent?.name}」？` : `恢复启用「${intent?.name}」？`}</DialogTitle>
          <DialogDescription>{pausing ? '暂停后将从所有用户订阅中移除此节点，并清理该节点上的用户权限（离线节点在恢复后自动清理，历史流量保留）。' : '恢复后节点重新可用，可自动为同分组活跃用户补发权限。'}</DialogDescription>
        </DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (intent?.kind === 'lifecycle' && !stale && !toggleLifecycle.isPending) toggleLifecycle.mutate(intent) }}>
          <Field name="lifecycle-reason" label={pausing ? '暂停原因' : '恢复原因'} placeholder={pausing ? '可选，默认：管理员暂停节点维护' : '可选，默认：节点恢复上线启用'} value={lifecycleReason} onChange={v => { setLifecycleReason(v); setLifecycleKey(crypto.randomUUID()) }} />
          {!pausing && <label htmlFor="reconcile-on-enable" className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id="reconcile-on-enable" checked={reconcileOnEnable} onCheckedChange={v => { setReconcileOnEnable(v === true); setLifecycleKey(crypto.randomUUID()) }} className="mt-1" /><span>恢复后立即为同分组活跃用户同步授权</span></label>}
          {staleNotice}
          {toggleLifecycle.error && <p role="alert" className="field-error">{toggleLifecycle.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={toggleLifecycle.isPending} onClick={cancel}>取消</Button><Button type="submit" variant={pausing ? 'destructive' : 'default'} disabled={stale || toggleLifecycle.isPending}>{toggleLifecycle.isPending && <LoaderCircle className="animate-spin" />}{pausing ? '确认暂停节点' : '确认恢复启用'}</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
    <Dialog open={intent?.kind === 'delete'} onOpenChange={v => { if (!v && !removeNode.isPending) cancel() }}>
      <DialogContent>
        <DialogHeader><DialogTitle>移除已暂停节点「{intent?.name}」？</DialogTitle><DialogDescription>移除后无法恢复，将清理节点绑定与任务记录，历史流量与月账单保留。</DialogDescription></DialogHeader>
        <form className="space-y-4" onSubmit={e => { e.preventDefault(); if (intent?.kind === 'delete' && !stale && !removeNode.isPending && deleteConfirm === '删除') removeNode.mutate(intent) }}>
          <Field name="delete-reason" label="移除原因（可选）" placeholder="默认：下线并移除节点" value={deleteReason} onChange={v => { setDeleteReason(v); setDeleteKey(crypto.randomUUID()) }} />
          <Field name="delete-confirm" label="输入“删除”确认" required value={deleteConfirm} onChange={setDeleteConfirm} placeholder="删除" />
          <label htmlFor="force-offline-delete" className="flex items-start gap-3 text-sm leading-6 cursor-pointer"><Checkbox id="force-offline-delete" checked={forceOffline} onCheckedChange={v => { setForceOffline(v === true); setDeleteKey(crypto.randomUUID()) }} className="mt-1" /><span>VPS 已永久销毁，强制移除离线节点</span></label>
          {staleNotice}
          {removeNode.error && <p role="alert" className="field-error">{removeNode.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={removeNode.isPending} onClick={cancel}>取消</Button><Button type="submit" variant="destructive" disabled={stale || removeNode.isPending || deleteConfirm !== '删除'}>{removeNode.isPending && <LoaderCircle className="animate-spin" />}确认移除</Button></DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
    <Dialog open={routesOpen} onOpenChange={v => { if (!saveRoutes.isPending) setRoutesOpen(v) }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader><DialogTitle>订阅中转路由与标签覆盖</DialogTitle><DialogDescription>仅调整用户公开订阅里下发的显示名称、中转接入域名/IP 和端口，不修改 VPS 上的 sing-box 真实监听配置。</DialogDescription></DialogHeader>
        {routeDrafts === null || routesQuery.error ? <DataState loading={!routesQuery.error} error={routesQuery.error} retry={loadRoutes} /> : <form className="space-y-4" onSubmit={e => { e.preventDefault(); saveRoutes.mutate(routeDrafts) }}>
          <div className="space-y-3 max-h-80 overflow-y-auto pr-1">
            {routeDrafts.map((item, idx) => <div key={idx} className="rounded-lg border p-3 space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="w-52">
                  <FilterSelect
                    label="适用入口"
                    value={item.inbound_id}
                    onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, inbound_id: val } : r))}
                    options={[
                      { value: '*', label: '全部入口 (*)' },
                      ...(currentNode?.inbounds ?? []).filter(ib => ib.inbound_id).map(ib => ({ value: ib.inbound_id!, label: `${ib.tag} (${ib.protocol})` })),
                      ...(item.inbound_id !== '*' && !(currentNode?.inbounds ?? []).some(ib => ib.inbound_id === item.inbound_id) ? [{ value: item.inbound_id, label: item.inbound_id }] : []),
                    ]}
                  />
                </div>
                <Button type="button" variant="ghost" className="text-destructive" onClick={() => editRoutes(routeDrafts.filter((_, i) => i !== idx))}><Trash2 size={14} />删除</Button>
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <Field name={`route-label-${idx}`} label="自定义节点名" value={item.route_label} placeholder="如 香港IEPL-01" hint="最多 60 字，不能包含 , ; [ ] =" onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, route_label: val } : r))} />
                <Field name={`route-server-${idx}`} label="中转覆盖地址" value={item.server_override} placeholder="cdn.example.com" onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, server_override: val } : r))} />
                <Field name={`route-port-${idx}`} label="覆盖端口 (0 不改)" type="number" value={String(item.port_override)} onChange={val => { const p = Math.min(65535, Math.max(0, Math.trunc(Number(val) || 0))); editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, port_override: p } : r)) }} />
              </div>
            </div>)}
            {!routeDrafts.length && <p className="text-sm text-muted-foreground">当前未配置路由覆盖，公开订阅默认使用节点直连地址和 &lt;节点ID&gt;-&lt;协议&gt; 命名。</p>}
          </div>
          <Button type="button" variant="outline" onClick={() => editRoutes([...routeDrafts, { inbound_id: '*', route_label: '', server_override: '', port_override: 0 }])}><Plus size={14} />新增覆盖规则</Button>
          {saveRoutes.error && <p role="alert" className="field-error">{saveRoutes.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={saveRoutes.isPending} onClick={() => setRoutesOpen(false)}>取消</Button><Button type="submit" disabled={saveRoutes.isPending}>{saveRoutes.isPending ? '保存并更新订阅…' : '保存路由并刷新订阅'}</Button></DialogFooter>
        </form>}
      </DialogContent>
    </Dialog>
  </section>
}
