// 鼎稿规格静态与纯逻辑回归：90/8/2 色面、深色抬层、双向同心圆角、双字重、
// 非对称模态时长、磁吸滑杆、复制就地变形、交错入场与反白 Logo。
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

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')

test('90/8/2 浅色与深色色面、墨色和发丝线逐值落盘', () => {
  const colors = read('styles/ds/colors.css')
  assert.match(colors, /--ds-background-primary:#ffffff;--ds-background-secondary:#f5f5f7;--ds-background-tertiary:#ebebee;--ds-background-elevated:#ffffff;/)
  assert.match(colors, /--ds-foreground-primary:#111111;--ds-foreground-secondary:#6e6e73;--ds-foreground-tertiary:#6e6e73;/)
  assert.match(colors, /--ds-border-subtle:rgba\(17, 17, 17, 0\.08\);--ds-border-strong:rgba\(17, 17, 17, 0\.14\);/)
  assert.match(colors, /--ds-background-primary:#090A0D;--ds-background-secondary:#13151B;--ds-background-tertiary:#1B1E26;--ds-background-elevated:#1B1E26;/)
  assert.match(colors, /--ds-foreground-primary:#F2F3F5;--ds-foreground-secondary:#8E929B;--ds-foreground-tertiary:#8E929B;/)
  assert.match(colors, /--ds-border-subtle:rgba\(255, 255, 255, 0\.08\);--ds-border-strong:rgba\(255, 255, 255, 0\.14\);/)
})

test('深色阴影全部改为白色描边 + 顶缘高光，无黑色大投影', () => {
  const tokens = read('styles/ds/tokens.css')
  const dark = tokens.match(/\[data-theme=dark\]\{--ds-shadow-color:[\s\S]*?\}/)?.[0] ?? ''
  assert.ok(dark, '应存在深色阴影令牌块')
  for (const name of ['low', 'menu', 'control', 'overlay', 'dialog']) {
    assert.match(dark, new RegExp(`--ds-shadow-${name}:0 0 0 1px rgba\\(255, 255, 255, 0\\.08\\), inset 0 1px 0 rgba\\(255, 255, 255, 0\\.12\\)`))
  }
  assert.ok(!/0 16px 24px/.test(dark), '深色模态不得保留黑色远投影')
})

test('圆角扩展、双字重与 30px 主字阶', () => {
  const tokens = read('styles/ds/tokens.css')
  assert.match(tokens, /--ds-radius-3xl:20px;--ds-radius-4xl:24px;/)
  assert.match(tokens, /--ds-weight-regular:400;--ds-weight-medium:400;--ds-weight-strong:600;--ds-weight-semibold:600;--ds-weight-bold:600;/)
  assert.match(tokens, /--ds-text-display:30px;--ds-leading-display:34px;/)
  assert.match(tokens, /--ds-space-2xs:4px;--ds-space-xs:4px;--ds-space-sm:8px;/)
})

test('组件内无 500/550/650/700 硬编码字重', () => {
  const files = [
    'App.vue', 'components/SettingsModal.vue', 'components/InspectorPanel.vue', 'components/GalleryView.vue',
    'components/CollectionsFeed.vue', 'components/TriageDeckView.vue', 'components/AIActionPanel.vue',
    'components/AssetTreeStage.vue', 'components/SidebarNav.vue', 'components/DocsWorkbench.vue',
  ]
  for (const rel of files) {
    assert.ok(!/font-weight:\s*(500|550|650|700)\b/.test(read(rel)), `${rel} 不得出现非规格字重`)
  }
})

test('弹簧 UI、按压、模态 220/150 与 40ms 交错令牌齐全', () => {
  const motionTokens = read('styles/ds/motion-tokens.css')
  assert.match(motionTokens, /--ds-duration-spring-ui:240ms;--ds-easing-spring-ui:cubic-bezier\(0\.22, 1\.12, 0\.36, 1\)/)
  assert.match(motionTokens, /--ds-duration-press:80ms;--ds-duration-release:180ms;/)
  assert.match(motionTokens, /--ds-duration-modal-in:220ms;--ds-duration-modal-out:150ms;--ds-easing-modal-in:cubic-bezier\(0\.16, 1, 0\.3, 1\)/)
  assert.match(motionTokens, /--ds-stagger-step:40ms;/)
  const motion = read('styles/ds/motion.css')
  assert.match(motion, /@keyframes ds-stagger-in \{ from \{ opacity: 0; translate: 0 10px; \} \}/)
  assert.match(motion, /\.ds-stagger > :nth-child\(n\+6\) \{ --ds-stagger-index: 5; \}/)
})

test('模态与弹层使用 220ms 入、150ms 出，背景 180ms 无弹跳', () => {
  const components = read('styles/ds/components.css')
  assert.match(components, /border-radius: var\(--ds-radius-4xl\)/)
  assert.match(components, /opacity: 0; transform: scale\(\.97\); transition: opacity var\(--ds-duration-modal-out\)/)
  assert.match(components, /@starting-style \{ dialog\.assetry-dialog\[open\] \{ opacity: 0; transform: translateY\(6px\) scale\(\.96\); \} \}/)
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
  assert.equal(snapToDefaultValue(13.2, { min: 10, max: 18, defaultValue: 13 }), 13)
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

test('主标题 30px / -0.03em / 1.12，正文行高 1.68-1.72', () => {
  const checks: Array<[string, RegExp]> = [
    ['components/SettingsModal.vue', /font-size: var\(--ds-text-display\); line-height: 1\.12; font-weight: var\(--ds-weight-bold\); letter-spacing: -0\.03em;/],
    ['components/AssetTreeStage.vue', /font-size: var\(--ds-text-display\); line-height: 1\.12;/],
    ['components/TriageDeckView.vue', /font-size: var\(--ds-text-display\); line-height: 1\.12; letter-spacing: -0\.03em;/],
    ['components/GalleryView.vue', /font-size: var\(--ds-text-display\); line-height: 1\.12; letter-spacing: -0\.03em;/],
    ['components/CollectionsFeed.vue', /font-size: var\(--ds-text-display\); line-height: 1\.12; letter-spacing: -0\.03em;/],
  ]
  for (const [rel, pattern] of checks) assert.match(read(rel), pattern, rel)
  assert.match(read('components/DocsWorkbench.vue'), /:deep\(\.md-h1\) \{ font-size: 32px; letter-spacing: -0\.03em; line-height: 1\.12; \}/)
  assert.match(read('components/DocsWorkbench.vue'), /font-size: 14px; line-height: 1\.72;/)
  assert.match(read('components/InspectorPanel.vue'), /line-height: 1\.68;/)
  assert.match(read('components/GalleryView.vue'), /line-height: 1\.7;/)
})

test('同心圆角与内外边距 1.5x：岛体/卡片/缩略图/预览/弹窗', () => {
  assert.match(read('App.vue'), /border-radius: var\(--ds-radius-3xl\);/)
  assert.match(read('components/SidebarNav.vue'), /\.account-card \{ margin: 12px; padding: 12px;[\s\S]*?border-radius: var\(--ds-radius-md\);/)
  assert.match(read('components/SidebarNav.vue'), /\.mount-actions \{[^}]*padding: 4px;[^}]*border-radius: var\(--ds-radius-md\);/)
  assert.match(read('components/SidebarNav.vue'), /\.mount-actions button \{[^}]*border-radius: var\(--ds-radius-xs\);/)
  assert.match(read('components/GalleryView.vue'), /\.card-media \{[^}]*border-radius: var\(--ds-radius-2xl\);/)
  assert.match(read('components/GalleryView.vue'), /\.asset-card\.is-list \{ display: flex;[^}]*padding: 8px;[^}]*border-radius: var\(--ds-radius-2xl\);/)
  assert.match(read('components/GalleryView.vue'), /\.asset-card\.is-list \.card-media \{[^}]*border-radius: var\(--ds-radius-md\);/)
  assert.match(read('components/CollectionsFeed.vue'), /\.post-card \{[^}]*gap: 8px; padding: 16px;[^}]*border-radius: var\(--ds-radius-4xl\);/)
  assert.match(read('components/TriageDeckView.vue'), /\.deck-face \{[^}]*gap: 8px;[^}]*padding: 16px;/)
  assert.match(read('components/InspectorPanel.vue'), /\.inspector-card \{ display: flex; flex-direction: column; gap: 8px; padding: 16px;[^}]*border-radius: var\(--ds-radius-4xl\);/)
  assert.match(read('components/InspectorPanel.vue'), /\.preview-hint \{[^}]*bottom: 8px; right: 8px;[^}]*border-radius: var\(--ds-radius-md\);/)
  assert.match(read('components/SettingsModal.vue'), /\.settings-card \{ padding: 24px;[^}]*gap: 16px;/)
  assert.match(read('components/SettingsModal.vue'), /\.settings-body \{[^}]*padding: 24px 32px 48px;[^}]*gap: 24px;/)
  assert.match(read('components/SettingsModal.vue'), /\.plugin-card \{[^}]*padding: 24px;[^}]*gap: 12px;/)
  assert.match(read('components/MiniPopoverView.vue'), /\.mini-shell \{[^}]*gap: 16px;[^}]*padding: 24px;/)
})

