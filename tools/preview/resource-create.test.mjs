// 详细创建的本地夹具契约测试。使用支持 Web Crypto、Fetch 和 node:test 的 Node.js。
// 在仓库根执行 node --test tools/preview/resource-create.test.mjs。仅使用内存，断言失败时返回非零。
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import test from 'node:test'
import { createResourceFixture } from '../../tests/fixtures/resource-console.mjs'

const releases = '/api/releases'
const preview = `${releases}/preview`
const listPath = (kind, clusterId = 1, namespace = '') =>
  `/api/resources?${new URLSearchParams({ clusterId: String(clusterId), kind, namespace })}`
const versions = {
  Deployment: 'apps/v1', StatefulSet: 'apps/v1', DaemonSet: 'apps/v1', Job: 'batch/v1', CronJob: 'batch/v1',
  Ingress: 'networking.k8s.io/v1', NetworkPolicy: 'networking.k8s.io/v1', IngressClass: 'networking.k8s.io/v1',
  StorageClass: 'storage.k8s.io/v1',
}
const target = (clusterId, namespace) => ({ clusterId, namespace })
const doc = (kind, name, namespace, fields = {}) => ({
  yaml: JSON.stringify({ apiVersion: versions[kind] ?? 'v1', kind, metadata: { name, namespace }, ...fields }),
  createOnly: true,
})
const draft = (...documents) => ({ requestId: randomUUID(), targets: [target(1, 'commerce')], documents, choices: [] })
async function client() {
  const fetch = createResourceFixture()
  const session = await (await fetch('/api/auth/session')).json()
  assert.equal(session.user.isAdmin, false)
  const headers = { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrfToken }
  async function read(response, status) {
    const r = await response
    assert.equal(r.status, status)
    assert.equal(r.headers.get('Cache-Control'), 'no-store')
    return r.json()
  }
  return { fetch, headers, get: (path, status = 200) => read(fetch(path), status),
    post: (path, body, status = path === preview ? 200 : 202) =>
      read(fetch(path, { method: 'POST', headers, body: JSON.stringify(body) }), status) }
}

test('逐目标复核命名空间，回执与历史按最终权限分别投影', async () => {
  const c = await client()
  const body = draft(doc('Deployment', 'orders-api', 'platform'), doc('Service', 'console-ui', 'platform'),
    { ...doc('PersistentVolume', 'demo-volume'), clusterIds: [2] })
  body.targets.push(target(2, 'commerce'))
  const first = await c.post(preview, body)
  assert.deepEqual(first.items.map(i => [i.clusterId, i.ordinal, i.conflict, i.allowed, i.action]), [
    [1, 0, true, false, ''], [1, 1, true, false, ''], [2, 0, true, false, ''], [2, 1, true, false, ''], [2, 2, false, false, ''],
  ])
  assert.equal(first.items.at(-1).namespace, '')
  await c.post(releases, body, 409)
  assert.deepEqual((await c.get(releases)).batches, [])
  body.choices = [
    { clusterId: 1, ordinal: 0, namespace: 'commerce' }, { clusterId: 1, ordinal: 1, namespace: 'platform' },
    { clusterId: 2, ordinal: 0, namespace: 'platform' }, { clusterId: 2, ordinal: 1, namespace: 'commerce' },
  ]
  const { items } = await c.post(preview, body)
  assert.deepEqual(items.map(i => i.namespace), ['commerce', 'platform', 'platform', 'commerce', ''])
  assert.match(items[0].issue, /同名/)
  assert.equal(items[2].issue, '无权发布')
  assert.equal(items[3].action, 'create')
  const { id, skipped } = await c.post(releases, body)
  assert.deepEqual(skipped.map(i => [i.clusterId, i.ordinal]), [[2, 0], [2, 2]])
  const detail = await c.get(`${releases}/${id}`)
  assert.deepEqual(detail.items.map(i => [i.ordinal, i.status]), [[0, 'failed'], [1, 'submitted'], [1, 'submitted']])
  assert.deepEqual([detail.total, detail.submitted, detail.failed], [3, 2, 1])
  assert.equal(detail.items.every(i => i.progress.includes('演示') && i.uid === '' && i.mode === 'create'), true)
  const forbidden = draft(doc('ConfigMap', 'hidden'))
  forbidden.targets = [target(2, 'platform'), target(99, 'default')]
  const hidden = await c.post(releases, forbidden)
  assert.equal(hidden.skipped.length, 2)
  await c.get(`${releases}/${hidden.id}`, 404)
  assert.deepEqual((await c.get(releases)).batches.map(b => b.id), [id])
})

