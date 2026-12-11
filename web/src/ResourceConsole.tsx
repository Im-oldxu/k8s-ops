import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Icon } from './Icon'
import { clusterScoped, resourceHash, type ResourceType } from './ResourceCatalog'
import { objectParams, rollbackLink, workloadKinds } from './ReleaseModel'
import { useScopes, type Scope } from './ScopePanels'
import { useLiveRead } from './useLiveRead'
import type { Session } from './auth'
import { InstanceEvents, PodContainers, RelatedPods, type DiagnosticDetail } from './Diagnostics'
import { ContainerLogs } from './SensitiveInspection'
import { isCreateKind } from './createManifest'
import { ResourceCreateAction } from './ResourceCreateDialog'
import './resource-console.css'

type Tone = 'ok' | 'warn' | 'error' | 'neutral'
type ResourceRow = {
  name: string; namespace: string; uid: string; createdAt?: string; status: string; tone: Tone
  cells: string[]; fields?: { label: string; value: string }[]
}
type ResourceList = { columns: string[]; items: ResourceRow[]; namespaces: string[] }
type Context = { resource: ResourceType; clusterId: number; namespace: string }
type Reader = { session: Session; onSessionExpired: () => void }
const workload = (kind: string) => workloadKinds.some(k => k === kind)
const timeFormat = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'medium', hour12: false })
function date(value?: string) {
  if (!value || value.startsWith('0001-')) return null
  const time = new Date(value)
  return Number.isFinite(time.getTime()) ? time : null
}
function Age({ value }: { value?: string }) {
  const at = date(value)
  if (!at) return <>—</>
  const seconds = Math.max(0, Math.floor((Date.now() - at.getTime()) / 1000))
  const amount = seconds >= 86400 ? `${Math.floor(seconds / 86400)}d` : seconds >= 3600 ? `${Math.floor(seconds / 3600)}h` :
    seconds >= 60 ? `${Math.floor(seconds / 60)}m` : `${seconds}s`
  return <time dateTime={value} title={timeFormat.format(at)}>{amount}</time>
}

function Badge({ row }: { row: ResourceRow }) {
  return <span className="resource-state" data-tone={row.tone}><i aria-hidden="true" />{row.status || '—'}</span>
}

function releaseHref(ctx: Context, row: ResourceRow) {
  const query = new URLSearchParams({ clusterId: String(ctx.clusterId) })
  const ns = row.namespace || ctx.namespace
  if (ns) query.set('namespace', ns)
  const kind = ctx.resource.kind
  query.set('kind', kind)
  query.set('mode', workload(kind) ? 'form' : 'yaml')
  if (workload(kind)) query.set('name', row.name)
  return `#release?${query}`
}

function DrawerDiagnostic({ tab, params, session, onSessionExpired }: {
  tab: string; params: string
} & Reader) {
  const { data, error, refresh } = useLiveRead<DiagnosticDetail>(`/api/diagnostics/resource?${params}`, onSessionExpired)
  if (error) return <p className="diag-note" role="alert">{error} <button type="button" className="rc-btn" onClick={refresh}>重试</button></p>
  if (!data) return <p className="diag-note" role="status">正在读取资源…</p>
  if (tab === '事件') return <InstanceEvents detail={data} />
  if (data.instance !== 'observed') return <p className="diag-note">当前快照无法确认此 UID 的对象。可以在「事件」中查看仍保留的记录。</p>
  if (tab === '关联 Pod') return <RelatedPods detail={data} inConsole />
  if (tab === '容器') return <PodContainers items={data.containers ?? []} />
  return <ContainerLogs clusterId={data.clusterId} namespace={data.namespace} pod={data.name} uid={data.uid}
    containers={(data.containers ?? []).map(c => c.name)} session={session} onSessionExpired={onSessionExpired} />
}

