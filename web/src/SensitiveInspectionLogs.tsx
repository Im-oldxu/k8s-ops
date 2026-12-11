import { useCallback, useState } from 'react'
import { AuthError } from './auth'
import { objectPath, sensitiveFetch, useSensitiveRead, type InspectionSession } from './SensitiveInspectionRequest'
import './SensitiveInspection.css'

type LogProps = InspectionSession & { clusterId: number; namespace: string; pod: string; uid: string; containers: string[] }
type LogMode = 'current' | 'previous' | 'follow'
const logLimit = 256 * 1024

async function readFrames(response: Response, signal: AbortSignal, append: (text: string) => void) {
  if (!response.body) throw new Error()
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
  const text = new TextDecoder()
  let pending = ''
  let size = 0
  let open = false
  try {
    while (!signal.aborted) {
      const { done, value } = await reader.read()
      if (done || signal.aborted) break
      const lines = (pending + value).split('\n')
      pending = lines.pop() ?? ''
      if (pending.length > 24_000) throw new Error()
      for (const line of lines) {
        if (line.length > 24_000) throw new Error()
        const frame = JSON.parse(line)
        if (!open && frame.type === 'open') { open = true; continue }
        if (!open) throw new Error()
        if (frame.type === 'end' && typeof frame.reason === 'string') {
          append(text.decode())
          return frame.reason as string
        }
        if (frame.type !== 'data' || typeof frame.data !== 'string') throw new Error()
        const bytes = Uint8Array.from(atob(frame.data), c => c.charCodeAt(0))
        size += bytes.length
        if (size > logLimit) throw new Error()
        append(text.decode(bytes, { stream: true }))
      }
    }
    throw new Error()
  } finally {
    await reader.cancel().catch(() => undefined)
    reader.releaseLock()
  }
}

export function ContainerLogs(props: LogProps) {
  const key = [props.session.csrfToken, props.clusterId, props.namespace, props.pod, props.uid, ...props.containers].join('/')
  return <LogPanel key={key} {...props} />
}

function LogPanel({ clusterId, namespace, pod, uid, containers, onSessionExpired }: LogProps) {
  const [container, setContainer] = useState(containers[0] ?? '')
  const [mode, setMode] = useState<LogMode>('current')
  const [content, setContent] = useState('')
  const [status, setStatus] = useState('')
  const [problem, setProblem] = useState('')
  const clear = useCallback(() => { setContent(''); setStatus(''); setProblem('') }, [])
  const read = useSensitiveRead(clear)

  async function load() {
    const controller = read.begin()
    try {
      const query = new URLSearchParams({ uid, container, previous: String(mode === 'previous'), follow: String(mode === 'follow') })
      const response = await sensitiveFetch(`${objectPath(clusterId, namespace, 'pods', pod)}/logs?${query}`, controller.signal, 'application/x-ndjson')
      if (controller.signal.aborted) return
      let hasText = false
      const reason = await readFrames(response, controller.signal, part => {
        if (!controller.signal.aborted && part) {
          hasText = true
          setContent(old => old + part)
        }
      })
      if (controller.signal.aborted) return
      switch (reason) {
        case 'eof': setStatus(hasText ? '已读完本次日志。' : '该容器此次没有日志内容。'); break
        case 'size_limit': setStatus('已达到本次 256 KiB 上限。'); break
        case 'time_limit': setStatus('已达到本次 30 秒时限。'); break
        case 'session_expired': throw new AuthError('会话已到期，请重新登录。', 401)
        case 'access_changed': throw new AuthError('当前授权已变化，日志读取已终止。')
        case 'pod_changed': throw new AuthError('Pod 实例已变化，请重新选择 Pod。')
        default: throw new AuthError('日志连接已中断，请重新读取。')
      }
    } catch (err) {
      if (controller.signal.aborted) return
      setContent('')
      setProblem(err instanceof AuthError ? err.message : '未能完成日志读取，请重试。')
      if (err instanceof AuthError && err.status === 401) onSessionExpired()
    } finally {
      read.finish(controller)
    }
  }

  return <section className="admin-panel sensitive-panel" aria-label="容器日志">
    <h2>容器日志</h2>
    {containers.length ? <>
      <div className="sensitive-controls">
        <label className="admin-field">容器<select aria-label="容器" value={container} onChange={e => { read.reset(); setContainer(e.target.value) }}>
          {containers.map(name => <option key={name}>{name}</option>)}
        </select></label>
        <label className="admin-field">运行实例<select aria-label="运行实例" value={mode} onChange={e => { read.reset(); setMode(e.target.value as LogMode) }}>
          <option value="current">当前日志</option><option value="previous">上一次日志</option><option value="follow">持续读取当前日志</option>
        </select></label>
        <button type="button" className="admin-button primary" disabled={read.busy || !uid} onClick={() => void load()}>读取日志</button>
        {(read.busy || content) && <button type="button" className="admin-button" onClick={read.reset}>{read.busy ? '停止并清空' : '清空日志'}</button>}
      </div>
      {read.busy && <p className="field-hint" role="status">正在读取 {container} 的日志…</p>}
      {status && <p className="field-hint" role="status">{status}</p>}
      {problem && <p className="field-error" role="alert">{problem}</p>}
      {content && <pre className="sensitive-output" tabIndex={0} aria-label="日志内容" dir="auto">{content}</pre>}
    </> : <p className="field-hint">此 Pod 当前没有可选容器。</p>}
  </section>
}
