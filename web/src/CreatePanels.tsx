import { useState } from 'react'
import { ManifestEditor } from './ManifestEditor'
import { reportSchemaFieldErrors } from './SchemaField'
import { resourceGroups } from './ResourceCatalog'
import { creationDocument, isCreateKind, isWorkload, newManifest, type CreateKind, type Manifest } from './createManifest'
import type { ReleaseDocument } from './ReleaseModel'

type AttachmentKind = 'Service' | 'Ingress'
type Attachment = { enabled: boolean; useYAML: boolean; yaml: string; draft: Manifest }
const attachments = ['Service', 'Ingress'] as const
const newAttachment = (kind: AttachmentKind): Attachment => ({ enabled: false, useYAML: false, yaml: '', draft: newManifest(kind) })

export function useCreationDraft(initial: string | null) {
  const [kind, setKind] = useState<CreateKind>(isCreateKind(initial) ? initial : 'Deployment')
  const [drafts, setDrafts] = useState<Partial<Record<CreateKind, Manifest>>>({})
  const draft = drafts[kind] ?? newManifest(kind)
  const [extra, setExtra] = useState({ Service: newAttachment('Service'), Ingress: newAttachment('Ingress') })
  const enabled = isWorkload(kind) ? attachments.filter(k => extra[k].enabled) : []
  function documents(): ReleaseDocument[] {
    return [creationDocument(kind, draft), ...enabled.map(k => {
      if (!extra[k].useYAML) return creationDocument(k, extra[k].draft)
      if (!extra[k].yaml.trim()) throw new Error(`请粘贴或上传 ${k} YAML 清单。`)
      return { yaml: extra[k].yaml, createOnly: true }
    })]
  }
  return { kind, setKind, draft, setDraft: (value: Manifest) => setDrafts(old => ({ ...old, [kind]: value })),
    extra, updateExtra: (k: AttachmentKind, changes: Partial<Attachment>) => setExtra(old => ({ ...old, [k]: { ...old[k], ...changes } })),
    expected: [kind, ...enabled], documents }
}

type ManifestInputType = React.ComponentType<{ label: string; value: string; onValue: (v: string) => void }>
export function CreatePanels({ editor, ManifestInput, initialSection }: {
  editor: ReturnType<typeof useCreationDraft>; ManifestInput: ManifestInputType; initialSection?: string | null
}) {
  const { kind, setKind, draft, setDraft, extra, updateExtra } = editor
  return <>
    <section className="admin-panel mf-panel"><div className="mf-kind-line">
      <label className="admin-field">资源类型<select value={kind} onChange={e => {
        if (isCreateKind(e.target.value) && reportSchemaFieldErrors(e.currentTarget.form)) setKind(e.target.value)
      }}>{resourceGroups.map(group => {
        const options = group.kinds.filter(([k]) => isCreateKind(k))
        return options.length > 0 && <optgroup key={group.title} label={group.title}>
          {options.map(([k, , label]) => <option key={k} value={k}>{k} · {label}</option>)}</optgroup>
      })}</select></label></div>
      <ManifestEditor key={kind} kind={kind} draft={draft} onChange={setDraft} initialSection={initialSection} />
    </section>
    {isWorkload(kind) && <section className="admin-panel mf-access"><h2>访问入口</h2>
      {attachments.map(k => <div key={k} className="release-access"><label className="release-check">
        <input type="checkbox" checked={extra[k].enabled} onChange={e => updateExtra(k, { enabled: e.target.checked })} />添加 {k}</label>
        {extra[k].enabled && <div className="release-stack">
          <label className="admin-field">{k} 配置方式<select value={extra[k].useYAML ? 'yaml' : 'form'} onChange={e => {
            if (reportSchemaFieldErrors(e.currentTarget.closest('.release-access'))) updateExtra(k, { useYAML: e.target.value === 'yaml' })
          }}><option value="form">表单</option><option value="yaml">YAML</option></select></label>
          {extra[k].useYAML ? <ManifestInput label={`${k} YAML`} value={extra[k].yaml} onValue={yaml => updateExtra(k, { yaml })} /> :
            <ManifestEditor kind={k} draft={extra[k].draft} onChange={value => updateExtra(k, { draft: value })} />}
        </div>}</div>)}
    </section>}
  </>
}
