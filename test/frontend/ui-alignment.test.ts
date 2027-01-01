// 020 UI 对齐与卡面可视化回归：整数卡宽/列数迟滞、按钮居中、侧栏数字槽、图标去重影、文案收口。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { columnCountForWidthStable, layoutGallery, COLUMN_HYSTERESIS_PX } from '../../frontend/src/utils/gridLayout.ts'
import { peaksFromSamples, clearAudioPeaksCache } from '../../frontend/src/utils/waveform.ts'
import {
  buildPlatformNavOptions,
  isEpubExt,
  isFontExt,
  kindPlaceholderIcon,
  normalizeCollectionPlatforms,
  normalizePlatformHostInput,
  parseTagInput,
  writableAssetMounts,
} from '../../frontend/src/utils/format.ts'
import { KUBAI_ICONS } from '../../frontend/src/icons/data.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')
const readRepo = (rel: string) => readFileSync(new URL(`../../${rel}`, import.meta.url), 'utf8')

const sample = Array.from({ length: 24 }, (_, i) => ({
  id: `c${i}`, aspectRatio: [0.6, 1, 1.5, 2.2][i % 4], hasMedia: true,
}))

test('瀑布流/等格：任意窗口宽下所有卡宽为同一整数（同行无 ±1px 差）', () => {
  for (let width = 640; width <= 1800; width += 7) {
    for (const mode of ['masonry', 'grid'] as const) {
      const layout = layoutGallery(sample, { mode, viewportWidth: width, density: 0.5, showCardTitles: true })
      const widths = new Set(layout.items.map((it) => it.width))
      assert.equal(widths.size, 1, `${mode} width=${width} 卡宽应唯一，实际 ${[...widths].join(',')}`)
      for (const it of layout.items) {
        assert.ok(Number.isInteger(it.width) && Number.isInteger(it.x) && Number.isInteger(it.y), `${mode} width=${width} 坐标应为整数`)
      }
    }
  }
})

test('等高（justified）：行高整数一致、非末行累计取整精确铺满', () => {
  for (let width = 640; width <= 1600; width += 37) {
    const layout = layoutGallery(sample, { mode: 'justified', viewportWidth: width, density: 0.5, showCardTitles: true })
    const rows = new Map<number, typeof layout.items>()
    for (const it of layout.items) {
      assert.ok(Number.isInteger(it.width) && Number.isInteger(it.height), '卡宽高应为整数')
      if (!rows.has(it.y)) rows.set(it.y, [])
      rows.get(it.y)!.push(it)
    }
    const ys = [...rows.keys()]
    for (const [index, y] of ys.entries()) {
      const row = rows.get(y)!
      assert.equal(new Set(row.map((it) => it.height)).size, 1, '同行高度应一致')
      if (index < ys.length - 1 && row.length > 1) {
        const last = row[row.length - 1]
        assert.equal(last.x + last.width, width - 16, '非末行应精确铺满到右内边距')
      }
    }
  }
})

test('图片焦点：三种画廊的边距、卡间距和标题开关均按实际位置校验', () => {
  for (const mode of ['masonry', 'grid', 'justified'] as const) {
    const options = { mode, viewportWidth: 900, density: 0.5 }
    const withTitles = layoutGallery(sample, { ...options, showCardTitles: true }).items
    const hidden = layoutGallery(sample, { ...options, showCardTitles: false }).items
    const [first, second] = withTitles
    assert.equal(first.x, 16)
    assert.equal(second.x - first.x - first.width, 6)
    const below = withTitles.find(item => item.x === first.x && item.y > first.y)!
    assert.equal(below.y - first.y - first.height, 6)
    assert.equal(first.height - hidden[0].height, 48)
    assert.equal(first.width, hidden[0].width)
  }
  const gallery = read('components/GalleryView.vue')
  assert.match(gallery, /\.card-media \{[^}]*border-radius: var\(--ds-radius-lg\)/)
  assert.doesNotMatch(gallery, /class="card-foot"|class="card-body"/)
  assert.match(gallery, /\.asset-card\.is-selected \.card-media \{[^}]*outline: 2px solid var\(--ds-accent\);[^}]*outline-offset: 2px;/)
  assert.match(gallery, /selectedIds.size > 1 && selectedIds.has\(item.id\)/)
  assert.match(gallery, /\.asset-card\.is-selected \.card-title \{[^}]*color: var\(--ds-accent-foreground\)/)
})

