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
      style={{ maxWidth: "calc(100vw - 1.25rem)" }}
      styles={{
        container: { padding: 0, overflow: "hidden" },
        body: { padding: 0 },
      }}
      classNames={{ container: "rounded-xl" }}
    >
      <div
        data-slot="dialog-content"
        className={cn(
          "grid max-h-[calc(100dvh-1.5rem)] gap-4 overflow-y-auto p-4 text-sm text-popover-foreground outline-none sm:max-h-[calc(100dvh-2rem)] sm:p-6",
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
      className={cn(
        "sticky top-0 z-10 -mx-4 -mt-4 flex flex-col gap-1.5 border-b border-[var(--soft-border)] bg-popover px-4 pt-4 pb-3 pr-11 sm:-mx-6 sm:-mt-6 sm:px-6 sm:pt-5 sm:pb-3.5 sm:pr-12",
        className,
      )}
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
        "-mx-4 -mb-4 flex flex-col-reverse gap-2 rounded-b-xl border-t bg-muted/50 px-4 py-3.5 sm:-mx-6 sm:-mb-6 sm:flex-row sm:justify-end sm:p-4",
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
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
}