test('批量重试返回原回执，并发同名创建只有一批成功，批量发布只写回执', async () => {
  const c = await client()
  const body = draft(doc('Deployment', 'checkout-web'), doc('Service', 'checkout-web'))
  const other = { ...body, requestId: randomUUID() }
  const list = '/api/resources?clusterId=1&kind=Deployment&namespace=commerce'
  const original = await c.get(list)
  for (const b of [body, other]) assert.ok((await c.post(preview, b)).items.every(i => i.action === 'create' && !i.issue))
  const receipts = await Promise.all([body, other, body].map(b => c.post(releases, b)))
  assert.deepEqual(receipts[0], receipts[2])
  assert.notEqual(receipts[0].id, receipts[1].id)
  const details = await Promise.all(receipts.slice(0, 2).map(r => c.get(`${releases}/${r.id}`)))
  assert.deepEqual(details.map(d => d.submitted).sort(), [0, 2])
  assert.equal(details.find(d => d.failed).items.every(i => i.reason.includes('同名')), true)
  assert.equal((await c.post(preview, body)).items.every(i => i.issue.includes('同名')), true)
  await c.post(releases, { ...body, targets: [target(1, 'platform')] }, 409)
  const first = await c.get(`${releases}?limit=1`)
  assert.equal(first.batches.length, 1)
  assert.equal(first.nextBefore, first.batches[0].id)
  const last = await c.get(`${releases}?before=${first.nextBefore}&limit=1`)
  assert.deepEqual([last.batches.length, last.nextBefore], [1, 0])
  assert.deepEqual(await c.get(list), original)
})

