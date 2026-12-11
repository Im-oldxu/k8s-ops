import { useEffect, useState, type FormEvent } from 'react'
import type { Session } from './auth'
import { PageHeading } from './PageHeading'
import { ContainerLogs } from './SensitiveInspection'
import { useLiveRead } from './useLiveRead'
import { workloadKinds, rollbackLink } from './ReleaseModel'
import { resourceHash } from './ResourceCatalog'
import './Diagnostics.css'

const workloads: readonly string[] = workloadKinds
const sourceText = { syncing: '等待首次同步', current: '已同步', stale: '上次快照', unavailable: '数据不可用' }
const phaseText: Record<string, string> = {
  Unknown: '未知', Ready: '已就绪', NotReady: '未就绪', Reconciling: '等待控制器更新', Degraded: '异常',
  ScaledDown: '已缩至零', Progressing: '副本调整中', Pending: '等待中', Running: '运行中',
  Succeeded: '已成功', Failed: '已失败', Complete: '已完成', FailureTarget: '正在结束失败任务',
  SuccessCriteriaMet: '已满足成功条件', Suspended: '已暂停', Paused: '已暂停更新', Scheduled: '按计划调度', Terminating: '终止中',
  waiting: '等待中', running: '运行中', terminated: '已终止',
}
const containerType = { app: '业务容器', init: '初始化容器', ephemeral: '临时容器' }
type Source = { clusterId: number; clusterName: string; kind: string; state: keyof typeof sourceText; dataAt?: string }
type Target = { clusterId: number; namespace: string; kind: string; name: string; uid: string }
type Hit = Target & { clusterName: string }
type SearchResult = { items: Hit[]; total: number; page: number; pageSize: number; issues: Source[] }
type Status = { phase: string; reason?: string; ready?: boolean; desired?: number; readyCount?: number; available?: number
  active?: number; succeeded?: number; failed?: number; schedule?: string; lastSchedule?: string }
type Container = { name: string; type: keyof typeof containerType; state: string; reason?: string; exitCode?: number
  ready?: boolean; restarts: number | null }
type Pod = { name: string; uid: string; status: Status; restarts: number | null }
type ObjectEvent = { uid: string; type: string; reason: string; time: string }
type Detail = Hit & { instance: 'observed' | 'missing' | 'replaced' | 'unconfirmed'; status?: Status
  containers?: Container[]; pods: Pod[]; events: ObjectEvent[]; sources: Source[] }
export type DiagnosticDetail = Detail
type Expiry = { onSessionExpired: () => void }

function targetQuery(t: Target) {
  return new URLSearchParams({ clusterId: String(t.clusterId), namespace: t.namespace, kind: t.kind, name: t.name, uid: t.uid })
}

function detailPath(hash: string) {
  if (!hash.startsWith('#resource?')) return null
  const q = new URLSearchParams(hash.slice('#resource?'.length))
  q.delete('from')
  q.delete('listNamespace')
  return `/api/diagnostics/resource?${q}`
}

function stamp(iso?: string) {
  if (!iso || iso.startsWith('0001-')) return '—'
  return new Date(iso).toLocaleString('zh-CN', { hour12: false })
}

function Sources({ rows }: { rows: Source[] }) {
  const issues = rows.filter(s => s.state !== 'current')
  return <details className="diag-sources">
    <summary>{issues.length ? `有 ${issues.length} 项数据不可用或来自上次快照` : '数据时间'}</summary>
    <ul>{rows.map(s => <li key={`${s.clusterId}/${s.kind}`}>
      <bdi>{s.clusterName}</bdi> #{s.clusterId} · {s.kind} · {sourceText[s.state]}
      {s.dataAt && <> · <time dateTime={s.dataAt}>{stamp(s.dataAt)}</time></>}
    </li>)}</ul>
  </details>
}

