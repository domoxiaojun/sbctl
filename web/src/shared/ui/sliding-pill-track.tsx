import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { cn } from '@/shared/lib/utils'

type SlidingPillTrackProps = {
  /** Changes whenever the selected tab/route changes so the pill recalculates its target rect. */
  activeKey: string
  /** Optional className applied to the sliding pill indicator itself. */
  pillClassName?: string
  className?: string
  ariaLabel?: string
  children: ReactNode
}

/**
 * Zero-dependency GPU-accelerated spring sliding pill indicator.
 * Mutates only the pill element's transform/size via DOM refs in layout effect,
 * avoiding extra React re-renders and running strictly on the compositor thread.
 */
export function SlidingPillTrack({
  activeKey,
  pillClassName,
  className,
  ariaLabel,
  children,
}: SlidingPillTrackProps) {
  const navRef = useRef<HTMLElement>(null)
  const pillRef = useRef<HTMLSpanElement>(null)
  const readyRef = useRef(false)

  useLayoutEffect(() => {
    const nav = navRef.current
    const pill = pillRef.current
    if (!nav || !pill) return

    const sync = (animate: boolean) => {
      const target = nav.querySelector<HTMLElement>('[data-pill-active="true"]')
      if (!target) {
        pill.style.opacity = '0'
        return
      }
      const x = target.offsetLeft
      const y = target.offsetTop
      const w = target.offsetWidth
      const h = target.offsetHeight
      if (w === 0 || h === 0) {
        pill.style.opacity = '0'
        return
      }
      if (!animate) {
        pill.style.transition = 'none'
      }
      pill.style.width = `${w}px`
      pill.style.height = `${h}px`
      pill.style.transform = `translate3d(${x}px, ${y}px, 0)`
      pill.style.opacity = '1'
      if (!animate) {
        // Force style flush so subsequent transitions start from the initial snapped position.
        void pill.offsetWidth
        pill.style.transition = ''
      }
    }

    sync(readyRef.current)
    readyRef.current = true

    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => sync(false))
    observer.observe(nav)
    const activeEl = nav.querySelector<HTMLElement>('[data-pill-active="true"]')
    if (activeEl) observer.observe(activeEl)
    return () => observer.disconnect()
  }, [activeKey])

  return (
    <nav ref={navRef} aria-label={ariaLabel} className={cn('relative', className)}>
      <span
        ref={pillRef}
        aria-hidden="true"
        className={cn('sliding-pill-indicator', pillClassName)}
      />
      {children}
    </nav>
  )
}
