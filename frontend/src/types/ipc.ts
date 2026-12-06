export type ScopeType = 'all' | 'assets' | 'collections' | 'untagged' | 'mount'
export type MountViewMode = 'gallery' | 'docs'
export type MountCapability = 'read_write' | 'read_only'
export type AssetTier = 'asset' | 'source' | ''
export type KindGroup = '' | 'image' | 'video' | 'audio' | 'document' | 'code' | 'other'
export type OpenAction = 'default' | 'reveal' | 'external' | 'quicklook'
export type CopyRefKind = 'path' | 'markdown'

export interface CountsDTO {
  all: number
  assets: number
  collections: number
  untagged: number
}

export interface MountDTO {
  uid: string
  name: string
  rootPath: string
  kind: string
  capability: MountCapability | string
  state: string
  itemCount: number
  viewMode: MountViewMode
  isSystem: boolean
}

export interface TagCountDTO {
  tag: string
  count: number
}

export interface ExtCountDTO {
  ext: string
  count: number
}

export interface BootstrapDTO {
  hubDataDir: string
  isReadOnly: boolean
  counts: CountsDTO
  mounts: MountDTO[]
  tags: TagCountDTO[]
  canUndoDelete: boolean
}

export interface SearchReq {
  query: string
  scope: ScopeType
  mountUid?: string
  relPath?: string
  platform?: string
  kindGroup?: KindGroup
  exts?: string[]
  tags?: string[]
  scopePinned?: boolean
  limit?: number
}

export interface ItemSummaryDTO {
  id: string
  uid: string
  title: string
  kind: string
  ext: string
  sizeBytes: number
  pixelWidth: number
  pixelHeight: number
  aspectRatio: number
  mountUid: string
  space: string
  assetTier: AssetTier
  tierLocked: boolean
  sourceUrl: string
  createdAt: string
  updatedAt: string
  mediaUrl: string
  thumbUrl: string
  ocrStatus: string
  hasPromptMeta: boolean
  missing: boolean
}

export interface ItemGroupDTO {
  key: string
  cover: ItemSummaryDTO
  memberCount: number
  hasVideo: boolean
  tags: string[]
  displayTitle: string
}

export interface SearchResp {
  groups: ItemGroupDTO[]
  total: number
  availableExts: ExtCountDTO[]
  topTags: TagCountDTO[]
}

export interface PromptMetaDTO {
  prompt: string
  negativePrompt?: string
  parameters?: string
  source?: string
}

export interface SourceLinkDTO {
  uid: string
  title: string
  kind: string
}

export interface ItemDetailDTO extends ItemSummaryDTO {
  note: string
  localFilePath: string
  relativePath: string
  mountName: string
  ocrText: string
  aiSummary: string
  postText: string
  postAuthor: string
  promptMeta?: PromptMetaDTO
  sourceLinks: SourceLinkDTO[]
  members: ItemSummaryDTO[]
  canEditText: boolean
}

export interface TextFileDTO {
  itemId: string
  content: string
  size: number
  mtimeNs: string
  sha256: string
}

export interface SaveTextFileReq {
  itemId: string
  content: string
  baseSize: number
  baseMtimeNs: string
  baseSha256: string
}

export interface CreateNoteReq {
  mountUid?: string
  title: string
  body: string
  tags?: string[]
  journalToday?: boolean
}

export interface UpdateItemMetaReq {
  itemId: string
  title?: string
  note?: string
}

export interface AddTagReq {
  itemIds: string[]
  tag: string
}

export interface RemoveTagReq {
  itemId: string
  tag: string
}

export interface SetTierReq {
  itemIds: string[]
  tier: 'asset' | 'source'
}

export interface MoveToMountReq {
  itemIds: string[]
  targetMountUid: string
}

export interface BatchMutationResp {
  updated: number
  affected?: number
  message?: string
}

export interface DeleteItemsReq {
  itemIds: string[]
  confirmed?: boolean
}

export interface DeleteItemsResp {
  outcome: 'performed' | 'needs_confirm' | 'failed'
  message: string
  pendingTitle?: string
  pendingCount?: number
  canUndo: boolean
}

export interface UndoDeleteResp {
  restored: boolean
  itemId?: string
  title?: string
  canUndo: boolean
}

export interface OpenItemReq {
  itemId: string
  action: OpenAction
}

export interface CopyRefReq {
  itemId: string
  kind: CopyRefKind
}

export interface CopyRefResp {
  text: string
}

export interface AddMountReq {
  path: string
  name?: string
  capability?: MountCapability
}

export interface CreateWorkspaceMountReq {
  name: string
  parentDir?: string
  capability?: MountCapability
}

export interface IngestDroppedFilesReq {
  paths: string[]
  targetMountUid?: string
}

export interface TreeNodeDTO {
  name: string
  relPath: string
  count: number
  children?: TreeNodeDTO[]
}

export interface FileDropPayload {
  paths: string[]
}

export interface SmartViewPreset {
  id: string
  name: string
  query: string
  scope: ScopeType
  mountUid?: string
  platform?: string
  kindGroup: KindGroup
  exts: string[]
  tags: string[]
  scopePinned: boolean
  createdAt: string
}

/** M3 插件切换槽位预留契约（仅保留结构定义，不渲染空假按钮） */
export interface MountPluginSlotItem {
  id: string
  title: string
  mountUid: string
}
