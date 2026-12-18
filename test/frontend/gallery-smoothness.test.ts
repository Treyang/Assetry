// 021 瀑布流丝滑度与画廊性能优化自动化单测与基准回归：
// 覆盖 scrollBand 属性测试、reuseUnchanged 结构共享、refreshPolicy 节流与滚动退让、
// createHeldImageController 首帧不双解与卸载中止、layoutGallery 性能基线及关键源码守卫。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { performance } from 'node:perf_hooks'
import {
  collectVisible,
  scrollBand,
  SCROLL_BAND_STEP_PX,
  VIRTUAL_BUFFER_PX,
  type VirtualItem,
} from '../../frontend/src/utils/virtualLayout.ts'
import { layoutGallery } from '../../frontend/src/utils/gridLayout.ts'
import {
  BACKGROUND_THROTTLE_MS,
  classifyChangeReason,
  createRefreshScheduler,
  reuseUnchanged,
  SCROLL_QUIET_MS,
  USER_DEBOUNCE_MS,
  type RefreshAction,
} from '../../frontend/src/utils/refreshPolicy.ts'
import {
  createHeldImageController,
  type DecodableImage,
} from '../../frontend/src/composables/useHeldImage.ts'
import type { ItemGroupDTO, ItemSummaryDTO } from '../../frontend/src/types/ipc.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

function makeSummary(id: string, overrides: Partial<ItemSummaryDTO> = {}): ItemSummaryDTO {
  return {
    id,
    uid: `uid-${id}`,
    title: `Title ${id}`,
    kind: 'image',
    ext: '.png',
    sizeBytes: 1024,
    pixelWidth: 800,
    pixelHeight: 600,
    aspectRatio: 4 / 3,
    mountUid: 'mount-1',
    space: 'mount',
    assetTier: 'source',
    tierLocked: false,
    sourceUrl: '',
    createdAt: '2026-12-01T10:00:00Z',
    updatedAt: '2026-12-01T10:00:00Z',
    mediaUrl: `assetry-media://item/uid-${id}?v=1`,
    thumbUrl: `assetry-media://thumb/uid-${id}?v=1`,
    ocrStatus: 'done',
    missing: false,
    blurhash: 'LEHV6nWB2yk8pyo0adR*.7kCMdnj',
    dominantColors: ['#336699'],
    previewText: '',
    hoverHtmlUrl: '',
    ...overrides,
  }
}

function makeGroup(id: string, overrides: Partial<ItemGroupDTO> = {}, coverOverrides: Partial<ItemSummaryDTO> = {}): ItemGroupDTO {
  return {
    key: `group-${id}`,
    cover: makeSummary(id, coverOverrides),
    memberCount: 1,
    hasVideo: false,
    tags: ['design', 'ref'],
    displayTitle: `Display ${id}`,
    hoverVideoUrl: '',
    ...overrides,
  }
}

/** 确定性虚拟时钟 + 定时器，用于精确测试节流、防抖与滚动延后。 */
function createFakeClock() {
  let currentTime = 10_000
  let nextId = 1
  const timers = new Map<number, { due: number; fn: () => void }>()
  return {
    now: () => currentTime,
    setTimer: (fn: () => void, ms: number) => {
      const id = nextId++
      timers.set(id, { due: currentTime + Math.max(0, ms), fn })
      return id
    },
    clearTimer: (id: number) => {
      timers.delete(id)
    },
    advance(ms: number) {
      const target = currentTime + ms
      while (true) {
        let earliestId = 0
        let earliestDue = target + 1
        for (const [id, entry] of timers) {
          if (entry.due <= target && entry.due < earliestDue) {
            earliestDue = entry.due
            earliestId = id
          }
        }
        if (!earliestId) break
        const entry = timers.get(earliestId)!
        timers.delete(earliestId)
        currentTime = Math.max(currentTime, entry.due)
        entry.fn()
      }
      currentTime = target
    },
    pendingCount: () => timers.size,
  }
}

