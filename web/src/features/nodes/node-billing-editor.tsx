import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Checkbox, Collapse, DatePicker, Input as AntInput, Select, Switch, Tag } from 'antd'
import dayjs from 'dayjs'
import { Copy, Terminal, Wallet } from '@/shared/ui/icons'
import { api } from '@/api/client'
import { Button } from '@/shared/ui/button'
import { Input } from '@/shared/ui/input'
import { Label } from '@/shared/ui/label'
import { Textarea } from '@/shared/ui/textarea'
import { DataState } from '@/shared/ui/common'
import { StatusBadge } from '@/shared/ui/status'
import { copyText } from '@/shared/lib/format'
import { gibToQuotaBytes } from '@/shared/lib/quota'
import { nodeCheck } from '@/shared/lib/node-check'
import type { Billing, Job } from '@/shared/lib/node-draft'
import {
  billingToFormInputs,
  validateBillingInputs,
  type BillingFormInputs,
} from '@/shared/lib/node-edit-validation'

const MAX_INT64 = 9223372036854775807n

const defaultPopupContainer = (trigger: HTMLElement): HTMLElement =>
  (trigger.closest('.ant-drawer-body, .ant-modal-body, [data-slot="dialog-content"]') as HTMLElement | null) ?? document.body

export function Field({
  name,
  label,
  value,
  onChange,
  onBlur,
  required = false,
  hint,
  error,
  badge,
  placeholder,
  readOnly = false,
  type = 'text',
  inputClassName,
}: {
  name: string
  label: string
  value: string
  onChange: (value: string) => void
  onBlur?: () => void
  required?: boolean
  hint?: string
  error?: string
  badge?: string
  placeholder?: string
  readOnly?: boolean
  type?: string
  inputClassName?: string
}) {
  return (
    <div className="field min-w-0">
      <div className="flex flex-wrap items-center justify-between gap-1.5 min-w-0">
        <Label htmlFor={name} className="min-w-0">
          {label}
          {required && !readOnly && <span aria-hidden="true" className="text-destructive"> *</span>}
        </Label>
        {badge && <Tag className="m-0 shrink-0">{badge}</Tag>}
      </div>
      <Input
        id={name}
        type={type}
        value={value}
        onChange={e => onChange(e.target.value)}
        onBlur={onBlur}
        required={required && !readOnly}
        readOnly={readOnly}
        aria-invalid={error ? true : undefined}
        placeholder={placeholder}
        autoComplete="off"
        className={`${readOnly ? 'bg-muted/50 text-muted-foreground cursor-default' : ''}${inputClassName ? ` ${inputClassName}` : ''}`.trim()}
      />
      {error ? (
        <p role="alert" className="field-error">{error}</p>
      ) : (
        hint && <p className="text-xs text-muted-foreground leading-5 break-words">{hint}</p>
      )}
    </div>
  )
}

function ControlField({
  htmlFor,
  label,
  required,
  hint,
  error,
  badge,
  children,
}: {
  htmlFor?: string
  label: string
  required?: boolean
  hint?: string
  error?: string
  badge?: string
  children: ReactNode
}) {
  return (
    <div className="field min-w-0">
      <div className="flex flex-wrap items-center justify-between gap-1.5 min-w-0">
        <Label htmlFor={htmlFor} className="min-w-0">
          {label}
          {required && <span aria-hidden="true" className="text-destructive"> *</span>}
        </Label>
        {badge && <Tag className="m-0 shrink-0">{badge}</Tag>}
      </div>
      <div className="min-w-0">{children}</div>
      {error ? (
        <p role="alert" className="field-error">{error}</p>
      ) : (
        hint && <p className="text-xs text-muted-foreground leading-5 break-words">{hint}</p>
      )}
    </div>
  )
}

const CYCLE_SHORT_LABEL: Record<string, string> = {
  monthly: '月付',
  quarterly: '季付',
  semiannual: '半年付',
  annual: '年付',
}

