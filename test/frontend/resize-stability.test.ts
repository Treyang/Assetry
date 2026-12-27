// 回归守卫：缓慢拉伸面板/窗口并突然停住时，画廊与收藏夹卡片不得发生延迟跳闪。
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { useLayoutState } from '../../frontend/src/composables/useLayoutState.ts'
import { COLUMN_HYSTERESIS_PX, FEED_TWO_COL_WIDTH, feedColumnCountStable } from '../../frontend/src/utils/gridLayout.ts'

const readSrc = (rel: string) => readFileSync(resolve('frontend/src', rel), 'utf8')

function createFakeTimers() {
  let nextId = 1
  const tasks = new Map<number, () => void>()
  return {
    setTimeoutFn: (fn: () => void, _ms: number) => {
      const id = nextId++
      tasks.set(id, fn)
      return id as unknown as ReturnType<typeof setTimeout>
    },
    clearTimeoutFn: (id: ReturnType<typeof setTimeout> | undefined) => {
      if (id !== undefined) tasks.delete(id as unknown as number)
    },
    pendingCount: () => tasks.size,
  }
}

test('useLayoutState.startEdgeDrag：拖拽期禁用过渡不冻结重排，停手无延迟解冻跳闪', () => {
  const timers = createFakeTimers()
  const layout = useLayoutState({ setTimeoutFn: timers.setTimeoutFn, clearTimeoutFn: timers.clearTimeoutFn })

  // 先模拟一次面板开关过渡冻结，再立刻开始慢拖分割线
  layout.freezeLayoutForTransition()
  assert.equal(layout.layoutFrozen.value, true)
  assert.equal(timers.pendingCount(), 1)

  const listeners = new Map<string, Set<(ev: PointerEvent) => void>>()
  let capturedPointerId = -1
  const handle = {
    setPointerCapture: (id: number) => { capturedPointerId = id },
    addEventListener: (ev: string, fn: (ev: PointerEvent) => void) => {
      if (!listeners.has(ev)) listeners.set(ev, new Set())
      listeners.get(ev)!.add(fn)
    },
    removeEventListener: (ev: string, fn: (ev: PointerEvent) => void) => {
      listeners.get(ev)?.delete(fn)
    },
  }

  let prevented = false
  layout.startEdgeDrag('left', {
    pointerId: 7,
    clientX: 200,
    currentTarget: handle,
    preventDefault: () => { prevented = true },
  } as unknown as PointerEvent)

  assert.equal(prevented, true)
  assert.equal(capturedPointerId, 7)
  assert.equal(layout.edgeDragging.value, true, '拖拽期必须暴露 edgeDragging 以关闭 .island-panes CSS 过渡')
  assert.equal(layout.layoutFrozen.value, false, '拖拽期应跟随 rAF 实时重排而非冻结后骤停跳闪')
  assert.equal(timers.pendingCount(), 0, '开始拖拽必须清理残留冻结定时器')

  // 缓慢拉伸（1px 步进）
  for (let dx = 1; dx <= 25; dx++) {
    for (const fn of listeners.get('pointermove') ?? []) {
      fn({ clientX: 200 + dx } as PointerEvent)
    }
  }
  assert.equal(layout.sidebarWidth.value, 205)

  // 拖拽中途若误收到 transitionend 应被忽略且保持拖拽态
  layout.onPaneTransitionEnd({ propertyName: '--window-left-width' } as TransitionEvent)
  assert.equal(layout.edgeDragging.value, true)

  // 突然停手释放：不得挂出 60ms 延迟解冻定时器，也不得遗留监听
  for (const fn of [...(listeners.get('pointerup') ?? [])]) {
    fn({ clientX: 225 } as PointerEvent)
  }
  assert.equal(layout.edgeDragging.value, false)
  assert.equal(layout.layoutFrozen.value, false)
  assert.equal(timers.pendingCount(), 0, '停手后不得有延迟解冻定时器导致二次跳闪')
  assert.equal(listeners.get('pointermove')?.size ?? 0, 0)
  assert.equal(listeners.get('pointerup')?.size ?? 0, 0)
  assert.equal(listeners.get('pointercancel')?.size ?? 0, 0)
})

test('feedColumnCountStable：1060px 临界带 ±24px 迟滞防慢拖跳列', () => {
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH - 1, 0), 1)
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH, 0), 2)

  // 从 1 列缓慢拉宽到 1060~1083 仍保持 1 列，越过 1084 才切 2 列
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH, 1), 1)
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH + COLUMN_HYSTERESIS_PX - 1, 1), 1)
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH + COLUMN_HYSTERESIS_PX, 1), 2)

  // 从 2 列缓慢收窄到 1036~1059 仍保持 2 列，跌破 1036 才回 1 列
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH - 1, 2), 2)
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH - COLUMN_HYSTERESIS_PX, 2), 2)
  assert.equal(feedColumnCountStable(FEED_TWO_COL_WIDTH - COLUMN_HYSTERESIS_PX - 1, 2), 1)
})

test('缩放稳定性静态守卫：拖拽去过渡、ResizeObserver 整数归一与同帧同步滚动档位', () => {
  const app = readSrc('App.vue')
  assert.ok(app.includes(':data-edge-dragging="edgeDragging || undefined"'), 'App.vue 必须绑定 data-edge-dragging')
  assert.ok(app.includes('.app-shell[data-edge-dragging] .island-panes { transition: none; }'), 'App.vue 拖拽分割线时必须关闭 .island-panes 宽度过渡')

  for (const rel of ['components/GalleryView.vue', 'components/CollectionsFeed.vue']) {
    const src = readSrc(rel)
    assert.ok(src.includes('Math.floor(e.contentRect.width)') && src.includes('Math.floor(e.contentRect.height)'), rel + ' ResizeObserver 必须对尺寸取整避免亚像素抖动')
    assert.ok(src.includes('resizeFrame = requestAnimationFrame('), rel + ' ResizeObserver 必须合并到单次 rAF')
    assert.ok(!src.includes('scheduleVisible()\n    })'), rel + ' rAF 内不得再链式套第二帧 scheduleVisible')
  }

  const feed = readSrc('components/CollectionsFeed.vue')
  assert.ok(feed.includes('feedColumnCountStable('), 'CollectionsFeed 必须使用带迟滞的 feedColumnCountStable')
})
