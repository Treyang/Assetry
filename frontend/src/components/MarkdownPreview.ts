import { defineComponent, h, type PropType, type VNodeChild } from 'vue'
import type { MarkdownASTDTO, MarkdownNodeDTO } from '../types/ipc'

const ALERT_LABELS: Record<string, string> = { note: '提示', tip: '小贴士', important: '重要', warning: '注意', caution: '警告' }
const plainText = (n: MarkdownNodeDTO | undefined): string => !n ? '' : (n.text ?? '') + (n.children ?? []).map(plainText).join('')
const hostnameOf = (url: string) => { try { return new URL(url).hostname } catch { return url.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '').split('/')[0] || url } }
type Emit = (event: 'navigate-item' | 'open-external', payload: string) => void
const renderChildren = (node: MarkdownNodeDTO, emit: Emit): VNodeChild[] => (node.children ?? []).map((c) => renderNode(c, emit))

function renderLink(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  const children = renderChildren(node, emit), dest = (node.dest ?? '').trim()
  if (node.targetItemId) {
    const id = node.targetItemId
    return h('a', { href: '#', class: 'md-link', title: node.title || undefined, onClick: (e: MouseEvent) => { e.preventDefault(); emit('navigate-item', id) } }, children)
  }
  if (/^(https?:\/\/|mailto:)/i.test(dest)) return h('a', { href: dest, class: 'md-link', title: node.title || undefined, onClick: (e: MouseEvent) => { e.preventDefault(); emit('open-external', dest) } }, children)
  if (dest.startsWith('#')) return h('a', { href: dest, class: 'md-link', onClick: (e: MouseEvent) => e.preventDefault() }, children)
  return h('span', { class: 'md-link-unresolved' }, children)
}
function renderImage(node: MarkdownNodeDTO): VNodeChild {
  const alt = plainText(node)
  if (node.blockedExternal) {
    const host = node.dest ? hostnameOf(node.dest) : ''
    return h('figure', { class: 'md-img-blocked' }, [h('span', {}, `外部图片已按隐私策略默认拦截${host ? `（${host}）` : ''}`), ...(alt ? [h('small', {}, alt)] : [])])
  }
  if (node.unresolved || !node.dest) return h('figure', { class: 'md-img-unresolved' }, [h('span', {}, '未找到库内图片'), ...(alt ? [h('small', {}, alt)] : [])])
  if (node.dest.startsWith('assetry-media://')) return h('img', { src: node.dest, alt: alt || undefined, title: node.title || undefined, class: 'md-img', loading: 'lazy', decoding: 'async' })
  return h('figure', { class: 'md-img-unresolved' }, [h('span', {}, '未找到库内图片')])
}
function renderTable(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  const head: VNodeChild[] = [], body: VNodeChild[] = []
  for (const row of node.children ?? []) {
    const cells = (row.children ?? []).map((cell, i) => {
      const align = node.align?.[i]
      return h(row.header ? 'th' : 'td', align && align !== 'none' ? { style: { textAlign: align } } : {}, renderChildren(cell, emit))
    })
    ;(row.header ? head : body).push(h('tr', {}, cells))
  }
  return h('div', { class: 'md-table-wrap' }, [h('table', { class: 'md-table' }, [...(head.length ? [h('thead', {}, head)] : []), h('tbody', {}, body)])])
}
function renderNode(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  switch (node.type) {
    case 'root': return h('div', { class: 'md-body' }, renderChildren(node, emit))
    case 'heading': { const lv = Math.min(6, Math.max(1, node.level || 2)); return h(`h${lv}`, { class: `md-h${lv}` }, renderChildren(node, emit)) }
    case 'paragraph': return h('p', {}, renderChildren(node, emit))
    case 'blockquote': return h('blockquote', {}, renderChildren(node, emit))
    case 'alert': { const k = (node.alert || 'note').toLowerCase(); return h('div', { class: `md-alert is-${k}`, role: 'note' }, [h('div', { class: 'md-alert-title' }, ALERT_LABELS[k] ?? k), ...renderChildren(node, emit)]) }
    case 'list': return h(node.ordered ? 'ol' : 'ul', node.ordered && node.start && node.start !== 1 ? { start: node.start } : {}, renderChildren(node, emit))
    case 'list_item': {
      const ch = renderChildren(node, emit)
      return node.task
        ? h('li', { class: 'md-task-item' }, [h('input', { type: 'checkbox', class: 'md-task', checked: node.task === 'checked', disabled: true, 'aria-label': node.task === 'checked' ? '已勾选' : '未勾选' }), ...ch])
        : h('li', {}, ch)
    }
    case 'code_block': return h('div', { class: 'md-codeblock' }, [...(node.language ? [h('span', { class: 'md-code-lang' }, node.language)] : []), h('pre', {}, [h('code', {}, node.text ?? '')])])
    case 'table': return renderTable(node, emit)
    case 'table_row': return h('tr', {}, (node.children ?? []).map((c) => renderNode({ ...c, type: 'table_cell', header: node.header }, emit)))
    case 'table_cell': return h(node.header ? 'th' : 'td', {}, renderChildren(node, emit))
    case 'thematic_break': return h('hr', { class: 'md-hr' })
    case 'text': return node.text ?? ''
    case 'soft_break': return ' '
    case 'hard_break': return h('br')
    case 'code': return h('code', { class: 'md-inline-code' }, node.text ?? '')
    case 'em': return h('em', {}, renderChildren(node, emit))
    case 'strong': return h('strong', {}, renderChildren(node, emit))
    case 'del': return h('del', {}, renderChildren(node, emit))
    case 'link': return renderLink(node, emit)
    case 'image': return renderImage(node)
    default: return node.children?.length ? h('div', {}, renderChildren(node, emit)) : (node.text ?? '')
  }
}

export default defineComponent({
  name: 'MarkdownPreview',
  props: { ast: { type: Object as PropType<MarkdownASTDTO | null>, default: null }, loading: { type: Boolean, default: false }, error: { type: String, default: '' } },
  emits: { 'navigate-item': (id: string) => typeof id === 'string' && id.length > 0, 'open-external': (url: string) => typeof url === 'string' && url.length > 0 },
  setup(props, { emit }) {
    const emitEvent: Emit = (ev, payload) => ev === 'navigate-item' ? emit('navigate-item', payload) : emit('open-external', payload)
    return () => props.loading && !props.ast ? h('div', { class: 'md-state' }, '正在渲染预览…') : props.error ? h('div', { class: 'md-state is-error' }, props.error) : !props.ast ? h('div', { class: 'md-state' }, '暂无预览') : renderNode(props.ast.root, emitEvent)
  },
})
