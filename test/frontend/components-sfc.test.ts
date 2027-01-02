// 022 零新增依赖 Vue SFC 编译守卫与核心组件 SSR 渲染回归测试：
// 复用前端已安装的 vue（含 vue/compiler-sfc、vue/server-renderer）与 Vite 内置 esbuild，
// 零新增 npm 依赖，验证全仓全部 .vue 模板零编译错误及核心组件真实渲染输出。

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import vm from 'node:vm'

const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const frontendDir = path.join(rootDir, 'frontend')
const frontendSrcDir = path.join(frontendDir, 'src')

const frontendRequire = createRequire(path.join(frontendDir, 'package.json'))
const sfc = frontendRequire('vue/compiler-sfc') as {
  parse(source: string, opts?: { filename?: string }): {
    descriptor: {
      filename: string
      script: unknown
      scriptSetup: unknown
      template: { content: string } | null
    }
    errors: unknown[]
  }
  compileScript(descriptor: unknown, opts: Record<string, unknown>): {
    content: string
    bindings?: Record<string, unknown>
  }
  compileTemplate(opts: Record<string, unknown>): {
    code: string
    errors: unknown[]
  }
}
const vue = frontendRequire('vue') as {
  createSSRApp(rootComponent: unknown, rootProps?: Record<string, unknown>): unknown
  h: (...args: unknown[]) => unknown
}
const { renderToString } = frontendRequire('vue/server-renderer') as {
  renderToString(app: unknown): Promise<string>
}
const viteRequire = createRequire(frontendRequire.resolve('vite'))
const esbuild = viteRequire('esbuild') as {
  build(opts: Record<string, unknown>): Promise<{ outputFiles: Array<{ text: string }> }>
}

function listVueFiles(dir: string): string[] {
  const out: string[] = []
  for (const name of readdirSync(dir)) {
    const abs = path.join(dir, name)
    const st = statSync(abs)
    if (st.isDirectory()) out.push(...listVueFiles(abs))
    else if (name.endsWith('.vue')) out.push(abs)
  }
  return out.sort()
}

/** 使用现有 vue/compiler-sfc + esbuild 把真实 .vue / .ts 组件编译为 Node 可执行 SSR 组件对象。 */
let capturedBridgeRef: { value: unknown } | undefined

async function loadSSRComponent(relFromSrc: string): Promise<unknown> {
  const entry = path.join(frontendSrcDir, relFromSrc)
  let sfcCounter = 0
  const vueSfcPlugin = {
    name: 'assetry-vue-sfc-ssr',
    setup(build: {
      onLoad(opts: { filter: RegExp }, cb: (args: { path: string }) => { contents: string; loader: string; resolveDir: string }): void
    }) {
      build.onLoad({ filter: /\.vue$/ }, (args) => {
        const source = readFileSync(args.path, 'utf8')
        const { descriptor, errors } = sfc.parse(source, { filename: args.path })
        if (errors.length) {
          throw new Error(`解析 SFC 失败 (${args.path}): ${errors.map(String).join('; ')}`)
        }
        const id = `sfc-${++sfcCounter}`
        const compiled = sfc.compileScript(descriptor, {
          id,
          inlineTemplate: true,
          templateOptions: {
            ssr: true,
            ssrCssVars: [],
            compilerOptions: { mode: 'module', isCustomElement: (tag: string) => tag === 'search' },
          },
        })
        return {
          contents: compiled.content,
          loader: 'ts',
          resolveDir: path.dirname(args.path),
        }
      })
    },
  }

  const result = await esbuild.build({
    entryPoints: [entry],
    bundle: true,
    write: false,
    format: 'cjs',
    platform: 'node',
    target: 'es2022',
    external: ['vue', 'vue/server-renderer'],
    plugins: [vueSfcPlugin],
  })

  const code = result.outputFiles[0].text
  const moduleObj: { exports: Record<string, unknown> } = { exports: {} }
  const customRequire = (spec: string) => {
    if (spec === 'vue') {
      const actual = frontendRequire('vue') as Record<string, unknown>
      if (relFromSrc !== 'App.vue') return actual
      return new Proxy(actual, {
        get(target, key, receiver) {
          if (key !== 'ref') return Reflect.get(target, key, receiver)
          return (value: unknown) => {
            const result = (target.ref as (input: unknown) => { value: unknown })(value)
            if (value && typeof value === 'object' && 'running' in value && 'pairedCount' in value) capturedBridgeRef = result
            return result
          }
        },
      })
    }
    if (spec === 'vue/server-renderer') return frontendRequire(spec)
    return frontendRequire(spec)
  }
  const fn = vm.runInThisContext(`(function(require, module, exports) {\n${code}\n})`, {
    filename: entry,
  }) as (r: (s: string) => unknown, m: { exports: unknown }, e: unknown) => void
  fn(customRequire, moduleObj, moduleObj.exports)
  return (moduleObj.exports as { default?: unknown }).default ?? moduleObj.exports
}

