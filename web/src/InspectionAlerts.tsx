import { useCallback, useEffect, useRef, useState } from 'react'
import { adminRequest } from './adminApi'
import { AuthError, type Session } from './auth'
import { Icon } from './Icon'
import { PageHeading } from './PageHeading'
import './overview.css'
import './inspection-alerts.css'

type AlertStatus = 'all' | 'active' | 'unacknowledged' | 'recovered'
type AlertItem = {
  id: number; clusterId: number; clusterName: string; kind: string; namespace: string; name: string; uid: string
  container?: string; rule: string; summary: string; status: 'active' | 'recovered'; startedAt: string
  triggeredAt: string; lastObservedAt: string; recoveredAt?: string; acknowledgedAt?: string
  observationInterrupted: boolean; evidence: { uid: string; type: string; reason: string; time: string }[]
}
type AlertList = {
  items: AlertItem[]; total: number; choices: { id: number; name: string }[]
  counts: { active: number; unacknowledged: number; recovered: number }
}
type AlertProps = { clusterId?: number; onSessionExpired: () => void }
type CenterProps = AlertProps & { session: Session }
const pageSize = 20
const clock = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'medium', hour12: false })

function Stamp({ value }: { value: string }) {
  return <time dateTime={value} title={value}>{clock.format(new Date(value))}</time>
}

function clusterRoute(route: string, clusterId: number) {
  return clusterId ? `${route}?${new URLSearchParams({ clusterId: String(clusterId) })}` : route
}

function resourceRoute(a: AlertItem) {
  if (a.kind === 'Cluster') return clusterRoute('#overview', a.clusterId)
  return `#resource?${new URLSearchParams({
    clusterId: String(a.clusterId), namespace: a.namespace, kind: a.kind, name: a.name, uid: a.uid,
  })}`
}

function useAlertList(clusterId: number, status: AlertStatus, limit: number, offset: number, onSessionExpired: () => void) {
  const query = new URLSearchParams({ status, limit: String(limit), offset: String(offset) })
  if (clusterId) query.set('clusterId', String(clusterId))
  const path = `/api/alerts?${query}`
  const active = useRef<AbortController | null>(null)
  const [snapshot, setSnapshot] = useState<{ path: string; data?: AlertList; error?: string }>()
  const [busy, setBusy] = useState(false)
  const reload = useCallback(async (replace = false) => {
    if (active.current && !replace) return
    active.current?.abort()
    const controller = new AbortController()
    active.current = controller
    setBusy(true)
    if (replace) setSnapshot(undefined)
    try {
      const data = await adminRequest<AlertList>(path, { signal: controller.signal })
      if (!Array.isArray(data.items) || !Array.isArray(data.choices) || !data.counts) throw new Error()
      if (!controller.signal.aborted) setSnapshot({ path, data })
    } catch (err) {
      if (controller.signal.aborted) return
      setSnapshot({ path, error: err instanceof AuthError ? err.message : '读取告警失败，请重试。' })
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
    } finally {
      if (active.current === controller) {
        active.current = null
        setBusy(false)
      }
    }
  }, [path, onSessionExpired])
  useEffect(() => {
    const whenVisible = () => { if (!document.hidden) void reload() }
    void reload()
    const timer = window.setInterval(whenVisible, 5000)
    document.addEventListener('visibilitychange', whenVisible)
    window.addEventListener('focus', whenVisible)
    return () => {
      active.current?.abort()
      active.current = null
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', whenVisible)
      window.removeEventListener('focus', whenVisible)
    }
  }, [reload])
  const view = snapshot?.path === path ? snapshot : undefined
  return { data: view?.data, error: view?.error, busy, reload }
}

function Counts({ counts }: { counts: AlertList['counts'] }) {
  return <dl className="inspection-alert-counts" aria-label="当前范围告警数量">
    <div><dt>活动中</dt><dd>{counts.active}</dd></div>
    <div><dt>活动待我确认</dt><dd>{counts.unacknowledged}</dd></div>
    <div><dt>已恢复</dt><dd>{counts.recovered}</dd></div>
  </dl>
}