test('单对象创建后按类型回读名称、作用域、实例标识和声明的展示列', async t => {
  const c = await client()
  const images = 'registry.example.invalid/app:2, redis:7'
  const privateText = randomUUID()
  const template = { spec: { containers: [
    { name: 'app', image: 'registry.example.invalid/app:2', env: [{ name: 'PRIVATE', value: privateText }] },
    { name: 'cache', image: 'redis:7' },
  ] } }
  const volume = { accessModes: ['ReadWriteOnce'], storageClassName: 'fast-block' }
  const cases = [
    ['Deployment', { spec: { replicas: 3, template } }, { '就绪': '—/3', '可用副本': '—', '镜像': images }],
    ['StatefulSet', { spec: { replicas: 0, template } }, { '就绪': '—/0', '已更新副本': '—', '镜像': images }],
    ['DaemonSet', { spec: { template } }, { '就绪': '—', '可用节点': '—', '镜像': images }],
    ['Job', { spec: { completions: 2, template } }, { '完成数': '—/2', '就绪 Pod': '—', '活跃 Pod': '—', '镜像': images }],
    ['CronJob', { spec: { schedule: '*/5 * * * *', jobTemplate: { spec: { template } } } },
      { '调度': '*/5 * * * *', '活跃任务': '—', '上次调度': '—', '镜像': images }],
    ['Service', { spec: { type: 'ClusterIP', ports: [{ port: 80 }, { port: 53, protocol: 'UDP' }] } },
      { '类型': 'ClusterIP', '集群 IP': '—', '端口': '80/TCP, 53/UDP' }],
    ['Ingress', { spec: { ingressClassName: 'nginx', rules: [{ host: '*.example.invalid' }, { http: {} }] } },
      { '入口类': 'nginx', '主机': '*.example.invalid, *' }],
    ['NetworkPolicy', { spec: { policyTypes: ['Ingress', 'Egress'], ingress: [{}], egress: [] } },
      { '策略类型': 'Ingress, Egress', '入站规则数': '1', '出站规则数': '0' }],
    ['IngressClass', { spec: { controller: 'k8s.io/ingress-nginx' } }, { '控制器': 'k8s.io/ingress-nginx' }],
    ['ConfigMap', { data: { one: privateText, two: 'another-value' }, binaryData: { blob: 'AAEC' }, immutable: true },
      { '文本项数': '2', '二进制项数': '1', '不可变': '是' }],
    ['PersistentVolumeClaim', { spec: { ...volume, resources: { requests: { storage: '3Gi' } } } },
      { '容量': '—', '访问模式': 'ReadWriteOnce', '存储类': 'fast-block' }],
    ['PersistentVolume', { spec: { ...volume, capacity: { storage: '3Gi' }, persistentVolumeReclaimPolicy: 'Retain' } },
      { '容量': '3Gi', '访问模式': 'ReadWriteOnce', '回收策略': 'Retain', '存储类': 'fast-block' }],
    ['StorageClass', { provisioner: 'csi.example.invalid', reclaimPolicy: 'Delete', volumeBindingMode: 'WaitForFirstConsumer',
      allowVolumeExpansion: true }, { '供应器': 'csi.example.invalid', '回收策略': 'Delete', '绑定模式': 'WaitForFirstConsumer', '允许扩容': '是' }],
  ]
  const uids = new Set()
  for (const [kind, fields, expected] of cases) await t.test(kind, async () => {
    const name = `new-${kind.toLowerCase()}`
    const namespace = ['IngressClass', 'PersistentVolume', 'StorageClass'].includes(kind) ? '' : 'commerce'
    const path = listPath(kind, 1, namespace)
    const before = await c.get(path)
    const inputUID = randomUUID()
    const body = draft(doc(kind, name, 'commerce', {
      ...fields, metadata: { name, namespace: 'commerce', uid: inputUID, creationTimestamp: '2000-01-01T00:00:00Z',
        annotations: { note: privateText } },
      status: { phase: 'Bound', readyReplicas: 3, availableReplicas: 3, succeeded: 2, capacity: { storage: '9Gi' } },
    }))
    const [planned] = (await c.post(preview, body)).items
    assert.deepEqual([planned.action, planned.issue], ['create', ''])
    assert.deepEqual(await c.get(path), before)
    const start = Date.now()
    const { id } = await c.post(releases, body)
    const batch = await c.get(`${releases}/${id}`)
    assert.equal(batch.items[0].status, 'submitted')
    const after = await c.get(path)
    assert.equal(JSON.stringify(after).includes(privateText), false, '私有字段进入了资源列表')
    assert.deepEqual(after.columns, Object.keys(expected))
    assert.deepEqual(after.items.filter(i => i.name !== name), before.items)
    const added = after.items.filter(i => i.name === name)
    assert.equal(added.length, 1)
    const [item] = added
    assert.deepEqual(item.cells, Object.values(expected))
    assert.deepEqual([item.namespace, item.status, item.tone], [namespace, '已创建', 'neutral'])
    assert.match(item.uid, /^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i)
    assert.ok(item.uid !== inputUID && !uids.has(item.uid) && before.items.every(i => i.uid !== item.uid))
    uids.add(item.uid)
    assert.equal(item.createdAt, batch.createdAt)
    assert.ok(Date.parse(item.createdAt) >= start && Date.parse(item.createdAt) <= Date.now())
    assert.deepEqual(await c.get(path), after)
  })
})

test('单对象并发创建与重试只插入成功的一行，并按集群、空间和离线会话隔离', async () => {
  const c = await client()
  const name = 'checkout-web'
  const path = listPath('Service', 2, 'staging')
  const original = await c.get(path)
  const bodies = [8080, 8081].map(port => ({
    ...draft(doc('Service', name, '', { spec: { type: 'NodePort', clusterIP: '2001:db8::1', ports: [{ port }] } })),
    targets: [target(2, 'staging')],
  }))
  for (const body of bodies) assert.equal((await c.post(preview, body)).items[0].issue, '')
  const [first, second, retry] = await Promise.all([bodies[0], bodies[1], bodies[0]].map(body => c.post(releases, body)))
  assert.deepEqual(first, retry)
  const results = await Promise.all([first, second].map(({ id }) => c.get(`${releases}/${id}`)))
  assert.deepEqual(results.map(r => r.submitted).sort(), [0, 1])
  assert.match(results.find(r => r.failed).items[0].reason, /同名/)
  const after = await c.get(path)
  const added = after.items.filter(i => i.name === name)
  assert.equal(added.length, 1)
  assert.deepEqual(added[0].cells, ['NodePort', '2001:db8::1', results[0].submitted ? '8080/TCP' : '8081/TCP'])
  assert.deepEqual(after.items.filter(i => i.name !== name), original.items)
  await c.post(releases, { ...bodies[1], requestId: bodies[0].requestId }, 409)
  assert.deepEqual(await c.get(path), after)
  assert.deepEqual((await c.get(listPath('Service', 2))).items.filter(i => i.name === name), added)
  for (const other of [listPath('Service', 2, 'commerce'), listPath('Service', 1), listPath('Deployment', 2)]) {
    assert.ok((await c.get(other)).items.every(i => i.name !== name))
  }
  const fresh = await client()
  assert.ok((await fresh.get(path)).items.every(i => i.name !== name))
  assert.equal((await fresh.post(preview, bodies[0])).items[0].issue, '')
})

