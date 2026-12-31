// 032 视觉相似图去重与 3D 建模弱提示（M2）前端守卫：
// 页签切换、阈值挡位、三选一动作接线、索引进度诚实展示、已忽略管理与 3D 模型折叠区无合并/删除入口。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import type { VisualDuplicateGroupDTO, VisualDuplicateItemDTO, VisualDuplicateScanDTO } from '../../frontend/src/types/ipc.ts'
import { formatBytes } from '../../frontend/src/utils/format.ts'
import {
  DEDUP_VISUAL_DEFAULT_THRESHOLD, DEDUP_VISUAL_MODEL_HINT, DEDUP_VISUAL_THRESHOLDS,
  dedupVisualDefaultKeepUid, dedupVisualEmptyText, dedupVisualGroupSummary, dedupVisualIndexText,
  dedupVisualKeepSelectable, dedupVisualNeedsInPlaceConfirm, dedupVisualPercent,
  dedupVisualRemoveCandidates, dedupVisualResolutionText, dedupVisualThresholdLabel,
} from '../../frontend/src/utils/dedup.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

const item = (overrides: Partial<VisualDuplicateItemDTO> = {}): VisualDuplicateItemDTO => ({
  id: 'a-1', uid: 'uid-1', title: '主图', ext: '.png', storage: 'in_place', mountUid: 'm-1', mountName: '素材库',
  relPath: '主图.png', sizeBytes: 4096, createdAt: '2026-12-01T00:00:00Z', pixelWidth: 1600, pixelHeight: 1200,
  thumbUrl: 'assetry-media://thumb/uid-1?v=1', mediaUrl: 'assetry-media://item/uid-1?v=1',
  inPlace: true, protected: false, treePinned: false, hasRelations: false, tagCount: 0, hasNote: false, ocrReady: false,
  needsInPlaceConfirm: true, similarity: 0.97, ...overrides,
})

const group = (overrides: Partial<VisualDuplicateGroupDTO> = {}): VisualDuplicateGroupDTO => ({
  key: 'uid-1|uid-2', minSimilarity: 0.94, recommendedKeepUid: 'uid-1', protectedOnly: false,
  items: [item({ uid: 'uid-1' }), item({ id: 'a-2', uid: 'uid-2', title: '近似图', ext: '.jpg', relPath: '近似图.jpg', similarity: 0.94 })],
  ...overrides,
})

test('阈值挡位：严格 0.95 / 标准 0.92（默认）/ 宽松 0.88 与文案齐全', () => {
  assert.deepEqual(DEDUP_VISUAL_THRESHOLDS.map((o) => o.value), [0.95, 0.92, 0.88])
  assert.equal(DEDUP_VISUAL_DEFAULT_THRESHOLD, 0.92)
  assert.equal(dedupVisualThresholdLabel(0.95), '严格 0.95')
  assert.equal(dedupVisualThresholdLabel(0.92), '标准 0.92')
  assert.equal(dedupVisualThresholdLabel(0.88), '宽松 0.88')
  assert.equal(dedupVisualThresholdLabel(0.5), '0.5')
})

