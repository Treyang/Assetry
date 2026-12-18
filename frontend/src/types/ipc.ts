export type ScopeType = 'all' | 'assets' | 'collections' | 'untagged' | 'mount' | 'triage'
export type MountViewMode = 'gallery' | 'docs'
export type MountCapability = 'read_write' | 'read_only'
export type AssetTier = 'asset' | 'source' | ''
export type KindGroup = '' | 'image' | 'video' | 'audio' | 'document' | 'code' | 'other'
export type OpenAction = 'default' | 'reveal' | 'external' | 'quicklook'
export type CopyRefKind = 'path' | 'markdown'
export type ThemePreset = 'warm_paper' | 'sage' | 'mist_blue' | 'graphite'
/** 018 Pond 主题与画廊视图契约（M1a 前端先行，后端 M1b/M2 逐步回填）。 */
export type ThemeMode = 'system' | 'light' | 'dark'
export type GridViewMode = 'masonry' | 'grid' | 'justified' | 'list'
export type SearchSortBy = 'newest' | 'oldest' | 'name_asc' | 'name_desc' | 'size_desc'
export type SearchMode = 'keyword' | 'hybrid'

export interface CountsDTO { all: number; assets: number; collections: number; untagged: number }
export interface MountDTO {
  uid: string; name: string; rootPath: string; kind: string
  capability: MountCapability; state: string; itemCount: number
  viewMode: MountViewMode; isSystem: boolean
}
export interface TagCountDTO { tag: string; count: number }
export interface ExtCountDTO { ext: string; label: string; count: number }
export interface BootstrapDTO {
  hubDataDir: string; isReadOnly: boolean; counts: CountsDTO
  mounts: MountDTO[]; tags: TagCountDTO[]; canUndoDelete: boolean; bannerToast?: string
}
export interface SearchReq {
  query: string; scope: ScopeType; mountUid?: string; relPath?: string
  platform?: string; kindGroup?: KindGroup; exts?: string[]; tags?: string[]
  scopePinned?: boolean; assetsOnly?: boolean; limit?: number; offset?: number
  /** M2：十六进制主色筛选（如 ["#2b4c7e"]）。 */
  colors?: string[]
  /** M1a/M2：排序（缺省 newest，与后端默认一致）。 */
  sortBy?: SearchSortBy
  /** M5：语义混合检索开关（缺省 keyword，后端未就绪时静默回退）。 */
  searchMode?: SearchMode
}
export interface ItemSummaryDTO {
  id: string; uid: string; title: string; kind: string; ext: string
  sizeBytes: number; pixelWidth: number; pixelHeight: number; aspectRatio: number
  mountUid: string; space: string; assetTier: AssetTier; tierLocked: boolean
  sourceUrl: string; createdAt: string; updatedAt: string; mediaUrl: string
  thumbUrl: string; ocrStatus: string; missing: boolean
  /** M2：4×3 BlurHash 占位（M1a 前端先行兼容缺省）。 */
  blurhash?: string
  /** M2：4096 桶 Top5 主色板（hex 数组，用于卡片底色与按色筛选）。 */
  dominantColors?: string[]
  /** 019：笔记类正文节选，富占位用（无数据时缺省）。 */
  previewText?: string
  /** 020：本地 HTML 沙箱预览地址（assetry-media://web/…），悬停实时渲染动画用。 */
  hoverHtmlUrl?: string
}
export interface ItemGroupDTO {
  key: string; cover: ItemSummaryDTO; memberCount: number
  hasVideo: boolean; tags: string[]; displayTitle: string; hoverVideoUrl?: string
  /** 分诊组卡可携带组成员；旧版缺省时按封面单项处理。 */
  members?: ItemSummaryDTO[]
}
export interface SearchResp {
  groups: ItemGroupDTO[]; total: number
  availableExts: ExtCountDTO[]; topTags: TagCountDTO[]
  /** 数据版本指纹（字符串防精度截断）；后台变更时变化，前端据此判断是否需要保位刷新。 */
  revision: string
  /** 下一页 offset；-1 表示无下一页。 */
  nextOffset: number
}
/** kind 为血缘关系类型（derived_from / saved_from / promoted_from）；missing 时标题为固定提示且不可点。 */
export interface RelationLinkDTO { uid: string; title: string; kind: string; missing?: boolean }
export interface ItemDetailDTO extends ItemSummaryDTO {
  tags: string[]; note: string; localFilePath: string; relativePath: string
  mountName: string; ocrText: string; aiSummary: string; postText: string
  postAuthor: string; sourceLinks: RelationLinkDTO[]; derivedLinks: RelationLinkDTO[]; members: ItemSummaryDTO[]
  canEditText: boolean
}
export interface RenderMarkdownReq { itemId: string; content?: string }
export type MarkdownAlertKind = 'note' | 'tip' | 'important' | 'warning' | 'caution'
export type MarkdownTaskState = 'checked' | 'unchecked'
export type MarkdownAlign = 'left' | 'center' | 'right' | 'none'
/** 后端白名单 AST 节点：块级 root/heading/paragraph/list/list_item/blockquote/alert/code_block/table/table_row/table_cell/thematic_break；
 *  行内 text/code/em/strong/del/link/image/soft_break/hard_break。未用字段省略，前端以 Vue h() 逐节点渲染（零 HTML 直插）。 */
