import { useEffect, useId, useRef, useState, type InputHTMLAttributes } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import type { Scope } from './ScopePanels'
import { ReleaseFlow } from './ReleaseFlow'
import { CreatePanels, useCreationDraft } from './CreatePanels'
import { reportSchemaFieldErrors } from './SchemaField'
import { clusterScoped } from './ResourceCatalog'
import { emptyAccess, emptyWorkload, formDocuments, hasScope, objectParams, workloadKinds,
  type AccessForm, type ObjectRef, type PreviewItem, type ReleaseActions, type Target, type WorkloadForm } from './ReleaseModel'

type FieldProps = Omit<InputHTMLAttributes<HTMLInputElement>, 'onChange' | 'value'> & {
  label: string; value: string; onValue: (value: string) => void
}
function Field({ label, value, onValue, ...props }: FieldProps) {
  return <label className="admin-field">{label}<input autoCapitalize="none" spellCheck={false}
    value={value} onChange={e => onValue(e.target.value)} {...props} /></label>
}

export function ManifestInput({ label, value, onValue }: { label: string; value: string; onValue: (v: string) => void }) {
  const inputId = useId()
  const reader = useRef<FileReader | null>(null)
  const [error, setError] = useState('')
  useEffect(() => () => reader.current?.abort(), [])
  function upload(file?: File) {
    if (!file) return
    reader.current?.abort()
    setError('')
    onValue('')
    if (file.size > 2 * 1024 * 1024) { setError('清单文件超过 2 MiB。'); return }
    const next = new FileReader()
    reader.current = next
    next.onload = () => { if (reader.current === next) onValue(String(next.result)) }
    next.onerror = () => setError('读取文件失败，请重新选择。')
    next.readAsText(file)
  }
  return <div className="release-manifest-input">
    <div className="admin-field"><label htmlFor={inputId}>{label}</label>
      <textarea id={inputId} rows={7} required value={value} autoCapitalize="none" spellCheck={false}
        onChange={e => { reader.current?.abort(); setError(''); onValue(e.target.value) }} /></div>
    <label className="release-file">从文件载入<input type="file" aria-label={`上传${label}`} accept=".yaml,.yml,.json,text/yaml,application/yaml"
      onChange={e => { upload(e.target.files?.[0]); e.target.value = '' }} /></label>
    {error && <p className="field-error" role="alert">{error}</p>}
  </div>
}

function Targets({ scopes, targets, setTargets, clusterLevel = false }: {
  scopes: Scope[]; targets: Target[]; setTargets: (t: Target[]) => void; clusterLevel?: boolean
}) {
  return <section className="admin-panel">
    <div className="admin-toolbar"><h2>发布目标</h2><span className="field-hint">已选 {targets.length} 个集群</span></div>
    <ul className="release-targets">{scopes.map(s => {
      const selected = targets.find(t => t.clusterId === s.clusterId)
      const changeNamespace = (namespace: string) => setTargets(targets.map(t => t.clusterId === s.clusterId ? { ...t, namespace } : t))
      return <li key={s.clusterId}><label className="release-check"><input type="checkbox" checked={Boolean(selected)}
        onChange={e => setTargets(e.target.checked
          ? [...targets, { clusterId: s.clusterId, namespace: s.wholeCluster ? 'default' : s.namespaces[0] }]
          : targets.filter(t => t.clusterId !== s.clusterId))} />
        <span><strong>{s.clusterName}</strong> <small>#{s.clusterId}</small></span>
      </label>{clusterLevel && !s.wholeCluster && <span className="field-hint">当前仅有命名空间授权</span>}
      {selected && !clusterLevel && <label className="admin-field">默认命名空间 · {s.clusterName}
        {s.wholeCluster ? <input required value={selected.namespace} maxLength={63} autoCapitalize="none" spellCheck={false}
          pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?" onChange={e => changeNamespace(e.target.value)} />
          : <select value={selected.namespace} onChange={e => changeNamespace(e.target.value)}>
            {s.namespaces.map(ns => <option key={ns}>{ns}</option>)}</select>}
      </label>}</li>
    })}</ul>
  </section>
}

