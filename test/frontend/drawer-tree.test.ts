// 次级抽屉不限深度目录树回归：
// 纯逻辑（缩进梯度、祖先路径、children 归一化）+ 真实 Vue 递归组件挂载行为（第 9 层渲染、点击切换、键盘导航、自动展开祖先、非选中挂载请求树）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import vm from 'node:vm'
import {
  drawerIndentPx,
  ancestorPathsOf,
  normalizeTreeNodes,
  findTreeNodeByPath,
  treeNodeExpandedStyle,
} from '../../frontend/src/utils/drawerTree.ts'
import type { TreeNodeDTO } from '../../frontend/src/types/ipc.ts'

const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const frontendDir = path.join(rootDir, 'frontend')
const frontendRequire = createRequire(path.join(frontendDir, 'package.json'))
const vue = frontendRequire('vue') as typeof import('vue')
const sfc = frontendRequire('vue/compiler-sfc') as {
  parse(source: string, opts?: { filename?: string }): { descriptor: { filename: string }; errors: unknown[] }
  compileScript(descriptor: unknown, opts: Record<string, unknown>): { content: string }
}
const esbuild = (createRequire(frontendRequire.resolve('vite'))('esbuild')) as {
  build(opts: Record<string, unknown>): Promise<{ outputFiles: Array<{ text: string }> }>
}

// Node 环境补齐 WebView 原生对象（仅测试沙箱桩，产品代码不依赖其特殊行为）
const g = globalThis as unknown as Record<string, unknown>
if (!g.ResizeObserver) {
  g.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
}
if (!g.window) {
  g.window = { matchMedia: () => ({ matches: false }), addEventListener() {}, removeEventListener() {} }
}
if (!g.HTMLElement) {
  g.HTMLElement = class {}
}
if (!g.document) {
  g.document = { documentElement: { dataset: {} } }
}

async function loadClientComponent(relFromSrc: string): Promise<unknown> {
  const entry = path.join(frontendDir, 'src', relFromSrc)
  let counter = 0
  const vueSfcPlugin = {
    name: 'assetry-vue-client-sfc',
    setup(build: { onLoad(f: { filter: RegExp }, cb: (a: { path: string }) => unknown): void }) {
      build.onLoad({ filter: /\.vue$/ }, (args) => {
        const source = readFileSync(args.path, 'utf8')
        const { descriptor, errors } = sfc.parse(source, { filename: args.path })
        if (errors.length) throw new Error(`SFC parse failed: ${errors.map(String).join('; ')}`)
        const compiled = sfc.compileScript(descriptor, { id: `t-${++counter}`, inlineTemplate: true })
        return { contents: compiled.content, loader: 'ts', resolveDir: path.dirname(args.path) }
      })
    },
  }
  const result = await esbuild.build({
    entryPoints: [entry], bundle: true, write: false, format: 'cjs', platform: 'node', target: 'es2022',
    external: ['vue'], plugins: [vueSfcPlugin],
  })
  const code = result.outputFiles[0].text
  const moduleObj: { exports: Record<string, unknown> } = { exports: {} }
  const fn = vm.runInThisContext(`(function(require, module, exports) {\n${code}\n})`, { filename: entry })
  fn((spec: string) => frontendRequire(spec), moduleObj, moduleObj.exports)
  return (moduleObj.exports as { default?: unknown }).default ?? moduleObj.exports
}

// 极简内存 DOM 渲染器：让 Vue 真实执行响应式、props、递归组件、事件与生命周期，无需浏览器
interface FakeEl {
  tag: string
  props: Record<string, unknown>
  parent: FakeEl | null
  children: FakeEl[]
  text: string
  classes(): Set<string>
  closest(sel: string): FakeEl | null
  querySelector(sel: string): FakeEl | null
  querySelectorAll(sel: string): FakeEl[]
  getBoundingClientRect(): { left: number; right: number; top: number; bottom: number; width: number; height: number }
  focus?(): void
  getClientRects?(): unknown[]
  getAttribute?(k: string): string | null
  addEventListener(): void
  removeEventListener(): void
}

