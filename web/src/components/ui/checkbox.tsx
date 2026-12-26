import * as React from "react"
import { CheckIcon, MinusIcon } from "lucide-react"
import { cn } from "@/lib/utils"

type CheckboxProps = Omit<React.ComponentProps<"input">, "type" | "onChange"> & {
  indeterminate?: boolean
  onCheckedChange?: (checked: boolean) => void
}

function Checkbox({
  className,
  checked,
  defaultChecked,
  indeterminate,
  disabled,
  onCheckedChange,
  ...props
}: CheckboxProps) {
  const inputRef = React.useRef<HTMLInputElement>(null)
  const [uncontrolled, setUncontrolled] = React.useState(Boolean(defaultChecked))
  const isControlled = checked !== undefined
  const isChecked = isControlled ? Boolean(checked) : uncontrolled

  React.useEffect(() => {
    if (inputRef.current) {
      inputRef.current.indeterminate = Boolean(indeterminate)
    }
  }, [indeterminate])

  const active = isChecked || Boolean(indeterminate)

  return (
    <span
      data-slot="checkbox"
      data-checked={active ? "" : undefined}
      className={cn("relative inline-flex size-4 shrink-0 items-center justify-center align-middle", className)}
    >
      <input
        ref={inputRef}
        type="checkbox"
        checked={isControlled ? isChecked : undefined}
        defaultChecked={isControlled ? undefined : defaultChecked}
        disabled={disabled}
        aria-checked={indeterminate ? "mixed" : isChecked}
        onChange={event => {
          const next = event.target.checked
          if (!isControlled) setUncontrolled(next)
          onCheckedChange?.(next)
        }}
        className="peer absolute inset-0 z-10 m-0 size-full cursor-pointer opacity-0 disabled:cursor-not-allowed"
        {...props}
      />
      <span
        aria-hidden="true"
        data-slot="checkbox-indicator"
        className={cn(
          "pointer-events-none flex size-4 items-center justify-center rounded-[4px] border border-input bg-card transition-colors peer-focus-visible:border-ring peer-focus-visible:ring-3 peer-focus-visible:ring-ring/50 peer-disabled:opacity-50 peer-aria-invalid:border-destructive peer-aria-invalid:ring-3 peer-aria-invalid:ring-destructive/20 dark:bg-input/30",
          active && "border-primary bg-primary text-primary-foreground dark:bg-primary",
        )}
      >
        {indeterminate ? (
          <MinusIcon className="size-3.5" />
        ) : isChecked ? (
          <CheckIcon className="size-3.5" />
        ) : null}
      </span>
    </span>
  )
}

export { Checkbox }
