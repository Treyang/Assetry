import type { DuplicateGroupDTO, DuplicateItemDTO, DuplicateScanDTO, VisualDuplicateGroupDTO, VisualDuplicateItemDTO, VisualDuplicateScanDTO } from '../types/ipc.ts'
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

// ---- 032 视觉相似图去重与 3D 建模弱提示（M2）纯工具 ----

/** 视觉相似度挡位：严格 0.95 / 标准 0.92（默认）/ 宽松 0.88。 */
export const DEDUP_VISUAL_THRESHOLDS: ReadonlyArray<{ value: number; label: string; hint: string }> = [
  { value: 0.95, label: '严格', hint: '0.95' },
  { value: 0.92, label: '标准', hint: '0.92' },
  { value: 0.88, label: '宽松', hint: '0.88' },
]
export const DEDUP_VISUAL_DEFAULT_THRESHOLD = 0.92

/** 阈值挡位文案（严格 0.95 / 标准 0.92 / 宽松 0.88），未知值原样回显。 */
export function dedupVisualThresholdLabel(value: number): string {
  const hit = DEDUP_VISUAL_THRESHOLDS.find((o) => Math.abs(o.value - value) < 0.001)
  return hit ? `${hit.label} ${hit.hint}` : String(value)
}

/** 相似度百分比展示（限幅 0–100%）。 */
export function dedupVisualPercent(score: number): string {
  const safe = Number.isFinite(score) ? Math.max(0, Math.min(1, score)) : 0
  return `${Math.round(safe * 100)}%`
}

/** 视觉相似组默认保留项：后端推荐值若仍在组内就用它，否则回落到第一项。 */
export function dedupVisualDefaultKeepUid(group: VisualDuplicateGroupDTO): string {
  const items = group.items ?? []
  if (group.keepLockedUid && items.some((item) => item.uid === group.keepLockedUid)) return group.keepLockedUid
  if (items.some((item) => item.uid === group.recommendedKeepUid)) return group.recommendedKeepUid
  return items[0]?.uid ?? ''
}

/** 受保护项存在时其他单选项禁用；整组受保护时仅展示。 */
export function dedupVisualKeepSelectable(group: VisualDuplicateGroupDTO, item: VisualDuplicateItemDTO): boolean {
  if (group.protectedOnly) return false
  return !group.keepLockedUid || group.keepLockedUid === item.uid
}

/** 当前保留项之外、可被移入废纸篓的视觉相似副本（受保护项永不入列）。 */
export function dedupVisualRemoveCandidates(group: VisualDuplicateGroupDTO, keepUid: string): VisualDuplicateItemDTO[] {
  if (group.protectedOnly) return []
  return (group.items ?? []).filter((item) => !item.protected && item.uid !== keepUid)
}

/** 视觉合并是否需要库内原文件二次确认。 */
export function dedupVisualNeedsInPlaceConfirm(group: VisualDuplicateGroupDTO, keepUid: string): boolean {
  return dedupVisualRemoveCandidates(group, keepUid).some((item) => item.needsInPlaceConfirm)
}

/** 视觉相似组摘要：N 个外观相近 · 最低相似度 xx%。 */
export function dedupVisualGroupSummary(group: VisualDuplicateGroupDTO): string {
  const head = `${(group.items ?? []).length} 个外观相近 · 最低相似度 ${dedupVisualPercent(group.minSimilarity)}`
  if (group.protectedOnly) return `${head} · 受保护，仅展示`
  if (group.keepLockedUid) return `${head} · 含受保护项，仅能保留它`
  if (group.items?.some((item) => item.inPlace)) return `${head} · 含库内原文件`
  return head
}

/** 诚实索引进度文案：「已建立视觉索引 X / Y 张」。 */
export function dedupVisualIndexText(scan: VisualDuplicateScanDTO | null): string {
  if (!scan) return '已建立视觉索引 0 / 0 张'
  return `已建立视觉索引 ${scan.indexed} / ${scan.total} 张`
}

/** 视觉相似扫描空态文案：区分索引不足与确实无相似图。 */
export function dedupVisualEmptyText(scan: VisualDuplicateScanDTO | null): string {
  if (!scan) return ''
  if (scan.indexed < 2) return scan.indexed === 0 ? '还没有任何图片向量的资产库图片：先点「补充视觉索引」再扫描' : '已建立视觉索引不足 2 张，补足后再扫描才能比较'
  return '没有发现达到当前相似度阈值的资产库图片。'
}

/** 分辨率短文本（W × H；缺像素尺寸时回显未知）。 */
export function dedupVisualResolutionText(item: VisualDuplicateItemDTO): string {
  if (!(item.pixelWidth > 0) || !(item.pixelHeight > 0)) return '未知分辩率'
  return `${item.pixelWidth} × ${item.pixelHeight}`
}

/** 3D 模型折叠区常驻提示文案：只看外观关联，不提供任何删除或合并。 */
export const DEDUP_VISUAL_MODEL_HINT = '只提示外观相近（可能是不同版本），仅支持保留两份并关联 / 忽略，不提供任何删除或合并。'
