import { DatePicker } from 'antd'
import dayjs, { type Dayjs } from 'dayjs'

const LOCAL_FORMAT = 'YYYY-MM-DDTHH:mm'
const DISPLAY_FORMAT = 'YYYY-MM-DD HH:mm'

export function DateTimeField({ id, value, onChange, disabled = false, placeholder = '选择日期时间（留空永久）', ariaLabel, minMs, maxMs }: {
  id?: string
  value: string
  onChange: (nextLocal: string) => void
  disabled?: boolean
  placeholder?: string
  ariaLabel?: string
  minMs?: number
  maxMs?: number
}) {
  const parsed = value ? dayjs(value.replace('T', ' '), DISPLAY_FORMAT) : null
  const safeValue = parsed?.isValid() ? parsed : null
  const disabledDate = (minMs !== undefined || maxMs !== undefined)
    ? (current: Dayjs) => {
      if (minMs !== undefined && current.endOf('day').valueOf() < minMs) return true
      if (maxMs !== undefined && current.startOf('day').valueOf() > maxMs) return true
      return false
    }
    : undefined
  return (
    <DatePicker
      id={id}
      aria-label={ariaLabel}
      showTime={{ format: 'HH:mm' }}
      format={DISPLAY_FORMAT}
      needConfirm={false}
      allowClear
      disabled={disabled}
      placeholder={placeholder}
      value={safeValue}
      disabledDate={disabledDate}
      className="w-full"
      getPopupContainer={trigger => (trigger.closest('[data-slot="dialog-content"]') as HTMLElement | null) || document.body}
      onChange={d => onChange(d && d.isValid() ? d.format(LOCAL_FORMAT) : '')}
    />
  )
}
