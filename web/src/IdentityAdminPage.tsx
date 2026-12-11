import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { AuthError, type Session } from './auth'
import { PageHeading } from './PageHeading'
import { GroupScopes } from './ScopePanels'
import {
  changeMembership, createAccount, createGroup, disableManagedAccount, readIdentityDirectory,
  type IdentityDirectory, type ManagedAccount, type UserGroup,
} from './identityAdmin'
import './identity-admin.css'

type PageProps = { session: Session; onSessionExpired: () => void }
type Mutation = (signal: AbortSignal) => Promise<string>
type PanelProps = IdentityDirectory & { busy: boolean; csrfToken: string; submit: (change: Mutation) => void }
type Notice = { kind: 'info' | 'error'; text: string }

function AccountsPanel({ accounts, groups, busy, csrfToken, submit }: PanelProps) {
  const [creating, setCreating] = useState(false)
  const [confirmDisable, setConfirmDisable] = useState<number | null>(null)
  const enabledAdmins = accounts.filter(account => account.isAdmin && account.enabled).length
  const groupsByAccount = new Map<number, string[]>()
  for (const group of groups) {
    for (const id of group.memberIds) {
      const names = groupsByAccount.get(id)
      if (names) names.push(group.name)
      else groupsByAccount.set(id, [group.name])
    }
  }

  function addAccount(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const username = String(data.get('username') ?? '')
    const password = String(data.get('password') ?? '')
    submit(async signal => {
      const account = await createAccount(username, password, csrfToken, signal)
      if (!signal.aborted) setCreating(false)
      return `已创建普通账号「${account.username}」。`
    })
  }

  function disable(account: ManagedAccount) {
    submit(async signal => {
      await disableManagedAccount(account.id, csrfToken, signal)
      if (!signal.aborted) setConfirmDisable(null)
      return `已停用「${account.username}」，该账号的所有会话已撤销。`
    })
  }

  return (
    <section className="admin-panel" aria-labelledby="identity-accounts-heading">
      <div className="admin-toolbar">
        <h2 id="identity-accounts-heading">本地账号（{accounts.length}）</h2>
        <button type="button" className="admin-button" disabled={busy} aria-expanded={creating}
          onClick={() => setCreating(!creating)}>{creating ? '取消新建' : '新建账号'}</button>
      </div>
      {creating && <form className="admin-form" aria-label="新建普通账号" method="post" onSubmit={addAccount}>
        <label className="admin-field">账号名
          <input name="username" autoComplete="off" autoCapitalize="none" spellCheck={false} autoFocus required
            disabled={busy} pattern={'[^\\p{White_Space}\\p{Cc}]{1,64}'}
            title="1～64 个字符，不能含空白或控制字符" />
        </label>
        <label className="admin-field">初始密码
          <input type="password" name="password" autoComplete="new-password" required disabled={busy}
            pattern=".{12,128}" title="12～128 个字符" aria-describedby="identity-password-hint" />
          <span id="identity-password-hint" className="field-hint">12～128 个字符</span>
        </label>
        <button className="admin-button primary" disabled={busy} type="submit">创建普通账号</button>
      </form>}
      <div className="identity-table-scroll">
        <table className="admin-table" aria-labelledby="identity-accounts-heading">
          <thead><tr><th scope="col">账号名</th><th scope="col">平台角色</th><th scope="col">状态</th>
            <th scope="col">所属用户组</th><th scope="col">操作</th></tr></thead>
          <tbody>{accounts.map(account => <tr key={account.id}>
            <th scope="row"><bdi>{account.username}</bdi></th>
            <td data-label="平台角色">{account.isAdmin ? '平台管理员' : '普通用户'}</td>
            <td data-label="状态">{account.enabled ? '已启用' : '已停用'}</td>
            <td data-label="所属用户组">{groupsByAccount.has(account.id) ? <ul className="identity-group-names">
              {groupsByAccount.get(account.id)?.map(name => <li key={name}><bdi>{name}</bdi></li>)}
            </ul> : '尚未加入'}</td>
            <td data-label="操作">{account.enabled && (!account.isAdmin || enabledAdmins > 1)
              ? (confirmDisable === account.id ? <div className="identity-confirm">
                <span>停用后将撤销该账号的全部会话。</span>
                <button className="admin-button" type="button" disabled={busy} onClick={() => disable(account)}>确认停用</button>
                <button className="admin-button" type="button" disabled={busy} onClick={() => setConfirmDisable(null)}>取消</button>
              </div> : <button className="admin-button" type="button" disabled={busy}
                aria-label={`停用 ${account.username}`} onClick={() => setConfirmDisable(account.id)}>停用</button>)
              : <span className="field-hint">{account.enabled ? '唯一启用的管理员' : '—'}</span>}
            </td>
          </tr>)}</tbody>
        </table>
      </div>
    </section>
  )
}

