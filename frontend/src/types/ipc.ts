export type ScopeType = 'all' | 'assets' | 'collections' | 'untagged' | 'mount'
export type ScreenshotRange = 'all' | 'today' | 'week'
export type MountViewMode = 'gallery' | 'docs'
export type MountCapability = 'read_write' | 'read_only'
export type AssetTier = 'asset' | 'source' | ''
export type KindGroup = '' | 'image' | 'video' | 'audio' | 'document' | 'code' | 'other'
export type OpenAction = 'default' | 'reveal' | 'external' | 'quicklook' | 'source'
export type CopyRefKind = 'asset' | 'path' | 'markdown'
export type ThemePreset = 'warm_paper' | 'sage' | 'mist_blue' | 'graphite'
export type ThemeMode = 'system' | 'light' | 'dark'
export type GridViewMode = 'masonry' | 'grid' | 'justified' | 'list'
export type SearchSortBy = 'newest' | 'oldest' | 'name_asc' | 'name_desc' | 'size_desc'
export type SearchMode = 'keyword' | 'hybrid'
export type MarkdownAlertKind = 'note' | 'tip' | 'important' | 'warning' | 'caution'
export type MarkdownTaskState = 'checked' | 'unchecked'
export type MarkdownAlign = 'left' | 'center' | 'right' | 'none'
export type AIAction = 'summarize' | 'translate' | 'key_points'
export type EmbeddingSpace = 'auto' | 'text' | 'image'
export type TileSize = 'S' | 'M' | 'L'
export type TileSkin = 'minimal' | 'capsule' | 'clip-tag' | 'charcoal'

