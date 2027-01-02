import { Button } from 'antd'
import { cn } from '@/shared/lib/utils'

type WorkspaceTabsProps<T extends string> = {
  label: string
  value: T
  options: ReadonlyArray<{ value: T; label: string }>
  onChange: (value: T) => void
  className?: string
}

/** Controlled by the route; Back/Forward and shared links pick the same workspace view. */
export function WorkspaceTabs<T extends string>({ label, value, options, onChange, className }: WorkspaceTabsProps<T>) {
  return <nav className={cn('workspace-tabs', className)} aria-label={label}>
    <ul>{options.map(option => <li key={option.value}>
      <Button type="text" aria-current={option.value === value ? 'page' : undefined} onClick={() => {
        if (option.value !== value) onChange(option.value)
      }}>{option.label}</Button>
    </li>)}</ul>
  </nav>
}
