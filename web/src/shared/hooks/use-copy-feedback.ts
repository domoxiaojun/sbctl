import { useCallback, useEffect, useRef, useState } from 'react'
import { copyText } from '@/shared/lib/format'
import { toast } from '@/shared/lib/toast'

export function useCopyFeedback(delayMs = 1800) {
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const timerRef = useRef<number | null>(null)

  useEffect(() => () => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current)
  }, [])

  const copy = useCallback((text: string, message?: string, key = 'default') => {
    void copyText(text).then(ok => {
      if (!ok) return
      setCopiedKey(key)
      if (message) toast.success(message)
      if (timerRef.current !== null) window.clearTimeout(timerRef.current)
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null
        setCopiedKey(prev => (prev === key ? null : prev))
      }, delayMs)
    })
  }, [delayMs])

  return { copied: copiedKey !== null, copiedKey, copy }
}
