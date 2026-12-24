import { useId, useState } from 'react'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { FilterSelect } from './common'
import { useNodeCommand } from '@/lib/node-jobs'

type Item = Schema['ProtocolItem']
export function ProtocolEditor({ config, item, action, stale, onClose }: { stale: boolean; config: Schema['NodeConfiguration']; item?: Item; action: Schema['ProtocolChange']['action']; onClose: () => void }) {
  const id = useId(), catalog = config.protocol_catalog!, sources = catalog.items.filter(i => i.enabled && ['anytls', 'tuic', 'vless', 'vmess', 'trojan', 'hysteria2', 'shadowsocks', 'direct'].includes(i.protocol))
  const [sourceTag, setSourceTag] = useState(item?.tag ?? sources[0]?.tag ?? ''), [tag, setTag] = useState(action === 'create' ? '' : item!.tag), [listen, setListen] = useState(item?.listen || '::'), [port, setPort] = useState(item?.port ?? 0)
  const [targetHost, setTargetHost] = useState(item?.target_host ?? ''), [targetPort, setTargetPort] = useState(item?.target_port ?? 443), [username, setUsername] = useState('local_user'), [password, setPassword] = useState(''), [uuid, setUUID] = useState<string>(() => crypto.randomUUID()), [show, setShow] = useState(false), [submitted, setSubmitted] = useState(false)
  const [subscriptionHost, setSubscriptionHost] = useState(''), [serverName, setServerName] = useState('')
  const [key] = useState(() => crypto.randomUUID()), { submit, busy } = useNodeCommand(config.draft.id)
  const source = sources.find(i => i.tag === sourceTag), protocol = action === 'create' ? source?.protocol : item?.protocol
  const labels = { create: '新增协议入口', edit: '编辑协议入口', enable: '启用协议入口', disable: '停用协议入口', delete: '删除协议入口' }
  const editing = action === 'create' || action === 'edit'
  const requiresPassword = action === 'create' && ['anytls', 'tuic', 'trojan', 'hysteria2', 'shadowsocks'].includes(protocol ?? '')
  const requiresUUID = action === 'create' && ['tuic', 'vmess', 'vless'].includes(protocol ?? '')
  const needsTarget = editing && protocol === 'direct'
  const supportsSubscription = editing && (['anytls', 'tuic', 'trojan', 'hysteria2', 'vless'].includes(protocol ?? '') ? !!(source?.tls || item?.tls) : ['vmess', 'shadowsocks'].includes(protocol ?? ''))
  const validationReason = !editing ? '' :
    action === 'create' && !source ? '节点暂无可用的已启用协议模板，请先读取协议配置。' :
    !tag.trim() ? '请填写入口标签。' :
    !(port > 0 && port <= 65535) ? '请填写有效的监听端口（1–65535）。' :
    !listen.trim() ? '请填写监听地址（如 :: 或 0.0.0.0）。' :
    needsTarget && (!targetHost.trim() || !(targetPort > 0 && targetPort <= 65535)) ? '请填写有效的转发目标地址与端口。' :
    action === 'create' && protocol !== 'direct' && !username.trim() ? '请填写本地用户名。' :
    requiresPassword && password.length < 16 ? `密码至少需要 16 位（当前 ${password.length} 位），可点击“生成随机密码”。` :
    requiresUUID && !uuid.trim() ? '请填写有效的 UUID。' : ''
  const valid = !validationReason
  const blocked = !valid || busy || stale || submitted || (action === 'create' && !source)
  const confirm = () => {
    if (blocked) return
    const change: Schema['ProtocolChange'] = { action, tag: item?.tag ?? tag.trim(), base_hash: catalog.hash, ...(action === 'edit' && item?.tag !== tag.trim() ? { new_tag: tag.trim() } : {}), ...(supportsSubscription && subscriptionHost.trim() ? { subscription_host: subscriptionHost.trim() } : {}), ...(supportsSubscription && serverName.trim() ? { server_name: serverName.trim() } : {}), ...(editing ? { listen, port, ...(needsTarget ? { target_host: targetHost, target_port: targetPort } : {}) } : {}), ...(action === 'create' ? { source_tag: sourceTag, username, ...(requiresPassword ? { password } : {}), ...(requiresUUID ? { uuid } : {}) } : {}) }
    submit.mutate({ key, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } }, { onSuccess: () => { if (action === 'create') setSubmitted(true); else onClose() } })
  }
  return <Dialog open onOpenChange={v => { if (!v && !submit.isPending) onClose() }}><DialogContent className="sm:max-w-xl"><DialogHeader><DialogTitle>{labels[action]}</DialogTitle><DialogDescription>{action === 'create' ? '复制现有入口的 TLS、传输和协议设置，使用新的标签、端口及独立凭据。请保存新凭据，关闭后不会在此展示。' : `操作入口「${item!.tag}」。${item!.managed ? '这是 sbctl 授权入口。停用或删除会从用户订阅移除该入口，并撤销其用户凭据。' : '其他入口的凭据和设置保留。'}`} {action === 'delete' ? '删除后重用标签会创建新的入口 ID，原入口的流量仍归旧 ID。' : ''} 配置通过检查后才应用，需要时重启 sing-box，连接会短暂中断；运行检查失败会恢复原配置。</DialogDescription></DialogHeader>
    <form className="space-y-4" onSubmit={e => { e.preventDefault(); confirm() }}>
      {editing && <><div className="grid gap-4 sm:grid-cols-2">{action === 'create' && <div className="field sm:col-span-2"><Label>配置模板</Label>{submitted || submit.isPending ? <p>{source?.protocol.toUpperCase()} · {sourceTag}</p> : <FilterSelect label="配置模板" value={sourceTag} onChange={v => { setSourceTag(v); const s = sources.find(i => i.tag === v); setTargetHost(s?.target_host ?? ''); setTargetPort(s?.target_port || 443); setPassword('') }} options={sources.map(i => ({ value: i.tag, label: `${i.protocol.toUpperCase()} · ${i.tag}` }))} />}</div>}<div className="field"><Label htmlFor={`${id}-tag`}>入口标签</Label><Input id={`${id}-tag`} required maxLength={80} value={tag} readOnly={submitted || submit.isPending} onChange={e => setTag(e.target.value)} /></div><div className="field"><Label htmlFor={`${id}-port`}>监听端口</Label><Input id={`${id}-port`} required type="number" min={1} max={65535} value={port || ''} readOnly={submitted || submit.isPending} onChange={e => setPort(Number(e.target.value))} /></div><div className="field sm:col-span-2"><Label htmlFor={`${id}-listen`}>监听地址</Label><Input id={`${id}-listen`} required value={listen} readOnly={submitted || submit.isPending} onChange={e => setListen(e.target.value)} /><p className="text-xs text-muted-foreground">:: 表示所有 IPv6 地址；0.0.0.0 表示所有 IPv4 地址。</p></div>{needsTarget && <><div className="field"><Label htmlFor={`${id}-target`}>转发目标地址</Label><Input id={`${id}-target`} required value={targetHost} readOnly={submitted || submit.isPending} onChange={e => setTargetHost(e.target.value)} /></div><div className="field"><Label htmlFor={`${id}-target-port`}>转发目标端口</Label><Input id={`${id}-target-port`} required type="number" min={1} max={65535} value={targetPort} readOnly={submitted || submit.isPending} onChange={e => setTargetPort(Number(e.target.value))} /></div></>}{action === 'create' && protocol !== 'direct' && <div className="field sm:col-span-2"><Label htmlFor={`${id}-username`}>本地用户名</Label><Input id={`${id}-username`} value={username} readOnly={submitted || submit.isPending} onChange={e => setUsername(e.target.value)} required /></div>}{requiresUUID && <div className="field sm:col-span-2"><Label htmlFor={`${id}-uuid`}>新入口 UUID</Label><Input id={`${id}-uuid`} value={uuid} readOnly={submitted || submit.isPending} onChange={e => setUUID(e.target.value)} required className="font-mono" /></div>}{requiresPassword && <div className="field sm:col-span-2"><Label htmlFor={`${id}-password`}>新入口密码{source?.method && ` · ${source.method}`}</Label><Input id={`${id}-password`} type={show ? 'text' : 'password'} autoComplete="new-password" required minLength={16} value={password} readOnly={submitted || submit.isPending} onChange={e => setPassword(e.target.value)} /><div className="flex gap-2"><Button type="button" variant="ghost" aria-pressed={show} onClick={() => setShow(!show)}>{show ? '隐藏密码' : '显示密码'}</Button><Button type="button" variant="outline" disabled={submitted || submit.isPending} onClick={() => { const size = source?.method.includes('aes-128') ? 16 : 32; setPassword(btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(size))))) }}>生成随机密码</Button></div></div>}</div></>}
      {supportsSubscription && <div className="grid gap-4 sm:grid-cols-2"><div className="field"><Label htmlFor={`${id}-subscription-host`}>订阅地址（可选）</Label><Input id={`${id}-subscription-host`} value={subscriptionHost} readOnly={submitted || submit.isPending} onChange={e => setSubscriptionHost(e.target.value)} /><p className="text-xs text-muted-foreground">{item?.managed ? '留空保留现有订阅地址。' : '填写后将该入口加入 sbctl 授权，留空作为普通入口。'}</p></div><div className="field"><Label htmlFor={`${id}-server-name`}>客户端 TLS 域名（可选）</Label><Input id={`${id}-server-name`} value={serverName} readOnly={submitted || submit.isPending} onChange={e => setServerName(e.target.value)} /></div></div>}
      {validationReason && !submitted && !stale && <p className="text-xs text-muted-foreground">{validationReason}</p>}
      {stale && !submitted && !submit.isPending ? <p role="alert" className="field-error">协议配置已变化或读取失败，请关闭后重新核对入口。</p> : submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}{submitted && <p role="status" className="notice">任务已提交，执行结果见节点管理任务。请保存上述凭据后关闭。</p>}
      <DialogFooter><Button type="button" variant="outline" disabled={submit.isPending} onClick={onClose}>{submitted ? '关闭' : '取消'}</Button>{!submitted && <Button type="submit" variant={action === 'delete' ? 'destructive' : 'default'} disabled={blocked}>{submit.isPending ? '正在提交…' : `确认${labels[action].slice(0, 2)}`}</Button>}</DialogFooter>
    </form>
  </DialogContent></Dialog>
}
