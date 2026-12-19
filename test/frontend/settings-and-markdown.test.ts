// 前端回归单测（017 审查清零）：设置窗挂线只读视图不得在渲染期回写偏好（死循环根因），
// Markdown 任务列表与表格样式类名接线。零 npm 依赖，node --test 直跑 TS 纯函数。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  normalizeNotchLine,
  notchLineEntryEnabled,
  notchLineEntryStyle,
} from '../../frontend/src/api/client.ts'
import type { NotchLinePrefsDTO } from '../../frontend/src/types/ipc.ts'

function sampleLine(): NotchLinePrefsDTO {
  return {
    entries: [
      { key: 'builtin:journal', enabled: false, order: 1 },
      { key: 'builtin:main', enabled: true, order: 0 },
    ],
    styleOverrides: {
      'entry:builtin:journal': { size: 'L', skin: 'charcoal', accent: '#112233' },
    },
    defaultItemSize: 'S',
    defaultItemSkin: 'capsule',
    pins: ['u1'],
    dismissed: ['u2'],
    clearedAt: 42,
  }
}

test('normalizeNotchLine 反复调用不修改入参且结果恒等', () => {
  const input = sampleLine()
  const snapshot = JSON.stringify(input)
  let first = normalizeNotchLine(input)
  for (let i = 0; i < 50; i++) {
    const next = normalizeNotchLine(input)
    assert.deepEqual(next, first, `第 ${i} 次归一结果应恒等`)
    first = next
  }
  assert.equal(JSON.stringify(input), snapshot, '归一化严禁修改入参对象')
  assert.deepEqual(normalizeNotchLine(undefined), normalizeNotchLine(null))
})

test('挂线只读辅助反复读取不修改归一视图', () => {
  const line = normalizeNotchLine(sampleLine())
  const snapshot = JSON.stringify(line)
  const desc = {
    key: 'builtin:journal',
    defaultStyle: { size: 'M' as const, skin: 'minimal' as const, accent: '' },
  }
  for (let i = 0; i < 50; i++) {
    assert.equal(notchLineEntryEnabled(line, 'builtin:journal'), false)
    assert.equal(notchLineEntryEnabled(line, 'builtin:main'), true)
    assert.equal(notchLineEntryEnabled(line, 'builtin:missing'), true, '无条目偏好缺省启用')
    const style = notchLineEntryStyle(line, desc)
    assert.equal(style.size, 'L')
    assert.equal(style.skin, 'charcoal')
    assert.equal(style.accent, '#112233')
  }
  assert.equal(JSON.stringify(line), snapshot, '只读辅助严禁修改视图')
})

test('SettingsModal 模板区严禁渲染期回写辅助', () => {
  const source = readFileSync(new URL('../../frontend/src/components/SettingsModal.vue', import.meta.url), 'utf8')
  const templateAt = source.indexOf('<template>')
  assert.ok(templateAt > 0, '应含模板区')
  const template = source.slice(templateAt)
  assert.ok(!template.includes('ensureNotchLine()'), '模板严禁调用 ensureNotchLine（渲染期回写死循环）')
  assert.ok(!template.includes('ensureCapturePrefs()'), '模板严禁调用 ensureCapturePrefs（只走 computed setter）')
  assert.ok(source.includes('const notchLine = computed'), '应有纯只读 notchLine computed')
  assert.ok(source.includes('v-model="defaultItemSize"'), '默认尺寸应走 getter+setter computed')
  assert.ok(!source.includes('TILE_SKIN_OPTIONS'), '024 已统一 Tendedero 磨砂玻璃衣夹卡，不应残留旧 4 皮肤选择器')
  assert.ok(source.includes('const appearance = computed(() => resolveTheme(preferences.value))'), '外观应通过纯函数归一读取')
  assert.ok(source.includes('preferences.value.themeMode = value'), '明暗模式应写入 themeMode')
  assert.ok(source.includes('preferences.value.accentTone = value'), '色点选择应写入 accentTone')
  assert.ok(source.includes("preferences.value.accentTone = 'custom'"), '自定义颜色应写入 custom 语义')
  assert.ok(!source.includes('THEME_PRESETS'), '旧主题卡片应彻底移除')
})

test('Markdown 任务项类名与表格防折行样式已接线', () => {
  const preview = readFileSync(new URL('../../frontend/src/components/MarkdownPreview.ts', import.meta.url), 'utf8')
  assert.ok(preview.includes("class: 'md-task-item'"), '任务列表项应带 md-task-item 类')
  const docs = readFileSync(new URL('../../frontend/src/components/DocsWorkbench.vue', import.meta.url), 'utf8')
  const flatDocs = docs.replace(/:deep\(([^)]*)\)/g, '$1')
  assert.ok(/\.md-task-item\s*\{[^}]*list-style:\s*none/.test(flatDocs), '任务项应清除列表标记')
  assert.ok(/\.md-task-item\s*\{[^}]*display:\s*flex/.test(flatDocs), '任务项应 flex 同行排布')
  assert.ok(/\.md-table th[^}]*white-space:\s*nowrap/.test(flatDocs), '表格单元格应禁止折行')
})
