import { useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { resolveSchema, type Schema } from './createSchema'
import { Icon } from './Icon'
import './schema-field.css'

export type FieldValue = string | number | boolean | null | FieldValue[] | { [key: string]: FieldValue }
type FieldObject = { [key: string]: FieldValue }
type FieldProps = {
  schema: Schema
  name: string
  path: string
  value: FieldValue | undefined
  onChange: (value: FieldValue | undefined) => void
  label?: string
  required?: boolean
  sensitive?: boolean
  open?: boolean
}
type EditorProps = FieldProps & {
  active: boolean
  action?: ReactNode
  multiline?: boolean
}

const labels: Record<string, string> = {
  apiVersion: 'API 版本', kind: '资源类型', metadata: '元数据', spec: '规格', template: 'Pod 模板',
  name: '名称', generateName: '名称前缀', namespace: '命名空间', labels: '标签', annotations: '注解',
  finalizers: '终结器', ownerReferences: '属主引用', replicas: '副本数', selector: '选择器',
  matchLabels: '匹配标签', matchExpressions: '标签匹配表达式', key: '键名', operator: '运算符', values: '匹配值',
  containers: '业务容器', initContainers: '初始化容器', image: '镜像', imagePullPolicy: '镜像拉取策略',
  imagePullSecrets: '镜像拉取凭据', ports: '端口', containerPort: '容器端口', hostPort: '主机端口',
  hostIP: '主机 IP', protocol: '协议', command: '启动命令', args: '启动参数', workingDir: '工作目录',
  env: '环境变量', envFrom: '批量导入环境变量', value: '值', valueFrom: '值来源', prefix: '前缀',
  fieldRef: '对象字段引用', fieldPath: '字段路径', resourceFieldRef: '容器资源引用', resource: '资源',
  configMapKeyRef: '配置项键引用', secretKeyRef: 'Secret 键引用', configMapRef: '配置项引用',
  secretRef: 'Secret 引用', optional: '允许缺省', resources: '资源配额', requests: '资源请求', limits: '资源上限',
  livenessProbe: '存活探针', readinessProbe: '就绪探针', startupProbe: '启动探针', exec: '执行命令',
  httpGet: 'HTTP 检查', tcpSocket: 'TCP 连接检查', grpc: 'gRPC 检查', httpHeaders: 'HTTP 请求头',
  scheme: '协议方案', initialDelaySeconds: '首次检查延迟（秒）', periodSeconds: '检查周期（秒）',
  timeoutSeconds: '超时（秒）', successThreshold: '连续成功次数', failureThreshold: '连续失败次数',
  lifecycle: '生命周期钩子', postStart: '启动后执行', preStop: '停止前执行', restartPolicy: '重启策略',
  securityContext: '安全上下文', runAsUser: '运行用户 ID', runAsGroup: '运行组 ID', runAsNonRoot: '要求非 root 用户',
  readOnlyRootFilesystem: '只读根文件系统', privileged: '特权模式', allowPrivilegeEscalation: '允许提升权限',
  capabilities: 'Linux 能力', add: '添加', drop: '移除', fsGroup: '卷文件系统组',
  serviceAccountName: '服务账号', automountServiceAccountToken: '自动挂载服务账号令牌', nodeName: '节点名称',
  nodeSelector: '节点选择器', affinity: '亲和性', nodeAffinity: '节点亲和性', podAffinity: 'Pod 亲和性',
  podAntiAffinity: 'Pod 反亲和性', tolerations: '污点容忍', effect: '效果', tolerationSeconds: '容忍时长（秒）',
  topologySpreadConstraints: '拓扑分布约束', topologyKey: '拓扑键', priorityClassName: '优先级类',
  hostNetwork: '使用主机网络', dnsPolicy: 'DNS 策略', dnsConfig: 'DNS 配置', hostname: '主机名',
  terminationGracePeriodSeconds: '终止宽限期（秒）', strategy: '部署策略', updateStrategy: '更新策略',
  rollingUpdate: '滚动更新', maxSurge: '最大额外副本', maxUnavailable: '最大不可用副本',
  revisionHistoryLimit: '保留历史版本数', minReadySeconds: '最短就绪时间（秒）', paused: '暂停部署',
  schedule: '调度表达式', timeZone: '时区', jobTemplate: '任务模板', concurrencyPolicy: '并发策略',
  suspend: '暂停调度', completions: '完成数', parallelism: '并行数', backoffLimit: '重试上限',
  successfulJobsHistoryLimit: '成功任务保留数', failedJobsHistoryLimit: '失败任务保留数',
  activeDeadlineSeconds: '运行时限（秒）', ttlSecondsAfterFinished: '完成后保留时长（秒）',
  type: '类型', immutable: '不可变', data: '数据', stringData: '文本数据', binaryData: '二进制数据',
  configMap: '配置项', secret: 'Secret 卷', secretName: 'Secret 名称', items: '映射条目', mode: '权限模式',
  defaultMode: '默认权限模式', port: '端口', targetPort: '目标端口', nodePort: '节点端口', appProtocol: '应用协议',
  clusterIP: '集群 IP', clusterIPs: '集群 IP 列表', externalIPs: '外部 IP', externalName: '外部域名',
  sessionAffinity: '会话亲和性', externalTrafficPolicy: '外部流量策略', internalTrafficPolicy: '内部流量策略',
  ipFamilies: 'IP 地址族', ipFamilyPolicy: 'IP 地址族策略', loadBalancerClass: '负载均衡器类型',
  ingressClassName: 'Ingress 类名称', controller: '控制器', rules: '路由规则', tls: 'TLS 配置',
  hosts: '域名列表', host: '主机或域名', http: 'HTTP 路由', paths: '路径列表', path: '路径',
  pathType: '路径匹配类型', backend: '后端', defaultBackend: '默认后端', service: '服务', serviceName: '服务名称',
  number: '端口号', ingress: '入站规则', egress: '出站规则', policyTypes: '策略方向', from: '来源', to: '目标',
  podSelector: 'Pod 选择器', namespaceSelector: '命名空间选择器', ipBlock: 'IP 网段', cidr: 'CIDR 网段',
  except: '排除网段', endPort: '结束端口', volumes: '数据卷', volumeMounts: '卷挂载', volumeDevices: '块设备',
  mountPath: '挂载路径', subPath: '卷内子路径', subPathExpr: '子路径表达式', readOnly: '只读挂载',
  mountPropagation: '挂载传播', devicePath: '设备路径', emptyDir: '临时目录卷', medium: '存储介质',
  sizeLimit: '容量上限', hostPath: '主机目录卷', persistentVolumeClaim: '持久卷声明', claimName: '声明名称',
  volumeClaimTemplates: '持久卷声明模板', volumeName: '卷名称', volumeMode: '卷模式', accessModes: '访问模式',
  capacity: '容量', storageClassName: '存储类名称', storage: '存储容量', claimRef: '声明引用',
  persistentVolumeReclaimPolicy: '持久卷回收策略', reclaimPolicy: '回收策略', mountOptions: '挂载选项',
  provisioner: '存储驱动', parameters: '驱动参数', volumeBindingMode: '卷绑定模式', allowVolumeExpansion: '允许卷扩容',
  allowedTopologies: '允许的拓扑', local: '本地卷', nfs: 'NFS 卷', server: '服务器', csi: 'CSI 卷',
  driver: '驱动名称', volumeHandle: '卷标识', fsType: '文件系统类型', volumeAttributes: '卷属性',
  projected: '投射卷', sources: '投射来源', downwardAPI: 'Downward API 卷', dataSource: '数据来源',
}

const itemLabels: Record<string, string> = {
  containers: '容器', initContainers: '初始化容器', ports: '端口', env: '环境变量', envFrom: '变量来源',
  volumeMounts: '挂载', volumes: '数据卷', rules: '规则', paths: '路径', args: '参数', command: '命令项',
  accessModes: '访问模式', tls: 'TLS 配置', volumeClaimTemplates: '卷声明模板', ingress: '入站规则', egress: '出站规则',
  from: '来源', to: '目标', mountOptions: '挂载选项', imagePullSecrets: '镜像拉取凭据', tolerations: '污点容忍',
}
const priority = [
  'name', 'image', 'ports', 'env', 'resources', 'volumeMounts', 'readinessProbe', 'livenessProbe', 'startupProbe',
  'containers', 'initContainers', 'volumes', 'metadata', 'spec', 'template', 'selector', 'replicas',
  'labels', 'annotations', 'generateName', 'namespace', 'matchLabels', 'matchExpressions',
  'data', 'stringData', 'binaryData', 'type', 'immutable', 'rules', 'tls', 'ingressClassName', 'defaultBackend',
  'podSelector', 'policyTypes', 'ingress', 'egress', 'port', 'targetPort', 'containerPort', 'protocol', 'nodePort',
  'value', 'valueFrom', 'configMapKeyRef', 'secretKeyRef', 'requests', 'limits', 'mountPath', 'readOnly',
  'emptyDir', 'configMap', 'secret', 'persistentVolumeClaim', 'hostPath', 'csi', 'nfs', 'local',
  'accessModes', 'capacity', 'storageClassName', 'volumeMode', 'persistentVolumeReclaimPolicy', 'parameters',
  'httpGet', 'tcpSocket', 'exec', 'grpc', 'path', 'host', 'periodSeconds', 'timeoutSeconds',
  'imagePullSecrets', 'serviceAccountName', 'nodeSelector', 'tolerations', 'securityContext', 'restartPolicy',
  'schedule', 'jobTemplate', 'timeZone', 'concurrencyPolicy', 'backoffLimit', 'parallelism', 'completions',
]
const rank = new Map(priority.map((name, index) => [name, index]))
const batch = 10
const noProperties: Record<string, Schema> = {}
const metadataReadOnly = new Set(['uid', 'selfLink', 'resourceVersion', 'generation', 'creationTimestamp',
  'deletionTimestamp', 'deletionGracePeriodSeconds', 'managedFields', 'clusterName'])

function own<T>(record: Record<string, T> | undefined, key: string): T | undefined {
  return record && Object.hasOwn(record, key) ? record[key] : undefined
}
function isObject(value: FieldValue | undefined): value is FieldObject {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
function compact(record: FieldObject) {
  return Object.keys(record).length ? record : undefined
}
function childPath(path: string, key: string | number) {
  return path ? `${path}.${key}` : String(key)
}
function readOnly(schema: Schema, name: string, path: string) {
  const resolved = resolveSchema(schema)
  for (const node of [schema, resolved]) {
    if ('readOnly' in node && node.readOnly === true) return true
    if (/(?:^|[.!?]\s+)(?:this field is )?read[- ]only(?:[.;]|$)/i.test(node.description ?? '')) return true
  }
  return (metadataReadOnly.has(name) && /(?:^|[./])metadata[./][^./]+$/.test(path))
    || (name === 'status' && /^(?:[A-Z][\w]*[./])?status$/.test(path))
}
function titleFor(name: string) {
  return own(labels, name) ?? name
}
function Title({ name, label, required }: Pick<FieldProps, 'name' | 'label' | 'required'>) {
  const title = label ?? titleFor(name)
  return <span className="sf-title"><span>{title}</span>{name && name !== title && <code>{name}</code>}
    {required && <span className="sf-required">必填</span>}</span>
}
function Remove({ label, onClick }: { label: string; onClick: () => void }) {
  return <button type="button" className="sf-remove" aria-label={label} title={label} onClick={onClick}><Icon name="close" /></button>
}

function Disclosure({ heading, count, open = false, action, children }: {
  heading: ReactNode; count: string; open?: boolean; action?: ReactNode; children: ReactNode
}) {
  const [visited, setVisited] = useState(open)
  return <div className="sf-group">
    <details open={open || undefined} onToggle={e => { if (e.currentTarget.open) setVisited(true) }}>
      <summary><Icon name="chevron" />{heading}<span className="sf-count">{count}</span></summary>
      {(open || visited) && <div className="sf-body">{children}</div>}
    </details>
    {action && <div className="sf-group-action">{action}</div>}
  </div>
}

function FieldPicker({ names, onPick }: { names: string[]; onPick: (name: string) => void }) {
  const [opened, setOpened] = useState(false)
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(batch)
  const toggle = useRef<HTMLButtonElement>(null)
  const id = useId()
  if (!names.length) return null
  const matches = opened ? names.filter(name => `${name} ${titleFor(name)}`.toLowerCase().includes(query.trim().toLowerCase())) : []
  function close() {
    setOpened(false)
    setQuery('')
    setLimit(batch)
    toggle.current?.focus()
  }
  function pick(name: string) {
    close()
    onPick(name)
  }
  return <div className="sf-picker" onKeyDown={e => {
    if (opened && e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close() }
  }}>
    <button className="admin-button sf-add" ref={toggle} type="button" aria-expanded={opened} aria-controls={id}
      onClick={() => opened ? close() : setOpened(true)}><Icon name="plus" />选择可选字段 <span>{names.length}</span></button>
    {opened && <div className="sf-options" id={id}><label className="admin-field sf-search">
      <Icon name="search" /><input autoFocus type="search" aria-label="搜索可选字段" placeholder="按中文或 API 字段名搜索"
        value={query} onChange={e => { setQuery(e.target.value); setLimit(batch) }}
        onKeyDown={e => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); if (matches.length) pick(matches[0]) }
        }} /></label>
      <div className="sf-matches">{matches.slice(0, limit).map(name =>
        <button type="button" key={name} onClick={() => pick(name)}><Title name={name} /></button>)}</div>
      {!matches.length && <span className="field-hint" role="status">没有匹配的可选字段</span>}
      {limit < matches.length && <button type="button" className="admin-button" onClick={() => setLimit(limit + batch)}>显示更多匹配字段</button>}
    </div>}
  </div>
}

