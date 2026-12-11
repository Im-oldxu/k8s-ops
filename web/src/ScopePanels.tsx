import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import type { UserGroup } from './identityAdmin'

export type Scope = { clusterId: number; clusterName: string; wholeCluster: boolean; namespaces: string[] }
type Result = { clusters: Scope[]; error?: string }

export function useScopes(path: string | null, refreshKey: object | null, sessionKey = '') {
  const [snapshot, setSnapshot] = useState<{ path: string; sessionKey: string; result: Result }>()
  const [attempt, setAttempt] = useState(0)
  const refresh = useCallback(() => setAttempt(value => value + 1), [])
  useEffect(() => {
    if (!path) return
    const controller = new AbortController()
    adminRequest<Result>(path, { signal: controller.signal }).then(data => {
      if (!Array.isArray(data?.clusters)) throw new Error()
      if (!controller.signal.aborted) setSnapshot({ path, sessionKey, result: data })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setSnapshot({ path, sessionKey, result: {
        clusters: [], error: error instanceof AuthError ? error.message : '读取授权范围失败，请重试。',
      } })
    })
    return () => controller.abort()
  }, [path, refreshKey, attempt, sessionKey])
  const result = snapshot && snapshot.path === path && snapshot.sessionKey === sessionKey ? snapshot.result : undefined
  return { result, refresh }
}

export function MyScopes({ result, refresh }: ReturnType<typeof useScopes>) {
  return <section className="my-scopes" aria-labelledby="my-scopes-title">
    <div className="admin-toolbar">
      <h2 id="my-scopes-title">我的授权范围</h2>
      <button type="button" className="admin-button" disabled={!result} onClick={refresh}>刷新权限</button>
    </div>
    {!result && <p className="field-hint" role="status">正在读取授权范围…</p>}
    {result?.error && <p className="field-error" role="alert">{result.error}</p>}
    {result && !result.error && (result.clusters.length === 0
      ? <p className="field-hint">尚未通过用户组获得集群或命名空间授权。</p>
      : <ul className="scope-list">{result.clusters.map(scope =>
          <li key={scope.clusterId}><div><strong><bdi>{scope.clusterName}</bdi></strong> <small>#{scope.clusterId}</small>
            <p>{scope.wholeCluster ? '整集群' : scope.namespaces.join('、')}</p>
          </div><span className="scope-rights">查看与发布</span></li>)}</ul>)}
  </section>
}

export function NamespaceField({ disabled }: { disabled: boolean }) {
  return <label className="admin-field">命名空间名称
    <input name="namespace" required disabled={disabled} maxLength={63} pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?"
      autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="例如 orders-test" title="1～63 个小写字母、数字或连字符，首尾为字母或数字" />
  </label>
}

export function GroupScopes({ group, busy, csrfToken, submit }: {
  group: UserGroup; busy: boolean; csrfToken: string; submit: (change: (signal: AbortSignal) => Promise<string>) => void
}) {
  const path = `/api/groups/${group.id}/scopes`
  const { result, refresh } = useScopes(path, group)
  const [whole, setWhole] = useState(false)
  const [confirm, setConfirm] = useState<string | null>(null)

  function change(cluster: Scope, namespace: string, method: 'PUT' | 'DELETE') {
    submit(async signal => {
      await adminRequest<void>(`${path}/${cluster.clusterId}`, {
        method, csrfToken, signal, body: namespace ? { scope: 'namespace', namespace } : { scope: 'cluster' },
      })
      if (!signal.aborted) setConfirm(null)
      return `已${method === 'PUT' ? '授予' : '收回'}「${group.name}」对「${cluster.clusterName} / ${namespace || '整集群'}」的查看与发布权。`
    })
  }

  function add(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const cluster = result?.clusters.find(item => item.clusterId === Number(data.get('cluster')))
    if (cluster) change(cluster, whole ? '' : String(data.get('namespace')), 'PUT')
  }
  const grants = result?.clusters.flatMap(cluster =>
    (cluster.wholeCluster ? ['', ...cluster.namespaces] : cluster.namespaces).map(namespace => ({ cluster, namespace }))) ?? []
  return <section className="group-scopes" aria-labelledby="group-scopes-title">
    <h3 id="group-scopes-title">组授权范围</h3>
    <p className="field-hint">组成员可在授予的范围内查看和发布资源。</p>
    {!result && <p role="status">正在读取授权范围…</p>}
    {result?.error && <p className="field-error" role="alert">{result.error} <button type="button" className="admin-button" onClick={refresh}>重试</button></p>}
    {result && !result.error && (result.clusters.length === 0
      ? <p className="field-hint">接入一个集群后即可分配范围。</p>
      : <>
        <form className="admin-form scope-form" method="post" aria-label="授予组权限" onSubmit={add}>
          <label className="admin-field">目标集群
            <select name="cluster" required disabled={busy} defaultValue=""><option value="">选择已接入集群</option>
              {result.clusters.map(c => <option key={c.clusterId} value={c.clusterId}>{c.clusterName} · #{c.clusterId}</option>)}
            </select>
          </label>
          <label className="admin-field">授权范围
            <select value={whole ? 'cluster' : 'namespace'} disabled={busy} onChange={e => setWhole(e.target.value === 'cluster')}>
              <option value="namespace">指定命名空间</option><option value="cluster">整集群</option>
            </select>
          </label>
          {!whole && <NamespaceField disabled={busy} />}
          <button className="admin-button primary" type="submit" disabled={busy}>授予权限</button>
        </form>
        {grants.length === 0 ? <p className="field-hint">该组尚未获得资源权限。</p> :
          <ul className="scope-list" aria-label="已授予范围">{grants.map(({ cluster, namespace }) => {
            const key = `${cluster.clusterId}/${namespace}`
            const label = `${cluster.clusterName} / ${namespace || '整集群'}`
            return <li key={key}>
              <div><strong><bdi>{cluster.clusterName}</bdi></strong> <small>#{cluster.clusterId}</small>
                <p>{namespace || '整集群'}</p></div>
              {confirm === key ? <div className="cluster-actions">
                <button type="button" className="admin-button" disabled={busy} onClick={() => change(cluster, namespace, 'DELETE')}>确认收回</button>
                <button type="button" className="admin-button" disabled={busy} onClick={() => setConfirm(null)}>取消</button>
              </div> : <button type="button" className="admin-button" aria-label={`收回 ${label}`} disabled={busy}
                onClick={() => setConfirm(key)}>收回</button>}
            </li>
          })}</ul>}
      </>)}
  </section>
}
