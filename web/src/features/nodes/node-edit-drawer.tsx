import { useCallback, useMemo, useRef, useState } from 'react'
import { Alert, Button as AntButton, Checkbox, Collapse, Drawer, Modal, Segmented, Select, Tag } from 'antd'
import { AlertTriangle, Globe, Info, Layers, Lock, Plus, Wallet } from '@/shared/ui/icons'
import type { Schema } from '@/api/types'
import { Label } from '@/shared/ui/label'
import { useIsMobile } from '@/shared/hooks/use-mobile'
import { isIPLiteral } from '@/shared/lib/firewall-hint'
import { subscriptionAddressModeOptions, type Billing, type Draft } from '@/shared/lib/node-draft'
import {
  computeNodeEditImpact,
  firstErrorTab,
  tabErrorCounts,
  validateNodeDraft,
  type NodeEditTab,
} from '@/shared/lib/node-edit-validation'
import { BillingEditor, Field } from './node-billing-editor'

const CREATE_GROUP_VALUE = '__sbctl_create_group__'

export interface NodeEditDrawerProps {
  open: boolean
  nodeId: string
  version: number
  initialDraft: Draft
  initialBilling: Billing
  draft: Draft
  billing: Billing
  allGroups: Schema['Group'][]
  nodeGroups: Schema['Group'][]
  activeUsersCount: number
  suggestedDomain?: string
  stale: boolean
  saving: boolean
  saveError: Error | null
  onDraftChange: (updater: (prev: Draft) => Draft) => void
  onBillingChange: (next: Billing) => void
  onSubmit: () => void
  onClose: () => void
}

