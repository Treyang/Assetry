import type { ItemDetailDTO, TagCatalog, TagCountDTO } from '../types/ipc.ts'

export interface RankedTagOption {
  tag: string
  selected: boolean
  score: number
  count: number
}

type TagRankItem = Pick<ItemDetailDTO, 'title' | 'note' | 'ocrText' | 'aiSummary' | 'postText' | 'tags' | 'suggestedTags'>

function matchScore(terms: string[], lowerTitle: string, lowerSummary: string, lowerOcr: string, lowerBody: string): number {
  let titleBest = 0, summaryBest = 0, ocrBest = 0, bodyBest = 0, tokenBonus = 0
  for (const term of terms) {
    if (!term) continue
    if (lowerTitle.includes(term)) titleBest = 40
    if (lowerSummary.includes(term)) summaryBest = 25
    if (lowerOcr.includes(term)) ocrBest = 20
    if (lowerBody.includes(term)) bodyBest = 15
    if (term.length >= 2) {
      const tokens = term.split(/[\s\-_/·]+/).filter((t) => t.length >= 2)
      if (tokens.length > 1) {
        let hits = 0
        for (const tok of tokens) {
          if (lowerTitle.includes(tok) || lowerSummary.includes(tok) || lowerOcr.includes(tok) || lowerBody.includes(tok)) {
            hits++
          }
        }
        tokenBonus = Math.max(tokenBonus, hits * 10)
      }
    }
  }
  return titleBest + summaryBest + ocrBest + bodyBest + tokenBonus
}

// 将库内已有标签、当前条目已选标签与后端推荐标签合并去重，按与当前卡片内容的相关性降序排列。
export function rankTagsForItem(
  item: TagRankItem,
  allTags: readonly TagCountDTO[] = [],
  catalog?: TagCatalog,
): RankedTagOption[] {
  const selectedSet = new Set((item.tags ?? []).map((t) => t.trim()).filter(Boolean))
  const archived = catalog?.archived ?? {}
  const aliases = catalog?.aliases ?? {}
  const countMap = new Map<string, number>()
  const pool = new Set<string>()

  for (const entry of allTags) {
    const tag = entry.tag?.trim()
    if (!tag) continue
    countMap.set(tag, entry.count ?? 0)
    if (!archived[tag] || selectedSet.has(tag)) pool.add(tag)
  }
  for (const tag of selectedSet) pool.add(tag)
  const suggestedBonus = new Map<string, number>()
  const suggestions = item.suggestedTags ?? []
  for (let i = 0; i < suggestions.length; i++) {
    const tag = suggestions[i]?.trim()
    if (!tag || (archived[tag] && !selectedSet.has(tag))) continue
    pool.add(tag)
    if (!suggestedBonus.has(tag)) suggestedBonus.set(tag, 60 + Math.max(0, suggestions.length - i) * 2)
  }

  const lowerTitle = (item.title ?? '').toLowerCase()
  const lowerSummary = (item.aiSummary ?? '').toLowerCase()
  const lowerOcr = (item.ocrText ?? '').toLowerCase()
  const lowerBody = `${item.note ?? ''}\n${item.postText ?? ''}`.toLowerCase()

  const ranked: RankedTagOption[] = []
  for (const tag of pool) {
    const terms = [tag.toLowerCase(), ...(aliases[tag] ?? []).map((a) => a.trim().toLowerCase()).filter(Boolean)]
    const count = countMap.get(tag) ?? 0
    const score = (suggestedBonus.get(tag) ?? 0) + matchScore(terms, lowerTitle, lowerSummary, lowerOcr, lowerBody)
    ranked.push({ tag, selected: selectedSet.has(tag), score, count })
  }

  ranked.sort((a, b) => {
    if (a.score !== b.score) return b.score - a.score
    if (a.count !== b.count) return b.count - a.count
    return a.tag.localeCompare(b.tag, 'zh-CN')
  })
  return ranked
}
