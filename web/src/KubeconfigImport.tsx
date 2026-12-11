import { useEffect, useRef, useState, type FormEvent } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import { isCluster, type Cluster } from './clusterAdmin'

type ContextRow = { index: number; name: string; endpoint: string; authType: string; message: string }
type ImportResult = { text: string; cluster?: Cluster }
type Props = { csrfToken: string; onSaved: (row: Cluster) => void; onRetry: (row: Cluster) => void; onClose: () => void; onExpired: () => void }
const maxBytes = 1024 * 1024
const base = '/api/clusters/import'

export function KubeconfigImport({ csrfToken, onSaved, onRetry, onClose, onExpired }: Props) {
  const [mode, setMode] = useState<'paste' | 'file'>('paste')
  const [rows, setRows] = useState<ContextRow[]>([])
  const [selected, setSelected] = useState<number[]>([])
  const [outcomes, setOutcomes] = useState<Record<number, ImportResult>>({})
  const [phase, setPhase] = useState<'input' | 'reading' | 'preview' | 'importing' | 'done'>('input')
  const [error, setError] = useState('')
  const source = useRef('')
  const active = useRef<AbortController | null>(null)
  const busy = phase === 'reading' || phase === 'importing'
  useEffect(() => () => { active.current?.abort(); source.current = '' }, [])

  function handleError(err: unknown) {
    if (err instanceof AuthError && (err.status === 401 || err.status === 403)) {
      source.current = ''
      onExpired()
      return true
    }
    return false
  }

  async function preview(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (active.current) return
    const form = event.currentTarget
    const input = new FormData(form)
    const controller = new AbortController()
    active.current = controller
    setPhase('reading')
    setError('')
    try {
      let text: string
      if (mode === 'file') {
        const file = input.get('file')
        if (!(file instanceof File) || !file.size) throw new AuthError('请选择 kubeconfig 文件。')
        if (file.size > maxBytes) throw new AuthError('kubeconfig 文件最大为 1 MiB。')
        text = await file.text()
      } else {
        text = String(input.get('source') ?? '')
        if (new TextEncoder().encode(text).length > maxBytes) throw new AuthError('kubeconfig 内容最大为 1 MiB。')
      }
      if (controller.signal.aborted) return
      const data = await adminRequest<{ contexts: ContextRow[] }>(`${base}/preview`, {
        method: 'POST', body: { kubeconfig: text }, csrfToken, signal: controller.signal,
      })
      if (controller.signal.aborted) return
      if (!Array.isArray(data?.contexts) || !data.contexts.length) throw new AuthError('未找到可预览的上下文。')
      source.current = text
      form.reset()
      setRows(data.contexts)
      setPhase('preview')
    } catch (err) {
      if (controller.signal.aborted) return
      handleError(err)
      setError(err instanceof AuthError ? err.message : '读取失败，请重新预览。')
      setPhase('input')
    } finally {
      if (active.current === controller) active.current = null
    }
  }

  async function importSelected() {
    if (active.current || !selected.length || phase !== 'preview') return
    const controller = new AbortController()
    active.current = controller
    setPhase('importing')
    const update = (index: number, result: ImportResult) =>
      setOutcomes(previous => ({ ...previous, [index]: result }))
    try {
      for (const row of rows.filter(item => selected.includes(item.index))) {
        update(row.index, { text: '正在验证…' })
        try {
          const saved = await adminRequest<Cluster>(`${base}/context`, {
            method: 'POST', csrfToken, signal: controller.signal,
            body: { kubeconfig: source.current, index: row.index, requestId: crypto.randomUUID() },
          })
          if (controller.signal.aborted) return
          if (!isCluster(saved)) throw new AuthError('请刷新集群列表核对结果。')
          onSaved(saved)
          update(row.index, { text: saved.status === 'connected' ? '已接入' : `待接入 · ${saved.message}`, cluster: saved })
        } catch (err) {
          if (controller.signal.aborted) return
          update(row.index, { text: err instanceof AuthError ? err.message : '结果待核对，请刷新集群列表。' })
          if (handleError(err)) {
            setError('当前会话无法继续导入，其余项尚未提交。')
            break
          }
        }
      }
    } finally {
      source.current = ''
      active.current = null
      if (!controller.signal.aborted) setPhase('done')
    }
  }

  return <section className="admin-panel kube-import" aria-labelledby="import-title">
    <div className="admin-toolbar"><h2 id="import-title">导入 kubeconfig</h2>
      <button type="button" className="admin-button" disabled={busy} onClick={onClose}>
        {phase === 'done' ? '返回集群列表' : '取消'}</button>
    </div>
    {error && <p className="admin-notice notice" data-kind="error" role="alert">{error}</p>}
    {phase === 'input' || phase === 'reading' ? <form className="admin-form" onSubmit={preview} method="post" autoComplete="off">
      <div className="cluster-actions" role="group" aria-label="配置来源">
        {(['paste', 'file'] as const).map(m => <button key={m} type="button" className="admin-button"
          aria-pressed={mode === m} disabled={busy} onClick={() => { setMode(m); setError('') }}>
          {m === 'paste' ? '粘贴内容' : '上传文件'}</button>)}
      </div>
      {mode === 'file' ? <label className="admin-field">kubeconfig 文件
        <input type="file" name="file" required disabled={busy} /></label>
        : <label className="admin-field">kubeconfig 内容
          <textarea className="config-source" name="source" rows={4} maxLength={maxBytes + 1}
            required disabled={busy} autoCapitalize="none" spellCheck={false} placeholder="粘贴 YAML 或 JSON 配置" /></label>}
      <p className="field-hint">最大 1 MiB。预览后可勾选需要接入的上下文。</p>
      <div><button type="submit" disabled={busy} className="admin-button primary">
        {busy ? '正在读取…' : '预览上下文'}</button></div>
    </form> : <>
      <div className="admin-toolbar import-summary">
        <h3>{phase === 'preview' ? '选择上下文' : '导入结果'}</h3>
        {phase === 'preview' && <label className="import-choice"><input type="checkbox"
          checked={selected.length === rows.length} onChange={e => setSelected(e.target.checked ? rows.map(r => r.index) : [])} />全选</label>}
      </div>
      <ul className="import-contexts">
        {(phase === 'preview' ? rows : rows.filter(row => selected.includes(row.index))).map(row => {
          const result = outcomes[row.index]
          const pending = result?.cluster?.status === 'pending' ? result.cluster : undefined
          return <li key={row.index}><div>
            {phase === 'preview' ? <label className="import-choice"><input type="checkbox" checked={selected.includes(row.index)}
              onChange={e => setSelected(previous => e.target.checked ? [...previous, row.index] : previous.filter(i => i !== row.index))} />
              <strong><bdi>{row.name}</bdi></strong></label> : <strong><bdi>{row.name}</bdi></strong>}
            <code className="cluster-endpoint">{row.endpoint || '待补充 API 地址'}</code>
            {phase === 'preview' && row.message && <p className="field-hint">需修正 · {row.message}</p>}
          </div><div className="import-outcome">
            {phase === 'preview' ? <span className="field-hint">{row.authType === 'token' ? '访问令牌' : row.authType === 'certificate' ? '客户端证书' : '待补充'}</span>
              : <span role="status">{result?.text || '尚未提交'}</span>}
            {phase === 'done' && pending && <button type="button" className="admin-button" onClick={() => onRetry(pending)}>修正并重试</button>}
          </div></li>
        })}
      </ul>
      {phase === 'preview' && <button className="admin-button primary" type="button" disabled={!selected.length}
        onClick={() => void importSelected()}>导入所选（{selected.length}）</button>}
    </>}
  </section>
}
