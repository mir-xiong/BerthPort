import { lazy, useEffect } from 'react'
import { Navigate, Route, Routes } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2Icon } from 'lucide-react'

import { AppLayout } from '@/components/layout'
import { api, ApiError, UNAUTHED_EVENT } from '@/lib/api'
import { CoreEventsProvider } from '@/lib/core-events'
import { useTheme } from '@/lib/theme-context'
import LoginPage from '@/pages/login'

// 页面按需加载，减小首屏体积
const DashboardPage = lazy(() => import('@/pages/dashboard'))
const GroupsPage = lazy(() => import('@/pages/groups'))
const LogsPage = lazy(() => import('@/pages/logs'))
const NodesPage = lazy(() => import('@/pages/nodes'))
const PortsPage = lazy(() => import('@/pages/ports'))
const SettingsPage = lazy(() => import('@/pages/settings'))
const SubscriptionsPage = lazy(() => import('@/pages/subscriptions'))
const TagsPage = lazy(() => import('@/pages/tags'))

function Spinner() {
  return (
    <div className="flex min-h-svh items-center justify-center">
      <Loader2Icon className="text-muted-foreground size-6 animate-spin" />
    </div>
  )
}

// 本机没有保存过主题时，使用后端保存的主题
function ThemeSync() {
  const { setTheme } = useTheme()
  const { data } = useQuery({ queryKey: ['settings'], queryFn: api.settings.get })
  useEffect(() => {
    let stored: string | null = null
    try {
      stored = localStorage.getItem('bp-theme')
    } catch {
      // 忽略
    }
    if (!stored && data?.['ui.theme']) setTheme(data['ui.theme'])
  }, [data, setTheme])
  return null
}

export default function App() {
  const qc = useQueryClient()
  const auth = useQuery({
    queryKey: ['auth'],
    queryFn: api.auth.status,
    // 连不上后端时（如开发时后端仍在编译）立即显示等待界面，每 2 秒重试，连上后自动进入页面
    retry: false,
    refetchInterval: (q) => (q.state.status === 'error' ? 2000 : false),
  })

  useEffect(() => {
    const fn = () => qc.invalidateQueries({ queryKey: ['auth'] })
    window.addEventListener(UNAUTHED_EVENT, fn)
    return () => window.removeEventListener(UNAUTHED_EVENT, fn)
  }, [qc])

  if (auth.isPending) return <Spinner />
  if (auth.isError) {
    const error = auth.error
    const waitingForBackend = error instanceof TypeError || (error instanceof ApiError && [502, 503, 504].includes(error.status))
    return (
      <div role="status" className="flex min-h-svh flex-col items-center justify-center gap-3 px-4 text-center">
        <Loader2Icon className="text-primary size-8 animate-spin" />
        <div className="text-sm font-medium">{waitingForBackend ? '正在连接后端服务…' : '获取登录状态失败，正在重试…'}</div>
        <div className="text-muted-foreground text-xs">{waitingForBackend ? '连接成功后会自动进入页面' : error.message}</div>
      </div>
    )
  }

  const s = auth.data
  const needLogin = s.setup_required || (s.password_enabled && !s.logged_in)
  if (needLogin) {
    return (
      <Routes>
        <Route path="*" element={<LoginPage status={s} />} />
      </Routes>
    )
  }

  return (
    <CoreEventsProvider>
      <ThemeSync />
      <Routes>
        <Route path="/login" element={<Navigate to="/" replace />} />
        <Route element={<AppLayout passwordEnabled={s.password_enabled && !s.desktop} />}>
          <Route index element={<DashboardPage />} />
          <Route path="ports" element={<PortsPage />} />
          <Route path="nodes" element={<NodesPage />} />
          <Route path="groups" element={<GroupsPage />} />
          <Route path="subscriptions" element={<SubscriptionsPage />} />
          <Route path="tags" element={<TagsPage />} />
          <Route path="logs" element={<LogsPage />} />
          <Route path="settings" element={<SettingsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </CoreEventsProvider>
  )
}
