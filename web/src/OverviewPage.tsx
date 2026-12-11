import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import { Icon } from './Icon'
import { PageHeading } from './PageHeading'
import { DiagnosticSearch } from './Diagnostics'
import { InspectionMetrics } from './InspectionMetrics'
import { InspectionAlerts } from './InspectionAlerts'
import type { Scope } from './ScopePanels'
import './overview.css'

type Reading = { kind: string; state: 'syncing' | 'current' | 'stale' | 'unavailable'; dataAt?: string
  count: number | null; ready?: number; warnings?: number }
type Cluster = Scope & { connection?: 'checking' | 'connected' | 'unavailable'; resources: Reading[]; unreadyNodes?: string[] }
type EventRow = { clusterId: number; uid: string; namespace?: string; kind: string; name: string; type: string; reason: string; time: string }
type Overview = { clusters: Cluster[]; choices: { id: number; name: string }[]; events: EventRow[] }
const workloads = ['Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob']
const stateText = { syncing: '等待首次同步', current: '已同步', stale: '上次数据', unavailable: '数据不可用' }
const connectionText = { checking: '正在核验', connected: '已连接', unavailable: '连接验证失败' }
const clock = new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })

function Stamp({ value }: { value?: string }) {
  if (!value) return <>—</>
  return <time dateTime={value} title={value}>{clock.format(new Date(value))}</time>
}

function total(rows: Reading[], field: 'count' | 'ready' | 'warnings' = 'count') {
  if (!rows.length || rows.some(r => r[field] == null)) return null
  return rows.reduce((sum, r) => sum + (r[field] ?? 0), 0)
}

function quality(rows: Reading[]) {
  if (rows.length && rows.every(r => r.state === 'unavailable')) return '数据不可用'
  if (rows.some(r => r.state === 'unavailable')) return '部分数据不可用'
  if (!rows.length || rows.some(r => r.count === null)) return '等待同步'
  if (rows.some(r => r.state === 'stale')) return '含上次同步数据'
  return ''
}

function Metric({ title, value, detail, icon }: { title: string; value: ReactNode; detail: string; icon: 'clusters' | 'overview' | 'activity' | 'warning' }) {
  return <div className="overview-metric"><dt><Icon name={icon} />{title}</dt><dd>{value}<small>{detail}</small></dd></div>
}

function Metrics({ clusters }: { clusters: Cluster[] }) {
  const reads = clusters.flatMap(cluster => cluster.resources)
  const apps = reads.filter(r => workloads.includes(r.kind))
  const pods = reads.filter(r => r.kind === 'Pod')
  const events = reads.filter(r => r.kind === 'Event')
  const allPods = total(pods)
  return <dl className="overview-metrics" aria-label="授权范围汇总">
    <Metric title="可见集群" icon="clusters" value={clusters.length} detail={`整集群权限 ${clusters.filter(c => c.wholeCluster).length} 个`} />
    <Metric title="工作负载" icon="overview" value={total(apps) ?? '—'} detail={quality(apps) || '五类工作负载合计'} />
    <Metric title="就绪 Pod" icon="activity" value={allPods === null ? '—' : <>{total(pods, 'ready')}<em> / {allPods}</em></>}
      detail={quality(pods) || '就绪数 / Pod 总数'} />
    <Metric title="警告事件" icon="warning" value={total(events, 'warnings') ?? '—'} detail={quality(events) || '当前保留的警告记录'} />
  </dl>
}

function ClusterRow({ cluster }: { cluster: Cluster }) {
  const pods = cluster.resources.find(r => r.kind === 'Pod')
  const nodes = cluster.resources.find(r => r.kind === 'Node')
  const apps = cluster.resources.filter(r => workloads.includes(r.kind))
  const dates = cluster.resources.flatMap(r => r.dataAt ? [r.dataAt] : [])
  const oldest = dates.sort((a, b) => Date.parse(a) - Date.parse(b))[0]
  return <article className="overview-cluster" aria-label={cluster.clusterName}>
    <div className="overview-cluster-head">
      <strong><bdi>{cluster.clusterName}</bdi> <small>#{cluster.clusterId}</small></strong>
      {cluster.connection && <span className="overview-badge" data-tone={cluster.connection === 'connected' ? 'ok' : 'warn'}>
        {connectionText[cluster.connection]}</span>}
    </div>
    <p className="overview-range">{cluster.wholeCluster ? '整集群' : `命名空间 · ${cluster.namespaces.join('、')}`}</p>
    <div className="overview-readings">
      <span>工作负载 <b>{total(apps) ?? '—'}</b></span>
      <span>就绪 Pod <b>{pods?.count == null ? '—' : `${pods.ready} / ${pods.count}`}</b></span>
      {nodes && <span>就绪节点 <b>{nodes.count == null ? '—' : `${nodes.ready} / ${nodes.count}`}</b></span>}
    </div>
    {Boolean(cluster.unreadyNodes?.length) && <p className="overview-warning">未就绪节点 · {cluster.unreadyNodes?.join('、')}</p>}
    <details className="overview-detail">
      <summary>资源明细 <span>{quality(cluster.resources) || '已同步'}{oldest && <> · 最早数据 <Stamp value={oldest} /></>}</span></summary>
      <table><thead><tr><th>资源</th><th>数量</th><th>同步状态</th><th>数据时间</th></tr></thead>
        <tbody>{cluster.resources.map(r => <tr key={r.kind}><th scope="row">{r.kind}</th><td>{r.count ?? '—'}</td>
          <td>{stateText[r.state]}</td><td><Stamp value={r.dataAt} /></td></tr>)}</tbody></table>
    </details>
  </article>
}

