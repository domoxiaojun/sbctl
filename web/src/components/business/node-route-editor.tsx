import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeftRight, Plus, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { DataState, FilterSelect } from './common'
import {
Field
} from './node-billing-editor'

export function NodeRouteEditor({ nodeId, currentNode }: { nodeId: string; currentNode?: Schema['Node'] }) {
  const client = useQueryClient()
  const [routesOpen, setRoutesOpen] = useState(false), [routeDrafts, setRouteDrafts] = useState<Schema['NodeRouteItem'][] | null>(null), [routesKey, setRoutesKey] = useState(() => crypto.randomUUID())
  // Saving replaces every override. Only a successful read for this opening may
  // seed a draft; neither an old cached response nor a failed read means [].
  const routesQuery = useQuery({
    queryKey: ['node-routes', nodeId],
    enabled: false,
    queryFn: async ({ signal }) => {
      const snapshot = await api.nodeRoutes(nodeId, signal)
      if (snapshot?.node_id !== nodeId || !Array.isArray(snapshot.routes)) throw new Error('路由回执与当前节点不符，请重新读取。')
      return snapshot
    },
  })
  const editRoutes = (next: Schema['NodeRouteItem'][]) => {
    setRouteDrafts(next)
    setRoutesKey(crypto.randomUUID())
  }
  const loadRoutes = async () => {
    setRouteDrafts(null)
    const snapshot = await routesQuery.refetch()
    if (snapshot.isSuccess && !snapshot.isFetching) editRoutes(snapshot.data.routes)
  }
  const saveRoutes = useMutation({
    mutationFn: (routes: Schema['NodeRouteItem'][]) => api.saveNodeRoutes(nodeId, { routes }, routesKey),
    onSuccess: async () => {
      setRoutesOpen(false)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-routes', nodeId] }),
        client.invalidateQueries({ queryKey: ['users'] }),
        client.invalidateQueries({ queryKey: ['operations'] }),
      ])
    },
  })
  return <>
    <Button variant="outline" onClick={() => { saveRoutes.reset(); setRoutesOpen(true); void loadRoutes() }}><ArrowLeftRight size={14} />订阅路由</Button>
    <Dialog open={routesOpen} onOpenChange={v => { if (!saveRoutes.isPending) setRoutesOpen(v) }}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader><DialogTitle>订阅中转路由与标签覆盖</DialogTitle><DialogDescription>仅调整用户公开订阅里下发的显示名称、中转接入域名/IP 和端口，不修改 VPS 上的 sing-box 真实监听配置。</DialogDescription></DialogHeader>
        {routeDrafts === null || routesQuery.error ? <DataState loading={!routesQuery.error} error={routesQuery.error} retry={loadRoutes} /> : <form className="space-y-4" onSubmit={e => { e.preventDefault(); saveRoutes.mutate(routeDrafts) }}>
          <div className="space-y-3 max-h-80 overflow-y-auto pr-1">
            {routeDrafts.map((item, idx) => <div key={idx} className="rounded-lg border p-3 space-y-3">
              <div className="flex items-center justify-between gap-2">
                <div className="w-52">
                  <FilterSelect
                    label="适用入口"
                    value={item.inbound_id}
                    onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, inbound_id: val } : r))}
                    options={[
                      { value: '*', label: '全部入口 (*)' },
                      ...(currentNode?.inbounds ?? []).filter(ib => ib.inbound_id).map(ib => ({ value: ib.inbound_id!, label: `${ib.tag} (${ib.protocol})` })),
                      ...(item.inbound_id !== '*' && !(currentNode?.inbounds ?? []).some(ib => ib.inbound_id === item.inbound_id) ? [{ value: item.inbound_id, label: item.inbound_id }] : []),
                    ]}
                  />
                </div>
                <Button type="button" variant="ghost" className="text-destructive" onClick={() => editRoutes(routeDrafts.filter((_, i) => i !== idx))}><Trash2 size={14} />删除</Button>
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <Field name={`route-label-${idx}`} label="自定义节点名" value={item.route_label} placeholder="如 香港IEPL-01" hint="最多 60 字，不能包含 , ; [ ] =" onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, route_label: val } : r))} />
                <Field name={`route-server-${idx}`} label="中转覆盖地址" value={item.server_override} placeholder="cdn.example.com" onChange={val => editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, server_override: val } : r))} />
                <Field name={`route-port-${idx}`} label="覆盖端口 (0 不改)" type="number" value={String(item.port_override)} onChange={val => { const p = Math.min(65535, Math.max(0, Math.trunc(Number(val) || 0))); editRoutes(routeDrafts.map((r, i) => i === idx ? { ...r, port_override: p } : r)) }} />
              </div>
            </div>)}
            {!routeDrafts.length && <p className="text-sm text-muted-foreground">当前未配置路由覆盖，公开订阅默认使用节点直连地址和 &lt;节点ID&gt;-&lt;协议&gt; 命名。</p>}
          </div>
          <Button type="button" variant="outline" onClick={() => editRoutes([...routeDrafts, { inbound_id: '*', route_label: '', server_override: '', port_override: 0 }])}><Plus size={14} />新增覆盖规则</Button>
          {saveRoutes.error && <p role="alert" className="field-error">{saveRoutes.error.message}</p>}
          <DialogFooter><Button type="button" variant="outline" disabled={saveRoutes.isPending} onClick={() => setRoutesOpen(false)}>取消</Button><Button type="submit" disabled={saveRoutes.isPending}>{saveRoutes.isPending ? '保存并更新订阅…' : '保存路由并刷新订阅'}</Button></DialogFooter>
        </form>}
      </DialogContent>
    </Dialog>
  </>
}
