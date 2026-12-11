import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { AuthError, type Session } from './auth'
import { changeCluster, limits, readClusters, validateFields } from './clusterAdmin'
import type { Cluster, ClusterChange, ClusterFields, FieldErrors } from './clusterAdmin'
import { PageHeading } from './PageHeading'
import { KubeconfigImport } from './KubeconfigImport'
import './cluster-admin.css'

type PageProps = { session: Session; onSessionExpired: () => void }
type Editor = 'new' | 'import' | Cluster
type Notice = { kind: 'info' | 'error'; text: string }
type ListView = { phase: 'loading' } | { phase: 'error'; message: string } | { phase: 'ready'; rows: Cluster[] }
type FieldName = keyof ClusterFields

const labels = { name: '集群名称', endpoint: 'API 地址', token: '访问令牌', ca: 'CA 证书', clientCert: '客户端证书', clientKey: '客户端私钥' }
const loading: ListView = { phase: 'loading' }
const sessionMessage = '当前会话无法管理集群，请重新确认管理员身份。'

function ClusterField({ name, error, defaultValue, autoFocus }: {
  name: FieldName; error?: string; defaultValue?: string; autoFocus?: boolean
}) {
  const id = `cluster-${name}`
  // 多留一个字符以识别超长粘贴，避免将截断后的令牌或证书当作有效输入。
  const maxLength = (name === 'name' ? limits.name * 2 : limits[name]) + 1
  const props = {
    id, name, required: true, autoFocus, maxLength, defaultValue, autoCapitalize: 'none', spellCheck: false,
    autoComplete: name === 'token' ? 'new-password' : 'off',
    'aria-invalid': error ? true as const : undefined,
    'aria-describedby': error ? `${id}-error` : undefined,
  }
  const pem = name === 'ca' || name === 'clientCert' || name === 'clientKey'
  return (
    <div className="admin-field">
      <label htmlFor={id}>{labels[name]}{pem && '（PEM）'}</label>
      {pem
        ? <textarea {...props} className="cluster-ca" rows={3} placeholder={`粘贴完整的${labels[name]}`} />
        : <input {...props} type={name === 'token' ? 'password' : name === 'endpoint' ? 'url' : 'text'}
            placeholder={name === 'endpoint' ? 'https://' : undefined} />}
      {error && <p className="field-error" id={`${id}-error`} role="alert">{error}</p>}
    </div>
  )
}

