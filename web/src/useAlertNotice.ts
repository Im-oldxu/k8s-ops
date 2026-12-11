import { useEffect, useState } from 'react'
import { adminRequest } from './adminApi'

type Inbox = { counts: { unacknowledged: number }; items: { id: number; triggeredAt: string }[] }
type Notice = { sessionKey: string; count: number; newId?: number }

export function useAlertNotice(sessionKey: string) {
  const [view, setView] = useState<Notice>()
  useEffect(() => {
    if (!sessionKey) return
    const controller = new AbortController()
    let busy = false
    let latest: { at: number; id: number } | undefined
    async function refresh() {
      if (busy || document.hidden) return
      busy = true
      try {
        const data = await adminRequest<Inbox>('/api/alerts?status=unacknowledged&limit=1', { signal: controller.signal })
        if (controller.signal.aborted) return
        const first = data.items[0]
        const at = first ? Date.parse(first.triggeredAt) : 0
        const newer = first && latest && (at > latest.at || (at === latest.at && first.id > latest.id))
        if (!latest || newer) latest = { at, id: first?.id ?? 0 }
        setView(previous => ({
          sessionKey, count: data.counts.unacknowledged,
          newId: newer ? first.id : previous?.sessionKey === sessionKey && previous?.newId === first?.id ? first?.id : undefined,
        }))
      } catch {
        if (!controller.signal.aborted) setView(undefined)
      } finally {
        busy = false
      }
    }
    void refresh()
    const timer = window.setInterval(refresh, 10_000)
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      controller.abort()
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [sessionKey])
  return view?.sessionKey === sessionKey ? view : undefined
}