// ---- 1. scrollBand 200 步随机属性等价测试 ----
test('scrollBand：边界值安全且 200 步随机滚动下分档可见集始终覆盖真实视口（绝不露白）', () => {
  assert.equal(scrollBand(-50), 0)
  assert.equal(scrollBand(0), 0)
  assert.equal(scrollBand(Number.NaN), 0)
  assert.equal(scrollBand(Number.POSITIVE_INFINITY), 0)
  assert.equal(scrollBand(149), 0)
  assert.equal(scrollBand(150), 150)
  assert.equal(scrollBand(299), 150)
  assert.equal(scrollBand(300), 300)
  assert.equal(scrollBand(250, 100), 200)
  assert.equal(scrollBand(250, 0), 150)

  // 构造 3,000 卡瀑布流并做 200 步伪随机滚动（含回拉与大跨度跳转）。
  let seed = 20261213
  const rand = () => {
    seed = (seed * 1664525 + 1013904223) % 4294967296
    return seed / 4294967296
  }
  const input = Array.from({ length: 3000 }, (_, i) => ({
    id: `m-${i}`,
    aspectRatio: 0.6 + rand() * 1.6,
    hasMedia: true,
  }))
  const layout = layoutGallery(input, {
    mode: 'masonry',
    viewportWidth: 1280,
    density: 0.5,
    showCardTitles: true,
  })
  const viewportH = 840
  const maxScroll = Math.max(0, layout.canvasHeight - viewportH)

  for (let step = 0; step < 200; step++) {
    const scrollTop = Math.floor(rand() * (maxScroll + 300))
    const band = scrollBand(scrollTop, SCROLL_BAND_STEP_PX)
    assert.ok(band <= scrollTop && scrollTop < band + SCROLL_BAND_STEP_PX, `band=${band} 应包住 scrollTop=${scrollTop}`)

    const bandedVisible = collectVisible(
      layout.columns,
      band - VIRTUAL_BUFFER_PX,
      band + viewportH + VIRTUAL_BUFFER_PX,
      Number.MAX_SAFE_INTEGER,
    )
    const bandedSet = new Set(bandedVisible.map((item) => item.id))
    const exactViewport: VirtualItem[] = layout.items.filter(
      (item) => item.y + item.height >= scrollTop && item.y <= scrollTop + viewportH,
    )
    for (const item of exactViewport) {
      assert.ok(bandedSet.has(item.id), `step=${step} scrollTop=${scrollTop} band=${band} 遗漏可见卡 ${item.id}`)
    }
  }
})

// ---- 2. reuseUnchanged 结构共享 ----
test('reuseUnchanged：未变组复用旧对象引用，全量未变返回原数组，任意展示字段变动即替换', () => {
  const empty: ItemGroupDTO[] = []
  assert.equal(reuseUnchanged(empty, []), empty)

  const prev = [makeGroup('1'), makeGroup('2'), makeGroup('3')]
  const nextSame = [makeGroup('1'), makeGroup('2'), makeGroup('3')]
  const reusedAll = reuseUnchanged(prev, nextSame)
  assert.equal(reusedAll, prev, '全量无变更且顺序一致时直接返回 prev 数组引用')

  // 仅第 2 项的 thumbUrl 更新：第 1/3 项保持旧引用，第 2 项换新对象。
  const nextPartial = [
    makeGroup('1'),
    makeGroup('2', {}, { thumbUrl: 'assetry-media://thumb/uid-2?v=2' }),
    makeGroup('3'),
  ]
  const reusedPartial = reuseUnchanged(prev, nextPartial)
  assert.notEqual(reusedPartial, prev)
  assert.equal(reusedPartial[0], prev[0])
  assert.equal(reusedPartial[1], nextPartial[1])
  assert.notEqual(reusedPartial[1], prev[1])
  assert.equal(reusedPartial[2], prev[2])

  // 顺序重排但内容未变：返回新数组但每项仍复用旧引用。
  const reordered = reuseUnchanged(prev, [makeGroup('3'), makeGroup('1'), makeGroup('2')])
  assert.notEqual(reordered, prev)
  assert.equal(reordered[0], prev[2])
  assert.equal(reordered[1], prev[0])
  assert.equal(reordered[2], prev[1])

  // 逐一验证全部核心展示字段变化都能打破复用，防止界面陈旧。
  const mutations: Array<{ name: string; next: ItemGroupDTO }> = [
    { name: 'uid', next: makeGroup('1', {}, { uid: 'uid-1-new' }) },
    { name: 'title', next: makeGroup('1', {}, { title: 'New Title' }) },
    { name: 'displayTitle', next: makeGroup('1', { displayTitle: 'New Display' }) },
    { name: 'tags', next: makeGroup('1', { tags: ['design', 'updated'] }) },
    { name: 'assetTier', next: makeGroup('1', {}, { assetTier: 'asset' }) },
    { name: 'missing', next: makeGroup('1', {}, { missing: true }) },
    { name: 'blurhash', next: makeGroup('1', {}, { blurhash: 'L6PZfSi_.AyE_3t7t7R**0o#DgR4' }) },
    { name: 'dominantColors', next: makeGroup('1', {}, { dominantColors: ['#ff0000'] }) },
    { name: 'aspectRatio', next: makeGroup('1', {}, { aspectRatio: 1.8 }) },
    { name: 'previewText', next: makeGroup('1', {}, { previewText: '摘要更新' }) },
    { name: 'thumbUrl', next: makeGroup('1', {}, { thumbUrl: 'assetry-media://thumb/uid-1?v=9' }) },
    { name: 'mediaUrl', next: makeGroup('1', {}, { mediaUrl: 'assetry-media://item/uid-1?v=9' }) },
    { name: 'hoverVideoUrl', next: makeGroup('1', { hoverVideoUrl: 'assetry-media://item/v1' }) },
    { name: 'hoverHtmlUrl', next: makeGroup('1', {}, { hoverHtmlUrl: 'assetry-media://web/uid-1?v=1' }) },
    { name: 'updatedAt', next: makeGroup('1', {}, { updatedAt: '2026-12-13T12:00:00Z' }) },
    { name: 'memberCount', next: makeGroup('1', { memberCount: 3 }) },
    { name: 'hasVideo', next: makeGroup('1', { hasVideo: true }) },
    { name: 'members', next: makeGroup('1', { members: [makeSummary('1a')] }) },
  ]
  const base = [makeGroup('1')]
  for (const { name, next } of mutations) {
    const out = reuseUnchanged(base, [next])
    assert.notEqual(out[0], base[0], `字段 ${name} 变化后必须替换为新对象`)
    assert.equal(out[0], next)
  }
})