function matchesCompound(el: FakeEl, sel: string): boolean {
  const rawTag = sel.split('.')[0]
  if (rawTag && /^[a-zA-Z]/.test(rawTag) && el.tag !== rawTag) return false
  const dotParts = sel.split('.').slice(1)
  const cls = el.classes()
  return dotParts.every(c => cls.has(c))
}

function matchesSelectorChain(el: FakeEl, chain: string): boolean {
  const tokens = chain.trim().split(/\s+/).filter(Boolean)
  if (!tokens.length) return false
  if (!matchesCompound(el, tokens[tokens.length - 1])) return false
  let cur = el.parent
  for (let i = tokens.length - 2; i >= 0; i--) {
    while (cur && !matchesCompound(cur, tokens[i])) cur = cur.parent
    if (!cur) return false
    cur = cur.parent
  }
  return true
}

const TestHTMLElement = g.HTMLElement as new () => object

function makeRenderer() {
  const doc = {
    createElement: (tag: string) => createEl(tag),
    createText: (text: string): FakeEl => ({ ...createEl('#text'), text }),
    createComment: (text: string): FakeEl => ({ ...createEl('#comment'), text }),
  }
  function createEl(tag: string): FakeEl {
    const el = Object.assign(new TestHTMLElement(), {
      tag, props: {}, parent: null, children: [], text: '', scrollTop: 0, scrollHeight: 1200, clientHeight: 600,
      classes() {
        return new Set(String(this.props.class || (this as any).className || '').split(/\s+/).filter(Boolean))
      },
      closest(sel: string) {
        let cur: FakeEl | null = this
        while (cur) { if (sel.split(',').some(part => matchesSelectorChain(cur, part))) return cur; cur = cur.parent }
        return null
      },
      querySelector(sel: string) { return this.querySelectorAll(sel)[0] ?? null },
      querySelectorAll(sel: string): FakeEl[] {
        const sels = sel.split(',').map(s => s.trim())
        const out: FakeEl[] = []
        const walk = (n: FakeEl) => {
          for (const c of n.children) {
            if (c.tag.startsWith('#')) continue
            if (sels.some(s => matchesSelectorChain(c, s))) out.push(c)
            walk(c)
          }
        }
        walk(this)
        return out
      },
      getBoundingClientRect() {
        // 依据缩进嵌套深度给每个节点一个合理盒子，让 revealRow 真实计算滚动
        let depth = 0, cur: FakeEl | null = this
        while (cur) { if (cur.classes().has('folder-branch')) depth++; cur = cur.parent }
        const left = depth * 12
        return { left, right: left + 80, top: 0, bottom: 28, width: 80, height: 28 }
      },
      scrollTo(opts: { top?: number; behavior?: string } | number, y?: number) { this.scrollTop = typeof opts === 'number' ? (y ?? 0) : (opts.top ?? 0) },
      focus() {},
      getClientRects() { return [this.getBoundingClientRect()] },
      getAttribute(k: string) { return this.props[k] ?? null },
      addEventListener() {},
      removeEventListener() {},
    })
    return el as unknown as FakeEl
  }
  const hostOps = {
    patchProp(el: FakeEl, key: string, _prev: unknown, next: unknown) {
      if (key === 'class') { el.props.class = next ?? ''; (el as any).className = String(next ?? '') }
      else if (next === null || next === undefined) delete el.props[key]
      else el.props[key] = next
    },
    insert(el: FakeEl, parent: FakeEl, anchor?: FakeEl | null) {
      if (el.parent) {
        const i = el.parent.children.indexOf(el)
        if (i >= 0) el.parent.children.splice(i, 1)
      }
      el.parent = parent
      if (anchor) {
        const idx = parent.children.indexOf(anchor)
        parent.children.splice(idx >= 0 ? idx : parent.children.length, 0, el)
      } else parent.children.push(el)
    },
    remove(el: FakeEl) {
      if (el.parent) {
        const i = el.parent.children.indexOf(el)
        if (i >= 0) el.parent.children.splice(i, 1)
        el.parent = null
      }
    },
    createElement: (tag: string) => createEl(tag),
    createText: (text: string) => ({ ...createEl('#text'), text } as FakeEl),
    createComment: (text: string) => ({ ...createEl('#comment'), text } as FakeEl),
    setElementText(el: FakeEl, text: string) {
      el.children = []
      if (text) { const t = { ...createEl('#text'), text } as FakeEl; t.parent = el; el.children.push(t) }
    },
    setText(el: FakeEl, text: string) { el.text = text },
    parentNode: (el: FakeEl) => el.parent,
    nextSibling(el: FakeEl) {
      if (!el.parent) return null
      const i = el.parent.children.indexOf(el)
      return el.parent.children[i + 1] ?? null
    },
    querySelector: () => null,
    setScopeId() {},
    insertStaticContent: () => [createEl('#static'), createEl('#static')] as [FakeEl, FakeEl],
  }
  const renderer = (vue as unknown as { createRenderer(o: unknown): { createApp(...a: unknown[]): { mount(c: FakeEl): unknown; unmount(): void } } }).createRenderer(hostOps)
  return { renderer, createEl }
}

