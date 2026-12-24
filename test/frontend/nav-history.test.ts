import { test } from 'node:test'
import assert from 'node:assert/strict'
import { useNavHistory, type NavHistoryEntry } from '../../frontend/src/composables/useNavHistory.ts'

const makeEntry = (overrides: Partial<NavHistoryEntry> = {}): NavHistoryEntry => ({
  rail: 'library',
  scope: 'assets',
  mountUid: '',
  subPath: '',
  platform: '',
  scopePinned: false,
  assetsOnly: false,
  settingsOpen: false,
  settingsSection: 'general',
  pluginPage: null,
  ...overrides,
})

test('useNavHistory：前进/回退、去重与新分支截断', () => {
  const h = useNavHistory(makeEntry({ scope: 'assets' }))
  assert.equal(h.canBack.value, false)
  assert.equal(h.canForward.value, false)

  // 重复压栈被忽略
  h.push(makeEntry({ scope: 'assets' }))
  assert.equal(h.stack.value.length, 1)

  h.push(makeEntry({ rail: 'collections', scope: 'collections' }))
  h.push(makeEntry({ settingsOpen: true, settingsSection: 'appearance' }))
  assert.equal(h.canBack.value, true)
  assert.equal(h.canForward.value, false)

  const step1 = h.back()
  assert.equal(step1?.scope, 'collections')
  assert.equal(step1?.settingsOpen, false)
  assert.equal(h.canForward.value, true)

  const step2 = h.back()
  assert.equal(step2?.scope, 'assets')
  assert.equal(h.canBack.value, false)
  assert.equal(h.back(), null)

  const fwd = h.forward()
  assert.equal(fwd?.scope, 'collections')

  // 在中间位置导航到新页会截断前进栈
  h.push(makeEntry({ rail: 'folders', scope: 'mount', mountUid: 'm-1' }))
  assert.equal(h.canForward.value, false)
  assert.equal(h.stack.value.length, 3)
  assert.equal(h.current.value?.mountUid, 'm-1')
})
