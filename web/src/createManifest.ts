import { resolveSchema, roots, schemas, type Schema } from './createSchema'
import type { FieldValue } from './SchemaField'
import { workloadKinds, type ReleaseDocument } from './ReleaseModel'

export const createKinds = [...workloadKinds, 'Service', 'Ingress', 'NetworkPolicy', 'IngressClass', 'ConfigMap', 'Secret',
  'PersistentVolumeClaim', 'PersistentVolume', 'StorageClass'] as const
export type CreateKind = typeof createKinds[number]
export type Manifest = { [key: string]: FieldValue }
export type FieldPath = (string | number)[]
export const isWorkload = (kind: CreateKind) => workloadKinds.some(k => k === kind)
export const isCreateKind = (kind: string | null): kind is CreateKind => createKinds.some(k => k === kind)

const versions: Record<CreateKind, string> = {
  Deployment: 'apps/v1', StatefulSet: 'apps/v1', DaemonSet: 'apps/v1', Job: 'batch/v1', CronJob: 'batch/v1',
  Service: 'v1', Ingress: 'networking.k8s.io/v1', NetworkPolicy: 'networking.k8s.io/v1', IngressClass: 'networking.k8s.io/v1',
  ConfigMap: 'v1', Secret: 'v1', PersistentVolumeClaim: 'v1', PersistentVolume: 'v1', StorageClass: 'storage.k8s.io/v1',
}
export const apiVersionFor = (kind: CreateKind) => versions[kind]
export const schemaFor = (kind: CreateKind) => schemas[roots[kind]]
export const podTemplate = (kind: CreateKind): FieldPath => kind === 'CronJob'
  ? ['spec', 'jobTemplate', 'spec', 'template'] : ['spec', 'template']

export function getField(value: FieldValue | undefined, path: FieldPath): FieldValue | undefined {
  let current = value
  for (const step of path) {
    if (typeof step === 'number' && Array.isArray(current)) current = current[step]
    else if (typeof step === 'string' && current && typeof current === 'object' && !Array.isArray(current) && Object.hasOwn(current, step)) current = current[step]
    else return undefined
  }
  return current
}

export function setField(draft: Manifest, path: FieldPath, value: FieldValue | undefined): Manifest {
  function write(current: FieldValue | undefined, i: number): FieldValue | undefined {
    if (i === path.length) return value
    const key = path[i]
    if (typeof key === 'number') {
      const result = Array.isArray(current) ? [...current] : []
      const next = write(result[key], i + 1)
      if (next === undefined) result.splice(key, 1)
      else result[key] = next
      return next === undefined && result.length === 0 ? undefined : result
    }
    const result = { ...(current && typeof current === 'object' && !Array.isArray(current) ? current : {}) }
    const next = write(Object.hasOwn(result, key) ? result[key] : undefined, i + 1)
    if (next === undefined) delete result[key]
    else Object.defineProperty(result, key, { value: next, enumerable: true, configurable: true, writable: true })
    // 撤下最后一个子字段时也撤下隐式父节点。显式空对象、空数组仍作为值保留。
    return next === undefined && Object.keys(result).length === 0 ? undefined : result
  }
  return (write(draft, 0) ?? {}) as Manifest
}

export function fieldSchema(kind: CreateKind, path: FieldPath): Schema | undefined {
  let schema: Schema | undefined = schemaFor(kind)
  for (const step of path) {
    if (!schema) return undefined
    const node = resolveSchema(schema)
    schema = typeof step === 'number' ? node.items : propertySchema(node, step)
  }
  return schema
}

function propertySchema(node: Schema, key: string): Schema | undefined {
  return node.properties && Object.hasOwn(node.properties, key) ? node.properties[key] : node.additionalProperties
}

export function newManifest(kind: CreateKind): Manifest {
  const doc: Manifest = { metadata: {} }
  if (isWorkload(kind)) {
    const pod: Manifest = { containers: [{ name: 'app', image: '' }] }
    if (kind === 'Job' || kind === 'CronJob') pod.restartPolicy = 'Never'
    const base = setField(doc, [...podTemplate(kind), 'spec'], pod)
    return kind === 'Deployment' || kind === 'StatefulSet' ? setField(base, ['spec', 'replicas'], 1) : base
  }
  switch (kind) {
    case 'Service': return { ...doc, spec: { type: 'ClusterIP', ports: [{ port: 80, protocol: 'TCP' }] } }
    case 'Ingress': return { ...doc, spec: { rules: [{ http: { paths: [{ path: '/', pathType: 'Prefix', backend: { service: { name: '', port: { number: 80 } } } }] } }] } }
    case 'Secret': return { ...doc, type: 'Opaque' }
    case 'PersistentVolumeClaim': return { ...doc, spec: { accessModes: ['ReadWriteOnce'], resources: { requests: { storage: '1Gi' } } } }
    case 'PersistentVolume': return { ...doc, spec: { capacity: { storage: '1Gi' }, accessModes: ['ReadWriteOnce'], persistentVolumeReclaimPolicy: 'Retain' } }
    default: return doc
  }
}

function plainObject(value: FieldValue | undefined): value is Manifest {
  return !!value && typeof value === 'object' && !Array.isArray(value)
}

