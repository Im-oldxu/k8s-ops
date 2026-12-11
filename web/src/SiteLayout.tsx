import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import brandMark from './assets/kubeatlas.svg'
import { Icon } from './Icon'
import { useAlertNotice } from './useAlertNotice'
import { clusterScoped, resourceGroups, resourceHash, type ResourceType } from './ResourceCatalog'
import type { Scope } from './ScopePanels'

const compactScreen = window.matchMedia('(max-width: 56rem)')
function watchWidth(notify: () => void) {
  compactScreen.addEventListener('change', notify)
  return () => compactScreen.removeEventListener('change', notify)
}

function Brand() {
  return <div className="brand"><img src={brandMark} alt="" /><span>KubeAtlas<small>Kubernetes 控制台</small></span></div>
}

function MobileNavigation({ children, alerts }: { children: ReactNode; alerts: number }) {
  const drawer = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)

  return <>
    <header className="mobile-brand-bar">
      <button type="button" className="nav-toggle" aria-label="打开导航菜单"
        aria-haspopup="dialog" aria-controls="navigation-drawer" aria-expanded={open} aria-describedby={alerts ? 'nav-alert-count' : undefined}
        onClick={() => { drawer.current?.showModal(); setOpen(true) }}>
        <Icon name="menu" />
        {alerts > 0 && <span className="nav-alert-dot" aria-hidden="true" />}
      </button>
      <Brand />
    </header>
    <dialog ref={drawer} id="navigation-drawer" className="navigation-drawer" aria-label="导航菜单"
      onClose={() => setOpen(false)}
      onClick={event => {
        const target = event.target
        if (target === event.currentTarget || (target instanceof Element && target.closest('a[href]'))) {
          drawer.current?.close()
        }
      }}>
      <div className="sidebar-panel">
        <div className="sidebar-heading">
          <Brand />
          <button type="button" className="nav-toggle" aria-label="关闭导航菜单" onClick={() => drawer.current?.close()}>
            <Icon name="close" />
          </button>
        </div>
        {children}
      </div>
    </dialog>
  </>
}

const tools = [
  { href: '#overview', label: '巡检总览', icon: 'overview', adminOnly: false },
  { href: '#alerts', label: '告警中心', icon: 'warning', adminOnly: false },
  { href: '#release', label: '发布应用', icon: 'release', adminOnly: false },
  { href: '#releases', label: '发布记录', icon: 'clock', adminOnly: false },
  { href: '#clusters', label: '集群管理', icon: 'clusters', adminOnly: true },
  { href: '#accounts', label: '账号与用户组', icon: 'groups', adminOnly: true },
  { href: '#status', label: '平台状态', icon: 'activity', adminOnly: false },
  { href: '#account', label: '我的账号', icon: 'account', adminOnly: false },
] as const