// ---- 3. refreshPolicy 1000ms 节流 + 滚动延后 + 用户操作即时 ----
test('refreshPolicy：reason 分类准确，后台 1000ms 首尾节流、滚动窗口退让、用户操作 120ms 抢占', () => {
  for (const bg of ['thumb', 'ocr', 'visual', 'embeddings', 'ai:summary', ' THUMB ']) {
    assert.equal(classifyChangeReason(bg), 'background', `${bg} 应归类为后台派生`)
  }
  for (const user of ['', 'ingest', 'line:delete', 'line:undo-delete', 'notch:quicktext', 'mount:scan', 'bridge:write']) {
    assert.equal(classifyChangeReason(user), 'user', `${user} 应归类为用户/外部变更`)
  }

  const clock = createFakeClock()
  const events: Array<{ at: number; action: RefreshAction }> = []
  const scheduler = createRefreshScheduler({
    now: clock.now,
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    onRefresh: (action) => events.push({ at: clock.now(), action }),
  })

  // 3.1 静态下：首条后台事件 leading 立即执行且 searchOnly=true；窗口内 20 条合并为满 1000ms 时 trailing 1 次。
  scheduler.notify('thumb')
  assert.equal(events.length, 1)
  assert.deepEqual(events[0].action, { kind: 'background', searchOnly: true })
  const t0 = events[0].at

  for (let i = 0; i < 20; i++) {
    clock.advance(30)
    scheduler.notify(i % 2 === 0 ? 'thumb' : 'ocr')
  }
  assert.equal(events.length, 1, '1000ms 节流窗口内不重复触发')
  clock.advance(BACKGROUND_THROTTLE_MS - 600 - 1)
  assert.equal(events.length, 1, '差 1ms 未到尾边不触发')
  clock.advance(1)
  assert.equal(events.length, 2, '满 1000ms 尾边补刷 1 次')
  assert.equal(events[1].at - t0, BACKGROUND_THROTTLE_MS)
  assert.deepEqual(events[1].action, { kind: 'background', searchOnly: true })

  // 3.2 滚动退让：推进 1500ms 过节流期，滚动中收到后台事件必须延后至停手 300ms 后。
  clock.advance(1500)
  scheduler.markScroll()
  assert.equal(scheduler.isScrolling(), true)
  scheduler.notify('visual')
  assert.equal(events.length, 2, '滚动窗口内禁止立即刷新')

  // 持续每隔 100ms 滑动 4 次，全程不刷新。
  for (let i = 0; i < 4; i++) {
    clock.advance(100)
    scheduler.markScroll()
    scheduler.notify('thumb')
  }
  assert.equal(events.length, 2, '连续惯性滚动期间后台刷新应为 0 次')
  const stopAt = clock.now()

  clock.advance(SCROLL_QUIET_MS - 1)
  assert.equal(events.length, 2, '停手不足 300ms 仍不触发')
  clock.advance(1)
  assert.equal(events.length, 3, '停手满 300ms 自动补刷追平')
  assert.equal(events[2].at - stopAt, SCROLL_QUIET_MS)
  assert.equal(scheduler.isScrolling(), false)

  // 3.3 用户操作抢占：滚动中且已有后台任务排队时，收到 line:delete 须 120ms 内全量刷新（searchOnly=false）。
  scheduler.markScroll()
  scheduler.notify('embeddings')
  scheduler.notify('line:delete')
  const deleteAt = clock.now()
  clock.advance(USER_DEBOUNCE_MS - 1)
  assert.equal(events.length, 3)
  clock.advance(1)
  assert.equal(events.length, 4)
  assert.equal(events[3].at - deleteAt, USER_DEBOUNCE_MS)
  assert.deepEqual(events[3].action, { kind: 'user', searchOnly: false })

  // 3.4 cancel 取消在途待刷新任务。
  scheduler.notify('ingest')
  scheduler.cancel()
  clock.advance(2000)
  assert.equal(events.length, 4)
  assert.equal(clock.pendingCount(), 0)
})

