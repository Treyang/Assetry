// 次级抽屉右边界线拖拽与箭头对齐回归守卫（对应秋老师 2026-12-29 截图拍板）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { useLayoutState } from '../../frontend/src/composables/useLayoutState.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

function makeEdgeHandleMock() {
  const listeners = new Map<string, Set<(ev: PointerEvent) => void>>()
  let captured: number | null = null
  const handle = {
    setPointerCapture: (id: number) => { captured = id },
    hasPointerCapture: (id: number) => captured === id,
    releasePointerCapture: (id: number) => { if (captured === id) captured = null },
    addEventListener: (ev: string, fn: (ev: PointerEvent) => void) => {
      if (!listeners.has(ev)) listeners.set(ev, new Set())
      listeners.get(ev)!.add(fn)
    },
    removeEventListener: (ev: string, fn: (ev: PointerEvent) => void) => {
      listeners.get(ev)?.delete(fn)
    },
  }
  return {
    handle,
    get captured() { return captured },
    emit(ev: string, clientX: number) {
      for (const fn of [...(listeners.get(ev) ?? [])]) fn({ clientX, pointerId: 9 } as PointerEvent)
    },
    totalListeners() {
      return [...listeners.values()].reduce((s, set) => s + set.size, 0)
    },
  }
}

test('startEdgeDrag：仅响应鼠标左键，右键/中键在分隔线上按下不启动拖拽', () => {
  const layout = useLayoutState()
  for (const button of [2, 1]) {
    let prevented = false
    const mock = makeEdgeHandleMock()
    layout.startEdgeDrag('left', {
      button, pointerId: 9, clientX: 300, currentTarget: mock.handle,
      preventDefault: () => { prevented = true },
    } as unknown as PointerEvent)
    assert.equal(layout.edgeDragging.value, false, `button=${button} 不得启动左分隔线拖拽`)
    assert.equal(prevented, false, `非左键不应 preventDefault（保留右键菜单能力）`)
    assert.equal(mock.totalListeners(), 0, '非左键不得挂载拖动监听')
  }
  assert.equal(layout.sidebarWidth.value, 260)
})

test('startEdgeDrag：左键按下-拖动-松开后侧栏宽度实时变化并释放指针捕获，宽度保持在 180–360', () => {
  const layout = useLayoutState()
  const mock = makeEdgeHandleMock()
  let prevented = false
  layout.startEdgeDrag('left', {
    button: 0, pointerId: 9, clientX: 300, currentTarget: mock.handle,
    preventDefault: () => { prevented = true },
  } as unknown as PointerEvent)
  assert.equal(prevented, true)
  assert.equal(layout.edgeDragging.value, true, '左键按下即进入拖拽态，关闭 .island-panes 过渡')
  assert.equal(mock.captured, 9)

  mock.emit('pointermove', 372)
  assert.equal(layout.sidebarWidth.value, 332)
  mock.emit('pointermove', 900)
  assert.equal(layout.sidebarWidth.value, 360, '向右超界钳位到 360px')
  mock.emit('pointermove', -500)
  assert.equal(layout.sidebarWidth.value, 180, '向左超界钳位到 180px')

  mock.emit('pointerup', -500)
  assert.equal(layout.edgeDragging.value, false, '左键松开后退出拖拽态')
  assert.equal(mock.captured, null, '松手后释放指针捕获，避免鼠标移出后残留拖拽光标')
  assert.equal(mock.totalListeners(), 0)
})

test('分隔线拖拽视觉与无障碍守卫：悬停出现横向拖拽图标与整条高亮线、宽度 12px 热区居中于分界线、拖拽时全局保持 col-resize 光标', () => {
  const app = read('App.vue')
  // 左分隔线元素必须暴露当前宽度并携带把手图标
  const handleTag = app.split('\n').find(l => l.includes('edge-handle-left') && l.includes('data-edge="left"')) ?? ''
  assert.ok(handleTag, 'App.vue 应存在左侧抽屉右边界分隔线元素')
  assert.ok(handleTag.includes(':aria-valuenow="sidebarWidth"') && handleTag.includes(':aria-valuemin="180"') && handleTag.includes(':aria-valuemax="360"'), '分隔线须暴露 aria-valuenow/min/max 供辅助功能读取当前宽度')
  assert.ok(handleTag.includes('class="edge-grip"') && handleTag.includes('<svg'), '分隔线内须包含横向双箭头拖拽图标 SVG')
  assert.ok(handleTag.includes("'is-dragging': edgeDragging"), '分隔线须随 edgeDragging 切换 is-dragging 高亮态')
  assert.ok(app.includes('.edge-handle-left::after { content: none; }'), '左分隔线须关闭旧 4px 药丸 ::after，避免与横向双箭头拖拽图标重叠')

  // 热区以分界线为中心、宽 12px（覆盖线两侧各 6px），不再只覆盖线的一侧或偏移
  const leftRule = app.match(/\.edge-handle-left\s*\{([^}]+)\}/)?.[1] ?? ''
  assert.ok(leftRule.includes('--handle-hit: 12px'), '左分隔线拖拽热区宽度应为 12px')
  const posRule = app.match(/\.edge-handle-left\[data-edge='left'\],\s*\.edge-handle\[data-edge='left'\]\s*\{([^}]+)\}/)?.[1]
    ?? app.match(/\.edge-handle\[data-edge='left'\]\s*\{([^}]+)\}/)?.[1] ?? ''
  assert.ok(posRule.includes('left: calc(var(--window-left-track) - var(--handle-hit) / 2)'), '拖拽热区中心必须用 --window-left-track 精确定位在抽屉右边界线上（--window-left-width 的 @property inherits:false 不会继承给子元素！）')

  // 悬停/聚焦/拖拽均同时显示高亮细线和拖拽图标
  assert.match(app, /\.edge-handle-left::before\s*\{[^}]*background: var\(--ds-accent\)[^}]*opacity: 0/, '左分隔线须提供整条强调色高亮线')
  assert.match(app, /\.edge-handle-left:hover \.edge-grip,[^{]*\.edge-handle-left\.is-dragging \.edge-grip\s*\{[^}]*opacity: 1/, '悬停、键盘聚焦或拖拽时分隔线必须显示拖拽图标')
  assert.match(app, /\.edge-handle-left:hover::before,[^{]*\.edge-handle-left\.is-dragging::before\s*\{[^}]*opacity: (?:1|\.55)/, '悬停或拖拽时整条右边界线高亮')

  // 拖拽过程中鼠标移出热区也不丢失 col-resize 光标
  assert.match(app, /\.app-shell\[data-edge-dragging\][^{]*\{[^}]*cursor: col-resize !important/, '拖拽期间全局指针须保持 col-resize 拖拽光标')
})

test('前进箭头顶点与右边界线同源约束：拖动全程 TopToolbar 箭头锚定 --window-left-track（即实时 sidebarWidth）', () => {
  const app = read('App.vue')
  const toolbar = read('components/TopToolbar.vue')
  assert.ok(app.includes("'--window-left-track': `${sidebarWidth}px`"), 'app-shell 的 --window-left-track 必须绑定实时 sidebarWidth')
  assert.ok(toolbar.includes('--drawer-edge: calc(var(--window-rail-width) + var(--window-left-track) + var(--drawer-border) / 2)'), '顶栏 --drawer-edge 必须由同一个 --window-left-track 计算，保证拖宽时箭头顶点同步跟随分界线')
})
