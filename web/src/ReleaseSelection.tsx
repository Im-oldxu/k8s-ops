import { useCallback, useEffect, useState } from 'react'
import type { Scope } from './ScopePanels'
import { useLiveRead } from './useLiveRead'
import { ManifestInput } from './ReleaseEditor'
import { ReleaseFlow } from './ReleaseFlow'
import { ReadFeedback } from './ReleaseHistory'
import { objectParams, retryDraft, retrySource, targetsFor,
  type HistoryItem, type ObjectRef, type ReleaseActions, type Rollback } from './ReleaseModel'

export function RetryForm({ rows, scopes, ...actions }: ReleaseActions & { rows: HistoryItem[]; scopes: Scope[] }) {
  const [excluded, setExcluded] = useState<number[]>([])
  const [edits, setEdits] = useState<Record<number, string>>({})
  const selected = rows.filter(row => !excluded.includes(row.id))
  return <ReleaseFlow {...actions} scopes={scopes} retryItems={selected} disabled={!selected.length}
    contextKey={JSON.stringify(selected.map(row => row.id))} build={() => retryDraft(selected, edits)}>
    <section className="admin-panel"><h2>待重发资源</h2><p className="field-hint">每份清单只发往标注的集群和命名空间。</p>
      <ul className="release-rows">{rows.map(row => <li key={row.id}>
        <label className="release-check"><input type="checkbox" checked={!excluded.includes(row.id)}
          onChange={e => setExcluded(e.target.checked ? excluded.filter(id => id !== row.id) : [...excluded, row.id])} />
          <strong><bdi>{row.kind} / {row.name}</bdi></strong></label>
        <p className="field-hint">{row.clusterName} #{row.clusterId} / {row.namespace || '集群级'} · {
          row.mode === 'form' ? '表单局部更新' : row.mode === 'create' ? '按原名称仅新建' : 'YAML 清单'}</p>
        {!excluded.includes(row.id) && <>
          {row.kind === 'Secret' && <p className="admin-notice">请重新输入此 Secret 的完整清单和真实键值。</p>}
          <ManifestInput label={`${row.kind}/${row.name} 重发清单`} value={edits[row.id] ?? retrySource(row)}
            onValue={yaml => setEdits(previous => ({ ...previous, [row.id]: yaml }))} />
        </>}
      </li>)}</ul>
    </section>
  </ReleaseFlow>
}

type Revisions = { uid: string; resourceVersion: string; revisions: { revision: string; image: string }[] }
type Deployment = ObjectRef & { clusterName: string }
type SetRevision = (key: string, value?: Rollback) => void

function RevisionSelect({ deployment: d, selection, onPick, onSessionExpired }: {
  deployment: Deployment; selection?: Rollback; onPick: SetRevision; onSessionExpired: () => void
}) {
  const key = objectParams(d).toString()
  const view = useLiveRead<Revisions>(`/api/releases/revisions?${key}`, onSessionExpired)
  const versions = view.data?.uid === d.uid && view.data.resourceVersion ? view.data : undefined
  const valid = selection && versions?.resourceVersion === selection.resourceVersion &&
    versions.revisions.some(item => item.revision === selection.revision)
  const [changed, setChanged] = useState(false)
  useEffect(() => {
    if (selection && !valid) {
      setChanged(true)
      onPick(key)
    }
  }, [selection, valid, key, onPick])
  if (!view.data) return <li><ReadFeedback {...view} loading="正在读取 Deployment 修订…" /></li>
  if (!versions) return <li><p className="admin-notice" role="alert">Deployment 实例已变化，请从当前详情重新选择。</p></li>
  return <li><strong><bdi>{d.clusterName} #{d.clusterId} / {d.namespace} / {d.name}</bdi></strong>
    {changed && <p className="admin-notice" role="status">对象或修订已变化，请重新选版。</p>}
    {versions.revisions.length ? <label className="admin-field">目标修订 · {d.name}
      <select value={valid ? selection.revision : ''} onChange={e => {
        const revision = e.target.value
        setChanged(false)
        onPick(key, revision ? { clusterId: d.clusterId, name: d.name, namespace: d.namespace,
          uid: versions.uid, resourceVersion: versions.resourceVersion, revision } : undefined)
      }}><option value="">选择历史版本</option>
        {versions.revisions.map(entry => <option key={entry.revision} value={entry.revision}>
          修订 {entry.revision}{entry.image && ` · ${entry.image}`}</option>)}</select>
    </label> : <p className="field-hint">此 Deployment 暂无可用的历史修订。</p>}
  </li>
}

export function RollbackForm({ deployments, scopes, ...actions }: ReleaseActions & { deployments: Deployment[]; scopes: Scope[] }) {
  const [picks, setPicks] = useState<Record<string, Rollback>>({})
  const onPick = useCallback<SetRevision>((key, value) => setPicks(old => {
    const next = { ...old }
    if (value) next[key] = value
    else delete next[key]
    return next
  }), [])
  const unique = new Map(deployments.map(d => [objectParams(d).toString(), d]))
  const rollbacks = Array.from(unique.keys()).flatMap(key => picks[key] ? [picks[key]] : [])
  return <ReleaseFlow {...actions} scopes={scopes} rollback contextKey={JSON.stringify(rollbacks)} disabled={!rollbacks.length}
    build={() => ({ targets: targetsFor(rollbacks), documents: [], choices: [], rollbacks })}>
    <section className="admin-panel"><h2>选择 Deployment 历史版本</h2>
      <p className="field-hint">为需要回滚的目标选定修订，恢复该版本的 Pod 模板。</p>
      <ul className="release-rows">{Array.from(unique, ([key, d]) => <RevisionSelect key={key} deployment={d} selection={picks[key]}
        onPick={onPick} onSessionExpired={actions.onSessionExpired} />)}</ul>
    </section>
  </ReleaseFlow>
}
