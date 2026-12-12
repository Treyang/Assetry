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

test('标题 18px(600) / 正文 14px(400-500)、圆角 8px–40px 与 4px 严格栅格', () => {
  const tokens = read('styles/ds/tokens.css')
  assert.match(tokens, /--ds-radius-xs:8px;--ds-radius-sm:8px;--ds-radius-md:8px;--ds-radius-lg:12px;--ds-radius-xl:16px;--ds-radius-2xl:20px;--ds-radius-3xl:24px;--ds-radius-4xl:32px;--ds-radius-5xl:40px;/)
  assert.match(tokens, /--ds-weight-regular:400;--ds-weight-medium:500;--ds-weight-strong:600;--ds-weight-semibold:600;--ds-weight-bold:600;/)
  assert.match(tokens, /--ds-text-body:14px;--ds-leading-body:22px;--ds-text-heading:18px;--ds-leading-heading:24px;--ds-text-title:18px;--ds-leading-title:24px;/)
  assert.match(tokens, /--ds-space-2xs:4px;--ds-space-xs:4px;--ds-space-sm:8px;--ds-space-md:12px;--ds-space-lg:16px;--ds-space-xl:24px;--ds-space-2xl:32px;--ds-space-3xl:40px;--ds-space-4xl:48px/)
})

test('前端源码无 <8px 硬编码圆角，且组件内无 550/650 非规范字重', () => {
  const files = [
    'App.vue', 'components/SettingsModal.vue', 'components/InspectorPanel.vue', 'components/GalleryView.vue',
    'components/CollectionsFeed.vue', 'components/TriageDeckView.vue', 'components/AIActionPanel.vue',
    'components/AssetTreeStage.vue', 'components/SidebarNav.vue', 'components/DocsWorkbench.vue',
    'components/ModalDialogs.vue', 'components/ContextMenu.vue', 'components/TopToolbar.vue',
    'components/MiniPopoverView.vue', 'components/RediscoverStrip.vue',
  ]
  for (const rel of files) {
    const src = read(rel)
    assert.ok(!/border-radius:\s*[1-7]px\b/.test(src), `${rel} 不得存在小于 8px 的圆角`)
    assert.ok(!/font-weight:\s*(550|650)\b/.test(src), `${rel} 不得出现非规格字重`)
  }
})

test('图标严格遵循 24×24 透明外框、18px 本体、1.5px 描边，play 光学右移', () => {
  const icons = read('components/IconSvg.vue')
  assert.match(icons, /const glyphSize = computed\(\(\) => props\.size \?\? 18\)/)
  assert.match(icons, /const frameSize = computed\(\(\) => Math\.max\(24, glyphSize\.value\)\)/)
  assert.match(icons, /stroke-width="1\.5"/)
  const logo = icons.match(/<template v-if="name === 'logo'">([\s\S]*?)<\/template>/)?.[1] ?? ''
  assert.ok(logo, '应存在 logo 图形')
  assert.equal((logo.match(/<(rect|path|circle)\b/g) ?? []).length, 3)
  assert.ok(!icons.includes('opacity: .78'))
  assert.match(icons, /name === 'play'[\s\S]*?transform="translate\(1\.1 0\)"/)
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
  assert.match(feed, /\.save-target \{[^}]*opacity: 0;/)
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
})

test('四处 range 全量替换为 MagneticSlider，滑杆具备指针捕获与默认刻度', () => {
  const toolbar = read('components/TopToolbar.vue')
  const settings = read('components/SettingsModal.vue')
  assert.ok(!toolbar.includes('type="range"'))
  assert.ok(!settings.includes('type="range"'))
  assert.equal((toolbar.match(/<MagneticSlider/g) ?? []).length, 1)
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
    'components/GalleryView.vue', 'components/CollectionsFeed.vue',
    'components/RediscoverStrip.vue', 'components/DocsWorkbench.vue', 'components/SettingsModal.vue',
  ]) {
    assert.ok(read(rel).includes('ds-stagger'), `${rel} 缺少交错入场类`)
  }
  for (const rel of ['components/GalleryView.vue', 'components/CollectionsFeed.vue', 'components/DocsWorkbench.vue']) {
    assert.ok(read(rel).includes('hasRevealed'), `${rel} 应只初次入场`)
  }
  assert.match(read('styles/ds/motion.css'), /prefers-reduced-motion: no-preference/)
  assert.match(read('styles/ds/motion.css'), /data-motion-paused='true'/)
})

test('中文纯净与无光晕焦点、画廊单角标', () => {
  assert.ok(!read('components/InspectorPanel.vue').includes('Quick Look'))
  assert.match(read('components/TriageDeckView.vue'), /<kbd>Space<\/kbd>快速预览/)
  assert.ok(!read('components/TriageDeckView.vue').includes('text-transform: uppercase'))
  assert.match(read('components/TopToolbar.vue'), /\.search-shell:focus-within \{ border-color: var\(--ds-accent\); box-shadow: inset 0 0 0 1px var\(--ds-accent\); \}/)
  assert.ok(!read('styles/ds/motion.css').includes('transition: all'))
  const gallery = read('components/GalleryView.vue')
  const badges = gallery.match(/<div class="media-badges">([\s\S]*?)<\/div>/)?.[1] ?? ''
  assert.ok(badges)
  assert.equal((badges.match(/class="badge/g) ?? []).length, 2, '缺失与精选二选一，只渲染一个')
  assert.ok(!badges.includes('memberCount'))
  assert.ok(!badges.includes('hasVideo'))
})

test('浏览器扩展弹窗同步对齐 #181818/#6A6A6A、8px+ 圆角与 4px 栅格', () => {
  const popupCss = readFileSync(new URL('../../browser-extension/popup.css', import.meta.url), 'utf8')
  assert.match(popupCss, /--text:\s*#181818;/)
  assert.match(popupCss, /--text-muted:\s*#6A6A6A;/)
  assert.ok(!/border-radius:\s*[1-7]px\b/.test(popupCss), 'popup.css 不得存在小于 8px 的圆角')
})
