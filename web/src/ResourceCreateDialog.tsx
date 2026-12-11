import { useEffect, useId, useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import { creationDocument, newManifest, setField, type CreateKind } from './createManifest'
import { Icon } from './Icon'
import { ManifestEditor } from './ManifestEditor'
import { clusterScoped, resourceKinds } from './ResourceCatalog'
import type { BatchDetail, Receipt, ReleaseRequest } from './ReleaseModel'
import type { Scope } from './ScopePanels'
import { useLiveRead } from './useLiveRead'
import './resource-create-dialog.css'

type CreatedResource = { name: string; namespace: string; batch: number }
type Props = {
  kind: CreateKind; scope: Scope; namespace: string; namespaces: string[]; csrfToken: string
  onSessionExpired: () => void; onCreated: (resource: CreatedResource) => void; openSection?: string; onOpen?: () => void
}
type Notice = { text: string; batch: number }

// 普通入口只改弹框状态。关闭从分享链接打开的弹框时，把书签参数还原成资源列表地址。
function clearDialogLink() {
  const [route, search] = window.location.hash.split('?', 2)
  const query = new URLSearchParams(search)
  if (!query.has('create')) return
  query.delete('create')
  query.delete('section')
  window.history.replaceState(window.history.state, '', query.size ? `${route}?${query}` : route)
  window.dispatchEvent(new Event('hashchange'))
}

export function ResourceCreateAction({ openSection, onCreated, onOpen, ...props }: Props) {
  const [open, setOpen] = useState(false)
  const [notice, setNotice] = useState<Notice>()
  const trigger = useRef<HTMLButtonElement>(null)
  const showing = open || openSection !== undefined
  useLayoutEffect(() => { if (showing) onOpen?.() }, [showing, onOpen])
  function close(next?: Notice) {
    setOpen(false)
    setNotice(next)
    if (openSection !== undefined) clearDialogLink()
    requestAnimationFrame(() => trigger.current?.focus({ preventScroll: true }))
  }
  return <>
    {notice && <span className="rc-create-notice" role="status"><Icon name="check" />{notice.text}
      <a href={`#releases?id=${notice.batch}`}>查看记录</a></span>}
    <button className="rc-btn rc-primary" type="button" ref={trigger} aria-haspopup="dialog"
      onClick={() => { setNotice(undefined); setOpen(true) }}><Icon name="plus" />创建 {props.kind}</button>
    {showing && <CreateDialog {...props} initialSection={openSection} onClose={close}
      onCreated={resource => { close({ text: `已创建 ${props.kind} / ${resource.name}`, batch: resource.batch }); onCreated(resource) }} />}
  </>
}

function CreateDialog({ kind, scope, namespace, namespaces, csrfToken, onSessionExpired, onCreated, initialSection, onClose }: Omit<Props, 'openSection' | 'onOpen'> & {
  initialSection?: string; onClose: (notice?: Notice) => void
}) {
  const node = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  const listId = useId()
  const clusterLevel = clusterScoped(kind)
  const [chosen, setChosen] = useState(namespace || (scope.wholeCluster ? 'default' : scope.namespaces.length === 1 ? scope.namespaces[0] : ''))
  const targetNS = clusterLevel ? '' : chosen
  const [draft, setDraft] = useState(() => newManifest(kind))
  const [posting, setPosting] = useState(false)
  const [retry, setRetry] = useState<ReleaseRequest>()
  const [batch, setBatch] = useState(0)
  const [error, setError] = useState('')
  const controller = useRef<AbortController | null>(null)
  const history = useLiveRead<BatchDetail>(batch ? `/api/releases/${batch}` : null, onSessionExpired, '', 1200)
  const item = history.data?.id === batch && history.data.items.length === 1 ? history.data.items.find(row =>
    row.clusterId === scope.clusterId && row.kind === kind && row.namespace === targetNS && row.ordinal === 0 && row.mode === 'create') : undefined
  const readError = history.error || (history.data && !item ? '当前无法核对该资源的创建回执。' : '')
  const locked = posting || Boolean(batch) || Boolean(retry)
  const icon = resourceKinds.find(r => r.kind === kind)?.icon ?? 'box'

  useLayoutEffect(() => {
    const dialog = node.current!
    dialog.showModal()
    const first = dialog.querySelector<HTMLElement>('[name="targetNamespace"]:invalid, [data-path="metadata.name"] input')
    first?.focus({ preventScroll: true })
    return () => { controller.current?.abort(); dialog.close() }
  }, [])

  useEffect(() => {
    if (!item || !batch) return
    if (item.status === 'submitted') onCreated({ name: item.name, namespace: item.namespace, batch })
    else if (item.status === 'failed' || item.status === 'denied') {
      setError(item.reason || '集群拒绝了本次创建。')
      setBatch(0)
    }
  }, [batch, item, onCreated])

  function close() {
    if (controller.current) return
    onClose(batch ? { text: `已受理 ${kind} 创建请求`, batch } : undefined)
  }

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (controller.current || batch) return
    let body = retry
    if (!body) {
      try {
        if (clusterLevel ? !scope.wholeCluster : !targetNS || (!scope.wholeCluster && !scope.namespaces.includes(targetNS))) {
          throw new Error('请选择有权创建资源的命名空间。')
        }
        const manifest = clusterLevel ? draft : setField(draft, ['metadata', 'namespace'], targetNS)
        body = { requestId: crypto.randomUUID(), targets: [{ clusterId: scope.clusterId, namespace: targetNS || 'default' }],
          documents: [creationDocument(kind, manifest)], choices: [] }
      } catch (err) { setError(err instanceof Error ? err.message : '请检查资源字段。'); return }
    }
    const active = new AbortController()
    controller.current = active
    setPosting(true)
    setError('')
    try {
      const receipt = await adminRequest<Receipt>('/api/releases', { method: 'POST', csrfToken, signal: active.signal, body })
      if (active.signal.aborted) return
      if (!Number.isSafeInteger(receipt.id) || receipt.id <= 0 || !Array.isArray(receipt.skipped)) throw new Error('创建回执不完整。')
      setRetry(undefined)
      if (receipt.skipped.length) setError(receipt.skipped[0].reason || '当前范围无权创建此资源。')
      else setBatch(receipt.id)
    } catch (err) {
      if (active.signal.aborted) return
      if (err instanceof AuthError && err.status && err.status >= 400 && err.status < 500) {
        setRetry(undefined)
        setError(err.message)
        if (err.status === 401) onSessionExpired()
      } else {
        // 回执不确定时只能重用原请求，避免 generateName 或网络重试产生第二个对象。
        setRetry(body)
        setError('尚未收到创建回执。可以用同一请求重试。')
      }
    } finally {
      if (!active.signal.aborted) { controller.current = null; setPosting(false) }
    }
  }
  const pendingText = item?.status === 'uncertain' ? '集群写入结果待核实' : '正在等待集群确认创建…'
  return <dialog ref={node} className="rc-create-dialog" aria-labelledby={titleId}
    onCancel={e => { e.preventDefault(); close() }}>
    <header className="rc-create-heading"><span className="rc-page-icon"><Icon name={icon} /></span>
      <h2 id={titleId}>创建 {kind}</h2><button className="rc-icon-btn" type="button" aria-label="关闭创建弹框"
        disabled={posting} onClick={close}><Icon name="close" /></button></header>
    <form method="post" autoComplete="off" onSubmit={submit}>
      <div className="rc-create-body">
        <fieldset className="release-fields" disabled={locked}>
          <div className="rc-create-context"><span><Icon name="clusters" />集群 <strong>{scope.clusterName}</strong></span>
            {!clusterLevel && (namespace ? <span><Icon name="scope" />命名空间 <strong>{namespace}</strong></span> :
              <label><Icon name="scope" />目标命名空间
                {scope.wholeCluster ? <><input name="targetNamespace" required maxLength={63} list={listId}
                  autoCapitalize="none" spellCheck={false} pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?" value={chosen}
                  onChange={e => setChosen(e.target.value)} /><datalist id={listId}>{namespaces.map(ns => <option key={ns} value={ns} />)}</datalist></> :
                  <select name="targetNamespace" required value={chosen} onChange={e => setChosen(e.target.value)}>
                    <option value="" disabled>选择命名空间</option>{scope.namespaces.map(ns => <option key={ns}>{ns}</option>)}</select>}
              </label>)}
          </div>
          <ManifestEditor kind={kind} draft={draft} onChange={setDraft} targetNamespace={targetNS} initialSection={initialSection} />
        </fieldset>
      </div>
      <footer className="rc-create-footer">
        <div className="rc-create-feedback">
          {(error || readError) && <span role="alert">{error || readError}</span>}
          {batch > 0 && <span role="status">{pendingText} <a href={`#releases?id=${batch}`}>查看记录</a></span>}
        </div>
        <button className="rc-btn" type="button" disabled={posting} onClick={close}>{batch ? '关闭' : '取消'}</button>
        <button className="rc-btn rc-primary" type="submit" disabled={posting || Boolean(batch)}>
          {!posting && !batch && !retry && <Icon name="plus" />}{posting || batch ? '正在创建…' : retry ? '重试获取回执' : '创建'}</button>
      </footer>
    </form>
  </dialog>
}
