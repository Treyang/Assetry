import assert from 'node:assert/strict'
import test from 'node:test'
import {
  isTriageInputTarget, nextTriageIndex, popTriageUndo, pushTriageUndo, reduceTriageKey,
} from '../../frontend/src/utils/triage.ts'
import {
  cancelHybridSearch, createHybridSearchState, flushHybridSearch,
  HYBRID_KEYWORD_DELAY_MS, HYBRID_SEMANTIC_DELAY_MS, isCurrentHybridResponse,
  tickHybridSearch, updateHybridSearch,
} from '../../frontend/src/utils/hybridSearch.ts'
import {
  appendAIActionNote, appendAIOutput, buildAIActionNoteDiff, insertAIOutput,
} from '../../frontend/src/utils/aiActions.ts'

const baseCtx = {
  active: true, modalOpen: false, editing: false, hasCurrent: true,
  currentItemId: 'item-42', canUndo: true, readOnly: false,
}

test('triage: P/H/J/K/Arrow/Space/Cmd+Z 归约与输入法/50ms 组字保护/输入框/弹窗屏蔽', () => {
  assert.deepEqual(reduceTriageKey({ key: 'p' }, baseCtx), { kind: 'keep', itemId: 'item-42' })
  assert.deepEqual(reduceTriageKey({ key: 'H' }, baseCtx), { kind: 'snooze', itemId: 'item-42', days: 3 })
  assert.deepEqual(reduceTriageKey({ key: 'j' }, baseCtx), { kind: 'next' })
  assert.deepEqual(reduceTriageKey({ key: 'ArrowRight' }, baseCtx), { kind: 'next' })
  assert.deepEqual(reduceTriageKey({ key: 'k' }, baseCtx), { kind: 'previous' })
  assert.deepEqual(reduceTriageKey({ key: 'ArrowLeft' }, baseCtx), { kind: 'previous' })
  assert.deepEqual(reduceTriageKey({ key: ' ' }, baseCtx), { kind: 'preview' })
  assert.deepEqual(reduceTriageKey({ key: 'z', metaKey: true }, baseCtx), { kind: 'undo' })

  // IME 组字、50ms 结束窗口、输入框焦点与模态开启必须屏蔽全部单键
  assert.deepEqual(reduceTriageKey({ key: 'p', isComposing: true }, baseCtx), { kind: 'ignored' })
  assert.deepEqual(reduceTriageKey({ key: 'p', keyCode: 229 }, baseCtx), { kind: 'ignored' })
  assert.deepEqual(
    reduceTriageKey({ key: 'p' }, { ...baseCtx, compositionEndedAt: 1000, eventTimeStamp: 1020 }),
    { kind: 'ignored' },
  )
  assert.deepEqual(reduceTriageKey({ key: 'p' }, { ...baseCtx, editing: true }), { kind: 'ignored' })
  assert.deepEqual(reduceTriageKey({ key: 'h' }, { ...baseCtx, modalOpen: true }), { kind: 'ignored' })
  assert.equal(isTriageInputTarget({ tagName: 'INPUT' }), true)
  assert.equal(isTriageInputTarget({ tagName: 'TEXTAREA' }), true)
  assert.equal(isTriageInputTarget({ isContentEditable: true }), true)
  assert.equal(isTriageInputTarget({ tagName: 'DIV' }), false)

  // 只读态返回 readonly 提示而非执行写操作，浏览键保持可用
  assert.deepEqual(reduceTriageKey({ key: 'p' }, { ...baseCtx, readOnly: true }), { kind: 'readonly' })
  assert.deepEqual(reduceTriageKey({ key: 'h' }, { ...baseCtx, readOnly: true }), { kind: 'readonly' })
  assert.deepEqual(reduceTriageKey({ key: 'j' }, { ...baseCtx, readOnly: true }), { kind: 'next' })
})

test('triage: 游标边界与撤回栈 LIFO 和容量上限', () => {
  assert.equal(nextTriageIndex(0, 3, -1), 0)
  assert.equal(nextTriageIndex(0, 3, 1), 1)
  assert.equal(nextTriageIndex(2, 3, 1), 2)
  assert.equal(nextTriageIndex(0, 0, 1), 0)

  let stack = pushTriageUndo([], { kind: 'asset', itemIds: ['1'], prevIndex: 0 }, 2)
  stack = pushTriageUndo(stack, { kind: 'snooze', itemIds: ['2'], prevIndex: 1 }, 2)
  stack = pushTriageUndo(stack, { kind: 'asset', itemIds: ['3'], prevIndex: 2 }, 2)
  assert.equal(stack.length, 2)
  const first = popTriageUndo(stack)
  assert.deepEqual(first.entry, { kind: 'asset', itemIds: ['3'], prevIndex: 2 })
  assert.equal(first.stack.length, 1)
})

test('hybridSearch: 120ms 关键词首出 + 300ms 语义重排 + 回车直达 + 过期丢弃', () => {
  let state = createHybridSearchState()
  state = updateHybridSearch(state, { query: '本地素材', semanticEnabled: true, filterKey: 'all' }, 1000)

  const early = tickHybridSearch(state, 1000 + HYBRID_KEYWORD_DELAY_MS - 1)
  assert.equal(early.dispatches.length, 0)

  const kwTick = tickHybridSearch(early.state, 1000 + HYBRID_KEYWORD_DELAY_MS)
  assert.equal(kwTick.dispatches.length, 1)
  assert.equal(kwTick.dispatches[0].mode, 'keyword')
  assert.equal(isCurrentHybridResponse(kwTick.state, kwTick.dispatches[0]), true)

  const hyTick = tickHybridSearch(kwTick.state, 1000 + HYBRID_SEMANTIC_DELAY_MS)
  assert.equal(hyTick.dispatches.length, 1)
  assert.equal(hyTick.dispatches[0].mode, 'hybrid')

  // 查询变更推进代次，旧语义响应必须被判为过期
  const nextState = updateHybridSearch(hyTick.state, { query: '本地素材 管理', semanticEnabled: true, filterKey: 'all' }, 2000)
  assert.equal(isCurrentHybridResponse(nextState, hyTick.dispatches[0]), false)

  // 回车立即触发当前待发阶段（未发首段时 keyword + hybrid 一并冲刷，之后无待发项）
  const flushed = flushHybridSearch(nextState)
  assert.deepEqual(flushed.dispatches.map((d) => d.mode), ['keyword', 'hybrid'])
  assert.equal(tickHybridSearch(flushed.state, 9999).dispatches.length, 0)

  // 关闭语义时回车只发 keyword
  const kwOnly = updateHybridSearch(cancelHybridSearch(flushed.state), { query: '测试', semanticEnabled: false, filterKey: 'all' }, 3000)
  const kwFlushed = flushHybridSearch(kwOnly)
  assert.deepEqual(kwFlushed.dispatches.map((d) => d.mode), ['keyword'])
})

test('aiActions: 备注 Diff 拼接与编辑器插入/追加', () => {
  assert.equal(appendAIActionNote('', '结论一'), '结论一')
  assert.equal(appendAIActionNote('原有备注', '新增摘要'), '原有备注\n\n新增摘要')
  const diff = buildAIActionNoteDiff('第一行', 'AI 摘要')
  assert.deepEqual(diff, [
    { kind: 'same', text: '第一行' },
    { kind: 'added', text: 'AI 摘要' },
  ])
  assert.equal(insertAIOutput('hello world', 'assetry', 6, 11), 'hello assetry')
  assert.equal(appendAIOutput('正文', '附注'), '正文\n\n附注')
})
