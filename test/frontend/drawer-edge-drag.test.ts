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

test('分隔线拖拽极简守卫：只保留 col-resize 指针变化与拖拽功能，无提示卡片、高亮线、手柄图标或短竖线', () => {
  const app = read('App.vue')
  const handleTag = app.split('\n').find(l => l.includes('edge-handle-left') && l.includes('data-edge="left"')) ?? ''
  assert.ok(handleTag, 'App.vue 应存在左侧抽屉右边界分隔线元素')
  assert.ok(handleTag.includes(':aria-valuenow="sidebarWidth"') && handleTag.includes(':aria-valuemin="180"') && handleTag.includes(':aria-valuemax="360"'), '分隔线须暴露 aria-valuenow/min/max 供辅助功能读取当前宽度')
  assert.ok(handleTag.includes(`@pointerdown="startEdgeDrag('left', $event)"`), '分隔线须保留左键拖拽入口')
  assert.ok(handleTag.trimEnd().endsWith('/>'), '左分隔线须为空元素，不内嵌任何手柄图标或装饰子节点')

  // 秋老师 2026-12-29 拍板：删掉多余装饰，保持简洁，其他什么都不要加
  assert.ok(!handleTag.includes('data-tooltip'), '左分隔线不得携带 data-tooltip 提示卡片')
  assert.ok(!app.includes('左右拖动调整抽屉宽度'), '不得残留左右拖动提示文案')
  assert.ok(!app.includes('edge-grip') && !app.includes('onDrawerEdgePointerMove') && !app.includes('--grip-y'), '须彻底移除横向双箭头拖拽手柄与跟随鼠标定位脚本')
  assert.ok(!app.includes('.edge-handle-left::before') && !app.includes('.edge-handle-left.is-dragging'), '左分隔线不得渲染整条高亮竖线或拖拽态高亮样式')
  assert.ok(app.includes('.edge-handle.edge-handle-left::after { content: none; }'), '左分隔线须以更高优先级关闭 ::after 短竖线药丸，防止通用 .edge-handle::after 后写覆盖')
  assert.ok(app.lastIndexOf('.edge-handle.edge-handle-left::after') > app.lastIndexOf('.edge-handle:hover::after'), '左分隔线关闭 ::after 的规则必须放在通用 ::after 规则之后，确保计算样式 content 为 none')

  // 热区以分界线为中心、宽 12px（覆盖线两侧各 6px）
  const leftRule = app.match(/\.edge-handle-left\s*\{([^}]+)\}/)?.[1] ?? ''
  assert.ok(leftRule.includes('--handle-hit: 12px'), '左分隔线拖拽热区宽度应为 12px')
  const posRule = app.match(/\.edge-handle-left\[data-edge='left'\],\s*\.edge-handle\[data-edge='left'\]\s*\{([^}]+)\}/)?.[1]
    ?? app.match(/\.edge-handle\[data-edge='left'\]\s*\{([^}]+)\}/)?.[1] ?? ''
  assert.ok(posRule.includes('left: calc(var(--window-left-track) - var(--handle-hit) / 2)'), '拖拽热区中心必须用 --window-left-track 精确定位在抽屉右边界线上（--window-left-width 的 @property inherits:false 不会继承给子元素！）')

  // 仅保留鼠标悬停/拖拽时的指针变化与拖拽中防选中
  const baseRule = app.match(/\.edge-handle\s*\{([^}]+)\}/)?.[1] ?? ''
  assert.ok(baseRule.includes('cursor: col-resize'), '悬停分隔线时系统指针须变为 col-resize 左右拖拽形态')
  assert.match(app, /\.app-shell\[data-edge-dragging\][^{]*\{[^}]*cursor: col-resize !important[^}]*user-select: none !important/, '拖拽期间全局保持 col-resize 指针并防止误选文字')
})

test('收起边栏图标右边线与右边界线同源约束：拖动全程 TopToolbar 锚定 --window-left-track（即实时 sidebarWidth）', () => {
  const app = read('App.vue')
  const toolbar = read('components/TopToolbar.vue')
  assert.ok(app.includes("'--window-left-track': `${sidebarWidth}px`"), 'app-shell 的 --window-left-track 必须绑定实时 sidebarWidth')
  assert.ok(toolbar.includes('--drawer-edge: calc(var(--window-rail-width) + var(--window-left-track) + var(--drawer-border) / 2)'), '顶栏 --drawer-edge 必须由同一个 --window-left-track 计算，保证拖宽时收起边栏图标右边线同步跟随分界线')
})