function Members({ group, accounts, busy, csrfToken, submit }: Pick<PanelProps, 'accounts' | 'busy' | 'csrfToken' | 'submit'>
  & { group: UserGroup }) {
  const memberIDs = new Set(group.memberIds)
  const members = accounts.filter(account => memberIDs.has(account.id))
  const available = accounts.filter(account => !memberIDs.has(account.id))

  function change(accountID: number, method: 'PUT' | 'DELETE') {
    const account = accounts.find(item => item.id === accountID)
    if (!account) return
    submit(async signal => {
      await changeMembership(group.id, accountID, method, csrfToken, signal)
      return method === 'PUT' ? `已将「${account.username}」加入「${group.name}」。`
        : `已将「${account.username}」移出「${group.name}」。`
    })
  }

  return <>
    <h3 id="identity-members-heading">组成员（{members.length}）</h3>
    {available.length > 0 && <form className="admin-form identity-member-form" method="post"
      aria-label="添加组成员" onSubmit={event => {
        event.preventDefault()
        change(Number(new FormData(event.currentTarget).get('accountID')), 'PUT')
      }}>
      <label className="admin-field">待添加账号
        <select name="accountID" required defaultValue="" disabled={busy}>
          <option value="">选择账号</option>
          {available.map(account => <option key={account.id} value={account.id}>
            {account.username}{account.enabled ? '' : '（已停用）'}
          </option>)}
        </select>
      </label>
      <button type="submit" className="admin-button" disabled={busy}>添加成员</button>
    </form>}
    {members.length === 0 ? <p className="field-hint">这个用户组还没有成员。</p>
      : <div className="identity-table-scroll"><table className="admin-table" aria-labelledby="identity-members-heading">
        <thead><tr><th scope="col">账号名</th><th scope="col">账号状态</th><th scope="col">操作</th></tr></thead>
        <tbody>{members.map(account => <tr key={account.id}>
          <th scope="row"><bdi>{account.username}</bdi></th><td data-label="账号状态">{account.enabled ? '已启用' : '已停用'}</td>
          <td data-label="操作"><button type="button" className="admin-button" disabled={busy}
            aria-label={`移除 ${account.username}`} onClick={() => change(account.id, 'DELETE')}>移除</button></td>
        </tr>)}</tbody>
      </table></div>}
  </>
}

function GroupsPanel({ groups, ...panel }: PanelProps) {
  const [creating, setCreating] = useState(false)
  const [selectedID, setSelectedID] = useState<number>()
  const selected = groups.find(group => group.id === selectedID) ?? groups[0]

  function addGroup(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const input = event.currentTarget.elements.namedItem('name') as HTMLInputElement
    const name = input.value.trim()
    if (!name || [...name].length > 64 || /\p{Cc}/u.test(input.value)) {
      input.setCustomValidity('组名须为 1～64 个字符，不能含控制字符。')
      input.reportValidity()
      return
    }
    panel.submit(async signal => {
      const group = await createGroup(name, panel.csrfToken, signal)
      if (!signal.aborted) {
        setCreating(false)
        setSelectedID(group.id)
      }
      return `已创建用户组「${group.name}」。`
    })
  }

  return (
    <section className="admin-panel" aria-labelledby="identity-groups-heading">
      <div className="admin-toolbar">
        <h2 id="identity-groups-heading">用户组（{groups.length}）</h2>
        <button type="button" className="admin-button" disabled={panel.busy} aria-expanded={creating}
          onClick={() => setCreating(!creating)}>{creating ? '取消新建' : '新建用户组'}</button>
      </div>
      {creating && <form className="admin-form" aria-label="新建用户组" method="post" onSubmit={addGroup}>
        <label className="admin-field">组名
          <input name="name" required autoFocus disabled={panel.busy} autoComplete="off"
            onInput={event => event.currentTarget.setCustomValidity('')} />
        </label>
        <button type="submit" className="admin-button primary" disabled={panel.busy}>创建用户组</button>
      </form>}
      {selected ? <>
        <label className="admin-field">当前用户组
          <select value={selected.id} disabled={panel.busy} onChange={event => setSelectedID(Number(event.target.value))}>
            {groups.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}
          </select>
        </label>
        <GroupScopes key={`scope-${selected.id}`} group={selected} {...panel} />
        <Members key={selected.id} group={selected} {...panel} />
      </> : <p className="field-hint">尚无用户组。创建用户组后可以添加已有账号。</p>}
    </section>
  )
}

