// 030 规格守卫：侧栏瘦身、「截屏」独立栏轻量抽屉、过期清理说明与截屏拖入「全部」。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { INTERNAL_DROP_LIBRARY_EVENT, LIBRARY_DROP_SELECTOR, closestLibraryDropTarget, setDropHighlight } from '../../frontend/src/composables/useItemDragOut.ts'
import { cleanupSkipNote, formatCleanupRuleLabel, screenshotCutoffMs } from '../../frontend/src/utils/screenshotCleanup.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

test('截屏时间档位按本机日历折算 created_at 下界', () => {
  const noon = new Date(2026, 4, 13, 15, 30, 0) // 2026-05-13 周三 15:30 本地时间
  assert.equal(screenshotCutoffMs('all', noon), 0)
  assert.equal(new Date(screenshotCutoffMs('today', noon)).getTime(), new Date(2026, 4, 13, 0, 0, 0, 0).getTime())
  const weekStart = new Date(screenshotCutoffMs('week', noon))
  assert.equal(weekStart.getDay(), 1, '本周起点必须是周一')
  assert.equal(weekStart.getHours(), 0)
  assert.equal(weekStart.getDate(), 11)
  // 周日属于上一周的最后一天，起点仍回落到周一
  const sunday = new Date(2026, 4, 17, 9, 0, 0)
  assert.equal(new Date(screenshotCutoffMs('week', sunday)).getDate(), 11)
})

test('过期清理跳过说明与后端 Skipped 计数一致，0 时不显示', () => {
  assert.equal(cleanupSkipNote(0), '')
  assert.equal(cleanupSkipNote(3), '已跳过 3 项已标记/被引用的截屏')
})

test('清理周期标签按时长自动折算（周/月/季度/年）且弹窗不含可选名称输入框', () => {
  assert.equal(formatCleanupRuleLabel(7, 'day'), '1 周前')
  assert.equal(formatCleanupRuleLabel(14, 'day'), '2 周前')
  assert.equal(formatCleanupRuleLabel(30, 'day'), '1 个月前')
  assert.equal(formatCleanupRuleLabel(60, 'day'), '2 个月前')
  assert.equal(formatCleanupRuleLabel(90, 'day'), '1 季度前')
  assert.equal(formatCleanupRuleLabel(360, 'day'), '1 年前')
  assert.equal(formatCleanupRuleLabel(365, 'day'), '1 年前')
  assert.equal(formatCleanupRuleLabel(730, 'day'), '2 年前')
  assert.equal(formatCleanupRuleLabel(5, 'day'), '5 天前')
  assert.equal(formatCleanupRuleLabel(3, 'month'), '1 季度前')
  assert.equal(formatCleanupRuleLabel(6, 'month'), '6 个月前')
  assert.equal(formatCleanupRuleLabel(12, 'month'), '1 年前')
  assert.equal(formatCleanupRuleLabel(24, 'month'), '2 年前')

  const dlg = read('components/TagAndRuleDialogs.vue')
  assert.ok(!dlg.includes('名称（可选）'), '清理周期弹窗不应再展示「名称（可选）」输入框')
  assert.ok(!dlg.includes('新建清理档位') && !dlg.includes('编辑清理档位'), '弹窗标题不应再使用「档位」措辞')
  assert.ok(dlg.includes("'编辑清理周期' : '清理周期'"), '弹窗标题应使用「清理周期 / 编辑清理周期」')
  assert.ok(dlg.includes('formatCleanupRuleLabel('), '弹窗须复用 formatCleanupRuleLabel 自动生成周期名称')
})

test('拖拽投放：只认「资产库」图标作为截屏投放目标，并共用 is-drop-target 高亮', () => {
  assert.equal(INTERNAL_DROP_LIBRARY_EVENT, 'assetry:drop-items-to-library')
  assert.equal(LIBRARY_DROP_SELECTOR, '[data-drop-screenshots-library]')
  const railButton = { closest: (sel: string) => (sel === LIBRARY_DROP_SELECTOR ? railButton : null) }
  const card = { closest: () => null }
  assert.equal(closestLibraryDropTarget([card, railButton]), railButton)
  assert.equal(closestLibraryDropTarget([card, null, undefined]), null)

  const classes = new Set<string>()
  const el = { classList: { toggle: (name: string, on: boolean) => (on ? classes.add(name) : classes.delete(name)) } }
  setDropHighlight(el as unknown as Element, true)
  assert.deepEqual([...classes], ['is-drop-target'])
  setDropHighlight(el as unknown as Element, false)
  assert.deepEqual([...classes], [])
  assert.doesNotThrow(() => setDropHighlight(null, true))
})

test('PrimaryRail：截屏入口位于收藏与扩展之间，资产库图标承载投放高亮', () => {
  const rail = read('components/PrimaryRail.vue')
  assert.match(rail, /export type RailSection = 'library' \| 'collections' \| 'screenshots' \| 'extensions'/)
  const order = ['aria-label="资产库"', 'aria-label="收藏夹"', 'aria-label="截屏"', 'aria-label="扩展"'].map((s) => rail.indexOf(s))
  assert.ok(order.every((i) => i > 0), '主级 Rail 必须包含四个入口')
  assert.deepEqual([...order].sort((a, b) => a - b), order, '截屏必须位于收藏下方、扩展上方')
  assert.ok(rail.includes('data-tooltip="截屏"'), '截屏入口须带 data-tooltip')
  assert.match(rail, /<IconSvg name="camera" :size="16" \/>/, '截屏入口应使用 kubai-line 相机图标')
  assert.ok(rail.includes('data-drop-screenshots-library'), '「资产库」图标必须声明截屏投放目标')
  assert.match(rail, /\.rail-btn\.is-drop-target \{[^}]*var\(--ds-accent\)/, 'dragover 必须有明确高亮态')
})

