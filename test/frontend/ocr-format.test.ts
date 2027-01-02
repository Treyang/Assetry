import assert from 'node:assert/strict'
import test from 'node:test'
import { formatOCRParagraphs } from '../../frontend/src/utils/ocrFormat.ts'

test('formatOCRParagraphs: 合并段内视觉折行并保留标题、分段、列表与英文连字符', () => {
  const raw = [
    '产品定位说明',
    '本工具聚焦于本地多模态资产管理，通过顶部挂线',
    '实现零摩擦收容，把原件与版本留在本地，把推',
    '理交给外部强模型。',
    '核心设计原则：',
    '1. 绝不手工画关系图',
    '2. 绝不静默写入正式资产树',
  ].join('\n')

  const expected = [
    '产品定位说明',
    '',
    '本工具聚焦于本地多模态资产管理，通过顶部挂线实现零摩擦收容，把原件与版本留在本地，把推理交给外部强模型。',
    '',
    '核心设计原则：',
    '1. 绝不手工画关系图',
    '2. 绝不静默写入正式资产树',
  ].join('\n')

  assert.equal(formatOCRParagraphs(raw), expected)
})

test('formatOCRParagraphs: 处理英文折行空格、连字符断词、显式空行与空输入', () => {
  assert.equal(formatOCRParagraphs(''), '')
  assert.equal(formatOCRParagraphs('   \n\n  '), '')

  const mixed = [
    'Local multimodal assets stay under your con-',
    'trol while external agents search cleanly.',
    '',
    'Second paragraph starts cleanly with proper',
    'spacing between English words.',
  ].join('\n')

  assert.equal(
    formatOCRParagraphs(mixed),
    'Local multimodal assets stay under your control while external agents search cleanly.\n\nSecond paragraph starts cleanly with proper spacing between English words.',
  )
})