function RecentEvents({ data }: { data: Overview }) {
  const names = new Map(data.clusters.map(c => [c.clusterId, c.clusterName]))
  const status = quality(data.clusters.flatMap(c => c.resources.filter(r => r.kind === 'Event')))
  return <section className="admin-panel overview-panel" aria-labelledby="overview-events"><div className="admin-toolbar">
    <h2 id="overview-events">最近事件</h2><span className="field-hint">{status || '按发生时间排序'}</span>
  </div>
    {data.events.length ? <ol className="overview-events">{data.events.map(e => <li key={`${e.clusterId}/${e.uid}`}>
      <span className="overview-badge" data-tone={e.type === 'Warning' ? 'warn' : 'neutral'}>{e.type === 'Warning' ? '警告' : e.type === 'Normal' ? '普通' : '其他'}</span>
      <div><strong>{e.reason}</strong><p><bdi>{names.get(e.clusterId)}</bdi>{e.namespace && <> / <bdi>{e.namespace}</bdi></>} · <bdi>{e.kind}/{e.name}</bdi></p></div>
      <Stamp value={e.time} />
    </li>)}</ol> : <p className="overview-empty">{status ? '当前没有可展示的事件记录。' : '授权范围内暂无事件。'}</p>}
  </section>
}

export function OverviewPage({ admin, filter, onSessionExpired, search }: { admin: boolean; filter: number; onSessionExpired: () => void; search?: string }) {
  const [view, setView] = useState<{ filter: number; data: Overview; time: string }>()
  const [problem, setProblem] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  const reload = useCallback(async () => {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    try {
      const data = await adminRequest<Overview>(`/api/overview${filter ? `?clusterId=${filter}` : ''}`, { signal: controller.signal })
      if (controller.signal.aborted) return
      if (!Array.isArray(data?.clusters) || !Array.isArray(data.choices) || !Array.isArray(data.events)) throw new Error()
      setView({ filter, data, time: new Date().toISOString() })
      setProblem('')
    } catch (err) {
      if (controller.signal.aborted) return
      setView(undefined)
      setProblem(err instanceof AuthError ? err.message : '未能读取巡检数据，请重试。')
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
      if (err instanceof AuthError && err.status === 404 && filter) window.location.replace('#overview')
    } finally {
      if (active.current === controller) { active.current = null; setBusy(false) }
    }
  }, [filter, onSessionExpired])
  useEffect(() => {
    const visible = () => { if (!document.hidden) void reload() }
    void reload()
    const timer = window.setInterval(visible, 5000)
    document.addEventListener('visibilitychange', visible)
    window.addEventListener('focus', visible)
    return () => {
      active.current?.abort()
      active.current = null
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focus', visible)
    }
  }, [reload])
  const data = view?.filter === filter ? view.data : undefined
  return <main>
    <PageHeading title="巡检总览"><p className="summary">授权范围内的资源状态与事件</p></PageHeading>
    <div className="container admin-page overview-page">
      <div className="admin-toolbar overview-controls">
        <label className="admin-field">集群范围<select value={filter} onChange={e => {
          window.location.hash = e.target.value === '0' ? '#overview' : `#overview?clusterId=${e.target.value}`
        }}>
          <option value={0}>全部授权集群</option>{view?.data.choices.map(c => <option key={c.id} value={c.id}>{c.name} · #{c.id}</option>)}</select></label>
        <div className="overview-refresh"><span className="field-hint">{view ? <>页面读取于 <Stamp value={view.time} /></> : '等待获取数据'}</span>
          <button type="button" className="admin-button" disabled={busy} onClick={() => void reload()}><Icon name="refresh" />刷新总览</button></div>
      </div>
      {problem && <p role="alert" className="admin-notice" data-kind="error">{problem}</p>}
      {Boolean(view?.data.choices.length) && <DiagnosticSearch key={search} initialQuery={search} clusterId={filter} onSessionExpired={onSessionExpired} />}
      {!data && !problem && <p role="status" className="overview-empty">正在读取巡检数据…</p>}
      {data && (data.clusters.length ? <>
        <Metrics clusters={data.clusters} />
        <InspectionAlerts clusterId={filter} onSessionExpired={onSessionExpired} />
        <section className="admin-panel overview-panel" aria-labelledby="overview-scopes"><div className="admin-toolbar">
          <h2 id="overview-scopes">集群与资源</h2><span className="field-hint">{data.clusters.length} 个集群</span>
        </div>{data.clusters.map(c => <ClusterRow key={c.clusterId} cluster={c} />)}</section>
        <InspectionMetrics clusterId={filter} onSessionExpired={onSessionExpired} />
        <RecentEvents data={data} />
      </> : <section className="admin-panel overview-panel"><h2>暂无可巡检的集群</h2>
        <p className="overview-empty">{admin ? '接入集群后，将整集群或命名空间授予自己所在的用户组，即可查看资源。' : '获得用户组的集群或命名空间授权后，资源会显示在这里。'}</p>
        <div className="cluster-actions">{admin && <a className="admin-button primary" href="#clusters">集群管理</a>}
          <a className="admin-button" href={admin ? '#accounts' : '#account'}>{admin ? '账号与用户组' : '我的授权范围'}</a></div>
      </section>)}
    </div>
  </main>
}
