import { AlertCircle, Inbox, RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'

export function DataState({ error, loading, retry, title }: { error?: Error | null; loading?: boolean; retry?: () => void; title?: string }) {
  if (loading) return <div aria-label="正在加载" role="status" className="space-y-4 p-6"><Skeleton className="h-6 w-40" /><Skeleton className="h-40 w-full" /><Skeleton className="h-12 w-full" /></div>
  const Icon = error ? AlertCircle : Inbox
  return <div className="empty-state" role={error ? 'alert' : 'status'}><div className="empty-icon"><Icon size={25} /></div><h3>{title ?? (error ? '暂时无法读取数据' : '没有匹配的记录')}</h3><p>{error?.message ?? '尝试调整筛选条件，或添加第一条记录。'}</p>{retry && <Button variant="outline" onClick={retry}><RefreshCw />重试</Button>}</div>
}