test('自动命名采用最终确认的空间，越权、重名及未确认提交不会插入', async () => {
  const c = await client()
  const pool = listPath('ConfigMap', 2)
  const original = await c.get(pool)
  const forbidden = { ...draft(doc('ConfigMap', 'hidden-config')), targets: [target(2, 'platform')] }
  const denied = await c.post(releases, forbidden)
  assert.deepEqual(denied.skipped.map(i => [i.namespace, i.reason]), [['platform', '无权发布']])
  await c.get(`${releases}/${denied.id}`, 404)
  const duplicate = { ...draft(doc('ConfigMap', 'payment-features')), targets: [target(2, 'staging')] }
  const failed = await c.post(releases, duplicate)
  assert.match((await c.get(`${releases}/${failed.id}`)).items[0].reason, /同名/)
  const body = { ...draft(doc('ConfigMap', '', '', { metadata: { namespace: 'staging', generateName: 'generated-' } })),
    targets: [target(2, 'commerce')] }
  await c.post(releases, body, 409)
  assert.deepEqual(await c.get(pool), original)
  body.choices = [{ clusterId: 2, ordinal: 0, namespace: 'staging' }]
  const [plan] = (await c.post(preview, body)).items
  assert.match(plan.name, /^generated-[a-f0-9]{12}$/)
  await c.post(releases, body)
  const added = (await c.get(pool)).items.filter(i => !original.items.some(seed => seed.uid === i.uid))
  assert.deepEqual(added.map(i => [i.name, i.namespace, i.cells]), [[plan.name, 'staging', ['0', '0', '否']]])
})

test('多目标只展开到一项以及单项 apply、form 提交均保留原列表', async () => {
  const c = await client()
  const path = listPath('ConfigMap')
  const original = await c.get(path)
  const multi = draft({ ...doc('ConfigMap', 'batch-only'), clusterIds: [1] })
  multi.targets.push(target(2, 'commerce'))
  const apply = draft({ ...doc('ConfigMap', 'apply-only'), createOnly: false })
  const form = draft({ ...doc('ConfigMap', 'orders-runtime'), createOnly: false, form: true })
  for (const body of [multi, apply, form]) {
    const { id } = await c.post(releases, body)
    assert.equal((await c.get(`${releases}/${id}`)).submitted, 1)
    assert.deepEqual(await c.get(path), original)
  }
})

