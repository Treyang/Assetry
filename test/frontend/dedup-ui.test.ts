// 031 精确去重（M1）守卫：侧栏「去重」入口位置与角标、去重中心模态、
// 保留项切换与受保护项禁用、APFS 诚实空间文案、入库查重提醒与一键去重接线。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import type { DuplicateGroupDTO, DuplicateScanDTO } from '../../frontend/src/types/ipc.ts'
import { formatBytes } from '../../frontend/src/utils/format.ts'
import {
  DEDUP_APFS_HINT, dedupAIConfigured, dedupCanAskAI, dedupDefaultKeepUid, dedupDiffLines,
  dedupGroupSummary, dedupKeepSelectable, dedupNeedsInPlaceConfirm, dedupProtectedLabel,
  dedupRemoveCandidates, dedupScanSummary, dedupSpaceText,
} from '../../frontend/src/utils/dedup.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

const item = (overrides: Partial<DuplicateGroupDTO['items'][number]> = {}) => ({
  id: 'a-1', uid: 'uid-1', title: '设计稿', ext: '.png', storage: 'in_place', mountUid: 'm-1', mountName: '素材库',
  relPath: '设计稿.png', sizeBytes: 2048, createdAt: '2026-12-01T00:00:00Z',
  inPlace: true, protected: false, treePinned: false, hasRelations: false, tagCount: 0, hasNote: false, ocrReady: false,
  needsInPlaceConfirm: true, ...overrides,
})

const group = (overrides: Partial<DuplicateGroupDTO> = {}): DuplicateGroupDTO => ({
  sha256: 'abc', sizeBytes: 2048, items: [item({ uid: 'uid-1' }), item({ id: 'a-2', uid: 'uid-2', title: '副本', relPath: '副本.png' })],
  recommendedKeepUid: 'uid-1', protectedOnly: false, safeToBulkMerge: false, removableCount: 1, removableBytes: 2048,
  ...overrides,
})

test('侧栏：「去重」入口紧随「未整理」下方并带重复组数角标，0 组时不显示角标', () => {
  const sidebar = read('components/SidebarNav.vue')
  const unorganized = sidebar.indexOf('unorganized-card')
  const dedupButton = sidebar.indexOf('@click="emit(\'open-dedup\')"')
  const spaceNavEnd = sidebar.indexOf('</nav>', unorganized)
  assert.ok(unorganized > 0 && dedupButton > unorganized, '「去重」入口必须位于「未整理」下方')
  assert.ok(spaceNavEnd > dedupButton, '「去重」入口必须紧跟「未整理」留在同一「空间」导航组内')
  assert.ok(sidebar.includes("'open-dedup': []"), 'SidebarNav 必须声明 open-dedup 事件')
  assert.ok(sidebar.includes('duplicateGroups?: number'), 'SidebarNav 必须接收重复组数')
  assert.match(sidebar, /<IconSvg name="copy" :size="16" \/><span class="row-label">去重<\/span>/, '去重入口须用 kubai-line 图标与「去重」文案')
  assert.match(sidebar, /<span v-if="duplicateGroups" class="row-count dedup-count">\{\{ duplicateGroups \}\}<\/span>/, '0 组时不渲染角标')
  assert.ok(sidebar.includes('data-tooltip="按字节精确比对重复文件"'), '去重入口须带 data-tooltip')
})

