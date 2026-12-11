// 创建表单模型专项。由 python -B deploy/acceptance/create_forms.py 使用本地 Node 和
// web 的 Rolldown 编译运行。输入和输出只经过父进程管道，包含本轮合成 Secret。
import { readFileSync } from 'node:fs'
import { isDeepStrictEqual } from 'node:util'
import { createKinds, creationDocument, fieldSchema, manifestYAML, newManifest, previewManifest,
  setField } from '../web/src/createManifest.ts'

if (process.stdin.isTTY || process.stdout.isTTY) throw new Error('请通过 create_forms.py 运行')
const { namespace, ownerLabel, markers } = JSON.parse(readFileSync(0, 'utf8'))
const clusterKinds = new Set(['PersistentVolume', 'StorageClass', 'IngressClass'])
const mask = '••••••'
const image = 'example.invalid/forms/app:1'
const pod = 'spec.template.spec'
const app = `${pod}.containers.0`

// 每项都是表单输入路径与用户输入值。未填写的字段交给产品模型和 API Server。
function entries(kind, variant) {
  const deep = variant === 'deep'
  const name = k => `${variant}-${k.toLowerCase()}`
  switch (kind) {
    case 'Deployment':
      return [[`${app}.image`, image], ...(deep ? [
        ['spec.replicas', 0], ['spec.revisionHistoryLimit', 0],
        [`${pod}.automountServiceAccountToken`, false], [`${pod}.terminationGracePeriodSeconds`, 0],
        [`${app}.ports.0.name`, 'http'], [`${app}.ports.0.containerPort`, 8080],
        [`${app}.readinessProbe.httpGet.path`, '/ready'], [`${app}.readinessProbe.httpGet.port`, 'http'],
        [`${app}.livenessProbe.tcpSocket.port`, 8080], [`${app}.startupProbe.exec.command`, ['test', '-f', '/tmp/ready']],
        [`${app}.env.0.name`, 'FEATURE_FLAG'], [`${app}.env.0.value`, 'false'],
        [`${app}.env.1.name`, 'CONFIG_VALUE'], [`${app}.env.1.valueFrom.configMapKeyRef.name`, name('ConfigMap')],
        [`${app}.env.1.valueFrom.configMapKeyRef.key`, 'flag'], [`${app}.env.1.valueFrom.configMapKeyRef.optional`, false],
        [`${app}.resources.requests.cpu`, '125m'], [`${app}.resources.requests.memory`, '32Mi'],
        [`${app}.resources.limits.memory`, '64Mi'],
        [`${app}.volumeMounts.0.name`, 'state'], [`${app}.volumeMounts.0.mountPath`, '/state'],
        [`${pod}.volumes.0.name`, 'state'], [`${pod}.volumes.0.persistentVolumeClaim.claimName`, name('PersistentVolumeClaim')],
        [`${pod}.volumes.1.name`, 'settings'], [`${pod}.volumes.1.configMap.name`, name('ConfigMap')],
        [`${pod}.containers.1.name`, 'sidecar'], [`${pod}.containers.1.image`, 'example.invalid/forms/helper:2'],
        [`${pod}.containers.1.volumeMounts.0.name`, 'settings'], [`${pod}.containers.1.volumeMounts.0.mountPath`, '/etc/forms'],
        [`${pod}.initContainers.0.name`, 'prepare'], [`${pod}.initContainers.0.image`, image],
      ] : [])]
    case 'StatefulSet':
      return [[`${app}.image`, image], ['spec.serviceName', name('Service')], ...(deep ? [
        ['spec.ordinals.start', 2], ['spec.volumeClaimTemplates.0.metadata.name', 'work'],
        ['spec.volumeClaimTemplates.0.spec.accessModes', ['ReadWriteOnce']],
        ['spec.volumeClaimTemplates.0.spec.resources.requests.storage', '2Gi'],
        ['spec.volumeClaimTemplates.0.spec.storageClassName', name('StorageClass')],
        [`${app}.volumeMounts.0.name`, 'work'], [`${app}.volumeMounts.0.mountPath`, '/work'],
      ] : [])]
    case 'DaemonSet':
      return [[`${app}.image`, image], ...(deep ? [
        ['spec.updateStrategy.rollingUpdate.maxUnavailable', '25%'], ['spec.revisionHistoryLimit', 0],
        [[...pod.split('.'), 'nodeSelector', 'kubernetes.io/os'], 'linux'],
      ] : [])]
    case 'Job':
      return [[`${app}.image`, image], ...(deep ? [
        ['spec.completions', 1], ['spec.parallelism', 0], ['spec.backoffLimit', 0], ['spec.suspend', false],
      ] : [])]
    case 'CronJob':
      return [['spec.jobTemplate.spec.template.spec.containers.0.image', image], ['spec.schedule', '*/5 * * * *'],
        ...(deep ? [['spec.timeZone', 'Etc/UTC'], ['spec.concurrencyPolicy', 'Forbid'], ['spec.suspend', false],
          ['spec.successfulJobsHistoryLimit', 0], ['spec.jobTemplate.spec.backoffLimit', 0]] : [])]
    case 'Service':
      return deep ? [['spec.clusterIP', 'None'], ['spec.selector.app', name('Deployment')],
        ['spec.ports.0.name', 'http'], ['spec.ports.0.targetPort', 'http'],
        ['spec.ports.1.name', 'metrics'], ['spec.ports.1.port', 9090], ['spec.ports.1.targetPort', 9091]] : []
    case 'Ingress': {
      const first = 'spec.rules.0.http.paths.0.backend.service'
      const second = 'spec.rules.1.http.paths.0'
      return [[`${first}.name`, name('Service')], ...(deep ? [
        ['spec.ingressClassName', name('IngressClass')], ['spec.rules.0.host', 'app.example.invalid'],
        ['spec.rules.1.host', 'metrics.example.invalid'], [`${second}.path`, '/metrics'], [`${second}.pathType`, 'Exact'],
        [`${second}.backend.service.name`, name('Service')], [`${second}.backend.service.port.name`, 'metrics'],
        ['spec.tls.0.hosts', ['app.example.invalid', 'metrics.example.invalid']], ['spec.tls.0.secretName', 'forms-tls'],
      ] : [])]
    }
    case 'IngressClass':
      return [['spec.controller', 'example.invalid/ingress'], ...(deep ? [
        ['spec.parameters.apiGroup', 'example.invalid'], ['spec.parameters.kind', 'IngressSettings'],
        ['spec.parameters.name', 'settings'], ['spec.parameters.scope', 'Namespace'], ['spec.parameters.namespace', namespace],
      ] : [])]
    case 'NetworkPolicy':
      return deep ? [['spec.podSelector.matchLabels.app', name('Deployment')], ['spec.policyTypes', ['Ingress', 'Egress']],
        ['spec.ingress.0.from.0.namespaceSelector.matchLabels.team', 'qa'], ['spec.ingress.0.from.0.podSelector.matchLabels.role', 'client'],
        ['spec.ingress.0.ports.0.port', 'http'], ['spec.egress.0.to.0.ipBlock.cidr', '192.0.2.0/24'],
        ['spec.egress.0.to.0.ipBlock.except', ['192.0.2.128/25']], ['spec.egress.0.ports.0.port', 8000],
        ['spec.egress.0.ports.0.endPort', 8010]] : [['spec.podSelector', {}]]
    case 'PersistentVolumeClaim':
      return deep ? [['spec.resources.requests.storage', '2Gi'], ['spec.storageClassName', name('StorageClass')],
        ['spec.volumeMode', 'Filesystem'], ['spec.selector.matchLabels.media', 'ssd']] : []
    case 'PersistentVolume':
      return deep ? [['metadata.labels.media', 'ssd'], ['spec.capacity.storage', '2Gi'], ['spec.storageClassName', name('StorageClass')],
        ['spec.volumeMode', 'Filesystem'], ['spec.csi.driver', 'csi.example.invalid'], ['spec.csi.volumeHandle', 'forms-volume'],
        ['spec.csi.fsType', 'ext4'], ['spec.csi.volumeAttributes.compression', 'off'], ['spec.mountOptions', ['noatime']]]
        : [['spec.nfs.server', '192.0.2.10'], ['spec.nfs.path', '/exports/forms']]
    case 'StorageClass':
      return [['provisioner', 'csi.example.invalid'], ...(deep ? [['volumeBindingMode', 'WaitForFirstConsumer'],
        ['reclaimPolicy', 'Retain'], ['allowVolumeExpansion', false], ['parameters.encrypted', 'false'],
        ['allowedTopologies.0.matchLabelExpressions.0.key', 'topology.kubernetes.io/zone'],
        ['allowedTopologies.0.matchLabelExpressions.0.values', ['zone-a', 'zone-b']]] : [])]
    case 'ConfigMap':
      return deep ? [['data.flag', 'false'], ['data.ON', 'on'], ['data.number', '001'], ['data.zero', '0'],
        ['data.date', '2026-12-11'], ['data.none', 'null'], ['data.empty', ''], ['binaryData.blob', 'AAEC'],
        ['immutable', false]] : []
    case 'Secret':
      return deep ? [['stringData.text', markers.text], ['data.blob', markers.binary64],
        ['data.overlap', markers.binary64], ['stringData.overlap', markers.text],
        [['metadata', 'annotations', 'forms.example.invalid/note'], markers.note], ['immutable', false]] : []
    default: throw new Error(`缺少 ${kind} 的验收用例`)
  }
}

