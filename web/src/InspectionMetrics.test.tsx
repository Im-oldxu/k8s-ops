import { createRoot } from 'react-dom/client'
import { InspectionMetrics } from './InspectionMetrics'
import type { MetricPoint } from './InspectionMetricsTrend'

// 在项目 Vite 开发页的浏览器控制台执行：
// await (await import('/src/InspectionMetrics.test.tsx')).runInspectionMetricsBrowserTest()
export async function runInspectionMetricsBrowserTest() {
  const host = document.createElement('div')
  host.className = 'container admin-page overview-page'
  document.body.append(host)
  const root = createRoot(host)
  const originalFetch = window.fetch
  const now = Date.now()
  const at = (age: number) => new Date(now - age * 1000).toISOString()
  const point = (age: number, value: number, extra: Partial<MetricPoint> = {}): MetricPoint =>
    ({ at: at(age), firstAt: at(age), value, sources: 1, ...extra })
  const pod = { clusterId: 1, clusterName: '开发集群', namespace: 'orders', name: 'worker', uid: 'pod-1', container: 'app', live: true }
  const oldPod = { ...pod, uid: 'retired-pod', live: false }
  const node = { clusterId: 1, clusterName: '开发集群', name: 'worker', uid: 'node-1', live: true }
  let mode: 'ready' | 'revoked' | 'denied' | 'expired' = 'ready'
  let expired = 0
  let requested = new URLSearchParams()
  const onSessionExpired = () => { expired++ }
  window.fetch = async (input, init) => {
    const url = new URL(String(input), location.origin)
    if (url.pathname !== '/api/inspection/metrics') return originalFetch(input, init)
    requested = url.searchParams
    const uid = requested.get('uid')
    if (mode === 'expired') return Response.json({ error: '会话已过期' }, { status: 401 })
    if (mode === 'denied') return Response.json({ error: '指标暂不可用' }, { status: 503 })
    if (mode === 'revoked' && uid) return Response.json({ error: '此范围不可见' }, { status: 404 })
    const isNode = requested.get('kind') === 'Node'
    const empty = mode === 'revoked'
    const old = uid === oldPod.uid
    const cpu = point(old ? 170 : 5, isNode ? 1.7 : uid ? 0 : .125, uid ? { windowSeconds: 15, capacity: .5 } : {})
    const mem = point(old ? 170 : 5, 64 * 1024 * 1024, uid ? { windowSeconds: 15 } : {})
    return Response.json({
      asOf: at(0), kind: isNode ? 'Node' : 'Pod', canViewNodes: !empty, liveSources: empty || old ? 0 : 1,
      objects: empty ? [] : isNode ? [node] : [pod, oldPod],
      cpu: { current: empty || old ? null : cpu, points: empty ? [] : [point(400, .1), point(340, .2), { ...cpu, breakBefore: true }] },
      memory: { current: empty || old ? null : mem, points: empty ? [] : [mem] },
    })
  }
  function check(condition: unknown, message: string) {
    if (!condition) throw new Error(message)
  }
  async function until(condition: () => boolean, message: string) {
    const deadline = performance.now() + 4000
    while (!condition()) {
      if (performance.now() >= deadline) throw new Error(message)
      await new Promise(resolve => setTimeout(resolve, 10))
    }
  }
  const value = (index: number) => host.querySelectorAll('.inspection-metrics-value')[index]?.textContent
  const text = () => host.textContent ?? ''
  function select(index: number, option: (item: HTMLOptionElement) => boolean) {
    const el = host.querySelectorAll('select')[index]
    const target = Array.from(el.options).find(option)
    if (!target) throw new Error('采集对象或范围选项缺失')
    el.value = target.value
    el.dispatchEvent(new Event('change', { bubbles: true }))
  }
  const refresh = () => host.querySelector('button')!.click()
  try {
    root.render(<InspectionMetrics clusterId={1} onSessionExpired={onSessionExpired} />)
    await until(() => value(0) === '125 mCPU', '容器汇总未显示')
    check(requested.get('clusterId') === '1' && value(1) === '64 MiB', '集群范围或内存单位不正确')
    const path = host.querySelector('.inspection-metrics-line')!.getAttribute('d')!
    check((path.match(/M/g) ?? []).length === 2 && (path.match(/L/g) ?? []).length === 1, '曲线跨越缺测区间')
    check(host.scrollWidth <= host.clientWidth + 1, '卡片在当前视口横向溢出')
    select(1, opt => opt.textContent?.includes('命名空间汇总') === true)
    await until(() => requested.get('namespace') === 'orders' && !requested.has('uid'), '命名空间选择未生效')
    select(1, opt => opt.value.includes('uid=pod-1'))
    await until(() => value(0) === '0 核', '真实零点未显示')
    check(text().includes('容器上限未知') && value(1) === '64 MiB' && text().includes('窗口 15 秒'), '无 limits 的用量或来源窗口缺失')
    select(1, opt => opt.value.includes('uid=retired-pod'))
    await until(() => value(0) === '—' && Boolean(host.querySelector('.inspection-metrics-line')), '历史对象混入当前值或丢失趋势')
    select(0, opt => opt.value === 'Node')
    await until(() => value(0) === '1.7 核', '节点切换失败')
    check(!requested.has('uid') && !text().includes('retired-pod'), '切换节点后仍保留容器对象')
    select(0, opt => opt.value === 'Pod')
    await until(() => value(0) === '125 mCPU', '容器视图未恢复')
    select(1, opt => opt.value.includes('uid=pod-1'))
    await until(() => value(0) === '0 核', '切换到容器失败')
    mode = 'revoked'
    refresh()
    await until(() => value(0) === '—' && !text().includes('retired-pod'), '撤权后仍展示原对象')
    check(!Array.from(host.querySelectorAll('option')).some(option => option.value === 'Node'), '命名空间视图泄露节点选项')
    mode = 'denied'
    refresh()
    await until(() => text().includes('指标暂不可用') && value(0) === undefined, '请求失败仍保留旧卡片')
    mode = 'expired'
    refresh()
    await until(() => expired === 1, '未处理会话过期')
  } finally {
    root.unmount()
    host.remove()
    window.fetch = originalFetch
  }
}
