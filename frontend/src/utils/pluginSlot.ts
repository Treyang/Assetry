import type {
  MountDTO, PluginInfoDTO, PluginInspectorHeightDTO,
} from '../types/ipc'

/**
 * 插件槽纯逻辑（017 M2-B）：占位矩形钳制、模态抑制下的可见性计算、上报去重，
 * 以及 mountViews / inspectorSections 的匹配过滤。全部纯函数，便于 node --test 直跑。
 * 注意：这里只产出逻辑矩形与匹配结果，不触碰任何 DOM/IPC（DOM 读取在 PluginSlotHost.vue）。
 */

export interface SlotRectInput {
  top: number
  left: number
  width: number
  height: number
}

export interface SlotViewport {
  width: number
  height: number
}

export interface ClampedSlot {
  x: number
  y: number
  width: number
  height: number
  /** 矩形与视口有有效交集且宽高为正时才允许原生层贴位显示。 */
  inViewport: boolean
}

/** 把 getBoundingClientRect 结果钳制到视口内：负坐标截 0，超出右/下界截断，保证原生 WebView 不越窗。 */
export function clampSlotRect(rect: SlotRectInput, viewport: SlotViewport): ClampedSlot {
  const vw = Math.max(0, viewport.width)
  const vh = Math.max(0, viewport.height)
  const x = Math.min(Math.max(0, rect.left), vw)
  const y = Math.min(Math.max(0, rect.top), vh)
  const width = Math.max(0, Math.min(rect.width, vw - x))
  const height = Math.max(0, Math.min(rect.height, vh - y))
  return { x, y, width, height, inViewport: width > 0 && height > 0 }
}

/**
 * 模态遮挡防护的核心判据：任意弹窗/菜单打开（suppressed）或矩形不在视口内时，
 * 必须通知原生层 visible:false 临时收起 WebView，防止原生视图压盖 Vue 弹窗。
 */
export function slotVisible(suppressed: boolean, clamped: ClampedSlot): boolean {
  return !suppressed && clamped.inViewport
}

export interface SlotReportLike {
  pluginId: string
  pageId: string
  page: string
  itemId?: string
  mountUid?: string
  x: number
  y: number
  width: number
  height: number
  visible: boolean
}

function round2(value: number): number {
  return Math.round(value * 100) / 100
}

/** 上报去重：身份字段或取整后的矩形/可见性未变化时不重复通知原生层（滚动微抖不刷屏）。 */
export function shouldReportSlot(prev: SlotReportLike | null, next: SlotReportLike): boolean {
  if (!prev) return true
  return prev.pluginId !== next.pluginId
    || prev.pageId !== next.pageId
    || prev.page !== next.page
    || (prev.itemId ?? '') !== (next.itemId ?? '')
    || (prev.mountUid ?? '') !== (next.mountUid ?? '')
    || prev.visible !== next.visible
    || round2(prev.x) !== round2(next.x)
    || round2(prev.y) !== round2(next.y)
    || round2(prev.width) !== round2(next.width)
    || round2(prev.height) !== round2(next.height)
}

// ---- 扩展点匹配过滤 ----

export interface PluginSidebarEntry {
  key: string
  pluginId: string
  pluginName: string
  pageId: string
  title: string
  icon: string
  page: string
}

/** 已启用插件的 sidebarPages 展开列表（侧栏「扩展工具」分区数据源）。 */
export function enabledSidebarPages(plugins: readonly PluginInfoDTO[]): PluginSidebarEntry[] {
  const out: PluginSidebarEntry[] = []
  for (const plugin of plugins) {
    if (!plugin.enabled || plugin.loadError) continue
    for (const page of plugin.sidebarPages ?? []) {
      out.push({
        key: `${plugin.id}/${page.id}`,
        pluginId: plugin.id,
        pluginName: plugin.name,
        pageId: page.id,
        title: page.title,
        icon: page.icon ?? '',
        page: page.page,
      })
    }
  }
  return out
}

export interface MountViewOption {
  key: string
  pluginId: string
  pluginName: string
  viewId: string
  title: string
  page: string
}

function matchIncludes(values: readonly string[] | undefined, candidates: readonly string[]): boolean {
  if (!values || values.length === 0) return true
  return values.some((value) => candidates.includes(value))
}