export interface MarkdownNodeDTO {
  type: string; children?: MarkdownNodeDTO[]; text?: string; level?: number
  language?: string; ordered?: boolean; start?: number; task?: MarkdownTaskState
  header?: boolean; alert?: MarkdownAlertKind; align?: MarkdownAlign[]
  label?: string; dest?: string; title?: string
  blockedExternal?: boolean; unresolved?: boolean; targetItemId?: string
}
export interface MarkdownASTDTO { itemId: string; root: MarkdownNodeDTO }
export interface FileChangedEvent { itemId: string; mtimeNs: string }
export interface TextFileDTO { itemId: string; content: string; size: number; mtimeNs: string; sha256: string }
export interface TextBaselineDTO { size: number; mtimeNs: string; sha256: string }
export interface SaveTextFileReq { itemId: string; content: string; expected: TextBaselineDTO }
export interface CreateNoteReq {
  mountUid?: string; title: string; body: string; tags?: string[]; journalToday?: boolean
}
export interface UpdateItemMetaReq { itemId: string; title?: string; note?: string }
export interface AddTagReq { itemIds: string[]; tag: string }
export interface RemoveTagReq { itemId: string; tag: string }
export interface SetTierReq { itemIds: string[]; tier: 'asset' | 'source'; unlock?: boolean }
export interface MoveToMountReq { itemIds: string[]; targetMountUid: string }
export interface BatchMutationResp { affected: number; updated: number; message?: string }

// ---- 018 M3/M4/M5 共享 IPC（严格对应 facade/types.go 与 Spec 5.3） ----
export interface SnoozeItemsReq { itemIds: string[]; days?: number }
export interface SetThumbPriorityReq { itemIds: string[] }
export interface UnsnoozeItemsReq { itemIds: string[] }
export interface AIProviderPresetDTO {
  id: string; name: string; kind: string; baseUrl: string; description: string; requiresApiKey: boolean
}
export type AIAction = 'summarize' | 'translate' | 'key_points'
export interface RunAIActionReq { itemId: string; action: AIAction; targetLang?: string; selection?: string }
export interface RunAIActionResp { output: string; model: string; action: AIAction; currentNote: string }
export interface ApplyAIActionNoteReq { itemId: string; content: string; expectedNote: string }
export interface SaveAIActionMarkdownReq { itemId: string; title?: string; content: string; targetMountUid?: string }
export type EmbeddingSpace = 'auto' | 'text' | 'image'
export interface GetSimilarItemsReq { itemId: string; space?: EmbeddingSpace; limit?: number }
export interface EmbeddingStatusDTO {
  textModel: string; imageModel: string; indexed: number; total: number
  running: boolean; lastError?: string
}
export interface DeleteItemsReq { itemIds: string[]; confirmed?: boolean }
export interface DeleteItemsResp {
  outcome: 'performed' | 'needs_confirm' | 'failed'; message: string
  pendingTitle?: string; pendingCount?: number; canUndo: boolean
}
export interface UndoDeleteResp {
  restored: boolean; itemId?: string; title?: string; message: string; canUndo: boolean
}
export interface OpenItemReq { itemId: string; action: OpenAction }
export interface CopyRefReq { itemId: string; kind: CopyRefKind }
export interface CopyRefResp { text: string }
export interface AddMountReq {
  path: string; displayName?: string; defaultTier?: string; template?: string
  capability?: MountCapability
}
export interface CreateWorkspaceMountReq {
  name: string; parentDir?: string; displayName?: string; defaultTier?: string
  template?: string; capability?: MountCapability
}
export interface IngestDroppedFilesReq { paths: string[]; targetMountUid?: string }
export interface TreeNodeDTO {
  path: string; name: string; depth: number; fileCount: number
  totalCount: number; children: TreeNodeDTO[]
}
export interface FileDropPayload { paths: string[] }
export interface RenameItemReq { itemId: string; newName: string }
export interface SaveCollectionReq { itemId: string; targetMountUid: string }
export interface ExportResultDTO {
  canceled: boolean; outputPath: string; itemCount: number
  groupCount: number; bytesWritten: number
}
export interface RelocateMountReq { mountUid: string; newPath: string }
export interface CorruptStateDTO {
  isActive: boolean; errorText: string; latestBackupPath: string; readOnlyMode: boolean
}
export interface PendingPairDTO { extensionId: string; extensionName: string; origin: string }
export interface BridgeStatusDTO {
  running: boolean; port: number; pairedCount: number; errorText?: string
  pendingPair?: PendingPairDTO
}
export interface PreferencesDTO {
  displayName: string; initials: string; avatarTone: string; email: string; role: string; bio: string
  themePreset: string; primaryHex: string; surfaceHex: string; fontFamily: string; fontSizePx: number
  notchEnabled: boolean; notchHoverExpand: boolean; notchHoverDelayMs: number
  notchShowRecent: boolean; notchShowQuickText: boolean; notchShowOrganize: boolean
  defaultDropMountUid: string; lastWorkspaceDir: string; appVersion: string; fontScale?: number
  smartViews: SmartViewPreset[]
  notchLine: NotchLinePrefsDTO
  availableNotchEntries: NotchEntryDescriptorDTO[]
  capture?: CapturePrefsDTO | null
  hotkeys?: HotkeysPrefsDTO | null
  /** 018 Pond 外观偏好（缺省安全回落：system / orange / masonry）。 */
  themeMode?: ThemeMode
  accentTone?: string
  accentHex?: string
  gridView?: GridViewMode
  gridDensity?: number
  showCardTitles?: boolean
}

