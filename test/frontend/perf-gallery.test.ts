// 10k 素材画廊渲染与解码性能回归与微基准（Stream D）：
// 覆盖 O(log N) 锚点定位/可见区/空间导航、单路径解码与卸载释放、BlurHash LRU 有界缓存及大原图禁回退策略。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { performance } from 'node:perf_hooks'
import {
  anchorScrollTop,
  collectVisible,
  findNextInColumns,
  findTopAnchor,
  findTopAnchorInColumns,
  GALLERY_MAX_RENDERED_NODES,
  GALLERY_VIRTUAL_BUFFER_PX,
  type NavDirection,
} from '../../frontend/src/utils/virtualLayout.ts'
import { layoutGallery } from '../../frontend/src/utils/gridLayout.ts'
import { findNextInLayout } from '../../frontend/src/utils/spatialNav.ts'
import {
  createHeldImageController,
  releaseImageElement,
} from '../../frontend/src/composables/useHeldImage.ts'
import {
  BLURHASH_CACHE_CAPACITY,
  clearBlurHashCaches,
  decodeBlurHashCached,
  getBlurHashCacheStats,
} from '../../frontend/src/utils/blurhash.ts'
import {
  cardFallbackImageUrl,
  cardThumbnailUrl,
  previewImageUrl,
  SMALL_ORIGINAL_FALLBACK_MAX_BYTES,
} from '../../frontend/src/utils/format.ts'

const readSrc = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

function buildItems(n: number) {
  return Array.from({ length: n }, (_, i) => ({
    id: `item-${i}`,
    aspectRatio: [0.66, 0.75, 1, 1.33, 1.5, 1.77][i % 6],
    hasMedia: true,
  }))
}

test('10,000 条目 O(log N) 锚点定位、可见切片与空间导航：结果等价且单次耗时 < 1ms', () => {
  const input = buildItems(10_000)

  for (const mode of ['masonry', 'grid', 'justified', 'list'] as const) {
    const layout = layoutGallery(input, { mode, viewportWidth: 1440, density: 0.5, showCardTitles: true })
    const byId = new Map(layout.items.map((it) => [it.id, it]))
    const maxScroll = Math.max(0, layout.canvasHeight - 900)

    // 1) findTopAnchorInColumns 与全量 findTopAnchor 严格等价
    for (const ratio of [0, 0.15, 0.5, 0.85, 1]) {
      const top = Math.floor(maxScroll * ratio)
      const expected = findTopAnchor(layout.items, top)
      const actual = findTopAnchorInColumns(layout.columns, top)
      assert.deepEqual(actual, expected, `mode=${mode} scrollTop=${top} 锚点必须完全一致`)
      if (actual) {
        assert.equal(anchorScrollTop(layout.items, actual, byId), top)
      }
    }

    // 2) findNextInColumns 与 findNextInLayout 严格等价（抽样中部卡片四向键）
    const sampleIndices = [0, 17, 500, 4999, 9980, 9999]
    const dirs: NavDirection[] = ['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight']
    for (const idx of sampleIndices) {
      const cur = layout.items[idx]
      for (const dir of dirs) {
        const expected = findNextInLayout(layout.items, cur.id, dir)
        const actual = findNextInColumns(layout.columns, cur, dir)
        assert.equal(actual, expected, `mode=${mode} idx=${idx} dir=${dir} 空间导航结果必须一致`)
      }
    }
  }

  // 3) 10,000 条瀑布流微基准：findTopAnchorInColumns / collectVisible / findNextInColumns 均 < 1ms
  const masonry = layoutGallery(input, { mode: 'masonry', viewportWidth: 1440, density: 0.5, showCardTitles: true })
  const midScroll = Math.floor(masonry.canvasHeight * 0.5)
  const midCard = masonry.items[5000]

  // 预热
  for (let i = 0; i < 20; i++) {
    findTopAnchorInColumns(masonry.columns, midScroll)
    collectVisible(masonry.columns, midScroll - GALLERY_VIRTUAL_BUFFER_PX, midScroll + 900 + GALLERY_VIRTUAL_BUFFER_PX, GALLERY_MAX_RENDERED_NODES)
    findNextInColumns(masonry.columns, midCard, 'ArrowDown')
  }

  const ITERS = 200
  const tAnchor0 = performance.now()
  for (let i = 0; i < ITERS; i++) findTopAnchorInColumns(masonry.columns, midScroll + i)
  const anchorMs = (performance.now() - tAnchor0) / ITERS

  const tVis0 = performance.now()
  for (let i = 0; i < ITERS; i++) {
    collectVisible(masonry.columns, midScroll - GALLERY_VIRTUAL_BUFFER_PX, midScroll + 900 + GALLERY_VIRTUAL_BUFFER_PX, GALLERY_MAX_RENDERED_NODES)
  }
  const visMs = (performance.now() - tVis0) / ITERS

  const tNav0 = performance.now()
  const dirs: NavDirection[] = ['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight']
  for (let i = 0; i < ITERS; i++) findNextInColumns(masonry.columns, midCard, dirs[i % 4])
  const navMs = (performance.now() - tNav0) / ITERS

  console.log(`[perf-gallery 10k] findTopAnchorInColumns=${anchorMs.toFixed(4)}ms, collectVisible=${visMs.toFixed(4)}ms, findNextInColumns=${navMs.toFixed(4)}ms`)
  assert.ok(anchorMs < 1, `findTopAnchorInColumns 耗时 ${anchorMs.toFixed(4)}ms >= 1ms`)
  assert.ok(visMs < 1, `collectVisible 耗时 ${visMs.toFixed(4)}ms >= 1ms`)
  assert.ok(navMs < 1, `findNextInColumns 耗时 ${navMs.toFixed(4)}ms >= 1ms`)
})

