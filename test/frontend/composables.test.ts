// 022 Composable 响应式闭环单测（零新增依赖）：
// 直接测试从 App.vue 抽离的 useLayoutState / useSearchState / useDesktopEvents 核心状态机与边界。

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { clampPaneWidth, useLayoutState } from '../../frontend/src/composables/useLayoutState.ts'
import { useSearchState } from '../../frontend/src/composables/useSearchState.ts'
import { useDesktopEvents, type DesktopEventSource } from '../../frontend/src/composables/useDesktopEvents.ts'
import type { ItemGroupDTO, ItemSummaryDTO, SearchReq, SearchResp } from '../../frontend/src/types/ipc.ts'

function createFakeTimers() {
  let seq = 0
  const map = new Map<number, { fn: () => void; ms: number }>()
  return {
    setTimeoutFn(fn: () => void, ms: number) {
      const id = ++seq
      map.set(id, { fn, ms })
      return id as unknown as ReturnType<typeof setTimeout>
    },
    clearTimeoutFn(id: ReturnType<typeof setTimeout> | undefined) {
      if (id !== undefined) map.delete(id as unknown as number)
    },
    pendingCount() { return map.size },
    flushAll() {
      const entries = [...map.entries()]
      map.clear()
      for (const [, item] of entries) item.fn()
    },
  }
}

