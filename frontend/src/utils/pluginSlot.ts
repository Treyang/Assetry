import type { MountDTO, PluginInfoDTO, PluginInspectorHeightDTO } from '../types/ipc'

export interface SlotRectInput { top: number; left: number; width: number; height: number }
export interface SlotViewport { width: number; height: number }
export interface ClampedSlot { x: number; y: number; width: number; height: number; inViewport: boolean }
export interface SlotReportLike { pluginId: string; pageId: string; page: string; itemId?: string; mountUid?: string; x: number; y: number; width: number; height: number; visible: boolean }
export interface PluginSidebarEntry { key: string; pluginId: string; pluginName: string; pageId: string; title: string; icon: string; page: string }
export interface MountViewOption { key: string; pluginId: string; pluginName: string; viewId: string; title: string; page: string }
export interface InspectorSectionOption { key: string; pluginId: string; pluginName: string; sectionId: string; title: string; page: string; height?: PluginInspectorHeightDTO }

export function clampSlotRect(rect: SlotRectInput, vp: SlotViewport): ClampedSlot {
  const vw = Math.max(0, vp.width), vh = Math.max(0, vp.height)
  const x = Math.min(Math.max(0, rect.left), vw), y = Math.min(Math.max(0, rect.top), vh)
  const width = Math.max(0, Math.min(rect.width, vw - x)), height = Math.max(0, Math.min(rect.height, vh - y))
  return { x, y, width, height, inViewport: width > 0 && height > 0 }
}
export const slotVisible = (suppressed: boolean, clamped: ClampedSlot) => !suppressed && clamped.inViewport
const r2 = (v: number) => Math.round(v * 100) / 100
export function shouldReportSlot(prev: SlotReportLike | null, next: SlotReportLike): boolean {
  if (!prev) return true
  return prev.pluginId !== next.pluginId || prev.pageId !== next.pageId || prev.page !== next.page
    || (prev.itemId ?? '') !== (next.itemId ?? '') || (prev.mountUid ?? '') !== (next.mountUid ?? '')
    || prev.visible !== next.visible || r2(prev.x) !== r2(next.x) || r2(prev.y) !== r2(next.y)
    || r2(prev.width) !== r2(next.width) || r2(prev.height) !== r2(next.height)
}

const matchIncludes = (vals: readonly string[] | undefined, cands: readonly string[]) => !vals?.length || vals.some((v) => cands.includes(v))
const normExt = (raw: string) => { const v = raw.trim().toLowerCase(); return !v ? '' : v.startsWith('.') ? v : `.${v}` }
const activePlugins = (plugins: readonly PluginInfoDTO[]) => plugins.filter((p) => p.enabled && !p.loadError)

export function enabledSidebarPages(plugins: readonly PluginInfoDTO[]): PluginSidebarEntry[] {
  return activePlugins(plugins).flatMap((p) => (p.sidebarPages ?? []).map((pg) => ({
    key: `${p.id}/${pg.id}`, pluginId: p.id, pluginName: p.name, pageId: pg.id, title: pg.title, icon: pg.icon ?? '', page: pg.page,
  })))
}
export function matchMountViews(plugins: readonly PluginInfoDTO[], mount: MountDTO | null | undefined, itemKinds: readonly string[] = []): MountViewOption[] {
  if (!mount) return []
  return activePlugins(plugins).flatMap((p) => (p.mountViews ?? [])
    .filter((v) => matchIncludes(v.match?.templates, [mount.kind, mount.viewMode]) && matchIncludes(v.match?.kinds, itemKinds))
    .map((v) => ({ key: `${p.id}/${v.id}`, pluginId: p.id, pluginName: p.name, viewId: v.id, title: v.title, page: v.page })))
}
export function matchInspectorSections(plugins: readonly PluginInfoDTO[], item: { kind: string; ext: string } | null | undefined): InspectorSectionOption[] {
  if (!item) return []
  const ext = normExt(item.ext)
  return activePlugins(plugins).flatMap((p) => (p.inspectorSections ?? [])
    .filter((s) => matchIncludes(s.match?.kinds, [item.kind]) && (!s.match?.exts?.length || s.match.exts.map(normExt).includes(ext)))
    .map((s) => ({ key: `${p.id}/${s.id}`, pluginId: p.id, pluginName: p.name, sectionId: s.id, title: s.title, page: s.page, height: s.height })))
}
export function inspectorSectionHeight(section: { height?: PluginInspectorHeightDTO }, requested?: number): number {
  const min = section.height?.min && section.height.min > 0 ? section.height.min : 0
  const max = section.height?.max && section.height.max > 0 ? section.height.max : 0
  let v = requested && requested > 0 ? requested : 220
  if (min > 0) v = Math.max(v, min)
  if (max > 0) v = Math.min(v, max)
  return Math.round(v)
}

const PERMISSION_LABELS: Record<string, string> = {
  'kv:own': '读写插件私有状态（仅本插件的便签草稿等数据，不碰你的文件）',
  'assets:read': '检索并读取资产文本与图片（只能看到相对路径，看不到本机绝对路径）',
  'assets:write': '在指定目录新建文本文件，并回写自己创建的文本（不能删除或改动其他文件）',
  'notch:badge': '更新顶部挂线入口的角标数量与摘要',
}
export const permissionLabel = (p: string) => PERMISSION_LABELS[p] ?? `使用「${p}」能力（插件声明）`
export const pluginNeedsApproval = (p: PluginInfoDTO) => !p.enabled && !p.loadError && (p.needsReapproval || p.source === 'external')