function collectText(el: FakeEl): string {
  if (el.tag === '#text') return el.text
  return el.children.map(collectText).join('')
}

function buildChain(depth: number): TreeNodeDTO {
  const root: TreeNodeDTO = { path: '摄影', name: '摄影', depth: 1, fileCount: 0, totalCount: depth, children: [] }
  let cur = root, parentPath = '摄影'
  for (let lv = 2; lv <= depth; lv++) {
    const name = lv === depth ? '第9层叶目录' : `层${lv}`
    const path = `${parentPath}/${name}`
    const child: TreeNodeDTO = { path, name, depth: lv, fileCount: lv === depth ? 1 : 0, totalCount: depth - lv + 1, children: [] }
    cur.children = [child]
    cur = child
    parentPath = path
  }
  return root
}

test('drawerTree 纯函数：第 1/2 级 20px 缩进、第 3 级起 12px 紧凑缩进，与原型几何一致', () => {
  assert.equal(drawerIndentPx(1), 20)
  assert.equal(drawerIndentPx(2), 20, '第 2 级目录缩进仍是原版 20px')
  assert.equal(drawerIndentPx(3), 12, '第 3 级目录使用紧凑 12px 缩进')
  assert.equal(drawerIndentPx(4), 12)
  assert.equal(treeNodeExpandedStyle(1, true), false, '第 1 级目录所在外层容器使用常规 20px')
  assert.equal(treeNodeExpandedStyle(2, true), true, '第 2 级节点的子目录容器（第 3 级）开启紧凑缩进')
  assert.equal(treeNodeExpandedStyle(5, true), true)
  assert.equal(treeNodeExpandedStyle(5, false), false)
})

test('drawerTree 纯函数：祖先路径、按路径查找、递归 children 空值归一化', () => {
  assert.deepEqual(ancestorPathsOf('摄影/自然风光/青海'), ['摄影', '摄影/自然风光'])
  assert.deepEqual(ancestorPathsOf('摄影'), [])
  assert.deepEqual(ancestorPathsOf(''), [])

  // 后端若序列化出 null children（旧接口/异常 IPC）必须安全归一化为 []，防止 .length 崩溃
  const raw = [{ path: 'a', name: 'a', depth: 1, fileCount: 0, totalCount: 2, children: [{ path: 'a/b', name: 'b', depth: 2, fileCount: 2, totalCount: 2, children: null }] }] as unknown
  const norm = normalizeTreeNodes(raw)
  assert.equal(Array.isArray(norm[0].children), true)
  assert.equal(Array.isArray(norm[0].children[0].children), true)
  assert.equal(norm[0].children[0].children.length, 0)
  assert.deepEqual(normalizeTreeNodes(null), [])
  assert.equal(findTreeNodeByPath(norm, 'a/b')?.name, 'b')
  assert.equal(findTreeNodeByPath(norm, 'a/c'), null)
})

function mountSidebar(SidebarNav: unknown, state: Record<string, unknown>) {
  const { renderer, createEl } = makeRenderer()
  const h = vue.h as (...args: unknown[]) => unknown
  const Root = {
    setup() {
      return () => h(SidebarNav, state)
    },
  }
  const host = createEl('div')
  const app = renderer.createApp(Root as object)
  app.mount(host)
  return { host, unmount: () => app.unmount() }
}

