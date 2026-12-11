// 离线核验字段目录。项目根目录用 Node.js 24 执行 node --test tools/schema/catalog.test.mjs。
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { resolveSchema, roots, schemas, schemaSource, schemaVersion } from '../../web/src/createSchema.ts'

function field(kind, path) {
  let node = schemas[roots[kind]]
  for (const key of path.replaceAll('[]', '.[]').split('.')) {
    if (!node) return undefined
    const schema = resolveSchema(node)
    if (key === '[]') node = schema.items
    else if (key === '*') node = schema.additionalProperties
    else node = schema.properties?.[key]
  }
  return node && resolveSchema(node)
}

test('14 个根与实际发布白名单一致，5 份文档带有来源哈希', () => {
  const go = readFileSync(new URL('../../release_plan.go', import.meta.url), 'utf8')
  const table = go.match(/var releaseResources = map\[string\]releaseResource\{([\s\S]*?)\r?\n\}/)[1]
  const kinds = Array.from(table.matchAll(/^\s*"(\w+)"\s*:/gm), match => match[1])
  assert.equal(kinds.length, 14)
  assert.deepEqual(Object.keys(roots).sort(), kinds.sort())
  assert.equal(schemaVersion, 'v1.37.0')
  assert.equal(Object.keys(schemaSource.documents).length, 5)
  for (const [group, url] of Object.entries(schemaSource.documents)) {
    assert.equal(url.split('?')[0], `${schemaSource.discovery}/${group}`)
    assert.match(url, /\?hash=[0-9A-F]+$/)
  }
})

test('14 种资源共 5,263 条具名属性路径，深层字段、数组项和字典值可从根解析', () => {
  // 与 v1.37.0 各组版本独立逐字段比对的结果。[] 和动态字典键各用一个占位符。
  function fieldCount(node) {
    const schema = resolveSchema(node)
    let count = 0
    for (const child of Object.values(schema.properties ?? {})) count += 1 + fieldCount(child)
    if (schema.items) count += fieldCount(schema.items)
    if (schema.additionalProperties) count += fieldCount(schema.additionalProperties)
    return count
  }
  const samples = [
    ['Deployment', 936, 'spec.template.spec.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[].matchExpressions[].values[]', 'string'],
    ['StatefulSet', 978, 'spec.volumeClaimTemplates[].spec.resources.requests.*', 'quantity'],
    ['DaemonSet', 933, 'spec.template.spec.volumes[].projected.sources[].serviceAccountToken.expirationSeconds', 'int64'],
    ['Job', 967, 'spec.podFailurePolicy.rules[].onExitCodes.values[]', 'int32'],
    ['CronJob', 979, 'spec.jobTemplate.spec.template.spec.containers[].env[].valueFrom.secretKeyRef.key', 'string'],
    ['Service', 43, 'spec.ports[].targetPort', 'int-or-string'],
    ['Ingress', 45, 'spec.rules[].http.paths[].backend.service.port.number', 'int32'],
    ['ConfigMap', 17, 'binaryData.*', 'byte'],
    ['Secret', 18, 'stringData.*', 'string'],
    ['PersistentVolumeClaim', 38, 'spec.dataSourceRef.kind', 'string'],
    ['NetworkPolicy', 64, 'spec.ingress[].from[].namespaceSelector.matchExpressions[].values[]', 'string'],
    ['PersistentVolume', 201, 'spec.csi.controllerPublishSecretRef.namespace', 'string'],
    ['StorageClass', 23, 'allowedTopologies[].matchLabelExpressions[].values[]', 'string'],
    ['IngressClass', 21, 'spec.parameters.scope', 'string'],
  ]
  assert.deepEqual(samples.map(([kind]) => kind).sort(), Object.keys(roots).sort())
  for (const [kind, count, path, expected] of samples) {
    assert.equal(fieldCount(schemas[roots[kind]]), count, kind)
    const node = field(kind, path)
    assert.equal(node?.format ?? node?.type, expected, `${kind}.${path}`)
  }
})

test('联合类型、枚举、必填和字节格式保留源规范中的取值', () => {
  const port = field('Service', 'spec.ports[].targetPort')
  assert.equal(port.intOrString, true)
  assert.deepEqual(port.oneOf, [{ type: 'integer' }, { type: 'string' }])
  for (const node of [field('Deployment', 'spec.strategy.rollingUpdate.maxUnavailable'), field('NetworkPolicy', 'spec.egress[].ports[].port')]) {
    assert.equal(node.intOrString, true)
    assert.deepEqual(node.oneOf, port.oneOf)
    assert.notEqual(node.description, port.description)
  }

  const quantity = field('PersistentVolume', 'spec.capacity.*')
  assert.equal(quantity.format, 'quantity')
  assert.deepEqual(quantity.oneOf, [{ type: 'string' }, { type: 'number' }])
  assert.deepEqual(field('Deployment', 'spec.template.spec.containers[].resources.limits.*'), quantity)
  assert.deepEqual(field('Secret', 'data.*'), { type: 'string', format: 'byte' })
  assert.deepEqual(field('Service', 'spec.ports[]').required, ['port'])
  assert.deepEqual(field('Service', 'spec.ports[].protocol').enum, ['SCTP', 'TCP', 'UDP'])
  assert.deepEqual(field('Ingress', 'spec.rules[].http.paths[]').required, ['pathType', 'backend'])
  assert.deepEqual(field('NetworkPolicy', 'spec.policyTypes[]').enum, ['Egress', 'Ingress'])
})

