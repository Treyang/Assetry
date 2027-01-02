// OCR 识别文本二次排版：将同一段内的视觉折行智能合并为连续正文，保留真实分段、标题与列表结构。
const SENTENCE_STOP_RE = /(?:[。！？!?…]|\.(?=\s*$))[」』》）】”’"'\])]*$/
const STRUCTURAL_START_RE = /^(?:[-*•·▪▫◦‣⁃—–]\s+|\d{1,3}[.、)）]\s*|[（(][一二三四五六七八九十\da-zA-Z]{1,3}[)）]\s*|[一二三四五六七八九十]{1,3}[、.．]\s*|#{1,6}\s+|第[一二三四五六七八九十\d]+[章节条款篇部分]|Chapter\s+\d|Section\s+\d|https?:\/\/|@\w+|>\s|\d{1,2}:\d{2}\b|\d{4}[-/.年]\d{1,2})/i
const isWide = (c: number) => c >= 0x3000 && (c <= 0x30FF || (c >= 0x3400 && c <= 0x9FFF) || (c >= 0xF900 && c <= 0xFAFF) || (c >= 0xFF00 && c <= 0xFFEF))
const CLOSING_PUNCT = new Set([44, 46, 59, 58, 33, 63, 37, 41, 93, 125, 0xFF09, 0x3011, 0xFF0C, 0x3002, 0xFF01, 0xFF1F, 0xFF1B, 0xFF1A, 0x3001, 0x300B, 0x300F, 0x300D, 0x201D, 0x2019])
function visualWidth(text: string): number {
  let w = 0
  for (let i = 0, n = text.length; i < n; i++) { const c = text.charCodeAt(i); if (c >= 0xD800 && c <= 0xDBFF && i + 1 < n) { const lo = text.charCodeAt(i + 1); if (lo >= 0xDC00 && lo <= 0xDFFF) i++ }; w += isWide(c) ? 2 : 1 }
  return w
}
function joinWrappedLine(prev: string, next: string): string {
  if (!prev) return next
  if (!next) return prev
  const pl = prev.length, last = prev.charCodeAt(pl - 1), first = next.charCodeAt(0)
  if (last === 45 && pl >= 2 && first >= 97 && first <= 122) { const p2 = prev.charCodeAt(pl - 2); if ((p2 >= 65 && p2 <= 90) || (p2 >= 97 && p2 <= 122)) return prev.slice(0, -1) + next }
  return (isWide(last) || isWide(first) || CLOSING_PUNCT.has(first)) ? prev + next : prev + ' ' + next
}
function hasParagraphIndent(raw: string): boolean {
  const c0 = raw.charCodeAt(0)
  if (c0 === 0x3000) return true
  if (c0 === 32 || c0 === 9) { const c1 = raw.charCodeAt(1); return c1 === 32 || c1 === 9 }
  return false
}
function reflowBlock(rawBlock: string): string {
  const rawLines = rawBlock.split('\n'), raws: string[] = [], texts: string[] = [], widths: number[] = []
  for (let i = 0; i < rawLines.length; i++) { const t = rawLines[i].trim(); if (t.length) { raws.push(rawLines[i]); texts.push(t); widths.push(visualWidth(t)) } }
  const n = texts.length
  if (n <= 1) return texts[0] ?? ''
  let typicalWidth: number
  if (n <= 2) typicalWidth = widths[0] > widths[1] ? widths[0] : widths[1]
  else { const sorted = widths.slice().sort((a, b) => a - b); typicalWidth = sorted[Math.min(n - 1, Math.floor((n - 1) * 0.75))] }
  const parts: string[] = [texts[0]]; let cur = texts[0], prevStruct = STRUCTURAL_START_RE.test(cur), prevIndent = hasParagraphIndent(raws[0])
  for (let i = 1; i < n; i++) {
    const prevT = texts[i - 1], currT = texts[i], prevW = widths[i - 1]; const currStruct = STRUCTURAL_START_RE.test(currT), currIndent = hasParagraphIndent(raws[i])
    const lastCh = prevT.charCodeAt(prevT.length - 1), prevEndsColon = lastCh === 58 || lastCh === 0xFF1A
    const prevShortHeading = typicalWidth >= 18 && prevW < typicalWidth * 0.52 && lastCh !== 44 && lastCh !== 0xFF0C && lastCh !== 0x3001 && lastCh !== 0xFF1B && lastCh !== 59 && lastCh !== 45 && lastCh !== 0x2014
    const prevShortSentenceEnd = typicalWidth >= 14 && prevW < typicalWidth * 0.84 && SENTENCE_STOP_RE.test(prevT)
    if (currStruct) { parts.push(prevStruct || prevEndsColon ? '\n' : '\n\n', currT); cur = currT } else if (prevEndsColon) { parts.push('\n', currT); cur = currT }
    else if ((currIndent && !prevIndent) || prevShortHeading || prevShortSentenceEnd || (prevStruct && typicalWidth >= 18 && prevW < typicalWidth * 0.72)) { parts.push('\n\n', currT); cur = currT }
    else { cur = joinWrappedLine(cur, currT); parts[parts.length - 1] = cur }
    prevStruct = currStruct; prevIndent = currIndent
  }
  return parts.join('')
}
export function formatOCRParagraphs(raw: string | null | undefined): string {
  const normalized = (raw ?? '').replace(/\r\n?/g, '\n').trim()
  if (!normalized) return ''
  const blocks = normalized.split(/\n[ \t]*\n+/), out: string[] = []
  for (let i = 0; i < blocks.length; i++) { const r = reflowBlock(blocks[i]); if (r) out.push(r) }
  return out.join('\n\n')
}