test('SidebarNav 递归树真实渲染：第 9 层目录可逐级展开选中，无子项节点无 aria-expanded', async () => {
  const SidebarNav = await loadClientComponent('components/SidebarNav.vue')
  const emitted: Array<{ event: string; args: unknown[] }> = []
  const state = vue.reactive({
    activeSection: 'library',
    counts: { assets: 1, all: 1, collections: 0, untagged: 0 },
    mounts: [{ uid: 'm1', name: '工作资料', rootPath: '/tmp/m1', kind: 'user', capability: 'read_write', state: 'online', itemCount: 9, isSystem: false, viewMode: 'gallery', defaultTier: 'source' }],
    tags: [],
    activeScope: 'mount',
    activeMountUid: 'm1',
    activeSubPath: '摄影',
    activePlatform: '',
    activeTags: [] as string[],
    treeByMount: { m1: [buildChain(9)] } as Record<string, TreeNodeDTO[]>,
    loadingTreeMounts: {} as Record<string, boolean>,
    connected: true,
    libraryReadOnly: false,
    onSelectMount: (mountUid: string, subPath = '') => {
      emitted.push({ event: 'select-mount', args: [mountUid, subPath] })
      state.activeMountUid = mountUid
      state.activeSubPath = subPath
    },
    onExpandMount: (...args: unknown[]) => { emitted.push({ event: 'expand-mount', args }) },
  })
  const { host, unmount } = mountSidebar(SidebarNav, state)
  await vue.nextTick()

  const labels = () => host.querySelectorAll('.sub-row .row-label').map(e => collectText(e))
  const clickSubRow = async (idx: number) => {
    const row = host.querySelectorAll('.sub-row')[idx]
    assert.ok(row, `第 ${idx} 个目录行应存在`)
    row.props.onClick?.({ currentTarget: row })
    await vue.nextTick()
  }

  assert.deepEqual(labels(), ['摄影'], '挂载默认收起时只显示第 1 级目录')
  await clickSubRow(0) // 再次点击已选中的「摄影」→ 展开其子目录
  assert.deepEqual(labels(), ['摄影', '层2'])

  for (let lv = 2; lv <= 8; lv++) await clickSubRow(lv - 1)

  const allLabels = labels()
  assert.equal(allLabels.length, 9, '第 9 层目录应完整渲染在抽屉树中')
  assert.equal(allLabels[8], '第9层叶目录')

  const rows = host.querySelectorAll('.sub-row')
  assert.ok(!rows[0].classes().has('is-third'), '第 1 级子目录保持原版主对比色（无 is-third）')
  for (let i = 1; i < rows.length; i++) {
    assert.ok(rows[i].classes().has('is-third'), `第 ${i + 1} 级子目录应使用深层弱明度（与原版第 2 级一致）`)
  }
  const subtrees = host.querySelectorAll('.subtree')
  assert.ok(!subtrees[0].classes().has('is-compact'), '第 1 级目录容器不启用紧凑缩进')
  assert.ok(!subtrees[1].classes().has('is-compact'), '第 2 级目录容器保持原版 20px 缩进')
  for (let i = 2; i < subtrees.length; i++) {
    assert.ok(subtrees[i].classes().has('is-compact'), `第 ${i + 1} 级目录容器应启用紧凑 12px 缩进`)
  }

  await clickSubRow(8)
  const lastSel = emitted.filter(e => e.event === 'select-mount').pop()
  assert.deepEqual(lastSel?.args, ['m1', '摄影/层2/层3/层4/层5/层6/层7/层8/第9层叶目录'])
  assert.equal(host.querySelectorAll('.sub-row')[8].props['aria-expanded'], undefined, '叶目录不应渲染 aria-expanded')
  assert.ok(host.querySelectorAll('.sub-row')[8].classes().has('is-active'), '点击第 9 层叶目录后该行必须立即高亮选中')

  // 键盘 ArrowLeft 在展开的父目录上原位收起，ArrowRight 展开
  const layer8Row = host.querySelectorAll('.sub-row')[7]
  layer8Row.props.onKeydown?.({ key: 'ArrowLeft', preventDefault() {}, isComposing: false, keyCode: 37, currentTarget: layer8Row })
  await vue.nextTick()
  assert.equal(labels().length, 8, 'ArrowLeft 在展开的深层父目录上应收起其子级')
  layer8Row.props.onKeydown?.({ key: 'ArrowRight', preventDefault() {}, isComposing: false, keyCode: 39, currentTarget: layer8Row })
  await vue.nextTick()
  assert.equal(labels().length, 9, 'ArrowRight 应重新展开深层子级')

  layer8Row.props.onKeydown?.({ key: 'ArrowLeft', isComposing: true, keyCode: 229, preventDefault() {}, currentTarget: layer8Row })
  await vue.nextTick()
  assert.equal(labels().length, 9, '输入法合成期间不得误收起子目录')

  unmount()
})