test('useHeldImage 单路径解码与 releaseImageElement 卸载清理', () => {
  let created = 0
  const ctrl = createHeldImageController({
    initialSrc: 'assetry-media://thumb/a?v=1',
    createImage: () => { created++; return { decoding: '', src: '', onload: null, onerror: null, decode: () => Promise.resolve() } },
  })
  ctrl.updateSource('assetry-media://thumb/a?v=2')
  ctrl.handleLoad('assetry-media://thumb/a?v=2')
  ctrl.dispose()
  assert.equal(created, 0, '单路径解码不得创建离屏 Image 实例')

  let removedAttr = ''
  const fakeImg = {
    onload: () => {},
    onerror: () => {},
    src: 'assetry-media://thumb/a?v=2',
    removeAttribute(name: string) { removedAttr = name },
  }
  releaseImageElement(fakeImg)
  assert.equal(fakeImg.onload, null)
  assert.equal(fakeImg.onerror, null)
  assert.equal(fakeImg.src, '')
  assert.equal(removedAttr, 'src')
})

test('BlurHash 缓存遍历 10,000 个不同键时严格受限于有界 LRU 容量', () => {
  clearBlurHashCaches()
  const base83 = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~'
  // 构造 10,000 个合法的 1x1 BlurHash（sizeFlag=0 => 长度 6，解码极快）
  for (let i = 0; i < 10_000; i++) {
    const c2 = base83[i % 83]
    const c3 = base83[((i / 83) | 0) % 83]
    const c4 = base83[((i / (83 * 83)) | 0) % 83]
    const hash = `00${c2}${c3}${c4}A`
    decodeBlurHashCached(hash, 4, 4)
  }
  const stats = getBlurHashCacheStats()
  assert.equal(stats.capacity, BLURHASH_CACHE_CAPACITY)
  assert.ok(stats.pixelsCount <= BLURHASH_CACHE_CAPACITY, `pixelsCache 超过上限: ${stats.pixelsCount}`)
  assert.ok(stats.dataUrlCount <= BLURHASH_CACHE_CAPACITY, `dataUrlCache 超过上限: ${stats.dataUrlCount}`)
  clearBlurHashCaches()
})

