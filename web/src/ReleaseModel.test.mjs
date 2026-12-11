import assert from 'node:assert/strict'
import test from 'node:test'
import { accessDocument, diagnosticLink, emptyAccess, emptyWorkload, formDocuments, hasScope, retryDraft,
  retryPreviewIssue, retrySource, visibleItems, workloadDocument, workloadKinds } from './ReleaseModel.ts'

const workload = { ...emptyWorkload, name: 'orders', container: 'sidecar', image: 'example.test/orders:v2' }
const scopes = [
  { clusterId: 1, clusterName: 'east', wholeCluster: false, namespaces: ['qa', 'test'] },
  { clusterId: 2, clusterName: 'west', wholeCluster: true, namespaces: [] },
]
const row = { clusterId: 1, id: 1, ordinal: 0, name: 'orders', kind: 'Deployment', namespace: 'qa', mode: 'form',
  status: 'submitted', uid: 'instance-1', manifest: workloadDocument(workload).yaml }

test('all five workload patches identify exactly one named container and omit untouched fields', () => {
  for (const kind of workloadKinds) {
    const docs = formDocuments({ ...workload, kind }, emptyAccess, emptyAccess)
    assert.equal(docs.length, 1)
    assert.equal(docs[0].form, true)
    const manifest = JSON.parse(docs[0].yaml)
    const spec = { template: { spec: { containers: [{ name: 'sidecar', image: workload.image }] } } }
    assert.deepEqual(manifest, { apiVersion: ['Job', 'CronJob'].includes(kind) ? 'batch/v1' : 'apps/v1',
      kind, metadata: { name: 'orders' }, spec: kind === 'CronJob' ? { jobTemplate: { spec } } : spec })
  }
  for (const key of ['name', 'container', 'image']) assert.throws(() => workloadDocument({ ...workload, [key]: ' ' }))
})

test('explicit zero, command arguments, strategy, schedule and job settings use the fields for their kind', () => {
  const spec = (kind, extra) => JSON.parse(workloadDocument({ ...workload, kind, ...extra }).yaml).spec
  const deployment = spec('Deployment', { replicas: '0', strategy: 'Recreate', command: '/bin/tool\none argument with spaces' })
  assert.equal(deployment.replicas, 0)
  assert.deepEqual(deployment.strategy, { type: 'Recreate' })
  assert.deepEqual(deployment.template.spec.containers[0].command, ['/bin/tool', 'one argument with spaces'])
  assert.equal(spec('StatefulSet', { serviceName: 'orders-headless' }).serviceName, 'orders-headless')
  const daemon = spec('DaemonSet', { replicas: '3', strategy: 'OnDelete' })
  assert.equal(daemon.replicas, undefined)
  assert.equal(daemon.updateStrategy.type, 'OnDelete')
  const cron = spec('CronJob', { schedule: '*/5 * * * *', completions: '2', parallelism: '0' })
  assert.equal(cron.schedule, '*/5 * * * *')
  assert.equal(cron.jobTemplate.spec.parallelism, 0)
  assert.equal(cron.jobTemplate.spec.completions, 2)
  assert.throws(() => spec('Deployment', { replicas: '-1' }))
})

test('Service and Ingress independently support a form or an unchanged YAML document', () => {
  const service = { ...emptyAccess, enabled: true, name: 'orders', selector: 'app=orders,tier=api', port: '80', targetPort: 'http' }
  const ingress = { ...emptyAccess, enabled: true, name: 'edge', host: 'qa.example.test', path: '/health', pathType: 'Exact',
    backend: 'existing-service', port: 'web' }
  assert.deepEqual(JSON.parse(accessDocument('Service', service).yaml).spec,
    { selector: { app: 'orders', tier: 'api' }, ports: [{ port: 80, targetPort: 'http' }] })
  const route = JSON.parse(formDocuments(workload, emptyAccess, ingress)[1].yaml)
  assert.equal(route.spec.rules[0].host, ingress.host)
  assert.deepEqual(route.spec.rules[0].http.paths[0], { path: '/health', pathType: 'Exact',
    backend: { service: { name: 'existing-service', port: { name: 'web' } } } })
  assert.throws(() => accessDocument('Ingress', { ...ingress, backend: '' }))
  const raw = { ...emptyAccess, enabled: true, mode: 'yaml', yaml: 'kind: Ingress\n' }
  assert.deepEqual(formDocuments(workload, service, raw).map(doc => doc.form), [true, true, undefined])
  assert.deepEqual(formDocuments(workload, service, raw)[2], { yaml: raw.yaml })
})

