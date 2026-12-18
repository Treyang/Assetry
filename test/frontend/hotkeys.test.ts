import test from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_HOTKEYS_PREFS,
  acceleratorFromKeyEvent,
  findDuplicateHotkey,
  formatAcceleratorMac,
  normalizeHotkeysPrefs,
} from '../../frontend/src/utils/hotkeys.ts'

test('hotkeys: macOS 符号格式化与默认值归一不修改入参', () => {
  assert.equal(formatAcceleratorMac('CmdOrCtrl+Shift+K'), '⌘⇧K')
  assert.equal(formatAcceleratorMac('Alt+Shift+Space'), '⌥⇧Space')
  assert.equal(formatAcceleratorMac('Ctrl+Alt+F12'), '⌃⌥F12')
  assert.equal(formatAcceleratorMac(''), '未设置')

  const input = {
    quickSearch: { enabled: false, accelerator: 'Alt+Shift+F' },
    quickNote: { enabled: true, accelerator: '' },
    toggleNotch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+L' },
  }
  const snapshot = JSON.stringify(input)
  const norm = normalizeHotkeysPrefs(input)
  assert.equal(JSON.stringify(input), snapshot, '只读归一不得修改原对象')
  assert.equal(norm.quickSearch.enabled, false)
  assert.equal(norm.quickSearch.accelerator, 'Alt+Shift+F')
  assert.equal(norm.quickNote.accelerator, DEFAULT_HOTKEYS_PREFS.quickNote.accelerator)
})

test('hotkeys: keydown 录入支持 Option 物理键码并拦截无修饰或纯 Shift 键', () => {
  // macOS 下按住 Option+Shift+K 时 ev.key 会变成 /˚，必须靠 code=KeyK 正确还原
  assert.deepEqual(
    acceleratorFromKeyEvent({ key: '', code: 'KeyK', metaKey: false, ctrlKey: false, altKey: true, shiftKey: true }),
    { accelerator: 'Alt+Shift+K' },
  )
  assert.deepEqual(
    acceleratorFromKeyEvent({ key: 'k', code: 'KeyK', metaKey: true, ctrlKey: false, altKey: false, shiftKey: true }),
    { accelerator: 'CmdOrCtrl+Shift+K' },
  )
  // 单独按修饰键返回空串不报错
  assert.deepEqual(
    acceleratorFromKeyEvent({ key: 'Meta', code: 'MetaLeft', metaKey: true, ctrlKey: false, altKey: false, shiftKey: false }),
    { accelerator: '' },
  )
  // 仅 Shift+K 必须拦截，防止劫持打字
  const shiftOnly = acceleratorFromKeyEvent({ key: 'K', code: 'KeyK', metaKey: false, ctrlKey: false, altKey: false, shiftKey: true })
  assert.equal(shiftOnly.accelerator, '')
  assert.match(shiftOnly.error ?? '', /修饰键|⌘/)
})

test('hotkeys: 重复启用键位拦截，关闭态不误报冲突', () => {
  assert.equal(findDuplicateHotkey(DEFAULT_HOTKEYS_PREFS), null)
  const dup = {
    quickSearch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+K' },
    quickNote: { enabled: true, accelerator: 'CmdOrCtrl+Shift+K' },
    toggleNotch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+L' },
  }
  assert.match(findDuplicateHotkey(dup) ?? '', /重复/)
  assert.equal(findDuplicateHotkey({ ...dup, quickNote: { enabled: false, accelerator: 'CmdOrCtrl+Shift+K' } }), null)
})
