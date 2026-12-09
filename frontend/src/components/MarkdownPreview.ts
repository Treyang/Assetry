// Markdown 安全预览（017 M1-B2）：基于后端白名单 AST，用 Vue h() 逐节点渲染，零 HTML 直插。
// 原始 HTML 已在后端降级为纯文本；危险协议链接后端同样降级，前端仍按协议二次设防。
// 样式类名前缀 md-，由 DocsWorkbench 的 scoped :deep() 规则统一维护（令牌体系同源）。
import { defineComponent, h, type PropType, type VNodeChild } from 'vue'
import type { MarkdownASTDTO, MarkdownNodeDTO } from '../types/ipc'

const ALERT_LABELS: Record<string, string> = {
  note: '提示',
  tip: '小贴士',
  important: '重要',
  warning: '注意',
  caution: '警告',
}

function plainText(node: MarkdownNodeDTO | undefined): string {
  if (!node) return ''
  let out = node.text ?? ''
  for (const child of node.children ?? []) out += plainText(child)
  return out
}

function hostnameOf(url: string): string {
  try {
    return new URL(url).hostname
  } catch {
    return url.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, '').split('/')[0] || url
  }
}

type Emit = (event: 'navigate-item' | 'open-external', payload: string) => void

function renderChildren(node: MarkdownNodeDTO, emit: Emit): VNodeChild[] {
  return (node.children ?? []).map((child) => renderNode(child, emit))
}

function renderLink(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  const children = renderChildren(node, emit)
  const dest = (node.dest ?? '').trim()
  if (node.targetItemId) {
    const targetId = node.targetItemId
    return h('a', {
      href: '#',
      class: 'md-link',
      title: node.title || undefined,
      onClick: (event: MouseEvent) => {
        event.preventDefault()
        emit('navigate-item', targetId)
      },
    }, children)
  }
  if (/^https?:\/\//i.test(dest) || /^mailto:/i.test(dest)) {
    return h('a', {
      href: dest,
      class: 'md-link',
      title: node.title || undefined,
      onClick: (event: MouseEvent) => {
        // 绝不让 WebView 整页跳转离开应用；桌面端经 mygo 默认新窗口策略在系统浏览器打开。
        event.preventDefault()
        emit('open-external', dest)
      },
    }, children)
  }
  if (dest.startsWith('#')) {
    return h('a', {
      href: dest,
      class: 'md-link',
      onClick: (event: MouseEvent) => event.preventDefault(),
    }, children)
  }
  // 相对链接未解析到库内条目或其余协议：仅展示文字，不生成可导航元素。
  return h('span', { class: 'md-link-unresolved' }, children)
}

function renderImage(node: MarkdownNodeDTO): VNodeChild {
  const alt = plainText(node)
  if (node.blockedExternal) {
    const host = node.dest ? hostnameOf(node.dest) : ''
    return h('figure', { class: 'md-img-blocked' }, [
      h('span', {}, `外部图片已按隐私策略默认拦截${host ? `（${host}）` : ''}`),
      ...(alt ? [h('small', {}, alt)] : []),
    ])
  }
  if (node.unresolved || !node.dest) {
    return h('figure', { class: 'md-img-unresolved' }, [
      h('span', {}, '未找到库内图片'),
      ...(alt ? [h('small', {}, alt)] : []),
    ])
  }
  if (node.dest.startsWith('assetry-media://')) {
    return h('img', {
      src: node.dest,
      alt: alt || undefined,
      title: node.title || undefined,
      class: 'md-img',
      loading: 'lazy',
      decoding: 'async',
    })
  }
  return h('figure', { class: 'md-img-unresolved' }, [h('span', {}, '未找到库内图片')])
}

function renderTable(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  const headRows: VNodeChild[] = []
  const bodyRows: VNodeChild[] = []
  for (const row of node.children ?? []) {
    const cells = (row.children ?? []).map((cell, index) => {
      const align = node.align?.[index]
      const cellChildren = renderChildren(cell, emit)
      const props = align && align !== 'none' ? { style: { textAlign: align } } : {}
      return row.header ? h('th', props, cellChildren) : h('td', props, cellChildren)
    })
    ;(row.header ? headRows : bodyRows).push(h('tr', {}, cells))
  }
  return h('div', { class: 'md-table-wrap' }, [
    h('table', { class: 'md-table' }, [
      ...(headRows.length ? [h('thead', {}, headRows)] : []),
      h('tbody', {}, bodyRows),
    ]),
  ])
}

