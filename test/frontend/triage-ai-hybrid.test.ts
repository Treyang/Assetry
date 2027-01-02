import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import test from 'node:test'
import {
  cancelHybridSearch, createHybridSearchState, flushHybridSearch,
  HYBRID_KEYWORD_DELAY_MS, HYBRID_SEMANTIC_DELAY_MS, isCurrentHybridResponse,
  tickHybridSearch, updateHybridSearch,
} from '../../frontend/src/utils/hybridSearch.ts'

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

test('P0-A 减负守卫：AI 三动作、规则试跑与每日重温已彻底移除，仅保留极简模型设置与收藏自动摘要', () => {
  for (const retired of [
    'frontend/src/components/AIActionPanel.vue',
    'frontend/src/utils/aiActions.ts',
    'frontend/src/components/RediscoverStrip.vue',
  ]) {
    assert.equal(existsSync(retired), false, `退役文件不得重新出现：${retired}`)
  }

  const settings = readFileSync('frontend/src/components/SettingsModal.vue', 'utf8')
  const inspector = readFileSync('frontend/src/components/InspectorPanel.vue', 'utf8')
  const docs = readFileSync('frontend/src/components/DocsWorkbench.vue', 'utf8')
  const app = readFileSync('frontend/src/App.vue', 'utf8')
  const client = readFileSync('frontend/src/api/client.ts', 'utf8')
  const ipc = readFileSync('frontend/src/types/ipc.ts', 'utf8')

  for (const required of ['Base URL', 'API Key', '默认模型', '测试连通', 'ai-model-drawer-panel', 'secret-toggle', 'eye-off', '收藏夹自动标题与概要', '补生成收藏夹摘要', '外部文本嵌入模型', '保存模型设置']) {
    assert.ok(settings.includes(required), `极简模型设置页缺少必要入口：${required}`)
  }
  for (const forbidden of ['模型与规则', '启用模型池', '自定义 AI 规则', '抓取并试跑', '添加提供方', '功能绑定', '内容总结', '智能翻译', '提炼要点', '内容蒸馏', 'preset-bar', 'applyProviderPreset']) {
    assert.ok(!settings.includes(forbidden), `极简模型设置页不得残留已移除控制台项或预设覆盖按钮：${forbidden}`)
  }
  // 详情页精简守卫：顶部合并文件信息、两行标签折叠+三箭头符号、悬停展开变蓝备注与 OCR 二次排版
  assert.ok(inspector.includes('class="asset-meta-row"') && !inspector.includes('class="inspector-section metadata-section"'), '详情页应将尺寸/大小/更新合并在标题下方，不再在底部重复文件信息区')
  assert.ok(inspector.includes('class="tag-fold-btn"') && inspector.includes('name="chevrons-triple-down"') && inspector.includes('hasOverflowTags'), '标签区应支持默认折叠两行并通过三箭头符号展开')
  assert.ok(inspector.includes('class="note-bracket-field"') && inspector.includes("'is-filled': hasNote") && inspector.includes('noteExpanded'), '备注区应收敛为单行括号输入框，填写后变蓝且悬停/聚焦展开')
  assert.ok(inspector.includes('formatOCRParagraphs('), '识别文字展示应接入 OCR 二次排版')
  for (const src of [inspector, docs, app, client, ipc]) {
    for (const sym of ['AIActionPanel', 'RediscoverStrip', 'RunAIAction', 'CancelAIAction', 'ApplyAIActionNote', 'SaveAIActionMarkdown', 'RunAIRuleTrial', 'ApplyAIRuleTrial', 'GetRediscover', 'DismissRediscover']) {
      assert.ok(!src.includes(sym), `前端不得残留已退役符号：${sym}`)
    }
  }
  assert.ok(client.includes("StartAISummaryBackfill"), '收藏夹自动标题与概要补生成入口必须保留')

  // 硬红线：V6 SQLite item_triage 冻结建表 DDL 不得被删除，仅停止业务读写
  const schema = readFileSync('internal/core/schema/sqlite_repo.go', 'utf8')
  const storeOps = readFileSync('internal/core/store_ops.go', 'utf8')
  assert.ok(schema.includes('CREATE TABLE IF NOT EXISTS item_triage'), '冻结的 V6 item_triage 迁移 DDL 必须完整保留')
  assert.ok(!storeOps.includes('RediscoverItems') && !storeOps.includes('DismissRediscover'), 'core 业务层不得残留每日重温接口')
})