/**
 * 当前文件夹匹配到的已启用插件 mountViews。
 * templates 与挂载 kind（system_inbox/user…）或视图模式（gallery/docs）比对；
 * kinds 与当前列表条目的 kind 集合比对（无条目信息且声明了 kinds 时不匹配，避免误挂）。
 */
export function matchMountViews(
  plugins: readonly PluginInfoDTO[],
  mount: MountDTO | null | undefined,
  itemKinds: readonly string[] = [],
): MountViewOption[] {
  if (!mount) return []
  const out: MountViewOption[] = []
  for (const plugin of plugins) {
    if (!plugin.enabled || plugin.loadError) continue
    for (const view of plugin.mountViews ?? []) {
      const match = view.match
      if (!matchIncludes(match?.templates, [mount.kind, mount.viewMode])) continue
      if (!matchIncludes(match?.kinds, itemKinds)) continue
      out.push({
        key: `${plugin.id}/${view.id}`,
        pluginId: plugin.id,
        pluginName: plugin.name,
        viewId: view.id,
        title: view.title,
        page: view.page,
      })
    }
  }
  return out
}

export interface InspectorSectionOption {
  key: string
  pluginId: string
  pluginName: string
  sectionId: string
  title: string
  page: string
  height?: PluginInspectorHeightDTO
}

function normalizeExt(raw: string): string {
  const value = raw.trim().toLowerCase()
  if (!value) return ''
  return value.startsWith('.') ? value : `.${value}`
}

/** 当前条目匹配到的已启用插件 inspectorSections（kinds 与条目 kind 比对，exts 与条目扩展名归一后比对）。 */
export function matchInspectorSections(
  plugins: readonly PluginInfoDTO[],
  item: { kind: string; ext: string } | null | undefined,
): InspectorSectionOption[] {
  if (!item) return []
  const ext = normalizeExt(item.ext)
  const out: InspectorSectionOption[] = []
  for (const plugin of plugins) {
    if (!plugin.enabled || plugin.loadError) continue
    for (const section of plugin.inspectorSections ?? []) {
      const match = section.match
      if (!matchIncludes(match?.kinds, [item.kind])) continue
      if (match?.exts && match.exts.length > 0 && !match.exts.map(normalizeExt).includes(ext)) continue
      out.push({
        key: `${plugin.id}/${section.id}`,
        pluginId: plugin.id,
        pluginName: plugin.name,
        sectionId: section.id,
        title: section.title,
        page: section.page,
        height: section.height,
      })
    }
  }
  return out
}

/** 检查器插件区高度：插件自适应高度（resize 事件）优先，钳制在他声明的 min/max 内，缺省 220。 */
export function inspectorSectionHeight(
  section: { height?: PluginInspectorHeightDTO },
  requested?: number,
): number {
  const min = section.height?.min && section.height.min > 0 ? section.height.min : 0
  const max = section.height?.max && section.height.max > 0 ? section.height.max : 0
  let value = requested && requested > 0 ? requested : 220
  if (min > 0) value = Math.max(value, min)
  if (max > 0) value = Math.min(value, max)
  return Math.round(value)
}

// ---- 权限文案与审批判据（设置页权限确认卡共用） ----

const PERMISSION_LABELS: Record<string, string> = {
  'kv:own': '读写插件私有状态（仅本插件的便签草稿等数据，不碰你的文件）',
  'assets:read': '检索并读取资产文本与图片（只能看到相对路径，看不到本机绝对路径）',
  'assets:write': '在指定目录新建文本文件，并回写自己创建的文本（不能删除或改动其他文件）',
  'notch:badge': '更新顶部挂线入口的角标数量与摘要',
}

export function permissionLabel(permission: string): string {
  return PERMISSION_LABELS[permission] ?? `使用「${permission}」能力（插件声明）`
}

/** 是否需要在启用前弹权限确认卡：外部插件首次启用，或版本升级扩权后 needsReapproval。 */
export function pluginNeedsApproval(plugin: PluginInfoDTO): boolean {
  if (plugin.enabled || plugin.loadError) return false
  return plugin.needsReapproval || plugin.source === 'external'
}
