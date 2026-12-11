export const resourceGroups = [
  { title: '工作负载', icon: 'layers', kinds: [
    ['Pod', 'Pods', '容器组'], ['Deployment', 'Deployments', '部署'], ['StatefulSet', 'StatefulSets', '有状态副本集'],
    ['DaemonSet', 'DaemonSets', '守护进程集'], ['Job', 'Jobs', '任务'], ['CronJob', 'CronJobs', '定时任务'],
  ] },
  { title: '网络', icon: 'network', kinds: [
    ['Service', 'Services', '服务'], ['Ingress', 'Ingresses', '入口'], ['NetworkPolicy', 'NetworkPolicies', '网络策略'],
    ['IngressClass', 'IngressClasses', '入口类'],
  ] },
  { title: '配置', icon: 'sliders', kinds: [['ConfigMap', 'ConfigMaps', '配置映射'], ['Secret', 'Secrets', '密钥']] },
  { title: '存储', icon: 'database', kinds: [
    ['PersistentVolumeClaim', 'PersistentVolumeClaims', '持久卷声明'], ['PersistentVolume', 'PersistentVolumes', '持久卷'],
    ['StorageClass', 'StorageClasses', '存储类'],
  ] },
  { title: '集群资源', icon: 'nodes', kinds: [['Node', 'Nodes', '节点'], ['Namespace', 'Namespaces', '命名空间']] },
] as const

export const resourceKinds = resourceGroups.flatMap(group => group.kinds.map(([kind, plural, label]) => ({
  kind, plural, label, group: group.title, icon: group.icon,
})))
export type ResourceType = typeof resourceKinds[number]
export const defaultResource = resourceKinds[0]

export function clusterScoped(kind: string) {
  return ['Node', 'Namespace', 'StorageClass', 'PersistentVolume', 'IngressClass'].includes(kind)
}

export function resourceHash(kind: string, clusterId: number, namespace = '', object?: { name: string; uid: string }) {
  const query = new URLSearchParams({ kind })
  if (clusterId) query.set('clusterId', String(clusterId))
  if (namespace && !clusterScoped(kind)) query.set('namespace', namespace)
  if (object) {
    query.set('name', object.name)
    query.set('uid', object.uid)
  }
  return `#resources?${query}`
}
