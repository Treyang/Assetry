// 前端纯逻辑单测（017 M1-B）：瀑布流按列二分可见区、自适应 maxNodes、锚点恢复、翻页去重。
// 零 npm 依赖，用 Node 原生 node --test 直接跑 TS 纯函数（类型擦除后无运行时类型语法）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  anchorScrollTop,
  collectVisible,
  computeMaxNodes,
  findTopAnchor,
  groupByColumn,
  visibleRangeInColumn,
  type VirtualItem,
} from '../../frontend/src/utils/virtualLayout.ts'
import {
  appendDedup,
  hasNextPage,
  isNearBottom,
  refreshPageSizes,
  refreshWindowSize,
} from '../../frontend/src/utils/pager.ts'

const GAP = 16

interface TestCard extends VirtualItem {
  column: number
}

/** 复刻 GalleryView 布局：最短列优先落位，生成同列 y 单调递增的布局。 */
function buildMasonry(count: number, columns: number, seed: number): TestCard[] {
  const bottoms = Array.from({ length: columns }, () => 0)
  const items: TestCard[] = []
  let state = seed
  const rand = () => {
    state = (state * 1103515245 + 12345) % 2147483648
    return state / 2147483648
  }
  for (let i = 0; i < count; i++) {
    const height = 120 + Math.floor(rand() * 280)
    let col = 0
    for (let c = 1; c < columns; c++) if (bottoms[c] < bottoms[col]) col = c
    items.push({ id: `card-${i}`, x: col * 236, y: bottoms[col], width: 220, height, column: col })
    bottoms[col] += height + GAP
  }
  return items
}

function bruteVisible(items: readonly VirtualItem[], from: number, to: number): VirtualItem[] {
  return items.filter((item) => item.y + item.height >= from && item.y <= to)
}

test('10,000 条瀑布流：按列二分可见区与暴力过滤结果一致（多滚动位置）', () => {
  const columnsCount = 6
  const items = buildMasonry(10000, columnsCount, 42)
  const columns = groupByColumn(items, (item) => item.column, columnsCount)
  for (const column of columns) {
    for (let i = 1; i < column.length; i++) {
      assert.ok(column[i].y > column[i - 1].y, '同列 y 必须严格递增，二分查找前提成立')
    }
  }
  const maxY = Math.max(...items.map((item) => item.y + item.height))
  for (const scrollTop of [0, 1234, 54321, maxY - 800, maxY + 100]) {
    const from = scrollTop - 600
    const to = scrollTop + 900 + 600
    const expected = bruteVisible(items, from, to)
    // 每列区间并集 == 全量暴力过滤（集合相等）
    const byBinary = collectVisible(columns, from, to, Number.MAX_SAFE_INTEGER)
    assert.deepEqual(
      byBinary.map((item) => item.id).sort(),
      expected.map((item) => item.id).sort(),
      `scrollTop=${scrollTop} 时二分合并可见区必须与暴力过滤一致`,
    )
    // 单列区间与暴力过滤逐列一致
    for (const column of columns) {
      const { start, end } = visibleRangeInColumn(column, from, to)
      const slice = column.slice(start, end)
      const brute = bruteVisible(column, from, to)
      assert.deepEqual(slice.map((item) => item.id), brute.map((item) => item.id))
    }
  }
})

test('collectVisible 截断至 maxNodes 且保留最靠前（y 最小）的卡片', () => {
  const items = buildMasonry(5000, 4, 7)
  const columns = groupByColumn(items, (item) => item.column, 4)
  const visible = collectVisible(columns, -600, 600 + 900, 40)
  assert.ok(visible.length <= 40)
  for (let i = 1; i < visible.length; i++) {
    assert.ok(visible[i].y >= visible[i - 1].y, '截断前必须已按 y 排序')
  }
})