export function NodeEditDrawer({
  open,
  nodeId,
  version,
  initialDraft,
  initialBilling,
  draft,
  billing,
  allGroups,
  nodeGroups,
  activeUsersCount,
  suggestedDomain = '',
  stale,
  saving,
  saveError,
  onDraftChange,
  onBillingChange,
  onSubmit,
  onClose,
}: NodeEditDrawerProps) {
  const isMobile = useIsMobile()
  const [activeTab, setActiveTab] = useState<NodeEditTab>('basic')
  const [mgmtOpen, setMgmtOpen] = useState(false)
  const [creatingGroup, setCreatingGroup] = useState(false)
  const [mgmtConfirmed, setMgmtConfirmed] = useState(false)
  const [attemptedSubmit, setAttemptedSubmit] = useState(false)
  const [billingErrors, setBillingErrors] = useState<Record<string, string>>({})
  const bodyRef = useRef<HTMLDivElement>(null)
  const hadOpenPopupOnEscRef = useRef(false)

  const multiGroup = nodeGroups.length > 1
  const groupLockedByUsers = !multiGroup && activeUsersCount > 0
  const canChangeGroup = !multiGroup && !groupLockedByUsers

  const draftErrors = useMemo(
    () => validateNodeDraft(draft, { checkGroupFields: canChangeGroup && creatingGroup }),
    [draft, canChangeGroup, creatingGroup],
  )
  const allErrors = useMemo(() => ({ ...draftErrors, ...billingErrors }), [draftErrors, billingErrors])
  const hasErrors = Object.keys(allErrors).length > 0
  const counts = useMemo(() => tabErrorCounts(allErrors), [allErrors])

  const impact = useMemo(
    () => computeNodeEditImpact(initialDraft, draft, initialBilling, billing),
    [initialDraft, draft, initialBilling, billing],
  )

  const getPopupContainer = useCallback(
    (trigger?: HTMLElement): HTMLElement =>
      bodyRef.current ?? (trigger?.closest('.ant-drawer-body') as HTMLElement | null) ?? document.body,
    [],
  )

  const effectiveMgmtOpen = mgmtOpen || Boolean(draftErrors.management_ip)

  const requestClose = () => {
    if (saving) return
    if (!impact.isDirty) {
      onClose()
      return
    }
    Modal.confirm({
      title: '放弃未保存的节点修改？',
      content: '关闭后本次编辑的内容将不会保存。',
      okText: '放弃修改',
      okButtonProps: { danger: true },
      cancelText: '继续编辑',
      centered: true,
      onOk: () => onClose(),
    })
  }

  const handleSave = () => {
    setAttemptedSubmit(true)
    if (hasErrors) {
      const targetTab = firstErrorTab(allErrors)
      if (targetTab) setActiveTab(targetTab)
      if (draftErrors.management_ip) setMgmtOpen(true)
      return
    }
    if (stale || saving || !impact.isDirty) return
    if (impact.mgmtIpChanged && !mgmtConfirmed) return
    onSubmit()
  }

  const groupSelectOptions = useMemo(() => {
    const items = allGroups.map(g => ({
      value: g.id,
      label: g.name ? `${g.name} (${g.id})` : g.id,
    }))
    if (draft.group_id && !items.some(i => i.value === draft.group_id)) {
      items.unshift({
        value: draft.group_id,
        label: draft.group_name ? `${draft.group_name} (${draft.group_id})` : draft.group_id,
      })
    }
    items.push({ value: CREATE_GROUP_VALUE, label: '+ 新建节点组…' })
    return items
  }, [allGroups, draft.group_id, draft.group_name])

  const subMode = draft.subscription_address_mode || 'dual_stack'
  const needV4 = subMode === 'ipv4_only'
  const needV6 = subMode === 'ipv6_only'
  const needAny = subMode === 'split_v4_v6'

  const showErr = (key: string) => (attemptedSubmit || Boolean(allErrors[key]) ? allErrors[key] : undefined)

  const sideEffectSummary = useMemo(() => {
    if (!impact.isDirty) {
      return { tone: 'muted' as const, text: '尚未修改任何配置。' }
    }
    if (impact.mgmtIpChanged) {
      return {
        tone: 'warning' as const,
        text: '高危变更：保存后将刷新 Agent 来源白名单并使旧认证失效，请确认新公网 IP 已放行。',
      }
    }
    if (impact.subscriptionChanged) {
      return {
        tone: 'info' as const,
        text: '将更新订阅直连地址：保存后自动刷新受影响用户订阅并触发节点健康检查。',
      }
    }
    if (impact.groupChanged) {
      return {
        tone: 'info' as const,
        text: '将调整节点所属分组，不影响现有在线连接。',
      }
    }
    return {
      tone: 'muted' as const,
      text: '仅更新节点基础资料与计费规则，不影响现有在线连接与用户订阅。',
    }
  }, [impact])

  const tabLabel = (tab: NodeEditTab, icon: React.ReactNode, textLabel: string) => (
    <span className="inline-flex items-center justify-center gap-1.5 min-w-0">
      <span className="hidden sm:inline-flex shrink-0">{icon}</span>
      <span className="truncate">{textLabel}</span>
      {counts[tab] > 0 && (
        <span
          aria-label={`${counts[tab]} 项待修正`}
          className="inline-flex size-4 shrink-0 items-center justify-center rounded-full bg-destructive text-[12px] leading-none text-destructive-foreground"
        >
          {counts[tab]}
        </span>
      )}
    </span>
  )

  return (
    <Drawer
      open={open}
      onClose={requestClose}
      placement="right"
      size={isMobile ? '100%' : 720}
      destroyOnHidden
      maskClosable={!saving}
      keyboard={!saving}
      title={
        <div className="space-y-0.5 min-w-0 pr-2">
          <div className="text-base font-semibold leading-snug truncate">
            <span>编辑节点设置</span>
            <span className="mx-1.5 text-muted-foreground">·</span>
            <span data-no-i18n="">{initialDraft.name || nodeId}</span>
          </div>
          <div className="text-xs font-normal text-muted-foreground leading-5">
            分区维护节点标识、订阅直连策略、月流量配额与续费成本；保存后按实际变更范围生效。
          </div>
        </div>
      }
      classNames={{ title: 'min-w-0 overflow-hidden' }}
      styles={{
        header: {
          padding: isMobile ? 'calc(12px + env(safe-area-inset-top)) 14px 12px' : '14px 20px',
          borderBottom: '1px solid var(--soft-border)',
        },
        body: { padding: 0, overflowY: 'auto' },
        footer: {
          padding: isMobile ? '12px 14px max(12px, env(safe-area-inset-bottom))' : '12px 20px',
          borderTop: '1px solid var(--soft-border)',
          background: 'var(--surface-head)',
        },
      }}
      footer={
        <div className="space-y-2.5" data-slot="node-edit-footer">
          {stale && (
            <Alert
              type="warning"
              role="alert"
              showIcon
              title="节点状态或版本已变化，请关闭后重新打开核对，避免覆盖新配置。"
            />
          )}
          {saveError && (
            <Alert
              type="error"
              role="alert"
              showIcon
              title={saveError.message}
            />
          )}
          {impact.mgmtIpChanged && (
            <div className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2">
              <Checkbox
                checked={mgmtConfirmed}
                onChange={e => setMgmtConfirmed(e.target.checked)}
              >
                <span className="text-xs text-foreground">
                  我已确认新的节点管理 IP 可连通主控且白名单已放行，接受 Agent 重新认证
                </span>
              </Checkbox>
            </div>
          )}
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="inline-flex items-start gap-1.5 text-xs min-w-0 flex-1">
              {sideEffectSummary.tone === 'warning' ? (
                <AlertTriangle size={14} className="text-warning shrink-0 mt-0.5" />
              ) : (
                <Info size={14} className={sideEffectSummary.tone === 'info' ? 'text-primary shrink-0 mt-0.5' : 'text-muted-foreground shrink-0 mt-0.5'} />
              )}
              <span className={sideEffectSummary.tone === 'warning' ? 'text-warning leading-5' : 'text-muted-foreground leading-5'}>
                {sideEffectSummary.text}
              </span>
            </div>
            <div className="flex items-center gap-2 ml-auto shrink-0">
              <AntButton disabled={saving} onClick={requestClose}>取消</AntButton>
              <AntButton
                type="primary"
                loading={saving}
                disabled={stale || saving || !impact.isDirty || (impact.mgmtIpChanged && !mgmtConfirmed)}
                onClick={handleSave}
              >
                保存更改
              </AntButton>
            </div>
          </div>
        </div>
      }
    >
      <div
        ref={bodyRef}
        data-slot="node-edit-body"
        className="relative @container p-4 sm:p-5 space-y-4"
        onKeyDownCapture={e => {
          if (e.key === 'Escape') {
            hadOpenPopupOnEscRef.current = Boolean(
              bodyRef.current?.querySelector('.ant-select-dropdown:not(.ant-select-dropdown-hidden), .ant-picker-dropdown:not(.ant-picker-dropdown-hidden), .ant-popover:not(.ant-popover-hidden)'),
            )
          }
        }}
        onKeyDown={e => {
          if (e.key === 'Escape' && hadOpenPopupOnEscRef.current) {
            e.stopPropagation()
            hadOpenPopupOnEscRef.current = false
          }
        }}
      >
        <Segmented
          block
          className="w-full"
          aria-label="节点设置分区"
          value={activeTab}
          onChange={v => setActiveTab(v as NodeEditTab)}
          options={[
            { value: 'basic', label: tabLabel('basic', <Layers size={14} />, '基础与分组') },
            { value: 'network', label: tabLabel('network', <Globe size={14} />, '公网与订阅') },
            { value: 'billing', label: tabLabel('billing', <Wallet size={14} />, '配额与成本') },
          ]}
        />

        <div hidden={activeTab !== 'basic'} className="space-y-4">
            <section className="rounded-xl border border-[var(--soft-border)] bg-card p-4 space-y-3.5">
              <div>
                <h3 className="text-sm font-semibold text-foreground">基础标识与展示</h3>
                <p className="text-xs text-muted-foreground mt-0.5 leading-5">
                  仅影响控制台展示、拓扑地图归属与默认订阅前缀，不中断现有连接。
                </p>
              </div>
              <div className="grid grid-cols-1 @lg:grid-cols-2 gap-x-4 gap-y-3.5">
                <div className="@lg:col-span-2">
                  <Field
                    name="edit-name"
                    label="节点名称"
                    value={draft.name}
                    required
                    placeholder="例如 香港 BGP 01"
                    hint="最多 80 个字符，用于列表展示与默认节点命名"
                    error={showErr('name')}
                    onChange={value => onDraftChange(d => ({ ...d, name: value }))}
                  />
                </div>
                <Field
                  name="edit-region"
                  label="地区代码"
                  value={draft.region}
                  required
                  placeholder="例如 hk / jp / sg / us"
                  hint="两位地区短码，驱动全局拓扑地图与地区聚合"
                  error={showErr('region')}
                  onChange={value => onDraftChange(d => ({ ...d, region: value }))}
                />
                <Field
                  name="edit-location"
                  label="位置描述"
                  value={draft.location}
                  required
                  placeholder="例如 香港 · 葵涌 Equinix"
                  hint="用于展示所在城市或机房位置"
                  error={showErr('location')}
                  onChange={value => onDraftChange(d => ({ ...d, location: value }))}
                />
              </div>
            </section>

            <section className="rounded-xl border border-[var(--soft-border)] bg-card p-4 space-y-3.5">
              <div>
                <h3 className="text-sm font-semibold text-foreground">所属节点组</h3>
                <p className="text-xs text-muted-foreground mt-0.5 leading-5">
                  决定节点可授权给哪些用户分组。如需跨组编排或重命名已有分组，请前往节点列表页「节点组管理」。
                </p>
              </div>

              {multiGroup ? (
                <div className="space-y-2.5">
                  <div className="flex flex-wrap gap-1.5" data-no-i18n="">
                    {nodeGroups.map(g => (
                      <Tag key={g.id} className="m-0">{g.name || g.id} ({g.id})</Tag>
                    ))}
                  </div>
                  <Alert
                    type="info"
                    showIcon
                    title="该节点已归属多个节点组，当前为只读展示；请在节点列表页「节点组管理」中调整成员关系。"
                  />
                </div>
              ) : groupLockedByUsers ? (
                <div className="space-y-2.5">
                  <div className="flex flex-wrap items-center gap-2 rounded-lg border border-[var(--soft-border)] bg-muted/40 px-3 py-2 text-xs text-foreground">
                    <Lock size={14} className="text-muted-foreground shrink-0" />
                    <span className="font-medium" data-no-i18n="">
                      {draft.group_name || draft.group_id}
                    </span>
                    <code className="text-muted-foreground">({draft.group_id})</code>
                  </div>
                  <p className="text-xs text-muted-foreground leading-5">
                    {`当前节点已有 ${activeUsersCount} 位活跃授权用户，无法直接更换节点组；如需调整归属或重命名分组，请先处理授权或前往「节点组管理」。`}
                  </p>
                </div>
              ) : (
                <div className="space-y-3.5">
                  <div className="field min-w-0">
                    <Label htmlFor="edit-group-select">选择节点组</Label>
                    <Select
                      id="edit-group-select"
                      aria-label="选择节点组"
                      className="w-full"
                      value={creatingGroup ? CREATE_GROUP_VALUE : draft.group_id}
                      getPopupContainer={getPopupContainer}
                      options={groupSelectOptions}
                      onChange={val => {
                        if (val === CREATE_GROUP_VALUE) {
                          setCreatingGroup(true)
                          onDraftChange(d => ({ ...d, group_id: '', group_name: '' }))
                          return
                        }
                        setCreatingGroup(false)
                        const matched = allGroups.find(g => g.id === val)
                        onDraftChange(d => ({
                          ...d,
                          group_id: val,
                          group_name: matched?.name || val,
                        }))
                      }}
                    />
                    <p className="text-xs text-muted-foreground leading-5">
                      选择已有分组或新建空白分组；若目标分组已有活跃用户，后端会拒绝迁移以保护现有授权。
                    </p>
                  </div>

                  {creatingGroup && (
                    <div className="rounded-lg border border-[var(--soft-border)] bg-[var(--surface-well)] p-3.5 space-y-3">
                      <div className="flex items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground">
                          <Plus size={14} />新建节点组并迁入此节点
                        </span>
                        <AntButton
                          size="small"
                          type="link"
                          onClick={() => {
                            setCreatingGroup(false)
                            onDraftChange(d => ({
                              ...d,
                              group_id: initialDraft.group_id,
                              group_name: initialDraft.group_name,
                            }))
                          }}
                        >
                          取消新建
                        </AntButton>
                      </div>
                      <div className="grid grid-cols-1 @lg:grid-cols-2 gap-x-4 gap-y-3">
                        <Field
                          name="edit-group-id"
                          label="新节点组 ID"
                          value={draft.group_id}
                          required
                          placeholder="例如 grp_hk_vip"
                          hint="小写字母开头，3–80 位，仅限字母、数字、下划线和短横线"
                          error={showErr('group_id')}
                          onChange={value => onDraftChange(d => ({ ...d, group_id: value }))}
                        />
                        <Field
                          name="edit-group-name"
                          label="新节点组名称"
                          value={draft.group_name}
                          required
                          placeholder="例如 香港 VIP 组"
                          hint="最多 80 个字符"
                          error={showErr('group_name')}
                          onChange={value => onDraftChange(d => ({ ...d, group_name: value }))}
                        />
                      </div>
                    </div>
                  )}
                </div>
              )}
            </section>

            <Collapse
              size="small"
              activeKey={effectiveMgmtOpen ? ['mgmt-ip'] : []}
              onChange={keys => setMgmtOpen(Array.isArray(keys) ? keys.includes('mgmt-ip') : keys === 'mgmt-ip')}
              items={[{
                key: 'mgmt-ip',
                label: (
                  <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 w-full pr-1 min-w-0">
                    <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-foreground">
                      <Lock size={14} className="shrink-0" />
                      <span>高级运维：节点管理 IP</span>
                    </span>
                    <code className="text-xs text-muted-foreground">
                      {draft.connection.address.trim() || '自动识别 / 留空'}
                    </code>
                  </div>
                ),
                children: (
                  <div className="space-y-3">
                    <Alert
                      type="warning"
                      showIcon
                      title="高风险控制通道参数：仅用于主控与节点 Agent 通信，不影响用户订阅连接地址。修改后会刷新 Agent 来源白名单并使旧认证失效。"
                    />
                    <Field
                      name="edit-management-address"
                      label="节点管理 IP"
                      value={draft.connection.address}
                      placeholder="例如 203.0.113.10（留空保留原值）"
                      hint="仅在 VPS 更换出口公网 IP 时更新；须为单播 IPv4 或 IPv6，且不可与其他节点重复。"
                      error={showErr('management_ip')}
                      inputClassName="font-mono text-xs"
                      onChange={value => {
                        setMgmtConfirmed(false)
                        onDraftChange(d => ({ ...d, connection: { ...d.connection, address: value } }))
                      }}
                    />
                  </div>
                ),
              }]}
            />
        </div>

        <div hidden={activeTab !== 'network'} className="space-y-4">
            <Alert
              type="info"
              showIcon
              title="地址层级说明：此处配置的是用户订阅中的节点直连地址；「节点管理 IP」位于基础页高级折叠项（仅控制 Agent 通道）；若配置了「中转与别名」，中转覆盖始终优先于此处生效。"
            />

            <section className="rounded-xl border border-[var(--soft-border)] bg-card p-4 space-y-4">
              <div>
                <h3 className="text-sm font-semibold text-foreground">公网接入地址与订阅双栈策略</h3>
                <p className="text-xs text-muted-foreground mt-0.5 leading-5">
                  支持同时维护主域名、IPv4 与 IPv6 地址；切换为拆条或单栈模式时自动保留原 TLS SNI，且复用同一用户凭据与流量统计。
                </p>
              </div>
              <div className="grid grid-cols-1 @lg:grid-cols-2 gap-x-4 gap-y-4">
                <div className="field min-w-0">
                  <Label htmlFor="edit-sub-mode">订阅地址模式</Label>
                  <Select
                    id="edit-sub-mode"
                    aria-label="选择订阅地址模式"
                    className="w-full"
                    value={subMode}
                    getPopupContainer={getPopupContainer}
                    onChange={value => onDraftChange(d => ({ ...d, subscription_address_mode: value as Draft['subscription_address_mode'] }))}
                    options={[...subscriptionAddressModeOptions]}
                  />
                  <p className="text-xs text-muted-foreground leading-5">
                    保存变动后将自动刷新已授权用户订阅并触发一次健康检查。
                  </p>
                </div>

                <div className="space-y-1 min-w-0">
                  <Field
                    name="edit-public-host"
                    label="公网主域名 / 地址"
                    value={draft.public_host}
                    placeholder="hk.example.com"
                    hint="双栈模式默认连接地址；更换时自动同步匹配旧地址的协议入口并保留 TLS SNI。"
                    error={showErr('public_host')}
                    onChange={value => onDraftChange(d => ({ ...d, public_host: value }))}
                  />
                  {suggestedDomain && isIPLiteral(draft.public_host) && draft.public_host.toLowerCase() !== suggestedDomain && (
                    <button
                      type="button"
                      className="text-xs text-[var(--link)] hover:underline"
                      onClick={() => onDraftChange(d => ({ ...d, public_host: suggestedDomain }))}
                    >
                      填入入口证书域名（{suggestedDomain}）
                    </button>
                  )}
                </div>

                <Field
                  name="edit-public-ipv4"
                  label="节点 IPv4 地址 / v4 域名"
                  value={draft.public_ipv4 ?? ''}
                  required={needV4}
                  badge={needAny ? '与 IPv6 至少填一项' : undefined}
                  placeholder="203.0.113.10 或 v4.hk.example.com"
                  hint="填写纯 IPv4 地址或仅解析 A 记录的域名"
                  error={showErr('public_ipv4')}
                  inputClassName="font-mono text-xs"
                  onChange={value => onDraftChange(d => ({ ...d, public_ipv4: value }))}
                />

                <Field
                  name="edit-public-ipv6"
                  label="节点 IPv6 地址 / v6 域名"
                  value={draft.public_ipv6 ?? ''}
                  required={needV6}
                  badge={needAny ? '与 IPv4 至少填一项' : undefined}
                  placeholder="2001:db8::1 或 v6.hk.example.com"
                  hint="填写纯 IPv6（无需方括号）或仅解析 AAAA 记录的域名"
                  error={showErr('public_ipv6')}
                  inputClassName="font-mono text-xs"
                  onChange={value => onDraftChange(d => ({ ...d, public_ipv6: value }))}
                />
              </div>
            </section>
        </div>

        <div hidden={activeTab !== 'billing'}>
          <BillingEditor
            key={`${nodeId}-${version}`}
            billing={billing}
            onChange={onBillingChange}
            getPopupContainer={getPopupContainer}
            financeCollapsible
            defaultFinanceOpen={false}
            showErrors={attemptedSubmit || Object.keys(billingErrors).length > 0}
            onErrorsChange={setBillingErrors}
          />
        </div>
      </div>
    </Drawer>
  )
}
