import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { adminRequest } from './adminApi'
import { AuthError, type Session } from './auth'
import { PageHeading } from './PageHeading'
import { NamespaceField, type Scope, type useScopes } from './ScopePanels'

type Group = { id: number; name: string }
type GroupDetail = Group & { namespaces: string[]; canManageMembers: boolean; members: string[] | null }
type Directory = { groups: Group[]; selected: GroupDetail | null }
type Section = 'namespaces' | 'members'
type Change = { section: Section; method: 'PUT' | 'DELETE'; value: string; group: Group; form?: HTMLFormElement }
type Notice = { kind: 'info' | 'error'; text: string }
type AccessProps = { session: Session; onSessionExpired: () => void; refreshScopes: () => void }

function RemovalList({ values, title, action, busy, remove }: {
  values: string[]; title: string; action: string; busy: boolean; remove: (value: string) => void
}) {
  const [confirm, setConfirm] = useState<string>()
  return <ul className="scope-list" aria-label={title}>
    {values.map(value => <li key={value}>
      <bdi>{value}</bdi>
      {confirm === value ? <div className="cluster-actions">
        <button type="button" disabled={busy} className="admin-button" onClick={() => { setConfirm(undefined); remove(value) }}>确认{action}</button>
        <button type="button" disabled={busy} className="admin-button" onClick={() => setConfirm(undefined)}>取消</button>
      </div> : <button type="button" disabled={busy} className="admin-button" aria-label={`${action} ${value}`}
        onClick={() => setConfirm(value)}>{action}</button>}
    </li>)}
  </ul>
}

function GroupEditor({ group, busy, change }: { group: GroupDetail; busy: boolean; change: (change: Change) => void }) {
  function add(event: FormEvent<HTMLFormElement>, section: Section) {
    event.preventDefault()
    const form = event.currentTarget
    const value = String(new FormData(form).get(section === 'members' ? 'username' : 'namespace') ?? '')
    change({ group, section, value, method: 'PUT', form })
  }
  return <>
    <section className="group-scopes" aria-labelledby="delegate-ns-title">
      <h3 id="delegate-ns-title">命名空间权限（{group.namespaces.length}）</h3>
      <p className="field-hint">组成员可在以下命名空间内查看和发布资源。</p>
      <form className="admin-form identity-member-form" aria-label="授予命名空间权限" method="post"
        onSubmit={event => add(event, 'namespaces')}>
        <NamespaceField disabled={busy} />
        <button className="admin-button primary" type="submit" disabled={busy}>授予权限</button>
      </form>
      {group.namespaces.length === 0 ? <p className="field-hint">该组在此集群还没有显式的命名空间授权。</p>
        : <RemovalList title="已授予的命名空间" action="收回" values={group.namespaces} busy={busy}
            remove={value => change({ group, section: 'namespaces', method: 'DELETE', value })} />}
    </section>
    <section className="group-scopes" aria-labelledby="delegate-members-title">
      <h3 id="delegate-members-title">组成员{group.canManageMembers && `（${group.members?.length ?? 0}）`}</h3>
      {group.canManageMembers && group.members ? <>
        <form className="admin-form identity-member-form" aria-label="添加组成员" method="post" onSubmit={event => add(event, 'members')}>
          <label className="admin-field">已有账号名
            <input name="username" required disabled={busy} autoCapitalize="none" spellCheck={false} autoComplete="off"
              pattern={'[^\\p{White_Space}\\p{Cc}]{1,64}'} placeholder="输入完整账号名" />
          </label>
          <button className="admin-button" type="submit" disabled={busy}>添加成员</button>
        </form>
        {group.members.length === 0 ? <p className="field-hint">该组尚无成员。</p>
          : <RemovalList title="当前组成员" action="移除" values={group.members} busy={busy}
              remove={value => change({ group, section: 'members', method: 'DELETE', value })} />}
      </> : <p className="field-hint">此组的成员由平台管理员维护。负责人可维护仅获本集群命名空间授权的组。</p>}
    </section>
  </>
}

