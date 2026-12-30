// 复用正式主窗和设计令牌，只在内存里拼装离线原型，不改写桌面产物。
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { resolve } from 'node:path'

const here = fileURLToPath(new URL('.', import.meta.url))
const root = resolve(here, '../../../frontend')
const packages = createRequire(resolve(root, 'package.json'))
const { build } = await import(packages.resolve('vite'))
const vue = packages('@vitejs/plugin-vue')
const [bundle] = await build({
  root, configFile: false, plugins: [vue()],
  define: { 'process.env.NODE_ENV': '"production"' },
  build: { write: false, target: 'es2022', cssCodeSplit: false,
    lib: { entry: resolve(here, 'preview.mjs'), name: 'RailPreview', formats: ['iife'] } },
})
const script = bundle.output.find(x => x.type === 'chunk').code.replace(/<\/script/gi, '<\\/script')
const css = bundle.output.find(x => x.fileName.endsWith('.css')).source
const rail = await readFile(resolve(here, 'rail.css'), 'utf8')
const output = resolve(root, '../dist')
await mkdir(output, { recursive: true })
for (const inline of [false, true]) {
  const styles = inline ? css.replace(/min-height:100dvh;?/g, '').replace(/(html,body,#app\{[^}]*?)height:100%;/g, '$1').replace(/(\d+)d?vh/g, 'calc($1 * 6px)') : css
  const page = `<!doctype html><html lang="zh-CN" class="${inline ? 'embed' : 'desktop'}"><head>
  <meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Assetry · 独立栏交互原型</title><style>${styles}\n${rail}</style></head>
  <body><div id="app"></div><script>${script}</script></body></html>`
  await writeFile(resolve(output, inline ? 'rail-inline.html' : '独立栏.html'), page)
}
