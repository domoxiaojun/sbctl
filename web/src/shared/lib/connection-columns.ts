export type ConnColumnId =
  | 'started_at'
  | 'duration'
  | 'closed_at'
  | 'target'
  | 'destination_ip'
  | 'destination_port'
  | 'destination_geo'
  | 'requested_destination'
  | 'source_ip'
  | 'user'
  | 'source_geo'
  | 'source'
  | 'node'
  | 'inbound'
  | 'protocol'
  | 'network'
  | 'outbound'
  | 'chain'
  | 'rule'
  | 'upload'
  | 'download'
  | 'total'
  | 'connection_id'

export type ConnColumnDef = {
  id: ConnColumnId
  label: string
  defaultVisible: boolean
  align?: 'left' | 'right'
  sortKey?: 'started_at' | 'upload' | 'download' | 'bytes'
}

// Golden 9-column default fits a single desktop viewport cleanly without horizontal scrolling;
// secondary details (duration, geo, inbound/protocol, rule) appear inline as compact subtitles
// and in the click-to-open ConnectionDetailDrawer.
export const CONN_COLUMNS: readonly ConnColumnDef[] = [
  { id: 'started_at', label: '建立时间', defaultVisible: true, sortKey: 'started_at' },
  { id: 'duration', label: '连接时长', defaultVisible: false },
  { id: 'closed_at', label: '结束时间', defaultVisible: false },
  { id: 'source_ip', label: '来源 IP', defaultVisible: true },
  { id: 'user', label: '用户', defaultVisible: true },
  { id: 'target', label: '目标 / 域名', defaultVisible: true },
  { id: 'destination_ip', label: '目标 IP', defaultVisible: false },
  { id: 'destination_port', label: '目标端口', defaultVisible: false },
  { id: 'destination_geo', label: '目标归属地', defaultVisible: false },
  { id: 'requested_destination', label: '原始请求', defaultVisible: false },
  { id: 'source_geo', label: '来源归属地', defaultVisible: false },
  { id: 'source', label: '来源地址', defaultVisible: false },
  { id: 'node', label: '节点 / 入站', defaultVisible: true },
  { id: 'inbound', label: '入站标签', defaultVisible: false },
  { id: 'protocol', label: '入站协议', defaultVisible: false },
  { id: 'network', label: '传输层', defaultVisible: false },
  { id: 'outbound', label: '出站 / 规则', defaultVisible: true },
  { id: 'chain', label: '代理链', defaultVisible: false },
  { id: 'rule', label: '命中规则', defaultVisible: false },
  { id: 'upload', label: '上传', defaultVisible: true, align: 'right', sortKey: 'upload' },
  { id: 'download', label: '下载', defaultVisible: true, align: 'right', sortKey: 'download' },
  { id: 'total', label: '合计', defaultVisible: true, align: 'right', sortKey: 'bytes' },
  { id: 'connection_id', label: '连接 ID', defaultVisible: false },
] as const

export const CONN_COLUMN_MAP = new Map<ConnColumnId, ConnColumnDef>(
  CONN_COLUMNS.map(col => [col.id, col]),
)

export type ConnColumnPrefs = {
  order: ConnColumnId[]
  visible: ConnColumnId[]
}

const STORAGE_KEY = 'sbctl-conn-table-columns-v3'
const LEGACY_STORAGE_KEY = 'sbctl-conn-table-columns-v2'

export const DEFAULT_CONN_COLUMN_PREFS: ConnColumnPrefs = {
  order: CONN_COLUMNS.map(c => c.id),
  visible: CONN_COLUMNS.filter(c => c.defaultVisible).map(c => c.id),
}

export const STANDARD_CONN_VISIBLE: ConnColumnId[] = [
  'started_at',
  'duration',
  'source_ip',
  'user',
  'target',
  'destination_geo',
  'node',
  'inbound',
  'outbound',
  'rule',
  'upload',
  'download',
  'total',
]

export const COMPACT_CONN_VISIBLE: ConnColumnId[] = [
  'started_at',
  'source_ip',
  'user',
  'target',
  'outbound',
  'download',
  'total',
]

export function normalizeConnColumnPrefs(raw: Partial<ConnColumnPrefs> | null | undefined): ConnColumnPrefs {
  const validSet = new Set<ConnColumnId>(CONN_COLUMNS.map(c => c.id))
  const rawOrder = Array.isArray(raw?.order) ? raw.order.filter((id): id is ConnColumnId => validSet.has(id)) : []
  const orderSet = new Set<ConnColumnId>(rawOrder)
  const order: ConnColumnId[] = [...rawOrder]
  for (const col of CONN_COLUMNS) {
    if (!orderSet.has(col.id)) order.push(col.id)
  }
  const rawVisible = Array.isArray(raw?.visible)
    ? [...new Set(raw.visible.filter((id): id is ConnColumnId => validSet.has(id)))]
    : DEFAULT_CONN_COLUMN_PREFS.visible
  const visible = rawVisible.length > 0 ? rawVisible : DEFAULT_CONN_COLUMN_PREFS.visible
  return { order, visible }
}

export function loadConnColumnPrefs(): ConnColumnPrefs {
  try {
    if (typeof localStorage === 'undefined') return DEFAULT_CONN_COLUMN_PREFS
    const saved = localStorage.getItem(STORAGE_KEY)
    if (saved) return normalizeConnColumnPrefs(JSON.parse(saved) as Partial<ConnColumnPrefs>)
    const legacy = localStorage.getItem(LEGACY_STORAGE_KEY)
    if (!legacy) return DEFAULT_CONN_COLUMN_PREFS
    const migrated = normalizeConnColumnPrefs(JSON.parse(legacy) as Partial<ConnColumnPrefs>)
    const orderWithoutUser: ConnColumnId[] = migrated.order.filter(id => id !== 'user')
    const srcIdx = orderWithoutUser.indexOf('source_ip')
    const insertAt = srcIdx >= 0 ? srcIdx + 1 : Math.min(1, orderWithoutUser.length)
    orderWithoutUser.splice(insertAt, 0, 'user')
    const visible: ConnColumnId[] = migrated.visible.includes('user') ? migrated.visible : [...migrated.visible, 'user']
    return { order: orderWithoutUser, visible }
  } catch {
    return DEFAULT_CONN_COLUMN_PREFS
  }
}

export function saveConnColumnPrefs(prefs: ConnColumnPrefs) {
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(prefs))
    }
  } catch { /* ignore storage quota errors */ }
}

export function orderedVisibleColumns(prefs: ConnColumnPrefs): ConnColumnDef[] {
  const visibleSet = new Set<ConnColumnId>(prefs.visible)
  return prefs.order
    .filter(id => visibleSet.has(id))
    .map(id => CONN_COLUMN_MAP.get(id)!)
    .filter(Boolean)
}