test('清单、模板和引用分别使用对应的创建边界', () => {
  const writable = ['annotations', 'finalizers', 'generateName', 'labels', 'name', 'namespace', 'ownerReferences']
  const clusterScoped = ['IngressClass', 'PersistentVolume', 'StorageClass']
  for (const [kind, name] of Object.entries(roots)) {
    for (const key of ['apiVersion', 'kind', 'status']) assert.ok(!Object.hasOwn(schemas[name].properties, key))
    const expected = clusterScoped.includes(kind) ? writable.filter(key => key !== 'namespace') : writable
    assert.deepEqual(Object.keys(field(kind, 'metadata').properties).sort(), expected)
  }
  for (const kind of ['Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob']) {
    const template = kind === 'CronJob' ? 'spec.jobTemplate.spec.template' : 'spec.template'
    assert.equal(field(kind, `${template}.spec.ephemeralContainers`), undefined)
    assert.equal(field(kind, `${template}.spec.initContainers[].volumeMounts[].readOnly`).type, 'boolean')
    assert.deepEqual(Object.keys(field(kind, `${template}.metadata`).properties).sort(), ['annotations', 'finalizers', 'labels'])
  }
  assert.deepEqual(Object.keys(field('CronJob', 'spec.jobTemplate.metadata').properties).sort(), ['annotations', 'labels'])

  const claim = field('StatefulSet', 'spec.volumeClaimTemplates[]')
  assert.deepEqual(claim.properties.spec, schemas[roots.PersistentVolumeClaim].properties.spec)
  assert.deepEqual(Object.keys(claim.properties).sort(), ['metadata', 'spec'])
  assert.deepEqual(Object.keys(field('StatefulSet', 'spec.volumeClaimTemplates[].metadata').properties).sort(),
    ['annotations', 'finalizers', 'labels', 'name', 'ownerReferences'])
  const ephemeral = 'spec.template.spec.volumes[].ephemeral.volumeClaimTemplate.metadata'
  assert.deepEqual(Object.keys(field('Deployment', ephemeral).properties).sort(), ['annotations', 'labels'])
  assert.deepEqual(field('Deployment', `${ephemeral}.labels.*`), { type: 'string' })
  assert.deepEqual(field('ConfigMap', 'metadata.ownerReferences[]').required, ['apiVersion', 'kind', 'name', 'uid'])
  assert.equal(field('PersistentVolume', 'spec.claimRef.resourceVersion').type, 'string')
})

test('字段短说明可直接用于 title，引用保留位置语义，许可随目录交付', () => {
  const source = schemaSource.attribution
  assert.equal(source.license, 'Apache-2.0')
  assert.equal(source.descriptionLanguage, 'en')
  const license = readFileSync(new URL('./LICENSE.kubernetes.txt', import.meta.url), 'utf8').replaceAll('\r\n', '\n')
  assert.equal(source.licenseText, license)
  assert.equal(schemas[Symbol.for('kubeatlas.openapi.source')], schemaSource)
  assert.match(source.copyright, /The Kubernetes Authors/)
  for (const [name, model] of Object.entries(schemas)) {
    for (const [key, node] of Object.entries(model.properties ?? {})) {
      assert.ok(node.description?.length > 0 && node.description.length <= source.descriptionMaxLength, `${name}.${key}`)
    }
  }
  assert.match(field('Secret', 'data').description, /base64/)
  assert.match(field('Service', 'spec.ports[].targetPort').description, /pods targeted by the service/)
  assert.match(field('Deployment', 'spec.template.spec.containers[].image').description, /[Cc]ontainer image/)
  assert.match(field('PersistentVolume', 'spec.capacity.*').description, /fixed-point/)
})

test('所有导出模型均从根可达，每个引用和必填属性均有定义', () => {
  const visited = new Set()
  function visitName(name) {
    assert.ok(Object.hasOwn(schemas, name), name)
    if (visited.has(name)) return
    visited.add(name)
    walk(schemas[name])
  }
  function walk(node) {
    if (node.ref) visitName(node.ref)
    const resolved = resolveSchema(node)
    for (const key of resolved.required ?? []) assert.ok(Object.hasOwn(resolved.properties, key), key)
    if (node.type === 'array') assert.ok(node.items)
    for (const child of Object.values(node.properties ?? {})) walk(child)
    if (node.items) walk(node.items)
    if (node.additionalProperties) walk(node.additionalProperties)
    for (const variant of node.oneOf ?? []) walk(variant)
  }
  for (const name of Object.values(roots)) visitName(name)
  assert.deepEqual([...visited].sort(), Object.keys(schemas).sort())
  assert.equal(visited.size, 192)
  const fields = Object.values(schemas).reduce((n, s) => n + Object.keys(s.properties ?? {}).length, 0)
  assert.equal(fields, 803)
})
