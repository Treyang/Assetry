// 前端极简设计规范静态与纯逻辑回归：
// 1) 90/10 中性色面（#181818 / #6A6A6A）与深色抬层，零渐变、无复杂阴影
// 2) 标题 18px(600) / 正文 14px(400-500)、4px 严格栅格、8px–40px 圆角区间
// 3) 24×24 透明外框装 18px 图标 + 1.5px 描边
// 4) 扁平无套框布局、按意图显示次要控件、桌面端多级菜单安全三角区与延时
// 5) 磁吸滑杆、复制就地微变形、交错入场与中文纯净交互
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  COPY_MORPH_HOLD_MS,
  isAtDefaultValue,
  percentForValue,
  snapToDefaultValue,
  stepSliderValue,
  valueFromPointerX,
} from '../../frontend/src/utils/magneticSlider.ts'
import {
  computeSubmenuPosition,
  isMovingTowardSubmenu,
  isPointInTriangle,
  SUBMENU_CLOSE_DELAY_MS,
  SUBMENU_OPEN_DELAY_MS,
} from '../../frontend/src/utils/menuSafeTriangle.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

test('浅色主次字色严格落盘 #181818 / #6A6A6A，且无渐变色令牌', () => {
  const colors = read('styles/ds/colors.css')
  assert.match(colors, /--ds-background-primary:#ffffff;--ds-background-secondary:#f5f5f7;--ds-background-tertiary:#ebebee;--ds-background-elevated:#ffffff;/)
  assert.match(colors, /--ds-foreground-primary:#181818;--ds-foreground-secondary:#6A6A6A;--ds-foreground-tertiary:#6A6A6A;/)
  assert.match(colors, /--ds-background-primary:#090A0D;--ds-background-secondary:#13151B;--ds-background-tertiary:#1B1E26;--ds-background-elevated:#1B1E26;/)
  assert.match(colors, /--ds-foreground-primary:#F2F3F5;--ds-foreground-secondary:#8E929B;--ds-foreground-tertiary:#8E929B;/)
  assert.ok(!colors.includes('linear-gradient'), 'colors.css 不得包含渐变令牌')
  const tokens = read('styles/ds/tokens.css')
  assert.ok(!tokens.includes('linear-gradient'), 'tokens.css 不得包含渐变令牌')
  assert.ok(!read('components/AssetTreeStage.vue').includes('linearGradient'), 'AssetTreeStage 不得使用 SVG 渐变')
})

test('浅暗双模无复杂多层阴影，深色保持白色描边 + 顶缘高光', () => {
  const tokens = read('styles/ds/tokens.css')
  const dark = tokens.match(/\[data-theme=dark\]\{--ds-shadow-color:[\s\S]*?\}/)?.[0] ?? ''
  assert.ok(dark, '应存在深色阴影令牌块')
  for (const name of ['low', 'menu', 'control', 'overlay', 'dialog']) {
    assert.match(dark, new RegExp(`--ds-shadow-${name}:0 0 0 1px rgba\\(255, 255, 255, 0\\.08\\), inset 0 1px 0 rgba\\(255, 255, 255, 0\\.12\\)`))
  }
  assert.ok(!/0 16px 24px/.test(dark), '深色模态不得保留黑色远投影')
  assert.ok(!tokens.includes('inset 0 1px oklch(100% 0 0/.53)'), '浅色控件不得保留 5 层复合阴影')
})

test('Pond 紧凑排版（正文 13px / 标题 14px / 页面标题 16px）、圆角 8px–40px 与 2/4/6/8/12/16/24px 栅格', () => {
  const tokens = read('styles/ds/tokens.css')
  assert.match(tokens, /--ds-radius-xs:8px;--ds-radius-sm:8px;--ds-radius-md:8px;--ds-radius-lg:12px;--ds-radius-xl:16px;--ds-radius-2xl:20px;--ds-radius-3xl:24px;--ds-radius-4xl:32px;--ds-radius-5xl:40px;/)
  assert.match(tokens, /--ds-weight-regular:400;--ds-weight-medium:500;--ds-weight-strong:600;--ds-weight-semibold:600;--ds-weight-bold:600;/)
  assert.match(tokens, /--ds-ui-font-size:13px;--ds-text-micro:calc\(var\(--ds-ui-font-size\) - 3px\);--ds-leading-micro:calc\(var\(--ds-text-micro\) \+ 4px\);--ds-text-mini:calc\(var\(--ds-ui-font-size\) - 2px\);--ds-leading-mini:calc\(var\(--ds-text-mini\) \+ 5px\);--ds-text-small:calc\(var\(--ds-ui-font-size\) - 1px\);--ds-leading-small:calc\(var\(--ds-text-small\) \+ 6px\);--ds-text-body:var\(--ds-ui-font-size\);--ds-leading-body:calc\(var\(--ds-text-body\) \+ 7px\);--ds-text-heading:calc\(var\(--ds-ui-font-size\) \+ 1px\);--ds-leading-heading:calc\(var\(--ds-text-heading\) \+ 10px\);--ds-text-title:calc\(var\(--ds-ui-font-size\) \+ 3px\);--ds-leading-title:calc\(var\(--ds-text-title\) \+ 6px\);--ds-text-display:calc\(var\(--ds-ui-font-size\) \+ 7px\);--ds-leading-display:calc\(var\(--ds-text-display\) \+ 6px\);/)
  assert.match(tokens, /--ds-space-2xs:2px;--ds-space-xs:4px;--ds-space-sm:6px;--ds-space-md:8px;--ds-space-lg:12px;--ds-space-xl:16px;--ds-space-2xl:24px;--ds-space-3xl:32px;--ds-space-4xl:40px/)
  assert.match(tokens, /--ds-size-xs:24px;--ds-size-sm:28px;--ds-size-md:32px;/)
})

test('前端源码无 <8px 硬编码圆角，且组件内无 550/650 非规范字重', () => {
  const files = [
    'App.vue', 'components/SettingsModal.vue', 'components/InspectorPanel.vue', 'components/GalleryView.vue',
    'components/CollectionsFeed.vue', 'components/AIActionPanel.vue', 'components/PrimaryRail.vue',
    'components/AssetTreeStage.vue', 'components/SidebarNav.vue', 'components/DocsWorkbench.vue',
    'components/ModalDialogs.vue', 'components/ContextMenu.vue', 'components/TopToolbar.vue',
    'components/MiniPopoverView.vue', 'components/RediscoverStrip.vue',
    'components/PlatformManagerModal.vue', 'components/IconTooltipHost.vue',
  ]
  for (const rel of files) {
    const src = read(rel)
    assert.ok(!/border-radius:\s*[1-7]px\b/.test(src), `${rel} 不得存在小于 8px 的圆角`)
    assert.ok(!/font-weight:\s*(550|650)\b/.test(src), `${rel} 不得出现非规格字重`)
  }
})

test('图标严格遵循 24×24 透明外框、三档动态线宽与 kubai-line 利落风格，logo 保留原版', () => {
  const icons = read('components/IconSvg.vue')
  const data = read('icons/data.ts')
  assert.match(icons, /const glyphSize = computed\(\(\) => props\.size \?\? 18\)/)
  assert.match(icons, /const frameSize = computed\(\(\) => Math\.max\(24, glyphSize\.value\)\)/)
  assert.match(icons, /resolveIconWeight\(glyphSize\.value\)/)
  assert.match(icons, /data-variant="outline"/)
  assert.match(icons, /HOST_SELECTOR/)
  assert.match(icons, /hostEl\.addEventListener\('pointerenter', onPointerEnter\)/)
  assert.match(icons, /isHostDisabled\(\)/)
  assert.match(data, /if \(size <= 16\) return '1\.5'/)
  assert.match(data, /if \(size >= 23\) return '2\.25'/)
  assert.match(data, /return '2'/)
  assert.ok(icons.includes('v-if="isLogo"'), 'logo 保留原版独立渲染')
  assert.equal((icons.match(/<(rect|path|circle)\b/g) ?? []).length, 3, 'logo 保留原版 3 元素图形')
  assert.ok(!icons.includes('opacity: .78'))
})

test('桌面端多级菜单安全三角区与开启/关闭延时逻辑', () => {
  assert.ok(SUBMENU_OPEN_DELAY_MS >= 80 && SUBMENU_OPEN_DELAY_MS <= 300)
  assert.ok(SUBMENU_CLOSE_DELAY_MS >= 180 && SUBMENU_CLOSE_DELAY_MS <= 500)
  assert.equal(isPointInTriangle({ x: 50, y: 50 }, { x: 0, y: 50 }, { x: 100, y: 0 }, { x: 100, y: 100 }), true)
  assert.equal(isPointInTriangle({ x: 50, y: 120 }, { x: 0, y: 50 }, { x: 100, y: 0 }, { x: 100, y: 100 }), false)

  const submenu = { left: 260, top: 100, right: 480, bottom: 260 }
  // 鼠标从 (180, 120) 斜向下移动到 (220, 180)（位于安全三角区内）：保持打开
  assert.equal(isMovingTowardSubmenu({ x: 220, y: 180 }, { x: 180, y: 120 }, submenu, 'right'), true)
  // 鼠标垂直向下移动 (180, 220)（离开安全三角区）：允许切换/关闭
  assert.equal(isMovingTowardSubmenu({ x: 170, y: 220 }, { x: 180, y: 120 }, submenu, 'right'), false)
  // 鼠标已进入子菜单矩形：保持打开
  assert.equal(isMovingTowardSubmenu({ x: 300, y: 150 }, { x: 180, y: 120 }, submenu, 'right'), true)

  // 视口右侧空间充足时放右侧，不足时自动翻转左侧
  const rightPos = computeSubmenuPosition({ left: 100, top: 120, right: 340, bottom: 156 }, { width: 224, height: 160 }, { width: 1200, height: 800 })
  assert.equal(rightPos.side, 'right')
  assert.equal(rightPos.left, 344)
  const leftPos = computeSubmenuPosition({ left: 900, top: 120, right: 1140, bottom: 156 }, { width: 224, height: 160 }, { width: 1200, height: 800 })
  assert.equal(leftPos.side, 'left')
  assert.equal(leftPos.left, 900 - 4 - 224)

  const contextMenu = read('components/ContextMenu.vue')
  assert.ok(contextMenu.includes('isMovingTowardSubmenu'), 'ContextMenu 应接入安全三角区判定')
  assert.ok(contextMenu.includes('SUBMENU_OPEN_DELAY_MS') && contextMenu.includes('SUBMENU_CLOSE_DELAY_MS'), 'ContextMenu 应接入开启与关闭延时')
  assert.ok(!contextMenu.includes('ctx-sep'), 'ContextMenu 不应使用多余分割线')
})

test('扁平无套框与按意图显示次要控件', () => {
  const inspector = read('components/InspectorPanel.vue')
  assert.ok(!inspector.includes('inspector-card'), 'InspectorPanel 不应再堆叠外框套内框卡片')
  assert.ok(inspector.includes('.intent-action'), 'InspectorPanel 次要按钮应按意图显隐')
  const settings = read('components/SettingsModal.vue')
  assert.ok(!settings.includes('settings-card'), 'SettingsModal 不应使用外框卡片再套子卡片')
  const feed = read('components/CollectionsFeed.vue')
  assert.ok(!feed.includes('save-target'), '收藏卡片不应再保留卡片级转存操作区')
  const mini = read('components/MiniPopoverView.vue')
  assert.match(mini, /\.mini-copy \{[^}]*opacity: 0;/)
})

test('弹簧 UI、按压、模态 220/150 与 40ms 交错令牌齐全', () => {
  const motionTokens = read('styles/ds/motion-tokens.css')
  assert.match(motionTokens, /--ds-duration-spring-ui:240ms;--ds-easing-spring-ui:cubic-bezier\(0\.22, 1\.12, 0\.36, 1\)/)
  assert.match(motionTokens, /--ds-duration-press:80ms;--ds-duration-release:180ms;/)
  assert.match(motionTokens, /--ds-duration-modal-in:220ms;--ds-duration-modal-out:150ms;--ds-easing-modal-in:cubic-bezier\(0\.16, 1, 0\.3, 1\)/)
  assert.match(motionTokens, /--ds-stagger-step:40ms;/)
  const motion = read('styles/ds/motion.css')
  assert.match(motion, /@keyframes ds-stagger-in \{ from \{ opacity: 0; translate: 0 8px; \} \}/)
  assert.match(motion, /\.ds-stagger > :nth-child\(n\+6\) \{ --ds-stagger-index: 5; \}/)
})

test('模态与弹层使用 220ms 入、150ms 出，背景 180ms 无弹跳', () => {
  const components = read('styles/ds/components.css')
  assert.match(components, /border-radius: var\(--ds-radius-4xl\)/)
  assert.match(components, /opacity: 0; transform: scale\(\.97\); transition: opacity var\(--ds-duration-modal-out\)/)
  assert.match(components, /@starting-style \{ dialog\.assetry-dialog\[open\] \{ opacity: 0; transform: translateY\(8px\) scale\(\.96\); \} \}/)
  assert.match(components, /--ds-duration-backdrop\) ease-out/)
  const context = read('components/ContextMenu.vue')
  assert.match(context, /--ds-duration-modal-in/)
  assert.match(context, /--ds-duration-modal-out/)
  const toolbar = read('components/TopToolbar.vue')
  assert.match(toolbar, /scale\(\.96\)/)
  assert.match(toolbar, /--ds-duration-modal-in/)
})

test('磁吸滑杆：±3% 吸附、指针换算、键盘步进与百分比', () => {
  const options = { min: 0, max: 1, step: 0.01, defaultValue: 0.5 }
  assert.equal(snapToDefaultValue(0.52, options), 0.5)
  assert.equal(snapToDefaultValue(0.53, options), 0.53)
  assert.equal(snapToDefaultValue(14.2, { min: 10, max: 18, defaultValue: 14 }), 14)
  assert.equal(valueFromPointerX(50, 0, 100, options), 0.5)
  assert.equal(valueFromPointerX(200, 0, 100, options), 1)
  assert.equal(stepSliderValue(0.4, 1, { min: 0, max: 1, step: 0.1, defaultValue: 0.5 }), 0.5)
  assert.equal(stepSliderValue(0.53, 1, options), 0.54)
  assert.equal(percentForValue(0.5, 0, 1), 50)
  assert.equal(isAtDefaultValue(0.5, options), true)
  assert.equal(isAtDefaultValue(0.55, options), false)
  assert.equal(isAtDefaultValue(14, { min: 10, max: 18, step: 1, defaultValue: 14 }), true)
})

test('视图与设置滑块全量使用 MagneticSlider，滑杆具备指针捕获与默认刻度', () => {
  const toolbar = read('components/TopToolbar.vue')
  const settings = read('components/SettingsModal.vue')
  assert.ok(!toolbar.includes('type="range"'))
  assert.ok(!settings.includes('type="range"'))
  assert.equal((toolbar.match(/<MagneticSlider/g) ?? []).length, 2, '视图调节面板应包含卡片密度与卡片大小两个 MagneticSlider')
  assert.ok(toolbar.includes('label="卡片密度"') && toolbar.includes('label="卡片大小"'))
  assert.equal((settings.match(/<MagneticSlider/g) ?? []).length, 3)
  const slider = read('components/MagneticSlider.vue')
  assert.ok(slider.includes('setPointerCapture'))
  assert.ok(slider.includes('magnetic-default-tick'))
  assert.ok(slider.includes('font-variant-numeric: tabular-nums'))
  assert.ok(slider.includes('ArrowRight') && slider.includes('Home') && slider.includes('End'))
})

test('复制就地微变形：三处接线、1800ms 保持、零布局跳动', () => {
  const morph = read('components/CopyMorphButton.vue')
  assert.ok(morph.includes('COPY_MORPH_HOLD_MS'))
  assert.ok(morph.includes('display: inline-grid'))
  assert.ok(morph.includes('grid-area: 1 / 1'))
  assert.ok(morph.includes('已复制'))
  assert.equal(COPY_MORPH_HOLD_MS, 1800)
  for (const rel of ['components/InspectorPanel.vue', 'components/AIActionPanel.vue', 'components/MiniPopoverView.vue']) {
    assert.ok(read(rel).includes('CopyMorphButton'), `${rel} 应接入复制变形按钮`)
  }
  assert.ok(!read('components/InspectorPanel.vue').includes('已复制路径'))
  assert.ok(!read('components/AIActionPanel.vue').includes('已复制 AI 产出'))
})

test('列表入场仅在首次显露触发，且覆盖四个列表容器', () => {
  for (const rel of [
    'components/RediscoverStrip.vue', 'components/DocsWorkbench.vue', 'components/SettingsModal.vue',
  ]) {
    assert.ok(read(rel).includes('ds-stagger'), `${rel} 缺少交错入场类`)
  }
  for (const rel of ['components/GalleryView.vue', 'components/CollectionsFeed.vue', 'components/DocsWorkbench.vue']) {
    assert.ok(read(rel).includes(rel.endsWith('DocsWorkbench.vue') ? 'hasRevealed' : 'useCardMotion(scroller'), `${rel} 应只初次入场`)
  }
  assert.match(read('styles/ds/motion.css'), /prefers-reduced-motion: no-preference/)
  assert.match(read('styles/ds/motion.css'), /data-motion-paused='true'/)
})

test('中文纯净与无光晕焦点、画廊单角标', () => {
  assert.ok(!read('components/InspectorPanel.vue').includes('Quick Look'))
  assert.match(read('components/TopToolbar.vue'), /\.search-shell:focus-within \{ border-color: var\(--ds-accent\); box-shadow: inset 0 0 0 1px var\(--ds-accent\); \}/)
  assert.ok(!read('styles/ds/motion.css').includes('transition: all'))
  const gallery = read('components/GalleryView.vue')
  const badges = gallery.match(/<div class="media-badges">([\s\S]*?)<\/div>/)?.[1] ?? ''
  assert.ok(badges)
  assert.equal((badges.match(/class="badge/g) ?? []).length, 2, '缺失与真实格式二选一，只渲染一个')
  assert.ok(!badges.includes('memberCount'))
  assert.ok(!badges.includes('hasVideo'))
})

test('浏览器扩展弹窗同步对齐 #181818/#6A6A6A、8px+ 圆角与 4px 栅格', () => {
  const popupCss = readFileSync(new URL('../../browser-extension/popup.css', import.meta.url), 'utf8')
  assert.match(popupCss, /--text:\s*#181818;/)
  assert.match(popupCss, /--text-muted:\s*#6A6A6A;/)
  assert.ok(!/border-radius:\s*[1-7]px\b/.test(popupCss), 'popup.css 不得存在小于 8px 的圆角')
  assert.match(popupCss, /scale\(0\.97\)/, 'popup.css 按钮应具备按压深度反馈')
})

test('Dinggao 精细工艺：统一弹簧滑动开关、焦点归还、悬停意图、漫游键盘与同心圆角', () => {
  const components = read('styles/ds/components.css')
  assert.match(components, /input\[type='checkbox'\]\[role='switch'\]/, '应全局样式化原生 role="switch" 阻尼开关')
  assert.match(components, /hanging-punctuation: first last;/, '中文排版应启用标点悬挂')
  assert.match(components, /\[data-theme='dark'\] \.post-card/, '深色浮起卡片应配极细顶光高光')

  const dialog = read('utils/dialog.ts')
  assert.ok(dialog.includes('previouslyFocused') && dialog.includes('restoreFocus'), '弹窗关闭后应归还焦点')

  const slider = read('components/MagneticSlider.vue')
  assert.ok(slider.includes('isAtDefaultValue') && slider.includes('@dblclick="resetToDefault"'), '滑块应支持默认档高亮与双击复位')

  const gallery = read('components/GalleryView.vue')
  assert.ok(gallery.includes('HOVER_INTENT_DELAY_MS'), '画廊悬停媒体预览应具备悬停意图延时')
  assert.match(gallery, /\.card-media \{[^}]*border-radius: var\(--ds-radius-lg\);/, '画廊媒体框 12px 应与 4px 边距和 8px 内角同心')
  assert.match(gallery, /\.media-badges \{[^}]*top: 6px; right: 6px;/)
  assert.match(gallery, /\.badge \{[^}]*border-radius: var\(--ds-radius-md\);/)
  assert.match(gallery, /\.select-check \{[^}]*top: 6px; left: 6px; width: 20px; height: 20px; border-radius: var\(--ds-radius-md\);/)

  const feed = read('components/CollectionsFeed.vue')
  assert.match(feed, /\.post-card \{[^}]*padding: 16px;[^}]*border-radius: var\(--ds-radius-3xl\);/, '收藏卡片 24px=16px+8px 同心圆角')
  assert.ok(!feed.includes('}} 媒体</span>'), '收藏卡片元信息栏不应展示“X 媒体”计数')
  assert.match(feed, /\.post-thumb \{[^}]*border-radius: var\(--ds-radius-md\);/, '收藏内图 8px 同心圆角')

  const toolbar = read('components/TopToolbar.vue')
  assert.ok(toolbar.includes('onSegmentKeydown') && toolbar.includes('onSearchEscape'), '顶栏分段应支持方向键漫游，搜索应支持 Esc 清空')

  const docs = read('components/DocsWorkbench.vue')
  assert.ok(docs.includes('onViewModeKeydown'), '文档工作台模式切换应支持方向键漫游')

  const settings = read('components/SettingsModal.vue')
  assert.ok(settings.includes('onThemeSegmentKeydown') && settings.includes('normalizeHexInput'), '设置页应支持明暗分段方向键漫游与宽容 Hex 输入')
  assert.ok(settings.includes('status-grid-2') && settings.includes('overflow-x: hidden'), '自动保存截图应 2 列+整行路径并禁用横向溢出')

  const colors = read('styles/ds/colors.css')
  assert.match(colors, /:root\[data-accent\],html\[data-accent\]\[data-theme\]/, '动态强调色选择器特异性须高于浅色默认规则')

  const app = read('App.vue')
  assert.match(app, /\.status-banner > span:not\(\.icon-svg\)/, '横幅文案 flex:1 不得误伤 IconSvg 外层 span')

  const inspector = read('components/InspectorPanel.vue')
  assert.ok(inspector.includes('preview-text-excerpt'), '检查器应对文本/Markdown 条目渲染自适应深浅文字节选卡')
  assert.match(inspector, /\.field-textarea \{[^}]*resize: none;/, '检查器备注框应禁用拖拽斜杠')
  assert.ok(inspector.includes('inspector-head-actions') && inspector.includes('icon-only'), '检查器常用操作应收口至顶部并行纯图标条')
  const headActionsBlock = inspector.match(/<div[^>]*class="inspector-head-actions"[\s\S]*?<\/header>/)?.[0] ?? ''
  assert.ok(!headActionsBlock.includes('name="eye"'), '检查器顶栏不应保留与预览框重复的快速预览眼睛图标')
  assert.equal((headActionsBlock.match(/class="icon-btn head-action/g) ?? []).length, 4, '检查器顶栏应精简为 4 个顶层图标操作（精选、在访达中显示、复制、删除）')
  assert.equal((headActionsBlock.match(/<CopyMorphButton\b/g) ?? []).length, 1, '检查器顶栏复制操作应合并为单个 CopyMorphButton')
  assert.ok(headActionsBlock.includes('name="finder"') && headActionsBlock.includes('data-tooltip="在访达中显示"'), '检查器顶栏打开图标应直接触发在访达中显示')
  assert.ok(!headActionsBlock.includes('name="external"') && !headActionsBlock.includes('默认 App 打开'), '检查器顶栏不应保留默认 App 打开或外链下拉菜单')
  assert.ok(headActionsBlock.includes('复制资产') && headActionsBlock.includes('复制路径') && !headActionsBlock.includes('复制 Markdown 链接'), '复制菜单应精简为复制资产与复制路径两项')
  assert.match(inspector, /\.head-popover button \{[^}]*justify-content: flex-start;/, '复制下拉菜单项须严格左对齐')
  const previewBtn = inspector.match(/<button[^>]*class="preview-box"[^>]*>/)?.[0] ?? ''
  assert.ok(previewBtn.includes('@dblclick=') && previewBtn.includes("action: 'quicklook'"), '检查器预览图应改为双击触发快速预览')
  assert.ok(!previewBtn.includes('@click='), '检查器预览图不应保留单击触发快速预览')
  assert.ok(!previewBtn.includes('data-tooltip=') && !inspector.includes('preview-hint'), '检查器预览框不应显示双击快速预览提示')
  assert.ok(!toolbar.includes('记一条'), '通用顶栏不应常驻局部专属的「记一条」按钮')
  assert.ok(read('components/DocsWorkbench.vue').includes('记一条'), '文档/笔记分级视图内部应提供专属的「记一条」入口')
  assert.ok(!inspector.includes('class="action-grid"') && !inspector.includes('trash-full-btn') && !inspector.includes('tier-switch'), '检查器不应再堆叠底部大按钮网与冗余精选开关行')
  assert.ok(inspector.includes('palette-row') && inspector.includes('copyHexColor'), '检查器主色板应为单行横向色点并支持点击复制 Hex')

  assert.ok(!app.includes('homeView'), '资产页应直接渲染交互树，不再维护画廊子视图切换')
  assert.ok(!toolbar.includes('homeSegmentsRef'), '顶栏应移除资产页的画廊/交互树切换条')

  assert.match(gallery, /\.gallery-scroller \{[^}]*padding-top: 16px;/, '画廊首行卡片顶部应留 16px 呼吸空间')
  assert.match(gallery, /\.text-placeholder \{[^}]*background: var\(--ds-background-elevated\);/, '深色画廊文本卡面应抬层高于画布')
  assert.ok(toolbar.includes('class="kind-icon"'), '窄宽搜索栏折叠类型文案时应展示筛选图标而非裸箭头')
  assert.match(toolbar, /\.topbar \{[^}]*flex-wrap: nowrap;/, '顶栏须保持单行自适应，不强制换行')
  assert.ok(!toolbar.includes('flex-wrap: wrap') && !toolbar.includes('flex-basis: 100%'), '顶栏不应在窄窗下将搜索框挤到第二行')
})

test('深色语义前景对比度、反色工具条、菜单图标保护、滑块防裁切与纯编辑引用修复', () => {
  const colors = read('styles/ds/colors.css')
  assert.match(colors, /--ds-green-foreground:#146c35;/, '浅色模式应定义高对比绿色前景令牌')
  assert.match(colors, /--ds-gold-foreground:#8a5600;/, '浅色模式应定义高对比琥珀前景令牌')
  assert.match(colors, /--ds-green-foreground:#4ade80;/, '深色模式应定义高对比亮绿前景令牌')
  assert.match(colors, /--ds-gold-foreground:#fcd34d;/, '深色模式应定义高对比亮金前景令牌')

  for (const rel of [
    'components/SettingsModal.vue', 'components/SidebarNav.vue',
    'components/DocsWorkbench.vue', 'components/AIActionPanel.vue', 'components/InspectorPanel.vue',
  ]) {
    const src = read(rel)
    assert.ok(!src.includes('--ds-green-contrast') && !src.includes('--ds-gold-contrast'),
      `${rel} 不得在深色底或 tint 上误用暗色 -contrast 前景令牌`)
  }

  const batchBar = read('components/BatchBar.vue')
  assert.ok(!batchBar.includes('#ffffff0d') && !batchBar.includes('#ffd5ce'), 'BatchBar 不得硬编码浅色专用白透/淡红字')
  assert.match(batchBar, /\[data-theme='dark'\] \.batch-bar \{ background: var\(--ds-background-elevated\);/, '深色模式批量工具条应使用深色抬升面而非刺眼白底')
  assert.match(batchBar, /\.batch-bar button, \.batch-bar select \{[^}]*height: var\(--ds-size-sm\);/, '批量条下拉框应与按钮保持 32px 等高')
  assert.ok(batchBar.includes('@keydown.escape.stop'), 'BatchBar 批量打标输入应支持 Esc 退出')

  const app = read('App.vue')
  assert.ok(app.includes('<Transition name="batch-bar">'), 'BatchBar 出现与隐藏应具备轻量平滑过渡')
  assert.match(app, /\.toast-stack \{[^}]*left: 50%;[^}]*transform: translateX\(-50%\);[^}]*pointer-events: none;/, 'Toast 应位于顶部工具栏正下方居中且外层不拦截点击')
  assert.match(app, /\.toast-bar \{[^}]*background: color-mix\(in srgb, var\(--ds-background-elevated\) 90%, transparent\);[^}]*backdrop-filter: blur\(12px\);/, 'Toast 应采用轻盈磨砂浅浮层，避免高反差反色大胶囊')
  assert.ok(!app.includes('background: var(--ds-background-inverse)'), 'Toast 不应再使用刺眼的纯黑反色背景')
  assert.ok(app.includes('<IconSvg name="close" :size="14" disable-motion />'), 'Toast 关闭叉号应禁用悬停旋转动效')

  const ctx = read('components/ContextMenu.vue')
  assert.match(ctx, /\.ctx-menu button, \.ctx-submenu button \{[^}]*justify-content: flex-start;/, '右键菜单所有行必须左对齐防止无快捷键项居中错位')
  assert.ok(ctx.includes('复制资产') && ctx.includes('复制路径') && !ctx.includes('复制 Markdown 链接'), '右键菜单复制项须与详情栏同步为复制资产与复制路径')
  assert.match(ctx, /\.ctx-submenu button > span:not\(\.icon-svg\)/, '子菜单不得误拉伸 IconSvg 外框')
  assert.match(ctx, /\.ctx-group \+ \.ctx-group/, '右键菜单分组应具备极细边界分隔')
  assert.match(ctx, /\.ctx-menu \.is-danger:hover:not\(:disabled\)/, '危险菜单项悬停应呈现红色提示底')

  const slider = read('components/MagneticSlider.vue')
  assert.match(slider, /\.magnetic-slider \{[^}]*margin-inline: 8px;/, '磁吸滑块两端应预留 8px 防端点滑球裁切碰撞')
  assert.match(slider, /\.magnetic-slider-wrap\.is-dragging \.magnetic-fill \{ transition: none; \}/, '拖拽中滑条应 0ms 跟手，非拖拽时弹簧平滑归位')

  const toolbar = read('components/TopToolbar.vue')
  assert.ok(!toolbar.includes("显示卡片标题") && !toolbar.includes("vo-switch") && read('styles/ds/components.css').includes("[data-theme='dark'] input[type='checkbox'][role='switch']"), '去掉标题开关且保留通用开关的深色高对比轨道')

  const settings = read('components/SettingsModal.vue')
  assert.ok(settings.includes('accentDotCheckColor'), '仅高明度黄/青柠/金色强调点用深色勾，蓝/红/绿/紫保持通透纯白勾')

  const gallery = read('components/GalleryView.vue')
  assert.match(gallery, /\.select-check \{[^}]*color: var\(--ds-accent-contrast\);/, '选中勾号应使用 --ds-accent-contrast 防亮色强调色发白')
  assert.doesNotMatch(gallery, /is-asset|>精选</)
  assert.match(gallery, /\.media-badges \{[^}]*top: 6px; right: 6px;/)

  const docs = read('components/DocsWorkbench.vue')
  assert.equal((docs.match(/ref="editorRef"/g) ?? []).length, 2, '分屏与纯编辑态均须绑定 editorRef 以支持 AI 划选插入')
  assert.match(docs, /\.dirty-pill::before/, '未保存状态应配清晰圆点指示')

  const aiPanel = read('components/AIActionPanel.vue')
  assert.ok(aiPanel.includes('class="ds-spin"'), 'AI 执行态应具备柔和旋转进度指示')
  assert.match(aiPanel, /\.ai-diff-card, \.ai-save-card \{[^}]*border-radius: var\(--ds-radius-3xl\);/, 'AI Diff/保存卡 24px=16px+8px 同心圆角')

  const quicknoteCss = readFileSync(new URL('../../internal/plugin/builtin/quicknote/style.css', import.meta.url), 'utf8')
  assert.match(quicknoteCss, /inset 0 1px 0 rgba\(255, 255, 255, 0\.06\)/, '快捷便签插件深色卡片应配极细顶光')
  assert.match(quicknoteCss, /scale\(\.97\)/, '快捷便签插件按钮应具备按压深度反馈')
})

test('视图调节面板：自管浮层可靠开合，且仅在资产画廊视图展示入口', () => {
  const toolbar = read('components/TopToolbar.vue')
  assert.ok(!toolbar.includes('popovertarget') && !/<[^>]*\spopover[\s=>]/.test(toolbar), '视图调节不应再依赖原生 popover（叠加 position-area 后面板会被推出视口）')
  assert.ok(!/position-area\s*:/.test(toolbar), '视图调节面板不得使用 CSS Anchor Positioning 的 position-area')
  assert.match(toolbar, /<Teleport to="body"><div v-if="viewOptionsOpen" id="pond-view-options"/, '视图调节面板应通过 Teleport + v-if 渲染到 body')
  assert.match(toolbar, /aria-label="视图调节"[^>]*@click="toggleViewOptions"/, '点击视图调节按钮应切换面板开合')
  assert.ok(toolbar.includes('onViewOptionsOutsideDown') && toolbar.includes('onViewOptionsEscape'), '视图调节面板应支持点击外部与 Esc 关闭')
  assert.match(toolbar, /\.view-options \{ position: fixed; z-index: 170; display: flex;/, '视图调节面板应为固定定位并显式 display:flex')
  assert.match(toolbar, /<div v-if="showViewOptions" class="view-options-wrap">/, '视图调节入口应按视图支持情况按需展示')
  const app = read('App.vue')
  assert.ok(app.includes(':show-view-options="galleryStageVisible"'), 'App 应按当前是否为资产画廊传入 showViewOptions')
  assert.match(app, /const galleryStageVisible = computed\(\(\) => .*viewMode\.value === 'gallery'/, 'galleryStageVisible 应限定为资产画廊视图')
})

test('收藏夹卡片：右上角格式、无重复标签与卡片级操作，摘要不被纵向裁半', () => {
  const feed = read('components/CollectionsFeed.vue')
  assert.doesNotMatch(feed, /post-primary-tag|<time|post-meta/)
  assert.match(feed, /class="post-format"/)
  assert.ok(!feed.includes('extractDomain('), '收藏卡片左上角不应再展示来源域名')
  assert.ok(!feed.includes('post-foot') && !feed.includes('post-tags'), '收藏卡片底部不应重复展示标签行')
  for (const s of ['选择可写文件夹', '转存为资产', '更多操作', 'save-target']) assert.ok(!feed.includes(s), `收藏卡片不应保留卡片级操作：${s}`)
  assert.match(feed, /\.post-main > \* \{ flex-shrink: 0; \}/, '收藏卡片正文各行不得被 flex 压缩')
  assert.match(feed, /\.post-excerpt \{[^}]*-webkit-line-clamp: 2;[^}]*max-height: calc\(1\.55em \* 2\);/, '摘要应按两行行高限定高度，避免半行裁切')
  assert.ok(!read('components/GalleryView.vue').includes('card-menu-btn'), '画廊卡片不应保留与详情栏重复的更多操作按钮')
  const app = read('App.vue')
  const sel = app.slice(app.indexOf('function selectItem('), app.indexOf('const navigateItem'))
  assert.ok(sel.includes("if (!pluginStageActive.value && viewMode.value !== 'docs') inspectorEnabled.value = true"), '单击卡片应展开右侧详情栏')
})

test('检查器按需展示：不支持的功能入口直接不渲染，不摆灰置按钮', () => {
  const inspector = read('components/InspectorPanel.vue')
  assert.match(inspector, /<button v-if="canRevealInFinder"[^>]*data-tooltip="在访达中显示"/, '无本地文件的条目不应展示在访达中显示按钮')
  assert.ok(!inspector.includes(':disabled="!item.localFilePath"'), '在访达中显示不应以灰置方式展示')
  assert.match(inspector, /<button v-if="!isReadOnly" type="button" class="icon-btn head-action is-danger"/, '只读条目不应展示移入废纸篓按钮')
  assert.match(inspector, /<button v-if="item\.space !== 'collection' && !isReadOnly && !screenshot"/, '只读、收藏与截屏条目不应展示精选按钮')
  assert.match(inspector, /<button v-if="canCopyPath"[^>]*>.*复制路径/, '既无本地路径也无来源链接时不应展示复制路径')
  assert.ok(inspector.includes('v-if="canSaveToAsset"'), '收藏条目的转存为资产入口应保留在详情栏且仅在可转存时展示')
})

test('双击收藏帖子卡片以 source 动作打开原帖链接，详情栏预览仍走快速预览', () => {
  const feed = read('components/CollectionsFeed.vue')
  assert.ok(feed.includes(`@dblclick="emit('open-item', { itemId: row.id, action: 'source' })"`), '收藏帖子卡片双击应请求打开原帖链接')
  assert.ok(!feed.includes(`@dblclick="emit('open-item', row.id)"`), '收藏帖子卡片双击不应再走默认打开本地文件')
  const app = read('App.vue')
  assert.match(app, /<CollectionsFeed[^>]*@open-item="openItem\(\$event\)"/, 'App 应把收藏夹的打开动作原样传给 openItem')
  assert.ok(read('types/ipc.ts').includes("| 'source'"), 'OpenAction 应包含 source')
  const inspector = read('components/InspectorPanel.vue')
  assert.ok(inspector.includes("action: 'quicklook'"), '详情栏预览双击应保持快速预览本地媒体')
})
