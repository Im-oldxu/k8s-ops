import { useState } from 'react'
import type { FormEvent } from 'react'
import type { AuthAction } from './auth'
import { PageHeading } from './PageHeading'
import { MyScopes, type useScopes } from './ScopePanels'
import type { useAccountSession } from './useAccountSession'

type AccountControls = ReturnType<typeof useAccountSession>
type FieldName = 'username' | 'password' | 'bootstrapToken'
type Errors = Partial<Record<FieldName, string>>

function Field({ name, label, autoComplete, hint, error }: {
  name: FieldName; label: string; autoComplete: string; hint?: string; error?: string
}) {
  const description = error || hint
  return (
    <div className="account-field">
      <label htmlFor={name}>{label}</label>
      <input id={name} name={name} type={name === 'username' ? 'text' : 'password'} required
        autoComplete={autoComplete} autoCapitalize="none" spellCheck={false}
        aria-invalid={error ? true : undefined} aria-describedby={description ? `${name}-help` : undefined} />
      {description && <p id={`${name}-help`} className={error ? 'field-error' : 'field-hint'}
        role={error ? 'alert' : undefined}>{description}</p>}
    </div>
  )
}

function AccountForm({ setup, working, submit }: { setup: boolean } & Pick<AccountControls, 'working' | 'submit'>) {
  const [errors, setErrors] = useState<Errors>({})

  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (working) return
    const form = event.currentTarget
    const data = new FormData(form)
    const username = String(data.get('username') ?? '')
    const password = String(data.get('password') ?? '')
    const bootstrapToken = String(data.get('bootstrapToken') ?? '')
    const invalid: Errors = {}
    if (!username) invalid.username = '请输入账号名。'
    else if (setup && ([...username].length > 64 || /[\p{White_Space}\p{Cc}]/u.test(username))) {
      invalid.username = '账号名须为 1～64 个字符，且不能包含空白或控制字符。'
    }
    if (!password) invalid.password = '请输入密码。'
    else if (setup) {
      const length = [...password].length
      if (length < 12 || length > 128) invalid.password = '新密码须为 12～128 个字符。'
    }
    if (setup && !bootstrapToken) invalid.bootstrapToken = '请输入初始化令牌。'
    setErrors(invalid)
    const first = Object.keys(invalid)[0]
    if (first) {
      const field = form.elements.namedItem(first)
      if (field instanceof HTMLInputElement) field.focus()
      return
    }
    const action: AuthAction = setup
      ? { type: 'bootstrap', username, password, bootstrapToken }
      : { type: 'login', username, password }
    submit(action)
  }

  function onInput(event: FormEvent<HTMLFormElement>) {
    if (event.target instanceof HTMLInputElement) {
      const field = event.target.name as FieldName
      if (errors[field]) setErrors(previous => ({ ...previous, [field]: undefined }))
    }
  }

  let submitText = setup ? '创建管理员账号' : '登录'
  if (working === 'write') submitText = setup ? '正在创建…' : '正在登录…'
  if (working === 'read') submitText = '正在核对登录状态…'
  return (
    <form method="post" noValidate onSubmit={onSubmit} onInput={onInput}
      aria-labelledby="page-title" aria-busy={working === 'write'}>
      <fieldset className="account-fields" disabled={working === 'write'}>
        <Field name="username" label="账号名" autoComplete="username" error={errors.username}
          hint={setup ? '1～64 个字符，不能包含空白或控制字符。' : undefined} />
        <Field name="password" label={setup ? '新密码' : '密码'} error={errors.password}
          autoComplete={setup ? 'new-password' : 'current-password'} hint={setup ? '12～128 个字符。' : undefined} />
        {setup && <Field name="bootstrapToken" label="初始化令牌" autoComplete="off" error={errors.bootstrapToken}
          hint="请输入部署时由运行环境文件提供的一次性令牌。" />}
      </fieldset>
      <button className="refresh account-action primary" type="submit" disabled={Boolean(working)}>{submitText}</button>
    </form>
  )
}

export function AccountPage({ view, working, refresh, submit, scopes }: AccountControls & { scopes: ReturnType<typeof useScopes> }) {
  const session = view.phase === 'ready' ? view.session : undefined
  const notice = view.phase === 'ready' ? view.notice : undefined
  let title = '本地账号'
  let summary = ''
  if (session?.user) {
    title = '当前账号'
    summary = '已登录'
  } else if (session?.setupRequired) {
    title = '创建首个管理员'
    summary = '此账号将拥有平台管理权限。'
  } else if (session) {
    title = '账号登录'
    summary = '使用本地账号访问 KubeAtlas。'
  }
  return (
    <main className="container account-page">
      <div className="details account-card">
        <PageHeading title={title} compact>
          {summary && <p className="summary" data-phase={session?.user ? 'ready' : undefined}>
            {session?.user && <span className="status-dot" aria-hidden="true" />}{summary}
          </p>}
        </PageHeading>
        <div className="account-body">
          {view.phase === 'loading' && <p role="status">正在读取登录状态…</p>}
          {view.phase === 'unavailable' && <>
            <p className="notice" data-kind="error" role="alert">{view.message}</p>
            <button className="refresh account-action" type="button" onClick={refresh}>重试</button>
          </>}
          {notice && <p className="notice" data-kind={notice.kind} role={notice.kind === 'error' ? 'alert' : 'status'}>
            {notice.text}
          </p>}
          {session?.user && <>
            <dl className="account-identity">
              <div><dt>账号名</dt><dd><bdi>{session.user.username}</bdi></dd></div>
              <div><dt>平台角色</dt><dd>{session.user.isAdmin ? '平台管理员' : '普通用户'}</dd></div>
            </dl>
            <MyScopes {...scopes} />
            <button className="refresh account-action" type="button" disabled={Boolean(working)}
              onClick={() => submit({ type: 'logout' })}>{working === 'write' ? '正在退出…' : '退出登录'}</button>
          </>}
          {session && !session.user && <AccountForm key={session.setupRequired ? 'setup' : 'login'}
            setup={session.setupRequired} working={working} submit={submit} />}
        </div>
      </div>
    </main>
  )
}