function IncidentDetails({ item }: { item: AlertItem }) {
  return <details className="inspection-alert-details">
    <summary>告警记录与关联事件（{item.evidence.length}）</summary>
    <dl className="inspection-alert-facts">
      <div><dt>告警实例</dt><dd>#{item.id}</dd></div>
      <div><dt>对象 UID</dt><dd><bdi>{item.uid}</bdi></dd></div>
      <div><dt>首次异常</dt><dd><Stamp value={item.startedAt} /></dd></div>
      <div><dt>触发时间</dt><dd><Stamp value={item.triggeredAt} /></dd></div>
      <div><dt>最后观测</dt><dd><Stamp value={item.lastObservedAt} /></dd></div>
      {item.acknowledgedAt && <div><dt>我的确认时间</dt><dd><Stamp value={item.acknowledgedAt} /></dd></div>}
    </dl>
    {item.evidence.length ? <ul className="inspection-alert-events" aria-label="本次告警保存的关联事件">
      {item.evidence.map(e => <li key={e.uid}>
        <span>{e.type === 'Warning' ? '警告' : e.type === 'Normal' ? '普通' : '其他'}</span>
        <bdi>{e.reason}</bdi><Stamp value={e.time} />
      </li>)}
    </ul> : <p className="field-hint">本次告警暂无关联事件记录。</p>}
  </details>
}

function AlertsList({ items, onAck, pending }: {
  items: AlertItem[]; onAck?: (id: number) => void; pending?: number
}) {
  if (!items.length) return <p className="overview-empty">当前范围和状态下暂无告警。</p>
  return <ul className="inspection-alert-list">{items.map(a => <li key={a.id}>
    <div className="inspection-alert-body">
      <div className="inspection-alert-title">
        <span className="overview-badge" data-tone={a.status === 'active' ? 'warn' : 'ok'}>
          {a.status === 'active' ? '活动中' : '已恢复'}</span>
        <h3>{a.summary || a.rule}</h3>
      </div>
      <p className="inspection-alert-target"><bdi>{a.clusterName}</bdi> · #{a.clusterId}
        {a.namespace && <> / <bdi>{a.namespace}</bdi></>} · <bdi>{a.kind}/{a.name}</bdi>
        {a.container && <> · 容器 <bdi>{a.container}</bdi></>}</p>
      <p className="inspection-alert-time">{a.recoveredAt ? '恢复于 ' : '触发于 '}<Stamp value={a.recoveredAt || a.triggeredAt} />
        {' · '}{a.acknowledgedAt ? '我已确认' : '我未确认'}</p>
      {a.observationInterrupted && <p className="inspection-alert-gap">观测中断 · 最后有效观测 <Stamp value={a.lastObservedAt} /></p>}
    </div>
    <div className="inspection-alert-actions">
      <a className="admin-button" href={resourceRoute(a)} aria-label={`${a.kind}/${a.name} · ${a.kind === 'Cluster' ? '查看集群总览' : '查看资源与事件'}`}>
        {a.kind === 'Cluster' ? '查看集群总览' : '查看资源与事件'}</a>
      {onAck && !a.acknowledgedAt && <button type="button" className="admin-button" disabled={pending !== undefined}
        onClick={() => onAck(a.id)} aria-label={`确认告警 #${a.id}`}>{pending === a.id ? '确认中…' : '确认已看到'}</button>}
    </div>
    {onAck && <IncidentDetails item={a} />}
  </li>)}</ul>
}

function ReadFeedback({ view }: { view: ReturnType<typeof useAlertList> }) {
  if (view.data) return null
  if (view.error) return <div className="inspection-alert-feedback">
    <p role="alert" className="admin-notice" data-kind="error">{view.error}</p>
    <button type="button" className="admin-button" disabled={view.busy} onClick={() => void view.reload()}>重试</button>
  </div>
  return <p role="status" className="overview-empty">正在读取告警…</p>
}

export function InspectionAlerts({ clusterId = 0, onSessionExpired }: AlertProps) {
  const view = useAlertList(clusterId, 'all', 3, 0, onSessionExpired)
  return <section className="inspection-alerts admin-panel overview-panel" aria-labelledby="overview-alerts-title">
    <div className="admin-toolbar"><h2 id="overview-alerts-title">站内告警</h2>
      <a className="admin-button" href={clusterRoute('#alerts', clusterId)}>告警中心</a></div>
    <ReadFeedback view={view} />
    {view.data && <><Counts counts={view.data.counts} /><AlertsList items={view.data.items} /></>}
  </section>
}

