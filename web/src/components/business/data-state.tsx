import { Button as AntButton, Empty, Result, Skeleton } from 'antd'
import { CheckCircle2, RefreshCw } from 'lucide-react'

export function DataState({ error, loading, retry, title, description, tone = 'empty', variant = 'default' }: {
  error?: Error | null
  loading?: boolean
  retry?: () => void
  title?: string
  description?: string
  tone?: 'empty' | 'healthy'
  variant?: 'default' | 'table' | 'overview'
}) {
  if (loading) {
    if (variant === 'overview') {
      return <div aria-label="正在加载" role="status" className="grid gap-6 py-4 lg:grid-cols-[42fr_58fr]">
        <div className="panel p-6 space-y-5">
          <Skeleton active title={{ width: 120 }} paragraph={{ rows: 2, width: ['70%', '50%'] }} />
          <div className="border-t pt-4">
            <Skeleton active title={{ width: 100 }} paragraph={{ rows: 2 }} />
          </div>
        </div>
        <div className="panel grid place-items-center p-8 min-h-72">
          <Skeleton.Avatar active size={180} shape="circle" />
        </div>
      </div>
    }
    if (variant === 'table') {
      return <div aria-label="正在加载" role="status" className="divide-y">
        {Array.from({ length: 5 }, (_, idx) => (
          <div key={idx} className="flex items-center gap-4 px-5 py-3.5">
            <Skeleton.Avatar active size="small" shape="square" />
            <div className="flex-1"><Skeleton active title={{ width: '40%' }} paragraph={false} /></div>
            <div className="hidden sm:block w-24"><Skeleton active title={{ width: '100%' }} paragraph={false} /></div>
            <div className="hidden md:block w-28"><Skeleton active title={{ width: '100%' }} paragraph={false} /></div>
          </div>
        ))}
      </div>
    }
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
  if (tone === 'healthy') {
    return <div className="empty-state" role="status">
      <div className="grid size-11 place-items-center rounded-full border border-success/25 bg-success/10 text-success">
        <CheckCircle2 size={22} aria-hidden="true" />
      </div>
      <div className="space-y-1">
        <h3 className="text-sm font-medium text-foreground">{title ?? '系统运行平稳'}</h3>
        <p className="text-xs text-muted-foreground">{description ?? '当前没有需要处理的异常或告警。'}</p>
      </div>
      {retry && <AntButton icon={<RefreshCw size={14} />} onClick={retry}>刷新</AntButton>}
    </div>
  }
  return <div className="empty-state" role="status">
    <Empty
      image={Empty.PRESENTED_IMAGE_SIMPLE}
      description={<div className="space-y-1">
        <h3 className="text-sm font-medium text-foreground">{title ?? '没有匹配的记录'}</h3>
        <p className="text-xs text-muted-foreground">{description ?? '尝试调整筛选条件，或添加第一条记录。'}</p>
      </div>}
    >
      {retry && <AntButton icon={<RefreshCw size={14} />} onClick={retry}>重试</AntButton>}
    </Empty>
  </div>
}