test('卡片大小滑块：等比缩放保持宽高比并触发自适应列数/行高重排', () => {
  const smallM = layoutGallery(sample, { mode: 'masonry', viewportWidth: 1200, density: 0.5, cardSize: 0, showCardTitles: false })
  const baseM = layoutGallery(sample, { mode: 'masonry', viewportWidth: 1200, density: 0.5, cardSize: 0.5, showCardTitles: false })
  const largeM = layoutGallery(sample, { mode: 'masonry', viewportWidth: 1200, density: 0.5, cardSize: 1, showCardTitles: false })
  assert.ok(smallM.columnCount > baseM.columnCount && baseM.columnCount > largeM.columnCount, '缩小增加列数、放大减少列数')
  assert.ok(smallM.items[0].width < baseM.items[0].width && baseM.items[0].width < largeM.items[0].width)
  for (const layout of [smallM, baseM, largeM]) {
    for (const pos of layout.items) {
      const actualRatio = pos.width / pos.height
      assert.ok(Math.abs(actualRatio - pos.item.aspectRatio) < 0.05, `瀑布流缩放须保持原始宽高比（期望 ${pos.item.aspectRatio}，实际 ${actualRatio.toFixed(3)}）`)
    }
  }
  const smallJ = layoutGallery(sample, { mode: 'justified', viewportWidth: 1200, density: 0.5, cardSize: 0, showCardTitles: false })
  const baseJ = layoutGallery(sample, { mode: 'justified', viewportWidth: 1200, density: 0.5, cardSize: 0.5, showCardTitles: false })
  const largeJ = layoutGallery(sample, { mode: 'justified', viewportWidth: 1200, density: 0.5, cardSize: 1, showCardTitles: false })
  assert.ok(smallJ.items[0].height < baseJ.items[0].height && baseJ.items[0].height < largeJ.items[0].height, '等高视图随卡片大小等比缩放行高')
  const smallL = layoutGallery(sample, { mode: 'list', viewportWidth: 1200, density: 0.5, cardSize: 0, showCardTitles: false })
  const largeL = layoutGallery(sample, { mode: 'list', viewportWidth: 1200, density: 0.5, cardSize: 1, showCardTitles: false })
  assert.ok(smallL.items[0].height < largeL.items[0].height, '列表视图随卡片大小调整行高')
})

test('列数迟滞：临界带内保持旧列数，越带才增减', () => {
  // density 0.5 → target 216；3→4 列临界 usable = 4*216-6 = 858（viewport = 890）。
  const at = (viewport: number, prev: number) => columnCountForWidthStable(viewport, 0.5, prev)
  assert.equal(at(890, 3), 3, '刚越界 0px 应保持 3 列（迟滞带内）')
  assert.equal(at(890 + COLUMN_HYSTERESIS_PX - 1, 3), 3, '带内保持')
  assert.equal(at(890 + COLUMN_HYSTERESIS_PX, 3), 4, '越过迟滞带增至 4 列')
  assert.equal(at(890 - COLUMN_HYSTERESIS_PX + 1, 4), 4, '回落带内保持 4 列')
  assert.equal(at(890 - COLUMN_HYSTERESIS_PX - 1, 4), 3, '跌破迟滞带减至 3 列')
  assert.equal(columnCountForWidthStable(890, 0.5, 0), 4, '无上一帧时直通原始列数')
})

test('波形峰值：真实样本归一化、静音保底、空输入为空', () => {
  const samples = new Float32Array(1000)
  samples[100] = 0.5
  samples[900] = -1
  const peaks = peaksFromSamples(samples, 10)
  assert.equal(peaks.length, 10)
  assert.ok(peaks[9] === 1, '最强桶应归一化为 1')
  assert.ok(peaks[1] > 0.08 && peaks[1] < 1, '次强桶按真实比例')
  assert.ok(peaks.every((p) => p >= 0.08 && p <= 1))
  assert.deepEqual(peaksFromSamples(new Float32Array(0), 10), [])
  assert.ok(peaksFromSamples(new Float32Array(100), 5).every((p) => p === 0.08), '全静音保底细线')
  clearAudioPeaksCache()
})