async function renderWithMinimalDom<T>(fn: () => Promise<T>): Promise<T> {
  const prevDoc = (globalThis as Record<string, unknown>).document
  const prevWin = (globalThis as Record<string, unknown>).window
  if (!prevDoc) {
    ;(globalThis as Record<string, unknown>).document = {
      documentElement: { dataset: {} },
      querySelector: () => null,
    }
  }
  if (!prevWin) {
    ;(globalThis as Record<string, unknown>).window = {
      location: { hash: '' },
      matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
      addEventListener() {},
      removeEventListener() {},
      setTimeout: globalThis.setTimeout.bind(globalThis),
      clearTimeout: globalThis.clearTimeout.bind(globalThis),
      requestAnimationFrame: (cb: () => void) => globalThis.setTimeout(cb, 0),
      cancelAnimationFrame: (id: ReturnType<typeof setTimeout>) => globalThis.clearTimeout(id),
    }
  }
  try {
    return await fn()
  } finally {
    if (prevDoc === undefined) delete (globalThis as Record<string, unknown>).document
    if (prevWin === undefined) delete (globalThis as Record<string, unknown>).window
  }
}

test('全仓全部 .vue 单文件组件均可通过 vue/compiler-sfc 解析与客户端/SSR 双模编译', () => {
  const vueFiles = listVueFiles(frontendSrcDir)
  assert.ok(vueFiles.length >= 20, `应覆盖全部核心组件，实际找到 ${vueFiles.length} 个`)
  for (const absPath of vueFiles) {
    const rel = path.relative(frontendSrcDir, absPath)
    const source = readFileSync(absPath, 'utf8')
    const { descriptor, errors } = sfc.parse(source, { filename: absPath })
    assert.equal(errors.length, 0, `${rel} SFC 解析出现语法错误: ${errors.map(String).join('; ')}`)

    const id = rel.replace(/[^a-zA-Z0-9]/g, '_')
    const script = sfc.compileScript(descriptor, { id })
    if (descriptor.template) {
      const clientTpl = sfc.compileTemplate({
        id,
        filename: absPath,
        source: descriptor.template.content,
        ssr: false,
        compilerOptions: { bindingMetadata: script.bindings },
      })
      assert.equal(clientTpl.errors.length, 0, `${rel} 客户端模板编译失败: ${clientTpl.errors.map(String).join('; ')}`)

      const ssrTpl = sfc.compileTemplate({
        id,
        filename: absPath,
        source: descriptor.template.content,
        ssr: true,
        compilerOptions: { bindingMetadata: script.bindings },
      })
      assert.equal(ssrTpl.errors.length, 0, `${rel} SSR 模板编译失败: ${ssrTpl.errors.map(String).join('; ')}`)
    }
  }
})

test('App：默认资产树主页也展示浏览器扩展配对审批横幅', async () => {
  await renderWithMinimalDom(async () => {
    const App = await loadSSRComponent('App.vue') as { setup: (...args: unknown[]) => unknown }
    const originalSetup = App.setup
    const runtimeVue = frontendRequire('vue') as {
      createSSRApp: (root: unknown) => unknown
      h: (...args: unknown[]) => { component?: { ssrRender?: unknown, render?: unknown, setupState?: unknown, ctx?: Record<string, unknown> } }
      getCurrentInstance: () => { setupState: Record<string, unknown>, ctx: Record<string, unknown>, ssrRender?: (...args: unknown[]) => unknown } | null
      ref: (value: unknown) => { value: unknown }
    }
    App.setup = function (...args: unknown[]) {
      return originalSetup.apply(this, args)
    }
    const rootVNode = runtimeVue.h(App)
    await renderToString(rootVNode)
    const instance = rootVNode.component as { ssrRender?: (...args: unknown[]) => unknown, ctx?: Record<string, unknown>, setupState?: Record<string, unknown> } | null
    const ssrRender = instance?.ssrRender
    assert.ok(ssrRender, '应取得真实 App SSR 渲染函数')
    assert.ok(capturedBridgeRef, '应从真实 Vue ref 捕获 bridge 状态')
    capturedBridgeRef.value = { running: true, port: 41927, pairedCount: 0, pendingPair: { extensionId: 'abcdefghijklmnopabcdefghijklmnop', extensionName: 'assetry 扩展 (Chrome)' } }
    const output: string[] = []
    const push = (s: string) => { output.push(s) }
    ssrRender(instance?.ctx || {}, push, instance, {}, instance?.setupState || {}, instance?.setupState || {}, instance?.ctx || {})
    const html = output.join('')
    assert.match(html, /pairing-banner/, '默认资产树主页必须包含配对审批横幅')
    assert.match(html, /允许配对/)
    assert.match(html, /拒绝/)
  })
})

