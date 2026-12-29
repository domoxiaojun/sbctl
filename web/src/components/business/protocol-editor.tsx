import { useId, useState } from 'react'
import { Segmented } from 'antd'
import type { Schema } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { FilterSelect } from './common'
import { useNodeCommand } from '@/lib/node-jobs'
import { ScratchProtocolGenerator } from './scratch-protocol-generator'

type Item = Schema['ProtocolItem']

export function ProtocolEditor({ config, item, action, stale, onClose }: { stale: boolean; config: Schema['NodeConfiguration']; item?: Item; action: Schema['ProtocolChange']['action']; onClose: () => void }) {
  const id = useId(), catalog = config.protocol_catalog!, sources = catalog.items.filter(i => i.enabled && ['anytls', 'tuic', 'vless', 'vmess', 'trojan', 'hysteria2', 'shadowsocks', 'direct'].includes(i.protocol))
  const [createMode, setCreateMode] = useState<'template' | 'scratch'>(() => (action === 'create' && sources.length === 0 ? 'scratch' : 'template'))
  const [sourceTag, setSourceTag] = useState(item?.tag ?? sources[0]?.tag ?? ''), [tag, setTag] = useState(action === 'create' ? '' : item!.tag), [listen, setListen] = useState(item?.listen || '::'), [port, setPort] = useState(item?.port ?? 0)
  const [targetHost, setTargetHost] = useState(item?.target_host ?? ''), [targetPort, setTargetPort] = useState(item?.target_port ?? 443), [username, setUsername] = useState('local_user'), [password, setPassword] = useState(''), [uuid, setUUID] = useState<string>(() => crypto.randomUUID()), [show, setShow] = useState(false), [submitted, setSubmitted] = useState(false)
  const defaultSubHost = config.draft.public_host || config.draft.public_ipv4 || config.draft.public_ipv6 || ''
  const [subscriptionHost, setSubscriptionHost] = useState('')
  const [serverName, setServerName] = useState('')
  const [key] = useState(() => crypto.randomUUID()), { submit, busy } = useNodeCommand(config.draft.id)
  const source = sources.find(i => i.tag === sourceTag), protocol = action === 'create' ? source?.protocol : item?.protocol
  const labels = { create: '新增协议入口', edit: '编辑协议入口', enable: '启用协议入口', disable: '停用协议入口', delete: '删除协议入口' }
  const editing = action === 'create' || action === 'edit'
  const requiresPassword = action === 'create' && ['anytls', 'tuic', 'trojan', 'hysteria2', 'shadowsocks'].includes(protocol ?? '')
  const requiresUUID = action === 'create' && ['tuic', 'vmess', 'vless'].includes(protocol ?? '')
  const needsTarget = editing && protocol === 'direct'
  const supportsSubscription = editing && ['anytls', 'tuic', 'trojan', 'hysteria2', 'vless', 'vmess', 'shadowsocks'].includes(protocol ?? '')
  const validationReason = !editing ? '' :
    action === 'create' && !source ? '节点暂无可用的已启用协议模板，可切换至「从零生成新协议配置」标签页生成入站 JSON。' :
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
    const subHost = supportsSubscription ? subscriptionHost.trim() : ''
    const subSni = supportsSubscription ? serverName.trim() : ''
    const change: Schema['ProtocolChange'] = { action, tag: item?.tag ?? tag.trim(), base_hash: catalog.hash, ...(action === 'edit' && item?.tag !== tag.trim() ? { new_tag: tag.trim() } : {}), ...(subHost ? { subscription_host: subHost } : {}), ...(subSni ? { server_name: subSni } : {}), ...(editing ? { listen, port, ...(needsTarget ? { target_host: targetHost, target_port: targetPort } : {}) } : {}), ...(action === 'create' ? { source_tag: sourceTag, username, ...(requiresPassword ? { password } : {}), ...(requiresUUID ? { uuid } : {}) } : {}) }
    submit.mutate({ key, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } }, { onSuccess: () => { if (action === 'create') setSubmitted(true); else onClose() } })
  }
  const description = action === 'create'
    ? (createMode === 'scratch'
      ? '按向导参数从零生成 sing-box 入站 JSON 片段（含自动生成的安全密钥），写入节点后主控将自动发现。'
      : '基于现有入口模板创建新端口与独立凭据（请及时保存下方凭据，关闭后不再显示）。校验通过后会自动生效，失败时保持原配置不变。')
    : `操作入口「${item!.tag}」。${item!.managed && (action === 'delete' || action === 'disable') ? '停用或删除会从用户订阅移除该入口并撤销对应密码。' : '其他入口配置不受影响。'} 校验通过后生效，失败时自动恢复。`
  return <Dialog open onOpenChange={v => { if (!v && !submit.isPending) onClose() }}><DialogContent className="sm:max-w-xl"><DialogHeader><DialogTitle>{labels[action]}</DialogTitle><DialogDescription>{description}</DialogDescription></DialogHeader>
    {action === 'create' && !submitted && (
      <div className="mb-1">
        <Segmented
          block
          value={createMode}
          onChange={v => setCreateMode(v as 'template' | 'scratch')}
          options={[
            { label: '基于现有模板创建', value: 'template' },
            { label: '从零生成新协议配置', value: 'scratch' },
          ]}
        />
      </div>
    )}
    {action === 'create' && createMode === 'scratch' ? (
      <ScratchProtocolGenerator defaultHost={config.draft.public_host || ''} onClose={onClose} catalog={catalog} busy={busy || stale} error={submit.error?.message}
        onCreate={change => submit.mutate({ key, input: { kind: 'protocol_change', draft: config.draft, expected_version: config.version, inspection_id: '', protocol_change: change } }, { onSuccess: onClose })} />
    ) : (
      <form className="space-y-4" onSubmit={e => { e.preventDefault(); confirm() }}>
        {editing && <><div className="grid gap-4 sm:grid-cols-2">{action === 'create' && <div className="field sm:col-span-2"><Label>配置模板</Label>{submitted || submit.isPending ? <p>{source?.protocol.toUpperCase()} · {sourceTag}</p> : <FilterSelect label="配置模板" value={sourceTag} onChange={v => { setSourceTag(v); const s = sources.find(i => i.tag === v); setTargetHost(s?.target_host ?? ''); setTargetPort(s?.target_port || 443); setPassword('') }} options={sources.map(i => ({ value: i.tag, label: `${i.protocol.toUpperCase()} · ${i.tag}` }))} />}</div>}<div className="field"><Label htmlFor={`${id}-tag`}>入口标签</Label><Input id={`${id}-tag`} required maxLength={80} value={tag} readOnly={submitted || submit.isPending} onChange={e => setTag(e.target.value)} /></div><div className="field"><Label htmlFor={`${id}-port`}>监听端口</Label><Input id={`${id}-port`} required type="number" min={1} max={65535} value={port || ''} readOnly={submitted || submit.isPending} onChange={e => setPort(Number(e.target.value))} /></div><div className="field sm:col-span-2"><Label htmlFor={`${id}-listen`}>监听地址</Label><Input id={`${id}-listen`} required value={listen} readOnly={submitted || submit.isPending} onChange={e => setListen(e.target.value)} /><p className="text-xs text-muted-foreground">:: 同时监听 IPv6/IPv4；0.0.0.0 仅监听 IPv4。</p></div>{needsTarget && <><div className="field"><Label htmlFor={`${id}-target`}>转发目标地址</Label><Input id={`${id}-target`} required value={targetHost} readOnly={submitted || submit.isPending} onChange={e => setTargetHost(e.target.value)} /></div><div className="field"><Label htmlFor={`${id}-target-port`}>转发目标端口</Label><Input id={`${id}-target-port`} required type="number" min={1} max={65535} value={targetPort} readOnly={submitted || submit.isPending} onChange={e => setTargetPort(Number(e.target.value))} /></div></>}{action === 'create' && protocol !== 'direct' && <div className="field sm:col-span-2"><Label htmlFor={`${id}-username`}>本地用户名</Label><Input id={`${id}-username`} value={username} readOnly={submitted || submit.isPending} onChange={e => setUsername(e.target.value)} required /></div>}{requiresUUID && <div className="field sm:col-span-2"><Label htmlFor={`${id}-uuid`}>新入口 UUID</Label><Input id={`${id}-uuid`} value={uuid} readOnly={submitted || submit.isPending} onChange={e => setUUID(e.target.value)} required className="font-mono" /></div>}{requiresPassword && <div className="field sm:col-span-2"><Label htmlFor={`${id}-password`}>新入口密码{source?.method && ` · ${source.method}`}</Label><Input id={`${id}-password`} type={show ? 'text' : 'password'} autoComplete="new-password" required minLength={16} value={password} readOnly={submitted || submit.isPending} onChange={e => setPassword(e.target.value)} /><div className="flex gap-2"><Button type="button" variant="ghost" aria-pressed={show} onClick={() => setShow(!show)}>{show ? '隐藏密码' : '显示密码'}</Button><Button type="button" variant="outline" disabled={submitted || submit.isPending} onClick={() => { const size = source?.method.includes('aes-128') ? 16 : 32; setPassword(btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(size))))) }}>生成随机密码</Button></div></div>}</div></>}
        {supportsSubscription && <details className="rounded-lg border p-3 text-sm">
          <summary className="cursor-pointer">连接地址与 TLS 域名（可选）</summary>
          <div className="mt-3 grid gap-4 sm:grid-cols-2">
            <div className="field"><Label htmlFor={id + '-subscription-host'}>连接地址</Label><Input id={id + '-subscription-host'} placeholder={item?.managed ? '留空保持原地址' : defaultSubHost || '域名或公网 IP'} value={subscriptionHost} readOnly={submitted || submit.isPending} onChange={e => setSubscriptionHost(e.target.value)} /></div>
            <div className="field"><Label htmlFor={id + '-server-name'}>TLS 域名 SNI</Label><Input id={id + '-server-name'} placeholder="留空沿用入口配置" value={serverName} readOnly={submitted || submit.isPending} onChange={e => setServerName(e.target.value)} /></div>
          </div>
        </details>}
        {action === 'create' && supportsSubscription && <p className="text-xs text-muted-foreground">{defaultSubHost || subscriptionHost.trim() ? '节点组和整节点授权会包含新入口。' : '缺少公网地址，暂时无法为此入口分配用户。'}</p>}
        {validationReason && !submitted && !stale && <p className="text-xs text-muted-foreground">{validationReason}</p>}
        {stale && !submitted && !submit.isPending ? <p role="alert" className="field-error">协议配置已变化或读取失败，请关闭后重新核对入口。</p> : submit.error && <p role="alert" className="field-error">{submit.error.message}</p>}{submitted && <p role="status" className="notice">协议新增任务已提交，请在页面查看生效状态并保存上述凭据后关闭。</p>}
        <DialogFooter><Button type="button" variant="outline" disabled={submit.isPending} onClick={onClose}>{submitted ? '关闭' : '取消'}</Button>{!submitted && <Button type="submit" variant={action === 'delete' ? 'destructive' : 'default'} disabled={blocked}>{submit.isPending ? '正在提交…' : `确认${labels[action].slice(0, 2)}`}</Button>}</DialogFooter>
      </form>
    )}
  </DialogContent></Dialog>
}
