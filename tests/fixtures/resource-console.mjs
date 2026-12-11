// Kubernetes 资源控制台的合成样本。单对象创建的列表行和发布回执仅保存在当前夹具实例的内存中。
// 由 tools/preview/resource-console.mjs 内嵌到单文件预览。函数自包含，正式 web 入口不引用此模块。
export function createResourceFixture() {
  const scopes = [
    { clusterId: 1, clusterName: '华东研发（演示）', wholeCluster: true, namespaces: [] },
    { clusterId: 2, clusterName: '华南联调（演示）', wholeCluster: false, namespaces: ['commerce', 'staging'] },
  ]
  const spaces = { 1: ['commerce', 'default', 'kube-system', 'platform'], 2: scopes[1].namespaces }
  const columns = {
    Pod: ['就绪', '重启', '节点', 'Pod IP'],
    Deployment: ['就绪', '可用副本', '镜像'],
    StatefulSet: ['就绪', '已更新副本', '镜像'],
    DaemonSet: ['就绪', '可用节点', '镜像'],
    Job: ['完成数', '就绪 Pod', '活跃 Pod', '镜像'],
    CronJob: ['调度', '活跃任务', '上次调度', '镜像'],
    Service: ['类型', '集群 IP', '端口'],
    Ingress: ['入口类', '主机'],
    NetworkPolicy: ['策略类型', '入站规则数', '出站规则数'],
    IngressClass: ['控制器'],
    ConfigMap: ['文本项数', '二进制项数', '不可变'],
    PersistentVolumeClaim: ['容量', '访问模式', '存储类'],
    PersistentVolume: ['容量', '访问模式', '回收策略', '存储类'],
    StorageClass: ['供应器', '回收策略', '绑定模式', '允许扩容'],
    Node: ['Kubelet 版本', '操作系统', '架构'],
    Namespace: ['终结器数'],
  }
  const scopedKinds = new Set(['Node', 'Namespace', 'PersistentVolume', 'StorageClass', 'IngressClass'])
  const records = []
  const snapshot = Math.floor(Date.now() / 60_000) * 60_000
  const ago = minutes => new Date(snapshot - minutes * 60_000).toISOString()
  const sharedImage = (name, version) => `registry.example.invalid/demo/${name}:${version}`
  const sequence = { 1: 0, 2: 0 }

  function add(clusterId, kind, namespace, name, minutes, status, tone, cells, fields = {}) {
    const serial = String(++sequence[clusterId]).padStart(12, '0')
    const uid = `de00000${clusterId}-a711-4de0-8000-${serial}`
    const item = {
      uid, name, namespace, createdAt: ago(minutes), status, tone, cells: cells.map(String),
      fields: Object.entries(fields).map(([label, value]) => ({ label, value: String(value) })),
    }
    const record = { clusterId, kind, item }
    records.push(record)
    return record
  }

  // 同一组 Pod 同时生成列表行、容器状态和控制器副本数，诊断链接使用列表返回的 UID。
  function workload(clusterId, kind, namespace, name, container, image, instances) {
    const members = []
    for (const spec of instances) {
      const { suffix, node, minutes, restarts = 0, state = 'Running', telemetry = false } = spec
      const healthy = state === 'Running'
      const nodeName = `${clusterId === 1 ? 'east' : 'south'}-worker-0${node}`
      const podName = `${name}-${suffix}`
      const containers = [{ name: container, type: 'app', ready: healthy, state: healthy ? 'running' : 'waiting', restarts }]
      if (!healthy) containers[0].reason = state
      if (telemetry) containers.push({ name: 'telemetry', type: 'app', ready: true, state: 'running', restarts: 0 })
      const ready = containers.filter(c => c.ready).length
      const address = `10.${clusterId === 1 ? 42 : 52}.${node}.${20 + sequence[clusterId]}`
      const images = telemetry ? `${image}, otel/opentelemetry-collector:0.110.0` : image
      const pod = add(clusterId, 'Pod', namespace, podName, minutes, state, healthy ? 'ok' : 'error',
        [`${ready}/${containers.length}`, restarts, nodeName, address], { '镜像': images })
      pod.containers = containers
      pod.health = { phase: state === 'ImagePullBackOff' ? 'Pending' : 'Running', ready: healthy }
      if (healthy && restarts) {
        pod.events = ['Started']
        pod.eventStart = snapshot - 4 * 60_000
      } else if (!healthy) {
        pod.events = state === 'CrashLoopBackOff' ? ['Scheduled', 'Started', 'BackOff'] : ['Scheduled', 'Failed', 'BackOff']
      }
      members.push(pod)
    }
    const ready = members.filter(p => p.health.ready).length
    const total = members.length
    const allReady = ready === total
    const phase = allReady ? 'Ready' : 'Progressing'
    const images = members[0].item.fields.find(field => field.label === '镜像').value
    const controller = add(clusterId, kind, namespace, name, 10_080, phase, allReady ? 'ok' : 'warn',
      [`${ready}/${total}`, kind === 'StatefulSet' ? total : ready, images])
    controller.members = members
    controller.health = { phase, desired: total, readyCount: ready, available: ready }
    if (!allReady) {
      controller.events = kind === 'Deployment' ? ['ScalingReplicaSet'] : ['SuccessfulCreate']
      controller.eventStart = Date.parse(members[0].item.createdAt) - 60_000
    }
  }

  workload(1, 'Deployment', 'commerce', 'orders-api', 'api', sharedImage('orders-api', '1.8.4'), [
    { suffix: '7685fdb9d7-4m7qk', node: 1, minutes: 2880, restarts: 1, telemetry: true },
    { suffix: '7685fdb9d7-8p9vs', node: 2, minutes: 960, telemetry: true },
  ])
  workload(1, 'Deployment', 'commerce', 'checkout-worker', 'worker', sharedImage('checkout-worker', '2.3.1'), [
    { suffix: '7b8fc54579-m9w4s', node: 2, minutes: 28, state: 'CrashLoopBackOff', restarts: 6 },
  ])
  workload(1, 'Deployment', 'commerce', 'catalog-api', 'api', sharedImage('catalog-api', '1.12.0-rc2'), [
    { suffix: '6cfd7c6979-vh8lq', node: 1, minutes: 16, state: 'ImagePullBackOff' },
  ])
  workload(1, 'Deployment', 'default', 'storefront-web', 'web', sharedImage('storefront-web', '3.2.0'), [
    { suffix: '5f865bb87b-7nwkf', node: 1, minutes: 4300 },
    { suffix: '5f865bb87b-s8d2q', node: 2, minutes: 4200 },
  ])
  workload(1, 'StatefulSet', 'platform', 'redis-cache', 'redis', 'redis:7.4-alpine', [
    { suffix: '0', node: 2, minutes: 7220 },
  ])
  workload(1, 'Deployment', 'kube-system', 'coredns', 'coredns', 'registry.k8s.io/coredns/coredns:v1.11.3', [
    { suffix: '68d7cfb76b-dl2nk', node: 1, minutes: 8600 }, { suffix: '68d7cfb76b-rg84v', node: 2, minutes: 8570 },
  ])
  workload(1, 'DaemonSet', 'platform', 'node-exporter', 'node-exporter', 'quay.io/prometheus/node-exporter:v1.8.2', [
    { suffix: 'k4d8q', node: 1, minutes: 7200 }, { suffix: 'tl6vx', node: 2, minutes: 7100 },
  ])
  workload(2, 'Deployment', 'commerce', 'orders-api', 'api', sharedImage('orders-api', '1.9.0-rc1'), [
    { suffix: '66b5888c47-t5xq2', node: 1, minutes: 190, telemetry: true },
  ])
  workload(2, 'Deployment', 'staging', 'payment-sandbox', 'api', sharedImage('payment-sandbox', '0.9.2'), [
    { suffix: '5d54bb68f7-znj28', node: 1, minutes: 720 }, { suffix: '5d54bb68f7-fkp7m', node: 2, minutes: 660 },
  ])

  function service(clusterId, ns, name, ip, port) {
    add(clusterId, 'Service', ns, name, 10_080, '已创建', 'neutral', ['ClusterIP', ip, port])
  }
  service(1, 'commerce', 'orders-api', '10.43.16.20', '8080/TCP')
  service(1, 'commerce', 'catalog-api', '10.43.16.21', '8081/TCP')
  service(1, 'default', 'storefront-web', '10.43.18.10', '80/TCP')
  service(1, 'kube-system', 'kube-dns', '10.43.0.10', '53/UDP, 53/TCP')
  service(1, 'platform', 'redis-cache-headless', 'None', '6379/TCP')
  service(2, 'commerce', 'orders-api', '10.53.4.12', '8080/TCP')
  service(2, 'staging', 'payment-sandbox', '10.53.8.35', '9080/TCP')

  const batchImage = sharedImage('reconcile', '1.3.0')
  const lastRun = new Date(snapshot)
  lastRun.setUTCHours(2, 15, 0, 0)
  if (lastRun.getTime() + 120_000 > snapshot) lastRun.setUTCDate(lastRun.getUTCDate() - 1)
  const batchAge = (snapshot - lastRun.getTime()) / 60_000
  const cron = add(1, 'CronJob', 'commerce', 'daily-reconcile', 10_080, 'Scheduled', 'ok',
    ['15 2 * * *', 0, lastRun.toISOString(), batchImage])
  const jobName = `daily-reconcile-${Math.floor(lastRun.getTime() / 60_000)}`
  const job = add(1, 'Job', 'commerce', jobName, batchAge, 'Complete', 'ok', ['1/1', 0, 0, batchImage])
  const batchPod = add(1, 'Pod', 'commerce', `${jobName}-k2x8g`, batchAge, 'Succeeded', 'ok',
    ['0/1', 0, 'east-worker-01', '10.42.1.86'], { '镜像': batchImage })
  batchPod.health = { phase: 'Succeeded', ready: false }
  batchPod.containers = [{ name: 'reconcile', type: 'app', state: 'terminated', reason: 'Completed', exitCode: 0, ready: false, restarts: 0 }]
  batchPod.events = []
  job.health = { phase: 'Complete', active: 0, succeeded: 1, failed: 0, desired: 1 }
  cron.health = { phase: 'Scheduled', schedule: '15 2 * * *', active: 0, lastSchedule: job.item.createdAt }
  cron.members = job.members = [batchPod]

  add(1, 'IngressClass', '', 'nginx', 20_160, '已创建', 'neutral', ['k8s.io/ingress-nginx'])
  add(1, 'Ingress', 'default', 'storefront', 8500, '已创建', 'neutral', ['nginx', 'shop.example.invalid'])
  add(1, 'NetworkPolicy', 'commerce', 'orders-ingress', 6200, '已创建', 'neutral', ['Ingress', 1, 0])
  add(1, 'ConfigMap', 'commerce', 'orders-runtime', 5200, '已创建', 'neutral', [3, 0, '否'])
  add(2, 'ConfigMap', 'staging', 'payment-features', 920, '已创建', 'neutral', [2, 0, '否'])
  add(1, 'StorageClass', '', 'fast-block', 40_000, '已创建', 'neutral', ['csi.example.invalid', 'Retain', 'WaitForFirstConsumer', '是'])
  add(1, 'PersistentVolume', '', 'pv-redis-cache-0', 8000, 'Bound', 'ok', ['8Gi', 'ReadWriteOnce', 'Retain', 'fast-block'])
  add(1, 'PersistentVolumeClaim', 'platform', 'data-redis-cache-0', 8100, 'Bound', 'ok', ['8Gi', 'ReadWriteOnce', 'fast-block'])
  for (const ns of spaces[1]) add(1, 'Namespace', '', ns, 45_000, 'Active', 'ok', [1])
  for (const name of ['east-control-01', 'east-worker-01', 'east-worker-02']) {
    const node = add(1, 'Node', '', name, 40_000, 'Ready', 'ok', ['v1.32.6', 'linux', 'amd64'])
    node.health = { phase: 'Ready', ready: true }
  }

  const json = (data, status = 200) => Response.json(data, { status, headers: { 'Cache-Control': 'no-store' } })
  const error = (message, status) => json({ error: message }, status)
  const csrfToken = crypto.randomUUID()
  const sampleSecret = { clusterId: 1, namespace: 'commerce', name: 'registry-pull', keys: ['.dockerconfigjson'] }
  const secretPath = (clusterId, namespace, name) => `/api/inspection/clusters/${clusterId}/namespaces/${namespace}/secrets/${name}`
  const secretKeys = new Map([[secretPath(sampleSecret.clusterId, sampleSecret.namespace, sampleSecret.name), sampleSecret.keys]])
  const objectKey = (id, ns, kind, name) => `${id}/${ns}/${kind}/${name}`
  const existing = new Set(records.map(r => objectKey(r.clusterId, r.item.namespace, r.kind, r.item.name)))
  existing.add(objectKey(sampleSecret.clusterId, sampleSecret.namespace, 'Secret', sampleSecret.name))
  const listRecords = [...records] // 诊断与日志仍使用有观测数据的样本。
  const versions = {
    Deployment: 'apps/v1', StatefulSet: 'apps/v1', DaemonSet: 'apps/v1', Job: 'batch/v1', CronJob: 'batch/v1',
    Service: 'v1', Secret: 'v1', ConfigMap: 'v1', PersistentVolumeClaim: 'v1', PersistentVolume: 'v1',
    Ingress: 'networking.k8s.io/v1', NetworkPolicy: 'networking.k8s.io/v1', IngressClass: 'networking.k8s.io/v1',
    StorageClass: 'storage.k8s.io/v1',
  }
  const batches = new Map()
  const requests = new Map()
  let signingKey
  let nextItemId = 1
  const encoder = new TextEncoder()
  const maxBytes = 2 * 1024 * 1024
  const isObject = v => v !== null && typeof v === 'object' && !Array.isArray(v)
  const isLabel = v => typeof v === 'string' && v.length <= 63 && /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(v)
  const isName = (kind, value) => typeof value === 'string' && value.length <= 253 && value.split('.').every(isLabel) &&
    (kind !== 'Service' || isLabel(value)) && (kind !== 'CronJob' || value.length <= 52)
  const manifestHint = '离线演示每份清单仅支持一个 JSON 资源对象。YAML 语法和多文档请在正式平台预览。'

  function readDocument(doc, targets) {
    if (typeof doc?.yaml !== 'string' || (doc.form !== undefined && typeof doc.form !== 'boolean') ||
      (doc.createOnly !== undefined && typeof doc.createOnly !== 'boolean')) throw new Error(manifestHint)
    let manifest
    try { manifest = JSON.parse(doc.yaml) } catch { throw new Error(manifestHint) }
    if (!isObject(manifest) || !isObject(manifest.metadata)) throw new Error(manifestHint)
    const { apiVersion, kind, metadata } = manifest
    const { name = '', generateName = '', namespace: declared = '' } = metadata
    if (typeof kind !== 'string' || versions[kind] !== apiVersion || !Object.hasOwn(versions, kind)) throw new Error('此资源类型或 API 版本不在演示发布范围内。')
    if (typeof name !== 'string' || typeof generateName !== 'string' ||
      (name ? !isName(kind, name) : !generateName || !isName('', generateName.replace(/-$/, '') + 'a')) ||
      (declared !== '' && !isLabel(declared))) throw new Error('资源名称或命名空间无效。')
    const clusterIds = doc.clusterIds ?? [...targets.keys()]
    if (!Array.isArray(clusterIds) || !clusterIds.length || new Set(clusterIds).size !== clusterIds.length ||
      !clusterIds.every(id => targets.has(id))) throw new Error('清单指定的集群不在目标中或重复。')

    // 只提取 Secret 标识和键名，同时舍弃注解、其他字段和原始输入，防止副本进入历史。
    let secretKeys
    if (kind === 'Secret') {
      const keys = new Set()
      for (const field of ['data', 'stringData']) {
        if (!Object.hasOwn(manifest, field)) continue
        if (!isObject(manifest[field])) throw new Error('Secret 数据格式无效。')
        for (const [key, value] of Object.entries(manifest[field])) {
          if (!/^[a-zA-Z0-9._-]{1,253}$/.test(key) || typeof value !== 'string') throw new Error('Secret 键或值格式无效。')
          if (field === 'data') {
            const base64 = value.replace(/[\r\n]/g, '')
            if (base64.length % 4 || !/^[A-Za-z0-9+/]*={0,2}$/.test(base64)) throw new Error('Secret data 需要 Base64 格式。')
          }
          keys.add(key)
        }
      }
      secretKeys = [...keys].sort()
      manifest = { apiVersion, kind, metadata: { name } }
    }
    const mode = !name || doc.createOnly ? 'create' : doc.form ? 'form' : 'apply'
    return { kind, name, generateName, declared, clusterIds, manifest, secretKeys, mode }
  }

  // 与平台对 generateName 的派生规则一致，同一次预览和提交返回同名。
  async function generatedName(requestId, clusterId, ordinal, namespace, doc) {
    const seed = [requestId, clusterId, ordinal, namespace, doc.kind, doc.generateName].join('\0')
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', encoder.encode(seed)))
    const suffix = Array.from(digest.slice(0, 6), byte => byte.toString(16).padStart(2, '0')).join('')
    const name = doc.generateName.slice(0, (doc.kind === 'CronJob' ? 52 : 63) - suffix.length) + suffix
    if (!isName(doc.kind, name)) throw new Error('自动生成的资源名称无效。')
    return name
  }

  async function releasePlan(body) {
    if (!Array.isArray(body.targets) || !body.targets.length || body.targets.length > 512 ||
      !Array.isArray(body.documents) || !body.documents.length || body.documents.length > 512) {
      throw new Error('请选择发布目标并提供清单，每批最多 512 个目标资源项。')
    }
    const targets = new Map()
    for (const target of body.targets) {
      const id = target?.clusterId
      const ns = target?.namespace === undefined || target.namespace === '' ? 'default' : target.namespace
      if (!Number.isSafeInteger(id) || id < 1 || !isLabel(ns) || targets.has(id)) throw new Error('目标集群或命名空间无效或重复。')
      targets.set(id, ns)
    }
    const choices = new Map()
    if (body.choices !== undefined && !Array.isArray(body.choices)) throw new Error('命名空间选择格式无效。')
    for (const choice of body.choices ?? []) {
      const key = `${choice?.clusterId}/${choice?.ordinal}`
      if (!targets.has(choice?.clusterId) || !Number.isSafeInteger(choice.ordinal) || choice.ordinal < 0 ||
        !isLabel(choice.namespace) || choices.has(key)) throw new Error('命名空间选择无效或重复。')
      choices.set(key, choice.namespace)
    }
    const documents = body.documents.map(doc => readDocument(doc, targets))
    if (documents.reduce((n, doc) => n + doc.clusterIds.length, 0) > 512) throw new Error('每批最多 512 个目标资源项。')
    if (documents.reduce((n, doc, i) => n + encoder.encode(body.documents[i].yaml).length * doc.clusterIds.length, 0) > 16 * 1024 * 1024) {
      throw new Error('按目标展开后的演示清单超过 16 MiB。')
    }
    const items = []
    for (const [clusterId, defaultNamespace] of targets) {
      const scope = scopes.find(s => s.clusterId === clusterId)
      const seen = new Set()
      for (const [ordinal, doc] of documents.entries()) {
        if (!doc.clusterIds.includes(clusterId)) continue
        const { kind } = doc
        const namespaced = !scopedKinds.has(kind)
        const explicitNamespace = namespaced ? doc.declared : ''
        const key = `${clusterId}/${ordinal}`
        const choice = choices.get(key)
        const differs = Boolean(explicitNamespace && explicitNamespace !== defaultNamespace)
        if (choice && (!differs || (choice !== defaultNamespace && choice !== explicitNamespace))) {
          throw new Error('请为该项选择目标默认命名空间或清单指定的命名空间。')
        }
        choices.delete(key)
        const namespace = namespaced ? choice ?? defaultNamespace : ''
        const name = doc.name || await generatedName(body.requestId, clusterId, ordinal, namespace, doc)
        const conflict = differs && !choice
        const allowed = Boolean(!conflict && scope && (scope.wholeCluster || scope.namespaces.includes(namespace)))
        const identity = objectKey(clusterId, namespace, kind, name)
        if (!conflict) {
          if (seen.has(identity)) throw new Error('同一目标集群及命名空间重复指定了同一资源。')
          seen.add(identity)
        }
        const issue = conflict ? '请先选择此资源的最终命名空间。' : allowed ? '' : '无权发布'
        items.push({ clusterId, ordinal, kind, name, namespace, defaultNamespace, explicitNamespace, conflict, allowed, issue, action: '' })
      }
    }
    if (choices.size) throw new Error('命名空间选择未对应目标资源。')
    return { documents, items }
  }

  function historyManifest(doc, name, namespace) {
    const metadata = { ...doc.manifest.metadata, name }
    delete metadata.generateName
    if (namespace) metadata.namespace = namespace
    else delete metadata.namespace
    const identity = JSON.stringify({ ...doc.manifest, metadata }, null, 2)
    if (!doc.secretKeys) return identity
    // 这是供查看的 YAML。注释可展示键名；正文连 data/stringData 字段也不保存。
    return [identity, ...doc.secretKeys.map(key => `# ${key}: ••••••`)].join('\n')
  }

  // 对齐 resource_projection.go 的展示列。创建只有声明值，实际就绪、调度和绑定情况均待观测。
  const unknown = '—'
  const asArray = value => Array.isArray(value) ? value : []
  const enumCell = (value, ...allowed) => allowed.includes(value) ? value : unknown
  const enumList = (values, ...allowed) => asArray(values).filter(value => allowed.includes(value)).join(', ') || unknown
  const dnsName = value => isName('', value) ? value : unknown
  const textCell = (value, max, pattern) => typeof value === 'string' && value.length <= max && pattern.test(value) ? value : unknown
  const driver = value => textCell(value, 250, /^[a-z0-9][a-z0-9.-]*(?:\/[A-Za-z0-9._/-]+)?$/)
  const desiredRatio = value => Number.isSafeInteger(value) && value >= 0 ? `${unknown}/${value}` : unknown
  const keyCount = value => String(isObject(value) ? Object.keys(value).length : 0)

  function templateImages(template) {
    const reference = /^(?!.*\/\/)(?:[A-Za-z0-9]|\[[0-9A-Fa-f:]+\])[A-Za-z0-9_./:-]*(?:@[A-Za-z0-9_.+-]+:[A-Fa-f0-9]{32,})?$/
    return asArray(template?.spec?.containers).map(c => textCell(c?.image, 1024, reference)).join(', ') || unknown
  }

  function schedule(value) {
    if (typeof value !== 'string' || value.length > 512) return unknown
    if (/^@(yearly|annually|monthly|weekly|daily|midnight|hourly)$/.test(value)) return value
    if (/^@every \+?(?:(?:\d+(?:\.\d*)?|\.\d+)(?:ns|us|[µμ]s|ms|s|m|h))+$/.test(value) && /[1-9]/.test(value)) return value
    const fields = value.trim().split(/\s+/)
    const field = /^(?:[0-9*/,?-]|JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC|SUN|MON|TUE|WED|THU|FRI|SAT)+$/i
    return fields.length === 5 && fields.every(part => field.test(part)) ? fields.join(' ') : unknown
  }

  function clusterIP(value) {
    if (value === 'None') return value
    if (typeof value !== 'string' || value.length > 45) return unknown
    if (/^(?:\d{1,3}\.){3}\d{1,3}$/.test(value) &&
      value.split('.').every(part => Number(part) <= 255 && String(Number(part)) === part)) return value
    if (value.includes(':') && /^[a-f\d:.]+$/i.test(value)) {
      try { return new URL(`http://[${value}]`).hostname.slice(1, -1) } catch { return unknown }
    }
    return unknown
  }

  function createdCells(manifest) {
    const { kind } = manifest
    const spec = manifest.spec ?? {}
    switch (kind) {
      case 'Deployment':
      case 'StatefulSet': return [desiredRatio(spec.replicas), unknown, templateImages(spec.template)]
      case 'DaemonSet': return [unknown, unknown, templateImages(spec.template)]
      case 'Job': return [desiredRatio(spec.completions), unknown, unknown, templateImages(spec.template)]
      case 'CronJob': return [schedule(spec.schedule), unknown, unknown, templateImages(spec.jobTemplate?.spec?.template)]
      case 'Service': {
        const ports = []
        for (const entry of asArray(spec.ports)) {
          const port = entry?.port
          const protocol = enumCell(entry?.protocol ?? 'TCP', 'TCP', 'UDP', 'SCTP')
          if (Number.isInteger(port) && port > 0 && port <= 65535 && protocol !== unknown) ports.push(`${port}/${protocol}`)
        }
        const type = enumCell(spec.type, 'ClusterIP', 'NodePort', 'LoadBalancer', 'ExternalName')
        return [type, clusterIP(spec.clusterIP), ports.join(', ') || unknown]
      }
      case 'Ingress': {
        const hosts = []
        for (const rule of asArray(spec.rules)) {
          if (!isObject(rule)) continue
          const host = rule.host
          if (host == null || host === '') hosts.push('*')
          else if (typeof host === 'string' && isName('', host.replace(/^\*\./, ''))) hosts.push(host)
        }
        return [dnsName(spec.ingressClassName), hosts.join(', ') || unknown]
      }
      case 'NetworkPolicy': return [
        enumList(spec.policyTypes, 'Ingress', 'Egress'), String(asArray(spec.ingress).length), String(asArray(spec.egress).length),
      ]
      case 'IngressClass': return [driver(spec.controller)]
      case 'ConfigMap': return [keyCount(manifest.data), keyCount(manifest.binaryData), manifest.immutable === true ? '是' : '否']
      case 'PersistentVolume':
      case 'PersistentVolumeClaim': {
        const modes = enumList(spec.accessModes, 'ReadWriteOnce', 'ReadOnlyMany', 'ReadWriteMany', 'ReadWriteOncePod')
        const storageClass = dnsName(spec.storageClassName)
        if (kind === 'PersistentVolumeClaim') return [unknown, modes, storageClass]
        const capacity = textCell(spec.capacity?.storage, 64, /^\+?(?:\d+(?:\.\d*)?|\.\d+)(?:[KMGTPE]i|[numkMGTPE]|[eE][+-]?\d+)?$/)
        return [capacity, modes, enumCell(spec.persistentVolumeReclaimPolicy, 'Retain', 'Recycle', 'Delete'), storageClass]
      }
      case 'StorageClass': return [
        driver(manifest.provisioner), enumCell(manifest.reclaimPolicy, 'Retain', 'Recycle', 'Delete'),
        enumCell(manifest.volumeBindingMode, 'Immediate', 'WaitForFirstConsumer'), manifest.allowVolumeExpansion === true ? '是' : '否',
      ]
      default: return columns[kind].map(() => unknown)
    }
  }

  async function releasePost(path, request, init, signal) {
    const headers = new Headers(init.headers ?? request?.headers)
    if (headers.get('X-CSRF-Token') !== csrfToken) return error('离线会话校验失败，请刷新演示页面。', 403)
    if (headers.get('Content-Type')?.split(';')[0].trim().toLowerCase() !== 'application/json') return error('发布请求需要 JSON 正文。', 415)
    const text = init.body != null ? await new Response(init.body).text() : await request?.text()
    if (!text || encoder.encode(text).length > maxBytes) return error('发布正文为空或超过 2 MiB。', 400)
    let body
    try { body = JSON.parse(text) } catch { return error('发布请求 JSON 格式无效。', 400) }
    if (typeof body?.requestId !== 'string' || !/^[a-zA-Z0-9_.-]{1,128}$/.test(body.requestId)) return error('请提供有效的提交标识。', 400)
    if (body.rollbacks !== undefined && (!Array.isArray(body.rollbacks) || body.rollbacks.length)) {
      return error('本地示例提供清单预览与模拟回执，历史修订和回滚请在正式平台操作。', 400)
    }
    const submit = path === '/api/releases'
    let signature
    if (submit) {
      // 仅保留会话私钥生成的摘要。请求中可能含 Secret，不能把请求正文用作幂等缓存。
      signingKey ??= crypto.subtle.generateKey({ name: 'HMAC', hash: 'SHA-256' }, false, ['sign'])
      const content = JSON.stringify(body, ['requestId', 'targets', 'clusterId', 'namespace', 'documents', 'yaml',
        'form', 'createOnly', 'clusterIds', 'choices', 'ordinal', 'rollbacks'])
      const bytes = await crypto.subtle.sign('HMAC', await signingKey, encoder.encode(content))
      signature = btoa(String.fromCharCode(...new Uint8Array(bytes)))
    }
    let plan
    try { plan = await releasePlan(body) } catch (e) { return error(e.message, 400) }
    signal?.throwIfAborted()
    const { documents, items } = plan
    // 从检查存在性到内存提交之间没有 await，同名并发创建按提交顺序复核。
    for (const row of items) {
      if (!row.allowed) continue
      const found = existing.has(objectKey(row.clusterId, row.namespace, row.kind, row.name))
      const createOnly = documents[row.ordinal].mode === 'create'
      row.action = found && !createOnly ? 'update' : 'create'
      if (found && createOnly) row.issue = '同名资源已存在，仅新建请求被拒绝。'
    }
    if (!submit) return json({ items })
    const skipped = items.filter(i => !i.conflict && !i.allowed).map(({ clusterId, ordinal, kind, name, namespace }) =>
      ({ clusterId, ordinal, kind, name, namespace, reason: '无权发布' }))
    const previous = requests.get(body.requestId)
    if (previous) return signature === previous.signature ? json({ id: previous.id, skipped }, 202) : error('该提交标识已用于另一份发布内容。', 409)
    if (items.some(i => i.conflict)) return error('请先逐项确认有冲突的命名空间。', 409)
    const id = requests.size + 1
    const rows = []
    const accepted = []
    for (const { clusterId, ordinal, kind, name, namespace, allowed, issue } of items) {
      if (!allowed) continue
      const doc = documents[ordinal]
      rows.push({ id: nextItemId++, clusterId, clusterName: scopes.find(s => s.clusterId === clusterId).clusterName,
        ordinal, kind, name, namespace, mode: doc.mode, status: issue ? 'failed' : 'submitted', reason: issue,
        uid: '', progress: '本地演示回执，未连接 Kubernetes 集群。', manifest: historyManifest(doc, name, namespace) })
      if (!issue) accepted.push(objectKey(clusterId, namespace, kind, name))
    }
    if (rows.length) {
      const summary = { id, createdAt: new Date().toISOString(), total: rows.length, submitted: accepted.length,
        failed: rows.length - accepted.length, pending: 0 }
      const [row] = rows
      if (body.targets.length === 1 && documents.length === 1 && row.mode === 'create' && row.status === 'submitted') {
        const { clusterId, kind, name, namespace } = row
        row.uid = crypto.randomUUID()
        if (kind === 'Secret') secretKeys.set(secretPath(clusterId, namespace, name), documents[0].secretKeys)
        else if (Object.hasOwn(columns, kind)) listRecords.push({ clusterId, kind, item: {
          name, namespace, uid: row.uid, createdAt: summary.createdAt,
          status: '已创建', tone: 'neutral', cells: createdCells(documents[0].manifest),
        } })
      }
      batches.set(id, { summary, rows })
    }
    for (const identity of accepted) existing.add(identity)
    requests.set(body.requestId, { id, signature })
    return json({ id, skipped }, 202)
  }

  function releaseList(query) {
    const before = Number(query.get('before') ?? 0), limit = Number(query.get('limit') ?? 30)
    if (!Number.isSafeInteger(before) || before < 0 || !Number.isSafeInteger(limit) || limit < 1 || limit > 100) {
      return error('发布历史分页参数无效。', 400)
    }
    const visible = [...batches.values()].reverse().filter(b => !before || b.summary.id < before)
    return json({ batches: visible.slice(0, limit).map(b => b.summary), nextBefore: visible.length > limit ? visible[limit - 1].summary.id : 0 })
  }
  function search(query) {
    const id = query.get('clusterId')
    const namespace = query.get('namespace')
    const kind = query.get('kind')
    const needle = (query.get('q') || '').toLowerCase()
    const results = records.filter(r => r.members && (!id || String(r.clusterId) === id) &&
      (!namespace || r.item.namespace === namespace) && (!kind || r.kind === kind) && r.item.name.includes(needle))
      .map(r => ({ clusterId: r.clusterId, clusterName: scopes.find(s => s.clusterId === r.clusterId).clusterName,
        kind: r.kind, namespace: r.item.namespace, name: r.item.name, uid: r.item.uid }))
    const page = Math.max(1, Number(query.get('page')) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(query.get('pageSize')) || 20))
    return json({ items: results.slice((page - 1) * pageSize, page * pageSize), total: results.length, page, pageSize, issues: [] })
  }
  function detail(record, scope) {
    const { kind, item, health, members = [], containers = [], events = [] } = record
    const kinds = [kind, 'Event']
    if (members.length) kinds.push('Pod')
    if (kind === 'Deployment') kinds.push('ReplicaSet')
    if (kind === 'CronJob') kinds.push('Job')
    const sources = kinds.map(k => ({
      clusterId: scope.clusterId, clusterName: scope.clusterName, kind: k, state: 'current', dataAt: ago(0),
    }))
    return json({
      clusterId: scope.clusterId, clusterName: scope.clusterName, kind, name: item.name, namespace: item.namespace,
      uid: item.uid, instance: 'observed', status: health, sources, containers,
      pods: members.map(p => ({ name: p.item.name, uid: p.item.uid, status: p.health,
        restarts: p.containers.reduce((sum, c) => sum + c.restarts, 0) })),
      events: events.map((reason, i) => ({
        uid: `${item.uid}/${i}`, reason, type: ['Failed', 'BackOff'].includes(reason) ? 'Warning' : 'Normal',
        time: reason === 'BackOff' ? ago(1) : new Date((record.eventStart ?? Date.parse(item.createdAt)) + (i + 1) * 30_000).toISOString(),
      })).reverse(),
    })
  }

  function logs(record, query) {
    const container = record.containers.find(c => c.name === query.get('container'))
    if (!container) return error('此示例 Pod 没有该容器。', 404)
    const previous = query.get('previous') === 'true'
    if (previous && query.get('follow') === 'true') return error('上一次日志不支持持续读取。', 400)
    if (previous && !container.restarts) return error('该容器尚未重启，没有上一次运行日志。', 409)
    if (!previous && container.state === 'waiting') return error(
      container.reason === 'ImagePullBackOff' ? '示例容器尚未拉取镜像，未产生日志。' : '示例容器正在等待重启，可读取上一次日志。', 409)
    const { name, namespace, status, createdAt } = record.item
    const lines = container.name === 'telemetry' ? ['INFO 接收应用指标', 'INFO 指标批次导出完成'] :
      status === 'CrashLoopBackOff' ? ['INFO 开始连接结算队列', 'ERROR 连接队列超时，重试 3 次后退出'] :
      previous ? ['INFO 收到终止信号，停止接收请求', 'INFO 已处理在途请求，进程退出'] :
      ['api', 'web'].includes(container.name) ? ['INFO GET /healthz 200 1ms', 'INFO GET /readyz 200 2ms'] :
      status === 'Succeeded' ? ['INFO 开始核对订单批次', 'INFO 批次处理完成，退出码 0'] :
      [`INFO ${container.name} 服务已就绪`, 'INFO 健康检查通过']
    const end = status === 'Succeeded' ? Date.parse(createdAt) + 100_000 : snapshot - (previous ? 300_000 : 10_000)
    const text = `[演示日志] ${namespace}/${name}\n` + lines.map((line, i) =>
      `${new Date(end - (lines.length - i - 1) * 1000).toISOString()} ${line}\n`).join('')
    const data = btoa(String.fromCharCode(...new TextEncoder().encode(text)))
    const frames = [{ type: 'open' }, { type: 'data', data }, { type: 'end', reason: 'eof' }]
    return new Response(frames.map(frame => JSON.stringify(frame)).join('\n') + '\n', {
      headers: { 'Content-Type': 'application/x-ndjson', 'Cache-Control': 'no-store' },
    })
  }

  return async function fixtureFetch(input, init = {}) {
    const request = input instanceof Request ? input : null
    const signal = init.signal ?? request?.signal
    signal?.throwIfAborted()
    // 用虚拟源解析 /api，避免 Windows file URL 将盘符插入 API 路径。所有请求均在本地结束。
    const url = new URL(request?.url ?? input, 'https://fixture.invalid')
    if (url.origin !== 'https://fixture.invalid') return error('离线演示仅提供本地样本。', 404)
    const { pathname, searchParams: query } = url
    const method = (init.method ?? request?.method ?? 'GET').toUpperCase()
    if (method === 'POST' && (pathname === '/api/releases/preview' || pathname === '/api/releases')) {
      return releasePost(pathname, request, init, signal)
    }
    if (method !== 'GET') return error('该离线接口仅供读取。', 405)
    if (pathname === '/api/auth/session') return json({
      setupRequired: false, user: { id: 1, username: '资源演示账号', isAdmin: false }, csrfToken,
    })
    if (pathname === '/api/releases') return releaseList(query)
    const batchPath = /^\/api\/releases\/([1-9]\d*)$/.exec(pathname)
    if (batchPath) {
      const batch = batches.get(Number(batchPath[1]))
      return batch ? json({ ...batch.summary, items: batch.rows }) : error('此演示批次不可见或已随会话结束。', 404)
    }
    if (pathname === '/api/me/scopes') return json({ clusters: scopes })
    if (pathname === '/api/diagnostics/search') return search(query)
    if (secretKeys.has(pathname)) return json({ keys: secretKeys.get(pathname) })
    if (pathname === '/api/alerts') return json({ counts: { active: 0, unacknowledged: 0, recovered: 0 },
      total: 0, choices: scopes.map(s => ({ clusterId: s.clusterId, clusterName: s.clusterName })), items: [] })
    const logPath = /^\/api\/inspection\/clusters\/(\d+)\/namespaces\/([^/]+)\/pods\/([^/]+)\/logs$/.exec(pathname)
    if (!logPath && !['/api/resources', '/api/diagnostics/resource'].includes(pathname)) {
      return error('此离线预览提供资源列表、对象详情、事件和示例日志。', 404)
    }
    const scope = scopes.find(s => String(s.clusterId) === (logPath?.[1] ?? query.get('clusterId')))
    const kind = logPath ? 'Pod' : query.get('kind')
    const ns = logPath ? decodeURIComponent(logPath[2]) : query.get('namespace') || ''
    if (!scope || (!scope.wholeCluster && (scopedKinds.has(kind) || (ns && !scope.namespaces.includes(ns))))) {
      return error('该示例集群或命名空间超出可见范围。', 404)
    }
    if (!Object.hasOwn(columns, kind)) return error('未知资源类型。', 400)
    if (scopedKinds.has(kind) && ns) return error('集群级资源不接受命名空间。', 400)
    const source = pathname === '/api/resources' ? listRecords : records
    const visible = source.filter(r => r.clusterId === scope.clusterId && r.kind === kind &&
      (scope.wholeCluster || scope.namespaces.includes(r.item.namespace)) && (!ns || r.item.namespace === ns))
    if (pathname === '/api/resources') return json({ columns: columns[kind],
      items: visible.map(r => r.item).sort((a, b) => a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name)),
      namespaces: spaces[scope.clusterId] })
    const name = logPath ? decodeURIComponent(logPath[3]) : query.get('name')
    const record = visible.find(r => r.item.name === name && r.item.namespace === ns)
    if (!record || record.item.uid !== query.get('uid')) return error('此实例已不可见或 UID 已变化。', logPath && record ? 409 : 404)
    return logPath ? logs(record, query) : detail(record, scope)
  }
}
