import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Checkbox, Collapse } from 'antd'
import { Copy, Terminal } from 'lucide-react'
import { api } from '@/api/client'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { DataState, FilterSelect } from './common'
import { StatusBadge } from './status'
import { copyText } from '@/lib/format'
import { gibToQuotaBytes, quotaBytesToGib } from '@/lib/quota'
import { nodeCheck } from '@/lib/node-check'
import type { Billing, Job } from '@/lib/node-draft'

export function Field({
  name,
  label,
  value,
  onChange,
  onBlur,
  required = false,
  hint,
  placeholder,
  readOnly = false,
  type = 'text',
}: {
  name: string
  label: string
  value: string
  onChange: (value: string) => void
  onBlur?: () => void
  required?: boolean
  hint?: string
  placeholder?: string
  readOnly?: boolean
  type?: string
}) {
  return (
    <div className="field">
      <Label htmlFor={name}>
        {label}
        {required && <span aria-hidden="true" className="text-destructive"> *</span>}
      </Label>
      <Input
        id={name}
        type={type}
        value={value}
        onChange={e => onChange(e.target.value)}
        onBlur={onBlur}
        required={required}
        readOnly={readOnly}
        placeholder={placeholder}
        autoComplete="off"
      />
      {hint && <p className="text-xs text-muted-foreground leading-5">{hint}</p>}
    </div>
  )
}

export function BillingEditor({ billing, onChange }: { billing: Billing; onChange: (next: Billing) => void }) {
  const [gibInput, setGibInput] = useState(() => quotaBytesToGib(billing.quota_bytes))
  const [warnInput, setWarnInput] = useState(() => String(billing.warn_percent))
  const [drainInput, setDrainInput] = useState(() => String(billing.auto_drain_percent ?? 0))
  const [resetInput, setResetInput] = useState(() => String(billing.reset_day))
  const [costInput, setCostInput] = useState(() => String(billing.monthly_cost ?? 0))
  const [remindInput, setRemindInput] = useState(() => String(billing.renew_remind_days ?? 7))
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
    <div className="space-y-3 pt-3 border-t">
      <div>
        <h4 className="text-xs font-semibold text-foreground">VPS 费用与续费到期提醒（可选）</h4>
        <p className="text-xs text-muted-foreground mt-0.5">用于全局总览成本与每 GiB 单价统计，以及到期前自动告警与 Telegram 续费提醒。</p>
      </div>
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-5">
        <Field
          name="billing-monthly-cost"
          label="周期费用金额"
          type="number"
          value={costInput}
          onChange={val => {
            setCostInput(val)
            const n = Number(val)
            if (val.trim() !== '' && Number.isFinite(n) && n >= 0) {
              onChange({ ...billing, monthly_cost: Math.min(1000000, Math.round(n * 100) / 100) })
            }
          }}
          onBlur={() => setCostInput(String(billing.monthly_cost ?? 0))}
          hint="填 0 关闭成本统计"
        />
        <div className="field">
          <Label>币种</Label>
          <FilterSelect
            label="计费币种"
            value={billing.currency ?? 'USD'}
            onChange={val => onChange({ ...billing, currency: val as Billing['currency'] })}
            options={[
              { value: 'USD', label: 'USD ($)' },
              { value: 'CNY', label: 'CNY (¥)' },
              { value: 'EUR', label: 'EUR (€)' },
              { value: 'HKD', label: 'HKD (HK$)' },
              { value: 'JPY', label: 'JPY (¥)' },
              { value: 'GBP', label: 'GBP (£)' },
            ]}
          />
        </div>
        <div className="field">
          <Label>付费周期</Label>
          <FilterSelect
            label="付费周期"
            value={billing.billing_cycle ?? 'monthly'}
            onChange={val => onChange({ ...billing, billing_cycle: val as Billing['billing_cycle'] })}
            options={[
              { value: 'monthly', label: '月付 (÷1)' },
              { value: 'quarterly', label: '季付 (÷3)' },
              { value: 'semiannual', label: '半年付 (÷6)' },
              { value: 'annual', label: '年付 (÷12)' },
            ]}
          />
        </div>
        <Field
          name="billing-renew-at"
          label="下次续费日期"
          type="date"
          value={billing.renew_at ?? ''}
          onChange={val => onChange({ ...billing, renew_at: val })}
          hint="留空关闭续费监控"
        />
        <Field
          name="billing-renew-remind"
          label="提前提醒天数"
          type="number"
          value={remindInput}
          onChange={val => {
            setRemindInput(val)
            const n = Math.trunc(Number(val))
            if (val.trim() !== '' && Number.isFinite(n)) {
              onChange({ ...billing, renew_remind_days: Math.min(60, Math.max(0, n)) })
            }
          }}
          onBlur={() => setRemindInput(String(billing.renew_remind_days ?? 7))}
          hint="默认提前 7 天，0 关闭"
        />
      </div>
      <Checkbox
        checked={billing.auto_renew ?? false}
        onChange={e => onChange({ ...billing, auto_renew: e.target.checked })}
      >
        <span className="text-xs text-muted-foreground">服务商已开启自动续费（仅展示倒计时，不触发人工到期告警）</span>
      </Checkbox>
    </div>
  </div>
}

export function JobState({ job, error, retry }: { job?: Job; error?: Error | null; retry?: () => void }) {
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

export function OnboardingHelp() {
  const [open, setOpen] = useState(false)
  const query = useQuery({ queryKey: ['node-onboarding'], queryFn: ({ signal }) => api.nodeOnboarding(signal), enabled: open })
  return (
    <Collapse
      activeKey={open ? ['onboarding-help'] : []}
      onChange={keys => setOpen(Array.isArray(keys) ? keys.includes('onboarding-help') : keys === 'onboarding-help')}
      items={[{
        key: 'onboarding-help',
        label: <span className="inline-flex items-center gap-2 text-sm font-medium"><Terminal size={16} />部署步骤说明</span>,
        children: (
          <div className="space-y-3">
            {query.isPending || query.error ? (
              <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
            ) : (
              <>
                <ol className="list-decimal pl-5 space-y-2 text-sm text-muted-foreground">
                  {query.data.instructions.map(item => <li key={item}>{item}</li>)}
                </ol>
                <p className="text-xs text-muted-foreground">无需配置 SSH 或安装额外 Agent，单个 sing-box 容器自动完成配置同步与流量统计。</p>
              </>
            )}
          </div>
        ),
      }]}
    />
  )
}

export function InstallCommand({ command }: { command: string }) {
  const [copyState, setCopyState] = useState('')
  const [expanded, setExpanded] = useState(false)
  const copy = async () => {
    const ok = await copyText(command)
    setCopyState(ok ? '已复制' : '请在下方文本框全选复制。')
    if (!ok) setExpanded(true)
  }
  return (
    <div className="space-y-2">
      <div>
        <Button type="button" variant="outline" onClick={() => { void copy() }}>
          <Copy size={14} />复制部署命令
        </Button>
        <span role="status" className="ml-2 text-xs">{copyState}</span>
      </div>
      <Collapse
        size="small"
        activeKey={expanded ? ['install-cmd'] : []}
        onChange={keys => setExpanded(Array.isArray(keys) ? keys.includes('install-cmd') : keys === 'install-cmd')}
        items={[{
          key: 'install-cmd',
          label: '查看部署命令',
          children: <Textarea aria-label="部署命令" readOnly value={command} rows={8} className="font-mono text-xs" />,
        }]}
      />
    </div>
  )
}