function DirectoryView({ csrfToken, onSessionExpired }: Pick<PageProps, 'onSessionExpired'> & { csrfToken: string }) {
  const [tab, setTab] = useState<'accounts' | 'groups'>('accounts')
  const [directory, setDirectory] = useState<IdentityDirectory | null>(null)
  const [busy, setBusy] = useState(true)
  const [notice, setNotice] = useState<Notice>()
  const pending = useRef<AbortController | null>(null)
  const expired = useRef(onSessionExpired)
  useEffect(() => { expired.current = onSessionExpired }, [onSessionExpired])

  const run = useCallback(async (change?: Mutation) => {
    if (pending.current) return
    const controller = new AbortController()
    const { signal } = controller
    pending.current = controller
    setBusy(true)
    setNotice(undefined)
    let result: Notice | undefined
    try {
      if (change) {
        try {
          result = { kind: 'info', text: await change(signal) }
        } catch (error) {
          if (signal.aborted || (error instanceof AuthError && error.status === 401)) throw error
          result = { kind: 'error', text: error instanceof AuthError ? error.message : '无法确认操作结果，请核对列表。' }
        }
      }
      if (signal.aborted) return
      const data = await readIdentityDirectory(signal)
      if (!signal.aborted) {
        setDirectory(data)
        setNotice(result)
      }
    } catch (error) {
      if (signal.aborted) return
      setDirectory(null)
      if (error instanceof AuthError && error.status === 401) {
        setNotice({ kind: 'error', text: '会话已失效，请重新登录。' })
        expired.current()
      } else {
        const text = error instanceof AuthError ? error.message : '无法读取账号与用户组，请重试。'
        setNotice({ kind: 'error', text: result ? `${result.text} ${text}` : text })
      }
    } finally {
      if (pending.current === controller) {
        pending.current = null
        setBusy(false)
      }
    }
  }, [])

  useEffect(() => {
    void run()
    return () => {
      pending.current?.abort()
      pending.current = null
    }
  }, [run])

  function selectTab(next: 'accounts' | 'groups') {
    setTab(next)
    setNotice(undefined)
  }

  return <>
    <div className="admin-toolbar">
      <div className="identity-tabs" role="group" aria-label="管理视图">
        <button type="button" className={tab === 'accounts' ? 'admin-button primary' : 'admin-button'} aria-pressed={tab === 'accounts'} disabled={busy}
          onClick={() => selectTab('accounts')}>账号</button>
        <button type="button" className={tab === 'groups' ? 'admin-button primary' : 'admin-button'} aria-pressed={tab === 'groups'} disabled={busy}
          onClick={() => selectTab('groups')}>用户组</button>
      </div>
      <button type="button" className="admin-button" disabled={busy} onClick={() => void run()}>刷新列表</button>
    </div>
    {busy && <p className="admin-notice" role="status">{directory ? '正在更新列表…' : '正在读取账号与用户组…'}</p>}
    {notice && <p className="admin-notice" data-kind={notice.kind}
      role={notice.kind === 'error' ? 'alert' : 'status'}>{notice.text}</p>}
    {directory && (tab === 'accounts'
      ? <AccountsPanel {...directory} busy={busy} csrfToken={csrfToken} submit={run} />
      : <GroupsPanel {...directory} busy={busy} csrfToken={csrfToken} submit={run} />)}
  </>
}

export function IdentityAdminPage({ session, onSessionExpired }: PageProps) {
  return (
    <main>
      <PageHeading title="账号与用户组" />
      <div className="container admin-page identity-admin">
        {session.user?.isAdmin
          ? <DirectoryView key={session.csrfToken} csrfToken={session.csrfToken} onSessionExpired={onSessionExpired} />
          : <p className="admin-notice" data-kind="error" role="alert">请使用平台管理员账号访问此页。</p>}
      </div>
    </main>
  )
}
