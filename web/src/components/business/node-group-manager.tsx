import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Popconfirm } from 'antd'
import { Layers, Plus, Trash2 } from 'lucide-react'
import { api } from '@/api/client'
import type { Node } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { DataState } from '@/components/business/common'
import { generateIdempotencyKey } from '@/lib/format'
import { fetchAllNodes } from '@/lib/grants'
import { toast } from '@/lib/toast'

export function GroupManagerButton({ nodes = [] }: { nodes?: Node[] }) {
  const client = useQueryClient()
  const [open, setOpen] = useState(false)
  const [groupId, setGroupId] = useState('')
  const [groupName, setGroupName] = useState('')
  const [selectedNodes, setSelectedNodes] = useState<string[]>([])
  const [nodeSearch, setNodeSearch] = useState('')
  const [isNew, setIsNew] = useState(true)
  const [saveKey, setSaveKey] = useState(() => generateIdempotencyKey())
  const [notice, setNotice] = useState('')
  const groupsQuery = useQuery({ queryKey: ['groups'], queryFn: ({ signal }) => api.groups(signal), enabled: open })
  const allNodesQuery = useQuery({
    queryKey: ['nodes', 'all-for-groups'],
    queryFn: ({ signal }) => fetchAllNodes(signal),
    enabled: open,
    staleTime: 15_000,
  })
  const nodePool = allNodesQuery.data?.length ? allNodesQuery.data : nodes
  const filteredPool = nodeSearch.trim()
    ? nodePool.filter(n => `${n.name} ${n.id} ${n.location}`.toLowerCase().includes(nodeSearch.trim().toLowerCase()))
    : nodePool

  const invalidate = async () => {
    await Promise.all(['groups', 'nodes', 'users', 'operations', 'overview'].map(k => client.invalidateQueries({ queryKey: [k] })))
  }
  const saveGroup = useMutation({
    mutationFn: () => api.saveGroup({ id: groupId.trim(), name: groupName.trim(), node_ids: selectedNodes }, saveKey),
    onSuccess: async res => {
      setIsNew(false)
      const msg = `分组「${res.name}」已保存，自动同步 ${res.reconciled_users} 位关联用户授权。`
      setNotice(msg)
      toast.success(msg)
      await invalidate()
    },
  })
  const removeGroup = useMutation({
    mutationFn: (id: string) => api.deleteGroup(id),
    onSuccess: async () => {
      setNotice('空闲分组已删除。')
      toast.success('空闲分组已删除')
      setIsNew(true)
      setGroupId('')
      setGroupName('')
      setSelectedNodes([])
      await invalidate()
    },
  })

  return <>
    <Button variant="outline" onClick={() => { setOpen(true); setNotice(''); saveGroup.reset(); removeGroup.reset(); setSaveKey(generateIdempotencyKey()) }}><Layers size={15} />节点组管理</Button>
    <Dialog open={open} onOpenChange={v => { if (!saveGroup.isPending && !removeGroup.isPending) setOpen(v) }}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader><DialogTitle>多节点组编排与自动同步</DialogTitle><DialogDescription>调整各节点组的节点成员。分组节点增减后将自动为授权用户补发或撤销凭据，并刷新公开订阅。</DialogDescription></DialogHeader>
        {groupsQuery.isPending || groupsQuery.error ? <DataState loading={groupsQuery.isPending} error={groupsQuery.error} retry={() => groupsQuery.refetch()} /> : <div className="grid gap-5 md:grid-cols-5">
          <div className="md:col-span-2 space-y-2 border-r pr-4">
            <div className="flex items-center justify-between mb-2">
              <strong className="text-sm">现有分组</strong>
              <Button type="button" size="sm" variant="outline" onClick={() => { setIsNew(true); setGroupId(''); setGroupName(''); setSelectedNodes([]); setNotice(''); saveGroup.reset(); removeGroup.reset(); setSaveKey(generateIdempotencyKey()) }}><Plus size={13} />新建</Button>
            </div>
            <div className="space-y-1.5 max-h-72 overflow-y-auto">
              {groupsQuery.data.map(g => <button key={g.id} type="button" className={`w-full text-left rounded-lg border px-3 py-2 text-sm transition-colors ${!isNew && groupId === g.id ? 'border-primary bg-primary/5' : 'hover:bg-muted/50'}`} onClick={() => { setIsNew(false); setGroupId(g.id); setGroupName(g.name); setSelectedNodes(g.node_ids); setNotice(''); saveGroup.reset(); removeGroup.reset(); setSaveKey(generateIdempotencyKey()) }}>
                <div className="font-medium">{g.name}</div>
                <div className="text-xs text-muted-foreground">{g.id} · {g.node_ids.length} 个节点</div>
              </button>)}
            </div>
          </div>
          <form className="md:col-span-3 space-y-4" onSubmit={e => { e.preventDefault(); saveGroup.mutate() }}>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="field"><Label htmlFor="grp-id">分组 ID</Label><Input id="grp-id" readOnly={!isNew} value={groupId} placeholder="例如：grp_vip" onChange={e => { setGroupId(e.target.value); setSaveKey(generateIdempotencyKey()) }} required /></div>
              <div className="field"><Label htmlFor="grp-name">分组名称</Label><Input id="grp-name" value={groupName} placeholder="例如：VIP 专线" onChange={e => { setGroupName(e.target.value); setSaveKey(generateIdempotencyKey()) }} required /></div>
            </div>
            <div>
              <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
                <Label>包含节点（已选 {selectedNodes.length} 个）</Label>
                <div className="flex items-center gap-1.5">
                  <Button type="button" size="sm" variant="ghost" disabled={!filteredPool.length} onClick={() => { setSelectedNodes(prev => [...new Set([...prev, ...filteredPool.map(n => n.id)])]); setSaveKey(generateIdempotencyKey()) }}>全选匹配</Button>
                  <Button type="button" size="sm" variant="ghost" disabled={!selectedNodes.length} onClick={() => { setSelectedNodes([]); setSaveKey(generateIdempotencyKey()) }}>清空</Button>
                </div>
              </div>
              <Input className="mb-2 h-8 text-xs" placeholder="搜索节点名称、ID 或地区…" value={nodeSearch} onChange={e => setNodeSearch(e.target.value)} />
              <div className="grid gap-2 sm:grid-cols-2 max-h-48 overflow-y-auto rounded-lg border p-3">
                {filteredPool.map(n => <label key={n.id} className="flex items-center gap-2 text-sm cursor-pointer">
                  <Checkbox checked={selectedNodes.includes(n.id)} onCheckedChange={checked => { setSelectedNodes(prev => checked === true ? [...prev, n.id] : prev.filter(x => x !== n.id)); setSaveKey(generateIdempotencyKey()) }} />
                  <span className="truncate">{n.name} <small className="text-muted-foreground">({n.id})</small></span>
                </label>)}
                {!filteredPool.length && <p className="text-xs text-muted-foreground col-span-2">无匹配节点。</p>}
              </div>
            </div>
            {notice && <p role="status" className="text-xs text-primary">{notice}</p>}
            {(saveGroup.error || removeGroup.error) && <p role="alert" className="field-error">{(saveGroup.error ?? removeGroup.error)?.message}</p>}
            <DialogFooter className="gap-2">
              {!isNew && groupId && (
                <Popconfirm
                  title={`确认删除分组「${groupName || groupId}」？`}
                  description="仅无关联用户的空闲分组可删除，删除后不可恢复。"
                  okText="确认删除"
                  cancelText="取消"
                  onConfirm={() => removeGroup.mutate(groupId)}
                >
                  <Button type="button" variant="outline" className="text-destructive mr-auto" disabled={removeGroup.isPending || saveGroup.isPending}><Trash2 size={14} />删除分组</Button>
                </Popconfirm>
              )}
              <Button type="button" variant="outline" onClick={() => setOpen(false)}>关闭</Button>
              <Button type="submit" disabled={saveGroup.isPending || !groupId.trim() || !groupName.trim()}>{saveGroup.isPending ? '保存并同步…' : '保存分组并同步'}</Button>
            </DialogFooter>
          </form>
        </div>}
      </DialogContent>
    </Dialog>
  </>
}