// ---- 4. useHeldImage 控制器：首帧不双解 + 覆盖中止 + 卸载中止 + fallback ----
test('createHeldImageController：首帧不启动重复解码，覆盖/卸载立即中止在途 Image', async () => {
  interface StubImage extends DecodableImage {
    resolveDecode: () => void
    rejectDecode: (err?: unknown) => void
  }
  const created: StubImage[] = []
  const clock = createFakeClock()
  const makeStubImage = (): StubImage => {
    let resolveDecode!: () => void
    let rejectDecode!: (err?: unknown) => void
    const promise = new Promise<void>((resolve, reject) => {
      resolveDecode = resolve
      rejectDecode = reject
    })
    const stub: StubImage = {
      decoding: '',
      src: '',
      onload: () => {},
      onerror: () => {},
      decode: () => promise,
      resolveDecode,
      rejectDecode,
    }
    created.push(stub)
    return stub
  }

  let fallbackUrl = 'assetry-media://item/1'
  const ctrl = createHeldImageController({
    initialSrc: 'assetry-media://thumb/1',
    getFallback: () => fallbackUrl,
    createImage: makeStubImage,
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
  })

  // 首帧挂载：不创建 Image，直接交付 DOM <img>。
  assert.equal(created.length, 0)
  assert.equal(ctrl.state.activeSrc, 'assetry-media://thumb/1')
  assert.equal(ctrl.state.heldSrc, 'assetry-media://thumb/1')

  // 重复同 URL 不触发解码。
  ctrl.updateSource('assetry-media://thumb/1')
  assert.equal(created.length, 0)

  // 切新 URL 启动 1 个在途解码，期间保留旧图暂留。
  ctrl.updateSource('assetry-media://thumb/2')
  assert.equal(created.length, 1)
  assert.equal(created[0].src, 'assetry-media://thumb/2')
  assert.equal(ctrl.state.heldSrc, 'assetry-media://thumb/1')

  // 新任务覆盖旧任务：旧 img 立即清事件并置空 src。
  ctrl.updateSource('assetry-media://thumb/3')
  assert.equal(created.length, 2)
  assert.equal(created[0].src, '')
  assert.equal(created[0].onload, null)
  assert.equal(created[0].onerror, null)
  assert.equal(created[1].src, 'assetry-media://thumb/3')

  // 旧任务迟到的 resolve 不污染当前状态。
  created[0].resolveDecode()
  await Promise.resolve()
  assert.equal(ctrl.state.activeSrc, 'assetry-media://thumb/1')

  // 卸载清理：中止在途 img[1] 并清定时器。
  ctrl.dispose()
  assert.equal(created[1].src, '')
  assert.equal(created[1].onload, null)
  assert.equal(created[1].onerror, null)
  assert.equal(clock.pendingCount(), 0)
  created[1].resolveDecode()
  await Promise.resolve()
  assert.equal(ctrl.state.activeSrc, 'assetry-media://thumb/1')

  // 首帧失败走 fallback，再失败置 failed=true。
  const ctrl2 = createHeldImageController({
    initialSrc: 'assetry-media://thumb/bad',
    getFallback: () => fallbackUrl,
    createImage: makeStubImage,
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
  })
  ctrl2.handleError({ currentTarget: { getAttribute: () => 'assetry-media://thumb/bad' } } as unknown as Event)
  assert.equal(created.length, 3)
  assert.equal(created[2].src, fallbackUrl)
  created[2].rejectDecode(new Error('decode failed'))
  await Promise.resolve()
  await Promise.resolve()
  assert.equal(ctrl2.state.failed, true)
  assert.equal(ctrl2.state.activeSrc, '')

  // 首帧失败后若 fallback 成功，activeSrc 切至 fallback 且 failed=false。
  const ctrl2ok = createHeldImageController({
    initialSrc: 'assetry-media://thumb/bad2',
    getFallback: () => fallbackUrl,
    createImage: makeStubImage,
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
  })
  ctrl2ok.handleError({ currentTarget: { getAttribute: () => 'assetry-media://thumb/bad2' } } as unknown as Event)
  assert.equal(created.length, 4)
  created[3].resolveDecode()
  await Promise.resolve()
  assert.equal(ctrl2ok.state.failed, false)
  assert.equal(ctrl2ok.state.activeSrc, fallbackUrl)

  // 旧 URL 失败不得回滚新 URL（含过渡中与已就绪两态）。
  const ctrl3 = createHeldImageController({
    initialSrc: 'assetry-media://thumb/v1',
    getFallback: () => 'assetry-media://item/orig',
    createImage: makeStubImage,
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
  })
  ctrl3.updateSource('assetry-media://thumb/v2')
  assert.equal(created.length, 5)
  // v2 仍在过渡中时收到 v1 报错：绝不取消 v2，也不触发 v1 原图回退。
  ctrl3.handleError({ currentTarget: { getAttribute: () => 'assetry-media://thumb/v1' } } as unknown as Event)
  assert.equal(created.length, 5)
  created[4].resolveDecode()
  await Promise.resolve()
  assert.equal(ctrl3.state.activeSrc, 'assetry-media://thumb/v2')
  assert.equal(ctrl3.state.failed, false)
  // v2 已激活后收到迟到的 v1 报错：完全忽略。
  ctrl3.handleError({ currentTarget: { getAttribute: () => 'assetry-media://thumb/v1' } } as unknown as Event)
  assert.equal(created.length, 5)
  assert.equal(ctrl3.state.activeSrc, 'assetry-media://thumb/v2')
  assert.equal(ctrl3.state.failed, false)

  // dispose() 后门控生效：updateSource 与 handleError 均不再创建 Image 或定时器。
  ctrl3.dispose()
  ctrl3.updateSource('assetry-media://thumb/v3')
  ctrl3.handleError('assetry-media://thumb/v2')
  assert.equal(created.length, 5)
  assert.equal(clock.pendingCount(), 0)
})

