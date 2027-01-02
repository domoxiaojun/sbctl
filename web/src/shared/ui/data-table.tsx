import { useMemo, useState, type ReactNode } from 'react'
import { Table, type TableColumnsType } from 'antd'
import { DataState } from '@/shared/ui/common'
import { SortButton } from '@/shared/ui/sortable-header'
import { compareSortValues, toggleSort, type SortDir, type SortState, type SortableValue } from '@/shared/lib/table-sort'

export type DisplayColumn<T> = {
  id: string
  label: string
  header?: ReactNode
  render: (row: T) => ReactNode
  sortValue?: (row: T) => SortableValue
  defaultSortDir?: SortDir
}

export function DataTable<T extends object>({ data, columns, rowId, selectedRowId, onRowClick, sort: controlledSort, onSort }: {
  data: T[]
  columns: DisplayColumn<T>[]
  rowId: (row: T) => string
  selectedRowId?: string | null
  onRowClick?: (row: T) => void
  sort?: SortState | null
  onSort?: (key: string, defaultDir: SortDir) => void
}) {
  const [internalSort, setInternalSort] = useState<SortState | null>(null)
  const controlled = onSort !== undefined
  const activeSort = controlled ? (controlledSort ?? null) : internalSort
  const sortedData = useMemo(() => {
    if (controlled || !activeSort) return data
    const col = columns.find(c => c.id === activeSort.key)
    if (!col?.sortValue) return data
    const getter = col.sortValue
    const factor = activeSort.dir === 'asc' ? 1 : -1
    return [...data].sort((a, b) => compareSortValues(getter(a), getter(b)) * factor)
  }, [controlled, data, columns, activeSort])

  const defs = useMemo<TableColumnsType<T>>(() => columns.map(column => ({
    key: column.id,
    title: column.header !== undefined ? column.header : column.sortValue ? (
      <SortButton
        label={column.label}
        active={activeSort?.key === column.id}
        dir={activeSort?.dir}
        onClick={() => {
          const defaultDir = column.defaultSortDir ?? 'desc'
          if (onSort) onSort(column.id, defaultDir)
          else setInternalSort(prev => toggleSort(prev, column.id, defaultDir))
        }}
      />
    ) : column.label,
    onHeaderCell: column.sortValue ? () => ({
      'aria-sort': activeSort?.key === column.id ? (activeSort.dir === 'asc' ? 'ascending' : 'descending') : 'none',
    }) : undefined,
    render: (_: unknown, record: T) => column.render(record),
    align: column.id === 'preview' || column.id === 'actions' ? 'right' : undefined,
    width: column.id === 'select' ? 52 : column.id === 'detail' ? 44 : undefined,
  })), [columns, activeSort, onSort])

  if (!data.length) return <DataState />
  // Paging/filtering belong to the route and server, not to a second client-side table state.
  return <Table className="console-data-table" columns={defs} dataSource={sortedData}
    rowKey={rowId} pagination={false} size="middle" scroll={{ x: true }}
    rowClassName={onRowClick ? (record => `${rowId(record) === selectedRowId ? 'bg-accent/50 ' : ''}cursor-pointer`) : undefined}
    onRow={onRowClick ? (record => ({
      onClick: event => {
        if ((event.target as HTMLElement).closest('button,a,input,select,textarea')) return
        onRowClick(record)
      },
    })) : undefined} />
}