test('4K 宽屏多列 maxNodes 公式：随列数放大并在 400 封顶，下限 40', () => {
  // 普通桌面：900 高视口、最小卡高 160、3 列 -> ceil((900+1200)/160)*3*1.5 = ceil(13.125)*4.5 -> 14*4.5=63
  assert.equal(computeMaxNodes({ viewportH: 900, minCardH: 160, columns: 3 }), 63)
  // 4K 宽屏 8 列：rows=ceil(2300/160)=15，15*8*1.5=180
  assert.equal(computeMaxNodes({ viewportH: 1100, minCardH: 160, columns: 8 }), 180)
  // 超大视口/多列封顶 400（替代旧 .slice(0, 40) 硬顶）
  assert.equal(computeMaxNodes({ viewportH: 2160, minCardH: 100, columns: 12 }), 400)
  // 小视口下限 40
  assert.equal(computeMaxNodes({ viewportH: 300, minCardH: 400, columns: 1 }), 40)
  // 自定义 buffer 生效
  assert.equal(computeMaxNodes({ viewportH: 600, minCardH: 200, columns: 2, buffer: 0 }), 40)
})

test('锚点捕获与恢复：刷新后按 anchorUid 还原同一相对位置', () => {
  const items = buildMasonry(2000, 5, 99)
  const scrollTop = 42000
  const anchor = findTopAnchor(items, scrollTop)
  assert.ok(anchor, '滚动中应能找到顶部锚点')
  assert.equal(anchorScrollTop(items, anchor), scrollTop, '布局未变时还原位置必须回到原 scrollTop')

  // 模拟 revision 刷新：头部被移除 10 张、插入 3 张新卡，锚点卡仍在 → 还原到其新位置且相对偏移不变
  const refreshed = items.slice(10)
  const target = anchorScrollTop(refreshed, anchor)
  assert.ok(target !== null)
  const restored = refreshed.find((item) => item.id === anchor.id)!
  assert.equal(restored.y - target, anchor.deltaY)
  // 锚点已删除时返回 null，调用方保持现位置而非跳顶
  assert.equal(anchorScrollTop(refreshed, { id: 'gone', deltaY: 0 }), null)
})

test('翻页追加按 cover.id 去重：重叠页不产生重复组且不改动原数组', () => {
  const mk = (id: string) => ({ cover: { id }, key: id })
  const page1 = [mk('a'), mk('b'), mk('c')]
  const page2 = [mk('c'), mk('d'), mk('e')] // revision 漂移造成 1 张重叠
  const merged = appendDedup(page1, page2, (group) => group.cover.id)
  assert.deepEqual(merged.map((group) => group.cover.id), ['a', 'b', 'c', 'd', 'e'])
  assert.equal(page1.length, 3, '入参数组不能被修改')
  const again = appendDedup(merged, page2, (group) => group.cover.id)
  assert.equal(again.length, 5, '同一页重复追加必须幂等')
})

test('刷新窗口页规划：loaded<=1000 单页钳制，超过则补拉至已载页数', () => {
  assert.equal(refreshWindowSize(0), 300)
  assert.equal(refreshWindowSize(120), 300)
  assert.equal(refreshWindowSize(450), 450)
  assert.equal(refreshWindowSize(5000), 1000)
  assert.deepEqual(refreshPageSizes(0), [300])
  assert.deepEqual(refreshPageSizes(300), [300])
  assert.deepEqual(refreshPageSizes(1000), [1000])
  assert.deepEqual(refreshPageSizes(2500), [1000, 1000, 500])
})

test('续载判定：nextOffset 与 loadingMore 双闸门，距底 2 视口高触发', () => {
  assert.equal(hasNextPage({ nextOffset: 300, loadingMore: false, loadedCount: 300 }), true)
  assert.equal(hasNextPage({ nextOffset: -1, loadingMore: false, loadedCount: 300 }), false)
  assert.equal(hasNextPage({ nextOffset: 300, loadingMore: true, loadedCount: 300 }), false)
  assert.equal(hasNextPage({ nextOffset: 0, loadingMore: false, loadedCount: 0 }), false)

  // 视口 900：距底 <= 1800 触发；内容未铺满视口时同样触发补拉
  assert.equal(isNearBottom({ scrollTop: 0, scrollHeight: 5000, clientHeight: 900 }), false)
  assert.equal(isNearBottom({ scrollTop: 2400, scrollHeight: 5000, clientHeight: 900 }), true)
  assert.equal(isNearBottom({ scrollTop: 0, scrollHeight: 800, clientHeight: 900 }), true)
})
