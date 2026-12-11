import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { adminRequest } from './adminApi'
import { AuthError } from './auth'
import { Icon } from './Icon'
import { InspectionMetricCard, type MetricKind, type MetricSeries } from './InspectionMetricsTrend'
import './InspectionMetrics.css'

type Choice = { clusterId: number; clusterName: string; namespace?: string; name: string; uid: string; container?: string; live: boolean }
type View = {
  asOf: string; kind: MetricKind; canViewNodes: boolean; liveSources: number | null
  objects: Choice[]; cpu: MetricSeries; memory: MetricSeries
}
type Props = { clusterId: number; onSessionExpired: () => void }

function selection(object: Choice, namespaceOnly = false) {
  const params = new URLSearchParams({ targetClusterId: String(object.clusterId) })
  if (object.namespace) params.set('namespace', object.namespace)
  if (!namespaceOnly) {
    params.set('uid', object.uid)
    if (object.container) params.set('container', object.container)
  }
  return params.toString()
}

function ObjectOptions({ objects }: { objects: Choice[] }) {
  const groups = new Map<string, Choice[]>()
  for (const obj of objects) {
    const key = selection(obj, true)
    const group = groups.get(key)
    if (group) group.push(obj)
    else groups.set(key, [obj])
  }
  return <>{Array.from(groups, ([key, group]) => {
    const first = group[0]
    const scope = `${first.clusterName} #${first.clusterId}${first.namespace ? ` / ${first.namespace}` : ''}`
    return <optgroup key={key} label={scope}>
      {first.namespace && <option value={key}>{scope} · 命名空间汇总</option>}
      {group.map(obj => <option key={selection(obj)} value={selection(obj)}>
        {scope} / {obj.name}{obj.container && ` / ${obj.container}`} · {obj.uid}{!obj.live && '（历史样本）'}
      </option>)}
    </optgroup>
  })}</>
}

function MetricPanel({ clusterId, onSessionExpired }: Props) {
  const [kind, setKind] = useState<MetricKind>('Pod')
  const [target, setTarget] = useState('')
  const [view, setView] = useState<{ path: string; data: View; requestedAt: number }>()
  const [problem, setProblem] = useState('')
  const [busy, setBusy] = useState(false)
  const [elapsed, setElapsed] = useState(0)
  const active = useRef<AbortController | null>(null)
  const heading = useId()
  const params = new URLSearchParams(target)
  params.set('kind', kind)
  if (clusterId) params.set('clusterId', String(clusterId))
  const path = `/api/inspection/metrics?${params}`
  const data = view?.path === path ? view.data : undefined
  const reload = useCallback(async () => {
    if (active.current) return
    const controller = new AbortController()
    const requestedAt = performance.now()
    active.current = controller
    setBusy(true)
    try {
      const response = await adminRequest<View>(path, { signal: controller.signal })
      if (controller.signal.aborted) return
      if (!Array.isArray(response?.objects) || !Array.isArray(response.cpu?.points) || !Array.isArray(response.memory?.points)) throw new Error()
      setView({ path, data: response, requestedAt })
      setElapsed(performance.now() - requestedAt)
      setProblem('')
    } catch (err) {
      if (controller.signal.aborted) return
      setView(undefined)
      setProblem(err instanceof AuthError ? err.message : '读取指标失败，请重试。')
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
      if (err instanceof AuthError && err.status === 404) { setTarget(''); setKind('Pod') }
    } finally {
      if (active.current === controller) { active.current = null; setBusy(false) }
    }
  }, [path, onSessionExpired])

  useEffect(() => {
    const visible = () => { if (!document.hidden) void reload() }
    void reload()
    const timer = window.setInterval(visible, 30_000)
    document.addEventListener('visibilitychange', visible)
    window.addEventListener('focus', visible)
    return () => {
      active.current?.abort()
      active.current = null
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focus', visible)
    }
  }, [reload])

  // 即使轮询请求尚未返回，已超过新鲜度的贡献也不能留在当前用量中。
  useEffect(() => {
    if (!view) return
    const timers = [view.data.cpu, view.data.memory].flatMap(series => {
      if (!series.current) return []
      const delay = Date.parse(series.current.firstAt) + 90_000 - Date.parse(view.data.asOf) - (performance.now() - view.requestedAt)
      if (delay < 0) return []
      return [window.setTimeout(() => { setElapsed(performance.now() - view.requestedAt); void reload() }, delay + 2)]
    })
    return () => timers.forEach(timer => window.clearTimeout(timer))
  }, [view, reload])

  const options = view?.data.kind === kind ? view.data.objects : []
  const asOf = data ? Date.parse(data.asOf) : 0
  const start = Math.min(asOf, ...[data?.cpu.points[0], data?.memory.points[0]].flatMap(p => p ? [Date.parse(p.at)] : []))
  return <section className="admin-panel overview-panel inspection-metrics" aria-labelledby={heading}>
    <div className="admin-toolbar"><h2 id={heading}>资源用量与趋势</h2>
      <button className="admin-button" type="button" disabled={busy} onClick={() => void reload()}><Icon name="refresh" />刷新指标</button>
    </div>
    <div className="inspection-metrics-controls">
      <label className="admin-field">统计范围<select value={kind} onChange={e => { setTarget(''); setKind(e.target.value as MetricKind) }}>
        <option value="Pod">授权范围内的容器</option>
        {(view?.data.canViewNodes || kind === 'Node') && <option value="Node">已获整集群权限的节点</option>}
      </select></label>
      <label className="admin-field">采集对象<select value={target} onChange={e => setTarget(e.target.value)}>
        <option value="">全部{kind === 'Pod' ? '容器' : '节点'}汇总</option>
        <ObjectOptions objects={options} />
      </select></label>
    </div>
    {problem && <p className="admin-notice" data-kind="error" role="alert">{problem}</p>}
    {!data && !problem && <p className="overview-empty" role="status">正在读取指标…</p>}
    {data && <><div className="inspection-metrics-cards">
      {(['cpu', 'memory'] as const).map(measure => {
        const point = data[measure].current
        return <InspectionMetricCard key={`${path}/${measure}`} measure={measure} series={data[measure]} kind={kind}
          liveSources={data.liveSources} single={params.has('uid')} start={start} end={asOf}
          expired={Boolean(point && asOf + elapsed - Date.parse(point.firstAt) > 90_000)} />
      })}
    </div><p className="field-hint inspection-metrics-note">最多保留 24 小时实测数据。来源间隔超过 90 秒或参与汇总的对象变化时，曲线断开。</p></>}
  </section>
}

export function InspectionMetrics(props: Props) {
  return <MetricPanel key={props.clusterId} {...props} />
}
