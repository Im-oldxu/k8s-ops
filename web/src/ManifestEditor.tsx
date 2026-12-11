import { useMemo, useState } from 'react'
import { reportSchemaFieldErrors, SchemaField, type FieldValue } from './SchemaField'
import { resolveSchema, schemaVersion } from './createSchema'
import { apiVersionFor, fieldSchema, getField, isWorkload, manifestYAML, podTemplate, previewManifest, schemaFor,
  setField, type CreateKind, type FieldPath, type Manifest } from './createManifest'
import { clusterScoped } from './ResourceCatalog'
import { Icon } from './Icon'
import './manifest-editor.css'

type Props = { kind: CreateKind; draft: Manifest; onChange: (draft: Manifest) => void; initialSection?: string | null; targetNamespace?: string }
type Slot = (path: FieldPath, label?: string, required?: boolean, open?: boolean) => React.ReactNode
type Entry = [string, string]
const specific: Record<string, { tab: string; fields: Entry[] }> = {
  Service: { tab: '端口与流量', fields: [['spec.type', '服务类型'], ['spec.selector', 'Pod 标签选择器'], ['spec.ports', '服务端口'], ['spec.clusterIP', '集群 IP'], ['spec.externalName', '外部服务名'], ['spec.externalTrafficPolicy', '外部流量策略'], ['spec.sessionAffinity', '会话亲和性']] },
  Ingress: { tab: '路由与 TLS', fields: [['spec.ingressClassName', 'Ingress 类名'], ['spec.rules', '域名与路径规则'], ['spec.tls', 'TLS 证书与域名'], ['spec.defaultBackend', '默认后端']] },
  NetworkPolicy: { tab: '网络策略', fields: [['spec.podSelector', '目标 Pod 选择器'], ['spec.policyTypes', '策略方向'], ['spec.ingress', '入站规则'], ['spec.egress', '出站规则']] },
  IngressClass: { tab: '入口控制器', fields: [['spec.controller', '控制器标识'], ['spec.parameters', '控制器参数引用']] },
  ConfigMap: { tab: '配置数据', fields: [['data', '文本键值'], ['binaryData', '二进制键值（Base64）'], ['immutable', '不可变配置']] },
  Secret: { tab: '密钥数据', fields: [['type', 'Secret 类型'], ['stringData', '文本键值'], ['data', 'Base64 键值'], ['immutable', '不可变密钥']] },
  PersistentVolumeClaim: { tab: '存储请求', fields: [['spec.resources.requests.storage', '请求容量'], ['spec.accessModes', '访问模式'], ['spec.storageClassName', '存储类名'], ['spec.volumeMode', '卷模式'], ['spec.volumeName', '指定 PV'], ['spec.selector', '卷标签选择器'], ['spec.dataSource', '数据来源']] },
  PersistentVolume: { tab: '持久卷配置', fields: [['spec.capacity.storage', '卷容量'], ['spec.accessModes', '访问模式'], ['spec.storageClassName', '存储类名'], ['spec.persistentVolumeReclaimPolicy', '回收策略'], ['spec.volumeMode', '卷模式'], ['spec.csi', 'CSI 卷源'], ['spec.nfs', 'NFS 卷源'], ['spec.local', '本地卷源'], ['spec.nodeAffinity', '节点亲和性'], ['spec.mountOptions', '挂载选项']] },
  StorageClass: { tab: '存储供应', fields: [['provisioner', '供应器'], ['parameters', '供应器参数'], ['reclaimPolicy', '回收策略'], ['volumeBindingMode', '卷绑定模式'], ['allowVolumeExpansion', '允许扩容'], ['mountOptions', '挂载选项'], ['allowedTopologies', '允许的拓扑']] },
}
const controlFields: Record<string, Entry[]> = {
  Deployment: [['replicas', '副本数'], ['selector', 'Pod 选择器'], ['strategy', '更新策略'], ['minReadySeconds', '最短就绪秒数'], ['progressDeadlineSeconds', '进度期限（秒）'], ['revisionHistoryLimit', '保留修订数'], ['paused', '暂停更新']],
  StatefulSet: [['replicas', '副本数'], ['serviceName', '治理 Service 名称'], ['selector', 'Pod 选择器'], ['updateStrategy', '更新策略'], ['podManagementPolicy', 'Pod 管理策略'], ['volumeClaimTemplates', 'PVC 模板'], ['persistentVolumeClaimRetentionPolicy', 'PVC 保留策略'], ['ordinals', '序号设置']],
  DaemonSet: [['selector', 'Pod 选择器'], ['updateStrategy', '更新策略'], ['minReadySeconds', '最短就绪秒数'], ['revisionHistoryLimit', '保留修订数']],
  Job: [['parallelism', '并行数'], ['completions', '完成数'], ['completionMode', '完成模式'], ['backoffLimit', '失败重试上限'], ['activeDeadlineSeconds', '执行期限（秒）'], ['ttlSecondsAfterFinished', '结束后保留秒数'], ['podFailurePolicy', 'Pod 失败处理'], ['suspend', '暂停执行']],
  CronJob: [['schedule', '调度表达式'], ['timeZone', '时区'], ['concurrencyPolicy', '并发策略'], ['startingDeadlineSeconds', '启动期限（秒）'], ['successfulJobsHistoryLimit', '成功历史数'], ['failedJobsHistoryLimit', '失败历史数'], ['suspend', '暂停调度'], ['jobTemplate.spec.parallelism', '任务并行数'], ['jobTemplate.spec.backoffLimit', '任务失败重试上限']],
}

