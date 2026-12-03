import { PageHeader } from '@/components/business/common'
import { TrafficExplorer } from '@/components/business/traffic-explorer'
export default function UsagePage() {
 return <><PageHeader title="流量统计" description="查看实时目标、分钟速率、历史连接与节点流量账本。"/><TrafficExplorer/></>
}