export function DiagnosticSearch({ clusterId, onSessionExpired, initialQuery }: { clusterId: number; initialQuery?: string } & Expiry) {
  const initial = new URLSearchParams(initialQuery)
  const [name, setName] = useState(initial.get('q') ?? '')
  const [namespace, setNamespace] = useState(initial.get('namespace') ?? '')
  const [kind, setKind] = useState(initial.get('kind') ?? '')
  const [query, setQuery] = useState<string | null>(null)
  const [paging, setPaging] = useState({ key: '', page: 1 })
  const filters = new URLSearchParams()
  if (name.trim()) filters.set('q', name.trim())
  if (namespace.trim()) filters.set('namespace', namespace.trim())
  if (kind) filters.set('kind', kind)
  const draft = filters.toString()
  useEffect(() => {
    if (draft === query || (!draft && query === null)) return
    const timer = window.setTimeout(() => setQuery(draft), 300)
    return () => window.clearTimeout(timer)
  }, [draft, query])
  const key = `${clusterId}/${query ?? ''}`
  const page = paging.key === key ? paging.page : 1
  const params = new URLSearchParams(query ?? '')
  if (clusterId) params.set('clusterId', String(clusterId))
  params.set('page', String(page))
  const path = query !== null && draft === query ? `/api/diagnostics/search?${params}` : null
  const { data, error, refresh } = useLiveRead<SearchResult>(path, onSessionExpired)
  function submit(e: FormEvent) {
    e.preventDefault()
    setQuery(draft)
    setPaging({ key: `${clusterId}/${draft}`, page: 1 })
    if (query === draft && page === 1) refresh()
  }
  const pages = data ? Math.max(1, Math.ceil(data.total / data.pageSize)) : 1
  return <section className="admin-panel diag-panel" aria-labelledby="diag-search-title">
    <h2 id="diag-search-title">工作负载搜索</h2>
    <form className="diag-filters" onSubmit={submit} role="search">
      <label className="admin-field">应用名称<input type="search" autoFocus={initial.get('search') === '1'} value={name} maxLength={253} placeholder="例如 orders-api"
        onChange={e => setName(e.target.value)} /></label>
      <label className="admin-field">命名空间<input value={namespace} maxLength={63} placeholder="全部授权空间"
        onChange={e => setNamespace(e.target.value)} /></label>
      <label className="admin-field">类型<select value={kind} onChange={e => setKind(e.target.value)}>
        <option value="">全部工作负载</option>{workloads.map(k => <option key={k}>{k}</option>)}</select></label>
      <button type="submit" className="admin-button primary">搜索</button>
    </form>
    {clusterId > 0 && query !== null && <a className="admin-button diag-reset" href="#overview">清除集群筛选 · #{clusterId}</a>}
    {error && <p role="alert" className="admin-notice">{error}</p>}
    {path && !data && !error && <p role="status" className="diag-note">正在搜索…</p>}
    {data && <>
      <div className="admin-toolbar diag-results"><p role="status">{data.issues.length ? '已有快照中匹配' : '共找到'} {data.total} 项</p>
        {(pages > 1 || page > 1) && <nav className="diag-pager" aria-label="搜索结果分页">
          <button className="admin-button" type="button" disabled={page <= 1} onClick={() => setPaging({ key, page: Math.min(page - 1, pages) })}>上一页</button>
          <span>第 {data.page} 页</span>
          <button className="admin-button" type="button" disabled={page >= pages} onClick={() => setPaging({ key, page: page + 1 })}>下一页</button>
        </nav>}
      </div>
      {data.issues.length > 0 && <Sources rows={data.issues} />}
      {data.items.length > 0 && <ul className="diag-rows">{data.items.map(hit => {
        const stale = data.issues.find(s => s.clusterId === hit.clusterId && s.kind === hit.kind)
        return <li key={`${hit.clusterId}/${hit.uid}`}>
          <div><a href={`#resource?${targetQuery(hit)}`}><bdi>{hit.name}</bdi></a><small>
            {clusterId ? <bdi>{hit.clusterName}</bdi> : <a className="diag-cluster-filter"
              aria-label={`只看集群 ${hit.clusterName} #${hit.clusterId}`} href={`#overview?clusterId=${hit.clusterId}`}><bdi>{hit.clusterName}</bdi></a>}
            {' '}#{hit.clusterId} / <bdi>{hit.namespace}</bdi></small></div>
          <span>{hit.kind}{stale && <small>{sourceText[stale.state]} · {stamp(stale.dataAt)}</small>}</span>
        </li>
      })}</ul>}
    </>}
  </section>
}

function phase(s: Status) {
  return phaseText[s.phase] ?? s.phase
}

function ready(value?: boolean) {
  return value === undefined ? '未知' : value ? '是' : '否'
}

function ResourceState({ detail, status }: { detail: Detail; status: Status }) {
  const values: [string, string | number][] = [['运行状态', phase(status)]]
  if (status.reason) values.push(['原因', status.reason])
  switch (detail.kind) {
    case 'Pod': case 'Node':
      values.push(['就绪', ready(status.ready)])
      break
    case 'Job':
      values.push(['活动 / 成功 / 失败 Pod', `${status.active ?? '—'} / ${status.succeeded ?? '—'} / ${status.failed ?? '—'}`])
      if (status.desired !== undefined) values.push(['目标完成数', status.desired])
      break
    case 'CronJob':
      values.push(['调度计划', status.schedule ?? '—'], ['活动 Job', status.active ?? '—'], ['上次调度', stamp(status.lastSchedule)])
      break
    default:
      values.push(['就绪 / 期望副本', `${status.readyCount ?? '—'} / ${status.desired ?? '—'}`], ['可用副本', status.available ?? '—'])
  }
  return <dl className="diag-values">{values.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
}

export function RelatedPods({ detail, inConsole = false }: { detail: Detail; inConsole?: boolean }) {
  const partial = detail.sources.some(s => s.kind !== 'Event' && s.state !== 'current')
  return <section className="admin-panel diag-panel"><h2>关联 Pod</h2>
    {partial && <p className="diag-note">控制链使用上次快照或仍待同步，列表仅含已关联的 Pod。</p>}
    {detail.pods.length ? <ul className="diag-rows">{detail.pods.map(p => <li key={p.uid}>
      <div><a href={inConsole ? resourceHash('Pod', detail.clusterId, detail.namespace, p) :
        `#resource?${targetQuery({ ...detail, kind: 'Pod', name: p.name, uid: p.uid })}`}><bdi>{p.name}</bdi></a>
        <small>{phase(p.status)} · 就绪 {ready(p.status.ready)}</small></div>
      <span>重启 {p.restarts ?? '—'}</span>
    </li>)}</ul> : <p className="diag-note">{partial ? '现有数据中未找到关联 Pod。' : '当前没有由此实例控制的 Pod。'}</p>}
  </section>
}

export function PodContainers({ items }: { items: Container[] }) {
  return <section className="admin-panel diag-panel"><h2>容器状态与重启</h2>
    {items.length ? <ul className="diag-rows">{items.map(c => <li key={`${c.type}/${c.name}`}>
      <div><strong><bdi>{c.name}</bdi></strong><small>{containerType[c.type]} · {phaseText[c.state] ?? c.state}
        {c.reason && <> · {c.reason}</>}{c.exitCode !== undefined && <> · 退出码 {c.exitCode}</>} · 就绪 {ready(c.ready)}</small></div>
      <span>重启 {c.restarts ?? '—'}</span>
    </li>)}</ul> : <p className="diag-note">尚无容器状态。</p>}
  </section>
}

const instanceMessage = {
  replaced: '当前同名资源的 UID 已变化。下方仅展示链接中原实例的事件。',
  missing: '此实例已离开当前快照。下方为仍然保留的该实例事件。',
  unconfirmed: '当前快照无法确认此 UID 的资源状态。下方为已取得的该实例事件。',
}

export function InstanceEvents({ detail }: { detail: Detail }) {
  const source = detail.sources.find(s => s.kind === 'Event')
  return <section className="admin-panel diag-panel"><h2>实例事件</h2>
    {source?.state !== 'current' && <p className="diag-note">事件数据 · {source && sourceText[source.state]}{source?.dataAt && ` · ${stamp(source.dataAt)}`}</p>}
    {detail.events.length ? <ul className="diag-rows">{detail.events.map(e => <li key={e.uid}>
      <div><strong>{e.reason}</strong><small>{e.type === 'Warning' ? '警告' : e.type === 'Normal' ? '普通' : '其他'}</small></div>
      <time dateTime={e.time}>{stamp(e.time)}</time>
    </li>)}</ul> : <p className="diag-note">{source?.state === 'current' ? '当前没有保留此 UID 的事件。' : '现有数据中暂无此 UID 的事件。'}</p>}
  </section>
}

export function DiagnosticPage({ hash, session, onSessionExpired }: { hash: string; session: Session } & Expiry) {
  const path = detailPath(hash)
  const { data, error, busy, refresh } = useLiveRead<Detail>(path, onSessionExpired)
  const root = data?.sources.find(s => s.kind === data.kind)
  const containers = data?.containers ?? []
  const origin = new URLSearchParams(hash.split('?')[1])
  const fromList = origin.get('from') === 'resources'
  const back = fromList ? resourceHash(origin.get('kind') || 'Pod', Number(origin.get('clusterId')), origin.get('listNamespace') || '') : '#overview'
  return <main><PageHeading title="资源详情"><p className="summary">{data ? `${data.kind} / ${data.name}` : '工作负载、Pod 与节点诊断'}</p></PageHeading>
    <div className="container admin-page diag-page">
      <div className="admin-toolbar"><a href={back}>{fromList ? '返回资源列表' : '返回巡检总览'}</a>
        {path && <button type="button" className="admin-button" disabled={busy} onClick={refresh}>刷新详情</button>}</div>
      {(!path || error) && <p className="admin-notice" role="alert">{error || '资源链接缺少定位信息。'}</p>}
      {path && !error && !data && <p className="diag-note" role="status">正在读取资源…</p>}
      {data && <>
        <section className="admin-panel diag-panel"><h2><bdi>{data.name}</bdi></h2>
          <p className="diag-note"><bdi>{data.clusterName}</bdi> #{data.clusterId} / <bdi>{data.namespace || '集群级'}</bdi> · {data.kind}</p>
          <p className="diag-uid">UID <bdi>{data.uid}</bdi></p>
          {data.instance === 'observed' && data.kind === 'Deployment' &&
            <a className="admin-button" href={rollbackLink(data)}>选择历史版本回滚</a>}
          {data.instance !== 'observed' && <p className="admin-notice" role="status">{instanceMessage[data.instance]}</p>}
          {data.status && <>{root?.state === 'stale' && <p className="admin-notice">以下状态来自上次快照 · {stamp(root.dataAt)}</p>}
            <ResourceState detail={data} status={data.status} /></>}
          <Sources rows={data.sources} />
        </section>
        {data.instance === 'observed' && workloads.includes(data.kind) && <RelatedPods detail={data} />}
        {data.instance === 'observed' && data.kind === 'Pod' && <PodContainers items={containers} />}
        <InstanceEvents detail={data} />
        {data.kind === 'Pod' && data.instance === 'observed' && <ContainerLogs key={`${data.clusterId}/${data.uid}`}
          clusterId={data.clusterId} namespace={data.namespace} pod={data.name} uid={data.uid}
          containers={containers.map(c => c.name)} session={session} onSessionExpired={onSessionExpired} />}
      </>}
    </div>
  </main>
}