test('MarkdownPreview：白名单 AST 渲染正常且外链图片被阻断、无 raw HTML 注入', async () => {
  const MarkdownPreview = await loadSSRComponent('components/MarkdownPreview.ts')
  const html = await renderToString(vue.createSSRApp(MarkdownPreview, {
    ast: {
      truncated: false,
      root: {
        type: 'document',
        children: [
          { type: 'heading', level: 2, children: [{ type: 'text', text: '设计评审纪要' }] },
          { type: 'paragraph', children: [{ type: 'text', text: '<script>alert(1)</script>' }] },
          { type: 'image', url: 'https://evil.example/a.png', alt: '外链图', blockedExternal: true },
          { type: 'code_block', lang: 'go', text: 'fmt.Println("ok")' },
        ],
      },
    },
  }))
  assert.match(html, /<h2[^>]*>设计评审纪要<\/h2>/)
  assert.ok(!html.includes('<script>alert(1)</script>'), 'raw HTML 必须被转义为文本')
  assert.ok(!html.includes('<img'), 'blockedExternal 外链图绝不可输出 <img> 请求')
  assert.match(html, /md-img-blocked/)
  assert.match(html, /fmt\.Println/)
})

test('IconSvg：24x24 线性图标集与 020 新分类图标均可正常输出 SVG', async () => {
  const IconSvg = await loadSSRComponent('components/IconSvg.vue')
  for (const name of ['library', 'search', 'settings', 'video', 'play', 'pdf', 'doc', 'sheet', 'slides', 'book']) {
    const html = await renderToString(vue.createSSRApp(IconSvg, { name }))
    assert.match(html, /<svg[^>]*viewBox="0 0 24 24"/, `图标 ${name} 应输出 24x24 SVG`)
  }
})

test('CopyMorphButton 与 MagneticSlider：语义属性与双层定宽结构正确渲染', async () => {
  const CopyMorphButton = await loadSSRComponent('components/CopyMorphButton.vue')
  const textBtn = await renderToString(vue.createSSRApp(CopyMorphButton, { label: '复制路径' }))
  assert.match(textBtn, /复制路径/)
  assert.match(textBtn, /已复制/)

  const iconBtn = await renderToString(vue.createSSRApp(CopyMorphButton, { label: '复制引用', iconOnly: true }))
  assert.match(iconBtn, /data-tooltip="复制引用"/)
  assert.match(iconBtn, /aria-label="复制引用"/)
  assert.match(iconBtn, /is-icon-only/)

  const MagneticSlider = await loadSSRComponent('components/MagneticSlider.vue')
  const sliderHtml = await renderToString(vue.createSSRApp(MagneticSlider, {
    modelValue: 0.5, min: 0, max: 1, step: 0.05, defaultValue: 0.5, label: '画廊密度',
  }))
  assert.match(sliderHtml, /role="slider"/)
  assert.match(sliderHtml, /aria-valuemin="0"/)
  assert.match(sliderHtml, /aria-valuemax="1"/)
  assert.match(sliderHtml, /aria-valuenow="0\.5"/)
})

test('BatchBar：多选计数、可写挂载移动选项、只读保护与撤回按钮显隐正确', async () => {
  const BatchBar = await loadSSRComponent('components/BatchBar.vue')
  const mounts = [
    { uid: 'm-ro', name: '只读参考', rootPath: '/tmp/ro', kind: 'user', capability: 'read_only', state: 'online', itemCount: 5, viewMode: 'gallery', isSystem: false },
    { uid: 'm-rw', name: '灵感仓库', rootPath: '/tmp/rw', kind: 'user', capability: 'read_write', state: 'online', itemCount: 8, viewMode: 'gallery', isSystem: false },
  ]
  const writableHtml = await renderToString(vue.createSSRApp(BatchBar, {
    selectedCount: 3, mounts, canUndoDelete: true, readOnly: false, canSetTier: true,
  }))
  assert.match(writableHtml, /3/)
  assert.match(writableHtml, /灵感仓库/)
  assert.match(writableHtml, /整理为作品/)
  assert.ok(!writableHtml.includes('只读参考'), '移动下拉列表不应包含只读挂载')
  assert.match(writableHtml, /撤回/)

  const readOnlyHtml = await renderToString(vue.createSSRApp(BatchBar, {
    selectedCount: 2, mounts, canUndoDelete: false, readOnly: true, canSetTier: true,
  }))
  assert.doesNotMatch(readOnlyHtml, /整理为作品/)
  assert.ok(!readOnlyHtml.includes('撤回'), 'canUndoDelete=false 时不显示撤回按钮')
})

