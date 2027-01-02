import { Button as AntButton, InputNumber, Space } from 'antd'
import { CalendarClock, Gauge, RefreshCw } from '@/shared/ui/icons'
import { Label } from '@/shared/ui/label'
import { formatDateTimeLocalInput, parseDateTimeLocalInput } from '@/shared/lib/timezone'

export { DateTimeField } from '@/shared/ui/date-time-field'

const EXPIRY_PRESETS = [
  { label: '+7天', days: 7 },
  { label: '+30天', days: 30 },
  { label: '+90天', days: 90 },
  { label: '+1年', days: 365 },
] as const

const QUOTA_PRESETS = [
  { label: '50 GiB', gib: '50' },
  { label: '100 GiB', gib: '100' },
  { label: '500 GiB', gib: '500' },
  { label: '1 TiB', gib: '1024' },
  { label: '不限', gib: '0' },
] as const

const RESET_DAY_PRESETS = [
  { label: '关闭', day: 0 },
  { label: '每月 1 日', day: 1 },
  { label: '每月 15 日', day: 15 },
] as const

function addDaysToLocalInput(currentLocal: string, days: number): string {
  const parsed = currentLocal ? parseDateTimeLocalInput(currentLocal) : null
  const currentMs = parsed ? Date.parse(parsed) : Number.NaN
  const baseMs = Number.isFinite(currentMs) && currentMs > Date.now() ? currentMs : Date.now()
  return formatDateTimeLocalInput(new Date(baseMs + days * 86_400_000).toISOString())
}

export function ExpiryQuickChips({ value, onChange, disabled = false }: {
  value: string
  onChange: (nextLocal: string) => void
  disabled?: boolean
}) {
  return <Space size={[6, 6]} wrap className="mt-1.5" aria-label="常用续期档位">
    <CalendarClock size={13} className="text-muted-foreground" aria-hidden />
    {EXPIRY_PRESETS.map(p => (
      <AntButton key={p.label} size="small" disabled={disabled} onClick={() => onChange(addDaysToLocalInput(value, p.days))}>
        {p.label}
      </AntButton>
    ))}
    <AntButton size="small" type={value === '' ? 'primary' : 'default'} ghost={value === ''} disabled={disabled} onClick={() => onChange('')}>
      永久
    </AntButton>
  </Space>
}

export function QuotaQuickChips({ value, onChange, disabled = false }: {
  value: string
  onChange: (nextGib: string) => void
  disabled?: boolean
}) {
  return <Space size={[6, 6]} wrap className="mt-1.5" aria-label="常用配额档位">
    <Gauge size={13} className="text-muted-foreground" aria-hidden />
    {QUOTA_PRESETS.map(p => {
      const active = value.trim() === p.gib
      return <AntButton key={p.label} size="small" type={active ? 'primary' : 'default'} ghost={active} disabled={disabled} onClick={() => onChange(p.gib)}>
        {p.label}
      </AntButton>
    })}
  </Space>
}

export function QuotaResetDayField({ id, value, onChange, disabled = false }: {
  id: string
  value: number
  onChange: (nextDay: number) => void
  disabled?: boolean
}) {
  const safeVal = Number.isFinite(value) ? Math.max(0, Math.min(31, Math.trunc(value))) : 0
  return <div className="field">
    <Label htmlFor={id}>
      每月流量自动重置日 <span className="font-normal text-muted-foreground">0 = 关闭，1–31 按 UTC+8 每月清零</span>
    </Label>
    <div className="flex flex-wrap items-center gap-2">
      <InputNumber
        id={id}
        min={0}
        max={31}
        precision={0}
        disabled={disabled}
        value={safeVal}
        suffix={safeVal > 0 ? '日' : ''}
        style={{ width: 112 }}
        onChange={next => onChange(typeof next === 'number' && Number.isFinite(next) ? Math.max(0, Math.min(31, Math.trunc(next))) : 0)}
      />
      <Space size={[6, 6]} wrap>
        <RefreshCw size={13} className="text-muted-foreground" aria-hidden />
        {RESET_DAY_PRESETS.map(p => {
          const active = safeVal === p.day
          return <AntButton key={p.label} size="small" type={active ? 'primary' : 'default'} ghost={active} disabled={disabled} onClick={() => onChange(p.day)}>
            {p.label}
          </AntButton>
        })}
      </Space>
    </div>
    <p className="text-xs text-muted-foreground">开启后到重置日会自动清零已用流量，因超额自动禁用的账号会同步恢复启用。</p>
  </div>
}
