import test from 'node:test'
import assert from 'node:assert/strict'
import { performance } from 'node:perf_hooks'
import { readFileSync } from 'node:fs'
import { layoutGallery } from '../../frontend/src/utils/gridLayout.ts'
import { collectVisible, findTopAnchor } from '../../frontend/src/utils/virtualLayout.ts'
import { decodeBlurHash } from '../../frontend/src/utils/blurhash.ts'
import { formatBytes, formatTimeShort, extractDomain, normalizePlatformHostInput } from '../../frontend/src/utils/format.ts'
import { appendDedup } from '../../frontend/src/utils/pager.ts'

test('formatBytes 整数运算路径与边界精度一致', () => {
  assert.equal(formatBytes(0), '0 B')
  assert.equal(formatBytes(512), '512 B')
  assert.equal(formatBytes(1024), '1.00 KB')
  assert.equal(formatBytes(1536), '1.50 KB')
  assert.equal(formatBytes(1024 * 10.5), '10.5 KB')
  assert.equal(formatBytes(1024 * 1024 * 3.05), '3.05 MB')
})

test('normalizePlatformHostInput 无正则快路径与异常回退一致', () => {
  assert.equal(normalizePlatformHostInput('https://www.X.com/user/status/123?a=1#b'), 'x.com')
  assert.equal(normalizePlatformHostInput('x.com.'), 'x.com')
  assert.equal(normalizePlatformHostInput('https://zhuanlan.zhihu.com:443/p/1'), 'zhuanlan.zhihu.com')
  assert.equal(normalizePlatformHostInput('bad host'), '')
  assert.equal(extractDomain('https://x.com/i/bookmarks'), 'x.com')
})

test('GalleryView 与 CollectionsFeed 使用惰性 BlurHash getter 与 WeakMap 缓存，避免 10k 首屏全量解码', () => {
  const gallery = readFileSync(new URL('../../frontend/src/components/GalleryView.vue', import.meta.url), 'utf8')
  const feed = readFileSync(new URL('../../frontend/src/components/CollectionsFeed.vue', import.meta.url), 'utf8')
  assert.ok(gallery.includes('get blurUrl()'), 'GalleryView CardVM 须惰性解码 blurUrl')
  assert.ok(gallery.includes('get timeLabel()'), 'GalleryView CardVM 须惰性格式化 timeLabel')
  assert.ok(feed.includes('new WeakMap') && feed.includes('get blurUrl()'), 'CollectionsFeed 须使用 WeakMap 缓存与惰性 blurUrl')
})

test('10k 热路径综合性能预算：布局 + 200 次滚动可见归并 + BlurHash + 10k 格式化', () => {
  const N = 10000
  const items = Array.from({ length: N }, (_, i) => ({ id: 'u' + i, aspectRatio: 0.6 + ((i * 37) % 100) / 70, hasMedia: i % 10 !== 0 }))
  const tLayout = performance.now()
  const masonry = layoutGallery(items, { mode: 'masonry', viewportWidth: 1440, density: 0.5, showCardTitles: true })
  const layoutMs = performance.now() - tLayout
  assert.equal(masonry.items.length, N)
  assert.ok(layoutMs < 50, `10k masonry 布局应 <50ms，实际 ${layoutMs.toFixed(2)}ms`)

  const tVis = performance.now()
  let visTotal = 0
  for (let s = 0; s < 200; s++) visTotal += collectVisible(masonry.columns, s * 500 - 400, s * 500 + 1300, 160).length
  const visMs = performance.now() - tVis
  assert.ok(visTotal > 0 && visMs < 30, `200 次 10k 可见归并应 <30ms，实际 ${visMs.toFixed(2)}ms`)

  const tBlur = performance.now()
  const px = decodeBlurHash('LEHV6nWB2yk8pyo0adR*.7kCMdnj', 32, 32)
  const blurMs = performance.now() - tBlur
  assert.equal(px.length, 32 * 32 * 4)
  assert.equal(px[3], 255)
  assert.ok(blurMs < 15, `单次 32x32 BlurHash 解码应 <15ms，实际 ${blurMs.toFixed(2)}ms`)

  const tFmt = performance.now()
  let lenSum = 0
  for (let i = 0; i < 10000; i++) lenSum += formatBytes(i * 1024).length + formatTimeShort('2026-12-27T14:32:10Z').length + extractDomain('https://x.com/user/status/123').length
  const fmtMs = performance.now() - tFmt
  assert.ok(lenSum > 0 && fmtMs < 40, `10k 格式化应 <40ms，实际 ${fmtMs.toFixed(2)}ms`)

  const dedup = appendDedup(items.slice(0, 5000), items.slice(4500, 9500), (x) => x.id)
  assert.equal(dedup.length, 9500)
  assert.ok(findTopAnchor(masonry.items, 1200, masonry.columns) !== null)
})
