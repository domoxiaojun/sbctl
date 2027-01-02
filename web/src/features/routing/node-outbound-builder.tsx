import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button as AntButton, Checkbox, Input as AntInput, InputNumber, Popconfirm, Segmented, Select, Space, Tag } from 'antd'
import { BookmarkPlus, Check, Copy, Globe, KeyRound, Send, Upload } from '@/shared/ui/icons'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { useCopyFeedback } from '@/shared/hooks/use-copy-feedback'
import { fetchAllNodes } from '@/shared/lib/grants'
import { waitNodeJob } from '@/shared/lib/node-jobs'
import { buildOutboundSnippet, type OutboundBuilderKind } from '@/shared/lib/protocol-snippet'
import { toast } from '@/shared/lib/toast'
import { generateIdempotencyKey } from '@/shared/lib/format'

export function NodeOutboundBuilder({
  nodeId,
  outboundTags,
  busy,
  stale,
  outboundBusy,
  onPushOutbound,
}: {
  nodeId: string
  outboundTags: string[]
  busy: boolean
  stale: boolean
  outboundBusy: boolean
  onPushOutbound?: (tag: string, outbound: Record<string, unknown>) => void
}) {
  const [builderMode, setBuilderMode] = useState<'import' | 'pool' | 'relay' | 'external'>('import')
  const [importRaw, setImportRaw] = useState('')
  const [importAlsoSavePool, setImportAlsoSavePool] = useState(true)
  const [parsedImport, setParsedImport] = useState<Schema['ExternalOutboundParseResponse'] | null>(null)
  const [selectedImportIdx, setSelectedImportIdx] = useState<number>(0)
  const [poolSelectedId, setPoolSelectedId] = useState<string>('')
  const [poolTagOverride, setPoolTagOverride] = useState<string>('')
  const [relayTarget, setRelayTarget] = useState<string>('')
  const [obKind, setObKind] = useState<OutboundBuilderKind>('socks')
  const [obTag, setObTag] = useState('landing-out')
  const [obServer, setObServer] = useState('')
  const [obPort, setObPort] = useState(1080)
  const [obUser, setObUser] = useState('')
  const [obPass, setObPass] = useState('')
  const [obUuid, setObUuid] = useState('')
  const [obSni, setObSni] = useState('')
  const [obSsMethod, setObSsMethod] = useState('2022-blake3-aes-128-gcm')
  const [obRealityPub, setObRealityPub] = useState('')
  const [obRealitySid, setObRealitySid] = useState('')
  const [obWgPriv, setObWgPriv] = useState('')
  const [obWgPeerPub, setObWgPeerPub] = useState('')
  const [obMembers, setObMembers] = useState<string[]>([])
  const [obDetour, setObDetour] = useState('')
  const [obTplName, setObTplName] = useState('')
  const { copied, copy } = useCopyFeedback()
  const client = useQueryClient()

  const externalPoolQuery = useQuery({
    queryKey: ['external-outbounds'],
    queryFn: ({ signal }) => api.externalOutbounds(signal),
    enabled: builderMode === 'pool',
    staleTime: 15_000,
  })

  const parseImportMutation = useMutation({
    mutationFn: () => api.parseExternalOutbounds(importRaw),
    onSuccess: res => {
      setParsedImport(res)
      setSelectedImportIdx(0)
      if (res.items.length === 0) toast.warning('未解析出有效节点，请检查格式')
      else toast.success(`已识别 ${res.source_type} 格式，解析出 ${res.items.length} 条出站`)
    },
    onError: err => toast.error(err.message),
  })

  const pushFromPoolMutation = useMutation({
    mutationFn: async () => {
      if (!poolSelectedId) throw new Error('请选择外部节点')
      const res = await api.pushExternalOutbound(
        poolSelectedId,
        { node_ids: [nodeId], ...(poolTagOverride.trim() ? { tag: poolTagOverride.trim() } : {}) },
        generateIdempotencyKey(),
      )
      if (res.submitted.length > 0 && res.submitted[0].job_id) {
        await waitNodeJob(res.submitted[0].job_id)
      }
      return res
    },
    onSuccess: async res => {
      if (res.submitted.length > 0) {
        toast.success(`出站「${res.tag}」已下发并通过节点预检重载`)
        await Promise.all([
          client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
          client.invalidateQueries({ queryKey: ['node', nodeId] }),
          client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }),
        ])
      } else if (res.skipped.length > 0) {
        toast.error(res.skipped[0].error)
      }
    },
    onError: err => toast.error(err.message),
  })

  const nodesQuery = useQuery({
    queryKey: ['nodes', 'relay-targets'],
    queryFn: ({ signal }) => fetchAllNodes(signal),
    staleTime: 30_000,
  })
  const templatesQuery = useQuery({
    queryKey: ['protocol-templates'],
    queryFn: ({ signal }) => api.protocolTemplates(signal),
    staleTime: 30_000,
  })
  const outboundTemplates = useMemo(
    () => (templatesQuery.data?.items ?? []).filter(t => t.category === 'outbound'),
    [templatesQuery.data],
  )
  const relayOptions = useMemo(() => {
    const opts: Array<{ value: string; label: string; node: Schema['Node']; ep: NonNullable<Schema['Node']['managed_endpoints']>[number] }> = []
    for (const n of nodesQuery.data ?? []) {
      if (n.id === nodeId || n.enabled === false) continue
      for (const ep of n.managed_endpoints ?? []) {
        if (ep.retiring) continue
        if (!['vless', 'shadowsocks', 'hysteria2', 'anytls', 'tuic', 'trojan'].includes(ep.protocol)) continue
        opts.push({
          value: `${n.id}::${ep.inbound_id}`,
          label: `${n.name} (${n.region}) · ${ep.protocol.toUpperCase()} ${ep.server}:${ep.port}`,
          node: n,
          ep,
        })
      }
    }
    return opts
  }, [nodesQuery.data, nodeId])

  const wgKeygenMutation = useMutation({
    mutationFn: () => api.protocolKeygen({ kind: 'wireguard' }),
    onSuccess: res => {
      if (res.private_key) setObWgPriv(res.private_key)
      toast.success('已由后端生成 WireGuard X25519 密钥对')
    },
    onError: err => toast.error(err.message),
  })

  const selectedRelay = useMemo(
    () => relayOptions.find(o => o.value === relayTarget) ?? null,
    [relayOptions, relayTarget],
  )

  const generatedOutbound = useMemo(() => {
    if (builderMode === 'relay' && selectedRelay) {
      const proto = selectedRelay.ep.protocol
      const mappedKind: OutboundBuilderKind =
        proto === 'vless'
          ? 'vless_reality'
          : proto === 'hysteria2' || proto === 'tuic' || proto === 'anytls' || proto === 'trojan'
            ? proto
            : 'shadowsocks'
      return buildOutboundSnippet({
        kind: mappedKind,
        tag: obTag.trim() || `relay-${selectedRelay.node.id}`,
        server: selectedRelay.ep.server,
        port: selectedRelay.ep.port,
        sni: selectedRelay.ep.sni || selectedRelay.ep.server,
        uuid: obUuid,
        password: obPass,
        ssMethod: obSsMethod,
        realityPublicKey: obRealityPub,
        realityShortId: obRealitySid,
        detour: obDetour,
      })
    }
    return buildOutboundSnippet({
      kind: obKind,
      tag: obTag,
      server: obServer,
      port: obPort,
      username: obUser,
      password: obPass,
      uuid: obUuid,
      sni: obSni,
      ssMethod: obSsMethod,
      realityPublicKey: obRealityPub,
      realityShortId: obRealitySid,
      wgPrivateKey: obWgPriv,
      wgPeerPublicKey: obWgPeerPub,
      members: obMembers,
      detour: obDetour,
    })
  }, [builderMode, selectedRelay, obKind, obTag, obServer, obPort, obUser, obPass, obUuid, obSni, obSsMethod, obRealityPub, obRealitySid, obWgPriv, obWgPeerPub, obMembers, obDetour])

  const saveObTplMutation = useMutation({
    mutationFn: () => api.saveProtocolTemplate({
      name: obTplName.trim(),
      category: 'outbound',
      protocol: String(generatedOutbound.object.type || obKind),
      description: `出站落地模板 · ${obTag}`,
      config: generatedOutbound.object,
    }, generateIdempotencyKey()),
    onSuccess: async res => {
      setObTplName('')
      toast.success(`已保存出站模板「${res.item.name}」`)
      await client.invalidateQueries({ queryKey: ['protocol-templates'] })
    },
    onError: err => toast.error(err.message),
  })

  return (
    <div className="space-y-3 rounded-lg border bg-background p-3.5 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="mobile-scroll-x w-full sm:w-auto">
          <Segmented
            size="small"
            value={builderMode}
            onChange={v => setBuilderMode(v as 'import' | 'pool' | 'relay' | 'external')}
            options={[
              { label: '粘贴链接 / Clash / sing-box', value: 'import' },
              { label: '从全局外部节点池引入', value: 'pool' },
              { label: '面板节点中转', value: 'relay' },
              { label: '手动填写出站', value: 'external' },
            ]}
          />
        </div>
        {outboundTemplates.length > 0 && (
          <Space size={4} wrap>
            <span className="text-[11px] text-muted-foreground">出站模板：</span>
            {outboundTemplates.slice(0, 4).map(t => (
              <AntButton
                key={t.id}
                size="small"
                onClick={() => {
                  setBuilderMode('external')
                  const tp = String(t.config.type || 'socks')
                  const validKinds: OutboundBuilderKind[] = ['socks', 'http', 'wireguard', 'shadowsocks', 'hysteria2', 'tuic', 'anytls', 'trojan', 'naive', 'shadowtls', 'ssh', 'urltest', 'selector']
                  if (tp === 'vless') setObKind('vless_reality')
                  else if (validKinds.includes(tp as OutboundBuilderKind)) setObKind(tp as OutboundBuilderKind)
                  setObTag(String(t.config.tag || 'landing-out'))
                  setObServer(String(t.config.server || ''))
                  setObPort(Number(t.config.server_port || 443))
                  setObUser(String(t.config.username || t.config.user || ''))
                  setObPass(String(t.config.password || ''))
                  setObUuid(String(t.config.uuid || ''))
                  setObDetour(String(t.config.detour || ''))
                  const tlsCfg = (t.config.tls && typeof t.config.tls === 'object') ? t.config.tls as Record<string, unknown> : null
                  setObSni(String(tlsCfg?.server_name || ''))
                  const realityCfg = (tlsCfg?.reality && typeof tlsCfg.reality === 'object') ? tlsCfg.reality as Record<string, unknown> : null
                  if (realityCfg) {
                    setObRealityPub(String(realityCfg.public_key || ''))
                    setObRealitySid(String(realityCfg.short_id || ''))
                  }
                  if (Array.isArray(t.config.outbounds)) {
                    setObMembers(t.config.outbounds.map(x => String(x)).filter(Boolean))
                  }
                  toast.info(`已套用模板「${t.name}」`)
                }}
              >
                {t.name}
              </AntButton>
            ))}
          </Space>
        )}
      </div>

      {builderMode === 'import' ? (
        <div className="space-y-2.5">
          <div className="text-[11px] text-muted-foreground">
            直接粘贴单条/多条分享链接（vless/vmess/trojan/ss/hy2/tuic/anytls/socks5/http）、Base64 订阅、Clash YAML 或 sing-box JSON，解析后一键下发为本节点出站。
          </div>
          <AntInput.TextArea
            rows={4}
            className="font-mono text-xs"
            placeholder="粘贴节点分享链接、Base64、Clash proxies YAML 或 sing-box outbounds JSON..."
            value={importRaw}
            onChange={e => { setImportRaw(e.target.value); setParsedImport(null) }}
          />
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Checkbox checked={importAlsoSavePool} onChange={e => setImportAlsoSavePool(e.target.checked)}>
              <span className="text-xs">下发时同步保存到「全局外部落地池」以便其他节点复用</span>
            </Checkbox>
            <AntButton size="small" type="primary" ghost icon={<Upload size={12} />} loading={parseImportMutation.isPending} disabled={!importRaw.trim()} onClick={() => parseImportMutation.mutate()}>
              解析节点
            </AntButton>
          </div>
          {parsedImport && parsedImport.items.length > 0 && (() => {
            const chosen = parsedImport.items[selectedImportIdx] ?? parsedImport.items[0]
            return (
              <div className="space-y-2 rounded-md border bg-muted/15 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="font-medium">已识别 <Tag color="blue" className="!m-0">{parsedImport.source_type}</Tag> · 共 {parsedImport.items.length} 条</span>
                  {parsedImport.items.length > 1 && (
                    <Select
                      size="small"
                      className="w-full sm:w-64"
                      value={selectedImportIdx}
                      onChange={setSelectedImportIdx}
                      options={parsedImport.items.map((it, idx) => ({
                        value: idx,
                        label: `${it.name} [${it.protocol.toUpperCase()} ${it.server}:${it.port}]`,
                      }))}
                    />
                  )}
                </div>
                <pre className="max-h-40 overflow-auto rounded border bg-background p-2 font-mono text-[11px] leading-relaxed">
                  {JSON.stringify(chosen.outbound, null, 2)}
                </pre>
                {onPushOutbound && (
                  <div className="flex justify-end">
                    <Popconfirm
                      title={`确认下发出站「${chosen.tag}」至当前节点？`}
                      description="将执行 sing-box 预检并应用配置（服务会短暂重启）。"
                      okText="确认下发"
                      cancelText="取消"
                      disabled={busy || stale}
                      onConfirm={() => {
                        if (importAlsoSavePool) {
                          void api.createExternalOutbounds(
                            { items: [{ name: chosen.name, tag: chosen.tag, outbound: chosen.outbound }] },
                            generateIdempotencyKey(),
                          )
                            .then(() => client.invalidateQueries({ queryKey: ['external-outbounds'] }))
                            .catch(err => toast.warning(`已下发至节点，但同步保存到外部节点池失败：${err instanceof Error ? err.message : '请稍后重试'}`))
                        }
                        onPushOutbound(chosen.tag, chosen.outbound)
                      }}
                    >
                      <AntButton size="small" type="primary" icon={<Send size={11} />} loading={outboundBusy} disabled={busy || stale}>
                        直接下发「{chosen.tag}」至本节点
                      </AntButton>
                    </Popconfirm>
                  </div>
                )}
              </div>
            )
          })()}
        </div>
      ) : builderMode === 'pool' ? (
        <div className="space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
            <span>从全局外部落地池选择一个已有节点，直接下发为本节点的转发出口（凭据由后端解密安全下发）。</span>
            <span className="inline-flex items-center gap-1"><Globe size={12} />共 {externalPoolQuery.data?.total ?? 0} 个外部节点</span>
          </div>
          <div className="grid gap-2.5 sm:grid-cols-[minmax(0,1fr)_180px_auto] items-end">
            <div>
              <div className="mb-1 text-[11px] text-muted-foreground">选择全局外部落地节点</div>
              <Select
                size="small"
                className="w-full"
                loading={externalPoolQuery.isPending}
                placeholder={externalPoolQuery.data?.items.length ? '选择外部落地节点' : '外部节点池为空，可先去「节点 → 外部落地池」导入'}
                value={poolSelectedId || undefined}
                onChange={v => {
                  setPoolSelectedId(v)
                  const hit = externalPoolQuery.data?.items.find(x => x.id === v)
                  if (hit) setPoolTagOverride(hit.tag)
                }}
                options={(externalPoolQuery.data?.items ?? []).map(it => ({
                  value: it.id,
                  label: `${it.name} · ${it.protocol.toUpperCase()} ${it.server}:${it.port}${it.last_probe_status === 'ok' && it.last_probe_latency_ms != null ? ` (${it.last_probe_latency_ms}ms)` : ''}`,
                }))}
              />
            </div>
            <div>
              <div className="mb-1 text-[11px] text-muted-foreground">本节点出站标签 (tag)</div>
              <AntInput size="small" value={poolTagOverride} onChange={e => setPoolTagOverride(e.target.value)} placeholder="默认沿用池内 tag" />
            </div>
            <AntButton
              size="small"
              type="primary"
              icon={<Send size={11} />}
              loading={pushFromPoolMutation.isPending}
              disabled={!poolSelectedId || busy || stale}
              onClick={() => pushFromPoolMutation.mutate()}
            >
              推送至本节点
            </AntButton>
          </div>
        </div>
      ) : builderMode === 'relay' ? (
        <div className="grid gap-2.5 sm:grid-cols-2">
          <div className="sm:col-span-2">
            <div className="mb-1 flex items-center justify-between text-[11px] text-muted-foreground">
              <span>目标落地托管节点与入口（自动填充服务器/端口/SNI）</span>
              {nodesQuery.error && (
                <button type="button" onClick={() => { void nodesQuery.refetch() }} className="text-destructive hover:underline">
                  节点加载失败，点击重试
                </button>
              )}
            </div>
            <Select
              size="small"
              className="w-full"
              loading={nodesQuery.isPending}
              placeholder={relayOptions.length ? '选择本面板另一台节点的协议入口' : '暂无其他可用的落地托管节点，可切换至「手动填写出站」'}
              value={relayTarget || undefined}
              onChange={v => {
                setRelayTarget(v)
                const hit = relayOptions.find(o => o.value === v)
                if (hit) setObTag(`relay-${hit.node.id}`)
              }}
              options={relayOptions.map(o => ({ value: o.value, label: o.label }))}
            />
          </div>
          <div>
            <div className="mb-1 text-[11px] text-muted-foreground">出站标签 (tag)</div>
            <AntInput size="small" value={obTag} onChange={e => setObTag(e.target.value)} placeholder="relay-us-01" />
          </div>
          <div>
            <div className="mb-1 text-[11px] text-muted-foreground">链式前置出站 detour（可选）</div>
            <Select
              size="small"
              allowClear
              className="w-full"
              placeholder="直连落地（不填）或选前置出站"
              value={obDetour || undefined}
              onChange={v => setObDetour(v ?? '')}
              options={outboundTags.map(t => ({ value: t, label: t }))}
            />
          </div>
          {selectedRelay?.ep.protocol === 'tuic' ? (
            <>
              <div>
                <div className="mb-1 text-[11px] text-muted-foreground">TUIC UUID（目标节点用户 UUID）</div>
                <AntInput size="small" value={obUuid} onChange={e => setObUuid(e.target.value)} placeholder="粘贴用户 UUID" />
              </div>
              <div>
                <div className="mb-1 text-[11px] text-muted-foreground">TUIC 密码</div>
                <AntInput size="small" value={obPass} onChange={e => setObPass(e.target.value)} placeholder="粘贴用户密码" />
              </div>
            </>
          ) : (
            <div>
              <div className="mb-1 text-[11px] text-muted-foreground">凭据 UUID / 密码（填入目标节点任一有效用户凭据）</div>
              <AntInput size="small" value={obPass || obUuid} onChange={e => { setObPass(e.target.value); setObUuid(e.target.value) }} placeholder="粘贴目标落地节点的 UUID 或密码" />
            </div>
          )}
          {selectedRelay?.ep.protocol === 'shadowsocks' && (
            <div>
              <div className="mb-1 text-[11px] text-muted-foreground">Shadowsocks 加密套件</div>
              <Select
                size="small"
                className="w-full"
                value={obSsMethod}
                onChange={setObSsMethod}
                options={[
                  { value: '2022-blake3-aes-128-gcm', label: '2022-blake3-aes-128-gcm' },
                  { value: '2022-blake3-aes-256-gcm', label: '2022-blake3-aes-256-gcm' },
                  { value: '2022-blake3-chacha20-poly1305', label: '2022-blake3-chacha20-poly1305' },
                  { value: 'aes-256-gcm', label: 'aes-256-gcm' },
                  { value: 'aes-128-gcm', label: 'aes-128-gcm' },
                  { value: 'chacha20-ietf-poly1305', label: 'chacha20-ietf-poly1305' },
                ]}
              />
            </div>
          )}
          {(!selectedRelay || selectedRelay.ep.protocol === 'vless') && (
            <div>
              <div className="mb-1 text-[11px] text-muted-foreground">Reality 公钥 / ShortID（VLESS Reality 必填）</div>
              <Space.Compact size="small" className="w-full">
                <AntInput value={obRealityPub} onChange={e => setObRealityPub(e.target.value)} placeholder="public_key" />
                <AntInput value={obRealitySid} onChange={e => setObRealitySid(e.target.value)} placeholder="short_id" style={{ width: 110 }} />
              </Space.Compact>
            </div>
          )}
        </div>
      ) : (
        <div className="grid gap-2.5 sm:grid-cols-3">
          <div>
            <div className="mb-1 text-[11px] text-muted-foreground">落地协议类型</div>
            <Select
              size="small"
              className="w-full"
              value={obKind}
              onChange={v => setObKind(v as OutboundBuilderKind)}
              options={[
                { value: 'socks', label: 'SOCKS5 代理' },
                { value: 'http', label: 'HTTP/HTTPS 代理' },
                { value: 'wireguard', label: 'WireGuard / WARP' },
                { value: 'vless_reality', label: 'VLESS Reality' },
                { value: 'shadowsocks', label: 'Shadowsocks 2022' },
                { value: 'hysteria2', label: 'Hysteria2' },
                { value: 'tuic', label: 'TUIC v5' },
                { value: 'anytls', label: 'AnyTLS' },
                { value: 'trojan', label: 'Trojan' },
                { value: 'naive', label: 'NaiveProxy' },
                { value: 'shadowtls', label: 'ShadowTLS v3' },
                { value: 'ssh', label: 'SSH 隧道出站' },
                { value: 'urltest', label: 'URLTest 自动测速故障转移组' },
                { value: 'selector', label: 'Selector 手动策略组' },
              ]}
            />
          </div>
          <div>
            <div className="mb-1 text-[11px] text-muted-foreground">出站标签 (tag)</div>
            <AntInput size="small" value={obTag} onChange={e => setObTag(e.target.value)} placeholder="warp-out" />
          </div>
          <div>
            <div className="mb-1 text-[11px] text-muted-foreground">前置链式 detour（可选）</div>
            <Select
              size="small"
              allowClear
              className="w-full"
              placeholder="无"
              disabled={obKind === 'urltest' || obKind === 'selector'}
              value={obDetour || undefined}
              onChange={v => setObDetour(v ?? '')}
              options={outboundTags.map(t => ({ value: t, label: t }))}
            />
          </div>
          {(obKind === 'urltest' || obKind === 'selector') ? (
            <div className="sm:col-span-3">
              <div className="mb-1 text-[11px] text-muted-foreground">策略组成员出站（多选）</div>
              <Select
                mode="multiple"
                size="small"
                className="w-full"
                placeholder="选择参与自动测速或切换的出站 tag"
                value={obMembers}
                onChange={setObMembers}
                options={outboundTags.map(t => ({ value: t, label: t }))}
              />
            </div>
          ) : (
            <>
              <div className="sm:col-span-2">
                <div className="mb-1 text-[11px] text-muted-foreground">目标服务器地址</div>
                <AntInput size="small" value={obServer} onChange={e => setObServer(e.target.value)} placeholder="例如：1.2.3.4 或 engage.cloudflareclient.com" />
              </div>
              <div>
                <div className="mb-1 text-[11px] text-muted-foreground">端口</div>
                <InputNumber size="small" min={1} max={65535} style={{ width: '100%' }} value={obPort} onChange={v => setObPort(Number(v) || 443)} />
              </div>
            </>
          )}
          {(obKind === 'socks' || obKind === 'http') && (
            <>
              <div>
                <div className="mb-1 text-[11px] text-muted-foreground">用户名（可选）</div>
                <AntInput size="small" value={obUser} onChange={e => setObUser(e.target.value)} />
              </div>
              <div className="sm:col-span-2">
                <div className="mb-1 text-[11px] text-muted-foreground">密码（可选）</div>
                <AntInput size="small" value={obPass} onChange={e => setObPass(e.target.value)} />
              </div>
            </>
          )}
          {obKind === 'wireguard' && (
            <>
              <div className="sm:col-span-2">
                <div className="mb-1 text-[11px] text-muted-foreground">WireGuard 私钥</div>
                <Space.Compact size="small" className="w-full">
                  <AntInput value={obWgPriv} onChange={e => setObWgPriv(e.target.value)} placeholder="私钥或点击右侧生成" />
                  <AntButton icon={<KeyRound size={11} />} loading={wgKeygenMutation.isPending} onClick={() => wgKeygenMutation.mutate()}>生成</AntButton>
                </Space.Compact>
              </div>
              <div>
                <div className="mb-1 text-[11px] text-muted-foreground">对端公钥</div>
                <AntInput size="small" value={obWgPeerPub} onChange={e => setObWgPeerPub(e.target.value)} placeholder="peer_public_key" />
              </div>
            </>
          )}
          {(obKind === 'shadowsocks' || obKind === 'hysteria2' || obKind === 'vless_reality' || obKind === 'tuic' || obKind === 'anytls' || obKind === 'trojan' || obKind === 'naive' || obKind === 'shadowtls' || obKind === 'ssh') && (
            <>
              {(obKind === 'tuic' || obKind === 'vless_reality') && (
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">UUID</div>
                  <AntInput size="small" value={obUuid} onChange={e => setObUuid(e.target.value)} placeholder="粘贴或输入 UUID" />
                </div>
              )}
              {(obKind === 'naive' || obKind === 'ssh') && (
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">用户名</div>
                  <AntInput size="small" value={obUser} onChange={e => setObUser(e.target.value)} placeholder={obKind === 'ssh' ? 'root' : '用户名'} />
                </div>
              )}
              {obKind !== 'vless_reality' && (
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">{obKind === 'ssh' ? '密码（可选）' : '密码'}</div>
                  <AntInput size="small" value={obPass} onChange={e => setObPass(e.target.value)} placeholder="输入连接密码" />
                </div>
              )}
              {obKind === 'shadowsocks' && (
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">加密套件</div>
                  <Select
                    size="small"
                    className="w-full"
                    value={obSsMethod}
                    onChange={setObSsMethod}
                    options={[
                      { value: '2022-blake3-aes-128-gcm', label: '2022-blake3-aes-128-gcm' },
                      { value: '2022-blake3-aes-256-gcm', label: '2022-blake3-aes-256-gcm' },
                      { value: '2022-blake3-chacha20-poly1305', label: '2022-blake3-chacha20-poly1305' },
                      { value: 'aes-256-gcm', label: 'aes-256-gcm' },
                      { value: 'aes-128-gcm', label: 'aes-128-gcm' },
                      { value: 'chacha20-ietf-poly1305', label: 'chacha20-ietf-poly1305' },
                    ]}
                  />
                </div>
              )}
              {obKind !== 'ssh' && obKind !== 'shadowsocks' && (
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">TLS SNI（可选）</div>
                  <AntInput size="small" value={obSni} onChange={e => setObSni(e.target.value)} placeholder="www.microsoft.com" />
                </div>
              )}
              {obKind === 'vless_reality' && (
                <div>
                  <div className="mb-1 text-[11px] text-muted-foreground">Reality 公钥 / ShortID</div>
                  <Space.Compact size="small" className="w-full">
                    <AntInput value={obRealityPub} onChange={e => setObRealityPub(e.target.value)} placeholder="public_key" />
                    <AntInput value={obRealitySid} onChange={e => setObRealitySid(e.target.value)} placeholder="sid" style={{ width: 90 }} />
                  </Space.Compact>
                </div>
              )}
            </>
          )}
        </div>
      )}

      {(builderMode === 'relay' || builderMode === 'external') && (
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-medium text-foreground">生成的 sing-box outbound JSON（可直接下发节点应用，或复制使用）</span>
            <Space size={6} wrap>
              <AntInput size="small" style={{ width: 150 }} placeholder="模板名（可选保存）" value={obTplName} onChange={e => setObTplName(e.target.value)} />
              <AntButton size="small" icon={<BookmarkPlus size={11} />} disabled={!obTplName.trim()} loading={saveObTplMutation.isPending} onClick={() => saveObTplMutation.mutate()}>
                存模板
              </AntButton>
              <AntButton size="small" icon={copied ? <Check size={11} /> : <Copy size={11} />} onClick={() => copy(generatedOutbound.json, '已复制 sing-box 出站 JSON')}>
                {copied ? '已复制' : '复制 JSON'}
              </AntButton>
              {onPushOutbound && (
                <Popconfirm
                  title={`确认直接下发出站「${String(generatedOutbound.object.tag ?? obTag).trim()}」？`}
                  description="将执行 sing-box 预检并重启服务生效（预检失败会自动回滚）。"
                  okText="确认下发"
                  cancelText="取消"
                  disabled={busy || stale || !String(generatedOutbound.object.tag ?? '').trim()}
                  onConfirm={() => {
                    if (/<[A-Z0-9_]+>/.test(generatedOutbound.json)) {
                      toast.error('出站配置仍包含未填写的占位符（如 <PASSWORD> / <UUID>），请先补齐凭据再下发。')
                      return
                    }
                    onPushOutbound(String(generatedOutbound.object.tag ?? obTag).trim(), generatedOutbound.object)
                  }}
                >
                  <AntButton
                    size="small"
                    type="primary"
                    icon={<Send size={11} />}
                    loading={outboundBusy}
                    disabled={busy || stale || !String(generatedOutbound.object.tag ?? '').trim()}
                  >
                    直接下发至节点
                  </AntButton>
                </Popconfirm>
              )}
            </Space>
          </div>
          <pre className="max-h-44 overflow-auto rounded-md border bg-muted/30 p-2.5 font-mono text-[11px] leading-relaxed select-all">
            {generatedOutbound.json}
          </pre>
        </div>
      )}
    </div>
  )
}
