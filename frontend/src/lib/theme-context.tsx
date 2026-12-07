import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'

import { applyThemeVars } from '@/lib/themes'
import type { ThemeSetting } from '@/types/api'

const STORAGE_KEY = 'bp-theme'

interface ThemeContextValue extends ThemeSetting {
  isDark: boolean
  setTheme: (t: Partial<ThemeSetting>, notify?: boolean) => void
  // 悬停预览，传 null 恢复
  preview: (name: string | null) => void
  // 设置变化时回调，用于同步到后端
  onChange?: (t: ThemeSetting) => void
}

const ThemeContext = createContext<ThemeContextValue | null>(null)

function loadStored(): ThemeSetting {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (raw) return { name: 'default', mode: 'system', ...JSON.parse(raw) }
  } catch {
    // 忽略损坏的本地存储
  }
  return { name: 'default', mode: 'system' }
}

function systemDark() {
  return window.matchMedia('(prefers-color-scheme: dark)').matches
}

// 模块加载时立即应用已保存的主题，避免首屏先显示默认主题再闪烁切换
{
  const t = loadStored()
  applyThemeVars(t.name, t.mode === 'dark' || (t.mode === 'system' && systemDark()))
}

export function ThemeProvider({ children, onChange }: { children: ReactNode; onChange?: (t: ThemeSetting) => void }) {
  const [theme, setThemeState] = useState<ThemeSetting>(loadStored)
  const [previewName, setPreviewName] = useState<string | null>(null)
  const [sysDark, setSysDark] = useState(systemDark)

  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)')
    const fn = () => setSysDark(mq.matches)
    mq.addEventListener('change', fn)
    return () => mq.removeEventListener('change', fn)
  }, [])

  const isDark = theme.mode === 'dark' || (theme.mode === 'system' && sysDark)

  useEffect(() => {
    applyThemeVars(previewName ?? theme.name, isDark)
  }, [theme.name, previewName, isDark])

  const setTheme = useCallback(
    (patch: Partial<ThemeSetting>, notify = true) => {
      setThemeState((prev) => {
        const next = { ...prev, ...patch }
        try {
          localStorage.setItem(STORAGE_KEY, JSON.stringify(next))
        } catch {
          // 隐私模式下可能无法写入
        }
        if (notify) onChange?.(next)
        return next
      })
    },
    [onChange],
  )

  const value = useMemo(
    () => ({ ...theme, isDark, setTheme, preview: setPreviewName }),
    [theme, isDark, setTheme],
  )
  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
}

export function useTheme() {
  const ctx = useContext(ThemeContext)
  if (!ctx) throw new Error('useTheme must be used within ThemeProvider')
  return ctx
}
