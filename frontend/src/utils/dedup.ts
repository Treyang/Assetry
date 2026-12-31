import type { DuplicateGroupDTO, DuplicateItemDTO, DuplicateScanDTO } from '../types/ipc.ts'
import { formatBytes } from './format.ts'

/** 同卷 APFS 克隆文件共享磁盘块，逻辑大小不等于实际释放空间；文案必须如实说明。 */
export const DEDUP_APFS_HINT = '同卷 APFS 克隆文件共享磁盘块，实际释放空间可能小于显示大小'

/** 「预计移除 N 个副本文件（逻辑大小 XX；同卷 APFS 克隆…）」的诚实空间文案。 */
export function dedupSpaceText(count: number, bytes: number): string {
  const safeCount = Number.isFinite(count) && count > 0 ? Math.floor(count) : 0
  const safeBytes = Number.isFinite(bytes) && bytes > 0 ? bytes : 0
  return `预计移除 ${safeCount} 个副本文件（逻辑大小 ${formatBytes(safeBytes)}；${DEDUP_APFS_HINT}）`
}

/** 当前保留项之外、可被移入废纸篓的副本；受保护项永不出现在移除集合里。 */
export function dedupRemoveCandidates(group: DuplicateGroupDTO, keepUid: string): DuplicateItemDTO[] {
  if (group.protectedOnly) return []
  return (group.items ?? []).filter((item) => !item.protected && item.uid !== keepUid)
}

/** 该组此次移除是否需要库内原文件的二次确认。 */
export function dedupNeedsInPlaceConfirm(group: DuplicateGroupDTO, keepUid: string): boolean {
  return dedupRemoveCandidates(group, keepUid).some((item) => item.needsInPlaceConfirm)
}

/** 受保护项禁止移除，因此组内有受保护项时只能选它当保留项；其余单选项禁用。 */
export function dedupKeepSelectable(group: DuplicateGroupDTO, item: DuplicateItemDTO): boolean {
  if (group.protectedOnly) return false
  return !group.keepLockedUid || group.keepLockedUid === item.uid
}

/** 默认保留项：后端推荐值若仍在组内就用它，否则回落到第一项。 */
export function dedupDefaultKeepUid(group: DuplicateGroupDTO): string {
  const items = group.items ?? []
  if (group.keepLockedUid && items.some((item) => item.uid === group.keepLockedUid)) return group.keepLockedUid
  if (items.some((item) => item.uid === group.recommendedKeepUid)) return group.recommendedKeepUid
  return items[0]?.uid ?? ''
}

/** 卡片上的受保护原因短标签；无保护返回空串。 */
export function dedupProtectedLabel(item: DuplicateItemDTO): string {
  if (!item.protected) return ''
  return item.protectedReason || '受保护'
}

/** 组级摘要：N 个副本 · 逻辑大小；受保护组直接标注「仅展示」。 */
export function dedupGroupSummary(group: DuplicateGroupDTO): string {
  const parts = [`${(group.items ?? []).length} 个副本`, formatBytes(group.sizeBytes ?? 0)]
  if (group.protectedOnly) parts.push('受保护，仅展示')
  else if (group.keepLockedUid) parts.push('含受保护项，仅能保留它')
  if (group.items?.some((item) => item.inPlace)) parts.push('含库内原文件')
  return parts.join(' · ')
}

/** 扫描汇总文案：组数、可移除副本与诚实空间说明；无重复时给出空态文案。 */
export function dedupScanSummary(scan: DuplicateScanDTO | null): string {
  if (!scan) return ''
  if (!scan.groupCount) return '没有发现字节完全相同的重复文件'
  const head = `${scan.groupCount} 组 · 可移除 ${scan.removableCount} 个副本`
  if (!scan.removableCount) return `${head}（全部受保护，仅展示）`
  return `${head} · ${dedupSpaceText(scan.removableCount, scan.removableBytes)}`
}

/**
 * 轻量行级 diff（仅供 AI 整理结果预览）：保留 before 中仍出现在 after 的行，
 * 其余 after 新行标为 added。不做 LCS，够用且零依赖。
 */
export function dedupDiffLines(before: string, after: string): Array<{ kind: 'kept' | 'added'; text: string }> {
  const normalize = (line: string) => line.trim().replace(/\s+/g, ' ').toLowerCase()
  const beforeSet = new Set(before.split('\n').map(normalize).filter(Boolean))
  return after
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
    .map((line) => ({ kind: beforeSet.has(normalize(line)) ? ('kept' as const) : ('added' as const), text: line }))
}

/** 是否至少有一个可用的 AI 功能绑定（provider + model + enabled）；未配置时隐藏 AI 入口。 */
export function dedupAIConfigured(features: Record<string, { enabled?: boolean; provider_id?: string; model?: string }> | null | undefined): boolean {
  if (!features) return false
  return Object.values(features).some((f) => Boolean(f?.enabled && (f.provider_id ?? '').trim() && (f.model ?? '').trim()))
}

/** 「AI 整理重复意思」按钮是否可用：未配置 AI 模型时不渲染该入口，避免无意义请求。 */
export function dedupCanAskAI(aiConfigured: boolean, noteChanged: boolean): boolean {
  return aiConfigured && noteChanged
}
