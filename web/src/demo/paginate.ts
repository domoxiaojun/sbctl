import type { Filters } from '../api/types'

function rowTotalBytes(r: { quota_used_bytes?: string; inbound_upload_bytes?: string; inbound_download_bytes?: string; upload_bytes?: string; download_bytes?: string }) {
  if (r.quota_used_bytes !== undefined) return BigInt(r.quota_used_bytes || 0)
  if (r.inbound_upload_bytes !== undefined || r.inbound_download_bytes !== undefined) {
    return BigInt(r.inbound_upload_bytes ?? 0) + BigInt(r.inbound_download_bytes ?? 0)
  }
  return BigInt(r.upload_bytes ?? 0) + BigInt(r.download_bytes ?? 0)
}
export function paginate<T extends { id?: string; user_id?: string | null; title?: string; name?: string; display_name?: string; subject?: string; status?: string; state?: string; region?: string; quota_used_bytes?: string; inbound_upload_bytes?: string; inbound_download_bytes?: string; upload_bytes?: string; download_bytes?: string; created_at?: string }>(items: T[], f: Filters) {
  const filtered = items.filter(row => (!f.q || `${row.name ?? row.display_name ?? row.subject ?? row.title ?? ''} ${row.id ?? ''}`.toLowerCase().includes(f.q.toLowerCase())) && (!f.status || (row.status ?? row.state) === f.status) && (!f.region || row.region === f.region))
  filtered.sort((a, b) => {
    if (f.sort === 'bytes') {
      const x = rowTotalBytes(a), y = rowTotalBytes(b)
      if (x !== y) return x > y ? -1 : 1
    }
    if (f.sort === 'created' && a.created_at !== b.created_at) return (b.created_at ?? '').localeCompare(a.created_at ?? '')
    return (a.name ?? a.display_name ?? a.id ?? '').localeCompare(b.name ?? b.display_name ?? b.id ?? '', 'zh-CN') || (a.id ?? a.user_id ?? '').localeCompare(b.id ?? b.user_id ?? '')
  })
  const pageSize = Math.min(50, Math.max(1, f.page_size ?? 8)), page = Math.max(1, f.page ?? 1)
  return { items: filtered.slice((page - 1) * pageSize, page * pageSize), total: filtered.length, page, page_size: pageSize }
}
