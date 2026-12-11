import { useCallback, useEffect, useRef, useState } from 'react'
import type { Dispatch, SetStateAction } from 'react'
import { AuthError, changeSession, readSession } from './auth'
import type { AuthAction, Session } from './auth'

type Notice = { kind: 'info' | 'error'; text: string }
type View =
  | { phase: 'loading' }
  | { phase: 'unavailable'; message: string }
  | { phase: 'ready'; session: Session; notice?: Notice }

type Work = 'read' | 'write'
const loading: View = { phase: 'loading' }

function refreshed(previous: View, session: Session, notice?: Notice): View {
  if (previous.phase === 'ready') {
    if (previous.session.user && !session.user) {
      notice = { kind: 'info', text: '登录状态已失效，请重新登录。' }
    } else if (previous.session.setupRequired && !session.setupRequired && !session.user) {
      notice = { kind: 'info', text: '首个管理员已创建，请使用本地账号登录。' }
    } else if (previous.session.user?.id !== session.user?.id) {
      notice = undefined
    } else {
      notice ??= previous.notice
    }
  }
  return { phase: 'ready', session, notice }
}

async function fetchView(signal: AbortSignal, update: Dispatch<SetStateAction<View>>, notice?: Notice) {
  try {
    const session = await readSession(signal)
    if (!signal.aborted) update(previous => refreshed(previous, session, notice))
  } catch (error) {
    if (signal.aborted) return
    const message = error instanceof AuthError ? error.message : '无法读取登录状态，请检查网络后重试。'
    update({ phase: 'unavailable', message: notice?.kind === 'info' ? `${notice.text}${message}` : message })
  }
}

export function useAccountSession(active: boolean) {
  const [view, setView] = useState<View>(loading)
  const [working, setWorking] = useState<Work | null>(null)
  const pending = useRef<{ kind: Work; controller: AbortController } | null>(null)
  const onAccountPage = useRef(false)
  const update = useCallback((next: SetStateAction<View>) => {
    if (onAccountPage.current) setView(next)
  }, [])

  // 读取和写入串行，防止旧的读取结果覆盖登录/退出返回的新身份和令牌。
  const run = useCallback(async (write?: { action: AuthAction; csrfToken: string }) => {
    if (pending.current) return
    const kind = write ? 'write' : 'read'
    const controller = new AbortController()
    const { signal } = controller
    pending.current = { kind, controller }
    setWorking(kind)
    try {
      if (!write) {
        update(previous => previous.phase === 'unavailable' ? loading : previous)
        await fetchView(signal, update)
        return
      }
      update(previous => previous.phase === 'ready' ? { ...previous, notice: undefined } : previous)
      const session = await changeSession(write.action, write.csrfToken, signal)
      if (session) {
        update({ phase: 'ready', session })
      } else {
        // 注销已确认，先撤下账号，再获取新的匿名会话。
        update(loading)
        await fetchView(signal, update, { kind: 'info', text: '已退出登录。' })
      }
    } catch (error) {
      const status = error instanceof AuthError ? error.status : undefined
      const text = error instanceof AuthError ? error.message : '无法确认提交结果，请检查网络和当前登录状态。'
      const notice: Notice = { kind: 'error', text }
      // 请求结果不明或服务端拒绝当前身份时，仅读回会话。再次写入须由用户发起。
      if (!status || status === 403 || status === 409 || (status === 401 && write?.action.type !== 'login') || status >= 500) {
        await fetchView(signal, update, notice)
      } else {
        update(previous => previous.phase === 'ready' ? { ...previous, notice } : previous)
      }
    } finally {
      if (pending.current?.controller === controller) {
        pending.current = null
        setWorking(null)
      }
    }
  }, [update])

  useEffect(() => {
    if (!active) return
    onAccountPage.current = true
    const checkVisible = () => { if (!document.hidden) void run() }
    const restore = (event: PageTransitionEvent) => { if (event.persisted) checkVisible() }
    window.addEventListener('focus', checkVisible)
    window.addEventListener('pageshow', restore)
    document.addEventListener('visibilitychange', checkVisible)
    return () => {
      onAccountPage.current = false
      window.removeEventListener('focus', checkVisible)
      window.removeEventListener('pageshow', restore)
      document.removeEventListener('visibilitychange', checkVisible)
      if (pending.current?.kind === 'read') {
        pending.current.controller.abort()
        pending.current = null
        setWorking(null)
      }
      setView(loading)
    }
  }, [active, run])

  useEffect(() => {
    // 从状态页返回时，等尚在处理的写请求结束后再读回身份。
    if (active && view.phase === 'loading' && !working) void run()
  }, [active, view.phase, working, run])

  const signedIn = view.phase === 'ready' && view.session.user !== null
  useEffect(() => {
    if (!active || !signedIn) return
    const timer = window.setInterval(() => { if (!document.hidden) void run() }, 60_000)
    return () => window.clearInterval(timer)
  }, [active, signedIn, run])

  function submit(action: AuthAction) {
    if (view.phase === 'ready') void run({ action, csrfToken: view.session.csrfToken })
  }
  const refresh = useCallback(() => { void run() }, [run])
  return { view, working, refresh, submit }
}
