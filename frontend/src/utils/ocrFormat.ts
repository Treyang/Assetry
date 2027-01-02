// OCR 识别文本二次排版：将同一段内的视觉折行智能合并为连续正文，保留真实分段、标题与列表结构。
const CJK_OR_FULLWIDTH_RE = /[\u3000-\u303F\u3040-\u30FF\u3400-\u9FFF\uF900-\uFAFF\uFF00-\uFFEF]/
const CLOSING_PUNCT_RE = /^[,.;:!?%)）\]】}，。！？；：、》』」”’]/
const SENTENCE_STOP_RE = /(?:[。！？!?…]|\.(?=\s*$))[」』》）】”’"'\])]*$/
const STRUCTURAL_START_RE = /^(?:[-*•·▪▫◦‣⁃—–]\s+|\d{1,3}[.、)）]\s*|[（(][一二三四五六七八九十\da-zA-Z]{1,3}[)）]\s*|[一二三四五六七八九十]{1,3}[、.．]\s*|#{1,6}\s+|第[一二三四五六七八九十\d]+[章节条款篇部分]|Chapter\s+\d|Section\s+\d|https?:\/\/|@\w+|>\s|\d{1,2}:\d{2}\b|\d{4}[-/.年]\d{1,2})/i

function visualWidth(text: string): number {
  let width = 0
  for (const ch of text) width += CJK_OR_FULLWIDTH_RE.test(ch) ? 2 : 1
  return width
}

function joinWrappedLine(prev: string, next: string): string {
  if (!prev) return next
  if (!next) return prev
  if (/[A-Za-z]-$/.test(prev) && /^[a-z]/.test(next)) return prev.slice(0, -1) + next
  const last = prev.slice(-1)
  const first = next[0]
  if (CJK_OR_FULLWIDTH_RE.test(last) || CJK_OR_FULLWIDTH_RE.test(first) || CLOSING_PUNCT_RE.test(next)) {
    return prev + next
  }
  return `${prev} ${next}`
}

function estimateTypicalWidth(widths: number[]): number {
  if (!widths.length) return 0
  if (widths.length <= 2) return Math.max(...widths)
  const sorted = [...widths].sort((a, b) => a - b)
  const idx = Math.min(sorted.length - 1, Math.floor((sorted.length - 1) * 0.75))
  return sorted[idx]
}

function hasParagraphIndent(rawLine: string): boolean {
  return /^(?:\u3000+|[ \t]{2,})/.test(rawLine)
}

function reflowBlock(rawBlock: string): string {
  const entries = rawBlock
    .split('\n')
    .map((raw) => ({ raw, text: raw.trim() }))
    .filter((item) => item.text.length > 0)
  if (entries.length <= 1) return entries[0]?.text ?? ''

  const widths = entries.map((e) => visualWidth(e.text))
  const typicalWidth = estimateTypicalWidth(widths)
  const out: { text: string; sepBefore: '' | '\n' | '\n\n' }[] = [{ text: entries[0].text, sepBefore: '' }]

  for (let i = 1; i < entries.length; i++) {
    const prev = entries[i - 1]
    const curr = entries[i]
    const prevW = widths[i - 1]
    const prevStruct = STRUCTURAL_START_RE.test(prev.text)
    const currStruct = STRUCTURAL_START_RE.test(curr.text)
    const prevEndsColon = /[:：]$/.test(prev.text)
    const currIndented = hasParagraphIndent(curr.raw) && !hasParagraphIndent(prev.raw)
    const prevShortHeading = typicalWidth >= 18 && prevW < typicalWidth * 0.52 && !/[,，、；;\-—]$/.test(prev.text)
    const prevShortSentenceEnd = SENTENCE_STOP_RE.test(prev.text) && typicalWidth >= 14 && prevW < typicalWidth * 0.84

    if (currStruct) {
      const sep: '\n' | '\n\n' = prevStruct || prevEndsColon ? '\n' : '\n\n'
      out.push({ text: curr.text, sepBefore: sep })
    } else if (prevEndsColon) {
      out.push({ text: curr.text, sepBefore: '\n' })
    } else if (currIndented || prevShortHeading || prevShortSentenceEnd || (prevStruct && typicalWidth >= 18 && prevW < typicalWidth * 0.72)) {
      out.push({ text: curr.text, sepBefore: '\n\n' })
    } else {
      out[out.length - 1].text = joinWrappedLine(out[out.length - 1].text, curr.text)
    }
  }

  return out.map((part, idx) => (idx === 0 ? part.text : `${part.sepBefore}${part.text}`)).join('')
}

export function formatOCRParagraphs(raw: string | null | undefined): string {
  const normalized = (raw ?? '').replace(/\r\n?/g, '\n').trim()
  if (!normalized) return ''
  return normalized
    .split(/\n[ \t]*\n+/)
    .map(reflowBlock)
    .filter(Boolean)
    .join('\n\n')
}