test('AssetTreeStage 与 GalleryView：真实挂载节点、画廊空态与图片卡片均正确渲染', async () => {
  await renderWithMinimalDom(async () => {
    const AssetTreeStage = await loadSSRComponent('components/AssetTreeStage.vue')
    const treeHtml = await renderToString(vue.createSSRApp(AssetTreeStage, {
      assetCount: 42,
      mounts: [
        { uid: 'm-1', name: '品牌视觉', rootPath: '/tmp/brand', kind: 'user', capability: 'read_write', state: 'online', itemCount: 18, viewMode: 'gallery', isSystem: false },
      ],
    }))
    assert.match(treeHtml, /品牌视觉/)
    assert.match(treeHtml, /42/)

    const GalleryView = await loadSSRComponent('components/GalleryView.vue')
    const emptyHtml = await renderToString(vue.createSSRApp(GalleryView, {
      groups: [], selectedIds: new Set(), primarySelectedId: null,
      loading: false, connected: true, hasActiveFilters: true,
    }))
    assert.match(emptyHtml, /清空筛选|没有匹配/)

    const cardHtml = await renderToString(vue.createSSRApp(GalleryView, {
      groups: [{
        key: 'g-1',
        memberCount: 1,
        hasVideo: false,
        tags: ['ui'],
        displayTitle: '瀑布流样图',
        cover: {
          id: '101', uid: 'uid-101', title: '瀑布流样图', kind: 'image', ext: '.png',
          sizeBytes: 2048, pixelWidth: 800, pixelHeight: 600, aspectRatio: 4 / 3,
          mountUid: 'm-1', space: 'mount', assetTier: 'asset', tierLocked: false,
          sourceUrl: '', createdAt: '2026-12-01T00:00:00Z', updatedAt: '2026-12-01T00:00:00Z',
          mediaUrl: 'assetry-media://item/uid-101?v=1', thumbUrl: 'assetry-media://thumb/uid-101?v=1',
          ocrStatus: 'done', missing: false, blurhash: '', dominantColors: [], previewText: '', hoverHtmlUrl: '',
        },
      }],
      selectedIds: new Set(['101']),
      primarySelectedId: '101',
      loading: false,
      connected: true,
      hasActiveFilters: false,
    }))
    assert.match(cardHtml, /data-item-id="101"/)
    assert.match(cardHtml, /aria-selected="true"/)
    assert.match(cardHtml, /瀑布流样图/)
  })
})

test('AssetTreeHome 与 AssetVersionStrip：正式主页空态无演示数据，版本切片按需渲染', async () => {
  await renderWithMinimalDom(async () => {
    const AssetTreeHome = await loadSSRComponent('components/AssetTreeHome.vue')
    const emptyTreeHtml = await renderToString(vue.createSSRApp(AssetTreeHome, {
      refreshKey: 0, selectedItemId: null, libraryReadOnly: false,
    }))
    assert.match(emptyTreeHtml, /还没有精选资产/)
    assert.match(emptyTreeHtml, /去资料中选择/)
    assert.ok(!emptyTreeHtml.includes('科研') && !emptyTreeHtml.includes('配色手册'), '正式空树不得混入演示数据')

    const AssetVersionStrip = await loadSSRComponent('components/AssetVersionStrip.vue')
    const stripHtml = await renderToString(vue.createSSRApp(AssetVersionStrip, {
      isReadOnly: false,
      item: {
        id: '101', uid: 'uid-101', title: '检查流程', kind: 'text', ext: '.md',
        sizeBytes: 128, pixelWidth: 0, pixelHeight: 0, aspectRatio: 1,
        mountUid: 'm-1', space: 'mount', assetTier: 'asset', tierLocked: true,
        sourceUrl: '', createdAt: '2026-12-28T00:00:00Z', updatedAt: '2026-12-28T00:00:00Z',
        mediaUrl: '', thumbUrl: '', ocrStatus: 'not_applicable', missing: false,
        tags: [], note: '', localFilePath: '/tmp/a.md', relativePath: 'a.md', mountName: '笔记',
        ocrText: '', aiSummary: '', postText: '', postAuthor: '',
        sourceLinks: [], derivedLinks: [], members: [],
      },
    }))
    assert.match(stripHtml, /版本切片/)
    assert.match(stripHtml, /保存新版本/)
  })
})

test('独立栏的扩展保留真实图标，切到设置时不再同时选中上一个扩展', async () => {
  const PrimaryRail = await loadSSRComponent('components/PrimaryRail.vue')
  const icon = 'data:image/svg+xml;base64,' + readFileSync(new URL('../../internal/plugin/builtin/diary/icons/diary.svg', import.meta.url)).toString('base64')
  const page = { key: 'diary/day', title: '日记', pluginId: 'diary', pageId: 'day', page: 'index.html', icon }
  for (const settingsOpen of [false, true]) {
    const html = await renderToString(vue.createSSRApp(PrimaryRail, {
      activeSection: 'extensions', activePluginKey: page.key, pages: [page], settingsOpen, loading: false, hasNoticeDot: false,
    }))
    const buttons = html.match(/<button\b[^>]*>/g) ?? []
    const current = buttons.filter(button => button.includes('aria-pressed="true"'))
    assert.equal(current.length, 1)
    assert.ok(current[0].includes(settingsOpen ? 'aria-label="打开设置"' : 'aria-label="日记"'))
    assert.equal(html.split(icon).length - 1, settingsOpen ? 1 : 2)
    assert.match(html, /class="extension-list" inert/)
  }
})