function ObjectEditor(props: EditorProps) {
  const { schema, path, value, onChange, sensitive } = props
  const properties = schema.properties ?? noProperties
  const names = useMemo(() => Object.keys(properties).filter(name => !readOnly(properties[name], name, childPath(path, name)))
    .sort((a, b) => (rank.get(a) ?? priority.length) - (rank.get(b) ?? priority.length)), [properties, path])
  const required = new Set(schema.required)
  const record = isObject(value) ? value : undefined
  const [chosen, setChosen] = useState(new Map<string, boolean>())
  const [limit, setLimit] = useState(batch)
  const focusName = useRef<string | null>(null)
  const grid = useRef<HTMLDivElement>(null)
  const suggestions = new Set(names.slice(0, names.includes('image') && names.includes('volumeMounts') ? 9 : 6))
  const configured = names.filter(name => required.has(name) || own(record, name) !== undefined)
  const visible = names.filter(name => required.has(name) || own(record, name) !== undefined || (chosen.get(name) ?? suggestions.has(name)))
  const visibleSet = new Set(visible)
  const byImportance = new Set([...configured, ...visible])
  const firstPage = new Set(Array.from(byImportance).slice(0, limit))
  const displayed = visible.filter(name => firstPage.has(name) || chosen.get(name))
  const extras = useMemo(() => record && compact(Object.fromEntries(Object.entries(record)
    .filter(([key]) => !Object.hasOwn(properties, key)))), [record, properties])
  useLayoutEffect(() => {
    if (!focusName.current) return
    const field = Array.from(grid.current?.children ?? []).find(el => el.getAttribute('data-property') === focusName.current)
    field?.querySelector<HTMLElement>('input,select,textarea,summary')?.focus()
    focusName.current = null
  }, [chosen])
  function change(name: string, next: FieldValue | undefined) {
    if (next !== undefined) { onChange({ ...record, [name]: next }); return }
    const updated = { ...record }
    delete updated[name]
    onChange(compact(updated))
  }
  return <>
    {displayed.length > 0 && <div className="sf-properties" ref={grid}>{displayed.map(name => {
      const isRequired = required.has(name)
      const fieldValue = own(record, name)
      return <div key={name} data-property={name}><Field schema={properties[name]} name={name} path={childPath(path, name)}
        required={isRequired} active={record !== undefined || Boolean(props.required && props.active)}
        sensitive={sensitive} value={fieldValue} open={chosen.get(name) === true} onChange={next => {
          if (next === undefined && fieldValue !== undefined && !chosen.get(name)) {
            setChosen(new Map(chosen).set(name, true))
          }
          change(name, next)
        }}
        action={!isRequired && (fieldValue !== undefined || chosen.get(name)) &&
          <Remove label={`移除字段 ${name}`} onClick={() => {
            setChosen(new Map(chosen).set(name, false))
            if (fieldValue !== undefined) change(name, undefined)
          }} />} /></div>
    })}</div>}
    {displayed.length < visible.length && <button type="button" className="admin-button sf-more" onClick={() => setLimit(limit + batch)}>
      显示更多字段（余 {visible.length - displayed.length}）</button>}
    <FieldPicker names={names.filter(name => !visibleSet.has(name))} onPick={name => {
      focusName.current = name
      setChosen(new Map(chosen).set(name, true))
    }} />
    {schema.additionalProperties && !readOnly(schema.additionalProperties, '', path) && <CollectionEditor {...props} schema={schema.additionalProperties} dictionary
      reserved={properties} value={extras} onChange={next => {
        const fixed = Object.entries(record ?? {}).filter(([key]) => Object.hasOwn(properties, key))
        onChange(compact(Object.fromEntries([...fixed, ...Object.entries(isObject(next) ? next : {})])))
      }} />}
    {!names.some(name => required.has(name)) && (!record || !Object.keys(record).length) &&
      <button type="button" className="sf-text-button" onClick={() => onChange(record ? undefined : {})}>
        {record ? '移除空对象' : '使用空对象 {}'}</button>}
  </>
}