test('SidebarNav 外部选中深层路径时自动展开挂载与祖先链并请求未加载目录树', async () => {
  const SidebarNav = await loadClientComponent('components/SidebarNav.vue')
  const expandedEmits: string[] = []
  const deepPath = '摄影/层2/层3/层4/层5/层6/层7/层8/第9层叶目录'
  const state = vue.reactive({
    activeSection: 'library',
    counts: { assets: 1, all: 1, collections: 0, untagged: 0 },
    mounts: [{ uid: 'm2', name: '深层库', rootPath: '/tmp/m2', kind: 'user', capability: 'read_write', state: 'online', itemCount: 9, isSystem: false, viewMode: 'gallery', defaultTier: 'source' }],
    tags: [],
    activeScope: 'mount',
    activeMountUid: 'm2',
    activeSubPath: deepPath,
    activePlatform: '',
    activeTags: [] as string[],
    treeByMount: {} as Record<string, TreeNodeDTO[]>,
    loadingTreeMounts: {} as Record<string, boolean>,
    connected: true,
    libraryReadOnly: false,
    onExpandMount: (uid: string) => { expandedEmits.push(uid) },
    onSelectMount: () => {},
  })
  const { host, unmount } = mountSidebar(SidebarNav, state)
  await vue.nextTick()
  assert.ok(expandedEmits.includes('m2'), '挂载目录树未加载时应自动请求 expand-mount')

  state.treeByMount.m2 = [buildChain(9)]
  await vue.nextTick()
  await vue.nextTick()
  const labels = host.querySelectorAll('.sub-row .row-label').map(e => collectText(e))
  assert.ok(labels.includes('第9层叶目录'), `历史/外部路由直达第 9 层时应自动展开祖先链，实际可见 ${labels.join(',')}`)
  const activeRows = host.querySelectorAll('.sub-row.is-active')
  assert.equal(activeRows.length, 1)
  assert.equal(collectText(activeRows[0]), '第9层叶目录1', '深层选中行同时显示目录名与总数')
  unmount()
})

test('App 与抽屉宽度集成守卫：expandMount 归一化 children、默认侧栏宽 260px 且仍可拖 180–360px', () => {
  const appSrc = readFileSync(path.join(frontendDir, 'src/App.vue'), 'utf8')
  assert.ok(appSrc.includes('normalizeTreeNodes'), 'App.vue expandMount 必须经过 normalizeTreeNodes 防止 children 为 null')
  assert.ok(appSrc.includes('import { normalizeTreeNodes }'), 'App.vue 应导入 drawerTree 工具')
  const layoutSrc = readFileSync(path.join(frontendDir, 'src/composables/useLayoutState.ts'), 'utf8')
  assert.match(layoutSrc, /sidebarWidth = ref\(260\)/, '次级抽屉默认宽度应为原型确认的 260px')
  assert.ok(layoutSrc.includes("edge === 'left' ? 360 : 560") && layoutSrc.includes('Math.max(180, next)'), '左栏拖动钳位仍保持 180–360px')
  const branchSrc = readFileSync(path.join(frontendDir, 'src/components/SidebarTreeBranch.vue'), 'utf8')
  assert.ok(branchSrc.includes('margin-left: auto') && branchSrc.includes('flex: 1; min-width: 0'), 'SidebarTreeBranch.vue 内必须自包含 row-count 右对齐与 row-label 弹性收缩规则')
  assert.ok(branchSrc.includes('<SidebarTreeBranch') && !branchSrc.includes('iframe'), '目录分支必须由递归组件自引用渲染，严禁 iframe')
})