export function SiteLayout({ page, isAdmin, isOwner, sessionKey, username, resource, scope, namespace, children }: {
  page: string; isAdmin: boolean; isOwner: boolean; sessionKey: string; username?: string; resource: ResourceType
  scope?: Scope; namespace: string; children: ReactNode
}) {
  const signedIn = Boolean(sessionKey)
  const notice = useAlertNotice(sessionKey)
  const count = notice?.count ?? 0
  const [dismissed, setDismissed] = useState<{ sessionKey: string; id: number }>()
  const newAlert = notice?.newId
  const showNotice = newAlert && (dismissed?.sessionKey !== sessionKey || dismissed?.id !== newAlert)
  function dismissNotice() {
    if (newAlert) setDismissed({ sessionKey, id: newAlert })
  }
  const compact = useSyncExternalStore(watchWidth, () => compactScreen.matches)
  const items = tools.filter(item => (signedIn || item.href === '#account' || item.href === '#status') &&
    (isAdmin || !item.adminOnly || (isOwner && item.href === '#accounts')))
  const menuPage = page === '#release-result' ? '#releases' : page
  const browsing = signedIn && ['', '#', '#resources', '#resource', '#secrets'].includes(page)
  const current = browsing ? resource.kind : items.find(item => item.href === menuPage)?.href ?? '#account'
  const [expanded, setExpanded] = useState<string[]>([resource.group])
  useEffect(() => {
    if (browsing) setExpanded(groups => groups.includes(resource.group) ? groups : [...groups, resource.group])
  }, [resource.group, browsing])
  function toolLink(item: typeof tools[number]) {
    let label: string = item.label
    if (item.href === '#accounts' && !isAdmin) label = '用户组授权'
    if (item.href === '#account' && !signedIn) label = '账号首页'
    return <a key={item.href} className="site-link" href={item.href}
      aria-describedby={item.href === '#alerts' && count ? 'nav-alert-count' : undefined} aria-current={item.href === current ? 'page' : undefined}>
      <Icon name={item.icon} />{label}
      {item.href === '#alerts' && count > 0 && <span className="nav-alert-badge" aria-hidden="true">{count}</span>}
    </a>
  }
  const menu = (
    <nav className="site-nav" aria-label="主导航">
      {signedIn && <>
        <span className="rail-caption">资源浏览</span>
        {resourceGroups.map(group => {
          const visible = group.kinds.filter(([kind]) => !scope || scope.wholeCluster || !clusterScoped(kind))
          if (!visible.length) return null
          const open = expanded.includes(group.title)
          return <div key={group.title} className="rail-group">
            <button className="rail-group-toggle" type="button" aria-expanded={open}
              onClick={() => setExpanded(old => old.includes(group.title) ? old.filter(g => g !== group.title) : [...old, group.title])}>
              <Icon name={group.icon} /><span>{group.title}</span><Icon name={open ? 'down' : 'chevron'} /></button>
            {open && <div className="rail-kinds">{visible.map(([kind, plural, label]) => {
              const href = kind === 'Secret' ? resourceHash(kind, scope?.clusterId ?? 0, namespace).replace('#resources?', '#secrets?') :
                resourceHash(kind, scope?.clusterId ?? 0, namespace)
              return <a key={kind} href={href} title={`${plural} · ${label}`} aria-current={current === kind ? 'page' : undefined}>
                <span>{plural}</span></a>
            })}</div>}
          </div>
        })}
        <span className="rail-caption rail-divider">运维</span>
      </>}
      {items.filter(item => ['#overview', '#alerts', '#release', '#releases'].includes(item.href)).map(toolLink)}
      {signedIn && <span className="rail-caption rail-divider">平台</span>}
      {items.filter(item => ['#clusters', '#accounts', '#status'].includes(item.href)).map(toolLink)}
      {items.filter(item => item.href === '#account').map(toolLink)}
    </nav>
  )
  const pageLabel = items.find(item => item.href === menuPage)?.label
  return (
    <div className={`app-layout${compact ? ' compact-layout' : ''}${signedIn ? ' signed-layout' : ''}`}>
      <span className="sr-only" id="nav-alert-count">{count > 0 ? `全部授权范围有 ${count} 条活动告警待确认` : ''}</span>
      {compact ? <MobileNavigation key={current} alerts={count}>{menu}</MobileNavigation> : (
        <aside className="site-sidebar">
          <div className="sidebar-panel">
            <div className="sidebar-heading"><Brand /></div>
            {menu}
          </div>
        </aside>
      )}
      <div className="workspace-content">
        {signedIn && <header className="console-top"><nav aria-label="当前位置" className="console-crumbs">
          <a href={resourceHash('Pod', scope?.clusterId ?? 0)}><Icon name="clusters" />Kubernetes</a><Icon name="chevron" />
          <span>{browsing ? resource.group : '平台工作区'}</span><Icon name="chevron" />
          <strong>{browsing ? resource.plural : (page === '#accounts' && !isAdmin ? '用户组授权' : pageLabel || '我的账号')}</strong></nav>
          <div className="console-utilities"><a href="#overview?search=1" aria-label="跨集群搜索工作负载"><Icon name="search" /><span>跨集群搜索</span></a>
            <a href="#alerts" title="告警中心" aria-label="打开告警中心"><Icon name="bell" />{count > 0 && <i />}</a>
            <a href="#account" className="console-account" title={username} aria-label={`查看账号 ${username ?? ''}`}>{Array.from(username || 'U')[0].toUpperCase()}</a>
          </div></header>}
        {showNotice && page !== '#alerts' && <aside className="in-app-alert" aria-label="站内提醒">
          <span role="status">有新告警，当前 {count} 条活动告警待我确认。</span>
          <a href="#alerts" onClick={dismissNotice}>查看告警</a>
          <button type="button" aria-label="收起站内提醒" onClick={dismissNotice}><Icon name="close" /></button>
        </aside>}
        {children}
      </div>
    </div>
  )
}