type Row = { id: number; key: string; savedKey: string; value?: FieldValue; added?: boolean }
function sameValue(a: FieldValue | undefined, b: FieldValue | undefined): boolean {
  if (Object.is(a, b)) return true
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((item, i) => sameValue(item, b[i]))
  if (!isObject(a) || !isObject(b)) return false
  const keys = Object.keys(a)
  return keys.length === Object.keys(b).length && keys.every(key => Object.hasOwn(b, key) && sameValue(a[key], b[key]))
}
function initialRows(value: FieldValue | undefined, dictionary: boolean, start: number): Row[] {
  const entries = dictionary && isObject(value) ? Object.entries(value) : Array.isArray(value) ? value.map(item => ['', item] as const) : []
  return entries.map(([key, item], i) => ({ id: start + i, key, savedKey: key, value: item }))
}
function keyError(row: Row, rows: Row[], reserved: Record<string, Schema>) {
  if (!row.key.trim()) return row.key || row.value !== undefined ? '请填写键名。' : ''
  if (Object.hasOwn(reserved, row.key)) return '此键已由固定字段使用。'
  if (rows.some(other => other.id !== row.id && other.savedKey === row.key)) return '键名已存在。'
  return ''
}
function CollectionEditor(props: EditorProps & { dictionary?: boolean; reserved?: Record<string, Schema> }) {
  const { schema, value, onChange, dictionary = false, reserved = noProperties } = props
  const [state, setState] = useState(() => {
    const rows = initialRows(value, dictionary, 0)
    return { rows, source: value, nextId: rows.length }
  })
  const listId = useId()
  const focusId = useRef<number | null>(null)
  const list = useRef<HTMLDivElement>(null)
  const [limit, setLimit] = useState(batch)
  const { rows } = state
  // 父层替换清单时放弃旧草稿。父层回传相同内容时保留行身份、焦点和未填写的行。
  if (!sameValue(state.source, value)) {
    const replacement = initialRows(value, dictionary, state.nextId)
    setState({ rows: replacement, source: value, nextId: state.nextId + replacement.length })
  }
  useLayoutEffect(() => {
    if (focusId.current === null) return
    list.current?.querySelector(`[data-row="${focusId.current}"]`)?.querySelector<HTMLElement>('input,select,textarea,summary')?.focus()
    focusId.current = null
  }, [rows])
  function publish(updated: Row[]) {
    // 字典键只作为自有数据写入，带点、斜杠或 __proto__ 的键都不会参与对象寻址。
    const next = dictionary
      ? compact(Object.fromEntries(updated.filter(row => row.savedKey && row.value !== undefined).map(row => [row.savedKey, row.value!])))
      : updated.flatMap(row => row.value === undefined ? [] : [row.value])
    const wasExplicitlyEmpty = value !== null && typeof value === 'object' && !Object.keys(value).length
    const empty = next === undefined || (Array.isArray(next) && !next.length)
    const output = empty ? (wasExplicitlyEmpty ? value : undefined) : next
    setState({ ...state, rows: updated, source: output })
    if (!sameValue(value, output)) onChange(output)
  }
  function rename(row: Row, key: string) {
    const edited = { ...row, key }
    if (!key.trim()) edited.savedKey = ''
    else if (!keyError(edited, rows, reserved)) edited.savedKey = key
    publish(rows.map(other => other.id === row.id ? edited : other))
  }
  function add() {
    const id = state.nextId
    focusId.current = id
    setState({ ...state, nextId: id + 1, rows: [...rows, { id, key: '', savedKey: '', added: true }] })
  }
  const subject = dictionary ? '键值对' : own(itemLabels, props.name) ?? '列表项'
  const hidden = rows.slice(limit).filter(row => !row.added).length
  const keyHint = /(?:^|\.)(requests|limits|capacity)$/.test(props.path) ? '例如 cpu、memory 或 storage' : '输入键名'
  return <div className="sf-collection" ref={list}>
    {rows.map((row, index) => {
      if (index >= limit && !row.added) return null
      const invalidKey = dictionary ? keyError(row, rows, reserved) : ''
      let issue = invalidKey
      if (dictionary && !issue) {
        if (row.key !== row.savedKey) issue = '此键名现已可用，请确认键名。'
        else if (row.key && row.value === undefined) issue = '请填写值或删除此行。'
      }
      const remove = <Remove label={`删除${subject} ${index + 1}`} onClick={() => publish(rows.filter(other => other.id !== row.id))} />
      return <div className={dictionary ? 'sf-map-row' : 'sf-array-row'} data-row={row.id} key={row.id}>
        {dictionary && <label className="admin-field sf-map-key"><span>键名</span><input aria-label={`键名 ${index + 1}`}
          autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder={keyHint} value={row.key}
          aria-invalid={Boolean(issue)} aria-describedby={issue ? `${listId}-${row.id}-error` : undefined}
          ref={el => { el?.setCustomValidity(issue) }}
          onChange={e => rename(row, e.target.value)} onBlur={() => {
            if (row.key !== row.savedKey && !invalidKey) rename(row, row.key)
          }} />{issue && <span className="field-error" id={`${listId}-${row.id}-error`} role="alert">{issue}</span>}</label>}
        <Field schema={schema} name="" label={dictionary ? '值' : `${subject} ${index + 1}`} path={childPath(props.path, index)}
          value={row.value} active={row.value !== undefined} sensitive={props.sensitive}
          multiline={dictionary && /(?:^|\.)(data|annotations)$/.test(props.path)} open={row.added || index === 0}
          onChange={next => publish(rows.map(other => other.id === row.id ? { ...row, value: next } : other))}
          action={remove} />
      </div>
    })}
    <div className="sf-tools"><button type="button" className="admin-button sf-add" onClick={add}><Icon name="plus" />添加{subject}</button>
      {hidden > 0 && <button type="button" className="admin-button sf-more" onClick={() => setLimit(limit + batch)}>显示更多（余 {hidden} 项）</button>}
      {!dictionary && (!Array.isArray(value) || !value.length) && <button type="button" className="sf-text-button"
        onClick={() => {
          const next = Array.isArray(value) ? undefined : []
          setState({ ...state, source: next })
          onChange(next)
        }}>{Array.isArray(value) ? '撤销空数组' : '设为空数组 []'}</button>}</div>
  </div>
}

