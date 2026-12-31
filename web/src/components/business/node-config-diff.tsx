import { useEffect, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, Button as AntButton, Empty, Popconfirm, Segmented, Select, Space, Switch, Tag } from 'antd'
import { Check, Copy, GitCompareArrows, RefreshCw, RotateCcw } from 'lucide-react'
import { api } from '@/api/client'
import type { Schema } from '@/api/types'
import { DataState } from './common'
import { useCopyFeedback } from '@/hooks/use-copy-feedback'
import { formatTime, generateIdempotencyKey } from '@/lib/format'
import { waitNodeJob } from '@/lib/node-jobs'
import { toast } from '@/lib/toast'

type HistoryItem = Schema['NodeConfigHistoryItem']
type SectionFilter = 'all' | 'inbounds' | 'route' | 'dns' | 'log' | 'ntp'
type RollbackSection = 'route' | 'dns' | 'log' | 'ntp'

type DiffLine = {
  kind: 'same' | 'add' | 'del'
  leftNo: number | null
  rightNo: number | null
  text: string
}

const SECTION_OPTIONS: { value: SectionFilter; label: string }[] = [
  { value: 'all', label: '全部配置' },
  { value: 'inbounds', label: '协议入口' },
  { value: 'route', label: '路由' },
  { value: 'dns', label: 'DNS' },
  { value: 'log', label: '日志' },
  { value: 'ntp', label: 'NTP' },
]

function extractSectionPretty(config: Record<string, unknown>, section: SectionFilter): string {
  if (section === 'all') return JSON.stringify(config ?? {}, null, 2)
  const val = config?.[section]
  return JSON.stringify(val ?? null, null, 2)
}

function computeLineDiff(leftText: string, rightText: string): DiffLine[] {
  const a = leftText === '' ? [] : leftText.split('\n')
  const b = rightText === '' ? [] : rightText.split('\n')

  // Guard DP memory/CPU on extraordinarily large configs (> 1200 lines each).
  if (a.length * b.length > 1_200_000) {
    const out: DiffLine[] = []
    const maxLen = Math.max(a.length, b.length)
    for (let i = 0; i < maxLen; i++) {
      if (i < a.length && i < b.length && a[i] === b[i]) {
        out.push({ kind: 'same', leftNo: i + 1, rightNo: i + 1, text: a[i] })
      } else {
        if (i < a.length) out.push({ kind: 'del', leftNo: i + 1, rightNo: null, text: a[i] })
        if (i < b.length) out.push({ kind: 'add', leftNo: null, rightNo: i + 1, text: b[i] })
      }
    }
    return out
  }

  const m = a.length
  const n = b.length
  const dp = new Int32Array((m + 1) * (n + 1))
  const stride = n + 1
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      if (a[i] === b[j]) {
        dp[i * stride + j] = dp[(i + 1) * stride + (j + 1)] + 1
      } else {
        const down = dp[(i + 1) * stride + j]
        const right = dp[i * stride + (j + 1)]
        dp[i * stride + j] = down >= right ? down : right
      }
    }
  }

  const result: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      result.push({ kind: 'same', leftNo: i + 1, rightNo: j + 1, text: a[i] })
      i++
      j++
    } else if (dp[(i + 1) * stride + j] >= dp[i * stride + (j + 1)]) {
      result.push({ kind: 'del', leftNo: i + 1, rightNo: null, text: a[i] })
      i++
    } else {
      result.push({ kind: 'add', leftNo: null, rightNo: j + 1, text: b[j] })
      j++
    }
  }
  while (i < m) {
    result.push({ kind: 'del', leftNo: i + 1, rightNo: null, text: a[i] })
    i++
  }
  while (j < n) {
    result.push({ kind: 'add', leftNo: null, rightNo: j + 1, text: b[j] })
    j++
  }
  return result
}

function sourceLabel(source: HistoryItem['source']) {
  return source === 'controller' ? '主控下发' : '外部修改'
}