function ClusterGroups({ cluster, owned, selectCluster, session, refreshScopes, onSessionExpired }: AccessProps & {
  cluster: Scope; owned: Scope[]; selectCluster: (id: number) => void
}) {
  const path = `/api/delegations/${cluster.clusterId}/groups`
  const [view, setView] = useState<Directory | null>(null)
  const [busy, setBusy] = useState(true)
  const [notice, setNotice] = useState<Notice>()
  const selected = useRef<number | undefined>(undefined)
  const pending = useRef<AbortController | null>(null)

  const load = useCallback(async (groupID?: number, change?: Change) => {
    if (pending.current) return
    const controller = new AbortController()
    const { signal } = controller
    pending.current = controller
    setBusy(true)
    setNotice(undefined)
    if (groupID !== undefined) {
      selected.current = groupID
      setView(old => old && { ...old, selected: null })
    }
    let outcome: Notice | undefined
    try {
      if (change) {
        const namespace = change.section === 'namespaces'
        try {
          await adminRequest<void>(`${path}/${change.group.id}/${change.section}`, {
            signal, csrfToken: session.csrfToken, method: change.method,
            body: namespace ? { namespace: change.value } : { username: change.value },
          })
          if (signal.aborted) return
          change.form?.reset()
          const granted = change.method === 'PUT'
          const msg = namespace ? (granted ? '已授予命名空间' : '已收回命名空间') : (granted ? '已添加成员' : '已移除成员')
          outcome = { kind: 'info', text: `「${change.group.name}」${msg}「${change.value}」。` }
        } catch (err) {
          if (signal.aborted || (err instanceof AuthError && err.status === 401)) throw err
          outcome = { kind: 'error', text: err instanceof AuthError ? err.message : '提交结果待核对，请查看最新列表。' }
          // 权限可能已收回，重新取得最新范围前撤下旧名册。
          setView(old => old && { ...old, selected: null })
        }
      }
      const { groups } = await adminRequest<{ groups: Group[] }>(path, { signal })
      const next = groups.find(group => group.id === selected.current) ?? groups[0]
      const detail = next ? await adminRequest<GroupDetail>(`${path}/${next.id}`, { signal }) : null
      if (signal.aborted) return
      selected.current = next?.id
      setView({ groups, selected: detail })
      setNotice(outcome)
    } catch (err) {
      if (signal.aborted) return
      setView(null)
      const reason = err instanceof AuthError ? err.message : '未能读取用户组，请重新加载。'
      setNotice({ kind: 'error', text: outcome ? `${outcome.text} ${reason}` : reason })
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
      if (err instanceof AuthError && err.status === 404) refreshScopes()
    } finally {
      if (pending.current === controller) {
        pending.current = null
        setBusy(false)
      }
    }
  }, [path, session.csrfToken, refreshScopes, onSessionExpired])

  useEffect(() => () => { pending.current?.abort(); pending.current = null }, [])
  useEffect(() => { void load() }, [load, session])

  return <>
    <div className="admin-toolbar">
      <h2>授权对象</h2>
      <button type="button" className="admin-button" disabled={busy} onClick={() => void load()}>刷新列表</button>
    </div>
    {busy && <p className="field-hint" role="status">正在更新用户组…</p>}
    {notice && <p className="admin-notice" data-kind={notice.kind} role={notice.kind === 'error' ? 'alert' : 'status'}>{notice.text}</p>}
    <div className="delegation-targets">
      <label className="admin-field">负责的集群
        <select value={cluster.clusterId} onChange={e => selectCluster(Number(e.target.value))}>
          {owned.map(s => <option key={s.clusterId} value={s.clusterId}>{s.clusterName} · #{s.clusterId}</option>)}
        </select>
      </label>
      {Boolean(view?.groups.length) && <label className="admin-field">当前用户组
        <select value={selected.current ?? ''} disabled={busy} onChange={e => void load(Number(e.target.value))}>
          {view?.groups.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}
        </select>
      </label>}
    </div>
    {view?.selected && <GroupEditor key={view.selected.id} group={view.selected} busy={busy} change={change => void load(undefined, change)} />}
    {view?.groups.length === 0 && <p className="field-hint">平台管理员创建用户组后即可分配命名空间。</p>}
  </>
}

export function DelegationPage({ owned, session, scopes, onSessionExpired }: {
  owned: Scope[]; session: Session; scopes: ReturnType<typeof useScopes>; onSessionExpired: () => void
}) {
  const [clusterID, setClusterID] = useState<number>()
  const cluster = owned.find(s => s.clusterId === clusterID) ?? owned[0]
  return <main>
    <PageHeading title="用户组授权" />
    <div className="container admin-page identity-admin">
      {cluster ? <section className="admin-panel"><ClusterGroups key={cluster.clusterId} cluster={cluster}
        owned={owned} selectCluster={setClusterID} session={session} refreshScopes={scopes.refresh} onSessionExpired={onSessionExpired} /></section>
      : <section className="admin-panel"><p role="status">{scopes.result?.error ||
        (scopes.result ? '当前账号需要取得整集群授权后才能使用此入口。' : '正在读取授权范围…')}</p>
        {scopes.result && <button type="button" className="admin-button" onClick={scopes.refresh}>刷新权限</button>}
      </section>}
    </div>
  </main>
}
