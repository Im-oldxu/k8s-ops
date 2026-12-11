import type { Scope } from './ScopePanels'

export const workloadKinds = ['Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob'] as const
export type WorkloadKind = typeof workloadKinds[number]
export type Target = { clusterId: number; namespace: string }
export type ObjectRef = Target & { name: string; uid: string }
export type Rollback = ObjectRef & { resourceVersion: string; revision: string }
export type ReleaseDocument = { yaml: string; form?: boolean; createOnly?: boolean; clusterIds?: number[] }
export type Choice = Target & { ordinal: number }
export type ReleaseDraft = { targets: Target[]; documents: ReleaseDocument[]; choices: Choice[]; rollbacks?: Rollback[] }
export type ReleaseRequest = ReleaseDraft & { requestId: string }
export type Resource = Target & { ordinal: number; kind: string; name: string }
export type PreviewItem = Resource & {
  defaultNamespace: string; explicitNamespace: string; conflict: boolean; issue: string; allowed: boolean
  action?: 'create' | 'update' | 'rollback' | 'unknown' | ''
}
export type Receipt = { id: number; skipped: (Resource & { reason: string })[] }
export const statusText = {
  pending: '待派发', sending: '发送中', submitted: '已提交', failed: '提交失败', denied: '无权发布', uncertain: '结果待核实',
}
export type HistoryItem = Resource & {
  id: number; clusterName: string; uid: string; mode: string; status: keyof typeof statusText
  manifest: string; reason: string; progress: string
}
export type Batch = { id: number; createdAt: string; total: number; submitted: number; failed: number; pending: number }
export type BatchDetail = Batch & { items: HistoryItem[] }
export type ReleaseActions = { csrfToken: string; onSessionExpired: () => void; onAccepted: (result: Receipt) => void }

export function hasScope(scopes: Scope[], target: Target) {
  return scopes.some(s => s.clusterId === target.clusterId && (s.wholeCluster || s.namespaces.includes(target.namespace)))
}

export function visibleItems(items: HistoryItem[], scopes: Scope[]) {
  return items.filter(item => hasScope(scopes, item))
}

export function clusterGroups<T extends { clusterId: number }>(items: T[]) {
  const groups = new Map<number, T[]>()
  for (const item of items) {
    const group = groups.get(item.clusterId)
    if (group) group.push(item)
    else groups.set(item.clusterId, [item])
  }
  return Array.from(groups)
}

export function objectParams(object: ObjectRef) {
  return new URLSearchParams({ clusterId: String(object.clusterId), namespace: object.namespace, name: object.name, uid: object.uid })
}

export function rollbackLink(object: ObjectRef) {
  return `#release?rollback=1&${objectParams(object)}`
}

export function diagnosticLink(item: HistoryItem) {
  if (!(workloadKinds as readonly string[]).includes(item.kind)) return ''
  const params = objectParams(item)
  params.set('kind', item.kind)
  if (item.uid) return `#resource?${params}`
  return `#overview?${new URLSearchParams({ clusterId: String(item.clusterId), namespace: item.namespace, kind: item.kind, q: item.name })}`
}

export type WorkloadForm = {
  kind: WorkloadKind; name: string; container: string; image: string; replicas: string; command: string
  strategy: string; serviceName: string; schedule: string; completions: string; parallelism: string
}
export const emptyWorkload: WorkloadForm = {
  kind: 'Deployment', name: '', container: '', image: '', replicas: '', command: '', strategy: '',
  serviceName: '', schedule: '', completions: '', parallelism: '',
}
export type AccessForm = {
  enabled: boolean; mode: 'form' | 'yaml'; yaml: string; name: string; port: string; targetPort: string
  selector: string; serviceType: string; host: string; path: string; pathType: string; backend: string; ingressClass: string
}
export const emptyAccess: AccessForm = {
  enabled: false, mode: 'form', yaml: '', name: '', port: '', targetPort: '', selector: '',
  serviceType: '', host: '', path: '', pathType: '', backend: '', ingressClass: '',
}

function required(value: string, field: string) {
  if (!value.trim()) throw new Error(`请填写${field}。`)
  return value.trim()
}

function manifestText(value: string, field: string) {
  required(value, field)
  return value
}

function integer(value: string, field: string, min = 0, max = 2147483647) {
  const number = Number(value)
  if (!/^\d+$/.test(value) || !Number.isInteger(number) || number < min || number > max) {
    throw new Error(`${field}应为 ${min} 至 ${max} 的整数。`)
  }
  return number
}

function documentFrom(apiVersion: string, kind: string, name: string, spec: Record<string, unknown>): ReleaseDocument {
  return { yaml: JSON.stringify({ apiVersion, kind, metadata: { name: required(name, `${kind} 名称`) }, spec }), form: true }
}

