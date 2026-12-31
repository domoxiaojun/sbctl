import { createContext, useContext, useLayoutEffect, useState, useSyncExternalStore, type ReactNode } from 'react'
import palette from '@/styles/palette.json'
type Theme = 'light' | 'dark' | 'system'
const ThemeContext = createContext<{ theme: Theme; resolvedTheme: 'light' | 'dark'; setTheme: (theme: Theme) => void }>({ theme: 'system', resolvedTheme: 'light', setTheme: () => {} })
const readSystemTheme = () => typeof window !== 'undefined' && typeof window.matchMedia === 'function' && window.matchMedia('(prefers-color-scheme: dark)').matches
function subscribeSystemTheme(change: () => void) {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return () => {}
  const media = window.matchMedia('(prefers-color-scheme: dark)')
  media.addEventListener('change', change)
  return () => media.removeEventListener('change', change)
}
export function ThemeProvider({ children }: { children: ReactNode }) {
  const [theme, setTheme] = useState<Theme>(() => { try { const value = localStorage.getItem('sbctl-theme'); return value === 'light' || value === 'dark' ? value : 'system' } catch { return 'system' } })
  const systemDark = useSyncExternalStore(subscribeSystemTheme, readSystemTheme, () => false)
  const resolvedTheme = theme === 'system' ? (systemDark ? 'dark' : 'light') : theme
  useLayoutEffect(() => {
    document.documentElement.classList.toggle('dark', resolvedTheme === 'dark')
    document.documentElement.classList.toggle('light', resolvedTheme === 'light')
    document.documentElement.style.colorScheme = resolvedTheme
    document.querySelectorAll('meta[name="theme-color"]').forEach(el => {
      if (theme === 'system') {
        const media = el.getAttribute('media')
        if (media?.includes('dark')) el.setAttribute('content', palette.dark.background)
        else if (media?.includes('light')) el.setAttribute('content', palette.light.background)
        else el.setAttribute('content', palette[resolvedTheme].background)
      } else {
        el.setAttribute('content', palette[resolvedTheme].background)
      }
    })
    try { localStorage.setItem('sbctl-theme', theme) } catch { /* Theme remains available without storage. */ }
  }, [theme, resolvedTheme])
  return <ThemeContext value={{ theme, resolvedTheme, setTheme }}>{children}</ThemeContext>
}
// eslint-disable-next-line react-refresh/only-export-components
export function useTheme() { return useContext(ThemeContext) }