// 创建控制器时补齐可预测的匹配标签。显式选择器和已有标签由用户决定。
export function preparedManifest(kind: CreateKind, draft: Manifest): Manifest {
  let doc = draft
  const name = getField(doc, ['metadata', 'name'])
  const prefix = getField(doc, ['metadata', 'generateName'])
  if (name === '' && prefix) doc = setField(doc, ['metadata', 'name'], undefined)
  if (['Deployment', 'StatefulSet', 'DaemonSet'].includes(kind)) {
    const labelsPath = [...podTemplate(kind), 'metadata', 'labels']
    const existing = getField(doc, labelsPath)
    const labels = plainObject(existing) ? existing : {}
    const selector = getField(doc, ['spec', 'selector'])
    const chosen = getField(doc, ['spec', 'selector', 'matchLabels'])
    if (plainObject(chosen)) doc = setField(doc, labelsPath, { ...chosen, ...labels })
    else if (selector === undefined) {
      const identity = typeof name === 'string' && name ? name : typeof prefix === 'string' ? prefix : ''
      const value = typeof labels.app === 'string' ? labels.app : identity.slice(0, 63).replace(/[^a-zA-Z0-9]+$/, '')
      if (value) {
        doc = setField(doc, labelsPath, { ...labels, app: value })
        doc = setField(doc, ['spec', 'selector'], { matchLabels: { app: value } })
      }
    }
  }
  return { apiVersion: versions[kind], kind, ...doc }
}

function requiredFields(schema: Schema, value: FieldValue, path: string): string | undefined {
  const node = resolveSchema(schema)
  if (Array.isArray(value) && node.items) {
    for (const [i, item] of value.entries()) {
      const issue = requiredFields(node.items, item, `${path}[${i}]`)
      if (issue) return issue
    }
  } else if (plainObject(value)) {
    for (const key of node.required ?? []) {
      if (!Object.hasOwn(value, key) || value[key] === null || value[key] === '') return `${path}.${key}`
    }
    for (const [key, item] of Object.entries(value)) {
      const field = propertySchema(node, key)
      if (!field) continue
      const issue = requiredFields(field, item, `${path}.${key}`)
      if (issue) return issue
    }
  }
}

export function creationDocument(kind: CreateKind, draft: Manifest): ReleaseDocument {
  const doc = preparedManifest(kind, draft)
  if (!(getField(doc, ['metadata', 'name']) || getField(doc, ['metadata', 'generateName']))) throw new Error(`请填写 ${kind} 名称或 metadata.generateName。`)
  if (isWorkload(kind)) {
    const containers = getField(doc, [...podTemplate(kind), 'spec', 'containers'])
    if (!Array.isArray(containers) || !containers.length) throw new Error(`${kind} 至少需要一个业务容器。`)
    for (const [i, c] of containers.entries()) {
      if (!getField(c, ['name']) || !getField(c, ['image'])) throw new Error(`请填写第 ${i + 1} 个业务容器的名称和镜像。`)
    }
  }
  const missing = requiredFields(schemaFor(kind), doc, kind)
  if (missing) throw new Error(`请填写必填字段 ${missing}。`)
  if (kind === 'NetworkPolicy' && getField(doc, ['spec', 'podSelector']) === undefined) throw new Error('请配置 NetworkPolicy 的 Pod 选择器。')
  return { yaml: JSON.stringify(doc), createOnly: true }
}

export function previewManifest(kind: CreateKind, draft: Manifest): Manifest {
  const doc = preparedManifest(kind, draft)
  if (kind === 'Secret') {
    // 扩展键和元数据也可能被填入敏感内容，预览只保留身份及数据键名。
    const safe: Manifest = { apiVersion: doc.apiVersion, kind, metadata: {} }
    for (const key of ['name', 'generateName', 'namespace']) {
      const v = getField(doc, ['metadata', key])
      if (typeof v === 'string') (safe.metadata as Manifest)[key] = v
    }
    if (typeof doc.type === 'string') safe.type = doc.type
    if (typeof doc.immutable === 'boolean') safe.immutable = doc.immutable
    for (const key of ['data', 'stringData']) if (plainObject(doc[key])) {
      safe[key] = Object.fromEntries(Object.keys(doc[key]).map(name => [name, '••••••']))
    }
    return safe
  }
  return doc
}

// 这里只输出由表单生成的 JSON 类型。带歧义的标量使用 JSON 双引号，保留 YAML 1.1 读入时的类型。
export function manifestYAML(value: FieldValue): string {
  function scalar(v: FieldValue): string {
    if (typeof v === 'string' && /^[a-zA-Z_][a-zA-Z0-9_./-]*$/.test(v) && !/^(?:y|n|yes|no|on|off|true|false|null)$/i.test(v)) return v
    return JSON.stringify(v)
  }
  function lines(v: FieldValue, depth: number): string[] {
    const pad = '  '.repeat(depth)
    if (Array.isArray(v) && v.length) return v.flatMap(item => {
      const child = lines(item, depth + 1)
      return [`${pad}- ${child[0].slice(pad.length + 2)}`, ...child.slice(1)]
    })
    if (plainObject(v) && Object.keys(v).length) return Object.entries(v).flatMap(([key, item]) => {
      const field = `${pad}${scalar(key)}:`
      if (item && typeof item === 'object' && Object.keys(item).length) return [field, ...lines(item, depth + 1)]
      return [`${field} ${scalar(item)}`]
    })
    return [`${pad}${scalar(v)}`]
  }
  return lines(value, 0).join('\n')
}
