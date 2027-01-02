import type { ReactNode } from 'react'
import { IconArrowDown, IconArrowUp, IconTraffic } from '@/shared/ui/icons'
import { cn } from '@/shared/lib/utils'
import type { SortDir, SortState } from '@/shared/lib/table-sort'

export function SortButton({
  label,
  active,
  dir,
  align = 'left',
  onClick,
  className,
}: {
  label: ReactNode
  active: boolean
  dir?: SortDir
  align?: 'left' | 'right'
  onClick: () => void
  className?: string
}) {
  const Icon = active ? (dir === 'asc' ? IconArrowUp : IconArrowDown) : IconTraffic
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        'inline-flex items-center gap-1 p-0 border-0 bg-transparent font-medium transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring rounded-sm',
        align === 'right' && 'ml-auto flex-row-reverse',
        active ? 'text-foreground' : 'text-muted-foreground',
        className,
      )}
    >
      <span>{label}</span>
      <Icon size={12} className={cn('shrink-0', active ? 'text-primary' : 'opacity-45')} />
    </button>
  )
}

export function SortableTh<K extends string>({
  column,
  label,
  sort,
  onSort,
  defaultDir = 'desc',
  align = 'left',
  className,
}: {
  column: K
  label: string
  sort: SortState<K> | null
  onSort: (column: K, defaultDir: SortDir) => void
  defaultDir?: SortDir
  align?: 'left' | 'right'
  className?: string
}) {
  const active = sort?.key === column
  const ariaSort = active ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none'
  return (
    <th scope="col" aria-sort={ariaSort} className={className}>
      <SortButton
        label={label}
        active={active}
        dir={sort?.dir}
        align={align}
        onClick={() => onSort(column, defaultDir)}
      />
    </th>
  )
}