test('格式识别：字体/EPUB 扩展与分类图标映射', () => {
  assert.ok(isFontExt('.TTF') && isFontExt('woff2') && !isFontExt('.pdf'))
  assert.ok(isEpubExt('epub') && !isEpubExt('.zip'))
  assert.equal(kindPlaceholderIcon('doc', '.xlsx'), 'sheet')
  assert.equal(kindPlaceholderIcon('doc', '.pptx'), 'slides')
  assert.equal(kindPlaceholderIcon('doc', '.epub'), 'book')
  assert.equal(kindPlaceholderIcon('doc', '.docx'), 'doc')
  assert.equal(kindPlaceholderIcon('pdf', '.pdf'), 'pdf')
  assert.equal(kindPlaceholderIcon('other', '.glb'), 'model')
})

test('按钮全局居中：裸 button 默认 inline-flex 居中且行高 1', () => {
  const css = read('styles/ds/components.css')
  assert.match(css, /button \{ display: inline-flex; align-items: center; justify-content: center; line-height: 1;/)
})

test('双层侧栏（主级 Rail + 次一级卡片面板）与待整理功能已移除', () => {
  const rail = read('components/PrimaryRail.vue')
  assert.ok(rail.includes('class="primary-rail"') && rail.includes('rail-brand') && rail.includes('rail-divider'), '主级 Rail 应包含品牌标识与分隔线')
  assert.match(rail, /\.rail-btn\.is-active \{[^}]*background: var\(--ds-background-primary\);/, '主级选中项应呈现白色浮起圆角块')
  assert.ok(rail.includes('name="library"') && rail.includes('name="settings"'), '主级 Rail 应包含资产库与底部设置按钮')

  const vue = read('components/SidebarNav.vue')
  assert.ok(!vue.includes('待整理') && !vue.includes("scope === 'triage'"), '侧栏应已彻底移除待整理入口')
  assert.ok(!vue.includes("select-scope', 'assets'"), '资产库次级抽屉不应再保留与默认主页重复的「资产」项')
  assert.match(vue, /\.panel-head \{[^}]*border-bottom: var\(--ds-border-width\) solid var\(--ds-border-subtle\);/, '次级面板应具备带底部分割线的固定标题栏')
  assert.match(vue, /\.row-count \{[^}]*font-variant-numeric: tabular-nums;/, '次级行右侧计数应等宽竖向对齐')
  assert.ok(!vue.includes('head-menu') && !vue.includes("select-scope', 'collections'"), '资产库次级面板不应包含重复的 ... 菜单和收藏夹行')
  assert.ok(!vue.includes('nav-add-row') && !vue.includes('智能视图') && !vue.includes('tree-toggle') && vue.includes('class="section-add-btn"') && vue.includes('aria-label="添加文件夹"') && vue.includes('aria-label="平台与收藏导入"') && vue.includes('aria-label="导出 Markdown"'), '次级面板应只保留头部极简图标入口并移除智能视图与文件夹 > 折叠箭头')
  assert.match(vue, /\.row-label \{[^}]*font-family: "PingFang SC"/, '中文标签用 CJK 字体栈防装饰字体度量漂移')

  const toolbar = read('components/TopToolbar.vue')
  assert.match(toolbar, /\.topbar \{[^}]*--traffic-inset: 141px;[^}]*padding: 0 var\(--ds-space-lg\) 0 var\(--traffic-inset\);/, '顶栏须在分离的 50px 右侧保留 91px 红绿灯避让区')
  assert.ok(toolbar.includes('class="kind-trigger"') && toolbar.includes('name="kind-drawer"') && !toolbar.includes('kind-select-wrap select'), '全部类型应为平滑下滑自定义抽屉菜单而非原生错位 select')
  assert.ok(toolbar.includes('class="icon-btn sidebar-toggle"'), '顶栏应保留次级侧栏切换按钮')
  assert.ok(toolbar.includes('class="sidebar-toggle-glyph"') && toolbar.includes('<h1>AsseTry</h1>'), '顶栏应使用 Pond 风格侧栏切换图标并展示 AsseTry 品牌名')
  assert.ok(!toolbar.includes('class="history-nav"') && !toolbar.includes('arrow-left') && !toolbar.includes('arrow-right'), '顶栏已移除前进后退按钮')
  assert.ok(!toolbar.includes("scope !== 'triage'"), '顶栏应移除待整理分支')

  const railTooltip = read('components/PrimaryRail.vue')
  assert.ok(railTooltip.includes('data-tooltip="资产库"') && railTooltip.includes('data-tooltip="AsseTry"') && !railTooltip.includes('⌘,'), '主级 Rail 悬浮气泡应仅展示短词（品牌图标为 AsseTry）且不含快捷键')
  assert.ok(!toolbar.includes('color-btn') && !toolbar.includes('name="refresh"'), '顶栏不应再包含重复的独立主色筛选与刷新按钮')
  assert.ok(railTooltip.includes('name="refresh" :size="18"') && railTooltip.includes('name="settings" :size="18"') && railTooltip.includes('class="rail-dot"'), '主级 Rail 底部应保留唯一同步刷新按钮（与设置同档 18px/线宽 2 加粗，含通知红点）与设置按钮')
  assert.ok(read('components/IconTooltipHost.vue').includes('ds-icon-tooltip') && read('App.vue').includes('<IconTooltipHost :overlay-active="hasActivePluginSlot" />'), '全仓纯图标悬停提示应走统一无裁切气泡宿主并接入插件槽顶层覆盖层')
  assert.ok(!read('components/AssetTreeStage.vue').includes('<h2 id="asset-tree-title">资产树</h2>'), '资产树内容页不应再展示冗余标题')

  const app = read('App.vue')
  assert.ok(!app.includes('TriageDeckView') && !app.includes('待整理'), 'App.vue 应已移除待整理视图与状态')
  assert.ok(app.includes('<PrimaryRail') && app.includes('<SidebarNav'), 'App.vue 应挂载主级 Rail + 次级 SidebarNav 双层架构')
  assert.match(app, /\.app-shell \{[^}]*--window-rail-width: 58px;[^}]*padding: 0 8px 8px 0;/)
  assert.match(app, /\.app-shell::before \{[^}]*calc\(var\(--window-rail-width\) - 8px\)[^}]*border-radius: 12px;/)
  assert.match(app, /\.island-panes \{[^}]*border-radius: 8px;/)
  assert.ok(read('components/SettingsModal.vue').includes('class="settings-embedded"'), '设置页应直接嵌入主界面而非独立弹窗')
  assert.ok(!app.includes('secondary-bar') && !app.includes('showSecondaryChips') && !app.includes('chip-group'), '内容页顶部不应再渲染格式/标签筛选条')
  assert.match(app, /selectedIds\.size > 1 && !pluginStageActive/, '扩展页打开时应隐藏批量操作条')
  assert.match(app, /viewMode\.value !== 'docs' && !pluginStageActive\.value/, '扩展页打开时应隐藏右侧检查器')
  assert.match(app, /class="plugin-page-stage"[\s\S]*?<\/section>\s*<AssetTreeHome v-else-if=/, '扩展页应与默认视图互斥渲染，禁止在下方漏出其他页面')
  assert.ok(!app.includes('plugin-page-head'), '扩展内容区不应重复渲染次级侧栏标题与返回按钮')
  const settingsSrc = read('components/SettingsModal.vue')
  const settingsBodyRule = settingsSrc.match(/\.settings-body\s*\{[^}]*\}/)?.[0] ?? ''
  assert.ok(!settingsSrc.includes('settings-top') && settingsBodyRule.includes('width: 100%') && !settingsBodyRule.includes('max-width'), '设置内容区应移除重复标题栏/关闭叉号并默认自适应铺满')
  const feedSrc = read('components/CollectionsFeed.vue')
  assert.ok(!feedSrc.includes('feed-tools') && !feedSrc.includes('760px'), '收藏夹内容区应移除重复平台标题栏并默认铺满画布')
  const inspectorSrc = read('components/InspectorPanel.vue')
  assert.ok(!inspectorSrc.includes('inspector-title') && !inspectorSrc.includes('关闭详情'), '右侧检查器顶栏仅保留快捷动作纯图标，移除详情标题与关闭叉号')
  assert.ok(!toolbar.includes('仅看精选') && !toolbar.includes('assets-pill'), '顶栏应移除仅看精选重复入口')
})

