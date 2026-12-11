import { useEffect, useState } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'

// 路径或授权范围改变后，旧响应和迟到的读取结果都不能继续显示。
export function useLiveRead<T>(path: string | null, onSessionExpired: () => void, scope = '', interval = 5000) {
  const [result, setResult] = useState<{ path: string; scope: string; data?: T; error?: string }>()
  const [attempt, setAttempt] = useState(0)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!path) return
    const url = path
    const controller = new AbortController()
    let pending = false
    async function read() {
      if (pending || controller.signal.aborted) return
      pending = true
      setBusy(true)
      try {
        const data = await adminRequest<T>(url, { signal: controller.signal })
        if (!controller.signal.aborted) setResult({ path: url, scope, data })
      } catch (error) {
        if (controller.signal.aborted) return
        setResult({ path: url, scope, error: error instanceof AuthError ? error.message : '暂时无法读取数据，请重试。' })
        if (error instanceof AuthError && error.status === 401) onSessionExpired()
      } finally {
        pending = false
        if (!controller.signal.aborted) setBusy(false)
      }
    }
    void read()
    if (!interval) return () => controller.abort()
    const visible = () => { if (!document.hidden) void read() }
    const timer = window.setInterval(visible, interval)
    window.addEventListener('focus', visible)
    document.addEventListener('visibilitychange', visible)
    return () => {
      controller.abort()
      window.clearInterval(timer)
      window.removeEventListener('focus', visible)
      document.removeEventListener('visibilitychange', visible)
    }
  }, [path, scope, interval, attempt, onSessionExpired])
  const view = result?.path === path && result?.scope === scope ? result : undefined
  return { data: view?.data, error: view?.error, busy, refresh: () => setAttempt(n => n + 1) }
}
