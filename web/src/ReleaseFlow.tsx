import { useEffect, useRef, useState, type ReactNode } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import type { Scope } from './ScopePanels'
import { clusterGroups, retryPreviewIssue, type HistoryItem, type PreviewItem, type Receipt, type ReleaseActions,
  type ReleaseDraft, type ReleaseRequest } from './ReleaseModel'

type Review = { body: ReleaseRequest; items: PreviewItem[]; context: string }
const actionText = { create: '新建', update: '更新', rollback: '回滚', unknown: '提交时核实' }
type Props = ReleaseActions & {
  scopes: Scope[]; build: () => ReleaseDraft; children: ReactNode
  retryItems?: HistoryItem[]; rollback?: boolean; disabled?: boolean; contextKey?: string
  validatePreview?: (items: PreviewItem[]) => string
}

function Preview({ review, scopes, retry, busy, onChoice }: {
  review: Review; scopes: Scope[]; retry: boolean; busy: boolean; onChoice: (row: PreviewItem, namespace: string) => void
}) {
  return <div className="release-preview">
    {clusterGroups(review.items).map(([id, rows]) => <section className="release-group" key={id}>
      <h3>{scopes.find(s => s.clusterId === id)?.clusterName} <small>#{id}</small></h3>
      <ul className="release-rows">{rows.map(row => {
        const key = `${id}/${row.ordinal}`
        const revision = review.body.rollbacks?.[row.ordinal]?.revision
        const hasChoice = !revision && Boolean(row.explicitNamespace && row.defaultNamespace && row.explicitNamespace !== row.defaultNamespace)
        const choice = review.body.choices.find(c => c.clusterId === id && c.ordinal === row.ordinal)
        return <li key={key}>
          <div className="release-row-head">
            <strong><bdi>{row.kind} / {row.name}</bdi></strong>
            <span className="release-status" data-tone={row.issue || row.conflict || !row.allowed ? 'warn' : 'ok'}>
              {row.conflict ? '请选择命名空间' : row.allowed ? row.issue ? '需要处理' : '可提交' : '无权发布'}
            </span>
          </div>
          <p className="field-hint">清单 {row.ordinal + 1} · {row.namespace || (row.conflict ? '待选命名空间' : '集群级')}
            {row.action && <> · {actionText[row.action]}</>}{revision && <> · 目标修订 {revision}</>}</p>
          {hasChoice && !retry && <label className="admin-field release-namespace">
            {`最终命名空间 · #${id} ${row.kind}/${row.name}`}
            <select value={choice?.namespace ?? ''} disabled={busy} onChange={e => onChoice(row, e.target.value)}>
              <option value="" disabled>选择此资源的命名空间</option>
              <option value={row.defaultNamespace}>集群默认 · {row.defaultNamespace}</option>
              <option value={row.explicitNamespace}>清单指定 · {row.explicitNamespace}</option>
            </select>
          </label>}
          {row.issue && !row.conflict && <p className="release-reason">{row.issue}</p>}
        </li>
      })}</ul>
    </section>)}
  </div>
}