test('021：设置导航左对齐成列、搜索框无占位文字且壳体防溢出', () => {
  const settings = read('components/SettingsModal.vue')
  assert.match(settings, /\.settings-nav > button \{[^}]*justify-content: flex-start;/, '设置导航图标须成列左对齐，不得被全局按钮居中带偏')
  const toolbar = read('components/TopToolbar.vue')
  assert.ok(!toolbar.includes(':placeholder='), '搜索框不再显示占位文字')
  assert.match(toolbar, /\.bar-left \{[^}]*flex: 0 1 auto;/, '顶栏左侧按内容占位，不抢占搜索框弹性空间')
  assert.match(toolbar, /\.search-shell \{[^}]*flex: 1 1 160px;[^}]*max-width: 520px;[^}]*overflow: hidden;/, '搜索壳体弹性扩展且防按钮溢出')
  assert.ok(!toolbar.includes('scope-chip'), '搜索栏不再显示范围蓝色小标签（点侧栏分类不新增标签）')
  const ds = read('styles/ds/components.css')
  assert.match(ds, /\.btn \{[^}]*font-family: "PingFang SC"/, '图标+文字按钮统一 CJK 度量栈防文字上偏')
  const settingsCss = read('components/SettingsModal.vue')
  assert.match(settingsCss, /\.profile-avatar \{[^}]*line-height: 1;/, '头像字行高 1 防偏心')
  assert.match(settingsCss, /\.state-chip \{[^}]*height: 20px;[^}]*line-height: 1;/, '状态徽标定高 20px 防框底溢出')
  assert.match(settingsCss, /\.line-entry-row \{[^}]*minmax\(110px, 1fr\)[^}]*auto;/, '入口行列宽收窄防溢出')
  assert.match(settingsCss, /height: 32px;[^}]*line-height: 30px;/, '设置输入框定高且行高贴合防文字与光标错位')
})

