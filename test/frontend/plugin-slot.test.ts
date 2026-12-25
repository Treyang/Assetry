// 前端纯逻辑单测（017 M2-B）：插件槽矩形钳制、模态抑制判据、上报去重、
// mountViews / inspectorSections 匹配过滤与权限审批判据。零 npm 依赖直跑 node --test。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  clampSlotRect,
  enabledSidebarPages,
  inspectorSectionHeight,
  matchInspectorSections,
  matchMountViews,
  mergeCornerRadii,
  permissionLabel,
  pluginNeedsApproval,
  shouldReportSlot,
  slotVisible,
} from '../../frontend/src/utils/pluginSlot.ts'
import type { MountDTO, PluginInfoDTO } from '../../frontend/src/types/ipc.ts'

function plugin(partial: Partial<PluginInfoDTO>): PluginInfoDTO {
  return {
    id: 'dev.test.x',
    name: '测试插件',
    version: '1.0.0',
    source: 'external',
    enabled: true,
    needsReapproval: false,
    permissions: [],
    grantedPermissions: [],
    sidebarPages: [],
    mountViews: [],
    inspectorSections: [],
    notchEntries: [],
    ...partial,
  }
}

function mount(partial: Partial<MountDTO>): MountDTO {
  return {
    uid: 'M1',
    name: '资料夹',
    rootPath: '/tmp/x',
    kind: 'user',
    capability: 'read_write',
    state: 'online',
    itemCount: 3,
    viewMode: 'gallery',
    isSystem: false,
    ...partial,
  }
}

test('clampSlotRect：负坐标截断、越界钳制、零宽高不可见', () => {
  assert.deepEqual(
    clampSlotRect({ top: -20, left: -30, width: 200, height: 100 }, { width: 800, height: 600 }),
    { x: 0, y: 0, width: 170, height: 80, inViewport: true },
  )
  assert.deepEqual(
    clampSlotRect({ top: 550, left: 700, width: 300, height: 200 }, { width: 800, height: 600 }),
    { x: 700, y: 550, width: 100, height: 50, inViewport: true },
  )
  const outside = clampSlotRect({ top: 700, left: 900, width: 100, height: 50 }, { width: 800, height: 600 })
  assert.equal(outside.inViewport, false)
  assert.equal(outside.width, 0)
  const zero = clampSlotRect({ top: 10, left: 10, width: 0, height: 40 }, { width: 800, height: 600 })
  assert.equal(zero.inViewport, false)
})

test('slotVisible：模态打开时必须抑制（suppressed 优先于矩形）', () => {
  const clamped = clampSlotRect({ top: 10, left: 10, width: 100, height: 100 }, { width: 800, height: 600 })
  assert.equal(slotVisible(false, clamped), true)
  assert.equal(slotVisible(true, clamped), false)
  const outside = clampSlotRect({ top: 900, left: 10, width: 100, height: 100 }, { width: 800, height: 600 })
  assert.equal(slotVisible(false, outside), false)
})

test('shouldReportSlot：微抖去重，身份/可见性变化必报', () => {
  const base = { pluginId: 'dev.test.x', pageId: 'board', page: 'board.html', x: 100, y: 50, width: 640, height: 480, visible: true }
  assert.equal(shouldReportSlot(null, base), true)
  assert.equal(shouldReportSlot(base, { ...base }), false)
  assert.equal(shouldReportSlot(base, { ...base, x: 100.004 }), false) // 亚像素微抖
  assert.equal(shouldReportSlot(base, { ...base, x: 101 }), true)
  assert.equal(shouldReportSlot(base, { ...base, visible: false }), true)
  assert.equal(shouldReportSlot(base, { ...base, itemId: 'ITEM1' }), true)
  assert.equal(shouldReportSlot({ ...base, itemId: 'ITEM1' }, { ...base, itemId: 'ITEM1' }), false)
  assert.equal(shouldReportSlot(base, { ...base, page: 'mini.html' }), true)
  assert.equal(shouldReportSlot(base, { ...base, radii: [0, 0, 14, 0] }), true)
  assert.equal(shouldReportSlot({ ...base, radii: [0, 0, 14, 0] }, { ...base, radii: [0, 0, 14, 0] }), false)
})

test('clampSlotRect 祖先裁剪与 mergeCornerRadii 圆角继承', () => {
  assert.deepEqual(
    clampSlotRect(
      { top: 100, left: 220, width: 500, height: 400 },
      { width: 1000, height: 700 },
      { top: 120, left: 240, right: 600, bottom: 450 },
    ),
    { x: 240, y: 120, width: 360, height: 330, inViewport: true },
  )
  assert.deepEqual(
    mergeCornerRadii([0, 0, 0, 0], [14, 14, 14, 14], [false, false, true, false]),
    [0, 0, 14, 0],
  )
  assert.deepEqual(
    mergeCornerRadii([12, 12, 12, 12], [14, 14, 14, 14], [false, false, true, true]),
    [12, 12, 14, 14],
  )
})