// ---- 5. layoutGallery 性能基线（N=3,000 <= 3 ms，N=10,000 <= 8 ms） ----
test('layoutGallery 性能基线：N=3,000 <= 3 ms，N=10,000 <= 8 ms', () => {
  const buildInput = (n: number) => Array.from({ length: n }, (_, i) => ({
    id: `perf-${i}`,
    aspectRatio: [0.66, 0.75, 1, 1.33, 1.5, 1.77][i % 6],
    hasMedia: true,
  }))
  const measureMedianMs = (n: number): number => {
    const items = buildInput(n)
    const opts = { mode: 'masonry' as const, viewportWidth: 1440, density: 0.5, showCardTitles: true }
    // JIT 预热
    for (let i = 0; i < 3; i++) layoutGallery(items, opts)
    const samples: number[] = []
    for (let i = 0; i < 7; i++) {
      const start = performance.now()
      const res = layoutGallery(items, opts)
      const elapsed = performance.now() - start
      assert.equal(res.items.length, n)
      samples.push(elapsed)
    }
    samples.sort((a, b) => a - b)
    return samples[Math.floor(samples.length / 2)]
  }

  const p3k = measureMedianMs(3000)
  const p10k = measureMedianMs(10000)
  assert.ok(p3k <= 3, `N=3,000 中位耗时 ${p3k.toFixed(2)}ms 超过 3ms 阈值`)
  assert.ok(p10k <= 8, `N=10,000 中位耗时 ${p10k.toFixed(2)}ms 超过 8ms 阈值`)
})