test('图标去重影：旧自相交齿轮与待整理图标已移除，新 kubai-line 分类图标齐全', () => {
  const vue = read('components/IconSvg.vue')
  const data = read('icons/data.ts')
  assert.ok(!vue.includes('scale(.92)'), '旧 settings 自相交路径（transform 缩放）应已移除')
  assert.ok(!data.includes('"triage"'), '待整理图标应已移除')
  for (const name of ['library', 'doc', 'sheet', 'slides', 'pdf', 'book', 'play', 'untagged', 'finder', 'view-masonry', 'view-justified']) {
    assert.ok(data.includes(`"${name}"`), `data.ts 应包含 ${name} 图标`)
  }
  assert.ok(!data.includes('NaN'), '生成图标路径不得包含 NaN')
  assert.ok(read('icons/motion.ts').includes("dataset?.motionPaused === 'true'"), '动效引擎应尊重全局暂停开关')
})

test('检查器拖拽上限已提高：指针与键盘均为 560', () => {
  const vue = read('App.vue')
  const layout = read('composables/useLayoutState.ts')
  assert.match(layout, /Math\.min\(maxWidth, Math\.max\(180, next\)\)/, '指针拖拽钳位存在')
  assert.match(layout, /edge === 'left' \? 360 : 560/, '右栏上限 560、左栏 360')
  assert.match(vue, /Math\.min\(560, inspectorWidth \+ 8\)/, '键盘右栏上限 560')
})

test('文案收口：自创词与长注释腔不再出现在界面文案中', () => {
  const banned = ['未打标', '双向血缘', '截屏接管（零 TCC）', 'Pond Inter + 系统中文', '已按比较规则还原', '收为资产 · KEEP', '延后 3 天 · SNOOZE', '概念占位 · 交互资产树']
  const files = [
    'App.vue', 'components/SidebarNav.vue', 'components/PrimaryRail.vue', 'components/InspectorPanel.vue', 'components/SettingsModal.vue',
    'components/AssetTreeStage.vue', 'components/AIActionPanel.vue', 'components/DocsWorkbench.vue',
  ]
  for (const rel of files) {
    const src = read(rel)
    for (const word of banned) assert.ok(!src.includes(word), `${rel} 不应包含「${word}」`)
  }
})