async function sampleContainers(target: Target, kind: string, name: string, signal: AbortSignal) {
  const search = new URLSearchParams({ clusterId: String(target.clusterId), namespace: target.namespace, kind, q: name, pageSize: '100' })
  let hit: ObjectRef | undefined
  for (let page = 1; !hit; page++) {
    search.set('page', String(page))
    const index = await adminRequest<{ items: ObjectRef[]; total: number }>(`/api/diagnostics/search?${search}`, { signal })
    hit = index.items.find(item => item.name === name && item.namespace === target.namespace && item.clusterId === target.clusterId)
    if (page * 100 >= index.total || !index.items.length) break
  }
  if (!hit) return []
  type Observation = { instance: string; pods?: { name: string; uid: string }[]; containers?: { name: string; type: string }[] }
  function detail(ref: ObjectRef, kind: string) {
    const q = objectParams(ref)
    q.set('kind', kind)
    return adminRequest<Observation>(`/api/diagnostics/resource?${q}`, { signal })
  }
  const workload = await detail(hit, kind)
  if (workload.instance !== 'observed') return []
  const pod = workload.pods?.[0]
  const instance = workload.containers?.length || !pod ? workload : await detail({ ...target, ...pod }, 'Pod')
  return instance.instance === 'observed' ? (instance.containers ?? []).filter(c => c.type === 'app').map(c => c.name) : []
}

function ContainerPicker({ targets, kind, name, onValue, onSessionExpired }: {
  targets: Target[]; kind: string; name: string; onValue: (v: string) => void; onSessionExpired: () => void
}) {
  const [options, setOptions] = useState<string[]>([])
  const [message, setMessage] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  async function load() {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    setMessage('')
    setOptions([])
    try {
      const groups = await Promise.all(targets.map(t => sampleContainers(t, kind, name.trim(), controller.signal)))
      if (controller.signal.aborted) return
      const names = [...new Set(groups.flat())].sort()
      setOptions(names)
      if (!names.length) setMessage('当前快照没有可选的业务容器，可直接填写名称。')
    } catch (err) {
      if (controller.signal.aborted) return
      setMessage(err instanceof AuthError ? err.message : '无法读取容器，可直接填写名称。')
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
    } finally {
      if (!controller.signal.aborted) { active.current = null; setBusy(false) }
    }
  }
  return <div className="release-actions">
    <button className="admin-button" type="button" disabled={!name.trim() || !targets.length || busy} onClick={() => void load()}>
      {busy ? '正在读取容器…' : '查找已有容器'}</button>
    {options.length > 0 && <label className="admin-field">从现有业务容器选择<select value="" onChange={e => onValue(e.target.value)}>
      <option value="" disabled>选择容器</option>{options.map(c => <option key={c}>{c}</option>)}</select></label>}
    {message && <span className="field-hint" role="status">{message}</span>}
  </div>
}

function WorkloadFields({ value: w, set, targets, onSessionExpired }: {
  value: WorkloadForm; set: (form: WorkloadForm) => void; targets: Target[]; onSessionExpired: () => void
}) {
  const field = (key: keyof WorkloadForm) => ({ value: w[key], onValue: (v: string) => set({ ...w, [key]: v }) })
  const job = w.kind === 'Job' || w.kind === 'CronJob'
  return <>
    <div className="release-grid">
      <label className="admin-field">工作负载类型<select value={w.kind}
        onChange={e => set({ ...w, kind: e.target.value as WorkloadForm['kind'], strategy: '' })}>
        {workloadKinds.map(kind => <option key={kind}>{kind}</option>)}</select></label>
      <Field label="工作负载名称" required placeholder="orders-api" {...field('name')} />
      <Field label="镜像" required placeholder="registry.example.com/orders:v2" {...field('image')} />
      <Field label="容器名称" required placeholder="app" {...field('container')} />
    </div>
    <ContainerPicker key={JSON.stringify([targets, w.name, w.kind])} targets={targets} kind={w.kind} name={w.name}
      onValue={field('container').onValue} onSessionExpired={onSessionExpired} />
    <details className="release-options" open={w.kind === 'CronJob' || undefined} key={w.kind}>
      <summary>工作负载参数</summary>
      <div className="release-grid">
        {!job && w.kind !== 'DaemonSet' && <Field label="副本数" type="number" min={0} placeholder="保留原值" {...field('replicas')} />}
        {w.kind === 'StatefulSet' && <Field label="治理 Service 名称" placeholder="创建时填写" {...field('serviceName')} />}
        {!job && <label className="admin-field">更新策略<select value={w.strategy} onChange={e => field('strategy').onValue(e.target.value)}>
          <option value="">保留原值</option><option>RollingUpdate</option>
          <option>{w.kind === 'Deployment' ? 'Recreate' : 'OnDelete'}</option></select></label>}
        {w.kind === 'CronJob' && <Field label="调度计划" placeholder="创建时填写，例如 */5 * * * *" {...field('schedule')} />}
        {job && <><Field label="完成数" type="number" min={0} {...field('completions')} />
          <Field label="并行数" type="number" min={0} {...field('parallelism')} /></>}
        <label className="admin-field release-wide">启动命令（每行一个参数）<textarea rows={2} value={w.command}
          placeholder="留空保留原配置" onChange={e => field('command').onValue(e.target.value)} /></label>
      </div>
    </details>
  </>
}