function ClusterForm({ cluster, saving, onSubmit, onCancel }: {
  cluster: Cluster | null; saving: boolean; onSubmit: (change: ClusterChange) => void; onCancel: () => void
}) {
  const [errors, setErrors] = useState<FieldErrors>({})
  const [certificate, setCertificate] = useState(false)
  const connected = cluster?.status === 'connected'
  const title = cluster ? (connected ? '轮换凭据' : '修正并重试') : '接入集群'
  const submitLabel = cluster ? (connected ? '验证并轮换' : '重新提交验证') : '验证并接入'

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving) return
    const form = event.currentTarget
    const data = new FormData(form)
    const fields = {
      name: String(data.get('name') ?? '').trim(),
      endpoint: String(data.get('endpoint') ?? '').trim(),
      token: String(data.get('token') ?? ''),
      ca: String(data.get('ca') ?? ''),
      clientCert: String(data.get('clientCert') ?? ''),
      clientKey: String(data.get('clientKey') ?? ''),
    }
    const invalid = validateFields(fields, cluster, certificate)
    setErrors(invalid)
    const first = Object.keys(invalid)[0]
    if (first) {
      const control = form.elements.namedItem(first)
      if (control instanceof HTMLElement) control.focus()
      return
    }
    // 凭据仅用于本次请求，每次重试和轮换都重新输入。
    for (const name of ['token', 'ca', 'clientCert', 'clientKey']) {
      const control = form.elements.namedItem(name)
      if (control instanceof HTMLInputElement || control instanceof HTMLTextAreaElement) control.value = ''
    }
    onSubmit(cluster ? { kind: 'credentials', cluster, fields } : { kind: 'create', fields })
  }

  function clearFieldError(event: FormEvent<HTMLFormElement>) {
    const input = event.target
    if (input instanceof HTMLInputElement || input instanceof HTMLTextAreaElement) {
      const name = input.name as FieldName
      if (errors[name]) setErrors(previous => ({ ...previous, [name]: undefined }))
    }
  }

  return (
    <section className="admin-panel" aria-labelledby="cluster-form-title">
      <div className="admin-toolbar">
        <div>
          <h2 id="cluster-form-title">{title}{cluster && <> · <bdi>{cluster.name}</bdi></>}</h2>
          {connected && <code className="cluster-endpoint">{cluster.endpoint}</code>}
        </div>
      </div>
      <form className="admin-form" method="post" noValidate autoComplete="off" aria-labelledby="cluster-form-title"
        aria-busy={saving} onSubmit={submit} onInput={clearFieldError}>
        <fieldset className="cluster-fields" disabled={saving}>
          {!cluster && <ClusterField name="name" error={errors.name} autoFocus />}
          {!connected && <ClusterField name="endpoint" defaultValue={cluster?.endpoint}
            error={errors.endpoint} autoFocus={Boolean(cluster)} />}
          {cluster && <label className="admin-field">认证方式
            <select value={certificate ? 'certificate' : 'token'} onChange={e => { setCertificate(e.target.value === 'certificate'); setErrors({}) }}>
              <option value="token">访问令牌</option><option value="certificate">客户端证书与私钥</option>
            </select>
          </label>}
          {certificate ? <>
            <ClusterField name="clientCert" error={errors.clientCert} />
            <ClusterField name="clientKey" error={errors.clientKey} />
          </> : <ClusterField name="token" error={errors.token} autoFocus={connected} />}
          <ClusterField name="ca" error={errors.ca} />
        </fieldset>
        <div className="cluster-actions">
          <button className="admin-button primary" type="submit" disabled={saving}>
            {saving ? '正在验证…' : submitLabel}
          </button>
          <button className="admin-button" type="button" onClick={onCancel} disabled={saving}>取消</button>
        </div>
      </form>
    </section>
  )
}

function ClusterTable({ rows, locked, checking, edit, check }: {
  rows: Cluster[]; locked: boolean; checking: number | 'form' | null
  edit: (cluster: Cluster) => void; check: (cluster: Cluster) => void
}) {
  return (
    <table className="admin-table cluster-table" aria-labelledby="cluster-list-title">
      <thead><tr>
        <th scope="col">集群</th><th scope="col">接入状态</th><th scope="col">资源指标</th>
        <th scope="col">最近验证</th><th scope="col">操作</th>
      </tr></thead>
      <tbody>{rows.map(cluster => {
        const connected = cluster.status === 'connected'
        const detail = connected ? cluster.message.replace(/^集群已连接[，。]?/u, '') : cluster.message
        return (
          <tr key={cluster.id} aria-busy={checking === cluster.id}>
            <td data-label="集群"><div>
              <strong><bdi>{cluster.name}</bdi></strong>
              <code className="cluster-endpoint">{cluster.endpoint || '待补充 API 地址'}</code>
            </div></td>
            <td data-label="接入状态"><div>
              <span className={connected ? 'connected' : 'connected cluster-pending'}>{connected ? '已连接' : '待接入'}</span>
              {cluster.version && <code className="cluster-version">{cluster.version}</code>}
              {detail && (!connected || cluster.metricsVersion) && <p className="cluster-message">{detail}</p>}
            </div></td>
            <td data-label="资源指标"><div>
              {connected && cluster.metricsVersion ? <code>{cluster.metricsVersion}</code>
                : <span className="unavailable">{connected ? '指标不可用' : '待接入后检查'}</span>}
              {connected && !cluster.metricsVersion && detail && <p className="cluster-message">{detail}</p>}
            </div></td>
            <td data-label="最近验证">{cluster.checkedAt
              ? <time dateTime={cluster.checkedAt} title={cluster.checkedAt}>
                  {cluster.checkedAt.replace('T', ' ').replace(/(?:\.\d+)?(?:Z|\+00:00)$/, ' UTC')}
                </time>
              : <span className="unavailable">尚无记录</span>}</td>
            <td data-label="操作"><div className="cluster-actions">
              {connected && <button className="admin-button" type="button" disabled={locked}
                title="使用已保存的凭据验证连接和资源指标" onClick={() => check(cluster)}>
                {checking === cluster.id ? '正在验证…' : '验证连接'}
              </button>}
              <button className="admin-button" type="button" disabled={locked} onClick={() => edit(cluster)}>
                {connected ? '轮换凭据' : '修正并重试'}
              </button>
            </div></td>
          </tr>
        )
      })}</tbody>
    </table>
  )
}