test('全仓纯图标按钮防漏测守卫：必须携带 data-tooltip 且禁叠原生 title', () => {
  const copyMorph = read('components/CopyMorphButton.vue')
  assert.ok(copyMorph.includes(':data-tooltip="iconOnly ?') && copyMorph.includes(':title="iconOnly ? undefined :'), 'CopyMorphButton iconOnly 模式须走 data-tooltip 且屏蔽原生 title')

  const componentFiles = readdirSync(new URL('../../frontend/src/components', import.meta.url))
    .filter((f) => f.endsWith('.vue') && f !== 'CopyMorphButton.vue')
    .map((f) => `components/${f}`)
  const vueFiles = ['App.vue', ...componentFiles]

  let checkedCount = 0
  for (const rel of vueFiles) {
    const src = read(rel)
    const tpl = src.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? ''
    const buttonRe = /<button\b((?:[^>"']|"[^"]*"|'[^']*')*)>([\s\S]*?)<\/button>/g
    for (const m of tpl.matchAll(buttonRe)) {
      const attrs = m[1]
      const inner = m[2]
      if (!inner.includes('<IconSvg')) continue
      const visibleText = inner
        .replace(/<!--[\s\S]*?-->/g, '')
        .replace(/<IconSvg\b[\s\S]*?\/>/g, '')
        .replace(/<span\b[^>]*class="[^"]*\b(?:sr-only|rail-dot)\b[^"]*"[^>]*>[\s\S]*?<\/span>/g, '')
        .replace(/<span\b[^>]*class="[^"]*\brail-dot\b[^"]*"[^>]*\/>/g, '')
        .replace(/<[^>]+>/g, '')
        .trim()
      if (visibleText !== '') continue
      checkedCount++
      assert.match(attrs, /\bdata-tooltip=/, `${rel} 中的纯图标按钮缺少 data-tooltip: <button${attrs}>`)
      assert.doesNotMatch(attrs, /(?:^|\s):?title=/, `${rel} 中的纯图标按钮不应同时挂重叠原生 title: <button${attrs}>`)
    }
  }
  assert.ok(checkedCount >= 25, `应扫描覆盖全仓纯图标按钮，实际扫描 ${checkedCount} 处`)
})

test('Kubai 利落图标防退化守卫：紧凑加号、宿主悬停热区与路径去重', () => {
  const iconVue = read('components/IconSvg.vue')
  assert.ok(iconVue.includes('HOST_SELECTOR') && iconVue.includes('root.closest(HOST_SELECTOR)'), 'IconSvg 动效热区必须扩大至按钮/行/标题宿主')
  assert.ok(iconVue.includes('isHostDisabled()'), '禁用态宿主不得触发悬停动效')

  assert.ok(KUBAI_ICONS.plus.s['2'].includes('M12 5L12 19M5 12L19 12') && !KUBAI_ICONS.plus.s['2'].includes('2.75'), 'plus 图标须保持紧凑 plus-small 比例，防止新建加号过大')
  const entries = Object.entries(KUBAI_ICONS)
  const uniquePaths = new Set(entries.map(([, v]) => v.s['2']))
  assert.ok(uniquePaths.size >= entries.length - 1, `除 doc/file-text 同义别名外禁止图标路径重样，总数=${entries.length} 唯一=${uniquePaths.size}`)
})

test('极简架构与构建防退化守卫：首卡防截断、同级图标竖轴对齐、client 零相对导入与 verify 嵌入校验', () => {
  const feed = read('components/CollectionsFeed.vue')
  assert.match(feed, /const PAD_Y = 16\b/, 'CollectionsFeed 首张卡片须保留 >=16px 顶部安全边距防选中框截断')
  const gallery = read('components/GalleryView.vue')
  assert.match(gallery, /\.gallery-scroller \{[^}]*padding-top: 16px; padding-bottom: 16px;/, 'GalleryView 滚动容器须保留上下 16px 安全内距')
  const docs = read('components/DocsWorkbench.vue')
  assert.match(docs, /\.doc-row \{[^}]*outline-offset: -2px;/, 'DocsWorkbench 紧凑列表行须使用内缩焦点环防边缘截断')

  const sidebar = read('components/SidebarNav.vue')
  const navRowRule = sidebar.match(/\.nav-row\s*\{[^}]*\}/)?.[0] ?? ''
  const rowMainRule = sidebar.match(/\.row-main\s*\{[^}]*\}/)?.[0] ?? ''
  assert.ok(navRowRule.includes('padding: 0 var(--ds-space-sm)') && !rowMainRule.includes('padding'), '侧栏普通行与文件夹行首图标须共线竖向对齐，零额外左偏移')

  const clientSrc = read('api/client.ts')
  const runtimeRelativeImports = [...clientSrc.matchAll(/^\s*import\s+(?!type\b)[\s\S]*?from\s+['"]\.\.?\/[^'"]+['"]/gm)]
  assert.equal(runtimeRelativeImports.length, 0, 'client.ts 严禁引入非 type 相对路径运行时导入以免破坏 node --test 直引')

  const verifySh = readRepo('scripts/verify.sh')
  const feBuildIdx = verifySh.indexOf('pnpm --dir frontend build')
  const embedCheckIdx = verifySh.indexOf('LATEST_FE_JS=')
  assert.ok(feBuildIdx > 0 && embedCheckIdx > feBuildIdx, 'verify.sh 必须在前端构建后重编并校验 bin/assetry 内嵌最新前端产物')
})

test('收藏夹平台归一化、标签切分与可写挂载过滤纯函数', () => {
  assert.equal(normalizePlatformHostInput('https://www.V2EX.com/t/123'), 'v2ex.com')
  assert.equal(normalizePlatformHostInput('invalid host'), '')
  const list = normalizeCollectionPlatforms([
    { id: 'douyin', label: '抖音', hosts: ['douyin.com'], enabled: false, builtin: true },
    { id: 'custom_v2ex', label: 'V2EX', hosts: ['https://www.v2ex.com'], bookmarkUrl: 'v2ex.com/my/topics', enabled: true, builtin: false },
  ])
  assert.equal(list.find((p) => p.id === 'douyin')?.enabled, false)
  const custom = list.find((p) => p.id === 'custom_v2ex')
  assert.deepEqual(custom?.hosts, ['v2ex.com'])
  assert.equal(custom?.bookmarkUrl, 'https://v2ex.com/my/topics')
  const nav = buildPlatformNavOptions(list)
  assert.ok(nav[0].value === '' && nav.some((n) => n.value === 'custom_v2ex') && !nav.some((n) => n.value === 'douyin'))
  assert.deepEqual(parseTagInput('#设计, 灵感，#设计  AI '), ['设计', '灵感', 'AI'])
  assert.equal(writableAssetMounts([
    { uid: '1', name: '收件箱', rootPath: '/a', kind: 'system_inbox', defaultTier: 'source', template: 'general', viewMode: 'gallery', capability: 'read_write', state: 'online', isSystem: true, itemCount: 0 },
    { uid: '2', name: '收藏媒体', rootPath: '/b', kind: 'system_collections', defaultTier: 'source', template: 'general', viewMode: 'gallery', capability: 'read_write', state: 'online', isSystem: true, itemCount: 0 },
    { uid: '3', name: '离线盘', rootPath: '/c', kind: 'user', defaultTier: 'asset', template: 'general', viewMode: 'gallery', capability: 'read_write', state: 'offline', isSystem: false, itemCount: 0 },
  ]).length, 1)
})

test('内置快捷便签板防退化守卫：无重复标题、无内部机器ID、自适应全宽与无重叠原生title', () => {
  const boardHtml = readRepo('internal/plugin/builtin/quicknote/board.html')
  const quicknoteJs = readRepo('internal/plugin/builtin/quicknote/app.js')
  const quicknoteCss = readRepo('internal/plugin/builtin/quicknote/style.css')
  assert.ok(!boardHtml.includes('<h1') && !boardHtml.includes('KV 事务'), '便签板不应重复渲染次级侧栏标题或开发口吻副标题')
  assert.ok(!quicknoteJs.includes("'#' + note.id") && !quicknoteJs.includes('b.title ='), '便签卡片不应暴露内部机器ID或使用原生 title 替代 data-tooltip')
  assert.ok(quicknoteJs.includes('data-tooltip'), '便签纯图标操作应使用 data-tooltip 悬停气泡')
  const boardShellRule = quicknoteCss.match(/\.page-board \.board-shell\s*\{[^}]*\}/)?.[0] ?? ''
  assert.ok(boardShellRule.includes('width: 100%') && !boardShellRule.includes('max-width'), '便签板须全宽自适应铺满画布')
  assert.match(quicknoteCss, /inset 0 1px 0 rgba\(255, 255, 255, 0\.06\)/, '深色模式便签卡须保留极细顶光')
})