function ContainerFields({ kind, draft, onChange, slot, probes }: Props & { slot: Slot; probes: boolean }) {
  const [collection, setCollection] = useState<'containers' | 'initContainers'>('containers')
  const [cursor, setCursor] = useState(0)
  const path = [...podTemplate(kind), 'spec', collection]
  const stored = getField(draft, path)
  const containers = Array.isArray(stored) ? stored : []
  const index = Math.max(0, Math.min(cursor, containers.length - 1))
  const container = [...path, index]
  const update = (items: FieldValue[]) => onChange(setField(draft, path, items.length ? items : undefined))
  const columns: Entry[] = probes ? [
    ['readinessProbe', '就绪探针'], ['livenessProbe', '存活探针'], ['startupProbe', '启动探针'], ['lifecycle', '容器生命周期'],
  ] : [
    ['name', '容器名称'], ['image', '容器镜像'], ['imagePullPolicy', '镜像拉取策略'], ['workingDir', '工作目录'],
    ['command', '启动命令'], ['args', '启动参数'], ['ports', '容器端口'], ['env', '环境变量'], ['envFrom', '批量引用 ConfigMap / Secret'],
    ['resources.requests.cpu', 'CPU 请求'], ['resources.requests.memory', '内存请求'], ['resources.limits.cpu', 'CPU 上限'],
    ['resources.limits.memory', '内存上限'], ['volumeMounts', '卷挂载'], ['securityContext', '容器安全上下文'],
  ]
  return <><div className="mf-containers"><label>容器类型<select value={collection} onChange={e => {
    if (!reportSchemaFieldErrors(e.currentTarget.closest('.mf-editor'))) return
    setCollection(e.target.value as typeof collection); setCursor(0)
  }}><option value="containers">业务容器</option><option value="initContainers">初始化容器</option></select></label>
    {containers.length > 0 && <label>当前容器<select value={index} onChange={e => {
      if (reportSchemaFieldErrors(e.currentTarget.closest('.mf-editor'))) setCursor(Number(e.target.value))
    }}>
      {containers.map((item, i) => <option key={i} value={i}>{String(getField(item, ['name']) || `容器 ${i + 1}`)}</option>)}</select></label>}
    <button className="admin-button" type="button" onClick={e => {
      if (!reportSchemaFieldErrors(e.currentTarget.closest('.mf-editor'))) return
      const used = new Set(containers.map(item => getField(item, ['name'])))
      const prefix = collection === 'containers' ? 'app' : 'init'
      let number = containers.length + 1
      while (used.has(`${prefix}-${number}`)) number++
      update([...containers, { name: `${prefix}-${number}`, image: '' }]); setCursor(containers.length)
    }}><Icon name="plus" />添加容器</button>
    {containers.length > (collection === 'containers' ? 1 : 0) && <button className="admin-button" type="button"
      onClick={() => { update(containers.filter((_, i) => i !== index)); setCursor(Math.max(0, index - 1)) }}>移除当前容器</button>}
  </div>
    {containers.length > 0 && <div className="mf-fields">{columns.map(([field, label]) => slot([...container, ...field.split('.')], label, field === 'name' || field === 'image'))}</div>}
  </>
}

