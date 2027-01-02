import type { ReactNode } from 'react'

export function SettingsHeader({ title, description, action }: { title: string; description: string; action?: ReactNode }) {
  return (
    <header className="panel-header-band flex flex-wrap items-center justify-between gap-2.5 px-4 py-3.5 sm:flex-nowrap sm:gap-3 sm:px-6 sm:py-4">
      <div className="min-w-0 flex-1">
        <h2>{title}</h2>
        <p className="mt-0.5 text-xs leading-5 text-muted-foreground">{description}</p>
      </div>
      {action && <div className="shrink-0 flex flex-wrap items-center gap-2">{action}</div>}
    </header>
  )
}