test('纯工具：百分比、分辨率、保留切换、受保护项与空间文案', () => {
  assert.equal(dedupVisualPercent(0.97), '97%')
  assert.equal(dedupVisualPercent(1.4), '100%')
  assert.equal(dedupVisualPercent(-1), '0%')
  assert.equal(dedupVisualResolutionText(item()), '1600 × 1200')
  assert.equal(dedupVisualResolutionText(item({ pixelWidth: 0, pixelHeight: 0 })), '未知分辩率')
  const plain = group()
  assert.equal(dedupVisualDefaultKeepUid(plain), 'uid-1')
  assert.equal(dedupVisualKeepSelectable(plain, plain.items[0]), true)
  assert.deepEqual(dedupVisualRemoveCandidates(plain, 'uid-1').map((it) => it.uid), ['uid-2'])
  assert.equal(dedupVisualNeedsInPlaceConfirm(plain, 'uid-1'), true)
  assert.match(dedupVisualGroupSummary(plain), /2 个外观相近 · 最低相似度 94%/)
  assert.match(dedupVisualGroupSummary(plain), /含库内原文件/)

  const locked = group({
    items: [item({ uid: 'uid-1', needsInPlaceConfirm: false }), item({ id: 'a-2', uid: 'uid-2', protected: true, protectedReason: '资产树精选在用', treePinned: true, needsInPlaceConfirm: false })],
    recommendedKeepUid: 'uid-2', keepLockedUid: 'uid-2',
  })
  assert.equal(dedupVisualDefaultKeepUid(locked), 'uid-2')
  assert.equal(dedupVisualKeepSelectable(locked, locked.items[0]), false)
  assert.deepEqual(dedupVisualRemoveCandidates(locked, 'uid-2').map((it) => it.uid), ['uid-1'])
  assert.equal(dedupVisualNeedsInPlaceConfirm(locked, 'uid-2'), false)
  const keepOnly = group({ items: [item({ protected: true }), item({ id: 'a-2', uid: 'uid-2', protected: true })], protectedOnly: true })
  assert.deepEqual(dedupVisualRemoveCandidates(keepOnly, 'uid-1'), [])
  assert.equal(dedupVisualKeepSelectable(keepOnly, keepOnly.items[0]), false)
  assert.match(dedupVisualGroupSummary(keepOnly), /受保护，仅展示/)
})

test('索引进度文案诚实展示「已建立视觉索引 X / Y 张」，不足时不伪造结论', () => {
  const scan: VisualDuplicateScanDTO = { imageGroups: [], modelGroups: [], indexed: 3, total: 9, threshold: 0.92, running: false, canIndex: true }
  assert.equal(dedupVisualIndexText(scan), '已建立视觉索引 3 / 9 张')
  assert.equal(dedupVisualIndexText(null), '已建立视觉索引 0 / 0 张')
  assert.match(dedupVisualEmptyText({ ...scan, indexed: 0 }), /先点「补充视觉索引」/)
  assert.match(dedupVisualEmptyText({ ...scan, indexed: 1 }), /不足 2 张/)
  assert.match(dedupVisualEmptyText({ ...scan, indexed: 9, total: 9 }), /没有发现达到当前相似度阈值的资产库图片/)
  assert.match(DEDUP_VISUAL_MODEL_HINT, /保留两份并关联 \/ 忽略/)
  assert.match(DEDUP_VISUAL_MODEL_HINT, /不提供任何删除或合并/)
})

test('DedupView：精确重复 / 视觉相似页签切换与阈值变化接线', () => {
  const view = read('components/DedupView.vue')
  assert.ok(view.includes('role="tablist" aria-label="去重分类"'), '必须提供去重页签导航')
  assert.ok(view.includes("switchTab('exact')") && view.includes('<span>精确重复</span>'), '必须可切回精确重复页签')
  assert.ok(view.includes("switchTab('visual')") && view.includes('<span>视觉相似</span>'), '必须可切到视觉相似页签')
  assert.ok(view.includes("activeTab === 'exact'") && view.includes('DEDUP_VISUAL_THRESHOLDS'), '页签与阈值挡位必须正确接线')
  assert.ok(view.includes('assetryClient.scanVisualDuplicates(visualThreshold.value)'), '扫描必须把当前阈值传给后端')
  assert.ok(view.includes('assetryClient.triggerVisualEmbeddingIndex()'), '「补充索引」必须触发既有后台嵌入队列')
})

