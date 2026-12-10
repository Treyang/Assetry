// 018 M1a Pond 前端基础单测：BlurHash 解码与 LRU、主题映射、高清解码并发队列、四视图布局。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { decodeBlurHash, isValidBlurHash, LruCache, clearBlurHashCaches, decodeBlurHashCached } from '../../frontend/src/utils/blurhash.ts'
import { mapLegacyPreset, resolveTheme } from '../../frontend/src/utils/theme.ts'
import { completeDecode, createDecodeQueue, enqueueDecode, HD_DECODE_CONCURRENCY, HD_DECODE_QUEUE_LIMIT } from '../../frontend/src/composables/useHeldImage.ts'
import { clampDensity, columnCountForWidth, layoutGallery, LIST_ROW_HEIGHT, targetColumnWidth } from '../../frontend/src/utils/gridLayout.ts'

// ---- BlurHash ----
test('BlurHash：非法输入被拒绝（长度 / 字符集 / 尺寸标记）', () => {
  assert.equal(isValidBlurHash(''), false)
  assert.equal(isValidBlurHash('abc'), false)
  assert.equal(isValidBlurHash('LEHV6nWB2yk8pyo0adR*.7kCMdnj'), true)
  assert.throws(() => decodeBlurHash('!!bad!!'), /非法/)
})

test('BlurHash：经典 4×3 黄金向量解码尺寸与不透明通道', () => {
  clearBlurHashCaches()
  const hash = 'LEHV6nWB2yk8pyo0adR*.7kCMdnj'
  const pixels = decodeBlurHash(hash, 32, 32)
  assert.equal(pixels.length, 32 * 32 * 4)
  for (let i = 3; i < pixels.length; i += 4) assert.equal(pixels[i], 255)
  // 解码结果必须是确定性的（同一 hash 两次解码逐字节一致）。
  assert.deepEqual([...decodeBlurHash(hash, 8, 8)], [...decodeBlurHash(hash, 8, 8)])
})

test('BlurHash：不同尺寸与 punch 参数可解码', () => {
  const hash = 'LEHV6nWB2yk8pyo0adR*.7kCMdnj'
  assert.equal(decodeBlurHash(hash, 16, 8).length, 16 * 8 * 4)
  assert.equal(decodeBlurHash(hash, 4, 4, 1.5).length, 4 * 4 * 4)
})

test('BlurHash：LRU 缓存命中复用且容量有界', () => {
  clearBlurHashCaches()
  const hash = 'LEHV6nWB2yk8pyo0adR*.7kCMdnj'
  const first = decodeBlurHashCached(hash)
  assert.equal(decodeBlurHashCached(hash), first) // 同引用 = 命中缓存
  const cache = new LruCache<number>(2)
  cache.set('a', 1); cache.set('b', 2)
  assert.equal(cache.get('a'), 1) // a 提升为最新
  cache.set('c', 3) // 挤掉最旧的 b
  assert.equal(cache.get('b'), undefined)
  assert.equal(cache.get('a'), 1)
  assert.equal(cache.size, 2)
  assert.throws(() => new LruCache(0), /正整数/)
})

// ---- 主题映射 ----
test('主题：旧四预设一次性映射到 Pond mode + accent', () => {
  assert.deepEqual(mapLegacyPreset('warm_paper'), { mode: 'light', accentTone: 'orange' })
  assert.deepEqual(mapLegacyPreset('sage'), { mode: 'light', accentTone: 'green' })
  assert.deepEqual(mapLegacyPreset('mist_blue'), { mode: 'light', accentTone: 'blue' })
  assert.deepEqual(mapLegacyPreset('graphite'), { mode: 'dark', accentTone: 'orange' })
  assert.deepEqual(mapLegacyPreset('ink'), { mode: 'dark', accentTone: 'orange' })
  assert.deepEqual(mapLegacyPreset('unknown'), { mode: 'light', accentTone: 'orange' })
})

test('主题：新字段优先，缺省安全回落', () => {
  const resolved = resolveTheme({ themePreset: 'graphite', primaryHex: '', fontSizePx: 13 })
  assert.equal(resolved.mode, 'dark')
  assert.equal(resolved.accentTone, 'orange')
  const custom = resolveTheme({ themePreset: 'warm_paper', primaryHex: '', fontSizePx: 13, themeMode: 'system', accentTone: 'violet' })
  assert.equal(custom.mode, 'system')
  assert.equal(custom.accentTone, 'violet')
  const hex = resolveTheme({ themePreset: 'warm_paper', primaryHex: '#123456', fontSizePx: 13 })
  assert.equal(hex.accentTone, 'custom')
  assert.equal(hex.accentHex, '#123456')
  const scaled = resolveTheme({ themePreset: 'warm_paper', primaryHex: '', fontSizePx: 14, fontScale: 1.25 })
  assert.equal(scaled.fontScale, 1.25)
  assert.equal(scaled.fontSizePx, 14)
  assert.equal(resolveTheme({ themePreset: 'warm_paper', primaryHex: '', fontSizePx: 99 }).fontSizePx, 18)
  assert.equal(resolveTheme({ themePreset: 'warm_paper', primaryHex: '', fontSizePx: 2 }).fontSizePx, 10)
  assert.equal(resolveTheme({ themePreset: 'warm_paper', primaryHex: '', fontSizePx: 13, accentTone: 'custom', accentHex: 'bad' }).accentHex, '')
})