test('PrimaryRail 与 SidebarNav：主级导航与次级分层面板按选中项切换，且待整理已移除', async () => {
  const PrimaryRail = await loadSSRComponent('components/PrimaryRail.vue')
  const railHtml = await renderToString(vue.createSSRApp(PrimaryRail, {
    activeSection: 'library', pages: [{key:'notes/board',title:'便签板',pluginId:'notes',pageId:'board',page:'board.html',icon:''}], loading: false, hasNoticeDot: true,
  }))
  assert.match(railHtml, /<button[^>]*class="[^"]*\bis-active\b[^"]*"[^>]*aria-label="资产库"/)
  assert.match(railHtml, /aria-label="收藏夹"/)
  assert.ok(!railHtml.includes('aria-label="文件夹"'), '主级 Rail 不应再重复包含文件夹 Tab')
  assert.ok(!railHtml.includes('aria-label="标签"'), '标签已并入资产库次级面板，主级 Rail 不应再单独占栏')
  assert.match(railHtml, /aria-label="同步刷新"/)
  assert.match(railHtml, /aria-label="扩展"/)
  assert.match(railHtml, /aria-label="截屏"/, '主级 Rail 必须在「收藏」下方提供「截屏」一级入口')
  assert.ok(railHtml.indexOf('aria-label="收藏夹"') < railHtml.indexOf('aria-label="截屏"'), '「截屏」应位于「收藏」下方')
  assert.ok(railHtml.indexOf('aria-label="截屏"') < railHtml.indexOf('aria-label="扩展"'), '「截屏」不得放进扩展')
  assert.match(railHtml, /data-tooltip="截屏"/)
  assert.match(railHtml, /data-drop-screenshots-library/, '「资产库」图标必须是截屏拖放目标')
  assert.match(railHtml, /class="rail-dot"/)
  assert.ok(!railHtml.includes('待整理'), '主级 Rail 不应包含待整理')

  const SidebarNav = await loadSSRComponent('components/SidebarNav.vue')
  const baseProps = {
    counts: { assets: 1, all: 3, collections: 2, untagged: 1 },
    mounts: [
      // 内置「全部」与截屏各有独立入口，hidden 标记后不得再出现在「文件夹」列表
      { uid: 'm-1', name: '全部', rootPath: '/tmp/files', kind: 'system_inbox', capability: 'read_write', state: 'online', itemCount: 2, viewMode: 'gallery', isSystem: true, hidden: true },
      { uid: 'm-2', name: '截屏', rootPath: '/tmp/screenshots', kind: 'system_screenshots', capability: 'read_write', state: 'online', itemCount: 5, viewMode: 'gallery', isSystem: true, hidden: true },
      { uid: 'm-3', name: '工作目录', rootPath: '/tmp/work', kind: 'user', capability: 'read_write', state: 'online', itemCount: 4, viewMode: 'gallery', isSystem: false },
    ],
    tags: [{ tag: '设计', count: 2 }],
    platforms: [
      { id: 'x', label: 'X', hosts: ['x.com'], bookmarkUrl: 'https://x.com/i/bookmarks', enabled: true, builtin: true },
      { id: 'custom_v2ex', label: 'V2EX', hosts: ['v2ex.com'], bookmarkUrl: 'https://v2ex.com', enabled: true, builtin: false },
    ],
    activeScope: 'assets',
    activeMountUid: '',
    activeSubPath: '',
    activePlatform: '',
    activeTags: [],
    treeByMount: {},
    loadingTreeMounts: {},
    connected: true,
    libraryReadOnly: false,
    pluginPages: [{ key: 'dev.assetry.quicknote:board', pluginId: 'dev.assetry.quicknote', pluginName: '快捷便签', pageId: 'board', title: '便签板', page: 'board.html' }],
    activePluginKey: '',
  }
  const libraryHtml = await renderToString(vue.createSSRApp(SidebarNav, { ...baseProps, activeSection: 'library' }))
  assert.match(libraryHtml, /class="panel-title"[^>]*>资产库<\/span>/)
  assert.ok(!libraryHtml.includes('待整理'), '次级资产库面板不应包含待整理')
  assert.ok(!libraryHtml.includes('>资产<'), '次级资产库面板不应包含重复的「资产」行')
  assert.ok(!libraryHtml.includes('智能视图'), '智能视图已彻底移除')
  assert.ok(!libraryHtml.includes('tree-toggle'), '文件夹行不再保留 > 折叠箭头以保证同级图标竖向对齐')
  assert.ok(!libraryHtml.includes('/tmp/files'), '内置「全部」不再占「文件夹」列表行')
  assert.ok(!libraryHtml.includes('/tmp/screenshots'), '截屏不再占「文件夹」列表行')
  assert.match(libraryHtml, /工作目录/)
  assert.match(libraryHtml, /添加文件夹/)
  assert.match(libraryHtml, /aria-label="标签"/)
  assert.match(libraryHtml, /未整理/)
  assert.ok(!libraryHtml.includes('无标签'), '「无标签」已由「全部」下方的「未整理」卡片取代')
  assert.match(libraryHtml, /设计/)
  assert.match(libraryHtml, /class="row-count"[^>]*>3<\/span>/)

  assert.doesNotMatch(libraryHtml, /已保存的搜索|查看相关素材/)
  const tagged = await renderToString(vue.createSSRApp(SidebarNav, {
    ...baseProps, activeSection: 'library', canExplore: true, activeTags: ['UI'],
    tags: [{ tag: 'UI', count: 1 }, { tag: '设计', count: 2 }],
    catalog: { archived: { 设计: true }, aliases: { UI: ['界面'] }, undo: '树' },
    saved: [{ id: 'v', name: '竖版参考', query: '9:16' }],
  }))
  assert.match(tagged, /查看相关素材/)
  assert.match(tagged, /已归档（1）/)
  assert.match(tagged, /撤回删除「树」/)
  assert.match(tagged, /竖版参考/)
  assert.doesNotMatch(tagged, />设计<|>界面</)
  const extHtml = await renderToString(vue.createSSRApp(SidebarNav, { ...baseProps, activeSection: 'extensions' }))
  assert.doesNotMatch(extHtml, /便签板|扩展/)
  assert.match(railHtml, /aria-label="独立栏"/)
  assert.match(railHtml, /aria-expanded="false"/)
  assert.match(railHtml, /aria-label="便签板"/)
  const noPages = await renderToString(vue.createSSRApp(PrimaryRail, {activeSection:'library', pages:[], loading:false, hasNoticeDot:false}))
  assert.doesNotMatch(noPages, /aria-label="扩展"/)

  const shotsHtml = await renderToString(vue.createSSRApp(SidebarNav, { ...baseProps, activeSection: 'screenshots', activeScope: 'mount', activeMountUid: 'm-2', screenshotRange: 'today', cleanupRules: [{ id: 'preset-3m', label: '3 个月前', value: 3, unit: 'month' }], selectedCleanupRuleId: 'preset-3m' }))
  assert.match(shotsHtml, /class="panel-title"[^>]*>截屏<\/span>/)
  assert.match(shotsHtml, /全部截屏/)
  assert.match(shotsHtml, /aria-label="截屏时间范围"/)
  assert.ok(shotsHtml.includes('aria-pressed="true"') && shotsHtml.includes('>今天<'), '「今天」档位应处于选中态')
  assert.match(shotsHtml, /aria-label="清理"/)
  assert.match(shotsHtml, /3 个月前/)
  assert.match(shotsHtml, /is-checked rule-dot-btn|rule-dot-btn is-checked/)
  const shotsReadOnlyHtml = await renderToString(vue.createSSRApp(SidebarNav, { ...baseProps, activeSection: 'screenshots', libraryReadOnly: true, cleanupRules: [{ id: 'preset-3m', label: '3 个月前', value: 3, unit: 'month' }] }))
  assert.ok(!shotsReadOnlyHtml.includes('aria-label="清理"'), '只读库不渲染破坏性清理入口')

  const collectionsHtml = await renderToString(vue.createSSRApp(SidebarNav, { ...baseProps, activeSection: 'collections', activeScope: 'collections' }))
  assert.match(collectionsHtml, /class="panel-title"[^>]*>收藏夹<\/span>/)
  assert.match(collectionsHtml, /aria-label="平台与收藏导入"/)
  assert.match(collectionsHtml, /aria-label="导出 Markdown"/)
  assert.match(collectionsHtml, /全部平台/)
  assert.match(collectionsHtml, /V2EX/)

  const TopToolbar = await loadSSRComponent('components/TopToolbar.vue')
  const toolbarHtml = await renderToString(vue.createSSRApp(TopToolbar, {
    query: '', kindGroup: '', inspectorOpen: false, readOnly: false, sidebarOpen: true,
  }))
  assert.match(toolbarHtml, /<button[^>]*class="[^"]*\bsidebar-toggle\b[^"]*"/)
  assert.match(toolbarHtml, /<h1[^>]*>AsseTry<\/h1>/)
  assert.ok(!toolbarHtml.includes('class="history-nav"'), '顶栏不应再渲染前进后退按钮')
  assert.match(toolbarHtml, /class="sidebar-toggle-glyph"/)
  assert.match(toolbarHtml, /class="[^"]*\bsemantic-toggle\b/)
  assert.ok(!toolbarHtml.includes('仅看精选'), '顶栏不应再包含重复跳转的仅看精选入口')
  assert.ok(!toolbarHtml.includes('存视图'), '顶栏不应再包含智能视图入口')
  assert.match(railHtml, /data-tooltip="AsseTry"/)
  assert.match(railHtml, /data-tooltip="资产库"/)
  assert.match(railHtml, /data-tooltip="设置"/)
  assert.ok(!railHtml.includes('⌘,'))
})

