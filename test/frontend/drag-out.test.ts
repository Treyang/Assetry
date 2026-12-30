import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { createItemDragController, resolveDragItemIds, type DragOutPayload } from '../../frontend/src/composables/useItemDragOut.ts'

const SRC_ROOT = path.resolve(import.meta.dirname, '../../frontend/src')
const readSrc = (rel: string) => fs.readFileSync(path.join(SRC_ROOT, rel), 'utf8')

test('resolveDragItemIds：单选与多选拖出原文件列表', () => {
  assert.deepEqual(resolveDragItemIds('a'), ['a'])
  assert.deepEqual(resolveDragItemIds('a', new Set(['b', 'c'])), ['a'])
  assert.deepEqual(resolveDragItemIds('b', new Set(['b', 'c'])), ['b', 'c'])
  assert.deepEqual(resolveDragItemIds('  '), [])
})

test('createItemDragController：阈值拦截、单次触发、取消清理与按钮守卫', () => {
  const calls: DragOutPayload[] = []
  const ctrl = createItemDragController({ startDrag: (p) => calls.push(p), thresholdPx: 6 })

  // 非主键或触控不启动
  assert.equal(ctrl.onPointerDown({ button: 2, clientX: 10, clientY: 10 }, { itemId: '1' }), false)
  assert.equal(ctrl.onPointerDown({ button: 0, pointerType: 'touch', clientX: 10, clientY: 10 }, { itemId: '1' }), false)

  // 卡片内部按钮默认不劫持拖拽；预览容器 allowButton=true 允许拖出
  const nestedBtn = { closest: (sel: string) => sel.includes('button') ? {} : null } as unknown as EventTarget
  assert.equal(ctrl.onPointerDown({ button: 0, clientX: 10, clientY: 10, target: nestedBtn }, { itemId: '1' }), false)
  assert.equal(ctrl.onPointerDown({ button: 0, clientX: 10, clientY: 10, target: nestedBtn }, { itemId: '1', allowButton: true }), true)
  ctrl.onPointerUp()

  // 小幅点击移动 (<6px) 不触发拖出
  assert.equal(ctrl.onPointerDown({ button: 0, clientX: 10, clientY: 10, pointerId: 1 }, { itemId: 'a', selectedIds: new Set(['a', 'b']), width: 200, height: 150 }), true)
  assert.equal(ctrl.onPointerMove({ clientX: 13, clientY: 12, buttons: 1, pointerId: 1 }), false)
  assert.equal(calls.length, 0)

  // 超过阈值触发一次，继续移动不重复触发
  assert.equal(ctrl.onPointerMove({ clientX: 20, clientY: 10, buttons: 1, pointerId: 1 }), true)
  assert.equal(ctrl.onPointerMove({ clientX: 60, clientY: 30, buttons: 1, pointerId: 1 }), false)
  assert.deepEqual(calls, [{ itemIds: ['a', 'b'], width: 200, height: 150 }])

  // 松开左键后移动应自动取消
  ctrl.onPointerUp()
  assert.equal(ctrl.onPointerDown({ button: 0, clientX: 0, clientY: 0, pointerId: 2 }, { itemId: 'z' }), true)
  assert.equal(ctrl.onPointerMove({ clientX: 20, clientY: 0, buttons: 0, pointerId: 2 }), false)
  assert.equal(ctrl.isActive(), false)
  assert.equal(calls.length, 1)
})

test('界面守卫：所有预览与缩略图禁止 WebView 原生低清图拖出，核心视图已接原生原文件拖出', () => {
  for (const rel of ['components/GalleryView.vue', 'components/CollectionsFeed.vue', 'components/InspectorPanel.vue']) {
    const code = readSrc(rel)
    assert.ok(code.includes('useItemDragOut'), `${rel} 应接入 useItemDragOut 原生原文件拖出`)
    assert.ok(code.includes('@dragstart.prevent'), `${rel} 应拦截原生低清缩略图 dragstart`)
    assert.ok(code.includes('draggable: false') || code.includes('draggable="false"'), `${rel} 缩略图 img 应设 draggable=false`)
  }
  for (const rel of ['components/DocsWorkbench.vue', 'components/RediscoverStrip.vue', 'components/SimilarItemsSection.vue', 'components/MiniPopoverView.vue', 'components/AssetVersionStrip.vue']) {
    const code = readSrc(rel)
    assert.ok(code.includes('draggable: false') || code.includes('draggable="false"'), `${rel} 图片应禁用原生缩略图拖拽`)
  }
})