// 元素名是局部补丁的定位依据。创建专用的选择器、标签和重启策略由服务端补齐。
export function workloadDocument(w: WorkloadForm): ReleaseDocument {
  const container: Record<string, unknown> = { name: required(w.container, '容器名称'), image: required(w.image, '镜像') }
  if (w.command.trim()) container.command = w.command.replace(/\r\n/g, '\n').split('\n').filter(line => line !== '')
  const template = { spec: { containers: [container] } }
  const spec: Record<string, unknown> = { template }
  if (w.kind === 'Job' || w.kind === 'CronJob') {
    if (w.completions) spec.completions = integer(w.completions, '完成数')
    if (w.parallelism) spec.parallelism = integer(w.parallelism, '并行数')
    if (w.kind === 'CronJob') {
      const cron: Record<string, unknown> = { jobTemplate: { spec } }
      if (w.schedule.trim()) cron.schedule = w.schedule.trim()
      return documentFrom('batch/v1', w.kind, w.name, cron)
    }
    return documentFrom('batch/v1', w.kind, w.name, spec)
  }
  if (w.replicas && w.kind !== 'DaemonSet') spec.replicas = integer(w.replicas, '副本数')
  if (w.kind === 'StatefulSet' && w.serviceName.trim()) spec.serviceName = w.serviceName.trim()
  if (w.strategy) spec[w.kind === 'Deployment' ? 'strategy' : 'updateStrategy'] = { type: w.strategy }
  return documentFrom('apps/v1', w.kind, w.name, spec)
}

function portValue(value: string) {
  return /^\d+$/.test(value) ? integer(value, '端口', 1, 65535) : value.trim()
}

export function accessDocument(kind: 'Service' | 'Ingress', a: AccessForm): ReleaseDocument {
  if (a.mode === 'yaml') return { yaml: manifestText(a.yaml, `${kind} YAML`) }
  const spec: Record<string, unknown> = {}
  if (kind === 'Service') {
    if (a.serviceType) spec.type = a.serviceType
    if (a.selector.trim()) {
      const labels = a.selector.trim().split(/[\n,]+/).map(pair => {
        const match = /^([^=\s]+)\s*=\s*([^=\s]*)$/.exec(pair.trim())
        if (!match) throw new Error('请按 标签名=值 填写 Service 选择器。')
        return [match[1], match[2]]
      })
      spec.selector = Object.fromEntries(labels)
    }
    if (a.port || a.targetPort) {
      const port: Record<string, unknown> = { port: integer(a.port, 'Service 端口', 1, 65535) }
      if (a.targetPort.trim()) port.targetPort = portValue(a.targetPort)
      spec.ports = [port]
    }
    return documentFrom('v1', kind, a.name, spec)
  }
  const port = portValue(required(a.port, '后端 Service 端口'))
  const service = { name: required(a.backend, '后端 Service 名称'), port: typeof port === 'number' ? { number: port } : { name: port } }
  const path = required(a.path, 'Ingress 路径')
  const pathType = required(a.pathType, '路径类型')
  const rule: Record<string, unknown> = { http: { paths: [{ path, pathType, backend: { service } }] } }
  if (a.host.trim()) rule.host = a.host.trim()
  if (a.ingressClass.trim()) spec.ingressClassName = a.ingressClass.trim()
  spec.rules = [rule]
  return documentFrom('networking.k8s.io/v1', kind, a.name, spec)
}

export function formDocuments(workload: WorkloadForm, service: AccessForm, ingress: AccessForm) {
  const documents = [workloadDocument(workload)]
  if (service.enabled) documents.push(accessDocument('Service', service))
  if (ingress.enabled) documents.push(accessDocument('Ingress', ingress))
  return documents
}

export function targetsFor(items: Target[]): Target[] {
  return clusterGroups(items).map(([clusterId, rows]) => ({
    clusterId, namespace: rows.find(row => row.namespace)?.namespace || 'default',
  }))
}

const redaction = /•{3,}|<redacted>|\[redacted\]/i
export function retrySource(item: HistoryItem) {
  return item.kind === 'Secret' || redaction.test(item.manifest) ? '' : item.manifest
}

export function retryDraft(rows: HistoryItem[], edits: Record<number, string>): ReleaseDraft {
  if (!rows.length) throw new Error('请勾选需要重发的资源。')
  const targets = targetsFor(rows)
  const documents = rows.map(row => {
    const yaml = manifestText(edits[row.id] ?? retrySource(row), `${row.kind}/${row.name} 的完整清单`)
    if (redaction.test(yaml)) throw new Error(`请替换 ${row.kind}/${row.name} 中的遮盖值。`)
    if (row.mode === 'rollback') throw new Error('请为 Deployment 重新选择回滚版本。')
    const document: ReleaseDocument = { yaml, clusterIds: [row.clusterId] }
    if (row.mode === 'form') document.form = true
    if (row.mode === 'create') document.createOnly = true
    return document
  })
  return { targets, documents, choices: [] }
}

// 一个历史条目只能重发到原集群的原资源，防止编辑后展开额外文档或误用另一个命名空间。
export function retryPreviewIssue(rows: HistoryItem[], items: PreviewItem[]) {
  if (items.length !== rows.length) return '每个所选项须包含且仅包含原资源的一份清单。'
  const seen = new Set<number>()
  for (const item of items) {
    const row = rows[item.ordinal]
    if (!row || seen.has(item.ordinal) || row.clusterId !== item.clusterId || row.kind !== item.kind || row.name !== item.name) {
      return '重发清单的集群、序号、名称或类型与所选资源不符。'
    }
    seen.add(item.ordinal)
    const scopes = item.conflict ? [item.defaultNamespace, item.explicitNamespace] : [item.namespace]
    if (!scopes.includes(row.namespace)) return `请在 ${row.kind}/${row.name} 的清单中填写原命名空间 ${row.namespace}。`
  }
  return ''
}