// ---- 高清解码队列 ----
test('解码队列：并发上限 3，超出进等待队列', () => {
  let state = createDecodeQueue()
  for (const key of ['a', 'b', 'c', 'd']) state = enqueueDecode(state, key)
  assert.equal(state.running.length, HD_DECODE_CONCURRENCY)
  assert.deepEqual(state.pending, ['d'])
})

test('解码队列：等待队列上限 24，超限丢最旧等待任务', () => {
  let state = createDecodeQueue()
  for (let i = 0; i < HD_DECODE_CONCURRENCY + HD_DECODE_QUEUE_LIMIT + 2; i++) state = enqueueDecode(state, `k${i}`)
  assert.equal(state.running.length, HD_DECODE_CONCURRENCY)
  assert.equal(state.pending.length, HD_DECODE_QUEUE_LIMIT)
  // 最旧等待任务 k3 被丢弃，最新任务保留。
  assert.ok(state.dropped.includes('k3'))
  assert.ok(!state.pending.includes('k3'))
  assert.ok(state.pending.includes(`k${HD_DECODE_CONCURRENCY + HD_DECODE_QUEUE_LIMIT + 1}`))
})

test('解码队列：完成后 FIFO 补位且重复 key 去重', () => {
  let state = createDecodeQueue()
  for (const key of ['a', 'b', 'c', 'd']) state = enqueueDecode(state, key)
  state = enqueueDecode(state, 'a') // running 中重复
  state = enqueueDecode(state, 'd') // pending 中重复
  assert.deepEqual(state.running, ['a', 'b', 'c'])
  assert.deepEqual(state.pending, ['d'])
  state = completeDecode(state, 'a')
  assert.deepEqual(state.running, ['b', 'c', 'd'])
  assert.deepEqual(state.pending, [])
})

// ---- 四视图布局 ----
const sample = [
  { id: 'a', aspectRatio: 1.5, hasMedia: true },
  { id: 'b', aspectRatio: 0.75, hasMedia: true },
  { id: 'c', aspectRatio: 1, hasMedia: true },
  { id: 'd', aspectRatio: 2, hasMedia: true },
  { id: 'e', aspectRatio: 0.5, hasMedia: true },
]

test('瀑布流：定宽不定高，逐卡入最矮列，同列 y 单调', () => {
  const layout = layoutGallery(sample, { mode: 'masonry', viewportWidth: 800, density: 0.5, showCardTitles: true })
  assert.ok(layout.columnCount >= 2)
  for (const column of layout.columns) {
    for (let i = 1; i < column.length; i++) assert.ok(column[i].y >= column[i - 1].y + column[i - 1].height)
  }
  const heights = new Set(layout.items.map((item) => item.height))
  assert.ok(heights.size > 1, '瀑布流卡片高度应有差异')
})

test('等格：所有卡片同高且行优先顺序落位', () => {
  const layout = layoutGallery(sample, { mode: 'grid', viewportWidth: 800, density: 0.5, showCardTitles: true })
  const heights = new Set(layout.items.map((item) => item.height))
  assert.equal(heights.size, 1)
  layout.items.forEach((item, index) => assert.equal(item.column, index % layout.columnCount))
})

test('等高：行内卡片高度一致且铺满整行', () => {
  const layout = layoutGallery(sample, { mode: 'justified', viewportWidth: 800, density: 0.5, showCardTitles: false })
  assert.ok(layout.items.length === sample.length)
  const rows = new Map<number, typeof layout.items>()
  for (const item of layout.items) {
    if (!rows.has(item.y)) rows.set(item.y, [])
    rows.get(item.y)!.push(item)
  }
  for (const [y, row] of rows) {
    const heights = new Set(row.map((item) => item.height))
    assert.equal(heights.size, 1, `同一行 y=${y} 高度应一致`)
    const last = row[row.length - 1]
    const isLastRow = y === Math.max(...rows.keys())
    if (!isLastRow && row.length > 1) {
      assert.ok(Math.abs(last.x + last.width - (800 - 20)) < 1, '非末行应铺满整行')
    }
  }
})

test('列表：单列固定行高且按序排列', () => {
  const layout = layoutGallery(sample, { mode: 'list', viewportWidth: 800, density: 0.5, showCardTitles: true })
  assert.equal(layout.columnCount, 1)
  layout.items.forEach((item, index) => {
    assert.equal(item.height, LIST_ROW_HEIGHT)
    assert.equal(item.column, 0)
    assert.ok(item.y === index * (LIST_ROW_HEIGHT + 8))
  })
})

test('密度：越大列越宽列数越少；非法密度安全夹紧', () => {
  assert.equal(clampDensity(Number.NaN), 0.5)
  assert.equal(clampDensity(-1), 0)
  assert.equal(clampDensity(2), 1)
  assert.ok(targetColumnWidth(1) > targetColumnWidth(0))
  assert.ok(columnCountForWidth(1200, 0) >= columnCountForWidth(1200, 1))
  const compact = layoutGallery(sample, { mode: 'masonry', viewportWidth: 1200, density: 0, showCardTitles: true })
  const cozy = layoutGallery(sample, { mode: 'masonry', viewportWidth: 1200, density: 1, showCardTitles: true })
  assert.ok(compact.columnCount >= cozy.columnCount)
})