test('ScreenshotCleanupModal：简洁标题、关闭叉号与废纸篓确认', async () => {
  const Modal = await loadSSRComponent('components/ScreenshotCleanupModal.vue')
  const html = await renderToString(vue.createSSRApp(Modal, { open: true, libraryReadOnly: false, rule: { id: 'preset-6m', label: '6 个月前', value: 6, unit: 'month' } }))
  assert.match(html, /aria-labelledby="screenshot-cleanup-title"/)
  assert.match(html, />清理 · 6 个月前</)
  assert.match(html, /aria-label="关闭" data-tooltip="关闭"/, '独立模态保留 × 关闭按钮')
  assert.match(html, /移入系统废纸篓/)
  assert.ok(!html.includes('aria-label="关闭" data-tooltip="关闭" style'), '关闭按钮不得额外改样式')
})

test('CollectionsFeed 与 PlatformManagerModal：无重复顶栏、摘要正文展示、无图隐藏空框及平台管理渲染', async () => {
  await renderWithMinimalDom(async () => {
    const CollectionsFeed = await loadSSRComponent('components/CollectionsFeed.vue')
    const feedHtml = await renderToString(vue.createSSRApp(CollectionsFeed, {
      groups: [{
        key: 'col-1',
        memberCount: 1,
        hasVideo: false,
        tags: ['x-bookmark'],
        displayTitle: '用 Gemini 迭代调整生成高审美官网',
        cover: {
          id: '201', uid: 'uid-201', title: '用 Gemini 迭代调整生成高审美官网', kind: 'link', ext: '',
          sizeBytes: 0, pixelWidth: 0, pixelHeight: 0, aspectRatio: 1,
          mountUid: '', space: 'collection', assetTier: 'source', tierLocked: false,
          sourceUrl: 'https://x.com/demo/status/1', createdAt: '2026-12-03T00:00:00Z', updatedAt: '2026-12-03T00:00:00Z',
          mediaUrl: '', thumbUrl: '',
          ocrStatus: 'none', missing: false, blurhash: '', dominantColors: [],
          previewText: '昨天分享的 Gemini 生成的官网很多人都来问怎么做的，整理了一篇案例与提示词拆解。',
          hoverHtmlUrl: '',
        },
      }],
      selectedIds: new Set(['201']),
      primarySelectedId: '201',
      loading: false,
      mounts: [],
      libraryReadOnly: false,
    }))
    assert.ok(!feedHtml.includes('feed-tools'), '收藏夹内容区不应重复渲染顶部平台工具栏')
    assert.match(feedHtml, /class="post-excerpt"[^>]*>昨天分享的 Gemini 生成的官网/)
    assert.ok(!feedHtml.includes('class="post-thumb"'), '无真实图片或视频的收藏卡不应渲染右侧空灰占位框')
    assert.match(feedHtml, /transform:translate\(20px,\s*16px\)/, '首张卡片应预留 16px 顶边距避免选中态被上边界截断')
    assert.doesNotMatch(feedHtml, /post-primary-tag|#x-bookmark|<time/)
    assert.ok(!feedHtml.includes('x.com</span>') && !feedHtml.includes('post-foot'), '收藏卡片不应重复展示域名或底部标签')
    assert.ok(!feedHtml.includes('转存为资产') && !feedHtml.includes('选择可写文件夹') && !feedHtml.includes('更多操作'), '收藏卡片不应渲染卡片级操作按钮')

    const PlatformManagerModal = await loadSSRComponent('components/PlatformManagerModal.vue')
    const modalHtml = await renderToString(vue.createSSRApp(PlatformManagerModal, {
      open: true,
      platforms: [],
      libraryReadOnly: false,
    }))
    assert.match(modalHtml, /平台与收藏导入/)
    assert.match(modalHtml, /内置平台/)
    assert.match(modalHtml, /自定义域名平台/)
    assert.match(modalHtml, /导入浏览器书签 \/ 收藏夹/)
  })
})

test('快照展示使用版号零，快速切换丢弃旧响应，失败清空预览并允许重试', async () => {
  await renderWithMinimalDom(async () => {
    const { useSnapshot } = await loadSSRComponent('composables/useSnapshot.ts') as typeof import('../../frontend/src/composables/useSnapshot.ts')
    const { effectScope, ref, nextTick } = frontendRequire('vue')
    const pending: Array<ReturnType<typeof Promise.withResolvers>> = []
    const calls: number[] = []
    window.mygo = { call(method: string, req: { versionNum: number }) {
      assert.equal(method, 'Assetry.ReadAssetVersionContent')
      calls.push(req.versionNum)
      const task = Promise.withResolvers()
      pending.push(task)
      return task.promise
    } } as unknown as typeof window.mygo
    const num = ref(0), scope = effectScope()
    const flush = () => new Promise(resolve => setImmediate(resolve))
    try {
      const { snapshot, error, retry } = scope.run(() => useSnapshot(() => 'A', () => num.value, () => 0))
      num.value = 3
      await nextTick()
      pending[1].resolve({ text: '预览 V3' })
      await flush()
      pending[0].resolve({ text: '迟到的展示 V2' })
      await flush()
      assert.equal(snapshot.value.text, '预览 V3')
      num.value = 0
      await nextTick()
      assert.equal(snapshot.value, undefined)
      pending[2].reject(new Error('快照已损坏'))
      await flush()
      assert.equal(error.value, '快照已损坏')
      retry()
      await nextTick()
      pending[3].resolve({ text: '展示 V2' })
      await flush()
      assert.deepEqual(calls, [0, 3, 0, 0])
      assert.equal(snapshot.value.text, '展示 V2')
      assert.equal(error.value, '')
    } finally { scope.stop() }
  })
})

test('DedupView：主内容页真 SSR 渲染页签与空态', async () => {
  await renderWithMinimalDom(async () => {
    const DedupView = await loadSSRComponent('components/DedupView.vue')
    const html = await renderToString(vue.createSSRApp(DedupView, { libraryReadOnly: false }))
    assert.match(html, /<section[^>]*class="dedup-page/)
    assert.match(html, /精确重复/)
    assert.match(html, /视觉相似/)
    assert.match(html, /无精确重复/)
  })
})

test('SidebarNav 与 TagAndRuleDialogs：标签折叠与智能规则组双页/三槽编辑 SSR 渲染', async () => {
  await renderWithMinimalDom(async () => {
    const SidebarNav = await loadSSRComponent('components/SidebarNav.vue')
    const navHtml = await renderToString(vue.createSSRApp(SidebarNav, {
      activeSection: 'library',
      counts: { assets: 1, all: 3, collections: 0, untagged: 0 },
      mounts: [],
      tags: [{ tag: '大头照', count: 2 }, { tag: 'DeepSeek', count: 3 }],
      activeScope: 'all',
      activeMountUid: '',
      activeSubPath: '',
      activePlatform: '',
      activeTags: [],
      treeByMount: {},
      loadingTreeMounts: {},
      connected: true,
      libraryReadOnly: false,
      saved: [{ id: 'r-1', name: 'AI 大头照', query: '', scope: 'all', tags: ['大头照'], tagsAny: ['DeepSeek'], tagsNot: ['废稿'] }],
    }))
    assert.match(navHtml, /class="section-toggle"[^>]*aria-expanded="true"/)
    assert.match(navHtml, /data-tooltip="新建标签或规则组"/)
    assert.match(navHtml, /规则组 \/ 搜索/)
    assert.match(navHtml, /aria-label="编辑规则组 AI 大头照"/)
    assert.match(navHtml, /含 #大头照 · 任一 #DeepSeek · 排除 #废稿/)

    const TagAndRuleDialogs = await loadSSRComponent('components/TagAndRuleDialogs.vue')
    const createHtml = await renderToString(vue.createSSRApp(TagAndRuleDialogs, {
      tagMode: 'create',
      tagInitial: '',
      tags: [{ tag: '大头照', count: 2 }],
      ruleMode: '',
      ruleInitial: null,
      libraryReadOnly: false,
    }))
    assert.match(createHtml, /role="tablist"/)
    assert.match(createHtml, />新建标签</)
    assert.match(createHtml, />新建规则组</)

    const editHtml = await renderToString(vue.createSSRApp(TagAndRuleDialogs, {
      tagMode: '',
      tagInitial: '',
      smartViewEdit: { id: 'r-1', name: 'AI 大头照', query: '', scope: 'all', tags: ['大头照'], tagsAny: ['DeepSeek'], tagsNot: ['废稿'] },
      tags: [{ tag: '大头照', count: 2 }, { tag: 'DeepSeek', count: 3 }, { tag: '废稿', count: 1 }],
      ruleMode: '',
      ruleInitial: null,
      libraryReadOnly: false,
    }))
    assert.match(editHtml, />编辑规则组</)
    assert.match(editHtml, /必须包含（ALL）/)
    assert.match(editHtml, /包含任一（ANY）/)
    assert.match(editHtml, /排除（NOT）/)
    assert.match(editHtml, /class="[^"]*\bis-selected\b[^"]*\brule-tag-pill\b[^"]*"|class="[^"]*\brule-tag-pill\b[^"]*\bis-selected\b[^"]*"/)
    assert.match(editHtml, /class="[^"]*\bis-not\b[^"]*"/)
  })
})

test('SettingsModal 模型设置区：SSR 渲染仅含极简单连接、收藏自动摘要与语义搜索，无规则试跑与模型池', async () => {
  await renderWithMinimalDom(async () => {
    const SettingsModal = await loadSSRComponent('components/SettingsModal.vue')
    const html = await renderToString(vue.createSSRApp(SettingsModal, {
      open: true,
      initialSection: 'models',
      mounts: [],
      hubDataDir: '/tmp/assetry',
      libraryReadOnly: false,
    }))
    assert.match(html, />模型</)
    assert.match(html, />模型连接</)
    assert.match(html, /Base URL/)
    assert.match(html, /API Key/)
    assert.match(html, /默认模型/)
    assert.match(html, /收藏夹自动标题与概要/)
    assert.match(html, /外部文本嵌入模型（留空使用 Apple 端侧）/)
    assert.match(html, /保存模型设置/)
    assert.doesNotMatch(html, /模型与规则|启用模型池|自定义 AI 规则|抓取并试跑|添加提供方|功能绑定/)
  })
})
