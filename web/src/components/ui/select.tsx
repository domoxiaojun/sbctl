import * as React from "react"
import { Popover } from "antd"
import { CheckIcon, ChevronDownIcon, ChevronUpIcon } from "lucide-react"
import { cn } from "@/lib/utils"

type SelectOptionItem = { value: string; label: string }

type SelectContextValue = {
  value: string
  onSelect: (next: string) => void
  items: SelectOptionItem[]
  open: boolean
  setOpen: (next: boolean) => void
  listboxId: string
  highlightedIndex: number
  setHighlightedIndex: React.Dispatch<React.SetStateAction<number>>
}

const SelectContext = React.createContext<SelectContextValue | null>(null)

function Select({
  value = "",
  onValueChange,
  items = [],
  children,
}: {
  value?: string
  onValueChange?: (value: string | null) => void
  items?: SelectOptionItem[]
  children?: React.ReactNode
}) {
  const [open, setOpen] = React.useState(false)
  const [highlightedIndex, setHighlightedIndex] = React.useState(-1)
  const listboxId = React.useId()

  const onSelect = React.useCallback(
    (next: string) => {
      onValueChange?.(next)
      setOpen(false)
    },
    [onValueChange],
  )

  const ctx = React.useMemo<SelectContextValue>(
    () => ({
      value,
      onSelect,
      items,
      open,
      setOpen,
      listboxId,
      highlightedIndex,
      setHighlightedIndex,
    }),
    [value, onSelect, items, open, listboxId, highlightedIndex],
  )

  let triggerNode: React.ReactNode = null
  let contentNode: React.ReactNode = null
  React.Children.forEach(children, child => {
    if (!React.isValidElement(child)) return
    if (child.type === SelectTrigger) triggerNode = child
    else if (child.type === SelectContent) contentNode = child
  })

  return (
    <SelectContext.Provider value={ctx}>
      <Popover
        open={open}
        onOpenChange={next => {
          setOpen(next)
          if (next) {
            const idx = items.findIndex(i => i.value === value)
            setHighlightedIndex(idx >= 0 ? idx : 0)
          }
        }}
        trigger="click"
        placement="bottomLeft"
        arrow={false}
        styles={{ container: { padding: 4 } }}
        content={contentNode}
      >
        {triggerNode}
      </Popover>
    </SelectContext.Provider>
  )
}

function SelectGroup({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      role="group"
      data-slot="select-group"
      className={cn("scroll-my-1 p-1", className)}
      {...props}
    />
  )
}

function SelectValue({
  className,
  placeholder,
  ...props
}: React.ComponentProps<"span"> & { placeholder?: string }) {
  const ctx = React.useContext(SelectContext)
  const selected = ctx?.items.find(i => i.value === ctx.value)
  return (
    <span
      data-slot="select-value"
      className={cn("flex flex-1 truncate text-left", !selected && "text-muted-foreground", className)}
      {...props}
    >
      {selected?.label ?? placeholder ?? ctx?.value ?? ""}
    </span>
  )
}

function SelectTrigger({
  className,
  size = "default",
  children,
  onKeyDown,
  ...props
}: React.ComponentProps<"button"> & {
  size?: "sm" | "default"
}) {
  const ctx = React.useContext(SelectContext)
  return (
    <button
      type="button"
      role="combobox"
      aria-haspopup="listbox"
      aria-expanded={ctx?.open ?? false}
      aria-controls={ctx?.open ? ctx.listboxId : undefined}
      data-slot="select-trigger"
      data-size={size}
      className={cn(
        "flex w-fit items-center justify-between gap-1.5 rounded-lg border border-input bg-transparent py-2 pr-2 pl-2.5 text-sm whitespace-nowrap transition-colors outline-none select-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20 data-[size=default]:h-10 data-[size=sm]:h-7 data-[size=sm]:rounded-[min(var(--radius-md),10px)] dark:bg-input/30 dark:hover:bg-input/50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
        className,
      )}
      onKeyDown={event => {
        onKeyDown?.(event)
        if (!ctx || event.defaultPrevented) return
        const count = ctx.items.length
        if (!count) return
        if (event.key === "ArrowDown") {
          event.preventDefault()
          if (!ctx.open) {
            ctx.setOpen(true)
            const cur = ctx.items.findIndex(i => i.value === ctx.value)
            ctx.setHighlightedIndex(cur >= 0 ? cur : 0)
          } else {
            ctx.setHighlightedIndex(prev => (prev + 1) % count)
          }
        } else if (event.key === "ArrowUp") {
          event.preventDefault()
          if (!ctx.open) {
            ctx.setOpen(true)
            const cur = ctx.items.findIndex(i => i.value === ctx.value)
            ctx.setHighlightedIndex(cur >= 0 ? cur : count - 1)
          } else {
            ctx.setHighlightedIndex(prev => (prev - 1 + count) % count)
          }
        } else if (event.key === "Enter" || event.key === " ") {
          if (ctx.open && ctx.highlightedIndex >= 0 && ctx.highlightedIndex < count) {
            event.preventDefault()
            ctx.onSelect(ctx.items[ctx.highlightedIndex].value)
          }
        } else if (event.key === "Escape" && ctx.open) {
          event.preventDefault()
          ctx.setOpen(false)
        }
      }}
      {...props}
    >
      {children}
      <ChevronDownIcon className="pointer-events-none size-4 text-muted-foreground" />
    </button>
  )
}

