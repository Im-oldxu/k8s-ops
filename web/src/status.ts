const utcTimestamp = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]00:00)$/i

function isUtcTimestamp(value: unknown): value is string {
  if (typeof value !== 'string' || !utcTimestamp.test(value)) return false

  const instant = new Date(value)
  // 比对到秒，避免把无效日期自动进位，也保留服务端返回的小数秒精度。
  return Number.isFinite(instant.getTime())
    && instant.toISOString().slice(0, 19) === value.slice(0, 19).toUpperCase()
}

export class StatusResponseError extends Error {}

export async function readInitializedAt(signal: AbortSignal): Promise<string> {
  const response = await fetch('/api/status', {
    method: 'GET',
    mode: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
    headers: { Accept: 'application/json' },
    signal,
  })
  if (!response.ok) {
    throw new StatusResponseError(`状态读取失败（HTTP ${response.status}），请重试。`)
  }

  const data: unknown = await response.json().catch(() => null)
  if (typeof data !== 'object' || data === null
    || !('initializedAt' in data) || !isUtcTimestamp(data.initializedAt)) {
    throw new StatusResponseError('状态服务返回的数据格式无效，请重试。')
  }
  return data.initializedAt
}
