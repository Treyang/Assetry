import { test } from 'node:test'
import assert from 'node:assert/strict'
import { rankTagsForItem } from '../../frontend/src/utils/tagRank.ts'

test('rankTagsForItem：复用全库已有标签，最相关排在最前、最不相关排在最后', () => {
  const result = rankTagsForItem(
    {
      title: '松树光影写生',
      note: '想用于秋冬封面排版',
      ocrText: '',
      aiSummary: '一幅关于自然植物与树影层次的插画',
      postText: '',
      tags: ['树'],
      suggestedTags: ['自然'],
    },
    [
      { tag: '发票', count: 20 },
      { tag: '封面', count: 3 },
      { tag: '树', count: 1 },
      { tag: '自然', count: 2 },
      { tag: 'UI', count: 12 },
      { tag: '归档旧签', count: 99 },
    ],
    { aliases: { 树: ['松树'] }, archived: { 归档旧签: true } },
  )

  const names = result.map((r) => r.tag)
  assert.ok(!names.includes('归档旧签'), '已归档且未选中的标签不展示')
  assert.equal(names[0], '自然', '后端推荐且摘要命中的标签排最前')
  assert.equal(names[1], '树', '标题命中别名（松树）的标签紧随其后')
  assert.equal(names[2], '封面', '备注命中的标签高于无关标签')
  assert.ok(names.indexOf('UI') > names.indexOf('封面') && names.indexOf('发票') > names.indexOf('封面'), '无关标签排在后面')
  assert.equal(result.find((r) => r.tag === '树')?.selected, true)
  assert.equal(result.find((r) => r.tag === '封面')?.selected, false)
})

test('rankTagsForItem：点击切换不会因已选中状态改变位置（保留原相关性顺序），且兼容刚创建尚未刷新池的新标签', () => {
  const base = {
    title: '普通图片',
    note: '',
    ocrText: '',
    aiSummary: '',
    postText: '',
    suggestedTags: [],
  }
  const all = [
    { tag: '高频', count: 10 },
    { tag: '中频', count: 5 },
    { tag: '低频', count: 1 },
  ]
  const before = rankTagsForItem({ ...base, tags: [] }, all).map((r) => r.tag)
  const after = rankTagsForItem({ ...base, tags: ['低频'] }, all).map((r) => r.tag)
  assert.deepEqual(after, before, '切换选中状态不应跳动位置，方便连续点选或取消')

  const withFresh = rankTagsForItem({ ...base, tags: ['刚新建'] }, all)
  assert.ok(withFresh.some((r) => r.tag === '刚新建' && r.selected), '刚新建的标签即使未出现在 allTags 也必须保留并标记选中')
})