test('反白 Logo <=3 几何元素、无 .78 透明叠色、play 右移 6%', () => {
  const icons = read('components/IconSvg.vue')
  const logo = icons.match(/<template v-if="name === 'logo'">([\s\S]*?)<\/template>/)?.[1] ?? ''
  assert.ok(logo, '应存在 logo 图形')
  assert.equal((logo.match(/<(rect|path|circle)\b/g) ?? []).length, 3)
  assert.match(logo, /stroke-width="1\.85"/)
  assert.ok(!icons.includes('opacity: .78'))
  assert.match(icons, /name === 'play'[\s\S]*?transform="translate\(1\.1 0\)"/)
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

test('中文纯净与无光晕焦点：快速预览、1px 描边、无大写印章', () => {
  assert.ok(!read('components/InspectorPanel.vue').includes('Quick Look'))
  assert.match(read('components/TriageDeckView.vue'), /<kbd>Space<\/kbd>快速预览/)
  assert.ok(!read('components/TriageDeckView.vue').includes('text-transform: uppercase'))
  assert.match(read('components/TopToolbar.vue'), /\.search-shell:focus-within \{ border-color: var\(--ds-accent\); box-shadow: inset 0 0 0 1px var\(--ds-accent\); \}/)
  assert.ok(!read('styles/ds/motion.css').includes('transition: all'))
})

test('画廊卡片只保留一个关键角标，不叠多个左上角标', () => {
  const gallery = read('components/GalleryView.vue')
  const badges = gallery.match(/<div class="media-badges">([\s\S]*?)<\/div>/)?.[1] ?? ''
  assert.ok(badges)
  assert.equal((badges.match(/class="badge/g) ?? []).length, 2, '缺失与精选二选一，只渲染一个')
  assert.ok(!badges.includes('memberCount'))
  assert.ok(!badges.includes('hasVideo'))
})