// ---- 6. 阶段 A–D 关键静态守卫 ----
test('021 前端性能改造静态守卫：去死锁队列、分档 v-memo、shallowRef 与合成层轻量化', () => {
  const gallery = read('components/GalleryView.vue')
  assert.ok(!gallery.includes('upgradeToHd'), 'GalleryView 不得保留死锁 upgradeToHd')
  assert.ok(!gallery.includes('hdDecodeQueue'), 'GalleryView 不得引用 hdDecodeQueue')
  assert.ok(!gallery.includes('hd-ready'), 'HeldCardImage 不得保留 hd-ready 回调')
  const template = gallery.match(/<template>([\s\S]*?)<\/template>/)?.[1] ?? ''
  assert.ok(!template.includes('visible.some('), 'GalleryView 模板不得保留 O(V²) visible.some 扫描')
  assert.ok(gallery.includes('v-memo='), 'GalleryView 卡片必须启用 v-memo')
  assert.ok(gallery.includes('scrollBand('), 'GalleryView 必须使用 scrollBand 分档')
  assert.ok(gallery.includes('new WeakMap'), 'GalleryView 必须使用 WeakMap 缓存单卡视图模型')
  assert.ok(gallery.includes('focusableId'), 'GalleryView 必须使用 focusableId computed')
  assert.ok(gallery.includes('.asset-card { position: absolute; inset: 0 auto auto 0; cursor: default; user-select: none; outline-offset: 4px; contain: layout style; }'), 'asset-card 仅设 contain: layout style，避免裁切 outline-offset 焦点环')
  assert.ok(gallery.includes('.card-media { position: relative; overflow: hidden; contain: layout style paint;'), 'card-media 应设 contain: layout style paint')
  assert.ok(gallery.includes("target?.getAttribute('src')") && gallery.includes('loadedSrc.value !== currentSrc'), 'HeldCardImage 必须按源 URL 校验 onLoad 并随源切换重置底图状态')
  assert.ok(!gallery.includes('backdrop-filter: blur(8px)'), '.badge 不得保留 backdrop-filter 模糊')
  assert.ok(!gallery.includes('filter: blur(12px)'), '.media-blurhash 不得保留高开销模糊滤镜')
  assert.ok(!gallery.includes("loading: 'lazy'"), '虚拟化卡片主图不得挂 loading="lazy"')

  for (const rel of ['components/CollectionsFeed.vue', 'components/TriageDeckView.vue', 'components/RediscoverStrip.vue', 'components/SimilarItemsSection.vue']) {
    const src = read(rel)
    assert.ok(src.includes('handleError') && src.includes('onError: handleError'), `${rel} 必须将 DOM onError 接入 useHeldImage().handleError`)
  }

  const app = read('App.vue')
  const searchState = read('composables/useSearchState.ts')
  const desktopEvents = read('composables/useDesktopEvents.ts')
  assert.ok(searchState.includes('shallowRef<ItemGroupDTO[]>'), 'useSearchState groups 必须使用 shallowRef')
  assert.ok(searchState.includes('reuseUnchanged('), 'useSearchState 必须接入 reuseUnchanged 结构共享')
  assert.ok(desktopEvents.includes('createRefreshScheduler('), 'useDesktopEvents 必须接入 refreshPolicy 调度器')
  assert.ok(app.includes('useSearchState(') && app.includes('useDesktopEvents('), 'App.vue 必须接线 useSearchState 与 useDesktopEvents')
  assert.ok(app.includes('watch([sidebarOpen, inspectorEnabled, showInspector]'), 'App.vue 必须监听 showInspector 冻结检查器展开动画')

  const dsCss = read('styles/ds/components.css')
  assert.ok(!dsCss.includes(':where(*) { corner-shape:'), 'components.css 不得对通配符 * 应用 corner-shape')
})