test('卡片缩略图 URL 策略：大原图未就绪不回退 mediaUrl，仅 <=256KB 小图允许回退，详情预览保持完整原图', () => {
  const bigPending = { kind: 'image', thumbUrl: '', mediaUrl: 'assetry-media://item/big', sizeBytes: 5 * 1024 * 1024 }
  const unknownSizePending = { kind: 'image', thumbUrl: '', mediaUrl: 'assetry-media://item/unknown', sizeBytes: 0 }
  const smallPending = { kind: 'image', thumbUrl: '', mediaUrl: 'assetry-media://item/small', sizeBytes: SMALL_ORIGINAL_FALLBACK_MAX_BYTES }
  const readyThumb = { kind: 'image', thumbUrl: 'assetry-media://thumb/ok', mediaUrl: 'assetry-media://item/ok', sizeBytes: 12 * 1024 * 1024 }
  const pdfPending = { kind: 'pdf', thumbUrl: '', mediaUrl: 'assetry-media://item/doc.pdf', sizeBytes: 1024 }

  assert.equal(cardThumbnailUrl(bigPending), '')
  assert.equal(cardFallbackImageUrl(bigPending), '')
  assert.equal(cardThumbnailUrl(unknownSizePending), '')
  assert.equal(cardFallbackImageUrl(unknownSizePending), '')
  assert.equal(cardThumbnailUrl(smallPending), smallPending.mediaUrl)
  assert.equal(cardFallbackImageUrl(smallPending), smallPending.mediaUrl)
  assert.equal(cardThumbnailUrl(readyThumb), readyThumb.thumbUrl)
  assert.equal(cardFallbackImageUrl(readyThumb), '')
  assert.equal(cardThumbnailUrl(pdfPending), '')

  // 详情 / 灯箱仍保留完整原图回退
  assert.equal(previewImageUrl(bigPending), bigPending.mediaUrl)
  assert.equal(previewImageUrl(readyThumb), readyThumb.thumbUrl)
})

test('GalleryView 与 CollectionsFeed 静态守卫：无 computed 副作用、O(log N) 导航与大原图禁回退', () => {
  const gallery = readSrc('components/GalleryView.vue')
  assert.ok(!gallery.includes('prevColumnCount = data.columnCount'), 'layoutData computed 不得包含 prevColumnCount 副作用写入')
  assert.ok(gallery.includes('findTopAnchorInColumns('), 'GalleryView 必须使用 O(log N) findTopAnchorInColumns')
  assert.ok(gallery.includes('findNextInColumns('), 'GalleryView 必须使用 O(log N) findNextInColumns')
  assert.ok(gallery.includes('cardThumbnailUrl(') && gallery.includes('cardFallbackImageUrl('), 'GalleryView 必须使用 cardThumbnailUrl/cardFallbackImageUrl 禁止大图原图回退')
  assert.ok(gallery.includes('GALLERY_VIRTUAL_BUFFER_PX') && gallery.includes('GALLERY_MAX_RENDERED_NODES'), 'GalleryView 必须使用收紧后的虚拟缓冲与节点上限')

  const feed = readSrc('components/CollectionsFeed.vue')
  assert.ok(feed.includes('scrollBand('), 'CollectionsFeed 必须使用 scrollBand 分档')
  assert.ok(feed.includes('focusableId'), 'CollectionsFeed 必须使用 focusableId computed 替代模板内 visible.some')
  assert.ok(feed.includes('findTopAnchorInColumns(') && feed.includes('findNextInColumns('), 'CollectionsFeed 必须使用 O(log N) 锚点与导航')
  assert.ok(feed.includes('cardThumbnailUrl(') && feed.includes('cardFallbackImageUrl('), 'CollectionsFeed 必须禁止大图原图回退')
})