export function ReleaseFlow({ scopes, build, retryItems, rollback, disabled, validatePreview, contextKey = '',
  csrfToken, onAccepted, onSessionExpired, children }: Props) {
  const [saved, setReview] = useState<Review>()
  const review = saved?.context === contextKey ? saved : undefined
  const [busy, setBusy] = useState<'preview' | 'submit'>()
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  const previous = useRef<{ content: string; id: string } | null>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const reviewing = Boolean(review)
  useEffect(() => {
    setReview(undefined)
    setError('')
    setBusy(undefined)
    return () => { active.current?.abort(); active.current = null }
  }, [contextKey])
  useEffect(() => { if (reviewing) heading.current?.focus() }, [reviewing])

  function identify(draft: ReleaseDraft): ReleaseRequest {
    const content = JSON.stringify(draft)
    if (previous.current?.content !== content) previous.current = { content, id: crypto.randomUUID() }
    return { ...draft, requestId: previous.current.id }
  }

  async function run(action: 'preview' | 'submit', draft?: ReleaseDraft) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setBusy(action)
    setError('')
    try {
      const options = { method: 'POST' as const, csrfToken, signal: controller.signal }
      if (action === 'submit' && review) {
        const result = await adminRequest<Receipt>('/api/releases', { ...options, body: review.body })
        if (!Number.isSafeInteger(result.id) || !Array.isArray(result.skipped)) throw new Error('提交回执不完整，请用相同请求重试。')
        if (!controller.signal.aborted) onAccepted(result)
        return
      }
      let body = identify(draft ?? build())
      const preview = (body: ReleaseRequest) => adminRequest<{ items: PreviewItem[] }>('/api/releases/preview', { ...options, body })
      let { items } = await preview(body)
      if (!Array.isArray(items) || !items.length) throw new Error('没有可预览的资源。')
      if (retryItems) {
        let mismatch = retryPreviewIssue(retryItems, items)
        if (mismatch) throw new Error(mismatch)
        const conflicts = items.filter(row => row.conflict)
        if (conflicts.length) {
          const choices = conflicts.map(row => ({ clusterId: row.clusterId, ordinal: row.ordinal, namespace: retryItems[row.ordinal].namespace }))
          body = identify({ targets: body.targets, documents: body.documents, choices })
          items = (await preview(body)).items
          mismatch = retryPreviewIssue(retryItems, items)
          if (mismatch || items.some(row => row.conflict)) throw new Error(mismatch || '未能确认原资源的命名空间。')
        }
      }
      const issue = validatePreview?.(items)
      if (issue) throw new Error(issue)
      if (!controller.signal.aborted) setReview({ body, items, context: contextKey })
    } catch (err) {
      if (controller.signal.aborted) return
      if (action === 'preview' || (err instanceof AuthError && [401, 403, 404].includes(err.status ?? 0))) setReview(undefined)
      const message = err instanceof Error && !(err instanceof TypeError) ? err.message : ''
      setError(message || (action === 'submit' ? '尚未取得回执。再次确认将使用相同提交标识。' : '预览失败，请检查连接后重试。'))
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
    } finally {
      if (!controller.signal.aborted) {
        active.current = null
        setBusy(undefined)
      }
    }
  }

  function choose(row: PreviewItem, namespace: string) {
    if (!review || !namespace) return
    const { targets, documents, rollbacks } = review.body
    const choices = review.body.choices.filter(c => c.clusterId !== row.clusterId || c.ordinal !== row.ordinal)
    choices.push({ clusterId: row.clusterId, ordinal: row.ordinal, namespace })
    void run('preview', { targets, documents, choices, ...(rollbacks ? { rollbacks } : {}) })
  }

  return <>
    <form method="post" autoComplete="off" hidden={reviewing} onSubmit={e => { e.preventDefault(); void run('preview') }}>
      <fieldset className="release-fields" disabled={Boolean(busy) || reviewing}>
        {children}
        <button className="admin-button primary" type="submit" disabled={disabled}>
          {busy === 'preview' ? '正在生成预览…' : rollback ? '预览回滚' : '预览发布'}
        </button>
      </fieldset>
    </form>
    {review && <section className="admin-panel">
      <div className="admin-toolbar"><h2 ref={heading} tabIndex={-1}>{rollback ? '回滚预览' : '发布预览'}</h2>
        <span className="field-hint" role="status">{busy === 'preview' ? '正在复核权限…' : `${review.items.length} 个目标资源项`}</span>
      </div>
      <Preview review={review} scopes={scopes} busy={Boolean(busy)} retry={Boolean(retryItems)} onChoice={choose} />
      <div className="release-actions">
        <button className="admin-button primary" type="button" disabled={Boolean(busy) || review.items.some(i => i.conflict)}
          onClick={() => void run('submit')}>{busy === 'submit' ? '正在提交…' : rollback ? '确认回滚' : '确认提交'}</button>
        <button className="admin-button" type="button" disabled={Boolean(busy)}
          onClick={() => { setReview(undefined); setError('') }}>返回编辑</button>
      </div>
    </section>}
    {error && <p className="admin-notice" role="alert">{error}</p>}
  </>
}