test('DedupView：视觉组长条卡片三选一动作与点击放大预览', () => {
  const view = read('components/DedupView.vue')
  assert.ok(view.includes('assetryClient.mergeVisualDuplicateGroup('), '去重按钮接视觉合并 RPC')
  assert.ok(view.includes('assetryClient.ignoreVisualPair(a, b)'), '忽略按钮接持久化忽略 RPC')
  assert.ok(view.includes('assetryClient.linkVisualPairAsRelated(keep, other.uid)'), '关联按钮接关系 RPC')
  assert.ok(view.includes('>忽略</button>') && view.includes('>关联</button>') && view.includes("'去重'"), '视觉组三选一简洁按钮齐全')
  assert.ok(view.includes('dedupVisualResolutionText(item)') && view.includes('dedupVisualPercent(item.similarity)'), '卡片显示分辨率与相似度百分比')
  assert.ok(view.includes('cardZoom(item)'), '支持双击缩略图放大预览')
})

test('DedupView：3D 模型折叠区仅保留关联/忽略，无合并或删除按钮', () => {
  const view = read('components/DedupView.vue')
  const start = view.indexOf('v-if="visualModelGroups.length"')
  const end = view.indexOf('</section>', start)
  assert.ok(start > 0 && end > start, '必须存在 3D 模型折叠区')
  const models = view.slice(start, end)
  assert.ok(models.includes('相似模型 ({{ visualModelGroups.length }})'), '折叠区标题文案简洁齐全')
  assert.ok(models.includes('@click="linkGroup(group)">关联</button>'), '模型组只提供关联')
  assert.ok(models.includes('@click="ignoreGroup(group)">忽略</button>'), '模型组只提供忽略')
  assert.ok(!models.includes('mergeVisual') && !models.includes('一键去重') && !models.includes('deleteItems'), '模型折叠区绝不允许合并/删除入口')
})

test('DedupView：底部已忽略折叠管理可查看并恢复', () => {
  const view = read('components/DedupView.vue')
  assert.ok(view.includes('已忽略 ({{ ignoredPairs.length }})'), '底部必须有已忽略入口与对数')
  assert.ok(view.includes('assetryClient.unignoreVisualPair(pair.aUid, pair.bUid)'), '每条已忽略记录必须可恢复')
  assert.ok(view.includes('>恢复</button>'), '必须提供恢复按钮')
})

test('客户端与 Go 门面：视觉去重 RPC 全链路命名一致且不进入一键去重', () => {
  const client = read('api/client.ts')
  for (const name of ['ScanVisualDuplicates', 'PreviewVisualDuplicateMerge', 'MergeVisualDuplicateGroup', 'IgnoreVisualPair', 'UnignoreVisualPair', 'ListIgnoredDuplicatePairs', 'LinkVisualPairAsRelated', 'TriggerVisualEmbeddingIndex']) {
    assert.ok(client.includes(`'${name}'`), `客户端必须接线 RPC ${name}`)
  }
  assert.ok(client.includes('scanVisualDuplicates: async (threshold: number)'), '扫描必须接收阈值挡位')
  const facadeDedup = readFileSync(new URL('../../internal/facade/dedup.go', import.meta.url), 'utf8')
  for (const method of ['ScanVisualDuplicates', 'PreviewVisualDuplicateMerge', 'MergeVisualDuplicateGroup', 'IgnoreVisualPair', 'UnignoreVisualPair', 'ListIgnoredDuplicatePairs', 'LinkVisualPairAsRelated', 'TriggerVisualEmbeddingIndex']) {
    assert.ok(facadeDedup.includes(method), `Go 门面必须暴露 ${method}`)
  }
  const coreDedup = readFileSync(new URL('../../internal/core/dedup.go', import.meta.url), 'utf8')
  const batchStart = coreDedup.indexOf('func (s *LibraryStore) MergeSafeDuplicates()')
  const batchEnd = coreDedup.indexOf('\n}', batchStart)
  const batch = coreDedup.slice(batchStart, batchEnd)
  assert.ok(!batch.includes('Visual'), '一键去重（安全项）绝不可触碰视觉相似组')
})
