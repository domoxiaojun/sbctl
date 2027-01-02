import { Button, Skeleton } from 'antd'
import { AlertTriangle, IconEmpty, RefreshCw } from '@/shared/ui/icons'

export function DataState({
  error,
  loading,
  retry,
  title,
  hint,
}: {
  error?: Error | null
  loading?: boolean
  retry?: () => void
  title?: string
  hint?: string
}) {
  if (loading) {
    return (
      <div aria-label="正在加载" role="status" className="space-y-4 p-6">
        <Skeleton active title={{ width: 160 }} paragraph={{ rows: 4 }} />
      </div>
    )
  }
  if (error) {
    return (
      <div className="empty-state" role="alert">
        <div className="empty-state-icon text-warning">
          <AlertTriangle size={20} weight="duotone" />
        </div>
        <div className="space-y-1">
          <h3 className="text-sm font-semibold text-foreground">{title ?? '数据读取失败'}</h3>
          <p className="text-xs text-muted-foreground wrap-anywhere">{error.message}</p>
        </div>
        {retry && (
          <Button size="small" icon={<RefreshCw size={13} />} onClick={retry}>
            重试
          </Button>
        )}
      </div>
    )
  }
  return (
    <div className="empty-state" role="status">
      <div className="empty-state-icon">
        <IconEmpty size={20} weight="duotone" />
      </div>
      <div className="space-y-1">
        <h3 className="text-sm font-medium text-foreground">{title ?? '无匹配记录'}</h3>
        <p className="text-xs text-muted-foreground">{hint ?? '可调整筛选条件或新建记录。'}</p>
      </div>
      {retry && (
        <Button size="small" icon={<RefreshCw size={13} />} onClick={retry}>
          刷新
        </Button>
      )}
    </div>
  )
}
