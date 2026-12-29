import { useMemo, useState, type ReactNode } from 'react'
import { Table, type TableColumnsType } from 'antd'
import { DataState } from './common'
import { SortButton } from './sortable-header'
import { compareSortValues, toggleSort, type SortDir, type SortState, type SortableValue } from '@/lib/table-sort'

export type DisplayColumn<T> = {
  id: string
  label: string
  headerRender?: ReactNode
  render: (row: T) => ReactNode
  sortValue?: (row: T) => SortableValue
  defaultSortDir?: SortDir
}

export function DataTable<T extends object>({ data, columns, rowId, selectedRowId, onRowClick }: {
  data: T[]
  columns: DisplayColumn<T>[]
  rowId: (row: T) => string
  selectedRowId?: string | null
  onRowClick?: (row: T) => void
}) {
  const [sort, setSort] = useState<SortState | null>(null)
  const sortedData = useMemo(() => {
    if (!sort) return data
    const col = columns.find(c => c.id === sort.key)
    if (!col?.sortValue) return data
    const getter = col.sortValue
    const factor = sort.dir === 'asc' ? 1 : -1
    return [...data].sort((a, b) => compareSortValues(getter(a), getter(b)) * factor)
  }, [data, columns, sort])

  const defs = useMemo<TableColumnsType<T>>(() => columns.map(column => ({
    key: column.id,
    title: column.headerRender ?? (column.sortValue ? (
      <SortButton
        label={column.label}
        active={sort?.key === column.id}
        dir={sort?.dir}
        onClick={() => setSort(prev => toggleSort(prev, column.id, column.defaultSortDir ?? 'desc'))}
      />
    ) : column.label),
    onHeaderCell: column.sortValue ? () => ({
      'aria-sort': sort?.key === column.id ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none',
    }) : undefined,
    render: (_: unknown, record: T) => column.render(record),
    align: column.id === 'select' ? 'center' : undefined,
    width: column.id === 'select' ? 56 : column.id === 'detail' ? 48 : undefined,
  })), [columns, sort])

  if (!data.length) return <DataState />
  // Paging/filtering belong to the route and server, not to a second client-side table state.
  return <Table className="console-data-table" columns={defs} dataSource={sortedData}
    rowKey={rowId} pagination={false} size="middle" scroll={{ x: 'max-content' }}
    rowClassName={onRowClick ? (record => `${rowId(record) === selectedRowId ? 'bg-accent/50 ' : ''}cursor-pointer`) : undefined}
    onRow={onRowClick ? (record => ({
      onClick: event => {
        // React portals bubble through the row even when the dialog is outside the table.
        const target = event.target
        if (!(target instanceof Element) || !event.currentTarget.contains(target)) return
        if (target.closest('button,a,input,select,textarea,label,summary,[role="button"],[role="checkbox"],[role="switch"],[contenteditable="true"]')) return
        onRowClick(record)
      },
    })) : undefined} />
}