export function BillingEditor({
  billing,
  onChange,
  getPopupContainer = defaultPopupContainer,
  financeCollapsible = false,
  defaultFinanceOpen = false,
  showErrors = true,
  onErrorsChange,
}: {
  billing: Billing
  onChange: (next: Billing) => void
  getPopupContainer?: (trigger: HTMLElement) => HTMLElement
  financeCollapsible?: boolean
  defaultFinanceOpen?: boolean
  showErrors?: boolean
  onErrorsChange?: (errors: Record<string, string>) => void
}) {
  const [inputs, setInputs] = useState<BillingFormInputs>(() => billingToFormInputs(billing))
  const [financeOpen, setFinanceOpen] = useState<boolean>(defaultFinanceOpen)
  const errors = useMemo(() => validateBillingInputs(inputs), [inputs])

  useEffect(() => {
    onErrorsChange?.(errors)
  }, [errors, onErrorsChange])

  const hasFinanceError = Boolean(errors.monthly_cost || errors.renew_at || errors.renew_remind_days)
  const effectiveFinanceOpen = financeOpen || (showErrors && hasFinanceError)

  const patchInputs = (patch: Partial<BillingFormInputs>) => {
    setInputs(prev => ({ ...prev, ...patch }))
  }

  const timezoneOptions = useMemo(() => {
    const base = [
      { value: 'Asia/Singapore', label: 'Asia/Singapore (UTC+8)' },
      { value: 'UTC', label: 'UTC (标准协调时)' },
      { value: 'Asia/Tokyo', label: 'Asia/Tokyo (UTC+9)' },
      { value: 'America/Los_Angeles', label: 'America/Los_Angeles' },
      { value: 'Europe/London', label: 'Europe/London' },
    ]
    const cur = billing.cycle_timezone || 'Asia/Singapore'
    return base.some(o => o.value === cur) ? base : [{ value: cur, label: cur }, ...base]
  }, [billing.cycle_timezone])

  const hasCostOrRenew = (billing.monthly_cost ?? 0) > 0 || Boolean(billing.renew_at?.trim())
  const financeSummary = useMemo(() => {
    const parts: string[] = []
    if ((billing.monthly_cost ?? 0) > 0) {
      const cycle = CYCLE_SHORT_LABEL[billing.billing_cycle ?? 'monthly'] ?? '月付'
      parts.push(`${billing.monthly_cost} ${billing.currency ?? 'USD'} / ${cycle}`)
    }
    if (billing.renew_at?.trim()) {
      parts.push(`续费 ${billing.renew_at.trim()}`)
    }
    return parts.join(' · ')
  }, [billing.monthly_cost, billing.currency, billing.billing_cycle, billing.renew_at])

  const handleQuotaToggle = (enabled: boolean) => {
    if (!enabled) {
      patchInputs({ quotaEnabled: false, drainEnabled: false })
      onChange({ ...billing, quota_bytes: '0', auto_drain_percent: 0 })
      return
    }
    const nextGib = inputs.quotaGib.trim() && Number(inputs.quotaGib) > 0 ? inputs.quotaGib.trim() : '1024'
    patchInputs({ quotaEnabled: true, quotaGib: nextGib })
    try {
      const bytes = gibToQuotaBytes(nextGib)
      if (BigInt(bytes) > 0n && BigInt(bytes) <= MAX_INT64) {
        onChange({ ...billing, quota_bytes: bytes })
      }
    } catch { /* inline error will show */ }
  }

  const handleDrainToggle = (enabled: boolean) => {
    if (!enabled) {
      patchInputs({ drainEnabled: false })
      onChange({ ...billing, auto_drain_percent: 0 })
      return
    }
    const parsed = Number(inputs.autoDrainPercent.trim())
    const nextVal = Number.isInteger(parsed) && parsed >= 50 && parsed <= 100 ? String(parsed) : '95'
    patchInputs({ drainEnabled: true, autoDrainPercent: nextVal })
    onChange({ ...billing, auto_drain_percent: Number(nextVal) })
  }

  const errFor = (key: string) => (showErrors ? errors[key] : undefined)

  const financeBody = (
    <div className="space-y-3.5">
      <div className="grid grid-cols-1 @lg:grid-cols-2 @4xl:grid-cols-3 gap-x-4 gap-y-3.5">
        <ControlField
          htmlFor="billing-monthly-cost"
          label="周期费用金额"
          hint="填 0 关闭成本统计"
          error={errFor('monthly_cost')}
        >
          <AntInput
            id="billing-monthly-cost"
            type="number"
            min={0}
            max={1000000}
            step="any"
            status={errFor('monthly_cost') ? 'error' : undefined}
            value={inputs.monthlyCost}
            onChange={e => {
              const val = e.target.value
              patchInputs({ monthlyCost: val })
              if (val.trim() === '') {
                onChange({ ...billing, monthly_cost: 0 })
                return
              }
              const n = Number(val)
              if (Number.isFinite(n) && n >= 0 && n <= 1000000) {
                onChange({ ...billing, monthly_cost: Math.round(n * 100) / 100 })
              }
            }}
          />
        </ControlField>
        <ControlField htmlFor="billing-currency" label="币种">
          <Select
            id="billing-currency"
            aria-label="计费币种"
            className="w-full"
            value={billing.currency ?? 'USD'}
            getPopupContainer={getPopupContainer}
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
        </ControlField>
        <ControlField htmlFor="billing-cycle" label="付费周期" hint="用于折算月均成本与单价">
          <Select
            id="billing-cycle"
            aria-label="付费周期"
            className="w-full"
            value={billing.billing_cycle ?? 'monthly'}
            getPopupContainer={getPopupContainer}
            onChange={val => onChange({ ...billing, billing_cycle: val as Billing['billing_cycle'] })}
            options={[
              { value: 'monthly', label: '月付 (÷1)' },
              { value: 'quarterly', label: '季付 (÷3)' },
              { value: 'semiannual', label: '半年付 (÷6)' },
              { value: 'annual', label: '年付 (÷12)' },
            ]}
          />
        </ControlField>
        <ControlField
          htmlFor="billing-renew-at"
          label="下次续费日期"
          hint="留空关闭续费监控"
          error={errFor('renew_at')}
        >
          <DatePicker
            id="billing-renew-at"
            aria-label="下次续费日期"
            className="w-full"
            allowClear
            format="YYYY-MM-DD"
            placeholder="选择续费日期"
            status={errFor('renew_at') ? 'error' : undefined}
            value={inputs.renewAt && dayjs(inputs.renewAt, 'YYYY-MM-DD', true).isValid() ? dayjs(inputs.renewAt, 'YYYY-MM-DD') : null}
            getPopupContainer={getPopupContainer}
            onChange={d => {
              const next = d && d.isValid() ? d.format('YYYY-MM-DD') : ''
              patchInputs({ renewAt: next })
              onChange({ ...billing, renew_at: next })
            }}
          />
        </ControlField>
        <ControlField
          htmlFor="billing-renew-remind"
          label="提前提醒天数"
          hint="0–60 天，0 为关闭提醒"
          error={errFor('renew_remind_days')}
        >
          <AntInput
            id="billing-renew-remind"
            type="number"
            min={0}
            max={60}
            step={1}
            status={errFor('renew_remind_days') ? 'error' : undefined}
            value={inputs.renewRemindDays}
            onChange={e => {
              const val = e.target.value
              patchInputs({ renewRemindDays: val })
              if (val.trim() === '') {
                onChange({ ...billing, renew_remind_days: 0 })
                return
              }
              const n = Number(val)
              if (Number.isInteger(n) && n >= 0 && n <= 60) {
                onChange({ ...billing, renew_remind_days: n })
              }
            }}
          />
        </ControlField>
      </div>
      <Checkbox
        checked={billing.auto_renew ?? false}
        onChange={e => onChange({ ...billing, auto_renew: e.target.checked })}
      >
        <span className="text-xs text-muted-foreground">服务商已开启自动续费（仅展示倒计时，不发送人工到期告警）</span>
      </Checkbox>
    </div>
  )

  return (
    <div className="@container space-y-4">
      <div className="rounded-xl border border-[var(--soft-border)] bg-card p-4 space-y-3.5">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-foreground">月流量配额与超额熔断</h3>
            <p className="text-xs text-muted-foreground mt-0.5 leading-5">
              {inputs.quotaEnabled
                ? '按节点月账期累计统计流量，达预警阈值触发告警，可选超额自动熔断。'
                : '当前不限制月流量；开启后可配置月配额上限、重置日、计费口径与超额熔断。'}
            </p>
          </div>
          <Switch
            aria-label="开启月流量配额"
            checked={inputs.quotaEnabled}
            onChange={handleQuotaToggle}
          />
        </div>

        {inputs.quotaEnabled && (
          <div className="space-y-4 pt-3 border-t border-[var(--soft-border)]">
            <div className="grid grid-cols-1 @lg:grid-cols-2 @4xl:grid-cols-3 gap-x-4 gap-y-3.5">
              <ControlField
                htmlFor="billing-quota-gib"
                label="月流量配额 (GiB)"
                required
                hint="1024 GiB = 1 TiB，按整字节向下取整"
                error={errFor('quota_gib')}
              >
                <AntInput
                  id="billing-quota-gib"
                  type="number"
                  min={0}
                  step="any"
                  status={errFor('quota_gib') ? 'error' : undefined}
                  value={inputs.quotaGib}
                  onChange={e => {
                    const val = e.target.value
                    patchInputs({ quotaGib: val })
                    if (!val.trim()) return
                    try {
                      const bytes = gibToQuotaBytes(val)
                      if (BigInt(bytes) > 0n && BigInt(bytes) <= MAX_INT64) {
                        onChange({ ...billing, quota_bytes: bytes })
                      }
                    } catch { /* validation displays inline error */ }
                  }}
                />
              </ControlField>

              <ControlField
                htmlFor="billing-reset-day"
                label="每月重置日 (1-31)"
                required
                hint="小月及二月自动对齐月末"
                error={errFor('reset_day')}
              >
                <AntInput
                  id="billing-reset-day"
                  type="number"
                  min={1}
                  max={31}
                  step={1}
                  status={errFor('reset_day') ? 'error' : undefined}
                  value={inputs.resetDay}
                  onChange={e => {
                    const val = e.target.value
                    patchInputs({ resetDay: val })
                    const n = Number(val.trim())
                    if (val.trim() !== '' && Number.isInteger(n) && n >= 1 && n <= 31) {
                      onChange({ ...billing, reset_day: n })
                    }
                  }}
                />
              </ControlField>

              <ControlField htmlFor="billing-accounting-mode" label="计费方向" hint="按服务商实际计费口径选择">
                <Select
                  id="billing-accounting-mode"
                  aria-label="选择计费方向"
                  className="w-full"
                  value={billing.accounting_mode}
                  getPopupContainer={getPopupContainer}
                  onChange={val => onChange({ ...billing, accounting_mode: val as Billing['accounting_mode'] })}
                  options={[
                    { value: 'both', label: '双向合计（上传+下载）' },
                    { value: 'download_only', label: '仅计下载（节点出站）' },
                    { value: 'upload_only', label: '仅计上传（节点入站）' },
                    { value: 'max_direction', label: '单向取最大值' },
                  ]}
                />
              </ControlField>

              <ControlField
                htmlFor="billing-warn-percent"
                label="预警阈值 (%)"
                required
                hint="达到该比例时触发告警（1–100）"
                error={errFor('warn_percent')}
              >
                <AntInput
                  id="billing-warn-percent"
                  type="number"
                  min={1}
                  max={100}
                  step={1}
                  status={errFor('warn_percent') ? 'error' : undefined}
                  value={inputs.warnPercent}
                  onChange={e => {
                    const val = e.target.value
                    patchInputs({ warnPercent: val })
                    const n = Number(val.trim())
                    if (val.trim() !== '' && Number.isInteger(n) && n >= 1 && n <= 100) {
                      onChange({ ...billing, warn_percent: n })
                    }
                  }}
                />
              </ControlField>

              <ControlField
                htmlFor="billing-source"
                label="计费数据源"
                hint="代理入口仅计 sing-box；物理网卡含系统非代理流量"
              >
                <Select
                  id="billing-source"
                  aria-label="计费数据源"
                  className="w-full"
                  value={billing.source ?? 'inbounds'}
                  getPopupContainer={getPopupContainer}
                  onChange={val => onChange({ ...billing, source: val as Billing['source'] })}
                  options={[
                    { value: 'inbounds', label: '代理入口统计（sing-box）' },
                    { value: 'host_interface', label: '宿主机物理网卡（RX/TX）' },
                  ]}
                />
              </ControlField>

              <ControlField
                htmlFor="billing-timezone"
                label="结算周期时区"
                hint="决定每月重置日的零点切分时刻"
              >
                <Select
                  id="billing-timezone"
                  aria-label="结算周期时区"
                  className="w-full"
                  value={billing.cycle_timezone || 'Asia/Singapore'}
                  getPopupContainer={getPopupContainer}
                  onChange={val => onChange({ ...billing, cycle_timezone: val })}
                  options={timezoneOptions}
                />
              </ControlField>
            </div>

            <div className="rounded-lg bg-[var(--surface-well)] p-3.5 space-y-3">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-xs font-medium text-foreground">超额自动熔断（达标自动停用节点用户凭据）</div>
                  <p className="text-xs text-muted-foreground mt-0.5 leading-5">
                    触发后会下线该节点全部用户凭据并中断当前代理连接，新账期重置后自动恢复。
                  </p>
                </div>
                <Switch
                  aria-label="开启超额自动熔断"
                  size="small"
                  checked={inputs.drainEnabled}
                  onChange={handleDrainToggle}
                />
              </div>
              {inputs.drainEnabled && (
                <div className="max-w-xs">
                  <ControlField
                    htmlFor="billing-auto-drain"
                    label="熔断触发比例 (%)"
                    required
                    hint="仅允许填写 50 到 100 之间的整数"
                    error={errFor('auto_drain_percent')}
                  >
                    <AntInput
                      id="billing-auto-drain"
                      type="number"
                      min={50}
                      max={100}
                      step={1}
                      status={errFor('auto_drain_percent') ? 'error' : undefined}
                      value={inputs.autoDrainPercent}
                      onChange={e => {
                        const val = e.target.value
                        patchInputs({ autoDrainPercent: val })
                        const n = Number(val.trim())
                        if (val.trim() !== '' && Number.isInteger(n) && n >= 50 && n <= 100) {
                          onChange({ ...billing, auto_drain_percent: n })
                        }
                      }}
                    />
                  </ControlField>
                </div>
              )}
            </div>
          </div>
        )}
      </div>

      {financeCollapsible ? (
        <Collapse
          size="small"
          activeKey={effectiveFinanceOpen ? ['finance'] : []}
          onChange={keys => setFinanceOpen(Array.isArray(keys) ? keys.includes('finance') : keys === 'finance')}
          items={[{
            key: 'finance',
            label: (
              <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 w-full pr-1 min-w-0">
                <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground min-w-0">
                  <Wallet size={14} className="shrink-0" />
                  <span>VPS 费用与续费到期提醒（可选）</span>
                </span>
                {hasCostOrRenew ? (
                  <Tag color="blue" className="m-0 max-w-full truncate">{financeSummary}</Tag>
                ) : (
                  <span className="text-xs text-muted-foreground">未配置</span>
                )}
              </div>
            ),
            children: (
              <div className="space-y-3">
                <p className="text-xs text-muted-foreground leading-5">
                  用于全局总览月度成本与每 GiB 单价统计，以及到期前自动告警与 Telegram 续费提醒。
                </p>
                {financeBody}
              </div>
            ),
          }]}
        />
      ) : (
        <div className="rounded-xl border border-[var(--soft-border)] bg-card p-4 space-y-3">
          <div>
            <h3 className="text-sm font-semibold text-foreground">VPS 费用与续费到期提醒（可选）</h3>
            <p className="text-xs text-muted-foreground mt-0.5 leading-5">
              用于全局总览月度成本与每 GiB 单价统计，以及到期前自动告警与 Telegram 续费提醒。
            </p>
          </div>
          {financeBody}
        </div>
      )}
    </div>
  )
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
  return <div className={`notice ${job.state === 'failed' ? 'notice-warning' : ''}`} role={job.state === 'failed' ? 'alert' : 'status'}><div><div className="flex items-center gap-2"><StatusBadge status={job.state} /><span className="text-sm">{job.state === 'running' ? '正在与节点 Agent 通信，请稍候…' : job.state === 'queued' ? '任务已保存，等待执行' : job.message}</span></div>{job.error_code && <p className="text-xs mt-2">{job.error_code === 'NODE_UNREACHABLE' ? '节点 Agent 尚未连接主控，请确认节点容器正在运行、网络可连通主控且访问控制已放行后再试。' : job.error_code === 'INSPECTION_CHANGED' || job.error_code === 'INSPECTION_EXPIRED' ? '节点配置已变化。返回上一步重新检查，再确认新的结果。' : '可修正节点配置后重试原任务，或返回上一步重新检查。'}</p>}</div>{job.state === 'failed' && retry && <Button variant="outline" onClick={retry}>重试原任务</Button>}</div>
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