function quantity(schema: Schema) {
  return /(?:^|[./])Quantity$/i.test(schema.ref ?? '') || schema.format?.toLowerCase() === 'quantity'
    || /^Quantity is a fixed-point/i.test(schema.description ?? '')
}
function intOrString(schema: Schema) {
  return schema.intOrString || schema.format === 'int-or-string' || /(?:^|[./])IntOrString$/.test(schema.ref ?? '')
}
type Parsed = { value?: FieldValue; error?: string }
const integerText = /^[+-]?\d+$/
function parseText(text: string, schema: Schema, asText: boolean): Parsed {
  if (text === '') return {}
  if (schema.enum?.length && !schema.enum.includes(text)) return { error: '请选择有效的枚举值。' }
  if (schema.type === 'boolean') return text === 'true' || text === 'false' ? { value: text === 'true' } : { error: '请输入 true 或 false。' }
  const mixed = intOrString(schema)
  if (quantity(schema) || (mixed && (asText || !/^-?(?:0|[1-9]\d*)$/.test(text)))) return { value: text }
  if (!mixed && schema.type !== 'integer' && schema.type !== 'number') return { value: text }
  const integer = mixed || schema.type === 'integer'
  if (integer && !integerText.test(text)) return { error: '请输入整数。' }
  if (!integer && !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(text)) return { error: '请输入有效数值。' }
  const number = Number(text)
  if (integer && !Number.isSafeInteger(number)) return { error: '可精确填写的整数范围为 −9007199254740991 至 9007199254740991。' }
  if ((schema.format === 'int32' || schema.format === 'int-or-string') && (number < -2147483648 || number > 2147483647)) {
    return { error: mixed ? '数值超出 32 位整数范围。若要填写字符串，请选「保留文本」。' : '数值超出 32 位整数范围。' }
  }
  return Number.isFinite(number) ? { value: number } : { error: '数值超出可表示范围。' }
}