function isRollbackSection(s: SectionFilter): s is RollbackSection {
  return s === 'route' || s === 'dns' || s === 'log' || s === 'ntp'
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

export function NodeConfigDiff({ nodeId }: { nodeId: string }) {
  const client = useQueryClient()
  const query = useQuery({
    queryKey: ['node-config-history', nodeId],
    queryFn: ({ signal }) => api.nodeConfigHistory(nodeId, signal),
    staleTime: 15_000,
  })
  const items = useMemo(() => query.data?.items ?? [], [query.data])
  const [section, setSection] = useState<SectionFilter>('all')
  const [changesOnly, setChangesOnly] = useState(true)
  const [pickedBaseId, setPickedBaseId] = useState<number | null>(null)
  const [pickedTargetId, setPickedTargetId] = useState<number | null>(null)
  const { copied, copy } = useCopyFeedback()

  const targetItem = items.find(i => i.id === pickedTargetId) ?? items[0] ?? null
  const baseItem = items.find(i => i.id === pickedBaseId) ?? items[1] ?? items[0] ?? null

  const rollbackSection = isRollbackSection(section) ? section : null
  const rollbackContent = rollbackSection && baseItem && isPlainObject(baseItem.config?.[rollbackSection])
    ? baseItem.config[rollbackSection] as Record<string, unknown>
    : null
  const rollbackSectionLabel = SECTION_OPTIONS.find(o => o.value === section)?.label ?? section

  const changedSafeSections = useMemo(() => {
    if (!baseItem || !targetItem || baseItem.id === targetItem.id) return [] as RollbackSection[]
    const candidates: RollbackSection[] = ['route', 'dns', 'log', 'ntp']
    return candidates.filter(sec => {
      const left = baseItem.config?.[sec]
      const right = targetItem.config?.[sec]
      if (!isPlainObject(left)) return false
      return JSON.stringify(left) !== JSON.stringify(right ?? null)
    })
  }, [baseItem, targetItem])

  const abortRef = useRef<AbortController | null>(null)
  useEffect(() => () => { abortRef.current?.abort() }, [])

  const rollback = useMutation({
    mutationFn: async (targets?: RollbackSection[]) => {
      if (!baseItem) throw new Error('请选择要恢复的基准快照')
      const list: RollbackSection[] = targets && targets.length > 0
        ? targets
        : rollbackSection
          ? [rollbackSection]
          : []
      if (list.length === 0) throw new Error('所选快照不包含可回滚的片段配置')
      abortRef.current?.abort()
      const ctrl = new AbortController()
      abortRef.current = ctrl
      for (const sec of list) {
        if (ctrl.signal.aborted) throw new DOMException('Aborted', 'AbortError')
        const content = baseItem.config?.[sec]
        if (!isPlainObject(content) && !Array.isArray(content)) continue
        const cfg = await api.nodeConfig(nodeId, ctrl.signal)
        const readAccepted = await api.submitNodeJob({
          kind: 'config',
          expected_version: cfg.version,
          inspection_id: '',
          draft: cfg.draft,
        }, generateIdempotencyKey())
        const readJob = await waitNodeJob(readAccepted.job_id, { signal: ctrl.signal })
        const rawRes = readJob.result
        const hashVal = rawRes && typeof rawRes === 'object' && 'hash' in rawRes && typeof (rawRes as { hash?: unknown }).hash === 'string'
          ? (rawRes as { hash: string }).hash
          : ''
        if (!hashVal) throw new Error('无法读取节点当前配置基线哈希')
        const applyAccepted = await api.submitNodeJob({
          kind: 'config_change',
          expected_version: cfg.version,
          inspection_id: '',
          draft: cfg.draft,
          config_change: {
            base_hash: hashVal,
            section: sec,
            content,
          },
        }, generateIdempotencyKey())
        await waitNodeJob(applyAccepted.job_id, { signal: ctrl.signal })
      }
      const labels = list.map(s => SECTION_OPTIONS.find(o => o.value === s)?.label ?? s).join(' / ')
      return { section: labels, eventSeq: baseItem.event_seq }
    },
    onSuccess: async res => {
      toast.success(`已将「${res.section}」回滚至快照 #${res.eventSeq}（已完成预检并生效）`)
      await Promise.all([
        client.invalidateQueries({ queryKey: ['node-config-history', nodeId] }),
        client.invalidateQueries({ queryKey: ['node-config', nodeId] }),
        client.invalidateQueries({ queryKey: ['node', nodeId] }),
        client.invalidateQueries({ queryKey: ['node-jobs', nodeId] }),
      ])
    },
    onError: error => {
      toast.error(error.message)
    },
  })

  const { lines, added, removed } = useMemo(() => {
    if (!baseItem || !targetItem) return { lines: [] as DiffLine[], added: 0, removed: 0 }
    const leftText = extractSectionPretty(baseItem.config, section)
    const rightText = extractSectionPretty(targetItem.config, section)
    const diff = computeLineDiff(leftText, rightText)
    let add = 0
    let del = 0
    for (const line of diff) {
      if (line.kind === 'add') add++
      else if (line.kind === 'del') del++
    }
    return { lines: diff, added: add, removed: del }
  }, [baseItem, targetItem, section])

  const displayLines = useMemo(() => {
    if (!changesOnly || (added === 0 && removed === 0)) return lines.map((line, index) => ({ type: 'line' as const, line, key: index }))
    const keep = new Uint8Array(lines.length)
    for (let i = 0; i < lines.length; i++) {
      if (lines[i].kind !== 'same') {
        for (let k = Math.max(0, i - 3); k <= Math.min(lines.length - 1, i + 3); k++) keep[k] = 1
      }
    }
    const out: ({ type: 'line'; line: DiffLine; key: number } | { type: 'gap'; skipped: number; key: string })[] = []
    let idx = 0
    while (idx < lines.length) {
      if (keep[idx]) {
        out.push({ type: 'line', line: lines[idx], key: idx })
        idx++
      } else {
        const start = idx
        while (idx < lines.length && !keep[idx]) idx++
        out.push({ type: 'gap', skipped: idx - start, key: `gap-${start}` })
      }
    }
    return out
  }, [lines, changesOnly, added, removed])

  const formatOption = (item: HistoryItem, index: number) => ({
    value: item.id,
    label: `${index === 0 ? '[最新] ' : ''}${formatTime(item.created_at, true)} · ${sourceLabel(item.source)} (${item.semantic_hash.slice(0, 8)})`,
  })

  const copyUnified = () => {
    const unified = lines.map(l => `${l.kind === 'add' ? '+' : l.kind === 'del' ? '-' : ' '} ${l.text}`).join('\n')
    copy(unified, '已复制配置差异内容')
  }

  if (query.isPending || query.error) {
    return <DataState loading={query.isPending} error={query.error} retry={() => query.refetch()} />
  }

  if (items.length === 0) {
    return (
      <Empty
        image={Empty.PRESENTED_IMAGE_SIMPLE}
        description="节点尚无已同步的配置快照，请等待 Agent 首次同步或在「在线编辑」中读取配置。"
      />
    )
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <div className="flex flex-wrap items-center gap-2">
          <GitCompareArrows size={14} className="text-primary" />
          <span>已归档最近 {items.length} 个配置快照（最多保留 20 份，密码 / UUID / 私钥均已在服务端脱敏）。</span>
        </div>
        <Space size={6} wrap>
          {rollbackSection && rollbackContent && baseItem && targetItem && baseItem.id !== targetItem.id && (
            <Popconfirm
              title={`恢复基准快照 #${baseItem.event_seq} 的「${rollbackSectionLabel}」配置？`}
              description="将通过节点预检（sing-box check）并热重载生效；若预检失败节点将自动回滚。"
              okText="确认恢复"
              cancelText="取消"
              onConfirm={() => rollback.mutate([rollbackSection])}
            >
              <AntButton size="small" type="primary" ghost icon={<RotateCcw size={12} />} loading={rollback.isPending}>
                恢复旧版「{rollbackSectionLabel}」
              </AntButton>
            </Popconfirm>
          )}
          {section === 'all' && changedSafeSections.length > 0 && baseItem && (
            <Popconfirm
              title={`一键回滚基准快照 #${baseItem.event_seq} 的 ${changedSafeSections.length} 个差异片段？`}
              description={`将依次校验并恢复：${changedSafeSections.map(s => SECTION_OPTIONS.find(o => o.value === s)?.label ?? s).join('、')}。`}
              okText="确认一键回滚"
              cancelText="取消"
              onConfirm={() => rollback.mutate(changedSafeSections)}
            >
              <AntButton size="small" type="primary" ghost icon={<RotateCcw size={12} />} loading={rollback.isPending}>
                一键回滚差异片段 ({changedSafeSections.length})
              </AntButton>
            </Popconfirm>
          )}
          <AntButton size="small" icon={<RefreshCw size={12} />} loading={query.isFetching} onClick={() => { void query.refetch() }}>
            刷新历史
          </AntButton>
          <AntButton size="small" icon={copied ? <Check size={12} /> : <Copy size={12} />} onClick={copyUnified}>
            {copied ? '已复制' : '复制 Diff'}
          </AntButton>
        </Space>
      </div>
      {rollback.error && <Alert type="error" showIcon title={rollback.error.message} />}
      {rollback.isSuccess && (
        <Alert
          type="success"
          role="status"
          showIcon
          title={`已成功将「${rollback.data.section}」恢复为快照 #${rollback.data.eventSeq} 的配置。`}
        />
      )}

      <div className="grid gap-3 md:grid-cols-2">
        <div className="space-y-1">
          <label className="text-xs font-medium text-muted-foreground">基准版本（旧）</label>
          <Select
            className="w-full"
            aria-label="基准配置版本"
            value={baseItem?.id}
            onChange={setPickedBaseId}
            options={items.map(formatOption)}
          />
        </div>
        <div className="space-y-1">
          <label className="text-xs font-medium text-muted-foreground">对比版本（新）</label>
          <Select
            className="w-full"
            aria-label="对比配置版本"
            value={targetItem?.id}
            onChange={setPickedTargetId}
            options={items.map(formatOption)}
          />
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented
          size="small"
          value={section}
          onChange={v => setSection(v as SectionFilter)}
          options={SECTION_OPTIONS}
        />
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <Space size={4}>
            {items.length < 2 ? (
              <Tag className="!m-0">当前仅 1 份基准快照</Tag>
            ) : added === 0 && removed === 0 ? (
              <Tag color="default" className="!m-0">所选范围无差异</Tag>
            ) : (
              <>
                <Tag color="success" className="!m-0 tabular-nums">+{added} 行</Tag>
                <Tag color="error" className="!m-0 tabular-nums">-{removed} 行</Tag>
              </>
            )}
          </Space>
          <label className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground">
            <Switch size="small" checked={changesOnly} onChange={setChangesOnly} />
            <span>仅看变更上下文</span>
          </label>
        </div>
      </div>

      <div className="max-h-[460px] overflow-auto rounded-lg border bg-muted/15 font-mono text-xs leading-5" aria-label="配置版本差异视图">
        {displayLines.map(entry => {
          if (entry.type === 'gap') {
            return (
              <div key={entry.key} className="border-y bg-muted/45 px-3 py-1 text-center text-[11px] text-muted-foreground">
                ··· 已折叠 {entry.skipped} 行相同内容 ···
              </div>
            )
          }
          const { line } = entry
          const rowClass =
            line.kind === 'add'
              ? 'bg-emerald-500/12 text-emerald-700 dark:text-emerald-300'
              : line.kind === 'del'
                ? 'bg-rose-500/12 text-rose-700 dark:text-rose-300'
                : 'text-foreground/85'
          const marker = line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '
          return (
            <div key={entry.key} className={`grid grid-cols-[2.75rem_2.75rem_1.25rem_minmax(0,1fr)] px-2 ${rowClass}`}>
              <span className="select-none pr-2 text-right text-[10px] text-muted-foreground/70">{line.leftNo ?? ''}</span>
              <span className="select-none pr-2 text-right text-[10px] text-muted-foreground/70">{line.rightNo ?? ''}</span>
              <span className="select-none font-semibold">{marker}</span>
              <span className="whitespace-pre-wrap break-all">{line.text}</span>
            </div>
          )
        })}
      </div>
    </div>
  )
}
