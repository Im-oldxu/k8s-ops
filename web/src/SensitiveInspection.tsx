import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import { PageHeading } from './PageHeading'
import type { useScopes } from './ScopePanels'
import { ResourceCreateAction } from './ResourceCreateDialog'
import { objectPath, sensitiveFetch, useSensitiveRead, type InspectionSession } from './SensitiveInspectionRequest'
import './SensitiveInspection.css'

export { ContainerLogs } from './SensitiveInspectionLogs'

type Revealed = { key: string; text: string; binary: boolean }

function displayValue(key: string, bytes: Uint8Array): Revealed {
  try {
    const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
    if (!/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(text)) return { key, text, binary: false }
  } catch { /* 二进制值保留原始字节，以 Base64 展示。 */ }
  let binary = ''
  for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return { key, text: btoa(binary), binary: true }
}

type SecretPageProps = InspectionSession & { initialCluster?: number; initialNamespace?: string; scopeView: ReturnType<typeof useScopes>; openSection?: string }
export function SecretInspectionPage(props: SecretPageProps) {
  return <SecretPage key={props.session.csrfToken} {...props} />
}

function SecretPage({ session, onSessionExpired, initialCluster, initialNamespace, scopeView, openSection }: SecretPageProps) {
  const scopes = scopeView.result?.clusters
  const scopeError = scopeView.result?.error
  const [clusterId, setClusterId] = useState(initialCluster ?? 0)
  const [namespace, setNamespace] = useState(initialNamespace ?? '')
  const [name, setName] = useState('')
  const [keys, setKeys] = useState<string[]>()
  const [revealed, setRevealed] = useState<Revealed>()
  const [problem, setProblem] = useState('')
  const clear = useCallback(() => { setRevealed(undefined); setProblem('') }, [])
  const read = useSensitiveRead(clear)
  const scope = scopes?.find(item => item.clusterId === clusterId)
  const allowed = Boolean(scope && (!namespace || scope.wholeCluster || scope.namespaces.includes(namespace)))
  const path = objectPath(clusterId, namespace, 'secrets', name)

  useEffect(() => {
    const refresh = () => { if (!document.hidden) scopeView.refresh() }
    const timer = window.setInterval(refresh, 15000)
    window.addEventListener('focus', refresh)
    return () => { window.clearInterval(timer); window.removeEventListener('focus', refresh) }
  }, [scopeView.refresh])
  const resetRead = read.reset
  useEffect(() => { if (!allowed) { resetRead(); setKeys(undefined) } }, [allowed, resetRead])

  useEffect(() => {
    if (!revealed) return
    const timer = window.setTimeout(() => setRevealed(undefined), 30_000)
    return () => window.clearTimeout(timer)
  }, [revealed])

  function changeTarget() {
    read.reset()
    setKeys(undefined)
  }
  function fail(err: unknown) {
    setProblem(err instanceof AuthError ? err.message : '读取未完成，请重试。')
    if (err instanceof AuthError && [401, 403, 404].includes(err.status ?? 0)) setKeys(undefined)
    if (err instanceof AuthError && err.status === 401) onSessionExpired()
  }
  async function lookup(event: FormEvent) {
    event.preventDefault()
    const controller = read.begin()
    setKeys(undefined)
    try {
      const result = await adminRequest<{ keys: string[] }>(path, { signal: controller.signal })
      if (!Array.isArray(result?.keys) || !result.keys.every(key => typeof key === 'string')) throw new Error()
      if (!controller.signal.aborted) setKeys(result.keys)
    } catch (err) {
      if (!controller.signal.aborted) fail(err)
    } finally { read.finish(controller) }
  }
  async function reveal(key: string) {
    const controller = read.begin()
    try {
      const response = await sensitiveFetch(`${path}/reveal`, controller.signal, 'application/octet-stream', { key, csrf: session.csrfToken })
      const bytes = new Uint8Array(await response.arrayBuffer())
      try {
        if (!controller.signal.aborted) setRevealed(displayValue(key, bytes))
      } finally { bytes.fill(0) }
    } catch (err) {
      if (!controller.signal.aborted) fail(err)
    } finally { read.finish(controller) }
  }

  return <main>
    <PageHeading title="Secret 查看"><p className="summary">按已知名称查看 Secret，逐键读取当前值。</p></PageHeading>
    <div className="container admin-page sensitive-page">
      {allowed && scope && <div className="release-actions release-nav"><ResourceCreateAction key={JSON.stringify([scope, namespace])}
        kind="Secret" scope={scope} namespace={namespace} namespaces={scope.namespaces} openSection={openSection}
        csrfToken={session.csrfToken} onSessionExpired={onSessionExpired} onOpen={read.reset} onCreated={resource => {
          if (namespace === resource.namespace && (!name || name === resource.name)) {
            changeTarget(); setName(resource.name)
          }
        }} /></div>}
      <section className="admin-panel sensitive-panel" aria-label="选择 Secret">
        <h2>选择 Secret</h2>
        {scopeError ? <p className="field-error" role="alert">{scopeError} <button type="button" className="admin-button"
          onClick={scopeView.refresh}>重试</button></p>
          : !scopes ? <p className="field-hint" role="status">正在读取授权集群…</p>
            : !scopes.length ? <p className="field-hint">当前账号尚未获得集群或命名空间授权。</p>
              : <form method="post" autoComplete="off" className="sensitive-controls" onSubmit={lookup}>
                <label className="admin-field">集群<select aria-label="集群" required value={clusterId || ''} onChange={e => {
                  changeTarget(); setClusterId(Number(e.target.value)); setNamespace(''); setName('')
                }}>
                  <option value="">选择授权集群</option>{scopes.map(c => <option key={c.clusterId} value={c.clusterId}>{c.clusterName} · #{c.clusterId}</option>)}
                </select></label>
                <label className="admin-field">命名空间{scope?.wholeCluster
                  ? <input required maxLength={63} value={namespace} autoCapitalize="none" spellCheck={false}
                      onChange={e => { changeTarget(); setNamespace(e.target.value) }} />
                  : <select aria-label="命名空间" required disabled={!scope} value={namespace} onChange={e => { changeTarget(); setNamespace(e.target.value) }}>
                      <option value="">选择命名空间</option>{scope?.namespaces.map(ns => <option key={ns}>{ns}</option>)}
                    </select>}</label>
                <label className="admin-field">Secret 名称<input required maxLength={253} disabled={!scope} value={name}
                  autoCapitalize="none" spellCheck={false} onChange={e => { changeTarget(); setName(e.target.value) }} /></label>
                <button type="submit" className="admin-button primary" disabled={read.busy || !allowed || !namespace || !name}>查看键名</button>
              </form>}
      </section>
      {read.busy && <p className="field-hint" role="status">正在从集群读取… <button type="button" className="admin-button" onClick={read.reset}>取消读取</button></p>}
      {problem && <p className="field-error" role="alert">{problem}</p>}
      {keys && allowed && <section className="admin-panel sensitive-panel" aria-label="Secret 键名">
        <h2><bdi>{name}</bdi> 的键</h2>
        <p className="field-hint"><bdi>{scope?.clusterName}</bdi> / <bdi>{namespace}</bdi></p>
        {keys.length === 0 ? <p className="field-hint">此 Secret 当前没有数据键。</p>
          : <ul className="sensitive-keys">{keys.map(key => <li key={key}>
            <div className="sensitive-key-row"><code><bdi>{key}</bdi></code>
              {revealed?.key === key ? <button type="button" className="admin-button" onClick={read.reset}>遮盖值</button>
                : <button type="button" className="admin-button" disabled={read.busy}
                  aria-label={`查看 ${key} 的当前值`} onClick={() => void reveal(key)}>查看当前值</button>}
            </div>
            {revealed?.key === key
              ? <><small className="field-hint">{revealed.binary ? '二进制值 · Base64' : '文本值'} · 30 秒后遮盖</small>
                  <pre className="sensitive-output" tabIndex={0} dir="auto">{revealed.text || '（空值）'}</pre></>
              : <span className="sensitive-mask" aria-label="值已遮盖">••••••</span>}
          </li>)}</ul>}
      </section>}
    </div>
  </main>
}
