import { useId, useState } from 'react'

export type MetricPoint = {
  at: string
  firstAt: string
  value: number
  sources: number
  capacity?: number
  windowSeconds?: number
  breakBefore?: boolean
}
export type MetricSeries = { current: MetricPoint | null; points: MetricPoint[] }
export type MetricKind = 'Node' | 'Pod'
type Measure = 'cpu' | 'memory'

const number = new Intl.NumberFormat('zh-CN', { maximumSignificantDigits: 4 })
const clock = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
})

function amount(value: number, measure: Measure) {
  if (measure === 'cpu') {
    return value > 0 && value < 1 ? `${number.format(value * 1000)} mCPU` : `${number.format(value)} 核`
  }
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit++ }
  return `${number.format(value)} ${units[unit]}`
}

function stamp(value: string) {
  return clock.format(Date.parse(value))
}

function sourceTime(point: MetricPoint) {
  return point.firstAt === point.at ? stamp(point.at) : `${stamp(point.firstAt)} 至 ${stamp(point.at)}`
}

function capacityText(point: MetricPoint, kind: MetricKind, measure: Measure) {
  const label = kind === 'Node' ? '可分配量' : '容器上限'
  return point.capacity
    ? `${label} ${amount(point.capacity, measure)} · 使用率 ${number.format(point.value / point.capacity * 100)}%`
    : `${label}未知`
}

function Trend({ points, start, end, measure, title, kind, single }: {
  points: MetricPoint[]; start: number; end: number; measure: Measure; title: string; kind: MetricKind; single: boolean
}) {
  const [chosenAt, setChosenAt] = useState('')
  const slider = useId()
  if (!points.length) return <p className="inspection-metrics-empty">最近 24 小时暂无{title}实测样本。</p>
  const chosen = points.findIndex(point => point.at === chosenAt)
  const index = chosen < 0 ? points.length - 1 : chosen
  const point = points[index]
  const max = points.reduce((n, p) => Math.max(n, p.value), 0)
  const x = (p: MetricPoint) => 3 + (Date.parse(p.at) - start) / Math.max(1, end - start) * 494
  const y = (p: MetricPoint) => 80 - (max ? p.value / max * 74 : 0)
  const path = points.map((p, i) => `${i === 0 || p.breakBefore ? 'M' : 'L'}${x(p).toFixed(2)} ${y(p).toFixed(2)}`).join(' ')
  const isolated = points.filter((p, i) => (i === 0 || p.breakBefore) && (i === points.length - 1 || points[i + 1].breakBefore))
  return <figure className="inspection-metrics-trend">
    <figcaption>{title}趋势 <span>峰值 {amount(max, measure)}</span></figcaption>
    <svg viewBox="0 0 500 86" preserveAspectRatio="none" role="img" aria-label={`${title}趋势，${points.length} 个实测点`}>
      <path className="inspection-metrics-grid" d="M0 6H500 M0 43H500 M0 80H500" />
      <path className="inspection-metrics-line" d={path} />
      {isolated.map(p => <circle key={p.at} cx={x(p)} cy={y(p)} r="2.4" />)}
      <circle cx={x(point)} cy={y(point)} r="3.4" />
    </svg>
    <div className="inspection-metrics-axis"><time>{clock.format(start)}</time><time>{clock.format(end)}</time></div>
    <label htmlFor={slider}>查看实测点 <span>{index + 1} / {points.length}</span></label>
    <input id={slider} type="range" aria-label={`${title}实测点`} min={0} max={points.length - 1}
      value={index} disabled={points.length === 1} onChange={e => setChosenAt(points[Number(e.target.value)].at)}
      aria-valuetext={`${sourceTime(point)}，${amount(point.value, measure)}`} />
    <output htmlFor={slider}><time dateTime={point.at}>{sourceTime(point)}</time> · {amount(point.value, measure)}
      {single ? <>{point.windowSeconds !== undefined && <> · 窗口 {number.format(point.windowSeconds)} 秒</>} · {capacityText(point, kind, measure)}</> : <> · {point.sources} 个实测来源</>}
    </output>
  </figure>
}

export function InspectionMetricCard({ series, measure, start, end, kind, single, liveSources, expired }: {
  series: MetricSeries; measure: Measure; start: number; end: number; kind: MetricKind
  single: boolean; liveSources: number | null; expired: boolean
}) {
  const title = measure === 'cpu' ? 'CPU' : '内存'
  const current = expired ? null : series.current
  return <article className="overview-metric inspection-metrics-card" aria-label={`${title}用量`}>
    <h3>{title === 'CPU' ? 'CPU 平均用量' : '内存工作集'}</h3>
    <strong className="inspection-metrics-value">{current ? amount(current.value, measure) : '—'}</strong>
    {current ? <div className="inspection-metrics-reading">
      <p>{single ? capacityText(current, kind, measure)
        : `${current.sources}${liveSources === null ? '' : ` / ${liveSources}`} 个${kind === 'Pod' ? '容器' : '节点'}有实测值`}</p>
      <time dateTime={current.at} title={current.at}>来源 {sourceTime(current)}</time>
    </div> : <p className="inspection-metrics-reading">近 90 秒暂无可用的当前读数</p>}
    <Trend points={series.points} start={start} end={end} measure={measure} title={title} kind={kind} single={single} />
  </article>
}
