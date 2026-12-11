import { adminRequest } from './adminApi'

export type Cluster = {
  id: number
  name: string
  endpoint: string
  status: 'connected' | 'pending'
  version: string
  metricsVersion: string
  message: string
  revision: number
  checkedAt: string
}

export type ClusterFields = { name: string; endpoint: string; token: string; ca: string; clientCert: string; clientKey: string }
export type FieldErrors = Partial<Record<keyof ClusterFields, string>>
export type ClusterChange =
  | { kind: 'create'; fields: ClusterFields }
  | { kind: 'credentials'; cluster: Cluster; fields: ClusterFields }
  | { kind: 'check'; cluster: Cluster }

export const limits = { name: 64, endpoint: 2048, token: 16 * 1024, ca: 64 * 1024, clientCert: 64 * 1024, clientKey: 64 * 1024 }
const utf8 = new TextEncoder()
const clustersPath = '/api/clusters'

function validEndpoint(value: string) {
  try {
    const url = new URL(value)
    return /^https:\/\/[^/]+\/?$/i.test(value) && !/[^\x21-\x7e]|[\\?#%@]/u.test(value)
      && url.hostname !== '' && url.port !== '0' && !value.replace(/\/$/, '').endsWith(':')
  } catch {
    return false
  }
}

export function validateFields(fields: ClusterFields, cluster: Cluster | null, certificate: boolean): FieldErrors {
  const errors: FieldErrors = {}
  if (!cluster && (!fields.name || [...fields.name].length > limits.name || /\p{Cc}/u.test(fields.name))) {
    errors.name = '集群名称须为 1～64 个可显示字符。'
  }
  if (cluster?.status !== 'connected') {
    if (!validEndpoint(fields.endpoint)) errors.endpoint = '请输入仅含主机和可选端口的 HTTPS 地址。'
    else if (fields.endpoint.length > limits.endpoint) errors.endpoint = `API 地址最多 ${limits.endpoint} 个字符。`
  }
  if (certificate) {
    if (!fields.clientCert.trim() || utf8.encode(fields.clientCert).length > limits.clientCert) errors.clientCert = '请粘贴客户端证书，最大 64 KiB。'
    if (!fields.clientKey.trim() || utf8.encode(fields.clientKey).length > limits.clientKey) errors.clientKey = '请粘贴客户端私钥，最大 64 KiB。'
  } else {
    if (!fields.token.trim()) errors.token = '请输入访问令牌。'
    else if (utf8.encode(fields.token).length > limits.token) errors.token = '访问令牌最多 16 KiB。'
    else if (/[\p{White_Space}\p{Cc}]/u.test(fields.token)) errors.token = '访问令牌不能包含空白或控制字符。'
  }
  if (!fields.ca.trim()) errors.ca = '请粘贴 PEM 格式的 CA 证书。'
  else if (utf8.encode(fields.ca).length > limits.ca) errors.ca = 'CA 证书最多 64 KiB。'
  return errors
}

export function isCluster(value: unknown): value is Cluster {
  if (typeof value !== 'object' || value === null) return false
  const row = value as Record<string, unknown>
  return Number.isSafeInteger(row.id) && Number.isSafeInteger(row.revision)
    && (row.status === 'connected' || row.status === 'pending')
    && ['name', 'endpoint', 'version', 'metricsVersion', 'message', 'checkedAt']
      .every(key => typeof row[key] === 'string')
}

export async function readClusters(signal: AbortSignal): Promise<Cluster[]> {
  const result = await adminRequest<{ clusters: Cluster[] }>(clustersPath, { signal })
  if (!Array.isArray(result?.clusters) || !result.clusters.every(isCluster)) {
    throw new Error('集群列表响应无效。')
  }
  return result.clusters
}

export async function changeCluster(change: ClusterChange, csrfToken: string, signal: AbortSignal): Promise<Cluster> {
  const options = { csrfToken, signal }
  let saved: Cluster
  if (change.kind === 'create') {
    saved = await adminRequest<Cluster>(clustersPath, { ...options, method: 'POST', body: change.fields })
  } else {
    const { id, revision, endpoint, status } = change.cluster
    const path = `${clustersPath}/${id}`
    if (change.kind === 'check') {
      saved = await adminRequest<Cluster>(`${path}/check`, { ...options, method: 'POST', body: { revision } })
    } else {
      const { token, ca, clientCert, clientKey } = change.fields
      const address = status === 'pending' && change.fields.endpoint !== endpoint ? { endpoint: change.fields.endpoint } : {}
      saved = await adminRequest<Cluster>(`${path}/credentials`, {
        ...options, method: 'PUT', body: { token, ca, clientCert, clientKey, revision, ...address },
      })
    }
  }
  if (!isCluster(saved) || (change.kind !== 'create' && saved.id !== change.cluster.id)) {
    throw new Error('无法确认已保存的集群记录。')
  }
  return saved
}