function renderNode(node: MarkdownNodeDTO, emit: Emit): VNodeChild {
  switch (node.type) {
    case 'root':
      return h('div', { class: 'md-body' }, renderChildren(node, emit))
    case 'heading': {
      const level = Math.min(6, Math.max(1, node.level || 2))
      return h(`h${level}`, { class: `md-h${level}` }, renderChildren(node, emit))
    }
    case 'paragraph':
      return h('p', {}, renderChildren(node, emit))
    case 'blockquote':
      return h('blockquote', {}, renderChildren(node, emit))
    case 'alert': {
      const kind = (node.alert || 'note').toLowerCase()
      return h('div', { class: `md-alert is-${kind}`, role: 'note' }, [
        h('div', { class: 'md-alert-title' }, ALERT_LABELS[kind] ?? kind),
        ...renderChildren(node, emit),
      ])
    }
    case 'list': {
      const props = node.ordered && node.start && node.start !== 1 ? { start: node.start } : {}
      return h(node.ordered ? 'ol' : 'ul', props, renderChildren(node, emit))
    }
    case 'list_item': {
      const children = renderChildren(node, emit)
      if (node.task) {
        return h('li', { class: 'md-task-item' }, [
          h('input', {
            type: 'checkbox',
            class: 'md-task',
            checked: node.task === 'checked',
            disabled: true,
            'aria-label': node.task === 'checked' ? '已勾选' : '未勾选',
          }),
          ...children,
        ])
      }
      return h('li', {}, children)
    }
    case 'code_block':
      return h('div', { class: 'md-codeblock' }, [
        ...(node.language ? [h('span', { class: 'md-code-lang' }, node.language)] : []),
        h('pre', {}, [h('code', {}, node.text ?? '')]),
      ])
    case 'table':
      return renderTable(node, emit)
    case 'table_row':
      return h('tr', {}, (node.children ?? []).map((cell) => renderNode({ ...cell, type: 'table_cell', header: node.header }, emit)))
    case 'table_cell': {
      const children = renderChildren(node, emit)
      return node.header ? h('th', {}, children) : h('td', {}, children)
    }
    case 'thematic_break':
      return h('hr', { class: 'md-hr' })
    case 'text':
      return node.text ?? ''
    case 'soft_break':
      return ' '
    case 'hard_break':
      return h('br')
    case 'code':
      return h('code', { class: 'md-inline-code' }, node.text ?? '')
    case 'em':
      return h('em', {}, renderChildren(node, emit))
    case 'strong':
      return h('strong', {}, renderChildren(node, emit))
    case 'del':
      return h('del', {}, renderChildren(node, emit))
    case 'link':
      return renderLink(node, emit)
    case 'image':
      return renderImage(node)
    default:
      if (node.children?.length) return h('div', {}, renderChildren(node, emit))
      return node.text ?? ''
  }
}

export default defineComponent({
  name: 'MarkdownPreview',
  props: {
    ast: { type: Object as PropType<MarkdownASTDTO | null>, default: null },
    loading: { type: Boolean, default: false },
    error: { type: String, default: '' },
  },
  emits: {
    'navigate-item': (itemId: string) => typeof itemId === 'string' && itemId.length > 0,
    'open-external': (url: string) => typeof url === 'string' && url.length > 0,
  },
  setup(props, { emit }) {
    const emitEvent: Emit = (event, payload) => {
      if (event === 'navigate-item') emit('navigate-item', payload)
      else emit('open-external', payload)
    }
    return () => {
      if (props.loading && !props.ast) return h('div', { class: 'md-state' }, '正在渲染预览…')
      if (props.error) return h('div', { class: 'md-state is-error' }, props.error)
      if (!props.ast) return h('div', { class: 'md-state' }, '暂无预览')
      return renderNode(props.ast.root, emitEvent)
    }
  },
})