function AccessFields({ kind, value: a, set }: { kind: 'Service' | 'Ingress'; value: AccessForm; set: (f: AccessForm) => void }) {
  const field = (key: keyof AccessForm) => ({ value: String(a[key]), onValue: (v: string) => set({ ...a, [key]: v }) })
  return <div className="release-access">
    <label className="release-check"><input type="checkbox" checked={a.enabled} onChange={e => set({ ...a, enabled: e.target.checked })} />
      添加 {kind}</label>
    {a.enabled && <div className="release-stack">
      <label className="admin-field">{kind} 配置方式<select value={a.mode} onChange={e => set({ ...a, mode: e.target.value as AccessForm['mode'] })}>
        <option value="form">表单</option><option value="yaml">YAML</option></select></label>
      {a.mode === 'yaml' ? <ManifestInput label={`${kind} YAML`} {...field('yaml')} /> : <div className="release-grid">
        <Field label={`${kind} 名称`} required {...field('name')} />
        {kind === 'Service' ? <>
          <label className="admin-field">Service 类型<select value={a.serviceType} onChange={e => field('serviceType').onValue(e.target.value)}>
            <option value="">使用原值或创建默认值</option><option>ClusterIP</option><option>NodePort</option><option>LoadBalancer</option></select></label>
          <Field label="Service 端口" type="number" min={1} max={65535} {...field('port')} />
          <Field label="目标容器端口" placeholder="端口号或名称" {...field('targetPort')} />
          <Field label="Pod 标签选择器" placeholder="app=orders，多个标签用英文逗号分隔" {...field('selector')} />
        </> : <>
          <Field label="域名" placeholder="orders.example.com" {...field('host')} />
          <Field label="路径" required placeholder="/" {...field('path')} />
          <label className="admin-field">路径类型<select required value={a.pathType} onChange={e => field('pathType').onValue(e.target.value)}>
            <option value="">选择路径匹配方式</option><option>Prefix</option><option>Exact</option><option>ImplementationSpecific</option></select></label>
          <Field label="后端 Service 名称" required placeholder="已有或同批发布的 Service" {...field('backend')} />
          <Field label="后端 Service 端口" required placeholder="端口号或名称" {...field('port')} />
          <Field label="IngressClass 名称" {...field('ingressClass')} />
        </>}
      </div>}
    </div>}
  </div>
}