test('App：去重模态为全仓唯一入口，入库查重提醒带「查看去重」动作', () => {
  const app = read('App.vue')
  assert.ok(app.includes('<DedupModal :open="dedupOpen"'), '去重模态必须由 App 唯一挂载')
  assert.ok(app.includes(':duplicate-groups="duplicateGroups"'), '角标数据必须传入侧栏')
  assert.ok(app.includes('@open-dedup="openDedup"'), '侧栏入口必须打开去重模态')
  assert.ok(app.includes('dedupOpen.value'), '去重模态打开时必须抑制插件槽')
  assert.match(app, /async function refreshAll[\s\S]*?refreshDedupBadge\(\)/, '刷新时必须更新去重角标')
  assert.match(app, /onDuplicatesFound: \(e\) => \{ void refreshDedupBadge\(\); showToast\(`发现 \$\{e\.count\} 项与库内文件完全相同`, \{ action: 'open-dedup'/, '入库查重提醒须用居中细条并附动作')
  assert.match(app, /entry\.action === 'open-dedup'[\s\S]*?>查看去重<\/button>/, '细条必须渲染「查看去重」按钮')
  assert.ok(app.includes('applyToastAction'), '细条动作必须能直接打开去重中心')
})

test('DedupModal：独立 dialog、唯一入口、保留切换与受保护项禁用/隐藏', () => {
  const modal = read('components/DedupModal.vue')
  assert.match(modal, /<dialog[^>]*class="assetry-dialog dedup-modal"/)
  assert.ok(modal.includes('aria-label="关闭" data-tooltip="关闭"'), '独立模态保留 × 关闭按钮')
  assert.ok(modal.includes('只比较资产库里的普通文件（按字节 sha256 精确比对），收藏夹与截屏不参与。'), '范围说明必须明写收藏夹与截屏不参与')
  assert.match(modal, /:disabled="!dedupKeepSelectable\(group, item\)"/, '受保护项禁止被选成非保留项，其余单选必须禁用')
  assert.ok(modal.includes('dedupRemoveCandidates(group, keepUid(group))'), '移除集合必须排除受保护项')
  assert.match(modal, /<span v-if="group\.protectedOnly" class="dedup-tag is-protected">受保护，仅展示<\/span>/, '整组受保护时只展示')
  assert.ok(modal.includes('我确认把库内原文件移入系统废纸篓（⌘Z 可撤回）'), '含库内原文件必须二次确认')
  assert.ok(modal.includes('AI 整理重复意思') && modal.includes('dedupCanAskAI('), 'AI 同义整理必须显式点击且受配置门禁')
  assert.ok(modal.includes('一键去重（安全项'), '必须提供一键去重（安全项）入口')
  assert.ok(modal.includes('dedupSpaceText(scan.removableCount, scan.removableBytes)'), '扫描汇总必须使用诚实空间文案')
  assert.ok(modal.includes('assetryClient.scanDuplicates()'), '打开时经 IPC 执行两阶段扫描')
  assert.ok(modal.includes('assetryClient.previewDuplicateMerge('), '选择保留项后先离线预览合并结果，不写库')
  assert.ok(modal.includes('assetryClient.mergeDuplicateGroup(') && modal.includes('assetryClient.batchMergeSafeDuplicates()'))
})

test('诚实空间文案：逻辑大小与同卷 APFS 克隆文件共享磁盘块的说明齐全', () => {
  assert.equal(DEDUP_APFS_HINT, '同卷 APFS 克隆文件共享磁盘块，实际释放空间可能小于显示大小')
  const text = dedupSpaceText(3, 4096)
  assert.equal(text, `预计移除 3 个副本文件（逻辑大小 ${formatBytes(4096)}；${DEDUP_APFS_HINT}）`)
  assert.ok(text.includes('逻辑大小') && text.includes('APFS'), '空间文案必须同时给逻辑大小与 APFS 说明')
  assert.equal(dedupSpaceText(0, 0), `预计移除 0 个副本文件（逻辑大小 0 B；${DEDUP_APFS_HINT}）`)
})

test('保留项切换：默认取后端推荐，受保护项锁死唯一可保留项', () => {
  const plain = group()
  assert.equal(dedupDefaultKeepUid(plain), 'uid-1')
  assert.equal(dedupKeepSelectable(plain, plain.items[0]), true)
  assert.equal(dedupKeepSelectable(plain, plain.items[1]), true)
  assert.deepEqual(dedupRemoveCandidates(plain, 'uid-1').map((it) => it.uid), ['uid-2'], '切到第一项保留时移除另一项')
  assert.deepEqual(dedupRemoveCandidates(plain, 'uid-2').map((it) => it.uid), ['uid-1'], '切到第二项保留时移除第一项')
  assert.equal(dedupNeedsInPlaceConfirm(plain, 'uid-1'), true)

  const locked = group({
    items: [item({ uid: 'uid-1' }), item({ id: 'a-2', uid: 'uid-2', protected: true, protectedReason: '资产树精选在用', treePinned: true, needsInPlaceConfirm: false })],
    recommendedKeepUid: 'uid-2', keepLockedUid: 'uid-2',
  })
  assert.equal(dedupDefaultKeepUid(locked), 'uid-2', '有受保护项时默认保留项必须是它')
  assert.equal(dedupKeepSelectable(locked, locked.items[1]), true, '受保护项仍可作为保留项')
  assert.equal(dedupKeepSelectable(locked, locked.items[0]), false, '受保护项存在时其他单选项必须禁用')
  assert.deepEqual(dedupRemoveCandidates(locked, 'uid-2').map((it) => it.uid), ['uid-1'], '受保护项绝不出现在移除集合里')
  assert.equal(dedupProtectedLabel(locked.items[1]), '资产树精选在用')
  assert.equal(dedupProtectedLabel(locked.items[0]), '')
  assert.match(dedupGroupSummary(locked), /含受保护项，仅能保留它/)

  const keepOnly = group({ items: [item({ uid: 'uid-1', protected: true, protectedReason: '只读挂载' }), item({ id: 'a-2', uid: 'uid-2', protected: true, protectedReason: '只读挂载' })], protectedOnly: true, removableCount: 0, removableBytes: 0 })
  assert.deepEqual(dedupRemoveCandidates(keepOnly, 'uid-1'), [], '整组受保护时没有任何可移除副本')
  assert.equal(dedupKeepSelectable(keepOnly, keepOnly.items[0]), false, '整组受保护时不给任何保留切换')
  assert.match(dedupGroupSummary(keepOnly), /受保护，仅展示/)
})

test('扫描汇总：0 组不打扰，全受保护标注仅展示，其余给诚实空间文案', () => {
  const empty: DuplicateScanDTO = { groups: [], groupCount: 0, removableCount: 0, removableBytes: 0, safeGroupCount: 0, scanned: 0, hashed: 0, skipped: 0, canScan: true }
  assert.equal(dedupScanSummary(empty), '没有发现字节完全相同的重复文件')
  assert.equal(dedupScanSummary(null), '')

  const protectedOnly: DuplicateScanDTO = { ...empty, groups: [group({ protectedOnly: true, removableCount: 0 })], groupCount: 1, scanned: 3, hashed: 1, skipped: 2 }
  assert.equal(dedupScanSummary(protectedOnly), '1 组 · 可移除 0 个副本（全部受保护，仅展示）')

  const safe: DuplicateScanDTO = { ...empty, groups: [group()], groupCount: 2, removableCount: 3, removableBytes: 6144, safeGroupCount: 2 }
  const text = dedupScanSummary(safe)
  assert.match(text, /2 组 · 可移除 3 个副本 · 预计移除 3 个副本文件/)
  assert.ok(text.includes(DEDUP_APFS_HINT))
})

test('AI 同义整理：未配置模型时不渲染入口，配置后才可显式点击', () => {
  assert.equal(dedupAIConfigured(null), false)
  assert.equal(dedupAIConfigured({ summarize: { enabled: false, provider_id: 'p1', model: 'm1' } }), false)
  assert.equal(dedupAIConfigured({ summarize: { enabled: true, provider_id: 'p1', model: '' } }), false)
  assert.equal(dedupAIConfigured({ summarize: { enabled: true, provider_id: 'p1', model: 'm1' } }), true)
  assert.equal(dedupCanAskAI(false, true), false, '未配置模型时零请求')
  assert.equal(dedupCanAskAI(true, false), false, '备注无差异时无需整理')
  assert.equal(dedupCanAskAI(true, true), true)
})

test('AI 结果预览 diff：保留一致行、标出新增差异行', () => {
  const lines = dedupDiffLines('主色暖灰。\n导出 2x。', '主色暖灰。\n导出 2x。\n导出 3 个尺寸。')
  assert.deepEqual(lines.map((l) => l.kind), ['kept', 'kept', 'added'])
  assert.equal(lines[2].text, '导出 3 个尺寸。')
})

test('入库查重提醒链路：Go 侧批次完成后才异步统计，不打断拖入', () => {
  const ingest = readFileSync(new URL('../../internal/ui/ingest.go', import.meta.url), 'utf8')
  assert.ok(ingest.includes('func (a *AppController) notifyDuplicatesFound(submittedIDs []string)'), '批次完成回调内异步查重')
  assert.match(ingest, /a\.notifyDuplicatesFound\(submittedIDs\)/, '统计必须在整批提交完成后才发')
  assert.match(ingest, /a\.emitVueEvent\(vueDuplicatesFoundEvent, map\[string\]string\{"count": fmt\.Sprintf\("%d", count\)\}\)/, '发现与库内同 sha256 项时发出事件')
  assert.match(ingest, /if count := a\.store\.CountIngestDuplicates\(submittedIDs\); count > 0 \{/, '只在确有重复时提醒')
  const app = readFileSync(new URL('../../internal/ui/app.go', import.meta.url), 'utf8')
  assert.ok(app.includes('"assetry:duplicates-found"'), '必须注册 assetry:duplicates-found 事件')
  const client = read('api/client.ts')
  assert.ok(client.includes('onDuplicatesFound'), '前端必须订阅查重事件')
  assert.ok(client.includes("'ScanDuplicates'") && client.includes("'PreviewDuplicateMerge'") && client.includes("'MergeDuplicateGroup'") && client.includes("'BatchMergeSafeDuplicates'") && client.includes("'AIMergeDuplicateNotes'") && client.includes("'DuplicatesBadge'"))
})
