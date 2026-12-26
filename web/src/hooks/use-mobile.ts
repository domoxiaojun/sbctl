import { useEffect, useState, useSyncExternalStore } from 'react'
const query = '(max-width: 767px)'
function subscribe(change: () => void) {
  const media = window.matchMedia(query)
  media.addEventListener('change', change)
  return () => media.removeEventListener('change', change)
}
const snapshot = () => window.matchMedia(query).matches
export function useIsMobile() {
  return useSyncExternalStore(subscribe, snapshot, () => false)
}

// Matches `@container (max-width: 58rem)` (928px) on `.console-body` so list pages
// mount either the desktop table OR the mobile cards, never both simultaneously.
export function useCompactContainer(breakpointPx = 928) {
  const [compact, setCompact] = useState(() => {
    if (typeof window === 'undefined') return false
    const body = document.querySelector('.console-body')
    if (body) return body.getBoundingClientRect().width <= breakpointPx
    return window.innerWidth <= breakpointPx + 178
  })
  useEffect(() => {
    const body = document.querySelector('.console-body')
    const measure = () => {
      const width = body ? body.getBoundingClientRect().width : window.innerWidth
      setCompact(width <= breakpointPx)
    }
    measure()
    if (body && typeof ResizeObserver !== 'undefined') {
      const ro = new ResizeObserver(measure)
      ro.observe(body)
      return () => ro.disconnect()
    }
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [breakpointPx])
  return compact
}
