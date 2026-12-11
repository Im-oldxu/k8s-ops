import { useCallback, useEffect, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { AuthError, type Session } from './auth'

export type InspectionSession = { session: Session; onSessionExpired: () => void }

export function objectPath(clusterId: number, namespace: string, kind: 'pods' | 'secrets', name: string) {
  return `/api/inspection/clusters/${clusterId}/namespaces/${encodeURIComponent(namespace)}/${kind}/${encodeURIComponent(name)}`
}

export async function sensitiveFetch(path: string, signal: AbortSignal, accept: string, post?: { key: string; csrf: string }) {
  const headers = new Headers({ Accept: accept })
  if (post) {
    headers.set('Content-Type', 'application/json')
    headers.set('X-CSRF-Token', post.csrf)
  }
  const response = await fetch(path, {
    method: post ? 'POST' : 'GET', credentials: 'same-origin', mode: 'same-origin', cache: 'no-store',
    redirect: 'error', referrerPolicy: 'no-referrer', headers, signal: AbortSignal.any([signal, AbortSignal.timeout(40_000)]),
    body: post ? JSON.stringify({ key: post.key, confirm: true }) : undefined,
  })
  if (!response.ok) {
    const problem = await response.json().catch(() => undefined)
    throw new AuthError(typeof problem?.error === 'string' ? problem.error : '集群读取失败，请重试。', response.status)
  }
  if (response.headers.get('Content-Type')?.split(';')[0] !== accept) throw new Error()
  return response
}

// 新请求、离开页面和切到后台都使旧读取失效，迟到的响应不能重新显示已经遮盖的内容。
export function useSensitiveRead(clear: () => void) {
  const active = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const reset = useCallback(() => {
    active.current?.abort()
    active.current = null
    setBusy(false)
    clear()
  }, [clear])
  useEffect(() => {
    const hide = () => flushSync(reset)
    const visibility = () => { if (document.hidden) hide() }
    document.addEventListener('visibilitychange', visibility)
    window.addEventListener('pagehide', hide)
    return () => {
      active.current?.abort()
      active.current = null
      document.removeEventListener('visibilitychange', visibility)
      window.removeEventListener('pagehide', hide)
    }
  }, [reset])
  function begin() {
    reset()
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    return controller
  }
  function finish(controller: AbortController) {
    if (active.current === controller) {
      active.current = null
      setBusy(false)
    }
  }
  return { busy, reset, begin, finish }
}
