import * as React from "react"
import { Tooltip as AntTooltip } from "antd"

type TooltipPlacement = "top" | "bottom" | "left" | "right"

function TooltipProvider({
  children,
}: {
  delay?: number
  children?: React.ReactNode
}) {
  return <>{children}</>
}

function Tooltip({ children }: { children?: React.ReactNode }) {
  let trigger: React.ReactElement | null = null
  let content: React.ReactNode = null
  let side: TooltipPlacement = "top"

  React.Children.forEach(children, child => {
    if (!React.isValidElement(child)) return
    if (child.type === TooltipTrigger) {
      const props = child.props as { render?: React.ReactElement; children?: React.ReactNode }
      if (props.render) trigger = props.render
      else if (React.isValidElement(props.children)) trigger = props.children
    } else if (child.type === TooltipContent) {
      const props = child.props as { side?: TooltipPlacement; children?: React.ReactNode }
      if (props.side) side = props.side
      content = props.children
    }
  })

  if (!trigger) return <>{children}</>
  return (
    <AntTooltip
      placement={side}
      title={<span data-slot="tooltip-content">{content}</span>}
    >
      {trigger}
    </AntTooltip>
  )
}

function TooltipTrigger({
  render,
  children,
}: {
  render?: React.ReactElement
  children?: React.ReactNode
}) {
  return render ?? <>{children}</>
}

function TooltipContent({
  children,
}: {
  side?: TooltipPlacement
  sideOffset?: number
  align?: string
  alignOffset?: number
  className?: string
  children?: React.ReactNode
}) {
  return <span data-slot="tooltip-content">{children}</span>
}

export { Tooltip, TooltipTrigger, TooltipContent, TooltipProvider }
