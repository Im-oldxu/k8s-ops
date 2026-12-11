import { useEffect, useState } from 'react'
import { PageHeading } from './PageHeading'
import { useScopes, type Scope } from './ScopePanels'
import { useLiveRead } from './useLiveRead'
import { ReleaseEditor } from './ReleaseEditor'
import { BatchItems, BatchList, historyLink, ReadFeedback } from './ReleaseHistory'
import { RollbackForm, RetryForm } from './ReleaseSelection'
import { hasScope, visibleItems, type BatchDetail, type Receipt, type ReleaseActions } from './ReleaseModel'
import './Release.css'

export const releaseRoutes = ['#release', '#releases', '#release-result']

function positive(value: string | null) {
  const n = Number(value)
  return Number.isSafeInteger(n) && n > 0 ? n : 0
}

function BatchView({ id, query, mode, scopes, ...actions }: ReleaseActions & {
  id: number; query: URLSearchParams; mode: 'detail' | 'rollback' | 'retry'; scopes: Scope[]
}) {
  const view = useLiveRead<BatchDetail>(id ? `/api/releases/${id}` : null, actions.onSessionExpired, JSON.stringify(scopes))
  if (!id) return <p className="admin-notice" role="alert">发布批次链接无效。</p>
  if (!view.data) return <ReadFeedback {...view} />
  const rows = visibleItems(view.data.items, scopes)
  if (!rows.length) return <p className="admin-notice" role="status">当前范围内没有可见资源。</p>
  const before = positive(query.get('before'))
  if (mode === 'detail') return <BatchItems key={JSON.stringify(rows.map(r => r.id))} batch={view.data} rows={rows}
    busy={view.busy} refresh={view.refresh} before={before} />
  const ids = new Set(query.getAll('item').map(positive))
  const selected = rows.filter(row => ids.has(row.id) &&
    (mode === 'retry' ? row.mode !== 'rollback' : row.kind === 'Deployment' && row.uid))
  if (!selected.length) return <p className="admin-notice" role="status">所选资源当前不可用，请返回批次重新选择。</p>
  const key = JSON.stringify(selected.map(item => [item.id, item.uid]))
  return mode === 'retry' ? <RetryForm key={key} rows={selected} scopes={scopes} {...actions} /> :
    <RollbackForm key={key} deployments={selected} scopes={scopes} {...actions} />
}

export function ReleasePage({ hash, scopes, csrfToken, onSessionExpired }: {
  hash: string; scopes: ReturnType<typeof useScopes>; csrfToken: string; onSessionExpired: () => void
}) {
  const [route, search] = hash.split('?', 2)
  const query = new URLSearchParams(search)
  const before = positive(query.get('before'))
  const history = route === '#releases'
  const result = route === '#release-result'
  const retry = route === '#release' && query.has('retry')
  const bulk = route === '#release' && query.has('rollbackBatch')
  const single = route === '#release' && query.has('rollback')
  const batchId = positive(query.get(retry ? 'retry' : bulk ? 'rollbackBatch' : 'id'))
  const list = history && !query.has('id')
  const title = result ? '发布结果' : history ? list ? '发布记录' : '发布详情' : retry ? '重发资源' : bulk || single ? 'Deployment 回滚' : '发布应用'
  const [receipt, setReceipt] = useState<Receipt>()
  const refreshScopes = scopes.refresh
  useEffect(() => {
    const refresh = () => { if (!document.hidden) refreshScopes() }
    const timer = window.setInterval(refresh, 5000)
    return () => window.clearInterval(timer)
  }, [refreshScopes])
  useEffect(() => {
    if (result && receipt?.id === batchId) {
      const timeout = window.setTimeout(() => setReceipt(undefined), 60_000)
      return () => window.clearTimeout(timeout)
    }
    setReceipt(undefined)
  }, [hash, result, batchId]) // 仅在本次动作结果页短暂保留跳过项，离开后即丢弃。

  function onAccepted(accepted: Receipt) {
    setReceipt(accepted)
    window.location.hash = `#release-result?id=${accepted.id}`
  }
  const actions = { csrfToken, onAccepted, onSessionExpired }
  const grants = scopes.result?.clusters
  const direct = { clusterId: positive(query.get('clusterId')), name: query.get('name') ?? '',
    uid: query.get('uid') ?? '', namespace: query.get('namespace') ?? '' }
  let body
  if (!grants || scopes.result?.error) body = <ReadFeedback error={scopes.result?.error} refresh={refreshScopes} loading="正在读取授权范围…" />
  else if (!grants.length) body = <p className="release-empty admin-panel">当前账号暂无发布范围。</p>
  else if (list) body = <BatchList before={before} scopes={grants} onSessionExpired={onSessionExpired} />
  else if (history || result || retry || bulk) body = <BatchView key={hash} id={batchId} query={query} mode={retry ? 'retry' : bulk ? 'rollback' : 'detail'}
    scopes={grants} {...actions} />
  else if (single) body = hasScope(grants, direct) && direct.uid && direct.name && direct.namespace ?
    <RollbackForm key={hash} scopes={grants} deployments={[{ ...direct, clusterName: grants.find(s => s.clusterId === direct.clusterId)!.clusterName }]} {...actions} />
    : <p className="admin-notice" role="alert">该 Deployment 当前不可见或链接不完整。</p>
  else body = <ReleaseEditor key={hash} scopes={grants} initial={query} {...actions} />

  return <main><PageHeading title={title} />
    <div className="container admin-page release-page">
      <nav className="release-actions release-nav" aria-label="发布导航">
        {!list && <a href={historyLink(before)}>发布记录</a>}
        {(retry || bulk) && batchId > 0 && <a href={historyLink(before, batchId)}>返回原批次</a>}
        {(history || result || retry || bulk || single) && <a className="admin-button" href="#release">新建发布</a>}
      </nav>
      {result && receipt?.id === batchId && receipt.skipped.length > 0 && <section className="admin-panel" aria-label="本次提交回执">
        <div className="admin-toolbar"><h2>本次跳过的资源</h2><button className="admin-button" type="button" onClick={() => setReceipt(undefined)}>收起</button></div>
        <ul className="release-rows">{receipt.skipped.map(row => <li key={`${row.clusterId}/${row.ordinal}`}>
          <strong>{row.kind} / {row.name}</strong> · #{row.clusterId} / {row.namespace || '集群级'}
          <p className="release-reason">{row.reason}</p></li>)}</ul>
      </section>}
      {body}
    </div>
  </main>
}