function Drawer({ row, columns, scope, ctx, close, session, onSessionExpired }: {
  row?: ResourceRow; columns: string[]; scope: Scope; ctx: Context; close: () => void
} & Reader) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [tab, setTab] = useState('概览')
  useEffect(() => {
    const node = dialog.current
    node?.showModal()
    return () => node?.close()
  }, [])
  const kind = ctx.resource.kind
  const ref = row && { clusterId: scope.clusterId, name: row.name, uid: row.uid, namespace: row.namespace || '' }
  const details = ref && objectParams(ref)
  details?.set('kind', kind)
  const dataParams = details?.toString()
  details?.set('from', 'resources')
  if (ctx.namespace) details?.set('listNamespace', ctx.namespace)
  const inspectable = kind === 'Pod' || kind === 'Node' || workload(kind)
  const tabs = kind === 'Pod' ? ['概览', '容器', '事件', '日志'] :
    workload(kind) ? ['概览', '关联 Pod', '事件'] : ['概览', '事件']
  const time = date(row?.createdAt)
  const facts: [string, ReactNode][] = row ? [
    ['集群', scope.clusterName], ...(row.namespace ? [['命名空间', row.namespace] as [string, string]] : []),
    ...columns.map((col, i): [string, string] => [col, row.cells[i] || '—']),
    ...(row.fields ?? []).filter(field => !columns.includes(field.label)).map((field): [string, string] => [field.label, field.value]),
    ['创建时间', time ? timeFormat.format(time) : '—'], ['UID', row.uid],
  ] : []
  return <dialog ref={dialog} className="resource-drawer" aria-labelledby="resource-detail-name"
    onCancel={e => { e.preventDefault(); close() }} onClick={e => { if (e.target === e.currentTarget) close() }}>
    <article>
      <header className="drawer-strip"><span><Icon name="box" />资源详情</span>
        <button type="button" className="rc-icon-btn" aria-label="关闭资源详情" onClick={close}><Icon name="close" /></button></header>
      <div className="drawer-body"><span className="drawer-kind">{kind}</span><h2 id="resource-detail-name">{row?.name ?? '实例已不可见'}</h2>
        {row ? <>
          <Badge row={row} />
          {inspectable && <div className="drawer-tabs" role="group" aria-label="详情视图">
            {tabs.map(name => <button type="button" key={name} aria-pressed={tab === name} onClick={() => setTab(name)}>{name}</button>)}</div>}
          {tab === '概览' ? <>
          <h3>资源信息</h3>
          <dl className="drawer-facts">{facts.map(([label, value], i) => <div key={`${label}/${i}`}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
          {(inspectable || kind !== 'Namespace') && <h3>资源操作</h3>}
          <div className="drawer-actions">
            {inspectable && <a className="rc-btn" href={`#resource?${details}`}><Icon name={kind === 'Pod' ? 'terminal' : 'activity'} />
              {kind === 'Pod' ? '查看事件与容器日志' : kind === 'Node' ? '查看节点事件' : '查看关联 Pod 与事件'}</a>}
            {workload(kind) && <a className="rc-btn" href={releaseHref(ctx, row)}><Icon name="release" />更新工作负载</a>}
            {kind === 'Deployment' && ref && <a className="rc-btn" href={rollbackLink(ref)}><Icon name="clock" />选择修订回滚</a>}
            {!inspectable && kind !== 'Namespace' && <a className="rc-btn" href={releaseHref(ctx, row)}><Icon name="release" />通过 YAML 发布</a>}
          </div></> : dataParams && <DrawerDiagnostic key={`${dataParams}/${tab}`} tab={tab} params={dataParams}
            session={session} onSessionExpired={onSessionExpired} />}
        </> : <p>该 UID 的对象已移除或超出当前可见范围。</p>}
      </div>
    </article>
  </dialog>
}

function Stat({ label, value, icon, tone }: {
  label: string; value: number | undefined; icon: Parameters<typeof Icon>[0]['name']; tone: string
}) {
  return <div className="rc-stat" data-tone={tone}><span className="rc-stat-icon"><Icon name={icon} /></span>
    <div><dt>{label}</dt><dd>{value ?? '—'}</dd></div></div>
}

const pageSize = 20
function NamespaceControl({ value, choices, scope, onChange }: {
  value: string; choices: string[]; scope?: Scope; onChange: (namespace: string) => void
}) {
  const [manual, setManual] = useState(false)
  const [draft, setDraft] = useState('')
  return <><label><Icon name="scope" /><span>命名空间</span><select aria-label="当前命名空间" value={manual ? '__manual__' : value} disabled={!scope}
    onChange={e => {
      if (e.target.value === '__manual__') { setDraft(value); setManual(true) }
      else { setManual(false); onChange(e.target.value) }
    }}>
    <option value="">全部可见命名空间</option>{choices.map(ns => <option key={ns}>{ns}</option>)}
    {scope?.wholeCluster && <option value="__manual__">输入命名空间名称…</option>}
  </select></label>
    {manual && scope?.wholeCluster && <form className="rc-manual-namespace" onSubmit={e => {
      e.preventDefault(); setManual(false); onChange(draft.trim())
    }}>
      <input aria-label="指定命名空间" autoFocus required maxLength={63} pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?"
        value={draft} placeholder="命名空间名称" onChange={e => setDraft(e.target.value)} /><button type="submit" className="rc-btn">应用</button>
    </form>}</>
}

function ResourceTable({ data, ctx, empty, onResetContext }: {
  data: ResourceList | undefined; ctx: Context; empty: ReactNode; onResetContext?: () => void
}) {
  const [query, setQuery] = useState('')
  const [status, setStatus] = useState('')
  const [page, setPage] = useState(1)
  const [sort, setSort] = useState<'name' | 'new' | 'old'>('name')
  const namespaced = !clusterScoped(ctx.resource.kind)
  const needle = query.trim().toLowerCase()
  const rows = (data?.items ?? []).filter(item => (!status || item.status === status) &&
    (!needle || `${item.name} ${item.namespace || ''}`.toLowerCase().includes(needle)))
    .sort((a, b) => {
      if (sort !== 'name') {
        const difference = (date(a.createdAt)?.getTime() ?? 0) - (date(b.createdAt)?.getTime() ?? 0)
        if (difference) return sort === 'new' ? -difference : difference
      }
      return a.name.localeCompare(b.name) || (a.namespace || '').localeCompare(b.namespace || '')
    })
  const pages = Math.max(1, Math.ceil(rows.length / pageSize))
  const current = Math.min(page, pages)
  const selectable = Array.from(new Set((data?.items ?? []).map(item => item.status).filter(Boolean))).sort()
  if (status && !selectable.includes(status)) selectable.push(status)
  return <section className="resource-panel" aria-label={`${ctx.resource.plural} 资源列表`}>
    <div className="rc-table-head"><div className="rc-list-title"><h2>资源列表</h2>{data && <span>{rows.length}</span>}</div>
      <div className="rc-filter-tools">
        <label className="rc-search"><Icon name="search" /><input type="search" aria-label="搜索资源" maxLength={253}
          placeholder="搜索名称或命名空间" value={query} onChange={e => { setQuery(e.target.value); setPage(1) }} /></label>
        <label className="rc-select-tool"><Icon name="filter" /><select aria-label="筛选资源状态" value={status}
          onChange={e => { setStatus(e.target.value); setPage(1) }}>
          <option value="">全部状态</option>{selectable.map(value => <option key={value}>{value}</option>)}</select></label>
      </div>
    </div>
    <div className="rc-table-scroll"><table className="rc-table"><thead><tr>
      <th scope="col">名称</th>{namespaced && <th scope="col">命名空间</th>}<th scope="col">状态</th>
      {(data?.columns ?? []).map(column => <th key={column} scope="col">{column}</th>)}
      <th scope="col" title="距创建时长">年龄</th>
    </tr></thead><tbody>{rows.slice((current - 1) * pageSize, current * pageSize).map(item =>
      <tr key={item.uid || `${item.namespace}/${item.name}`}><th scope="row"><a className="rc-object"
        href={resourceHash(ctx.resource.kind, ctx.clusterId, ctx.namespace, item)}>{item.name}</a></th>
        {namespaced && <td><span className="rc-ns">{item.namespace || '—'}</span></td>}<td><Badge row={item} /></td>
        {data?.columns.map((column, i) => <td key={column} className="rc-cell" title={item.cells[i]}>{item.cells[i] || '—'}</td>)}
        <td className="rc-age"><Age value={item.createdAt} /></td>
      </tr>)}</tbody></table></div>
    {!rows.length && (empty || <div className="rc-empty" role="status"><Icon name={query || status ? 'search' : 'box'} />
      <strong>{query || status ? '没有匹配的资源' : '当前范围内没有此类资源'}</strong>
      {query || status ? <button type="button" className="rc-btn" onClick={() => { setStatus(''); setQuery(''); setPage(1) }}>清除筛选</button> :
        onResetContext && <button type="button" className="rc-btn" onClick={onResetContext}>查看全部可见命名空间</button>}</div>)}
    {data && <footer className="rc-table-foot"><span>{rows.length ? `${(current - 1) * pageSize + 1}–${Math.min(current * pageSize, rows.length)} / ${rows.length}` : '0'} 项</span>
      <div><select aria-label="资源排序" value={sort} onChange={e => { setSort(e.target.value as typeof sort); setPage(1) }}>
        <option value="name">按名称排序</option><option value="new">最新创建在前</option><option value="old">最早创建在前</option></select>
        {pages > 1 && <><button type="button" className="rc-icon-btn rc-prev" disabled={current === 1} aria-label="上一页" onClick={() => setPage(current - 1)}><Icon name="chevron" /></button>
          <span>{current} / {pages}</span><button type="button" className="rc-icon-btn" disabled={current === pages} aria-label="下一页" onClick={() => setPage(current + 1)}><Icon name="chevron" /></button></>}
      </div></footer>}
  </section>
}

export function ResourceConsole({ resource, scope, scopes, requestedId, namespace, selectedName, selectedUID, admin, session, onSessionExpired, openSection }: {
  resource: ResourceType; scope?: Scope; scopes: ReturnType<typeof useScopes>; requestedId: number; namespace: string
  selectedName: string; selectedUID: string; admin: boolean; openSection?: string
} & Reader) {
  const clusterId = scope?.clusterId ?? 0
  const wholeKind = clusterScoped(resource.kind)
  const ctx = { resource, clusterId, namespace: wholeKind ? '' : namespace }
  const allowed = !!scope && (!wholeKind || scope.wholeCluster) &&
    (!ctx.namespace || scope.wholeCluster || scope.namespaces.includes(ctx.namespace))
  const params = new URLSearchParams({ clusterId: String(clusterId), kind: resource.kind })
  if (ctx.namespace) params.set('namespace', ctx.namespace)
  const view = useLiveRead<ResourceList>(allowed ? `/api/resources?${params}` : null, onSessionExpired, JSON.stringify(scope), 15000)
  const { data } = view
  const grants = scopes.result
  const namespaces = Array.from(new Set([...(scope?.namespaces ?? []), ...(data?.namespaces ?? []), ...(ctx.namespace && allowed ? [ctx.namespace] : [])])).sort()
  const visibleHealth = resource.group === '工作负载' || ['Node', 'PersistentVolume', 'PersistentVolumeClaim', 'Namespace'].includes(resource.kind)
  const counts = data?.items
  const selected = counts?.find(i => i.uid === selectedUID && i.name === selectedName)
  const refreshScopes = scopes.refresh
  useEffect(() => {
    document.title = `${resource.plural} · KubeAtlas`
    const visible = () => { if (!document.hidden) refreshScopes() }
    const timer = window.setInterval(visible, 15000)
    window.addEventListener('focus', visible)
    return () => { window.clearInterval(timer); window.removeEventListener('focus', visible) }
  }, [resource.plural, refreshScopes])
  function change(kind: string, id: number, ns = '') { window.location.hash = resourceHash(kind, id, ns) }
  let empty: ReactNode
  if (grants?.error || view.error) empty = <div className="rc-empty" role="alert"><Icon name="warning" /><strong>{grants?.error || view.error}</strong>
    <button type="button" className="rc-btn" onClick={() => { refreshScopes(); view.refresh() }}>重新读取</button></div>
  else if (!grants || (allowed && !data)) empty = <div className="rc-empty" role="status"><Icon name="refresh" /><strong>正在读取资源…</strong></div>
  else if (!grants.clusters.length) empty = <div className="rc-empty" role="status"><Icon name="clusters" /><strong>{admin ? '尚无可浏览的集群' : '尚未分配集群或命名空间'}</strong>
    <p>{admin ? '接入 Kubernetes 集群，并将需要管理的范围授予自己的用户组。' : '加入获授权的用户组后，可以在这里浏览资源。'}</p>
    <a className="rc-btn" href={admin ? '#clusters' : '#account'}>{admin ? '接入集群' : '查看我的授权'}</a></div>
  else if (!allowed) empty = <div className="rc-empty" role="status"><Icon name="scope" /><strong>当前范围不可访问</strong>
    <a className="rc-btn" href={resourceHash('Pod', scope?.clusterId ?? grants.clusters[0].clusterId)}>返回可见的 Pods</a></div>
  return <main className="resource-main"><div className="rc-titlebar"><div className="rc-page-name"><span className="rc-page-icon"><Icon name={resource.kind === 'Pod' ? 'box' : resource.icon} /></span>
    <div><h1>{resource.plural}</h1><p>{resource.label}</p></div></div><div className="rc-page-actions">
      <button type="button" className="rc-btn" disabled={view.busy || !allowed} onClick={() => view.refresh()}><Icon name="refresh" />刷新</button>
      {allowed && scope && isCreateKind(resource.kind) && <ResourceCreateAction key={JSON.stringify([resource.kind, scope, ctx.namespace])}
        kind={resource.kind} scope={scope} namespace={ctx.namespace} namespaces={namespaces} openSection={selectedUID ? undefined : openSection}
        csrfToken={session.csrfToken} onSessionExpired={onSessionExpired} onCreated={view.refresh} />}
    </div></div>
    <div className="rc-context" aria-label="集群与命名空间">
      <label><Icon name="clusters" /><span>集群</span><select aria-label="当前集群" value={clusterId} disabled={!grants?.clusters.length}
        onChange={e => {
          const next = grants?.clusters.find(s => s.clusterId === Number(e.target.value))
          if (next) change(wholeKind && !next.wholeCluster ? 'Pod' : resource.kind, next.clusterId)
        }}>
        {!scope && <option value={0}>{requestedId ? '选择可见集群' : '选择集群'}</option>}
        {grants?.clusters.map(c => <option key={c.clusterId} value={c.clusterId}>{c.clusterName}</option>)}</select></label>
      {!wholeKind && <NamespaceControl key={clusterId} value={ctx.namespace} choices={namespaces} scope={scope}
        onChange={ns => change(resource.kind, clusterId, ns)} />}
      {wholeKind && <span className="rc-scope-note">集群级资源</span>}
    </div>
    {visibleHealth && <dl className="rc-stats" aria-label="当前范围资源统计">
      <Stat label={`${resource.kind} 总数`} value={counts?.length} icon="box" tone="all" />
      <Stat label="正常" value={counts?.filter(row => row.tone === 'ok').length} icon="check" tone="ok" />
      <Stat label="需关注" value={counts?.filter(row => row.tone === 'warn' || row.tone === 'error').length} icon="warning" tone="warn" />
      {wholeKind ? <Stat label="其他状态" value={counts?.filter(row => row.tone === 'neutral').length} icon="activity" tone="neutral" /> :
        <Stat label="涉及命名空间" value={counts && new Set(counts.map(row => row.namespace)).size} icon="scope" tone="neutral" />}
    </dl>}
    <ResourceTable key={`${resource.kind}/${clusterId}/${ctx.namespace}`} data={data} ctx={ctx} empty={empty}
      onResetContext={ctx.namespace && allowed ? () => change(resource.kind, clusterId) : undefined} />
    {selectedUID && scope && data && <Drawer key={`${clusterId}/${selectedUID}`} ctx={ctx} scope={scope} row={selected} session={session} onSessionExpired={onSessionExpired}
      columns={data.columns} close={() => change(resource.kind, clusterId, ctx.namespace)} />}
  </main>
}
