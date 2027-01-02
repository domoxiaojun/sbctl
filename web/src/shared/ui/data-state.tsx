import { Button as AntButton, Empty, Result, Skeleton } from 'antd'
import { RefreshCw } from '@/shared/ui/icons'

export function DataState({ error, loading, retry, title }: { error?: Error | null; loading?: boolean; retry?: () => void; title?: string }) {
  if (loading) {
    return <div aria-label="正在加载" role="status" className="space-y-4 p-6">
      <Skeleton active title={{ width: 160 }} paragraph={{ rows: 4 }} />
    </div>
  }
  if (error) {
    return <div className="empty-state" role="alert">
      <Result
        status="warning"
        title={<h3 className="text-base font-semibold">{title ?? '暂时无法读取数据'}</h3>}
        subTitle={error.message}
        extra={retry ? <AntButton icon={<RefreshCw size={14} />} onClick={retry}>重试</AntButton> : undefined}
        className="!py-6"
      />
    </div>
  }
  return <div className="empty-state" role="status">
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={<div className="space-y-1">
        <h3 className="text-sm font-medium text-foreground">{title ?? '没有匹配的记录'}</h3>
        <p className="text-xs text-muted-foreground">尝试调整筛选条件，或添加第一条记录。</p>
      </div>}
    >
      {retry && <AntButton icon={<RefreshCw size={14} />} onClick={retry}>重试</AntButton>}
    </Empty>
  </div>
}