// 密码控件只接收单行。每个换行在控件中占用一个遮盖字符，增删和粘贴仍基于原字符串的位置。
function SecretInput({ text, change, id, required, error }: {
  text: string; change: (text: string) => void; id: string; required: boolean; error?: string
}) {
  const display = text.replace(/[\r\n]/g, '↵')
  const caret = useRef<number | null>(null)
  function insert(input: HTMLInputElement, content: string) {
    const start = input.selectionStart ?? text.length
    caret.current = start + content.length
    change(text.slice(0, start) + content + text.slice(input.selectionEnd ?? start))
  }
  return <input id={id} type="password" required={required} autoComplete="off" autoCapitalize="none"
    spellCheck={false} placeholder="输入或粘贴，可含多行" title="可粘贴多行文本，Shift + Enter 换行"
    aria-invalid={Boolean(error)} aria-describedby={error ? `${id}-error` : undefined}
    ref={input => {
      if (!input) return
      if (input.value !== display) input.value = display
      if (caret.current !== null) { input.setSelectionRange(caret.current, caret.current); caret.current = null }
      input.setCustomValidity(error ?? '')
    }}
    onChange={e => {
      const input = e.currentTarget
      const after = input.selectionEnd ?? input.value.length
      const before = text.length - (input.value.length - after)
      let start = 0
      while (start < Math.min(before, after) && display[start] === input.value[start]) start++
      change(text.slice(0, start) + input.value.slice(start, after) + text.slice(before))
    }}
    onPaste={e => { e.preventDefault(); insert(e.currentTarget, e.clipboardData.getData('text/plain')) }}
    onKeyDown={e => {
      if (e.shiftKey && e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); insert(e.currentTarget, '\n') }
    }} />
}