export function ReleaseEditor({ scopes, initial, ...actions }: ReleaseActions & { scopes: Scope[]; initial: URLSearchParams }) {
  const [targets, setTargets] = useState<Target[]>(() => {
    const scope = scopes.find(s => s.clusterId === Number(initial.get('clusterId')))
    if (!scope) return []
    const namespace = initial.get('namespace') || (scope.wholeCluster ? 'default' : scope.namespaces[0])
    const target = { clusterId: scope.clusterId, namespace }
    return namespace && hasScope(scopes, target) ? [target] : []
  })
  const [mode, setMode] = useState<'create' | 'form' | 'yaml'>(initial.get('mode') === 'yaml' ? 'yaml' :
    initial.get('name') || initial.get('mode') === 'form' ? 'form' : 'create')
  const [targetsOpen, setTargetsOpen] = useState(!targets.length)
  const create = useCreationDraft(initial.get('kind'))
  const [yaml, setYaml] = useState('')
  const [w, setWorkload] = useState(() => ({
    ...emptyWorkload, kind: workloadKinds.find(kind => kind === initial.get('kind')) ?? emptyWorkload.kind,
    name: initial.get('name') ?? '',
  }))
  const [service, setService] = useState(emptyAccess)
  const [ingress, setIngress] = useState(emptyAccess)
  const selected = targets.filter(t => hasScope(scopes, t))
  const clusterLevel = mode === 'create' && clusterScoped(create.kind)
  useEffect(() => {
    setTargets(old => old.every(t => hasScope(scopes, t)) ? old : old.filter(t => hasScope(scopes, t)))
  }, [scopes])
  function build() {
    if (!selected.length) throw new Error('请选择至少一个目标集群。')
    if (mode === 'yaml' && !yaml.trim()) throw new Error('请粘贴或上传 YAML 清单。')
    const documents = mode === 'create' ? create.documents() : mode === 'form' ? formDocuments(w, service, ingress) : [{ yaml }]
    return { targets: selected, documents, choices: [] }
  }
  function validatePreview(items: PreviewItem[]) {
    if (mode === 'yaml') return ''
    const kinds: string[] = mode === 'create' ? create.expected : [
      w.kind, ...(service.enabled ? ['Service'] : []), ...(ingress.enabled ? ['Ingress'] : []),
    ]
    return items.length === selected.length * kinds.length && items.every(i => i.kind === kinds[i.ordinal]) ? ''
      : '每个访问入口须提供一份对应类型的清单。多资源 YAML 可使用「YAML 清单」入口。'
  }
  return <ReleaseFlow key={JSON.stringify(scopes)} {...actions} scopes={scopes} build={build} validatePreview={validatePreview}>
    <div className="mf-modebar" onClickCapture={e => {
      if (mode === 'create' && !reportSchemaFieldErrors(e.currentTarget.closest('form'))) e.stopPropagation()
    }}><div role="group" aria-label="发布方式">
      <button type="button" aria-pressed={mode === 'create'} onClick={() => setMode('create')}>详细创建表单</button>
      <button type="button" aria-pressed={mode === 'form'} onClick={() => setMode('form')}>镜像表单</button>
      <button type="button" aria-pressed={mode === 'yaml'} onClick={() => setMode('yaml')}>YAML 清单</button>
    </div></div>
    {mode === 'create'
      ? <details className="mf-targets" open={targetsOpen} onToggle={e => setTargetsOpen(e.currentTarget.open)}>
        <summary>发布目标<span>{selected.length ? selected.map(t =>
          `${scopes.find(s => s.clusterId === t.clusterId)?.clusterName} / ${clusterLevel ? '集群级' : t.namespace}`).join('、') : '选择目标集群'}</span></summary>
        <Targets scopes={scopes} targets={selected} setTargets={setTargets} clusterLevel={clusterLevel} /></details>
      : <Targets scopes={scopes} targets={selected} setTargets={setTargets} />}
    {mode === 'create' ? <CreatePanels editor={create} ManifestInput={ManifestInput}
      initialSection={create.kind === initial.get('kind') ? initial.get('section') : null} /> :
      <section className="admin-panel release-stack"><h2>发布内容</h2>
      {mode === 'form' ? <WorkloadFields value={w} set={setWorkload} targets={selected} onSessionExpired={actions.onSessionExpired} />
        : <><p className="field-hint">可粘贴或上传单资源、多文档 YAML。</p>
          <ManifestInput label="YAML 清单内容" value={yaml} onValue={setYaml} /></>}
    </section>}
    {mode === 'form' && <section className="admin-panel"><h2>访问入口</h2>
      <AccessFields kind="Service" value={service} set={setService} /><AccessFields kind="Ingress" value={ingress} set={setIngress} />
    </section>}
  </ReleaseFlow>
}