function ManifestPreview({ kind, draft }: Pick<Props, 'kind' | 'draft'>) {
  const text = manifestYAML(previewManifest(kind, draft))
  return <aside className="mf-preview" aria-label="实时清单预览">
    <div className="mf-preview-head"><h3><Icon name="terminal" />清单预览</h3><span>YAML</span></div>
    {kind === 'Secret' && <p>Secret 值已遮盖</p>}
    <pre tabIndex={0} aria-label="当前 YAML 清单"><code>{text.split('\n').map((line, i) => {
      const field = /^(\s*(?:- )?)([A-Za-z_][\w.-]*:)(.*)$/.exec(line)
      return <span className="mf-code-line" key={i}>{field ? <>{field[1]}<b>{field[2]}</b>{field[3]}</> : line}{'\n'}</span>
    })}</code></pre>
  </aside>
}

const sectionTitles: Record<string, string> = {
  containers: '容器与资源', probes: '探针与生命周期', scheduling: '调度与存储', controller: '控制器策略', all: '全部字段',
}

export function ManifestEditor({ kind, draft, onChange, initialSection, targetNamespace }: Props) {
  const workload = isWorkload(kind)
  const singleTarget = targetNamespace !== undefined
  const rootSchema = useMemo(() => {
    const root = schemaFor(kind)
    const meta = root.properties?.metadata
    if (!singleTarget || !meta || clusterScoped(kind)) return root
    const metadata = resolveSchema(meta)
    const properties = { ...metadata.properties }
    delete properties.namespace
    return { ...root, properties: { ...root.properties, metadata: { ...metadata, properties } } }
  }, [kind, singleTarget])
  const previewDraft = targetNamespace ? setField(draft, ['metadata', 'namespace'], targetNamespace) : draft
  const version = apiVersionFor(kind)
  const apiGroup = version === 'v1' ? 'core' : version.split(/[./]/)[0]
  const kindSlug = kind.replace(/([a-z])([A-Z])/g, '$1-$2').toLowerCase()
  const reference = `https://kubernetes.io/docs/reference/kubernetes-api/${apiGroup}/${kindSlug}-v1/`
  const other = specific[kind]
  const tabs = ['常用设置', ...(workload ? ['容器与资源', '探针与生命周期', '调度与存储', '控制器策略'] : [other.tab]), '全部字段']
  const [tab, setTab] = useState(() => {
    const title = initialSection === 'settings' ? other?.tab : sectionTitles[initialSection ?? '']
    return tabs.includes(title) ? title : '常用设置'
  })
  const pod = [...podTemplate(kind), 'spec']
  const slot: Slot = (path, label, required, open) => {
    const schema = fieldSchema(kind, path)
    if (!schema) return null
    const text = path.join('.')
    return <div className="mf-slot" data-path={text} key={text}><SchemaField schema={schema} name={String(path.at(-1))}
      path={text} label={label} required={required} open={open} sensitive={kind === 'Secret' && (path[0] === 'data' || path[0] === 'stringData')}
      value={getField(draft, path)} onChange={value => onChange(setField(draft, path, value))} /></div>
  }
  const slots = (entries: Entry[], prefix: FieldPath = []) => entries.map(([field, label]) => slot([...prefix, ...field.split('.')], label))
  let content
  if (tab === '常用设置') {
    content = <div className="mf-fields">
      {slot(['metadata', 'name'], '资源名称', !getField(draft, ['metadata', 'generateName']))}
      {!singleTarget && !clusterScoped(kind) && slot(['metadata', 'namespace'], '清单命名空间')}
      {workload && <>
        {slot([...pod, 'containers', 0, 'image'], '容器镜像', true)}
        {slot([...pod, 'containers', 0, 'name'], '容器名称', true)}
        {(kind === 'Deployment' || kind === 'StatefulSet') && slot(['spec', 'replicas'], '副本数')}
        {kind === 'StatefulSet' && slot(['spec', 'serviceName'], '治理 Service 名称')}
        {kind === 'CronJob' && slot(['spec', 'schedule'], '调度表达式', true)}
        {kind === 'Job' && slot(['spec', 'completions'], '完成数')}
      </>}
      {!workload && slots(other.fields.slice(0, 3))}
      {slot(['metadata', 'labels'], '资源标签')}{slot(['metadata', 'annotations'], '注解')}
    </div>
  } else if (tab === '容器与资源' || tab === '探针与生命周期') {
    content = <ContainerFields kind={kind} draft={draft} onChange={onChange} slot={slot} probes={tab === '探针与生命周期'} />
  } else if (tab === '调度与存储') {
    content = <div className="mf-fields">{slots([
      ['volumes', '数据卷'], ['nodeSelector', '节点选择器'], ['affinity', '亲和性与反亲和性'], ['tolerations', '污点容忍'],
      ['topologySpreadConstraints', '拓扑分布'], ['imagePullSecrets', '镜像拉取凭据'], ['serviceAccountName', '服务账号'],
      ['securityContext', 'Pod 安全上下文'], ['terminationGracePeriodSeconds', '优雅终止秒数'], ['priorityClassName', '优先级类'],
      ['dnsPolicy', 'DNS 策略'], ['dnsConfig', 'DNS 配置'],
    ], pod)}</div>
  } else if (tab === '控制器策略') {
    content = <div className="mf-fields">
      {slots(controlFields[kind], ['spec'])}{slot([...podTemplate(kind), 'metadata', 'labels'], 'Pod 模板标签')}
      {slot([...podTemplate(kind), 'metadata', 'annotations'], 'Pod 模板注解')}
    </div>
  } else if (tab === '全部字段') {
    content = <SchemaField name={kind} path={kind} schema={rootSchema} value={draft} label={`${kind} 创建字段`} open
      onChange={value => {
        if (value === undefined) onChange({})
        else if (value && typeof value === 'object' && !Array.isArray(value)) onChange(value)
      }} />
  } else {
    content = <div className="mf-fields">{slots(other.fields)}</div>
  }
  return <div className="mf-editor"><div className="mf-section-head">
    {!singleTarget && <h3>{kind}</h3>}<code>{version}</code><span>{clusterScoped(kind) ? '集群级' : '命名空间级'}</span>
    <a href={reference} target="_blank" rel="noreferrer" aria-label={`${kind} 官方字段参考，表单基线 ${schemaVersion}`}>Kubernetes {schemaVersion} · 字段参考 ↗</a>
  </div><div className="mf-builder"><div className="mf-config">
    <div role="group" aria-label={`${kind} 配置分组`} className="mf-tabs">{tabs.map(title => <button type="button" key={title}
      aria-pressed={tab === title} onClick={e => {
        if (reportSchemaFieldErrors(e.currentTarget.closest('.mf-editor'))) setTab(title)
      }}>{title}</button>)}</div>
    <div className="mf-tab-body" key={tab === '探针与生命周期' || tab === '容器与资源' ? 'containers' : tab}>{content}</div>
  </div><ManifestPreview kind={kind} draft={previewDraft} /></div></div>
}
