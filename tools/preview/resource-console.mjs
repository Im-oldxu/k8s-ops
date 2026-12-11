// 资源控制台预览工具。需 Node.js 和已执行 npm --prefix web run build 的 web/dist。
// node tools/preview/resource-console.mjs build   生成根目录 index.html。
// node tools/preview/resource-console.mjs check   只读核对预览是否对应当前产物及夹具。
// node tools/preview/resource-console.mjs serve [构建目录]   在随机本机端口提供原版前端和隔离测试 API，Ctrl+C 结束。
// node tools/preview/resource-console.mjs render [构建目录]  将单文件 HTML 写到标准输出，供验收创建临时副本。
// 构建输入不完整时退出，保留已有预览。serve 不访问 Kubernetes、平台数据库或凭据。
import { createServer } from 'node:http'
import { randomUUID } from 'node:crypto'
import { readFile, readdir, rename, writeFile } from 'node:fs/promises'
import { extname, resolve, sep } from 'node:path'
import { pathToFileURL } from 'node:url'
import { createResourceFixture } from '../../tests/fixtures/resource-console.mjs'

const root = new URL('../../', import.meta.url)
const dist = new URL('web/dist/', root)
const output = new URL('index.html', root)
const types = {
  '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png',
  '.webp': 'image/webp', '.woff2': 'font/woff2',
}
const note = '<aside id="offline-preview-note" aria-label="演示说明">离线演示 · 资源与日志均为模拟数据，发布回执仅保存在当前页面内存中</aside>'
const noteStyle = '#offline-preview-note{padding:4px 16px;text-align:center;color:var(--ink);background:color-mix(in srgb,var(--mint) 22%,var(--paper));font:600 12px/1.5 var(--sans)}'

async function readBuild(directory) {
  const html = await readFile(new URL('index.html', directory), 'utf8')
  const assets = new Map()
  for (const file of await readdir(new URL('assets/', directory))) {
    const type = types[extname(file)]
    if (type) assets.set(`/assets/${file}`, { type, bytes: await readFile(new URL(`assets/${file}`, directory)) })
  }
  return { html, assets }
}

function render({ html, assets }) {
  const script = html.match(/<script\b[^>]*\bsrc="(\/assets\/[^"]+\.js)"[^>]*><\/script>/)
  const style = html.match(/<link\b[^>]*\bhref="(\/assets\/[^"]+\.css)"[^>]*>/)
  if (!script || !style || !assets.has(script[1]) || !assets.has(style[1]) || !html.includes('<div id="root">')) {
    throw new Error('找不到正式 React 入口和样式，请先执行 npm --prefix web run build。')
  }
  let js = assets.get(script[1]).bytes.toString()
  let css = assets.get(style[1]).bytes.toString()
  // 只重定位静态资源 URL，保留正式编译后的 React 代码和样式。
  for (const [path, asset] of assets) {
    if (path === script[1] || path === style[1]) continue
    if (['text/javascript', 'text/css'].includes(asset.type)) throw new Error(`尚未支持内嵌额外代码分块 ${path}`)
    const uri = `data:${asset.type};base64,${asset.bytes.toString('base64')}`
    js = js.replaceAll(path, () => uri)
    css = css.replaceAll(path, () => uri)
    html = html.replaceAll(path, () => uri)
  }
  const safeScript = text => text.replace(/<\/script/gi, '<\\/script')
  const policy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"
  const fixture = `window.fetch = (${createResourceFixture.toString()})()`
  return html.replace('<head>', () => `<head>\n    <!-- 由 tools/preview/resource-console.mjs 生成 -->\n    <meta http-equiv="Content-Security-Policy" content="${policy}">`)
    .replace(script[0], () => `<script>${safeScript(fixture)}</script>\n    <script type="module" data-build="${script[1].slice(8)}">${safeScript(js)}</script>`)
    .replace(style[0], () => `<style data-build="${style[1].slice(8)}">${css}</style>\n    <style>${noteStyle}</style>`)
    .replace('<div id="root">', () => `${note}\n    <div id="root">`)
}

function serve({ html, assets }) {
  // 每个浏览器会话各有一份发布历史。只在回环测试服务分配，退出时随进程释放。
  const sessions = new Map()
  function session(request, response) {
    const cookie = /(?:^|;\s*)preview_session=([a-f0-9-]+)(?:;|$)/.exec(request.headers.cookie ?? '')
    if (cookie && sessions.has(cookie[1])) return sessions.get(cookie[1])
    const id = randomUUID()
    const fixture = createResourceFixture()
    sessions.set(id, fixture)
    response.setHeader('Set-Cookie', `preview_session=${id}; Path=/; HttpOnly; SameSite=Strict`)
    return fixture
  }
  const server = createServer(async (request, response) => {
    try {
      const path = request.url
      if (path.startsWith('/api/')) {
        const headers = request.headers
        const options = { method: request.method, headers }
        if (request.method === 'POST' && (path === '/api/releases' || path === '/api/releases/preview')) {
          const origin = `http://127.0.0.1:${server.address().port}`
          if (headers.origin && headers.origin !== origin) {
            response.writeHead(403, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' }).end(JSON.stringify({ error: '演示仅接受同源请求。' }))
            return
          }
          const chunks = []
          let length = 0
          for await (const chunk of request) {
            length += chunk.length
            if (length > 2 * 1024 * 1024) {
              response.writeHead(400, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' }).end(JSON.stringify({ error: '发布正文超过 2 MiB。' }))
              return
            }
            chunks.push(chunk)
          }
          options.body = Buffer.concat(chunks)
        }
        const result = await session(request, response)(path, options)
        response.writeHead(result.status, Object.fromEntries(result.headers))
        response.end(Buffer.from(await result.arrayBuffer()))
      } else if (request.method === 'GET' && (path === '/' || path === '/index.html')) {
        session(request, response)
        response.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }).end(html)
      } else if (request.method === 'GET' && assets.has(path)) {
        const { type, bytes } = assets.get(path)
        response.writeHead(200, { 'Content-Type': type }).end(bytes)
      } else {
        response.writeHead(404).end()
      }
    } catch {
      response.writeHead(500).end()
    }
  })
  server.listen(0, '127.0.0.1', () => console.log(`http://127.0.0.1:${server.address().port}`))
}

const mode = process.argv[2] ?? 'build'
if (!['build', 'check', 'serve', 'render'].includes(mode)) throw new Error('可用命令为 build、check、serve 和 render。')
const directory = process.argv[3]
if (directory && !['serve', 'render'].includes(mode)) throw new Error('自定义构建目录只适用于 serve 或 render。')
const build = await readBuild(directory ? pathToFileURL(resolve(directory) + sep) : dist)
if (mode === 'serve') {
  serve(build)
} else {
  const result = render(build)
  if (mode === 'render') {
    process.stdout.write(result)
  } else if (mode === 'check') {
    if (result !== await readFile(output, 'utf8')) throw new Error('预览与当前构建或夹具不同，请重新生成。')
    console.log('单文件预览与当前 web/dist 及测试夹具一致。')
  } else {
    const temp = new URL(`index.html.${process.pid}.tmp`, root)
    await writeFile(temp, result)
    await rename(temp, output)
    console.log(`已生成 index.html（${Buffer.byteLength(result)} 字节）。`)
  }
}