function SelectContent({
  className,
  children,
  align: _align,
  alignOffset: _alignOffset,
  side: _side,
  sideOffset: _sideOffset,
  alignItemWithTrigger: _alignItemWithTrigger,
  ...props
}: React.ComponentProps<"div"> & {
  align?: string
  alignOffset?: number
  side?: string
  sideOffset?: number
  alignItemWithTrigger?: boolean
}) {
  void _align
  void _alignOffset
  void _side
  void _sideOffset
  void _alignItemWithTrigger
  const ctx = React.useContext(SelectContext)
  return (
    <div
      id={ctx?.listboxId}
      role="listbox"
      data-slot="select-content"
      className={cn(
        "max-h-72 min-w-40 overflow-x-hidden overflow-y-auto text-popover-foreground",
        className,
      )}
      {...props}
    >
      {children}
    </div>
  )
}

function SelectLabel({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="select-label"
      className={cn("px-1.5 py-1 text-xs text-muted-foreground", className)}
      {...props}
    />
  )
}

function SelectItem({
  className,
  value,
  disabled,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  value: string
  disabled?: boolean
}) {
  const ctx = React.useContext(SelectContext)
  const selected = ctx?.value === value
  const index = ctx?.items.findIndex(i => i.value === value) ?? -1
  const highlighted = ctx?.highlightedIndex === index && index >= 0
  return (
    <div
      role="option"
      aria-selected={selected}
      aria-disabled={disabled || undefined}
      data-slot="select-item"
      data-disabled={disabled ? "" : undefined}
      tabIndex={-1}
      onMouseEnter={() => { if (!disabled && index >= 0) ctx?.setHighlightedIndex(index) }}
      onClick={() => { if (!disabled) ctx?.onSelect(value) }}
      className={cn(
        "relative flex min-h-9 w-full cursor-pointer items-center gap-1.5 rounded-md py-2 pr-8 pl-2 text-sm outline-hidden select-none hover:bg-accent hover:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50",
        (selected || highlighted) && "bg-accent/70 text-accent-foreground",
        className,
      )}
      {...props}
    >
      <span className="flex flex-1 shrink-0 gap-2 whitespace-nowrap">{children}</span>
      {selected && (
        <span className="pointer-events-none absolute right-2 flex size-4 items-center justify-center">
          <CheckIcon className="pointer-events-none size-4" />
        </span>
      )}
    </div>
  )
}

function SelectSeparator({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      role="separator"
      data-slot="select-separator"
      className={cn("pointer-events-none -mx-1 my-1 h-px bg-border", className)}
      {...props}
    />
  )
}

function SelectScrollUpButton({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div className={cn("flex items-center justify-center py-1", className)} {...props}>
      <ChevronUpIcon className="size-4" />
    </div>
  )
}

function SelectScrollDownButton({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div className={cn("flex items-center justify-center py-1", className)} {...props}>
      <ChevronDownIcon className="size-4" />
    </div>
  )
}

export {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectScrollDownButton,
  SelectScrollUpButton,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
}
