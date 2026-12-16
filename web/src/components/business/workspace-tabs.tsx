import { Button } from 'antd'

type WorkspaceTabsProps<T extends string> = {
  label: string
  value: T
  options: ReadonlyArray<{ value: T; label: string }>
  onChange: (value: T) => void
}

/** Controlled by the route; Back/Forward and shared links pick the same workspace view. */
export function WorkspaceTabs<T extends string>({ label, value, options, onChange }: WorkspaceTabsProps<T>) {
  return <nav className="workspace-tabs" aria-label={label}>
    <ul>{options.map(option => <li key={option.value}>
      <Button type="text" aria-current={option.value === value ? 'page' : undefined} onClick={() => {
        if (option.value !== value) onChange(option.value)
      }}>{option.label}</Button>
    </li>)}</ul>
  </nav>
}
