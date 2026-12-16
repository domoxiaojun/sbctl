import { useMemo, type ReactNode } from 'react'
import { Table, type TableColumnsType } from 'antd'
import { DataState } from './common'

export type DisplayColumn<T> = { id: string; label: string; render: (row: T) => ReactNode }

export function DataTable<T extends object>({ data, columns, rowId }: {
  data: T[]
  columns: DisplayColumn<T>[]
  rowId: (row: T) => string
}) {
  const defs = useMemo<TableColumnsType<T>>(() => columns.map(column => ({
    key: column.id,
    title: column.label,
    render: (_: unknown, record: T) => column.render(record),
    width: column.id === 'select' ? 60 : column.id === 'detail' ? 48 : undefined,
  })), [columns])

  if (!data.length) return <DataState />
  // Paging/filtering belong to the route and server, not to a second client-side table state.
  return <Table className="console-data-table" columns={defs} dataSource={data}
    rowKey={rowId} pagination={false} size="middle" scroll={{ x: 'max-content' }} />
}
