import { AuthError } from './auth'

type AdminRequestOptions = {
  method?: 'POST' | 'PUT' | 'DELETE'
  body?: unknown
  csrfToken?: string
  signal?: AbortSignal
}

export async function adminRequest<T>(path: string, options: AdminRequestOptions = {}): Promise<T> {
  const headers = new Headers({ Accept: 'application/json' })
  if (options.method) {
    headers.set('Content-Type', 'application/json')
    headers.set('X-CSRF-Token', options.csrfToken ?? '')
  }
  const timeout = AbortSignal.timeout(45_000)
  const signal = options.signal ? AbortSignal.any([options.signal, timeout]) : timeout
  const response = await fetch(path, {
    method: options.method ?? 'GET', headers,
    body: options.method ? JSON.stringify(options.body ?? {}) : undefined,
    credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
  })
  if (!response.ok) {
    const detail: unknown = await response.json().catch(() => null)
    const message = detail && typeof detail === 'object' && 'error' in detail && typeof detail.error === 'string'
      ? detail.error : `操作未完成（HTTP ${response.status}）`
    throw new AuthError(message, response.status)
  }
  if (response.status === 204) return undefined as T
  return response.json() as Promise<T>
}
