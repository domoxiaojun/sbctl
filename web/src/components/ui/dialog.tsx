import * as React from "react"
import { Modal } from "antd"
import { XIcon } from "lucide-react"
import { cn } from "@/lib/utils"
import { Button } from "@/components/ui/button"

type DialogContextValue = {
  open: boolean
  onOpenChange?: (open: boolean) => void
}

const DialogContext = React.createContext<DialogContextValue>({ open: false })

function resolveModalWidth(className?: string): number {
  if (!className) return 440
  if (className.includes("max-w-4xl")) return 896
  if (className.includes("max-w-3xl")) return 768
  if (className.includes("max-w-2xl")) return 672
  if (className.includes("max-w-xl")) return 576
  if (className.includes("max-w-lg")) return 512
  if (className.includes("max-w-md")) return 448
  return 440
}

function Dialog({
  open = false,
  onOpenChange,
  children,
}: {
  open?: boolean
  onOpenChange?: (open: boolean) => void
  children?: React.ReactNode
}) {
  const ctx = React.useMemo(() => ({ open, onOpenChange }), [open, onOpenChange])
  return <DialogContext.Provider value={ctx}>{children}</DialogContext.Provider>
}

function DialogTrigger({
  children,
  onClick,
  ...props
}: React.ComponentProps<"button">) {
  const { onOpenChange } = React.useContext(DialogContext)
  return (
    <button
      type="button"
      data-slot="dialog-trigger"
      onClick={e => {
        onClick?.(e)
        if (!e.defaultPrevented) onOpenChange?.(true)
      }}
      {...props}
    >
      {children}
    </button>
  )
}

function DialogPortal({ children }: { children?: React.ReactNode }) {
  return <>{children}</>
}

function DialogClose({
  children,
  onClick,
  ...props
}: React.ComponentProps<"button">) {
  const { onOpenChange } = React.useContext(DialogContext)
  return (
    <button
      type="button"
      data-slot="dialog-close"
      onClick={e => {
        onClick?.(e)
        if (!e.defaultPrevented) onOpenChange?.(false)
      }}
      {...props}
    >
      {children}
    </button>
  )
}

function DialogOverlay({ className, ...props }: React.ComponentProps<"div">) {
  return <div data-slot="dialog-overlay" className={className} {...props} />
}

function DialogContent({
  className,
  children,
  showCloseButton = true,
  ...props
}: React.ComponentProps<"div"> & {
  showCloseButton?: boolean
}) {
  const { open, onOpenChange } = React.useContext(DialogContext)
  const width = resolveModalWidth(className)

  return (
    <Modal
      open={open}
      onCancel={() => onOpenChange?.(false)}
      footer={null}
      centered
      destroyOnHidden
      width={width}
      closable={showCloseButton ? { "aria-label": "关闭" } : false}
      closeIcon={<XIcon className="size-4" />}
      style={{ maxWidth: "calc(100vw - 2rem)" }}
      styles={{
        container: { padding: 0, overflow: "hidden" },
        body: { padding: 0 },
      }}
      classNames={{ container: "rounded-xl" }}
    >
      <div
        data-slot="dialog-content"
        className={cn(
          "grid max-h-[calc(100dvh-2rem)] gap-4 overflow-y-auto p-6 text-sm text-popover-foreground outline-none",
          className,
        )}
        {...props}
      >
        {children}
      </div>
    </Modal>
  )
}

function DialogHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("flex flex-col gap-2 pr-7", className)}
      {...props}
    />
  )
}

function DialogFooter({
  className,
  showCloseButton = false,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  showCloseButton?: boolean
}) {
  const { onOpenChange } = React.useContext(DialogContext)
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        "-mx-6 -mb-6 flex flex-col-reverse gap-2 rounded-b-xl border-t bg-muted/50 p-4 sm:flex-row sm:justify-end",
        className,
      )}
      {...props}
    >
      {children}
      {showCloseButton && (
        <Button variant="outline" onClick={() => onOpenChange?.(false)}>
          关闭
        </Button>
      )}
    </div>
  )
}

function DialogTitle({ className, id: propId, ...props }: React.ComponentProps<"h2">) {
  const autoId = React.useId()
  const id = propId ?? autoId
  const ref = React.useRef<HTMLHeadingElement>(null)

  React.useLayoutEffect(() => {
    const dialog = ref.current?.closest('[role="dialog"]')
    if (dialog) dialog.setAttribute("aria-labelledby", id)
  }, [id])

  return (
    <h2
      ref={ref}
      id={id}
      data-slot="dialog-title"
      className={cn("font-heading text-base leading-snug font-medium", className)}
      {...props}
    />
  )
}

function DialogDescription({ className, id: propId, ...props }: React.ComponentProps<"p">) {
  const autoId = React.useId()
  const id = propId ?? autoId
  const ref = React.useRef<HTMLParagraphElement>(null)

  React.useLayoutEffect(() => {
    const dialog = ref.current?.closest('[role="dialog"]')
    if (dialog) dialog.setAttribute("aria-describedby", id)
  }, [id])

  return (
    <p
      ref={ref}
      id={id}
      data-slot="dialog-description"
      className={cn(
        "text-sm text-muted-foreground *:[a]:underline *:[a]:underline-offset-3 *:[a]:hover:text-foreground",
        className,
      )}
      {...props}
    />
  )
}

export {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  DialogTrigger,
}
