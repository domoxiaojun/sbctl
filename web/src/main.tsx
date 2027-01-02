import React from 'react'
import ReactDOM from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { ApiError } from './api/client'
import { router } from './router'
import { ThemeProvider } from '@/shared/lib/theme'
import { I18nProvider } from '@/shared/lib/i18n'
import { installAutofillGuard } from '@/shared/lib/autofill-guard'
import { ConsoleTheme } from '@/shared/ui/console-theme'
import './styles/globals.css'

installAutofillGuard()

type BoundaryState = { error: Error | null }

class RootErrorBoundary extends React.Component<{ children: React.ReactNode }, BoundaryState> {
  state: BoundaryState = { error: null }

  static getDerivedStateFromError(error: Error): BoundaryState {
    return { error }
  }

  render() {
    if (!this.state.error) return this.props.children
    return (
      <main className="login-page" role="alert">
        <div className="login-panel space-y-4">
          <div className="login-heading">
            <h1>控制台渲染发生异常</h1>
            <p>页面组件遇到未预期错误，已安全拦截以避免空白页。</p>
          </div>
          <details className="rounded-lg border p-3 text-xs text-muted-foreground">
            <summary className="cursor-pointer font-medium text-foreground">查看错误详情</summary>
            <pre className="mt-2 whitespace-pre-wrap break-all">{this.state.error.message || String(this.state.error)}</pre>
          </details>
          <button
            type="button"
            className="inline-flex h-10 w-full items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground hover:bg-primary/90"
            onClick={() => window.location.reload()}
          >
            重新加载控制台
          </button>
        </div>
      </main>
    )
  }
}

const client = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: (failureCount, error) =>
        failureCount < 1 &&
        error instanceof ApiError &&
        (error.code === 'API_UNAVAILABLE' || error.status === 0 || error.status >= 502),
    },
    mutations: { retry: false },
  },
})

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <RootErrorBoundary>
      <QueryClientProvider client={client}>
        <I18nProvider>
          <ThemeProvider>
            <ConsoleTheme><RouterProvider router={router} /></ConsoleTheme>
          </ThemeProvider>
        </I18nProvider>
      </QueryClientProvider>
    </RootErrorBoundary>
  </React.StrictMode>,
)