test('shared history is scoped by location, including an earlier denied receipt when access is granted', () => {
  const denied = { ...row, id: 2, status: 'denied' }
  const clusterScoped = { ...row, kind: 'StorageClass', namespace: '' }
  assert.deepEqual(visibleItems([row, denied, { ...row, namespace: 'private' }, clusterScoped], scopes), [row, denied])
  assert.equal(hasScope(scopes, { ...clusterScoped, clusterId: 2 }), true)
  assert.deepEqual(visibleItems([row, denied], []), [])
})

test('selective retry never builds a cross product, preserves form patch mode, and requires fresh Secret input', () => {
  const raw = 'apiVersion: v1\nkind: ConfigMap\ndata:\n  note: |+\n    keep final line\n\n'
  const config = { ...row, kind: 'ConfigMap', mode: 'apply', id: 2, manifest: raw, namespace: 'test' }
  const secret = { ...row, id: 3, clusterId: 2, namespace: 'prod', kind: 'Secret', mode: 'apply', manifest: 'data:\n  token: ••••••\n' }
  assert.equal(retrySource(secret), '')
  assert.throws(() => retryDraft([secret], {}))
  assert.throws(() => retryDraft([secret], { 3: secret.manifest }))
  const fresh = 'apiVersion: v1\nkind: Secret\nmetadata: {name: orders}\nstringData: {token: fixture}\n'
  const draft = retryDraft([row, config, secret], { 3: fresh })
  assert.deepEqual(draft.targets, [{ clusterId: 1, namespace: 'qa' }, { clusterId: 2, namespace: 'prod' }])
  assert.deepEqual(draft.documents, [{ yaml: row.manifest, form: true, clusterIds: [1] },
    { yaml: raw, clusterIds: [1] }, { yaml: fresh, clusterIds: [2] }])
  assert.equal(retryPreviewIssue([row, config, secret], [{ ...row, ordinal: 0 }, { ...secret, ordinal: 2 },
    { ...config, ordinal: 1, conflict: true, defaultNamespace: 'qa', explicitNamespace: 'test' }]), '')
  assert.ok(retryPreviewIssue([config], [{ ...config, namespace: 'qa', ordinal: 0 }]))
  assert.ok(retryPreviewIssue([row], [row, config]))
  assert.ok(retryPreviewIssue([row, config], [row, row]))
  assert.ok(retryPreviewIssue([row], [{ ...row, clusterId: 2 }]))
})

test('a workload with a known UID links to that instance, a failed creation links to a scoped search', () => {
  assert.match(diagnosticLink(row), /^#resource\?/)
  assert.match(diagnosticLink({ ...row, uid: '' }), /#overview\?clusterId=1&namespace=qa&kind=Deployment&q=orders/)
  assert.equal(diagnosticLink({ ...row, kind: 'NetworkPolicy' }), '')
})

test('retry of a generated name is create-only at the original name and target', () => {
  const name = 'orders-task-a19dcf012345'
  const yaml = `apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: ${name}\n  namespace: qa\n`
  const generated = { ...row, kind: 'Job', name, mode: 'create', manifest: yaml }
  assert.deepEqual(retryDraft([generated], {}).documents, [{ yaml, createOnly: true, clusterIds: [1] }])
  assert.ok(retryPreviewIssue([generated], [{ ...generated, name: 'orders-task-different' }]))
})