test('SidebarNav：隐藏内置目录，截屏区渲染三档时间筛选与清理入口', () => {
  const sidebar = read('components/SidebarNav.vue')
  assert.match(sidebar, /const visibleMounts = computed\(\(\) => props\.mounts\.filter\(\(m\) => m\.kind !== 'system_collections' && !m\.hidden\)\)/)
  assert.ok(!sidebar.includes("m.kind === 'system_inbox' ? 'inbox'"), '内置「全部」不再渲染为文件夹行')
  assert.match(sidebar, /activeSection === 'screenshots'/)
  for (const label of ['全部截屏', '今天', '本周']) assert.ok(sidebar.includes(label), `截屏抽屉缺少 ${label}`)
  assert.match(sidebar, /v-if="!libraryReadOnly"[^>]*aria-label="清理"/, '只读库不渲染清理入口')
  assert.match(sidebar, /emit\('select-screenshot-range'/, '时间档位必须回传筛选档位')
  assert.match(sidebar, /emit\('open-screenshot-cleanup'/, '清理入口必须打开确认弹窗')
  assert.match(sidebar, /emit\('toggle-cleanup-rule-dot'/, '每个清理档位左侧需有可选择小圆点')
  assert.match(sidebar, /emit\('select-cleanup-rule'/, '点击清理档位标签筛选对应截屏')
  assert.match(sidebar, /emit\('open-create-cleanup-rule'/, '清理区需有 + 新建自定义档位')
  assert.match(sidebar, /const panelTitle = computed\(\(\) => \(\{ library: '资产库', collections: '收藏夹', screenshots: '截屏', extensions: '扩展' \}/)
})

test('ScreenshotCleanupModal：独立 dialog、自定义档位 cutoffMs 与跳过说明', () => {
  const modal = read('components/ScreenshotCleanupModal.vue')
  assert.match(modal, /<dialog[^>]*class="assetry-dialog screenshot-cleanup"/)
  assert.ok(modal.includes('aria-label="关闭" data-tooltip="关闭"'), '独立模态保留 × 关闭按钮')
  assert.match(modal, /cleanupRuleCutoffMs\(r\)/, '清理阈值需支持自定义天数/月数')
  assert.match(modal, /\{\{ skipNote \}\}/, '预览摘要必须如实写明已跳过的项数')
  assert.ok(modal.includes('cleanupSkipNote(preview.value?.skipped ?? 0)'), '跳过说明应复用纯函数')
  assert.match(modal, /previewExpiredScreenshots\(monthsHint, cutoff\)/, '打开时先预览待清理张数与大小')
  assert.match(modal, /cleanupExpiredScreenshots\(monthsHint, cutoff\)/, '确认后经既有废纸篓路径清理')
  assert.match(modal, /emit\('changed'\)/, '清理完成必须通知上层刷新')
})

test('GalleryView 与 App：仅截屏视图允许拖到「资产库」图标，且只迁移截屏条目', () => {
  const gallery = read('components/GalleryView.vue')
  assert.ok(gallery.includes('allowLibraryDrop: () => props.dropToLibrary'), '画廊仅在截屏视图开放资产库投放')
  assert.ok(gallery.includes('dropToLibrary?: boolean'), '画廊须接收截屏投放开关')
  const app = read('App.vue')
  assert.ok(app.includes(':drop-to-library="screenshotStage"'), '截屏视图需打开画廊投放开关')
  assert.match(app, /const screenshotStage = computed\(\(\) => activeScope\.value === 'mount' && activeMount\.value\?\.kind === 'system_screenshots'\)/)
  assert.ok(app.includes('INTERNAL_DROP_LIBRARY_EVENT'), 'App 必须接入截屏投放到资产库事件')
  assert.match(app, /ids\.every\(\(id\) => groupById\.value\.get\(id\)\?\.cover\.mountUid === shotUid\)/, '非截屏来源一律不误触发迁移')
  assert.ok(app.includes('moveScreenshotsToLibrary'), '投放后必须调用后端截屏迁移接口')
  assert.ok(app.includes('@select-screenshot-range="applyScreenshotRange"') && app.includes('@open-screenshot-cleanup="openScreenshotCleanupFromRail"'))
  assert.ok(app.includes('<ScreenshotCleanupModal'), '清理模态必须由 App 挂载')
  assert.ok(app.includes('screenshotCleanupOpen.value'), '清理模态打开时必须抑制插件槽')
})

test('面向用户的「收件箱」文案已统一为「全部」', () => {
  for (const rel of ['components/ModalDialogs.vue', 'components/MountDialogs.vue', 'components/SettingsModal.vue', 'components/SidebarNav.vue', 'components/PrimaryRail.vue', 'App.vue']) {
    assert.ok(!read(rel).includes('收件箱'), `${rel} 不应残留「收件箱」文案`)
  }
  assert.ok(!read('components/MountDialogs.vue').includes('默认收件箱'))
  assert.ok(read('components/MountDialogs.vue').includes('保留内容在「全部」中'))
})