export type Account = { id: number; username: string; isAdmin: boolean }
export type Session = { setupRequired: boolean; user: Account | null; csrfToken: string }

export type AuthAction =
  | { type: 'bootstrap'; username: string; password: string; bootstrapToken: string }
  | { type: 'login'; username: string; password: string }
  | { type: 'logout' }

type Endpoint = AuthAction['type'] | 'session'

export class AuthError extends Error {
  readonly status?: number

  constructor(message: string, status?: number) {
    super(message)
    this.status = status
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function isAccount(value: unknown): value is Account {
  return isRecord(value) && typeof value.id === 'number' && Number.isFinite(value.id)
    && typeof value.username === 'string' && typeof value.isAdmin === 'boolean'
}

function refusal(endpoint: Endpoint, status: number, reason: string): string {
  // 只展示本地提示，避免把服务端诊断或提交的秘密回显到页面。
  if (status === 429) return '请求过于频繁，请稍后重试。'
  if (endpoint === 'session') return `暂时无法读取登录状态（HTTP ${status}），请重试。`
  if (status === 409) return '账号状态已发生变化，请根据当前页面继续。'
  if (status === 403 && /csrf|来源|origin/i.test(reason)) {
    return '会话校验未通过，请重新提交。'
  }
  if (endpoint === 'bootstrap' && (status === 401 || status === 403)) {
    return '创建请求未通过验证，请核对运行环境文件中的初始化令牌后重试。'
  }
  if (endpoint === 'login' && status === 401) return '账号名或密码有误，或账号已停用。'
  if (status === 401 || status === 403) return '当前会话未通过验证，请确认登录状态后重试。'
  if (status === 400) return '提交的信息有误，请检查输入后重试。'
  return `账号服务暂时无法完成请求（HTTP ${status}），请稍后重试。`
}

async function request(endpoint: Endpoint, signal: AbortSignal, write?: { body: string; csrfToken: string }) {
  const headers = new Headers({ Accept: 'application/json' })
  if (write) {
    headers.set('Content-Type', 'application/json')
    headers.set('X-CSRF-Token', write.csrfToken)
  }
  const response = await fetch(`/api/auth/${endpoint}`, {
    method: write ? 'POST' : 'GET',
    headers,
    body: write?.body,
    credentials: 'same-origin',
    mode: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
    signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]),
  })
  if (!response.ok) {
    const data: unknown = await response.json().catch(() => null)
    const reason = isRecord(data) && typeof data.error === 'string' ? data.error : ''
    throw new AuthError(refusal(endpoint, response.status, reason), response.status)
  }
  return response
}

async function sessionFrom(response: Response): Promise<Session> {
  const data: unknown = await response.json().catch(() => null)
  if (response.status !== 200 || !isRecord(data) || typeof data.setupRequired !== 'boolean'
    || typeof data.csrfToken !== 'string' || data.csrfToken.length === 0
    || (data.user !== null && (!isAccount(data.user) || data.setupRequired))) {
    throw new AuthError('登录状态响应无效，请重试。')
  }
  return { setupRequired: data.setupRequired, user: data.user, csrfToken: data.csrfToken }
}

export async function readSession(signal: AbortSignal): Promise<Session> {
  return sessionFrom(await request('session', signal))
}

export async function changeSession(action: AuthAction, csrfToken: string, signal: AbortSignal): Promise<Session | null> {
  const { type, ...payload } = action
  const response = await request(type, signal, { body: JSON.stringify(payload), csrfToken })
  if (type === 'logout') {
    if (response.status !== 204) throw new AuthError('无法确认退出结果，请核对当前登录状态。')
    return null
  }
  const session = await sessionFrom(response)
  if (!session.user) throw new AuthError('无法确认登录结果，请核对当前登录状态。')
  return session
}