/** 018 M2 `assetry:pace-changed` 桌面事件载荷：驱动 html[data-motion-paused]。 */
export interface PaceChangedEvent {
  level: 'normal' | 'reduced' | 'paused'
  thermal: string
  memoryPressure: string
  onBattery: boolean
  motionPaused: boolean
}
export interface CapturePrefsDTO { autoTakeover: boolean; allowOverrideCustom: boolean }
export interface CaptureStatusDTO {
  enabled: boolean; active: boolean; targetDir: string
  conflictKind: string; conflictMessage?: string; originalLocation?: string
  hasBackupLock: boolean
}
export interface SetCaptureTakeoverReq { enabled: boolean; confirmCustomOverride?: boolean }
// ---- 023 本地 .app 打包、开机自启与全局快捷键 ----
export interface HotkeyBindingDTO { enabled: boolean; accelerator: string }
export interface HotkeysPrefsDTO {
  quickSearch: HotkeyBindingDTO
  quickNote: HotkeyBindingDTO
  toggleNotch: HotkeyBindingDTO
}
export interface HotkeyActionStatusDTO {
  action: 'quick_search' | 'quick_note' | 'toggle_notch' | string
  label: string
  accelerator: string
  enabled: boolean
  registered: boolean
  errorText?: string
}
export interface DesktopIntegrationStatusDTO {
  packaged: boolean
  openAtLogin: boolean
  loginError?: string
  hotkeys: HotkeyActionStatusDTO[]
}
export interface SetOpenAtLoginReq { enabled: boolean }
export interface AIEnabledModel {
  id: string; alias?: string; context_window?: number; max_output_tokens?: number
  reasoning_effort?: string; temperature?: number; supports_vision?: boolean
}
export interface AIModelCache { fetched_at: number; ids: string[]; base_url: string }
export interface AIProvider {
  id: string; name: string; kind: string; base_url: string; api_key: string
  timeout_sec: number; models: AIModelCache; enabled_models?: AIEnabledModel[]
}
export interface AIFeatureBinding { enabled: boolean; provider_id: string; model: string }
export interface AIRuleScope {
  library_root: string; area: 'all' | 'materials' | 'collections' | ''
  platforms: string[]; kinds: string[]; tags: string[]
}
export interface AIRuleOutput { target: 'meta' | 'note_append'; format: 'plain' | 'bullets' | 'markdown'; max_chars: number }
export interface AIFeatureRule {
  id: string; name: string; kind: 'distill' | 'custom'; enabled: boolean
  provider_id: string; model: string; scope: AIRuleScope; prompt: string
  output: AIRuleOutput; updated_at: number
}
export interface AISettings {
  version: number; providers: AIProvider[]
  features: Record<string, AIFeatureBinding>; rules: AIFeatureRule[]
}
export interface AISummaryProgress { running: boolean; done: number; total: number; failed: number; lastError: string }
export interface AISettingsResp { settings: AISettings; loadWarning?: string; progress: AISummaryProgress }
export interface AIRuleTrialResult {
  rule_id: string; rule_name: string; item_id: string; group_key: string; model: string
  output: string; target: string; format: string; in_scope: boolean
  member_ids: string[]; meta_raw: string[]; generation: number; note_raw: string; note_raws: string[]
}
export interface SmartViewPreset {
  id: string; name: string; query: string; scope: ScopeType; mountUid?: string
  platform?: string; kindGroup: KindGroup; exts: string[]; tags: string[]
  scopePinned: boolean; assetsOnly?: boolean; relPath?: string; createdAt: string
}

