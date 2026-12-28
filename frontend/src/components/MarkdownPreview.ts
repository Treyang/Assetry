import { defineComponent, h, type PropType, type VNodeChild } from 'vue'
import type { MarkdownASTDTO, MarkdownNodeDTO } from '../types/ipc'

const ALERT_LABELS: Record<string, string> = { note: '提示', tip: '小贴士', important: '重要', warning: '注意', caution: '警告' }
const plainText = (n: MarkdownNodeDTO | undefined): string => !n ? '' : (n.text ?? '') + (n.children ?? []).map(plainText).join('')
const hostnameOf = (url: string) => { try { return new URL(url).hostname } catch { return url.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '').split('/')[0] || url } }
type Emit = (event: 'navigate-item' | 'open-external', payload: string) => void
const renderChildren = (node: MarkdownNodeDTO, emit: Emit): VNodeChild[] => (node.children ?? []).map((c) => renderNode(c, emit))

function renderLink(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  const ch = renderChildren(node, emit), dest = (node.dest ?? '').trim()
  if (node.targetItemId) { const id = node.targetItemId; return h('a', { href: '#', class: 'md-link', title: node.title || undefined, onClick: (e: MouseEvent) => { e.preventDefault(); emit('navigate-item', id) } }, ch) }
  if (/^(https?:\/\/|mailto:)/i.test(dest)) return h('a', { href: dest, class: 'md-link is-external', title: node.title || dest, target: '_blank', rel: 'noopener noreferrer', onClick: (e: MouseEvent) => { e.preventDefault(); emit('open-external', dest) } }, ch)
  return h('span', { class: 'md-link is-unresolved', title: dest ? `未解析链接：${dest}` : '空链接' }, ch)
}
function renderImage(node: MarkdownNodeDTO): VNodeChild {
  const alt = plainText(node), cap = alt ? [h('small', {}, alt)] : []
  if (node.blockedExternal) return h('figure', { class: 'md-img-blocked' }, [h('span', {}, `外部图片已按隐私策略默认拦截${node.dest ? `（${hostnameOf(node.dest)}）` : ''}`), ...cap])
  if (node.dest?.startsWith('assetry-media://') && !node.unresolved) return h('img', { src: node.dest, alt: alt || undefined, title: node.title || undefined, class: 'md-img', loading: 'lazy', decoding: 'async' })
  return h('figure', { class: 'md-img-unresolved' }, [h('span', {}, '未找到库内图片'), ...(!node.unresolved && node.dest ? [] : cap)])
}
function renderTable(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  const head: VNodeChild[] = [], body: VNodeChild[] = []
  for (const row of node.children ?? []) {
    const cells = (row.children ?? []).map((cell, i) => { const a = node.align?.[i]; return h(row.header ? 'th' : 'td', a && a !== 'none' ? { style: { textAlign: a } } : {}, renderChildren(cell, emit)) })
    ;(row.header ? head : body).push(h('tr', {}, cells))
  }
  return h('div', { class: 'md-table-wrap' }, [h('table', { class: 'md-table' }, [...(head.length ? [h('thead', {}, head)] : []), h('tbody', {}, body)])])
}
const SIMPLE_TAGS: Record<string, string> = { paragraph: 'p', blockquote: 'blockquote', em: 'em', strong: 'strong', del: 'del' }
function renderNode(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  if (SIMPLE_TAGS[node.type]) return h(SIMPLE_TAGS[node.type], {}, renderChildren(node, emit))
  switch (node.type) {
    case 'root': return h('div', { class: 'md-body' }, renderChildren(node, emit))
    case 'heading': { const lv = Math.min(6, Math.max(1, node.level || 2)); return h(`h${lv}`, { class: `md-h${lv}` }, renderChildren(node, emit)) }
    case 'alert': { const k = (node.alert || 'note').toLowerCase(); return h('div', { class: `md-alert is-${k}`, role: 'note' }, [h('div', { class: 'md-alert-title' }, ALERT_LABELS[k] ?? k), ...renderChildren(node, emit)]) }
    case 'list': return h(node.ordered ? 'ol' : 'ul', node.ordered && node.start && node.start !== 1 ? { start: node.start } : {}, renderChildren(node, emit))
    case 'list_item': { const ch = renderChildren(node, emit); return node.task ? h('li', { class: 'md-task-item' }, [h('input', { type: 'checkbox', class: 'md-task', checked: node.task === 'checked', disabled: true, 'aria-label': node.task === 'checked' ? '已勾选' : '未勾选' }), ...ch]) : h('li', {}, ch) }
    case 'code_block': return h('div', { class: 'md-codeblock' }, [...(node.language ? [h('span', { class: 'md-code-lang' }, node.language)] : []), h('pre', {}, [h('code', {}, node.text ?? '')])])
    case 'table': return renderTable(node, emit)
    case 'table_row': return h('tr', {}, (node.children ?? []).map((c) => renderNode({ ...c, type: 'table_cell', header: node.header }, emit)))
    case 'table_cell': return h(node.header ? 'th' : 'td', {}, renderChildren(node, emit))
    case 'thematic_break': return h('hr', { class: 'md-hr' })
    case 'text': return node.text ?? ''
    case 'soft_break': return ' '
    case 'hard_break': return h('br')
    case 'code': return h('code', { class: 'md-inline-code' }, node.text ?? '')
    case 'link': return renderLink(node, emit)
    case 'image': return renderImage(node)
    default: return node.children?.length ? h('div', {}, renderChildren(node, emit)) : (node.text ?? '')
  }
}
export default defineComponent({
  name: 'MarkdownPreview',
  props: { ast: { type: Object as PropType<MarkdownASTDTO | null>, default: null } },
  emits: ['navigate-item', 'open-external'],
  setup(props, { emit }) { return () => props.ast?.root ? renderNode(props.ast.root, emit) : h('div', { class: 'md-body is-empty' }, '暂无预览内容') },
})
