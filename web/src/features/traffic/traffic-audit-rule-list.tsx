import { useState } from 'react'
import { Button, Checkbox, Input, Tag } from 'antd'
import { Plus, Trash2 } from '@/shared/ui/icons'

function parseRuleTokens(raw: string): string[] {
  return [...new Set(raw.split(/[\n,\s]+/).map(s => s.trim()).filter(Boolean))]
}

export function EditableRuleList({
  title,
  placeholder,
  items,
  onChange,
  validate,
  invalidHint,
}: {
  title: string
  placeholder: string
  items: string[]
  onChange: (next: string[]) => void
  validate?: (token: string) => boolean
  invalidHint?: string
}) {
  const [inputVal, setInputVal] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [errorMsg, setErrorMsg] = useState('')
  const validSelected = selected.filter(item => items.includes(item))
  const allChecked = items.length > 0 && validSelected.length === items.length
  const indeterminate = validSelected.length > 0 && validSelected.length < items.length

  const addItems = () => {
    const rawTokens = parseRuleTokens(inputVal)
    const validTokens = validate ? rawTokens.filter(validate) : rawTokens
    const invalidTokens = validate ? rawTokens.filter(t => !validate(t)) : []
    if (invalidTokens.length > 0) {
      const sample = invalidTokens.slice(0, 3).join('、')
      setErrorMsg(`已忽略无效条目：${sample}${invalidTokens.length > 3 ? ` 等 ${invalidTokens.length} 项` : ''}${invalidHint ? `（${invalidHint}）` : ''}`)
    } else {
      setErrorMsg('')
    }
    if (!validTokens.length) return
    const next = [...new Set([...items, ...validTokens])]
    onChange(next)
    setInputVal('')
  }

  const removeSelected = () => {
    if (!validSelected.length) return
    const drop = new Set(validSelected)
    onChange(items.filter(item => !drop.has(item)))
    setSelected([])
  }

  return (
    <div className="space-y-2 rounded-lg border bg-card p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <span className="font-medium text-foreground">{title}</span>
          <Tag className="!m-0 !text-[10px]">{items.length}</Tag>
        </div>
        {items.length > 0 && (
          <div className="flex items-center gap-2 text-[11px]">
            <Checkbox
              checked={allChecked}
              indeterminate={indeterminate}
              onChange={e => setSelected(e.target.checked ? [...items] : [])}
            >
              <span className="text-[11px]">全选</span>
            </Checkbox>
            <button
              type="button"
              disabled={!validSelected.length}
              onClick={removeSelected}
              className="inline-flex items-center gap-0.5 text-destructive disabled:opacity-40 hover:underline"
            >
              <Trash2 size={11} />
              删除所选 ({validSelected.length})
            </button>
          </div>
        )}
      </div>

      <div className="flex gap-1.5">
        <Input
          size="small"
          placeholder={placeholder}
          value={inputVal}
          onChange={e => {
            setInputVal(e.target.value)
            if (errorMsg) setErrorMsg('')
          }}
          onPressEnter={e => {
            e.preventDefault()
            addItems()
          }}
        />
        <Button size="small" icon={<Plus size={12} />} disabled={!inputVal.trim()} onClick={addItems}>
          添加
        </Button>
      </div>
      {errorMsg && <p role="alert" className="text-[11px] text-destructive">{errorMsg}</p>}

      {items.length > 0 ? (
        <div className="flex max-h-24 flex-wrap gap-1.5 overflow-auto pt-0.5">
          {items.map(item => {
            const checked = validSelected.includes(item)
            return (
              <label
                key={item}
                className={`inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors ${
                  checked ? 'border-primary/50 bg-primary/10 text-primary' : 'bg-muted/25 text-foreground hover:bg-muted/45'
                }`}
              >
                <Checkbox
                  checked={checked}
                  onChange={e => setSelected(prev => e.target.checked ? [...new Set([...prev, item])] : prev.filter(x => x !== item))}
                />
                <span className="max-w-44 truncate" title={item}>{item}</span>
                <button
                  type="button"
                  aria-label={`移除 ${item}`}
                  onClick={e => {
                    e.preventDefault()
                    onChange(items.filter(x => x !== item))
                    setSelected(prev => prev.filter(x => x !== item))
                  }}
                  className="ml-0.5 text-muted-foreground hover:text-destructive"
                >
                  ×
                </button>
              </label>
            )
          })}
        </div>
      ) : (
        <div className="text-[11px] text-muted-foreground">暂无自定义条目，支持逗号/空格/换行批量粘贴添加。</div>
      )}
    </div>
  )
}