function savedNotice(cluster: Cluster, change: ClusterChange): Notice {
  if (cluster.status === 'pending') {
    return { kind: 'error', text: `「${cluster.name}」已保存为待接入。请查看验证原因，修正后重试。` }
  }
  const rotated = change.kind === 'credentials' && change.cluster.status === 'connected'
  const result = rotated ? '凭据已轮换' : change.kind === 'check' ? '连接验证通过' : '已接入'
  return { kind: 'info', text: `「${cluster.name}」${result}。${cluster.metricsVersion ? '' : '资源指标暂不可用。'}` }
}

function verificationHint(message: string) {
  // 只显示本地提示，不把失败响应中的任意文本带入凭据表单。
  if (/证书|TLS/.test(message)) return '请核对 CA、证书有效期和 API 主机名。'
  if (message.includes('权限')) return '请检查接入凭据的 Kubernetes 资源访问权限。'
  if (/令牌|凭据/.test(message) && /未接受|未确认|Bearer/.test(message)) return '请核对令牌的身份和有效期。'
  if (/管理网段|解析 Kubernetes API 主机|超时|HTTPS 连接/.test(message)) return '请检查管理主机到 API 地址的网络连通性。'
  return ''
}

function ClusterWorkspace({ session, onSessionExpired }: PageProps) {
  const [list, setList] = useState<ListView>(loading)
  const [attempt, setAttempt] = useState(0)
  const [editor, setEditor] = useState<Editor | null>(null)
  const [working, setWorking] = useState<number | 'form' | null>(null)
  const [notice, setNotice] = useState<Notice | null>(null)
  const write = useRef<AbortController | null>(null)
  const listHeading = useRef<HTMLHeadingElement>(null)
  const expired = useRef(onSessionExpired)
  useEffect(() => { expired.current = onSessionExpired }, [onSessionExpired])

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    readClusters(signal).then(rows => {
      if (!signal.aborted) setList({ phase: 'ready', rows })
    }).catch((error: unknown) => {
      if (signal.aborted) return
      const status = error instanceof AuthError ? error.status : undefined
      if (status === 401 || status === 403) {
        setList({ phase: 'error', message: sessionMessage })
        setNotice(null)
        expired.current()
      } else {
        setList({ phase: 'error', message: '未能读取集群列表，请重试。' })
      }
    })
    return () => controller.abort()
  }, [attempt])

  useEffect(() => () => write.current?.abort(), [])

  function reload() {
    setList(loading)
    setAttempt(previous => previous + 1)
  }

  function openEditor(target: Editor) {
    setNotice(null)
    setEditor(target)
  }

  function closeEditor() {
    setEditor(null)
    listHeading.current?.focus({ preventScroll: true })
  }

  async function submit(change: ClusterChange) {
    if (write.current || list.phase !== 'ready') return
    const controller = new AbortController()
    write.current = controller
    setWorking(change.kind === 'check' ? change.cluster.id : 'form')
    setNotice(null)
    try {
      const saved = await changeCluster(change, session.csrfToken, controller.signal)
      if (controller.signal.aborted) return
      const rows = change.kind === 'create' ? [saved, ...list.rows]
        : list.rows.map(cluster => cluster.id === saved.id ? saved : cluster)
      setList({ phase: 'ready', rows })
      if (change.kind !== 'check') closeEditor()
      setNotice(savedNotice(saved, change))
    } catch (error) {
      if (controller.signal.aborted) return
      const status = error instanceof AuthError ? error.status : undefined
      if (status === 401 || status === 403) {
        setEditor(null)
        setList({ phase: 'error', message: sessionMessage })
        expired.current()
      } else if (status === 422 && error instanceof AuthError && change.kind !== 'create') {
        const text = change.kind === 'check'
          ? `「${change.cluster.name}」本次验证失败，列表仍显示上次成功登记的结果。`
          : `「${change.cluster.name}」新凭据验证失败，集群继续使用原凭据。`
        setNotice({ kind: 'error', text: text + verificationHint(error.message) })
      } else if (status === 400 || status === 413) {
        setNotice({ kind: 'error', text: '请核对 API 地址、认证资料及 CA 证书的格式和长度。' })
      } else {
        let text = '未能确认本次操作的结果，请核对最新列表后再操作。'
        if (status === 409 && error instanceof AuthError) {
          if (change.kind === 'create' || error.message.includes('已有登记')) text = '该 API 地址已登记，请在列表中查看已有集群。'
          else if (error.message.includes('身份已变化')) text = '目标集群的身份已变化，请核对 API 地址和证书。'
          else text = '集群记录已变更，请核对最新列表后再操作。'
        }
        if (status === 404) text = '集群记录已不存在，请核对最新列表。'
        closeEditor()
        setNotice({ kind: 'error', text })
        reload()
      }
    } finally {
      if (!controller.signal.aborted) {
        write.current = null
        setWorking(null)
      }
    }
  }

  const locked = editor !== null || working !== null || list.phase === 'loading'
  return (
    <div className="container admin-page cluster-admin">
      {notice && <p className="admin-notice notice" data-kind={notice.kind}
        role={notice.kind === 'error' ? 'alert' : 'status'}>{notice.text}</p>}
      {editor === 'import' && <KubeconfigImport csrfToken={session.csrfToken} onExpired={onSessionExpired}
        onSaved={saved => setList(previous => previous.phase === 'ready'
          ? { phase: 'ready', rows: [saved, ...previous.rows.filter(row => row.id !== saved.id)] } : previous)}
        onRetry={openEditor} onClose={() => { closeEditor(); reload() }} />}
      {editor !== null && editor !== 'import' && <ClusterForm key={editor === 'new' ? 'new' : editor.id} cluster={editor === 'new' ? null : editor} saving={working === 'form'}
        onSubmit={submit} onCancel={closeEditor} />}
      <section className="admin-panel" aria-labelledby="cluster-list-title">
        <div className="admin-toolbar">
          <div>
            <h2 id="cluster-list-title" tabIndex={-1} ref={listHeading}>集群列表</h2>
            <p className="field-hint">状态、指标和时间均来自最近一次已保存的验证。</p>
          </div>
          <div className="cluster-actions">
            <button className="admin-button" type="button" disabled={locked} onClick={() => { setNotice(null); reload() }}>
              {list.phase === 'error' ? '重试加载' : '刷新列表'}
            </button>
            <button className="admin-button" type="button" disabled={locked || list.phase !== 'ready'}
              onClick={() => openEditor('import')}>导入 kubeconfig</button>
            <button className="admin-button primary" type="button" disabled={locked || list.phase !== 'ready'}
              onClick={() => openEditor('new')}>接入集群</button>
          </div>
        </div>
        {list.phase === 'loading' && <p className="cluster-list-note" role="status">正在读取集群列表…</p>}
        {list.phase === 'error' && <p className="admin-notice notice" data-kind="error" role="alert">{list.message}</p>}
        {list.phase === 'ready' && (list.rows.length === 0
          ? <p className="cluster-list-note" role="status">暂无已登记的集群。</p>
          : <ClusterTable rows={list.rows} locked={locked} checking={working} edit={openEditor}
              check={cluster => void submit({ kind: 'check', cluster })} />)}
      </section>
    </div>
  )
}

export function ClusterAdminPage({ session, onSessionExpired }: PageProps) {
  return (
    <main>
      <PageHeading title="集群接入" />
      {session.user?.isAdmin
        ? <ClusterWorkspace key={session.csrfToken} session={session} onSessionExpired={onSessionExpired} />
        : <div className="container admin-page"><p className="admin-notice notice" data-kind="error" role="alert">
            请使用平台管理员账号访问集群接入。
          </p></div>}
    </main>
  )
}