export interface CountsDTO { all: number; assets: number; collections: number; untagged: number }
export interface MountDTO { uid: string; name: string; rootPath: string; kind: string; capability: MountCapability; state: string; itemCount: number; viewMode: MountViewMode; isSystem: boolean; hidden?: boolean }
export interface TagCountDTO { tag: string; count: number }
export interface ExtCountDTO { ext: string; label: string; count: number }
export interface TagCatalog { aliases: Record<string, string[]>; archived: Record<string, boolean>; undo?: string }
export type TagMode = 'create' | 'rename' | 'aliases' | 'merge' | 'delete' | 'save'
export interface SmartView extends SearchReq { id: string; name: string; createdAt: string; keywordOnly?: boolean }
export interface BootstrapDTO { catalog?: TagCatalog; hubDataDir: string; isReadOnly: boolean; counts: CountsDTO; untaggedPreviews?: string[]; mounts: MountDTO[]; tags: TagCountDTO[]; canUndoDelete: boolean; bannerToast?: string }
export interface SearchReq { relatedTag?: string; query: string; scope: ScopeType; mountUid?: string; relPath?: string; platform?: string; kindGroup?: KindGroup; exts?: string[]; tags?: string[]; tagsAny?: string[]; tagsNot?: string[]; scopePinned?: boolean; assetsOnly?: boolean; limit?: number; offset?: number; colors?: string[]; sortBy?: SearchSortBy; searchMode?: SearchMode; createdAfter?: number; createdBefore?: number }
export interface ScreenshotCleanupRuleDTO { id: string; label: string; value: number; unit: 'month' | 'day' }
export interface TagMutationResp { tag: string; affected: number }
export interface ScreenshotItemDTO { id: string; uid: string; title: string; ext: string; sizeBytes: number; createdAt: string }
export interface ScreenshotCleanupPreviewDTO { monthsAgo: number; cutoff: string; count: number; skipped: number; sizeBytes: number; items: ScreenshotItemDTO[]; canCleanup: boolean }
export interface ScreenshotCleanupResultDTO { deleted: number; skipped: number; sizeBytes: number; canUndo: boolean; message: string }
export interface MoveScreenshotsResultDTO { moved: number; message: string }
// 031 精确去重（M1）：涉及字段与 internal/facade/types.go 一致。
export interface DuplicateItemDTO {
  id: string
  uid: string
  title: string
  ext: string
  storage: string
  mountUid: string
  mountName: string
  relPath: string
  sizeBytes: number
  createdAt: string
  inPlace: boolean
  protected: boolean
  protectedReason?: string
  treePinned: boolean
  hasRelations: boolean
  tagCount: number
  hasNote: boolean
  ocrReady: boolean
  needsInPlaceConfirm: boolean
  thumbUrl?: string
  mediaUrl?: string
}
export interface DuplicateGroupDTO {
  sha256: string
  sizeBytes: number
  items: DuplicateItemDTO[]
  recommendedKeepUid: string
  keepLockedUid?: string
  protectedOnly: boolean
  safeToBulkMerge: boolean
  removableCount: number
  removableBytes: number
}
export interface DuplicateScanDTO {
  groups: DuplicateGroupDTO[]
  groupCount: number
  removableCount: number
  removableBytes: number
  safeGroupCount: number
  scanned: number
  hashed: number
  skipped: number
  canScan: boolean
}
export interface DuplicateBadgeDTO { groups: number }
export interface DuplicateMergePreviewReq { keepId: string; removeIds: string[] }
export interface DuplicateMergePreviewDTO {
  keepId: string
  keepUid: string
  keepTitle: string
  removeIds: string[]
  removeCount: number
  removeBytes: number
  mergedTags: string[]
  addedTags: string[]
  mergedNote: string
  noteChanged: boolean
  appendedSources: string[]
  relations: number
  requiresInPlaceConfirm: boolean
  canMerge: boolean
  problem?: string
}
export interface DuplicateMergeReq { keepId: string; removeIds: string[]; confirmInPlace?: boolean; noteOverride?: string }
export interface DuplicateMergeResultDTO { status: 'performed' | 'needs_confirm' | 'failed'; message: string; keepId: string; removed: number; canUndo: boolean; mergedTags: string[]; mergedNote: string }
export interface BatchMergeDuplicatesResultDTO { groups: number; removed: number; bytes: number; skipped: number; canUndo: boolean; message: string }
export interface DuplicateAINoteDTO { note: string; model: string }
export interface DuplicatesFoundEvent { count: number }
// 032 视觉相似图去重与 3D 建模弱提示（M2）。
export interface VisualDuplicateItemDTO {
  id: string
  uid: string
  title: string
  ext: string
  storage: string
  mountUid: string
  mountName: string
  relPath: string
  sizeBytes: number
  createdAt: string
  pixelWidth: number
  pixelHeight: number
  thumbUrl?: string
  mediaUrl?: string
  inPlace: boolean
  protected: boolean
  protectedReason?: string
  treePinned: boolean
  hasRelations: boolean
  tagCount: number
  hasNote: boolean
  ocrReady: boolean
  needsInPlaceConfirm: boolean
  similarity: number
}
export interface VisualDuplicateGroupDTO {
  key: string
  items: VisualDuplicateItemDTO[]
  recommendedKeepUid: string
  keepLockedUid?: string
  protectedOnly: boolean
  minSimilarity: number
}
export interface VisualDuplicateScanDTO {
  imageGroups: VisualDuplicateGroupDTO[]
  modelGroups: VisualDuplicateGroupDTO[]
  indexed: number
  total: number
  threshold: number
  running: boolean
  canIndex: boolean
}
export interface VisualPairResultDTO { status: string; message: string; fromUid?: string; toUid?: string; ignored?: boolean }
export interface IgnoredDuplicatePairDTO { key: string; aUid: string; bUid: string; aTitle: string; bTitle: string; aExists: boolean; bExists: boolean }
export interface IgnoredDuplicatePairsDTO { pairs: IgnoredDuplicatePairDTO[]; count: number }
export interface VisualIndexTriggerDTO { pending: number; message: string }
export interface ItemSummaryDTO { id: string; uid: string; title: string; kind: string; ext: string; sizeBytes: number; pixelWidth: number; pixelHeight: number; aspectRatio: number; mountUid: string; space: string; assetTier: AssetTier; tierLocked: boolean; sourceUrl: string; createdAt: string; updatedAt: string; mediaUrl: string; thumbUrl: string; ocrStatus: string; missing: boolean; blurhash?: string; dominantColors?: string[]; previewText?: string; motionUid?: string; hoverHtmlUrl?: string }
export interface ItemGroupDTO { key: string; cover: ItemSummaryDTO; memberCount: number; hasVideo: boolean; tags: string[]; displayTitle: string; hoverVideoUrl?: string; members?: ItemSummaryDTO[] }
export interface SearchResp { groups: ItemGroupDTO[]; total: number; availableExts: ExtCountDTO[]; topTags: TagCountDTO[]; revision: string; nextOffset: number }
export interface RelationLinkDTO { uid: string; title: string; kind: string; missing?: boolean }
export interface ItemDetailDTO extends ItemSummaryDTO { suggestedTags?: string[]; tags: string[]; note: string; localFilePath: string; relativePath: string; mountName: string; ocrText: string; aiSummary: string; postText: string; postAuthor: string; sourceLinks: RelationLinkDTO[]; derivedLinks: RelationLinkDTO[]; members: ItemSummaryDTO[]; canEditText: boolean }
export interface RenderMarkdownReq { itemId: string; content?: string }
export interface MarkdownNodeDTO { type: string; children?: MarkdownNodeDTO[]; text?: string; level?: number; language?: string; ordered?: boolean; start?: number; task?: MarkdownTaskState; header?: boolean; alert?: MarkdownAlertKind; align?: MarkdownAlign[]; label?: string; dest?: string; title?: string; blockedExternal?: boolean; unresolved?: boolean; targetItemId?: string }
export interface MarkdownASTDTO { itemId: string; root: MarkdownNodeDTO }
export interface FileChangedEvent { itemId: string; mtimeNs: string }
export interface TextFileDTO { itemId: string; content: string; size: number; mtimeNs: string; sha256: string }
export interface TextBaselineDTO { size: number; mtimeNs: string; sha256: string }
export interface SaveTextFileReq { itemId: string; content: string; expected: TextBaselineDTO }
export interface CreateNoteReq { mountUid?: string; title: string; body: string; tags?: string[]; journalToday?: boolean }
export interface UpdateItemMetaReq { itemId: string; title?: string; note?: string }
export interface AddTagReq { itemIds: string[]; tag: string }
export interface RemoveTagReq { itemId: string; tag: string }
export interface SetTierReq { itemIds: string[]; tier: 'asset' | 'source'; unlock?: boolean }
export interface MoveToMountReq { itemIds: string[]; targetMountUid: string }
export interface BatchMutationResp { affected: number; updated: number; message?: string }
export interface SetThumbPriorityReq { itemIds: string[] }
export interface AIProviderPresetDTO { id: string; name: string; kind: string; baseUrl: string; description: string; requiresApiKey: boolean }
export interface RunAIActionReq { itemId: string; action: AIAction; targetLang?: string; selection?: string; requestId?: string }
export interface RunAIActionResp { output: string; model: string; action: AIAction; currentNote: string }
export interface ApplyAIActionNoteReq { itemId: string; content: string; expectedNote: string }
export interface SaveAIActionMarkdownReq { itemId: string; title?: string; content: string; targetMountUid?: string }
export interface GetSimilarItemsReq { itemId: string; space?: EmbeddingSpace; limit?: number }
export interface EmbeddingStatusDTO { textModel: string; imageModel: string; indexed: number; total: number; running: boolean; lastError?: string }
export interface DeleteItemsReq { itemIds: string[]; confirmed?: boolean }
export interface DeleteItemsResp { outcome: 'performed' | 'needs_confirm' | 'failed'; message: string; pendingTitle?: string; pendingCount?: number; canUndo: boolean }
export interface UndoDeleteResp { restored: boolean; itemId?: string; title?: string; message: string; canUndo: boolean }
export interface OpenItemReq { displayed?: boolean; itemId: string; action: OpenAction }
export interface CopyRefReq { displayed?: boolean; itemId: string; kind: CopyRefKind }
export interface CopyRefResp { text: string }
export interface AddMountReq { path: string; displayName?: string; defaultTier?: string; template?: string; capability?: MountCapability }
export interface CreateWorkspaceMountReq { name: string; parentDir?: string; displayName?: string; defaultTier?: string; template?: string; capability?: MountCapability }
export interface IngestDroppedFilesReq { paths: string[]; targetMountUid?: string }
export interface TreeNodeDTO { path: string; name: string; depth: number; fileCount: number; totalCount: number; children: TreeNodeDTO[] }
export interface FileDropPayload { paths: string[] }
export interface RenameMountReq { mountUid: string; name: string }
export interface UpdateMountPropsReq { mountUid: string; name?: string; capability?: MountCapability; template?: MountViewMode }
export interface DissolveMountReq { mountUid: string; removeItems: boolean }
export interface DissolveMountResp { moved: number; removeItems: boolean; message: string }
export interface RenameItemReq { itemId: string; newName: string }
export interface SaveCollectionReq { itemId: string; targetMountUid: string }
export interface ExportResultDTO { canceled: boolean; outputPath: string; itemCount: number; groupCount: number; bytesWritten: number }
export interface RelocateMountReq { mountUid: string; newPath: string }
export interface CorruptStateDTO { isActive: boolean; errorText: string; latestBackupPath: string; readOnlyMode: boolean }
export interface PendingPairDTO { extensionId: string; extensionName: string; origin: string }
export interface BridgeStatusDTO { running: boolean; port: number; pairedCount: number; errorText?: string; pendingPair?: PendingPairDTO }
export interface CollectionPlatformDTO { id: string; label: string; hosts: string[]; bookmarkUrl?: string; enabled: boolean; builtin: boolean }
export interface ImportBookmarksReq { platformId?: string; extraTags?: string[] }
export interface ImportBookmarksContentReq { content: string; formatHint?: string; platformId?: string; extraTags?: string[] }
export interface ImportBookmarksResultDTO { canceled: boolean; source?: string; total: number; imported: number; skipped: number; failed: number; message: string }
export interface PreferencesDTO {
  smartViews?: SmartView[]
  displayName: string; initials: string; avatarTone: string; email: string; role: string; bio: string
  themePreset: string; primaryHex: string; surfaceHex: string; fontFamily: string; fontSizePx: number
  notchEnabled: boolean; notchHoverExpand: boolean; notchHoverDelayMs: number
  notchShowRecent: boolean; notchShowQuickText: boolean; notchShowOrganize: boolean
  defaultDropMountUid: string; lastWorkspaceDir: string; appVersion: string; fontScale?: number
  collectionPlatforms?: CollectionPlatformDTO[]; screenshotCleanupRules?: ScreenshotCleanupRuleDTO[]; notchLine: NotchLinePrefsDTO; availableNotchEntries: NotchEntryDescriptorDTO[]
  capture?: CapturePrefsDTO | null; hotkeys?: HotkeysPrefsDTO | null
  themeMode?: ThemeMode; accentTone?: string; accentHex?: string; gridView?: GridViewMode; gridDensity?: number; gridSize?: number; showCardTitles?: boolean
}
export interface PaceChangedEvent { level: 'normal' | 'reduced' | 'paused'; thermal: string; memoryPressure: string; onBattery: boolean; motionPaused: boolean }
export interface CapturePrefsDTO { autoTakeover: boolean; allowOverrideCustom: boolean }
export interface CaptureStatusDTO { enabled: boolean; active: boolean; targetDir: string; conflictKind: string; conflictMessage?: string; originalLocation?: string; hasBackupLock: boolean }
export interface SetCaptureTakeoverReq { enabled: boolean; confirmCustomOverride?: boolean }
export interface HotkeyBindingDTO { enabled: boolean; accelerator: string }
export interface HotkeysPrefsDTO { quickSearch: HotkeyBindingDTO; quickNote: HotkeyBindingDTO; toggleNotch: HotkeyBindingDTO }
export interface HotkeyActionStatusDTO { action: 'quick_search' | 'quick_note' | 'toggle_notch' | string; label: string; accelerator: string; enabled: boolean; registered: boolean; errorText?: string }
export interface DesktopIntegrationStatusDTO { packaged: boolean; openAtLogin: boolean; loginError?: string; hotkeys: HotkeyActionStatusDTO[] }
export interface SetOpenAtLoginReq { enabled: boolean }
export interface AIEnabledModel { id: string; alias?: string; context_window?: number; max_output_tokens?: number; reasoning_effort?: string; temperature?: number; supports_vision?: boolean }
export interface AIModelCache { fetched_at: number; ids: string[]; base_url: string }
export interface AIProvider { id: string; name: string; kind: string; base_url: string; api_key: string; timeout_sec: number; models: AIModelCache; enabled_models?: AIEnabledModel[] }
export interface AIFeatureBinding { enabled: boolean; provider_id: string; model: string }
export interface AIRuleScope { library_root: string; area: 'all' | 'materials' | 'collections' | ''; platforms: string[]; kinds: string[]; tags: string[] }
export interface AIRuleOutput { target: 'meta' | 'note_append'; format: 'plain' | 'bullets' | 'markdown'; max_chars: number }
export interface AIFeatureRule { id: string; name: string; kind: 'distill' | 'custom'; enabled: boolean; provider_id: string; model: string; scope: AIRuleScope; prompt: string; output: AIRuleOutput; updated_at: number }
export interface AISettings { version: number; providers: AIProvider[]; features: Record<string, AIFeatureBinding>; rules: AIFeatureRule[] }
export interface AISummaryProgress { running: boolean; done: number; total: number; failed: number; lastError: string }
export interface AISettingsResp { settings: AISettings; loadWarning?: string; progress: AISummaryProgress }
export interface AIRuleTrialResult { rule_id: string; rule_name: string; item_id: string; group_key: string; model: string; output: string; target: string; format: string; in_scope: boolean; member_ids: string[]; meta_raw: string[]; generation: number; note_raw: string; note_raws: string[] }
export interface PluginAssetsWriteDTO { targets: string[]; kinds: string[] }
export interface PluginSidebarPageDTO { id: string; title: string; page: string; icon?: string }
export interface PluginMountMatchDTO { templates?: string[]; kinds?: string[] }
export interface PluginMountViewDTO { id: string; title: string; page: string; match?: PluginMountMatchDTO }
export interface PluginInspectorMatchDTO { kinds?: string[]; exts?: string[] }
export interface PluginInspectorHeightDTO { min?: number; max?: number }
export interface PluginInspectorSectionDTO { id: string; title: string; page: string; match?: PluginInspectorMatchDTO; height?: PluginInspectorHeightDTO }
export interface PluginEntryActionDTO { type: string; page?: string; route?: string; width?: number; height?: number }
export interface PluginNotchEntryDTO { id: string; title: string; icon?: string; action: PluginEntryActionDTO; badge?: boolean }
export interface PluginInfoDTO { id: string; name: string; version: string; description?: string; source: string; enabled: boolean; needsReapproval: boolean; permissions: string[]; grantedPermissions: string[]; loadError?: string; warnings?: string[]; assetsWrite?: PluginAssetsWriteDTO; sidebarPages: PluginSidebarPageDTO[]; mountViews: PluginMountViewDTO[]; inspectorSections: PluginInspectorSectionDTO[]; notchEntries: PluginNotchEntryDTO[] }
export interface EnablePluginReq { pluginId: string; permissions?: string[] }
export interface UninstallPluginReq { pluginId: string; removeData?: boolean }
export interface SetMountPluginViewReq { mountUid: string; viewKey: string }
export interface OverlayToastDTO { id: number; message: string; showUndo?: boolean }
export interface OverlayTooltipDTO { visible: boolean; text?: string; x?: number; y?: number }
export interface ToastActionEvent { action: 'dismiss' | 'undo'; id: number }
export interface PluginSlotReq { pluginId: string; pageId: string; page: string; itemId?: string; mountUid?: string; x: number; y: number; width: number; height: number; radii?: [number, number, number, number]; visible: boolean }
export interface OpenPluginPageEvent { pluginId: string; pageId: string; page: string }
export interface PluginPageCloseEvent { pluginId: string }
export interface PluginPageResizeEvent { pluginId: string; height: number }
export interface TileStyleDTO { size: TileSize | ''; skin: TileSkin | ''; accent?: string }
export interface NotchLineEntryPrefDTO { key: string; enabled: boolean; order: number }
export interface NotchLinePrefsDTO { entries: NotchLineEntryPrefDTO[]; styleOverrides: Record<string, TileStyleDTO>; defaultItemSize: TileSize; defaultItemSkin: TileSkin; pins: string[]; dismissed: string[]; clearedAt: number }
export interface NotchEntryDescriptorDTO { key: string; source: string; pluginId?: string; entryId: string; title: string; iconName?: string; action: PluginEntryActionDTO; defaultStyle: TileStyleDTO; badgeEnabled: boolean; badge?: number; summary?: string; progress?: number }
export interface LineFilterEvent { filter: 'pins' | 'recent' }
export interface AssetVersionDTO {
  versionNum: number
  snapshotSha: string
  contentKind: string
  byteSize: number
  note: string
  mimeType: string
  ext: string
  createdAt: string
  mediaUrl?: string
}
export interface AssetTreeNodeDTO {
  id: string
  parentId: string
  nodeKind: 'branch' | 'asset'
  name: string
  assetKind?: string
  itemId?: string
  itemUid?: string
  sortOrder: number
  usageHint?: string
  pinnedVersion?: number
  latestVersion?: number
  offline?: boolean
  sourceLabel?: string
  versions?: AssetVersionDTO[]
}
export interface AssetTreeResp { nodes: AssetTreeNodeDTO[] }
export interface AssetVersionsResp { itemId: string; pinnedVersion: number; latestVersion: number; versions: AssetVersionDTO[] }
export interface AssetVersionContentDTO { version: AssetVersionDTO; text: string }
export interface CreateTreeBranchReq { parentId: string; name: string }
export interface RenameTreeBranchReq { id: string; name: string }
export interface MoveTreeNodeReq { id: string; targetParentId: string; beforeId: string }
export interface CurateAssetReq { itemId: string; branchId: string; usageHint?: string; note?: string }
export interface CommitAssetVersionReq { itemId: string; content?: string; note?: string }
export interface PinAssetVersionReq { itemId: string; versionNum: number }
export interface ReadAssetVersionReq { itemId: string; versionNum: number }
export interface StartItemDragReq { displayed?: boolean; itemIds: string[]; width?: number; height?: number }
export interface StartItemDragResp { started: boolean }

export interface WorkPoint { x: number; y: number }
export interface WorkMark { uid: string; hash: string; text: string; point?: WorkPoint; at: number; replaces?: number }
export interface WorkFile { readOnly: boolean; uid: string; name: string; hash: string; kind: string; changed: boolean; related: boolean; pending: boolean; problem: string }
export interface WorkDesk {
  library: string
  work: { id: string; title: string; revision: number; main: string; marks: WorkMark[] | null; sources: Record<number, string> | null }
  choices: { id: string; title: string; matches: boolean }[]
  files: WorkFile[]
  active: boolean; latest: number; pinned: number
}
export interface WorkQuery { id: string; ids: string[] }
export interface WorkEdit extends WorkQuery {
  library: string; revision: number; latest: number; title: string; target: string; branch: string
  action: 'save' | 'bind' | 'adopt' | 'restore' | 'revise' | 'relate' | 'unlink' | 'remove' | 'accept' | 'mark'
  hashes: string[]; text: string; point?: WorkPoint; replaces: number
}
export interface WorkExport { id: string; library: string; revision: number; version: number; expected: number; files: string[]; marks: number[] }