function makeSummary(id: string, overrides: Partial<ItemSummaryDTO> = {}): ItemSummaryDTO {
  return {
    id,
    uid: `uid-${id}`,
    title: `条目 ${id}`,
    kind: 'image',
    ext: '.png',
    sizeBytes: 1024,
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

function makeGroup(id: string, title?: string): ItemGroupDTO {
  const cover = makeSummary(id, title ? { title } : {})
  return {
    key: `group-${id}`,
    cover,
    memberCount: 1,
    hasVideo: false,
    tags: ['design'],
    displayTitle: title ?? `条目 ${id}`,
  }
}

function makeSearchResp(groups: ItemGroupDTO[], overrides: Partial<SearchResp> = {}): SearchResp {
  return {
    groups,
    total: groups.length,
    availableExts: [{ ext: '.png', count: groups.length }],
    topTags: [{ tag: 'design', count: groups.length }],
    revision: '1',
    nextOffset: -1,
    ...overrides,
  }
}

test('useLayoutState：宽度钳位、过渡冻结、Toast 4 条上限与定时器清理', () => {
  assert.equal(clampPaneWidth('left', 100), 180)
  assert.equal(clampPaneWidth('left', 450), 360)
  assert.equal(clampPaneWidth('right', 120), 180)
  assert.equal(clampPaneWidth('right', 640), 560)

  const timers = createFakeTimers()
  const layout = useLayoutState({
    initialPrefs: { gridView: 'grid', gridDensity: 0, showCardTitles: false },
    setTimeoutFn: timers.setTimeoutFn,
    clearTimeoutFn: timers.clearTimeoutFn,
  })
  assert.equal(layout.gridView.value, 'grid')
  assert.equal(layout.gridDensity.value, 0)
  assert.equal(layout.showCardTitles.value, false)

  layout.freezeLayoutForTransition()
  assert.equal(layout.layoutFrozen.value, true)
  layout.onPaneTransitionEnd({ propertyName: 'opacity' } as TransitionEvent)
  assert.equal(layout.layoutFrozen.value, true, '无关属性过渡结束不应过早解冻')
  layout.onPaneTransitionEnd({ propertyName: '--window-right-width' } as TransitionEvent)
  assert.equal(layout.layoutFrozen.value, false)

  for (let i = 1; i <= 5; i++) {
    layout.showToast(`消息 ${i}`, { showUndo: i === 5 })
  }
  assert.equal(layout.toastStack.value.length, 4, '堆叠 Toast 最多保留最新 4 条')
  assert.equal(layout.toastStack.value[0].message, '消息 2')
  assert.equal(layout.toastStack.value[3].showUndo, true)

  const targetId = layout.toastStack.value[0].id
  layout.dismissToast(targetId)
  assert.equal(layout.toastStack.value.length, 3)

  layout.syncLayoutFromPreferences({ gridView: 'rows', gridDensity: 0, showCardTitles: true })
  assert.equal(layout.gridView.value, 'rows')
  assert.equal(layout.gridDensity.value, 0)
  assert.equal(layout.showCardTitles.value, true)

  layout.disposeLayoutTimers()
  assert.equal(timers.pendingCount(), 0)
})

test('useSearchState：跨库筛选拆解、shallowRef 结构共享、滚动退让锚点与分页重刷', async () => {
  const requests: SearchReq[] = []
  let scrolling = false
  let resetScrollCount = 0
  let syncSelectionCount = 0
  const restoredAnchors: Array<{ anchorUid: string; offsetInViewport: number } | null> = []

  const g1 = makeGroup('1')
  const g2 = makeGroup('2')
  const g3 = makeGroup('3')

  let responder: (req: SearchReq) => Promise<SearchResp> = async () =>
    makeSearchResp([g1, g2], { revision: '10', total: 3, nextOffset: 2 })

  const state = useSearchState({
    search: async (req) => {
      requests.push(req)
      return responder(req)
    },
    isScrolling: () => scrolling,
    captureAnchor: () => ({ anchorUid: '1', offsetInViewport: 48 }),
    restoreAnchor: (a) => { restoredAnchors.push(a) },
    resetActiveScroll: () => { resetScrollCount++ },
    onSelectionSync: () => { syncSelectionCount++ },
  })

  // 未锁定范围时输入关键词，应自动切全库并剥离 mountUid。
  state.activeScope.value = 'mount'
  state.activeMountUid.value = 'mount-1'
  state.scopePinned.value = false
  state.query.value = '海报'
  const crossReq = state.buildSearchReq()
  assert.equal(crossReq.scope, 'all')
  assert.equal(crossReq.mountUid, undefined)

  // 锁定范围后保留 mountUid。
  state.scopePinned.value = true
  const pinnedReq = state.buildSearchReq()
  assert.equal(pinnedReq.scope, 'mount')
  assert.equal(pinnedReq.mountUid, 'mount-1')

  // 首屏 reset 加载：写入 shallowRef、触发 selectionSync 与 resetScroll。
  state.query.value = ''
  await state.searchNow(false, 'reset')
  const firstArrayRef = state.groups.value
  assert.equal(firstArrayRef.length, 2)
  assert.equal(state.revision.value, '10')
  assert.equal(resetScrollCount, 1)
  assert.equal(syncSelectionCount, 1)

  // 同查询 refresh 且 revision 变更但展示内容完全不变：reuseUnchanged 返回原数组引用，零重渲染。
  responder = async () => makeSearchResp([makeGroup('1'), makeGroup('2')], { revision: '11', total: 3, nextOffset: 2 })
  await state.searchNow(true, 'refresh')
  assert.equal(state.groups.value, firstArrayRef, '内容全同时必须复用原 shallowRef 数组引用')
  assert.equal(state.revision.value, '11')
  assert.equal(restoredAnchors.length, 0)

  // 滚动中数据变更：更新数组但不强写 scrollTop（不调 restoreAnchor）。
  scrolling = true
  responder = async () => makeSearchResp([makeGroup('1', '新标题'), makeGroup('2')], { revision: '12', total: 3, nextOffset: 2 })
  await state.searchNow(true, 'refresh')
  assert.notEqual(state.groups.value, firstArrayRef)
  assert.equal(state.groups.value[0].displayTitle, '新标题')
  assert.equal(restoredAnchors.length, 0, '滚动中禁止调用 restoreAnchor 写 scrollTop')

  // 静止态数据变更：正常调用 restoreAnchor 保位。
  scrolling = false
  responder = async () => makeSearchResp([makeGroup('1', '静止标题'), makeGroup('2')], { revision: '13', total: 3, nextOffset: 2 })
  await state.searchNow(true, 'refresh')
  assert.equal(restoredAnchors.length, 1)
  assert.deepEqual(restoredAnchors[0], { anchorUid: '1', offsetInViewport: 48 })

  // 翻页追加（revision 一致）：去重合并第 3 项。
  responder = async () => makeSearchResp([g2, g3], { revision: '13', total: 3, nextOffset: -1 })
  await state.loadMore()
  assert.deepEqual(state.groups.value.map((g) => g.cover.id), ['1', '2', '3'])
  assert.equal(state.nextOffset.value, -1)

  state.disposeSearchTimers()
})

test('useDesktopEvents：localWrite 抑制回声、后台事件节流与全量解绑', async () => {
  const listeners: Record<string, Array<(arg: any) => void>> = {}
  const sub = (key: string) => (cb: (arg: any) => void) => {
    listeners[key] = listeners[key] ?? []
    listeners[key].push(cb)
    return () => {
      listeners[key] = (listeners[key] ?? []).filter((fn) => fn !== cb)
    }
  }
  const emit = (key: string, payload: any) => {
    for (const fn of [...(listeners[key] ?? [])]) fn(payload)
  }

  const source: DesktopEventSource = {
    onAssetryChanged: sub('changed'),
    onOpenSettings: sub('settings'),
    onSelectItem: sub('select'),
    onNotice: sub('notice'),
    onOpenPluginPage: sub('plugin-open'),
    onPluginPageClose: sub('plugin-close'),
    onPluginPageResize: sub('plugin-resize'),
    onLineFilter: sub('line-filter'),
    onPaceChanged: sub('pace'),
  }

  let now = 1000
  const timers = createFakeTimers()
  const refreshes: Array<{ searchOnly: boolean; reason: string }> = []
  const notices: string[] = []
  const paceFlags: boolean[] = []

  const events = useDesktopEvents({
    source,
    now: () => now,
    setTimeoutFn: timers.setTimeoutFn,
    clearTimeoutFn: timers.clearTimeoutFn,
    onRefresh: (action) => refreshes.push(action),
    onOpenSettings: () => {},
    onSelectItem: () => {},
    onNotice: (msg) => notices.push(msg),
    onOpenPluginPage: () => {},
    onPluginPageClose: () => {},
    onPluginPageResize: () => {},
    onLineFilter: () => {},
    onPaceChanged: (e) => paceFlags.push(e.motionPaused),
  })

  events.subscribe()

  // 1. localWrite 期间收到的后端回声变更必须被抑制。
  await events.localWrite(async () => {
    emit('changed', 'meta')
  })
  timers.flushAll()
  assert.equal(refreshes.length, 0, 'localWrite 期间的回声变更不应触发刷新')

  // 2. 后台派生事件走 searchOnly 节流，用户操作事件抢占为全量刷新。
  emit('changed', 'thumb')
  now += 1000
  timers.flushAll()
  assert.equal(refreshes.length, 1)
  assert.equal(refreshes[0].searchOnly, true)

  emit('changed', 'delete')
  now += 200
  timers.flushAll()
  assert.equal(refreshes.length, 2)
  assert.equal(refreshes[1].searchOnly, false)

  // 3. 其他桌面事件正常路由。
  emit('notice', '已同步 3 条书签')
  emit('pace', { motionPaused: true })
  assert.deepEqual(notices, ['已同步 3 条书签'])
  assert.deepEqual(paceFlags, [true])

  // 4. dispose 必须彻底解绑全部 9 路监听。
  events.dispose()
  emit('notice', '解绑后不应收到')
  assert.equal(notices.length, 1)
  assert.equal(Object.values(listeners).every((arr) => arr.length === 0), true)
})

test('个人标签默认精确，相关素材不叠加同一标签条件，退出后恢复正常搜索', async () => {
  const requests: SearchReq[] = []
  const state = useSearchState({ search: async req => { requests.push(req); return makeSearchResp([]) } })
  state.activeScope.value = 'all'
  state.selectedTags.value = ['UI']
  assert.deepEqual(state.buildSearchReq().tags, ['UI'])
  state.relatedTag.value = 'UI'
  await state.searchNow()
  assert.equal(requests.at(-1)?.relatedTag, 'UI')
  assert.equal(requests.at(-1)?.tags, undefined)
  state.toggleTag('树')
  assert.equal(state.buildSearchReq().relatedTag, undefined)
  assert.deepEqual(state.buildSearchReq().tags, ['UI', '树'])
  state.clearFilters()
  assert.equal(state.buildSearchReq().tags, undefined)
  state.disposeSearchTimers()
})