function ScalarEditor({ name, label, required, active, schema, value, onChange, sensitive, multiline, action }: EditorProps) {
  const id = useId()
  const mixed = !quantity(schema) && Boolean(intOrString(schema))
  const scalar = value == null || typeof value === 'object' ? '' : String(value)
  const initial = { source: value, text: scalar, asText: mixed && typeof value === 'string' && integerText.test(value) }
  const [draft, setDraft] = useState(initial)
  if (!Object.is(draft.source, value)) setDraft(initial)
  const { text, asText } = draft
  const parsed = parseText(text, schema, asText)
  function edit(next: string, forceText = asText) {
    const result = parseText(next, schema, forceText)
    setDraft({ source: result.value, text: next, asText: forceText })
    if (!Object.is(result.value, value)) onChange(result.value)
  }
  const options = schema.enum?.length ? schema.enum : schema.type === 'boolean' ? ['true', 'false'] : undefined
  const unknownOption = value != null && options !== undefined && !options.includes(scalar)
  const error = parsed.error ?? (unknownOption ? '当前值不在可选范围内。' : undefined)
  const allowEmpty = !required && !options && !quantity(schema) && (schema.type === 'string' || mixed)
  const enforced = Boolean(required && active)
  const attrs = { id, required: enforced, 'aria-invalid': Boolean(error),
    'aria-describedby': error ? `${id}-error` : undefined, autoComplete: 'off', autoCapitalize: 'none', spellCheck: false }
  const validity = (el: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement | null) => { el?.setCustomValidity(error ?? '') }
  let control: ReactNode
  if (sensitive) control = <SecretInput id={id} text={text} change={edit} required={enforced} error={error} />
  else if (options) {
    // 空串也可以是显式枚举值，用独立选项表示未设置。
    let emptyOption = '—'
    while (options.includes(emptyOption) || emptyOption === scalar) emptyOption += '—'
    control = <select {...attrs} ref={validity} value={value == null ? '' : scalar === '' ? emptyOption : scalar} onChange={e => {
      const next = e.target.value
      onChange(next === '' ? undefined : next === emptyOption ? '' : parseText(next, schema, false).value)
    }}><option value="">未设置</option>
      {unknownOption && <option value={scalar || emptyOption} disabled>{scalar || '空字符串'}（无效值）</option>}
      {options.map(option => <option value={option || emptyOption} key={option}>{schema.type === 'boolean'
        ? option === 'true' ? '是（true）' : '否（false）' : option || '空字符串'}</option>)}</select>
  } else if (!mixed && !quantity(schema) && (multiline || /[\r\n]/.test(text))) {
    control = <textarea {...attrs} ref={validity} rows={3} value={text} onChange={e => edit(e.target.value)} />
  } else {
    const placeholder = quantity(schema) ? '例如 250m、128Mi 或 1Gi' : mixed ? '例如 80、http 或 25%' : undefined
    control = <input {...attrs} ref={validity} type="text" inputMode={mixed ? 'text' : schema.type === 'integer' ? 'numeric'
      : schema.type === 'number' ? 'decimal' : 'text'} placeholder={placeholder} value={text} onChange={e => edit(e.target.value)} />
  }
  return <div className="sf-scalar admin-field"><div className="sf-heading"><label htmlFor={id} title={schema.description}>
    <Title name={name} label={label} required={required} /></label>{action}</div>
    <div className="sf-control">{control}{mixed && !options && !sensitive && <select aria-label={`${label ?? titleFor(name)}的值类型`}
      value={asText ? 'text' : 'auto'} onChange={e => edit(text, e.target.value === 'text')}>
      <option value="auto">自动识别</option><option value="text">保留文本</option></select>}</div>
    {allowEmpty && !text && <button type="button" className="sf-text-button sf-empty-string"
      aria-pressed={value === ''} onClick={() => {
        const next = value === '' ? undefined : ''
        setDraft({ source: next, text: '', asText })
        onChange(next)
      }}>{value === '' ? '已设为空字符串 · 撤销' : '设为空字符串'}</button>}
    {error && <span id={`${id}-error`} className="field-error" role="alert">{error}</span>}
  </div>
}

