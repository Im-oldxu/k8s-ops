import { useState } from 'react'
import { useLiveRead } from './useLiveRead'
import type { Scope } from './ScopePanels'
import { clusterGroups, diagnosticLink, statusText, type Batch, type BatchDetail, type HistoryItem } from './ReleaseModel'

export function ReadFeedback({ error, refresh, loading = '正在读取发布记录…' }: {
  error?: string; refresh: () => void; loading?: string
}) {
  return error ? <div className="release-actions">
    <p className="admin-notice" role="alert">{error}</p><button className="admin-button" type="button" onClick={refresh}>重试</button>
  </div> : <p className="field-hint" role="status">{loading}</p>
}

function DateStamp({ value }: { value: string }) {
  return <time dateTime={value}>{new Date(value).toLocaleString('zh-CN', { hour12: false })}</time>
}

export function historyLink(before?: number, id?: number) {
  const query = new URLSearchParams()
  if (id) query.set('id', String(id))
  if (before) query.set('before', String(before))
  return query.size ? `#releases?${query}` : '#releases'
}

export function BatchList({ before, scopes, onSessionExpired }: { before: number; scopes: Scope[]; onSessionExpired: () => void }) {
  const query = new URLSearchParams({ limit: '30' })
  if (before) query.set('before', String(before))
  const view = useLiveRead<{ batches: Batch[]; nextBefore: number }>(`/api/releases?${query}`, onSessionExpired, JSON.stringify(scopes))
  return <section className="admin-panel"><div className="admin-toolbar"><h2>发布批次</h2>
    <button className="admin-button" type="button" disabled={view.busy} onClick={view.refresh}>刷新记录</button></div>
    {!view.data ? <ReadFeedback {...view} /> : view.data.batches.length ? <div className="release-table">
      <table className="admin-table"><thead><tr>{['批次', '创建时间', '资源', '已提交', '失败', '待定'].map(s => <th key={s}>{s}</th>)}</tr></thead>
        <tbody>{view.data.batches.map(b => <tr key={b.id}><th scope="row"><a href={historyLink(before, b.id)}>批次 #{b.id}</a></th>
          <td data-label="创建时间"><DateStamp value={b.createdAt} /></td><td data-label="资源">{b.total}</td>
          <td data-label="已提交">{b.submitted}</td><td data-label="失败">{b.failed}</td><td data-label="待定">{b.pending}</td>
        </tr>)}</tbody></table></div> : <p className="release-empty">当前授权范围内暂无可见批次。</p>}
    <nav className="release-actions" aria-label="历史分页">
      {before > 0 && <a className="admin-button" href="#releases">返回最新批次</a>}
      {Boolean(view.data?.nextBefore) && <a className="admin-button" href={historyLink(view.data!.nextBefore)}>较早批次</a>}
    </nav>
  </section>
}

function historyAction(kind: 'retry' | 'rollbackBatch', id: number, rows: HistoryItem[], before: number) {
  const params = new URLSearchParams({ [kind]: String(id) })
  if (before) params.set('before', String(before))
  rows.forEach(row => params.append('item', String(row.id)))
  window.location.hash = `#release?${params}`
}

export function BatchItems({ batch, rows, refresh, busy, before }: {
  batch: BatchDetail; rows: HistoryItem[]; refresh: () => void; busy: boolean; before: number
}) {
  const [checked, setChecked] = useState<number[]>([])
  const selected = rows.filter(row => checked.includes(row.id))
  const submitted = rows.filter(row => row.status === 'submitted').length
  const failed = rows.filter(row => row.status === 'denied' || row.status === 'failed').length
  const canRetry = selected.length > 0 && selected.every(row => row.mode !== 'rollback')
  const canRollback = selected.length > 0 && selected.every(row => row.kind === 'Deployment' && row.uid)
  return <>
    <section className="admin-panel">
      <div className="admin-toolbar"><div><h2>批次 #{batch.id}</h2><DateStamp value={batch.createdAt} /></div>
        <button className="admin-button" type="button" disabled={busy} onClick={refresh}>刷新结果</button></div>
      <dl className="release-counts">{[['可见资源', rows.length], ['已提交', submitted], ['失败', failed],
        ['待定', rows.length - submitted - failed]].map(([label, count]) => <div key={label}><dt>{label}</dt><dd>{count}</dd></div>)}</dl>
      <div className="release-actions">
        <button className="admin-button" disabled={!canRetry} onClick={() => historyAction('retry', batch.id, selected, before)}>
          重发所选资源</button>
        <button className="admin-button" disabled={!canRollback} onClick={() => historyAction('rollbackBatch', batch.id, selected, before)}>
          批量回滚 Deployment</button>
        <span className="field-hint">已选 {selected.length} 项</span>
      </div>
    </section>
    {clusterGroups(rows).map(([clusterId, items]) => <section className="admin-panel" key={clusterId}>
      <div className="admin-toolbar"><h2><bdi>{items[0].clusterName}</bdi> <small>#{clusterId}</small></h2><small>{items.length} 个资源</small></div>
      <ul className="release-rows">{items.map(item => {
        const href = diagnosticLink(item)
        return <li key={item.id}>
          <div className="release-row-head"><label className="release-check">
            <input type="checkbox" checked={checked.includes(item.id)} aria-label={`选择 #${clusterId} ${item.namespace || '集群级'} ${item.kind}/${item.name}`}
              onChange={e => setChecked(e.target.checked ? [...checked, item.id] : checked.filter(id => id !== item.id))} />
            <strong><bdi>{item.kind} / {item.name}</bdi></strong></label>
            <span className="release-status" data-tone={item.status === 'submitted' ? 'ok' : ['failed', 'denied', 'uncertain'].includes(item.status) ? 'warn' : 'idle'}>
              {statusText[item.status]}</span></div>
          <p className="field-hint"><bdi>{item.namespace || '集群级'}</bdi> · 清单 {item.ordinal + 1}
            {item.mode === 'rollback' && ' · Deployment 回滚'}</p>
          {item.reason && <p className="release-reason">回执原因 · {item.reason}</p>}
          {item.progress && <p className="release-progress">运行进度 · {item.progress}</p>}
          {href && <a href={href}>{item.uid ? '资源详情与事件' : '在巡检中查找工作负载'}</a>}
          {item.manifest && <details className="release-options"><summary>{item.kind === 'Secret' ? '脱敏历史 YAML' : '历史 YAML'}</summary>
            <pre className="release-code">{item.manifest}</pre></details>}
        </li>
      })}</ul>
    </section>)}
  </>
}