function AlertsWorkspace({ session, clusterId = 0, onSessionExpired }: CenterProps) {
  const [status, setStatus] = useState<AlertStatus>('all')
  const [page, setPage] = useState(0)
  const [pending, setPending] = useState<number>()
  const [notice, setNotice] = useState<{ text: string; failed?: boolean }>()
  const mutation = useRef<AbortController | null>(null)
  const view = useAlertList(clusterId, status, pageSize, page * pageSize, onSessionExpired)
  const data = view.data
  const pages = data ? Math.max(1, Math.ceil(data.total / pageSize)) : undefined
  useEffect(() => {
    if (pages !== undefined && page >= pages) setPage(pages - 1)
  }, [page, pages])
  useEffect(() => () => { mutation.current?.abort() }, [])

  async function acknowledge(id: number) {
    if (mutation.current) return
    const controller = new AbortController()
    mutation.current = controller
    setPending(id)
    setNotice(undefined)
    try {
      await adminRequest<void>(`/api/alerts/${id}/ack`, { method: 'POST', csrfToken: session.csrfToken, signal: controller.signal })
      if (!controller.signal.aborted) setNotice({ text: '已确认看到这条告警。' })
    } catch (err) {
      if (controller.signal.aborted) return
      setNotice({ text: err instanceof AuthError ? err.message : '无法确认提交结果，请刷新告警。', failed: true })
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
    } finally {
      if (!controller.signal.aborted) {
        mutation.current = null
        setPending(undefined)
        void view.reload(true)
      }
    }
  }

  return <div className="container admin-page inspection-alerts">
    <div className="admin-toolbar overview-controls inspection-alert-controls">
      <div className="admin-field"><label htmlFor="alerts-cluster">集群范围</label>
        <select id="alerts-cluster" value={clusterId} onChange={e => {
        window.location.hash = clusterRoute('#alerts', Number(e.target.value))
      }}><option value={0}>全部授权集群</option>
        {clusterId > 0 && !data && <option value={clusterId}>所选集群 #{clusterId}</option>}
        {data?.choices.map(c => <option key={c.id} value={c.id}>{c.name} · #{c.id}</option>)}</select></div>
      <div className="admin-field"><label htmlFor="alerts-status">告警状态</label>
        <select id="alerts-status" value={status} disabled={pending !== undefined} onChange={e => {
        setStatus(e.target.value as AlertStatus)
        setPage(0)
      }}><option value="all">全部状态</option><option value="active">活动中</option>
        <option value="unacknowledged">活动待我确认</option><option value="recovered">已恢复</option></select></div>
      <button type="button" className="admin-button" disabled={view.busy} onClick={() => void view.reload()}>
        <Icon name="refresh" />刷新告警</button>
    </div>
    <section className="admin-panel overview-panel" aria-labelledby="alert-list-title">
      <div className="admin-toolbar"><h2 id="alert-list-title">告警记录</h2>
        {data && <span className="field-hint">共 {data.total} 条</span>}</div>
      {notice && <p role={notice.failed ? 'alert' : 'status'} className="admin-notice" data-kind={notice.failed ? 'error' : 'info'}>{notice.text}</p>}
      <ReadFeedback view={view} />
      {data && <><Counts counts={data.counts} /><AlertsList items={data.items} onAck={acknowledge} pending={pending} />
        {pages !== undefined && pages > 1 && <nav className="inspection-alert-pages" aria-label="告警分页">
          <button type="button" className="admin-button" disabled={!page || pending !== undefined} onClick={() => setPage(page - 1)}>上一页</button>
          <span>第 {page + 1} / {pages} 页</span>
          <button type="button" className="admin-button" disabled={page + 1 >= pages || pending !== undefined} onClick={() => setPage(page + 1)}>下一页</button>
        </nav>}</>}
    </section>
  </div>
}

export function AlertsPage({ session, clusterId = 0, onSessionExpired }: CenterProps) {
  return <main><PageHeading title="告警中心" />
    <AlertsWorkspace key={`${session.csrfToken}/${clusterId}`} session={session} clusterId={clusterId} onSessionExpired={onSessionExpired} />
  </main>
}