function check(ok, message) {
  if (!ok) throw new Error(message)
}

function generate(kind, variant) {
  const edits = [['metadata.name', `${variant}-${kind.toLowerCase()}`], [['metadata', 'labels', ownerLabel], namespace]]
  if (!clusterKinds.has(kind)) edits.push(['metadata.namespace', namespace])
  edits.push(...entries(kind, variant))
  let draft = newManifest(kind)
  const fields = edits.map(([key, value]) => {
    const path = Array.isArray(key) ? key : key.split('.').map(s => /^\d+$/.test(s) ? Number(s) : s)
    check(fieldSchema(kind, path), `表单 schema 缺少 ${kind}.${path.join('.')}`)
    draft = setField(draft, path, value)
    return { path, value }
  })
  const document = creationDocument(kind, draft)
  check(document.createOnly === true && !document.form, `${kind} 需要 createOnly 文档`)
  const manifest = JSON.parse(document.yaml)
  check(manifest.kind === kind, '输出 Kind 不匹配')
  for (const { path, value } of fields) {
    check(isDeepStrictEqual(path.reduce((obj, key) => obj?.[key], manifest), value), `输出字段失真 ${kind}.${path.join('.')}`)
  }
  if (['Deployment', 'StatefulSet', 'DaemonSet'].includes(kind)) {
    check(manifest.spec.selector.matchLabels.app === manifest.metadata.name
      && manifest.spec.template.metadata.labels.app === manifest.metadata.name, `${kind} 自动选择器未匹配模板`)
  }
  const preview = previewManifest(kind, draft)
  if (kind === 'Secret') {
    const expected = { apiVersion: 'v1', kind, metadata: { name: manifest.metadata.name, namespace }, type: 'Opaque' }
    if (variant === 'deep') Object.assign(expected, {
      immutable: false, data: { blob: mask, overlap: mask }, stringData: { text: mask, overlap: mask },
    })
    check(isDeepStrictEqual(preview, expected), 'Secret 预览遮盖或元数据筛选失败')
  } else {
    check(isDeepStrictEqual(preview, manifest), `${kind} 预览与创建文档不同`)
  }
  return { document, previewYAML: manifestYAML(preview), editedPaths: fields.map(f => f.path) }
}

const cases = []
for (const variant of ['minimal', 'deep']) {
  for (const kind of createKinds) {
    try {
      cases.push({ variant, kind, ...generate(kind, variant) })
    } catch (error) {
      cases.push({ variant, kind, error: error.message })
    }
  }
}
process.stdout.write(JSON.stringify(cases))