test('Secret 只留键名和遮盖符，原值、编码及复制进注解的值均不进入返回体', async () => {
  const c = await client()
  const value = randomUUID()
  const encoded = Buffer.from(value).toString('base64')
  const body = draft(doc('Secret', 'credentials', '', {
    metadata: { name: 'credentials', annotations: { copy: value } }, data: { binary: encoded }, stringData: { plain: value },
  }))
  const configs = listPath('ConfigMap', 1, 'commerce')
  const original = await c.get(configs)
  const p = await c.post(preview, body)
  const receipt = await c.post(releases, body)
  const detail = await c.get(`${releases}/${receipt.id}`)
  const secretList = await c.get(listPath('Secret', 1, 'commerce'), 400)
  const collection = await c.get('/api/inspection/clusters/1/namespaces/commerce/secrets', 404)
  const lookup = '/api/inspection/clusters/1/namespaces/commerce/secrets/credentials'
  assert.deepEqual(await c.get(lookup), { keys: ['binary', 'plain'] })
  const after = await c.get(configs)
  assert.deepEqual(after, original)
  for (const response of [p, receipt, detail, await c.get(releases), await c.post(releases, body), secretList, collection, after]) {
    const text = JSON.stringify(response)
    assert.equal(text.includes(value) || text.includes(encoded), false, 'Secret 原值进入了响应')
  }
  const history = detail.items[0].manifest
  assert.match(history, /binary: •{6}/)
  assert.match(history, /plain: •{6}/)
  assert.doesNotMatch(history, /"(data|stringData|annotations)"/)
  const changed = structuredClone(body)
  const manifest = JSON.parse(changed.documents[0].yaml)
  manifest.stringData.plain = randomUUID()
  changed.documents[0].yaml = JSON.stringify(manifest)
  await c.post(releases, changed, 409)
  const fresh = await client()
  await fresh.get(lookup, 404)
  assert.deepEqual((await fresh.get(releases)).batches, [])
  await fresh.get(`${releases}/${receipt.id}`, 404)
  assert.equal((await fresh.post(preview, body)).items[0].issue, '')
  assert.match((await fresh.post(preview, draft(doc('Secret', 'registry-pull')))).items[0].issue, /同名/)
})

test('复杂 YAML、无效选择和未授权写入有明确错误，原 Secret 入口仍只读', async () => {
  const c = await client()
  const body = draft(doc('Service', 'sample'))
  const raw = structuredClone(body)
  raw.documents[0].yaml = 'kind: Service\nmetadata: &meta {name: sample}\n---\nkind: Secret\nmetadata: *meta'
  assert.match((await c.post(preview, raw, 400)).error, /JSON.*YAML.*多文档/)
  await c.post(releases, raw, 400)
  await c.post(preview, { ...body, choices: [{ clusterId: 1, ordinal: 0, namespace: 'commerce' }] }, 400)
  await c.post(preview, { ...body, documents: [...body.documents, ...body.documents] }, 400)
  await c.post(preview, draft(doc('Secret', 'invalid', '', { data: { key: 'invalid-encoding' } })), 400)
  await c.post(preview, draft(doc('Pod', 'outside-scope')), 400)
  assert.equal((await c.fetch(preview, { method: 'POST' })).status, 403)
  assert.equal((await c.fetch(preview, { method: 'POST', headers: { 'X-CSRF-Token': c.headers['X-CSRF-Token'] } })).status, 415)
  const keys = '/api/inspection/clusters/1/namespaces/commerce/secrets/registry-pull'
  assert.deepEqual(await c.get(keys), { keys: ['.dockerconfigjson'] })
  await c.post(`${keys}/reveal`, {}, 405)
  await c.get('/api/resources?clusterId=2&kind=Node', 404)
  await c.get('/api/resources?clusterId=1&kind=Secret', 400)
  await c.post('https://external.invalid/api/releases', body, 404)
  assert.deepEqual((await c.get(releases)).batches, [])
})

test('Request 对象、默认命名空间、集群级和自动命名资源', async () => {
  const c = await client()
  const body = draft(doc('ConfigMap', '', '', { metadata: { generateName: 'generated-' } }),
    doc('PersistentVolume', 'volume', 'ignored'))
  body.targets = [{ clusterId: 1 }]
  const res = await c.fetch(new Request(`https://fixture.invalid${preview}`, {
    method: 'POST', headers: c.headers, body: JSON.stringify(body),
  }))
  const { items } = await res.json()
  assert.match(items[0].name, /^generated-[a-f0-9]{12}$/)
  assert.deepEqual(items.map(i => [i.namespace, i.conflict, i.allowed]), [['default', false, true], ['', false, true]])
  const receipt = await c.post(releases, body)
  const rows = (await c.get(`${releases}/${receipt.id}`)).items
  assert.deepEqual(rows.map(i => i.name), items.map(i => i.name))
  assert.deepEqual(JSON.parse(rows[0].manifest).metadata, { name: items[0].name, namespace: 'default' })
  assert.deepEqual(JSON.parse(rows[1].manifest).metadata, { name: 'volume' })
})