test('收起边栏图标的右边线跟随次级抽屉右分隔线，不受字标或插件视图宽度影响', () => {
  const toolbar = read('components/TopToolbar.vue')
  const shell = read('App.vue')
  assert.ok(shell.includes('--window-left-track') && shell.includes('--window-rail-width'))
  assert.ok(toolbar.includes('sidebarOpen && !settingsOpen') && toolbar.includes('class="drawer-nav"'), '抽屉展开时要独立约束导航组')
  assert.ok(!toolbar.includes('class="history-nav"'), '顶栏不再渲染前进后退按钮组')
  const group = toolbar.slice(toolbar.indexOf('class="drawer-nav"'), toolbar.indexOf('ref="mountSegmentsRef"'))
  assert.ok(group.indexOf('<h1>AsseTry</h1>') < group.indexOf('class="icon-btn sidebar-toggle"'), 'AsseTry 应位于左侧，收起边栏按钮位于原前进后退右侧位置')
  const svg = group.match(/<svg class="sidebar-toggle-glyph"[\s\S]*?<\/svg>/)?.[0] ?? ''
  assert.ok(svg, '收起边栏按钮须渲染 Pond 风格 SVG')
  assert.ok(svg.includes('viewBox="0 0 18 18"') && svg.includes('width="18"') && svg.includes('height="18"'), '须保持 Pond 18x18 比例')
  const rectX = Number(svg.match(/<rect[^>]*\sx="([\d.]+)"/)?.[1])
  const rectW = Number(svg.match(/<rect[^>]*\swidth="([\d.]+)"/)?.[1])
  const strokeW = Number(svg.match(/<rect[^>]*\sstroke-width="([\d.]+)"/)?.[1])
  const expectedOffset = (rectX + rectW + strokeW / 2 - 9)
  const offset = Number(toolbar.match(/--toggle-right-edge-offset:\s*([\d.]+)px/)?.[1])
  assert.ok(Math.abs(offset - expectedOffset) < 0.01, `偏移须取 SVG 外框右边线含描边半宽的实际位置（期望 ${expectedOffset}px，实际 ${offset}px）`)
  assert.ok(toolbar.includes('5.75') && toolbar.includes('7.5'), '收起边栏竖线须在 Pond 展开(5.75)与收起(7.5)两端点间动画切换')
  assert.match(toolbar, /@media \(resolution < 2dppx\) \{ \.drawer-nav\.is-docked \{ --drawer-border: 1px;/, '普通屏的半像素边框会绘制成 1px')
  const dock = toolbar.match(/\.drawer-nav\.is-docked \{([^}]+)\}/)?.[1] ?? ''
  assert.ok(dock.includes('--drawer-border: var(--ds-border-width)') &&
    dock.includes('--drawer-edge: calc(var(--window-rail-width) + var(--window-left-track) + var(--drawer-border) / 2)') &&
    dock.includes('width: calc(var(--drawer-edge) - var(--traffic-inset) + var(--ds-size-xs) / 2 - var(--toggle-right-edge-offset))'),
  '导航组末端必须由两栏宽度和按钮右侧透明边距共同确定')
  assert.match(toolbar, /\.drawer-nav\.is-docked \.sidebar-toggle \{[^}]*margin-left: auto/, '收起边栏按钮靠右，字标宽度不影响右边线对齐')
  assert.match(toolbar, /\.drawer-nav\.is-docked \.sidebar-toggle \{[^}]*transform-origin: calc\(50% \+ var\(--toggle-right-edge-offset/, '按压缩放也须固定右边线')
})

test('目录层级用引导线和文字明度区分，树的翻页按钮避开编排控件', () => {
  const side = read('components/SidebarNav.vue')
  assert.ok(side.includes('SidebarTreeBranch') && side.includes('--directory-child') && side.includes('--directory-leaf'), '目录树须使用递归分支组件并定义层级明度令牌')
  const branch = read('components/SidebarTreeBranch.vue')
  assert.ok(branch.includes('<SidebarTreeBranch') && !branch.includes('maxTreeDepth'), '目录分支须由递归组件渲染且不设固定层数上限')
  assert.ok(branch.includes('.sub-row.is-third') && branch.includes('.subtree.is-compact') && branch.includes('.sub-row::after'), '递归组件须提供深层文字明度、紧凑缩进与连续弯线')
  // scoped CSS 不跨子组件边界：递归分支的行、标签、计数样式必须在 SidebarTreeBranch.vue 内自包含声明（原生实测曾因此挤压计数）
  const branchRowRule = branch.match(/\.row-label\s*\{([^}]+)\}/)?.[1] ?? ''
  const branchCountRule = branch.match(/\.row-count\s*\{([^}]+)\}/)?.[1] ?? ''
  assert.ok(branchRowRule.includes('flex: 1') && branchRowRule.includes('text-overflow: ellipsis'), '递归子组件必须自包含 .row-label flex:1 防计数贴死目录名')
  assert.ok(branchCountRule.includes('margin-left: auto') && branchCountRule.includes('min-width: 20px'), '递归子组件必须自包含 .row-count margin-left:auto 保持计数靠右对齐')
  assert.ok(side.includes('--directory-child') && side.includes('--directory-leaf'), '子目录和末级目录应分别定义文字颜色')
  assert.ok(read('components/AssetTreeCanvas.vue').includes('var(--tree-page-offset'), '翻页按钮须给右上工具组留出位置')
  assert.ok(read('components/AssetTreeHome.vue').includes('--tree-page-offset:'), '主页提供工具组避让高度')
})
