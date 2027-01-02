import { useState } from 'react'
import { Button as AntButton, Checkbox, Popover, Tag } from 'antd'
import { ArrowDown, ArrowUp, Columns3, GripVertical, RotateCcw } from '@/shared/ui/icons'
import {
  COMPACT_CONN_VISIBLE,
  CONN_COLUMN_MAP,
  CONN_COLUMNS,
  DEFAULT_CONN_COLUMN_PREFS,
  STANDARD_CONN_VISIBLE,
  normalizeConnColumnPrefs,
  saveConnColumnPrefs,
  type ConnColumnId,
  type ConnColumnPrefs,
} from '@/shared/lib/connection-columns'

export function ConnectionColumnSettings({
  prefs,
  onChange,
}: {
  prefs: ConnColumnPrefs
  onChange: (next: ConnColumnPrefs) => void
}) {
  const [open, setOpen] = useState(false)
  const [dragId, setDragId] = useState<ConnColumnId | null>(null)
  const visibleSet = new Set<ConnColumnId>(prefs.visible)

  const commit = (next: ConnColumnPrefs) => {
    const normalized = normalizeConnColumnPrefs(next)
    saveConnColumnPrefs(normalized)
    onChange(normalized)
  }

  const toggle = (id: ConnColumnId, checked: boolean) => {
    if (!checked && prefs.visible.length <= 1) return
    const nextVisible = checked
      ? [...new Set([...prefs.visible, id])]
      : prefs.visible.filter(item => item !== id)
    commit({ ...prefs, visible: nextVisible })
  }

  const move = (index: number, delta: -1 | 1) => {
    const target = index + delta
    if (target < 0 || target >= prefs.order.length) return
    const nextOrder = [...prefs.order]
    const [moved] = nextOrder.splice(index, 1)
    nextOrder.splice(target, 0, moved)
    commit({ ...prefs, order: nextOrder })
  }

  const dropOn = (targetId: ConnColumnId) => {
    if (!dragId || dragId === targetId) return
    const fromIdx = prefs.order.indexOf(dragId)
    const toIdx = prefs.order.indexOf(targetId)
    if (fromIdx < 0 || toIdx < 0) return
    const nextOrder = [...prefs.order]
    const [moved] = nextOrder.splice(fromIdx, 1)
    nextOrder.splice(toIdx, 0, moved)
    commit({ ...prefs, order: nextOrder })
    setDragId(null)
  }

  const content = (
    <div className="w-[min(21rem,calc(100vw-2rem))] space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <div>
          <div className="text-sm font-semibold">自定义显示列</div>
          <div className="text-[11px] text-muted-foreground">勾选显隐 · 拖拽或点箭头调整顺序</div>
        </div>
        <Tag color="blue" className="!m-0 !text-[11px]">
          {prefs.visible.length}/{CONN_COLUMNS.length}
        </Tag>
      </div>

      <div className="flex flex-wrap items-center gap-1.5 border-y py-2 text-xs">
        <AntButton size="small" onClick={() => commit({ ...prefs, visible: DEFAULT_CONN_COLUMN_PREFS.visible })}>
          推荐一屏 ({DEFAULT_CONN_COLUMN_PREFS.visible.length})
        </AntButton>
        <AntButton size="small" onClick={() => commit({ ...prefs, visible: STANDARD_CONN_VISIBLE })}>
          展开 ({STANDARD_CONN_VISIBLE.length})
        </AntButton>
        <AntButton size="small" onClick={() => commit({ ...prefs, visible: COMPACT_CONN_VISIBLE })}>
          极简 ({COMPACT_CONN_VISIBLE.length})
        </AntButton>
        <AntButton size="small" onClick={() => commit({ ...prefs, visible: CONN_COLUMNS.map(c => c.id) })}>
          全选 ({CONN_COLUMNS.length})
        </AntButton>
        <AntButton
          size="small"
          type="text"
          icon={<RotateCcw size={12} />}
          onClick={() => commit(DEFAULT_CONN_COLUMN_PREFS)}
        >
          重置
        </AntButton>
      </div>

      <div className="max-h-72 space-y-1 overflow-auto pr-0.5">
        {prefs.order.map((id, idx) => {
          const def = CONN_COLUMN_MAP.get(id)
          if (!def) return null
          const checked = visibleSet.has(id)
          const isOnlyOne = checked && prefs.visible.length <= 1
          return (
            <div
              key={id}
              draggable
              onDragStart={() => setDragId(id)}
              onDragOver={e => e.preventDefault()}
              onDrop={() => dropOn(id)}
              onDragEnd={() => setDragId(null)}
              className={`flex items-center justify-between gap-2 rounded-md border px-2 py-1 text-xs transition-colors ${
                dragId === id
                  ? 'border-primary bg-primary/10 opacity-70'
                  : checked
                    ? 'border-border/80 bg-card hover:bg-muted/35'
                    : 'border-transparent bg-muted/20 text-muted-foreground hover:bg-muted/40'
              }`}
            >
              <div className="flex min-w-0 flex-1 items-center gap-1.5">
                <GripVertical size={13} className="shrink-0 cursor-grab text-muted-foreground/70" aria-hidden />
                <Checkbox
                  checked={checked}
                  disabled={isOnlyOne}
                  onChange={e => toggle(id, e.target.checked)}
                >
                  <span className="truncate text-xs">{def.label}</span>
                </Checkbox>
              </div>
              <div className="flex shrink-0 items-center gap-0.5">
                <button
                  type="button"
                  aria-label={`上移${def.label}`}
                  disabled={idx === 0}
                  onClick={() => move(idx, -1)}
                  className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-30"
                >
                  <ArrowUp size={12} />
                </button>
                <button
                  type="button"
                  aria-label={`下移${def.label}`}
                  disabled={idx === prefs.order.length - 1}
                  onClick={() => move(idx, 1)}
                  className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-30"
                >
                  <ArrowDown size={12} />
                </button>
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )

  return (
    <Popover
      trigger="click"
      placement="bottomRight"
      open={open}
      onOpenChange={setOpen}
      content={content}
    >
      <AntButton size="small" icon={<Columns3 size={13} />} aria-label="自定义连接明细列设置">
        列设置 ({prefs.visible.length}/{CONN_COLUMNS.length})
      </AntButton>
    </Popover>
  )
}