// ---- 017 M2-B 插件管理与插件槽（与 facade DTO 一一对应；插件页经原生 Untrusted WebView 槽呈现，禁 iframe） ----
export interface PluginAssetsWriteDTO { targets: string[]; kinds: string[] }
export interface PluginSidebarPageDTO { id: string; title: string; page: string; icon?: string }
export interface PluginMountMatchDTO { templates?: string[]; kinds?: string[] }
export interface PluginMountViewDTO { id: string; title: string; page: string; match?: PluginMountMatchDTO }
export interface PluginInspectorMatchDTO { kinds?: string[]; exts?: string[] }
export interface PluginInspectorHeightDTO { min?: number; max?: number }
export interface PluginInspectorSectionDTO {
  id: string; title: string; page: string
  match?: PluginInspectorMatchDTO; height?: PluginInspectorHeightDTO
}
export interface PluginEntryActionDTO {
  type: string; page?: string; route?: string; width?: number; height?: number
}
export interface PluginNotchEntryDTO {
  id: string; title: string; icon?: string; action: PluginEntryActionDTO; badge?: boolean
}
export interface PluginInfoDTO {
  id: string; name: string; version: string; description?: string
  source: string; enabled: boolean; needsReapproval: boolean
  permissions: string[]; grantedPermissions: string[]
  loadError?: string; warnings?: string[]; assetsWrite?: PluginAssetsWriteDTO
  sidebarPages: PluginSidebarPageDTO[]; mountViews: PluginMountViewDTO[]
  inspectorSections: PluginInspectorSectionDTO[]; notchEntries: PluginNotchEntryDTO[]
}
export interface EnablePluginReq { pluginId: string; permissions?: string[] }
export interface UninstallPluginReq { pluginId: string; removeData?: boolean }
export interface SetMountPluginViewReq { mountUid: string; viewKey: string }
/** Vue 占位宿主上报的原生插件槽矩形（窗口内容坐标）；visible=false 或宽高≤0 表示暂时收起原生 WebView。 */
export interface PluginSlotReq {
  pluginId: string; pageId: string; page: string; itemId?: string; mountUid?: string
  x: number; y: number; width: number; height: number; visible: boolean
}
export interface OpenPluginPageEvent { pluginId: string; pageId: string; page: string }
export interface PluginPageCloseEvent { pluginId: string }
export interface PluginPageResizeEvent { pluginId: string; height: number }

// ---- 017 M3 挂线配置（S/M/L × minimal/capsule/clip-tag/charcoal，与 facade DTO 一一对应） ----
export type TileSize = 'S' | 'M' | 'L'
export type TileSkin = 'minimal' | 'capsule' | 'clip-tag' | 'charcoal'
export interface TileStyleDTO { size: TileSize | ''; skin: TileSkin | ''; accent?: string }
export interface NotchLineEntryPrefDTO { key: string; enabled: boolean; order: number }
export interface NotchLinePrefsDTO {
  entries: NotchLineEntryPrefDTO[]
  styleOverrides: Record<string, TileStyleDTO>
  defaultItemSize: TileSize
  defaultItemSkin: TileSkin
  pins: string[]
  dismissed: string[]
  clearedAt: number
}
export interface NotchEntryDescriptorDTO {
  key: string; source: string; pluginId?: string; entryId: string; title: string
  iconName?: string; action: PluginEntryActionDTO; defaultStyle: TileStyleDTO
  badgeEnabled: boolean; badge?: number; summary?: string; progress?: number
}
export interface LineFilterEvent { filter: 'pins' | 'recent' }
