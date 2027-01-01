// Stream C 性能与回归单测（10,000 条素材：后台局部刷新/跳过、O(1) 选中索引、快速点击防抖与过期丢弃）。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { useSearchState } from '../../frontend/src/composables/useSearchState.ts'
import { useDesktopEvents, type DesktopEventSource } from '../../frontend/src/composables/useDesktopEvents.ts'
import {
  createDetailLoader,
  decideBackgroundRefresh,
  groupNeedsThumb,
  hasPendingThumbsInWindow,
  patchGroupsWindow,
} from '../../frontend/src/utils/refreshPolicy.ts'
import { visibleRefreshWindow } from '../../frontend/src/utils/pager.ts'
import type { ItemGroupDTO, ItemSummaryDTO, SearchReq, SearchResp } from '../../frontend/src/types/ipc.ts'

function makeSummary(id: string, overrides: Partial<ItemSummaryDTO> = {}): ItemSummaryDTO {
  return {
    id,
    uid: `uid-${id}`,
    title: `素材 ${id}`,
    kind: 'image',
    ext: '.png',
    sizeBytes: 2048,
    pixelWidth: 800,
    pixelHeight: 600,
    aspectRatio: 4 / 3,
    mountUid: 'mount-1',
    space: 'mount',
    assetTier: 'asset',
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

function makeGroup(id: string, overrides: Partial<ItemSummaryDTO> = {}): ItemGroupDTO {
  const cover = makeSummary(id, overrides)
  return {
    key: `group-${id}`,
    cover,
    memberCount: 1,
    hasVideo: false,
    tags: [],
    displayTitle: cover.title,
  }
}

function makeSearchResp(groups: ItemGroupDTO[], overrides: Partial<SearchResp> = {}): SearchResp {
  return {
    groups,
    total: groups.length,
    availableExts: [{ ext: '.png', label: 'PNG', count: groups.length }],
    topTags: [],
    revision: '1',
    nextOffset: -1,
    ...overrides,
  }
}

function createFakeClock(start = 1000) {
  let now = start, seq = 0
  const timers = new Map<number, { due: number; fn: () => void }>()
  return {
    now: () => now,
    setTimer(fn: () => void, ms: number) {
      const id = ++seq
      timers.set(id, { due: now + Math.max(0, ms), fn })
      return id as unknown as ReturnType<typeof setTimeout>
    },
    clearTimer(id: ReturnType<typeof setTimeout> | undefined) {
      if (id !== undefined) timers.delete(id as unknown as number)
    },
    advance(ms: number) {
      const target = now + ms
      while (true) {
        let nextId = 0, nextDue = Infinity
        for (const [id, entry] of timers) {
          if (entry.due <= target && entry.due < nextDue) { nextDue = entry.due; nextId = id }
        }
        if (!nextId) break
        const entry = timers.get(nextId)!
        timers.delete(nextId)
        now = entry.due
        entry.fn()
      }
      now = target
    },
    pendingCount: () => timers.size,
  }
}

test('decideBackgroundRefresh：无搜索词时 ocr/embeddings/ai:summary 直接跳过；缩略图全就绪时跳过，未就绪时仅局部刷新', () => {
  // 空搜索词下的 OCR / embeddings / ai:summary：零重拉
  assert.equal(decideBackgroundRefresh(['ocr'], { hasSearchQuery: false, hasColorFilter: false, hasPendingThumbs: true, loadedCount: 10000 }), 'skip')
  assert.equal(decideBackgroundRefresh(['embeddings', 'ai:summary'], { hasSearchQuery: false, hasColorFilter: false, hasPendingThumbs: true, loadedCount: 10000 }), 'skip')

  // 有搜索词时的 OCR：必须全量刷新让新识别结果命中
  assert.equal(decideBackgroundRefresh(['ocr'], { hasSearchQuery: true, hasColorFilter: false, hasPendingThumbs: false, loadedCount: 500 }), 'full')

  // 有颜色筛选时的 visual：全量刷新
  assert.equal(decideBackgroundRefresh(['visual'], { hasSearchQuery: true, hasColorFilter: false, hasPendingThumbs: false, loadedCount: 0 }), 'full')
  assert.equal(decideBackgroundRefresh(['visual'], { hasSearchQuery: false, hasColorFilter: true, hasPendingThumbs: false, loadedCount: 500 }), 'full')

  // thumb 事件：当前视口无待生成缩略图时跳过；有待生成缩略图时只局部刷新可视窗口
  assert.equal(decideBackgroundRefresh(['thumb'], { hasSearchQuery: false, hasColorFilter: false, hasPendingThumbs: false, loadedCount: 10000 }), 'skip')
  assert.equal(decideBackgroundRefresh(['thumb'], { hasSearchQuery: false, hasColorFilter: false, hasPendingThumbs: true, loadedCount: 10000 }), 'window')

  // 混入结构性变更（如 delete）：升级为 full
  assert.equal(decideBackgroundRefresh(['thumb', 'delete'], { hasSearchQuery: false, hasColorFilter: false, hasPendingThumbs: false, loadedCount: 10000 }), 'full')
})

test('10,000 条素材：refreshWindow 仅拉取锚点附近单页并局部修补，无待生成缩略图时零 IPC 请求', async () => {
  const N = 10000
  const allGroups: ItemGroupDTO[] = Array.from({ length: N }, (_, i) =>
    makeGroup(`item-${i}`, i === 5010 || i === 5011 ? { thumbUrl: '', blurhash: '' } : {}),
  )

  const requests: SearchReq[] = []
  const state = useSearchState({
    search: async (req) => {
      requests.push(req)
      const offset = req.offset ?? 0
      const limit = req.limit ?? 300
      if (offset === 0 && limit === 300 && requests.length === 1) {
        // 首次 reset 直接注入全部 10,000 条模拟已滚动加载完毕的状态
        return makeSearchResp(allGroups, { total: N, revision: '100', nextOffset: -1 })
      }
      // 模拟 5010、5011 缩略图已就绪
      const slice = allGroups.slice(offset, offset + limit).map((g) =>
        g.cover.id === 'item-5010' || g.cover.id === 'item-5011'
          ? makeGroup(g.cover.id, { thumbUrl: `assetry-media://thumb/uid-${g.cover.id}?v=2`, blurhash: 'LEHV6nWB2yk8pyo0adR*.7kCMdnj' })
          : g,
      )
      return makeSearchResp(slice, { total: N, revision: '101', nextOffset: -1 })
    },
  })

  await state.searchNow(false, 'reset')
  assert.equal(state.groups.value.length, N)
  assert.equal(requests.length, 1)

  // 1. 视口在头部（item-100），附近全已就绪 -> hasPendingThumbsNear 为 false，refreshWindow 零请求！
  assert.equal(state.hasPendingThumbsNear('item-100'), false)
  const skipped = await state.refreshWindow('item-100')
  assert.equal(skipped, false)
  assert.equal(requests.length, 1, '视口内无待生成缩略图时不得发起任何 IPC 请求')

  // 2. 视口滚动到 item-5000（5010/5011 缺缩略图）-> 仅发起 1 次单页窗口请求（300 条），绝非 10×1000 全量重拉！
  assert.equal(state.hasPendingThumbsNear('item-5000'), true)
  const prevArr = state.groups.value
  const untouchedRef = prevArr[0]
  const patched = await state.refreshWindow('item-5000')
  assert.equal(patched, true)
  assert.equal(requests.length, 2, '局部窗口刷新必须只发 1 次 IPC 请求')
  const winReq = requests[1]
  assert.equal(winReq.limit, 300)
  assert.ok((winReq.offset ?? 0) >= 4900 && (winReq.offset ?? 0) <= 5000)

  // 仅变更 2 项，其余 9,998 项对象引用保持不变，且 groupById 同步更新
  assert.notEqual(state.groups.value, prevArr)
  assert.equal(state.groups.value[0], untouchedRef)
  assert.equal(state.groups.value[5010].cover.thumbUrl, 'assetry-media://thumb/uid-item-5010?v=2')
  assert.equal(state.groupById.value.get('item-5010')?.cover.thumbUrl, 'assetry-media://thumb/uid-item-5010?v=2')
  assert.equal(state.revision.value, '101')

  // 3. 再次针对 item-5000 触发 refreshWindow：现已全部就绪 -> 零请求！
  const again = await state.refreshWindow('item-5000')
  assert.equal(again, false)
  assert.equal(requests.length, 2)

  state.disposeSearchTimers()
})

test('useDesktopEvents：onRefresh 传递聚合后的 reasons 列表且保持 action 结构向后兼容', () => {
  let onChanged: (reason: string) => void = () => {}
  const source: DesktopEventSource = {
    onAssetryChanged: (cb) => { onChanged = cb; return () => {} },
    onOpenSettings: () => () => {},
    onSelectItem: () => () => {},
    onNotice: () => () => {},
    onOpenPluginPage: () => () => {},
    onPluginPageClose: () => () => {},
    onPluginPageResize: () => () => {},
    onLineFilter: () => () => {},
    onPaceChanged: () => () => {},
  }

  const clock = createFakeClock(1000)
  const received: Array<{ action: { kind: string; searchOnly: boolean }; reasons?: readonly string[] }> = []
  const events = useDesktopEvents({
    source,
    now: clock.now,
    setTimeoutFn: clock.setTimer,
    clearTimeoutFn: clock.clearTimer,
    onRefresh: (action, reasons) => received.push({ action, reasons }),
    onOpenSettings: () => {},
    onSelectItem: () => {},
    onNotice: () => {},
    onOpenPluginPage: () => {},
    onPluginPageClose: () => {},
    onPluginPageResize: () => {},
    onLineFilter: () => {},
    onPaceChanged: () => {},
  })

  events.subscribe()
  onChanged('ocr')
  assert.equal(received.length, 1)
  assert.deepEqual(received[0].action, { kind: 'background', searchOnly: true })
  assert.deepEqual(received[0].reasons, ['ocr'])

  // 1000ms 窗口内聚合多个后台 reason
  clock.advance(100)
  onChanged('ocr')
  onChanged('thumb')
  clock.advance(900)
  assert.equal(received.length, 2)
  assert.deepEqual(received[1].action, { kind: 'background', searchOnly: true })
  assert.deepEqual([...(received[1].reasons ?? [])].sort(), ['ocr', 'thumb'])
  events.dispose()
})

test('10,000 条 O(1) 选中索引：groupById / groupIndexById 准确且 10,000 次查询耗时 < 16ms', async () => {
  const N = 10000
  const page1 = Array.from({ length: N - 10 }, (_, i) => makeGroup(`id-${i}`))
  const page2 = Array.from({ length: 10 }, (_, i) => makeGroup(`id-${N - 10 + i}`))

  let call = 0
  const state = useSearchState({
    search: async () => {
      call++
      return call === 1
        ? makeSearchResp(page1, { total: N, revision: '5', nextOffset: N - 10 })
        : makeSearchResp(page2, { total: N, revision: '5', nextOffset: -1 })
    },
  })

  await state.searchNow(false, 'reset')
  assert.equal(state.groupById.value.size, N - 10)
  await state.loadMore()
  assert.equal(state.groupById.value.size, N)
  assert.equal(state.groupIndexById.value.get('id-0'), 0)
  assert.equal(state.groupIndexById.value.get(`id-${N - 1}`), N - 1)

  const t0 = performance.now()
  let found = 0
  for (let i = 0; i < N; i++) {
    const id = `id-${i}`
    if (state.groupById.value.get(id)?.cover.id === id && state.groupIndexById.value.get(id) === i) found++
  }
  const elapsed = performance.now() - t0
  assert.equal(found, N)
  assert.ok(elapsed < 16, `10,000 次 O(1) 索引查询应 < 16ms，实际 ${elapsed.toFixed(2)}ms`)
  state.disposeSearchTimers()
})

test('createDetailLoader：单次点击首帧后异步加载、快速连按防抖且丢弃过期乱序响应', async () => {
  const clock = createFakeClock(2000)
  const pending = new Map<string, { resolve: (val: string) => void }>()
  const fetched: string[] = []
  const resolved: Array<{ id: string; detail: string }> = []
  let loading = false

  const loader = createDetailLoader<string>({
    now: clock.now,
    setTimer: clock.setTimer,
    clearTimer: clock.clearTimer,
    fetch: (id) => {
      fetched.push(id)
      return new Promise<string>((resolve) => { pending.set(id, { resolve }) })
    },
    onResolve: (id, detail) => resolved.push({ id, detail }),
    onLoadingChange: (v) => { loading = v },
  })

  // 1. 首次点击：同步返回不阻塞当前点击帧，微任务后发起 RPC
  loader.load('card-1')
  assert.equal(fetched.length, 0, '同步点击调用内不得阻塞发起请求')
  await Promise.resolve()
  assert.deepEqual(fetched, ['card-1'])
  assert.equal(loading, true)

  // 2. 紧接着 20 次快速方向键连按（每次间隔 15ms < 120ms 突发窗口）：全部合并防抖，只在停手 50ms 后发 1 次 RPC
  for (let i = 2; i <= 21; i++) {
    clock.advance(15)
    loader.load(`card-${i}`)
  }
  assert.deepEqual(fetched, ['card-1'], '快速连按期间不得堆积新的 GetItem RPC')

  clock.advance(49)
  assert.deepEqual(fetched, ['card-1'])
  clock.advance(1)
  assert.deepEqual(fetched, ['card-1', 'card-21'], '停手 50ms 后仅对最终选中项发起 1 次 RPC')

  // 3. 旧请求 card-1 迟到返回：必须按 seq 丢弃，不得覆盖当前选中项！
  pending.get('card-1')!.resolve('detail-1')
  await Promise.resolve()
  assert.equal(resolved.length, 0, '过期在途响应必须被丢弃')

  // 4. 最终请求 card-21 返回：正常生效
  pending.get('card-21')!.resolve('detail-21')
  await Promise.resolve()
  assert.deepEqual(resolved, [{ id: 'card-21', detail: 'detail-21' }])
  assert.equal(loading, false)

  // 5. cancel 后即使在途请求返回也不得写入
  clock.advance(500)
  loader.load('card-99')
  await Promise.resolve()
  loader.cancel()
  pending.get('card-99')!.resolve('detail-99')
  await Promise.resolve()
  assert.equal(resolved.length, 1, 'cancel 后过期响应不得回写')
})

test('visibleRefreshWindow 与 patchGroupsWindow 边界检查', () => {
  assert.deepEqual(visibleRefreshWindow(0, 0), { offset: 0, limit: 300 })
  assert.deepEqual(visibleRefreshWindow(120, 50), { offset: 0, limit: 120 })
  assert.deepEqual(visibleRefreshWindow(10000, 0), { offset: 0, limit: 300 })
  assert.deepEqual(visibleRefreshWindow(10000, 9999), { offset: 9700, limit: 300 })
  assert.deepEqual(visibleRefreshWindow(10000, 5000), { offset: 4925, limit: 300 })

  const g1 = makeGroup('a'), g2 = makeGroup('b', { thumbUrl: '' })
  assert.equal(groupNeedsThumb(g1), false)
  assert.equal(groupNeedsThumb(g2), true)
  assert.equal(hasPendingThumbsInWindow([g1, g2], 0, 1), false)
  assert.equal(hasPendingThumbsInWindow([g1, g2], 0, 2), true)

  const prev = [g1, g2]
  // 全未变时返回原数组引用
  assert.equal(patchGroupsWindow(prev, [makeGroup('a')]), prev)
  // 局部变化时仅替换变更项
  const updated = patchGroupsWindow(prev, [makeGroup('b', { thumbUrl: 'assetry-media://thumb/uid-b?v=2' })])
  assert.notEqual(updated, prev)
  assert.equal(updated[0], g1)
  assert.equal(updated[1].cover.thumbUrl, 'assetry-media://thumb/uid-b?v=2')
})
