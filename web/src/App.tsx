import { useEffect, useState, useSyncExternalStore } from 'react'
import type { ReactNode } from 'react'
import { AccountPage } from './AccountPage'
import { ClusterAdminPage } from './ClusterAdminPage'
import { IdentityAdminPage } from './IdentityAdminPage'
import { DelegationPage } from './DelegationPage'
import { OverviewPage } from './OverviewPage'
import { DiagnosticPage } from './Diagnostics'
import { ReleasePage, releaseRoutes } from './ReleasePage'
import { AlertsPage } from './InspectionAlerts'
import { SecretInspectionPage } from './SensitiveInspection'
import { useScopes } from './ScopePanels'
import { PageHeading } from './PageHeading'
import { Icon } from './Icon'
import { SiteLayout } from './SiteLayout'
import { readInitializedAt, StatusResponseError } from './status'
import { useAccountSession } from './useAccountSession'
import { ResourceConsole } from './ResourceConsole'
import { defaultResource, resourceHash, resourceKinds } from './ResourceCatalog'
import { isCreateKind } from './createManifest'

type Status =
  | { phase: 'loading' | 'error'; message: string }
  | { phase: 'ready'; initializedAt: string }

const loading: Status = { phase: 'loading', message: '正在读取平台状态…' }
const actionLabels = { loading: '读取中', error: '重试', ready: '刷新状态' }

type DetailProps = {
  icon: 'globe' | 'database' | 'clock'
  label: string
  children: ReactNode
}

function Detail({ icon, label, children }: DetailProps) {
  return (
    <div className={`detail-row row-${icon}`}>
      <dt><span className="icon-tile"><Icon name={icon} /></span>{label}</dt>
      <dd>{children}</dd>
    </div>
  )
}

function Timestamp({ value }: { value: string }) {
  const stamp = value.replace(/(?:Z|[+-]00:00)$/i, '').replace(/T/i, ' ')
  return <time dateTime={value}>{stamp} <span className="timezone">UTC</span></time>
}

function PlatformStatus() {
  const [status, setStatus] = useState<Status>(loading)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const request = new AbortController()
    const timeout = window.setTimeout(() => {
      request.abort()
      setStatus({ phase: 'error', message: '读取超时，请重试。' })
    }, 10_000)

    readInitializedAt(request.signal)
      .then((initializedAt) => {
        if (!request.signal.aborted) setStatus({ phase: 'ready', initializedAt })
      })
      .catch((error: unknown) => {
        if (request.signal.aborted) return
        const message = error instanceof StatusResponseError
          ? error.message
          : '无法连接状态服务，请检查网络后重试。'
        setStatus({ phase: 'error', message })
      })
      .finally(() => window.clearTimeout(timeout))

    return () => {
      window.clearTimeout(timeout)
      request.abort()
    }
  }, [attempt])

  function refresh() {
    setStatus(loading)
    setAttempt((previous) => previous + 1)
  }

  const pending = status.phase === 'loading'
  const placeholder = pending
    ? <span className="skeleton"><span className="sr-only">读取中</span></span>
    : <span className="unavailable">未确认</span>

  return (
    <main className="status-page">
      <PageHeading title="平台状态">
        <p className="summary" data-phase={status.phase} role="status" aria-atomic="true">
          <span className="status-dot" aria-hidden="true" />
          {status.phase === 'ready' ? '状态服务可用' : status.message}
        </p>
      </PageHeading>
      <div className="container status-content">
        <section className="details" aria-labelledby="details-title">
          <div className="details-head">
            <div>
              <h2 id="details-title">运行详情</h2>
              <code className="source">GET /api/status</code>
            </div>
            <button className="refresh" type="button" disabled={pending} onClick={refresh}>
              <Icon name="refresh" />{actionLabels[status.phase]}
            </button>
          </div>
          <dl aria-busy={pending}>
            <Detail icon="globe" label="访问协议">
              {status.phase === 'ready'
                ? <span className="protocol">{window.location.protocol.slice(0, -1).toUpperCase()}</span>
                : placeholder}
            </Detail>
            <Detail icon="database" label="数据存储">
              {status.phase === 'ready'
                ? <span className="connected">SQLite 已连接</span>
                : placeholder}
            </Detail>
            <Detail icon="clock" label="初始化时间">
              {status.phase === 'ready' ? <Timestamp value={status.initializedAt} /> : placeholder}
            </Detail>
          </dl>
        </section>
      </div>
    </main>
  )
}

function watchHash(listener: () => void) {
  window.addEventListener('hashchange', listener)
  return () => window.removeEventListener('hashchange', listener)
}

function singleCreateBookmark(hash: string) {
  const [route, search] = hash.split('?', 2)
  if (route !== '#release') return
  const params = new URLSearchParams(search)
  const kind = params.get('kind')
  if (params.get('mode') !== 'create' || !isCreateKind(kind) || params.has('name') || params.has('retry') ||
      params.has('rollback') || params.has('rollbackBatch')) return
  const id = Number(params.get('clusterId')) || 0
  if (params.has('clusterId') && (!Number.isSafeInteger(id) || id < 1)) return
  const path = resourceHash(kind, id, params.get('namespace') || '')
  const extras = new URLSearchParams({ create: '1' })
  if (params.get('section')) extras.set('section', params.get('section')!)
  return `${kind === 'Secret' ? path.replace('#resources?', '#secrets?') : path}&${extras}`
}

