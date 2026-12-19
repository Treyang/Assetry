// 020 UI 对齐与卡面可视化回归：整数卡宽/列数迟滞、按钮居中、侧栏数字槽、图标去重影、文案收口。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { columnCountForWidthStable, layoutGallery, COLUMN_HYSTERESIS_PX } from '../../frontend/src/utils/gridLayout.ts'
import { peaksFromSamples, clearAudioPeaksCache } from '../../frontend/src/utils/waveform.ts'
import { isEpubExt, isFontExt, kindPlaceholderIcon } from '../../frontend/src/utils/format.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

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
        assert.equal(last.x + last.width, width - 20, '非末行应精确铺满到右内边距')
      }
    }
  }
})

test('列数迟滞：临界带内保持旧列数，越带才增减', () => {
  // density 0.5 → target 216；3→4 列临界 usable = 4*216-16 = 848（viewport = 888）。
  const at = (viewport: number, prev: number) => columnCountForWidthStable(viewport, 0.5, prev)
  assert.equal(at(888, 3), 3, '刚越界 0px 应保持 3 列（迟滞带内）')
  assert.equal(at(888 + COLUMN_HYSTERESIS_PX - 1, 3), 3, '带内保持')
  assert.equal(at(888 + COLUMN_HYSTERESIS_PX, 3), 4, '越过迟滞带增至 4 列')
  assert.equal(at(888 - COLUMN_HYSTERESIS_PX + 1, 4), 4, '回落带内保持 4 列')
  assert.equal(at(888 - COLUMN_HYSTERESIS_PX - 1, 4), 3, '跌破迟滞带减至 3 列')
  assert.equal(columnCountForWidthStable(888, 0.5, 0), 4, '无上一帧时直通原始列数')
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

test('侧栏主层级与尾部整洁：无边缘数字与插件名尾缀、主层级可折叠无箭头且字号大于子项、+ 号置于文件夹右侧', () => {
  const vue = read('components/SidebarNav.vue')
  assert.match(vue, /\.section-head \{[^}]*height: var\(--ds-size-sm\);/)
  assert.match(vue, /\.section-toggle \{[^}]*font-size: 16px;[^}]*font-weight: var\(--ds-weight-semibold\);/, '分类主层级字号应大于 14px 子项以明确主次')
  assert.ok(!vue.includes('{{ counts.assets }}') && !vue.includes('triage-badge') && !vue.includes('{{ mount.itemCount }}'), '侧栏不再显示边缘数字')
  assert.ok(!vue.includes('{{ entry.pluginName }}'), '扩展子项右侧不再显示插件名尾缀')
  assert.ok(!vue.includes('add-mount-btn'), '文件夹底部不再保留文字型添加文件夹行')
  assert.ok(vue.includes('class="section-add-btn"') && vue.includes('<IconSvg name="plus"'), '文件夹标题右侧应放置 + 图标按钮')
  assert.ok(!/<button[^>]*class="[^"]*section-toggle[^"]*"[^>]*>(?:(?!<\/button>)[\s\S])*?chevron-/.test(vue), '分类主层级折叠按钮不得附带 > 箭头图标')
  assert.match(vue, /\.account-card \{[^}]*margin: 12px 12px 4px;/, '底部账户卡片应下移贴近底边')
  assert.ok(!vue.includes('name="logo"') && !vue.includes('traffic-light-spacer'), '侧栏顶行仅保留交通灯右侧切换按钮与纯文字 assetry')
  assert.match(vue, /\.brand-head \{[^}]*padding: 0 var\(--ds-space-md\) 0 76px;/, '侧栏顶行应与交通灯同行避让 76px')
  const toolbar = read('components/TopToolbar.vue')
  assert.match(toolbar, /v-if="!sidebarOpen"[^>]*class="icon-btn sidebar-toggle"/, '内容页顶栏仅在侧栏收起时展示切换按钮')
  assert.match(toolbar, /\.topbar\.is-sidebar-collapsed \{ padding-left: 76px; \}/, '侧栏收起时内容顶栏左侧应按相同 76px 避让交通灯')
  assert.match(vue, /\.row-label \{[^}]*font-family: "PingFang SC"/, '中文标签用 CJK 字体栈防装饰字体度量漂移')
})

test('021：设置导航左对齐成列、搜索框无占位文字且壳体防溢出', () => {
  const settings = read('components/SettingsModal.vue')
  assert.match(settings, /\.settings-nav > button \{[^}]*justify-content: flex-start;/, '设置导航图标须成列左对齐，不得被全局按钮居中带偏')
  const toolbar = read('components/TopToolbar.vue')
  assert.ok(!toolbar.includes(':placeholder='), '搜索框不再显示占位文字')
  assert.match(toolbar, /\.bar-left \{[^}]*flex: 0 1 auto;/, '顶栏左侧按内容占位，不抢占搜索框弹性空间')
  assert.match(toolbar, /\.search-shell \{[^}]*flex: 1 1 220px;[^}]*max-width: 520px;[^}]*overflow: hidden;/, '搜索壳体弹性扩展且防按钮溢出')
  assert.ok(!toolbar.includes('scope-chip'), '搜索栏不再显示范围蓝色小标签（点侧栏分类不新增标签）')
  const ds = read('styles/ds/components.css')
  assert.match(ds, /\.btn \{[^}]*font-family: "PingFang SC"/, '图标+文字按钮统一 CJK 度量栈防文字上偏')
  const sidebar = read('components/SidebarNav.vue')
  assert.match(sidebar, /\.section-toggle \{[^}]*justify-content: flex-start;/, '标签折叠行靠左不被全局居中')
  const settingsCss = read('components/SettingsModal.vue')
  assert.match(settingsCss, /\.profile-avatar \{[^}]*line-height: 1;/, '头像字行高 1 防偏心')
  assert.match(settingsCss, /\.state-chip \{[^}]*height: 20px;[^}]*line-height: 1;/, '状态徽标定高 20px 防框底溢出')
  assert.match(settingsCss, /\.line-entry-row \{[^}]*minmax\(110px, 1fr\)[^}]*auto;/, '入口行列宽收窄防溢出')
  assert.match(settingsCss, /height: 32px;[^}]*line-height: 30px;/, '设置输入框定高且行高贴合防文字与光标错位')
})

test('图标去重影：旧自相交齿轮与双框分诊图标已移除，新分类图标齐全', () => {
  const vue = read('components/IconSvg.vue')
  assert.ok(!vue.includes('scale(.92)'), '旧 settings 自相交路径（transform 缩放）应已移除')
  assert.ok(!vue.includes('x="6.5" y="6.5" width="13"'), '旧 triage 双框叠线应已移除')
  for (const name of ['doc', 'sheet', 'slides', 'pdf', 'book', 'play']) {
    assert.ok(vue.includes(`name === '${name}'`), `应有 ${name} 图标`)
  }
  assert.ok(!vue.includes("name === 'video' || name === 'play'"), 'video 与 play 应拆分不得同框叠画')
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
    'App.vue', 'components/SidebarNav.vue', 'components/InspectorPanel.vue', 'components/SettingsModal.vue',
    'components/TriageDeckView.vue', 'components/AssetTreeStage.vue', 'components/AIActionPanel.vue',
    'components/DocsWorkbench.vue',
  ]
  for (const rel of files) {
    const src = read(rel)
    for (const word of banned) assert.ok(!src.includes(word), `${rel} 不应包含「${word}」`)
  }
})