function Field(props: EditorProps) {
  const { name, path, value, schema: source } = props
  if (readOnly(source, name, path)) return null
  const resolved = resolveSchema(source)
  const schema = source.ref ? { ...resolved, ref: source.ref } : resolved
  const sensitive = props.sensitive || schema.format === 'password' || /(?:^|[./])Secret[./](?:data|stringData)(?=$|[./]|\[)/.test(path)
  const editor = { ...props, schema, sensitive }
  const isArray = schema.type === 'array' || Boolean(schema.items)
  const isGroup = !quantity(schema) && !intOrString(schema) && (isArray || schema.type === 'object' || schema.properties || schema.additionalProperties)
  if (!isGroup) return <ScalarEditor {...editor} />
  const dictionary = Boolean(schema.additionalProperties && !Object.keys(schema.properties ?? {}).length)
  const count = Array.isArray(value) ? value.length : isObject(value) ? Object.keys(value).length : 0
  return <Disclosure open={props.open} heading={<Title {...props} />} action={props.action}
    count={count ? `${count} ${dictionary || isArray ? '项' : '个字段'}` : value === undefined ? '未设置' : '空'}>
    {isArray ? schema.items && !readOnly(schema.items, '', path) && <CollectionEditor {...editor} schema={schema.items} /> : <ObjectEditor {...editor} />}
  </Disclosure>
}

export function SchemaField(props: FieldProps) {
  return <div className="schema-field"><Field key={JSON.stringify([props.path, props.name, props.schema.ref, props.schema.type, props.sensitive])}
    active {...props} open={props.open ?? true} /></div>
}

// 父层在切换将卸载字段的分组、容器或资源前调用。允许离开尚未填写的必填字段，
// 遇到已输入的非法草稿则展开并定位到原控件；此时父层应保留当前分组。
export function reportSchemaFieldErrors(scope: ParentNode | null): boolean {
  const invalid = scope?.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(
    '.schema-field :is(input, select, textarea)[aria-invalid="true"]:not(:disabled)')
  if (!invalid) return true
  for (let group = invalid.closest('details'); group; group = group.parentElement?.closest('details') ?? null) group.open = true
  invalid.focus()
  invalid.reportValidity()
  return false
}