export function App() {
  const hash = useSyncExternalStore(watchHash, () => window.location.hash)
  const bookmark = singleCreateBookmark(hash)
  const page = bookmark ?? hash
  useEffect(() => { if (bookmark) window.location.replace(bookmark) }, [bookmark])
  const [route, query] = page.split('?', 2)
  const params = new URLSearchParams(query)
  const requestedCluster = Number(params.get('clusterId'))
  const selectedCluster = Number.isSafeInteger(requestedCluster) && requestedCluster > 0 ? requestedCluster : 0
  const account = useAccountSession(true)
  const session = account.view.phase === 'ready' ? account.view.session : null
  const admin = session?.user?.isAdmin ? session.user : null
  const statusPage = route === '#status'
  const scopes = useScopes(session?.user ? '/api/me/scopes' : null, session, session?.csrfToken)
  const owned = scopes.result?.clusters.filter(cluster => cluster.wholeCluster) ?? []
  const browse = !route || route === '#' || route === '#resources'
  const resource = resourceKinds.find(r => r.kind === (route === '#secrets' ? 'Secret' : params.get('kind'))) ?? defaultResource
  const namespace = params.get('namespace') ?? ''
  const openSection = params.get('create') === '1' ? params.get('section') ?? '' : undefined
  const [lastContext, setLastContext] = useState({ sessionKey: '', clusterId: 0, namespace: '' })
  const grants = scopes.result?.clusters
  const onObject = browse || route === '#secrets' || route === '#resource'
  const contextKey = session?.csrfToken ?? ''
  const previous = lastContext.sessionKey === contextKey ? lastContext : undefined
  const currentId = selectedCluster || previous?.clusterId || 0
  const scope = grants?.find(s => s.clusterId === currentId) ?? (selectedCluster ? undefined : grants?.[0])
  const scopeId = scope?.clusterId ?? 0
  const activeNS = onObject ? namespace : previous?.namespace ?? ''
  useEffect(() => {
    if (onObject && scopeId && contextKey) setLastContext({ sessionKey: contextKey, clusterId: scopeId, namespace })
  }, [onObject, scopeId, contextKey, namespace])
  let content = <AccountPage {...account} scopes={scopes} />
  if (statusPage) content = <PlatformStatus />
  else if (session?.user && browse && resource.kind !== 'Secret') {
    content = <ResourceConsole key={session.csrfToken} session={session} resource={resource} scope={scope} scopes={scopes} namespace={namespace}
      requestedId={selectedCluster} selectedName={params.get('name') ?? ''} selectedUID={params.get('uid') ?? ''} openSection={openSection}
      admin={Boolean(admin)} onSessionExpired={account.refresh} />
  } else if (session?.user && route === '#overview') {
    content = <OverviewPage key={session.csrfToken} admin={Boolean(admin)} onSessionExpired={account.refresh} filter={selectedCluster} search={query} />
  } else if (session?.user && route === '#resource') {
    content = <DiagnosticPage key={`${session.csrfToken}/${page}`} hash={page} session={session} onSessionExpired={account.refresh} />
  } else if (session?.user && (route === '#secrets' || (browse && resource.kind === 'Secret'))) {
    const initialCluster = selectedCluster || scopeId
    content = <SecretInspectionPage key={`${session.csrfToken}/${initialCluster}/${namespace}`} session={session} initialCluster={initialCluster}
      initialNamespace={namespace} openSection={openSection} scopeView={scopes} onSessionExpired={account.refresh} />
  } else if (session?.user && releaseRoutes.includes(route)) {
    content = <ReleasePage key={session.csrfToken} hash={page} scopes={scopes} csrfToken={session.csrfToken} onSessionExpired={account.refresh} />
  } else if (session?.user && route === '#alerts') {
    content = <AlertsPage key={session.csrfToken} session={session} onSessionExpired={account.refresh} clusterId={selectedCluster} />
  } else if (session && admin && route === '#clusters') {
    content = <ClusterAdminPage key={admin.id} session={session} onSessionExpired={account.refresh} />
  } else if (session && admin && route === '#accounts') {
    content = <IdentityAdminPage key={admin.id} session={session} onSessionExpired={account.refresh} />
  } else if (session?.user && route === '#accounts') {
    content = <DelegationPage key={session.csrfToken} owned={owned} session={session} scopes={scopes} onSessionExpired={account.refresh} />
  }
  return (
    <SiteLayout page={route} isAdmin={Boolean(admin)} isOwner={owned.length > 0} username={session?.user?.username}
      resource={resource} scope={scope} namespace={activeNS} sessionKey={session?.user ? session.csrfToken : ''}>
      {content}
    </SiteLayout>
  )
}