test('enabledSidebarPages：只展开已启用且无加载错误插件的侧栏页', () => {
  const plugins = [
    plugin({ sidebarPages: [{ id: 'board', title: '便签板', page: 'board.html' }] }),
    plugin({ id: 'dev.test.off', enabled: false, sidebarPages: [{ id: 'x', title: 'X', page: 'x.html' }] }),
    plugin({ id: 'dev.test.err', loadError: '坏了', sidebarPages: [{ id: 'y', title: 'Y', page: 'y.html' }] }),
  ]
  const entries = enabledSidebarPages(plugins)
  assert.equal(entries.length, 1)
  assert.equal(entries[0].key, 'dev.test.x/board')
  assert.equal(entries[0].title, '便签板')
})

test('matchMountViews：templates/kinds 双条件过滤', () => {
  const plugins = [
    plugin({
      mountViews: [
        { id: 'any', title: '任意', page: 'a.html' },
        { id: 'docsOnly', title: '文档', page: 'd.html', match: { templates: ['docs'] } },
        { id: 'textOnly', title: '文本', page: 't.html', match: { kinds: ['text'] } },
        { id: 'inboxOnly', title: '收件箱', page: 'i.html', match: { templates: ['system_inbox'] } },
      ],
    }),
    plugin({ id: 'dev.test.off', enabled: false, mountViews: [{ id: 'z', title: 'Z', page: 'z.html' }] }),
  ]
  // docs 视图 + 文本条目：any/docsOnly/textOnly 命中，收件箱视图不命中。
  const docsMount = mount({ viewMode: 'docs' })
  assert.deepEqual(
    matchMountViews(plugins, docsMount, ['text', 'image']).map((v) => v.viewId),
    ['any', 'docsOnly', 'textOnly'],
  )
  // gallery 视图且无条目类型信息：docsOnly 与 textOnly 均不命中。
  assert.deepEqual(
    matchMountViews(plugins, mount({ viewMode: 'gallery' }), []).map((v) => v.viewId),
    ['any'],
  )
  // 收件箱 kind 命中 inboxOnly（templates 与挂载 kind 比对）。
  assert.deepEqual(
    matchMountViews(plugins, mount({ kind: 'system_inbox', viewMode: 'docs' }), ['text']).map((v) => v.viewId),
    ['any', 'docsOnly', 'textOnly', 'inboxOnly'],
  )
  assert.deepEqual(matchMountViews(plugins, null), [])
})

test('matchInspectorSections：kinds 直配 + exts 归一化比对', () => {
  const plugins = [
    plugin({
      inspectorSections: [
        { id: 'all', title: '全部', page: 'a.html' },
        { id: 'md', title: 'Markdown', page: 'm.html', match: { exts: ['md'] } },
        { id: 'img', title: '图片', page: 'i.html', match: { kinds: ['image'] } },
      ],
    }),
  ]
  assert.deepEqual(
    matchInspectorSections(plugins, { kind: 'text', ext: '.md' }).map((s) => s.sectionId),
    ['all', 'md'],
  )
  assert.deepEqual(
    matchInspectorSections(plugins, { kind: 'image', ext: 'png' }).map((s) => s.sectionId),
    ['all', 'img'],
  )
  assert.deepEqual(matchInspectorSections(plugins, null), [])
})

test('inspectorSectionHeight：自适应高度钳制在声明区间内，缺省 220', () => {
  assert.equal(inspectorSectionHeight({}), 220)
  assert.equal(inspectorSectionHeight({ height: { min: 120, max: 320 } }, 500), 320)
  assert.equal(inspectorSectionHeight({ height: { min: 120, max: 320 } }, 40), 120)
  assert.equal(inspectorSectionHeight({ height: { min: 120, max: 320 } }, 200), 200)
  assert.equal(inspectorSectionHeight({ height: { min: 300 } }, 100), 300)
})

test('pluginNeedsApproval 与 permissionLabel', () => {
  assert.equal(pluginNeedsApproval(plugin({ enabled: false })), true) // 外部首次启用
  assert.equal(pluginNeedsApproval(plugin({ enabled: false, source: 'builtin' })), false) // 内置直接启停
  assert.equal(pluginNeedsApproval(plugin({ enabled: false, source: 'builtin', needsReapproval: true })), true) // 扩权重批
  assert.equal(pluginNeedsApproval(plugin({ enabled: true, needsReapproval: true })), false) // 已启用不弹
  assert.equal(pluginNeedsApproval(plugin({ enabled: false, loadError: 'x' })), false) // 加载失败不可启
  assert.match(permissionLabel('kv:own'), /私有状态/)
  assert.match(permissionLabel('assets:write'), /新建文本/)
  assert.match(permissionLabel('notch:badge'), /角标/)
  assert.match(permissionLabel('assets:read'), /相对路径|绝对路径/)
  assert.match(permissionLabel('unknown:perm'), /使用/)
})
