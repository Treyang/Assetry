import type { DuplicateGroupDTO, DuplicateItemDTO, DuplicateScanDTO, VisualDuplicateGroupDTO, VisualDuplicateItemDTO, VisualDuplicateScanDTO } from '../types/ipc.ts'
import { formatBytes } from './format.ts'
export const DEDUP_APFS_HINT = '同卷 APFS 克隆文件共享磁盘块，实际释放空间可能小于显示大小'
export const DEDUP_VISUAL_THRESHOLDS: ReadonlyArray<{ value: number; label: string; hint: string }> = [
  { value: 0.95, label: '严格', hint: '0.95' }, { value: 0.92, label: '标准', hint: '0.92' }, { value: 0.88, label: '宽松', hint: '0.88' },
]
export const DEDUP_VISUAL_DEFAULT_THRESHOLD = 0.92
export const DEDUP_VISUAL_MODEL_HINT = '只提示外观相近（可能是不同版本），仅支持保留两份并关联 / 忽略，不提供任何删除或合并。'
type AnyItem = { uid: string; protected?: boolean; needsInPlaceConfirm?: boolean; inPlace?: boolean }
type AnyGroup<T extends AnyItem> = { items?: T[]; protectedOnly?: boolean; keepLockedUid?: string; recommendedKeepUid?: string }
const removeCandidates = <T extends AnyItem>(g: AnyGroup<T>, keepUid: string): T[] => g.protectedOnly ? [] : (g.items ?? []).filter((it) => !it.protected && it.uid !== keepUid)
const needsConfirm = <T extends AnyItem>(g: AnyGroup<T>, keepUid: string) => removeCandidates(g, keepUid).some((it) => it.needsInPlaceConfirm)
const keepSelectable = <T extends AnyItem>(g: AnyGroup<T>, it: T) => !g.protectedOnly && (!g.keepLockedUid || g.keepLockedUid === it.uid)
const defaultKeepUid = <T extends AnyItem>(g: AnyGroup<T>) => {
  const items = g.items ?? []
  if (g.keepLockedUid && items.some((it) => it.uid === g.keepLockedUid)) return g.keepLockedUid
  if (items.some((it) => it.uid === g.recommendedKeepUid)) return g.recommendedKeepUid!
  return items[0]?.uid ?? ''
}
export const dedupSpaceText = (count: number, bytes: number) =>
  `预计移除 ${Number.isFinite(count) && count > 0 ? Math.floor(count) : 0} 个副本文件（逻辑大小 ${formatBytes(Number.isFinite(bytes) && bytes > 0 ? bytes : 0)}；${DEDUP_APFS_HINT}）`
export const dedupRemoveCandidates = (group: DuplicateGroupDTO, keepUid: string): DuplicateItemDTO[] => removeCandidates(group, keepUid)
export const dedupNeedsInPlaceConfirm = (group: DuplicateGroupDTO, keepUid: string): boolean => needsConfirm(group, keepUid)
export const dedupKeepSelectable = (group: DuplicateGroupDTO, item: DuplicateItemDTO): boolean => keepSelectable(group, item)
export const dedupDefaultKeepUid = (group: DuplicateGroupDTO): string => defaultKeepUid(group)
export const dedupProtectedLabel = (item: DuplicateItemDTO): string => item.protected ? (item.protectedReason || '受保护') : ''
export function dedupGroupSummary(group: DuplicateGroupDTO): string {
  const parts = [`${(group.items ?? []).length} 个副本`, formatBytes(group.sizeBytes ?? 0)]
  if (group.protectedOnly) parts.push('受保护，仅展示')
  else if (group.keepLockedUid) parts.push('含受保护项，仅能保留它')
  if (group.items?.some((it) => it.inPlace)) parts.push('含库内原文件')
  return parts.join(' · ')
}
export function dedupScanSummary(scan: DuplicateScanDTO | null): string {
  if (!scan) return ''
  if (!scan.groupCount) return '没有发现字节完全相同的重复文件'
  const head = `${scan.groupCount} 组 · 可移除 ${scan.removableCount} 个副本`
  return scan.removableCount ? `${head} · ${dedupSpaceText(scan.removableCount, scan.removableBytes)}` : `${head}（全部受保护，仅展示）`
}
export function dedupDiffLines(before: string, after: string): Array<{ kind: 'kept' | 'added'; text: string }> {
  const norm = (s: string) => s.trim().replace(/\s+/g, ' ').toLowerCase(); const beforeSet = new Set((before ?? '').split('\n').map(norm).filter(Boolean))
  return (after ?? '').split('\n').map((s) => s.trim()).filter(Boolean).map((text) => ({ kind: beforeSet.has(norm(text)) ? 'kept' : 'added', text }))
}
export const dedupAIConfigured = (features: Record<string, { enabled?: boolean; provider_id?: string; model?: string }> | null | undefined): boolean =>
  Boolean(features && Object.values(features).some((f) => Boolean(f?.enabled && (f.provider_id ?? '').trim() && (f.model ?? '').trim())))
export const dedupCanAskAI = (aiConfigured: boolean, noteChanged: boolean): boolean => aiConfigured && noteChanged
export const dedupVisualThresholdLabel = (value: number): string => { const hit = DEDUP_VISUAL_THRESHOLDS.find((o) => Math.abs(o.value - value) < 0.001); return hit ? `${hit.label} ${hit.hint}` : String(value) }
export const dedupVisualPercent = (score: number): string => `${Math.round((Number.isFinite(score) ? Math.max(0, Math.min(1, score)) : 0) * 100)}%`
export const dedupVisualDefaultKeepUid = (group: VisualDuplicateGroupDTO): string => defaultKeepUid(group)
export const dedupVisualKeepSelectable = (group: VisualDuplicateGroupDTO, item: VisualDuplicateItemDTO): boolean => keepSelectable(group, item)
export const dedupVisualRemoveCandidates = (group: VisualDuplicateGroupDTO, keepUid: string): VisualDuplicateItemDTO[] => removeCandidates(group, keepUid)
export const dedupVisualNeedsInPlaceConfirm = (group: VisualDuplicateGroupDTO, keepUid: string): boolean => needsConfirm(group, keepUid)
export function dedupVisualGroupSummary(group: VisualDuplicateGroupDTO): string {
  const head = `${(group.items ?? []).length} 个外观相近 · 最低相似度 ${dedupVisualPercent(group.minSimilarity)}`
  if (group.protectedOnly) return `${head} · 受保护，仅展示`
  if (group.keepLockedUid) return `${head} · 含受保护项，仅能保留它`
  return group.items?.some((it) => it.inPlace) ? `${head} · 含库内原文件` : head
}
export const dedupVisualIndexText = (scan: VisualDuplicateScanDTO | null): string => scan ? `已建立视觉索引 ${scan.indexed} / ${scan.total} 张` : '已建立视觉索引 0 / 0 张'
export const dedupVisualEmptyText = (scan: VisualDuplicateScanDTO | null): string =>
  !scan ? '' : scan.indexed < 2 ? (scan.indexed === 0 ? '还没有任何图片向量的资产库图片：先点「补充视觉索引」再扫描' : '已建立视觉索引不足 2 张，补足后再扫描才能比较') : '没有发现达到当前相似度阈值的资产库图片。'
export const dedupVisualResolutionText = (item: VisualDuplicateItemDTO): string =>
  item.pixelWidth > 0 && item.pixelHeight > 0 ? `${item.pixelWidth} × ${item.pixelHeight}` : '未知分辩率'
