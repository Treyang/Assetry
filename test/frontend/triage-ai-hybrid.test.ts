import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  cancelHybridSearch, createHybridSearchState, flushHybridSearch,
  HYBRID_KEYWORD_DELAY_MS, HYBRID_SEMANTIC_DELAY_MS, isCurrentHybridResponse,
  tickHybridSearch, updateHybridSearch,
} from '../../frontend/src/utils/hybridSearch.ts'
import {
  appendAIActionNote, appendAIOutput, buildAIActionNoteDiff, insertAIOutput,
} from '../../frontend/src/utils/aiActions.ts'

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

test('AIActionPanel: 真取消链路（requestId + cancel/切条目/卸载均调用 cancelAIAction）', () => {
  const panel = readFileSync('frontend/src/components/AIActionPanel.vue', 'utf8')
  const client = readFileSync('frontend/src/api/client.ts', 'utf8')
  const ipc = readFileSync('frontend/src/types/ipc.ts', 'utf8')

  assert.ok(ipc.includes('requestId?: string'), 'RunAIActionReq 必须包含 requestId 字段')
  assert.ok(client.includes("callVoid('CancelAIAction'"), 'client.ts 必须暴露 cancelAIAction -> CancelAIAction')
  assert.ok(panel.includes('assetryClient.cancelAIAction('), 'AIActionPanel.vue 必须调用 assetryClient.cancelAIAction')
  assert.ok(panel.includes('requestId,'), 'AIActionPanel.vue 调用 runAIAction 时必须传入 requestId')
  assert.ok(/function resetResult\(\)[\s\S]*?cancelActiveRequest\(\)/.test(panel), '切换条目重置时必须取消在途 AI 请求')
  assert.ok(/function cancel\(\)[\s\S]*?cancelActiveRequest\(\)/.test(panel), '点击取消时必须取消在途 AI 请求')
  assert.ok(/onBeforeUnmount\([\s\S]*?cancelActiveRequest\(\)/.test(panel), '面板卸载时必须取消在途 AI 请求')
})
