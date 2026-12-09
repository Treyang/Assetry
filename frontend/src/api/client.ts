import type {
  AddMountReq, AddTagReq, AIFeatureRule, AIProvider, AISettings, AISettingsResp,
  AIRuleTrialResult, BatchMutationResp, BootstrapDTO, BridgeStatusDTO, CopyRefReq,
  CopyRefResp, CorruptStateDTO, CreateNoteReq, CreateWorkspaceMountReq, DeleteItemsReq,
  DeleteItemsResp, ExportResultDTO, FileChangedEvent, FileDropPayload, IngestDroppedFilesReq, ItemDetailDTO,
  MarkdownASTDTO, MountCapability, MountDTO, MoveToMountReq, OpenItemReq, PreferencesDTO, RelocateMountReq,
  RemoveTagReq, RenameItemReq, RenderMarkdownReq, SaveCollectionReq, SaveTextFileReq, SearchReq, SearchResp,
  SetTierReq, SmartViewPreset, TextFileDTO, TreeNodeDTO, UndoDeleteResp, UpdateItemMetaReq,
} from '../types/ipc'

export class DesktopDisconnectedError extends Error {
  readonly code = 'DESKTOP_DISCONNECTED'
  constructor(action = '执行该操作') {
    super(`未连接桌面端，暂时无法${action}`)
    this.name = 'DesktopDisconnectedError'
  }
}
export const isDesktopConnected = () => typeof window !== 'undefined' && typeof window.mygo?.call === 'function'

async function callDesktop<T>(method: string, actionLabel: string, ...args: unknown[]): Promise<T> {
  if (!isDesktopConnected() || !window.mygo) throw new DesktopDisconnectedError(actionLabel)
  return window.mygo.call<T>(`Assetry.${method}`, ...args)
}
export const EMPTY_BOOTSTRAP: BootstrapDTO = {
  hubDataDir: '', isReadOnly: true, counts: { all: 0, assets: 0, collections: 0, untagged: 0 },
  mounts: [], tags: [], canUndoDelete: false,
}
export const EMPTY_PREFERENCES: PreferencesDTO = {
  displayName: '本地用户', initials: '', avatarTone: 'terracotta', email: '', role: '', bio: '',
  themePreset: 'warm_paper', primaryHex: '', surfaceHex: '', fontFamily: '', fontSizePx: 13,
  notchEnabled: true, notchHoverExpand: true, notchHoverDelayMs: 200,
  notchShowRecent: true, notchShowQuickText: true, notchShowOrganize: true,
  defaultDropMountUid: '', lastWorkspaceDir: '', appVersion: '', smartViews: [],
}

/** 后端 Go 切片为 nil 时 JSON 为 null，智能视图的数组字段统一归一为空数组。 */
export function normalizeSmartViews(views: readonly SmartViewPreset[] | null | undefined): SmartViewPreset[] {
  if (!Array.isArray(views)) return []
  return views.map((view) => ({
    ...view, exts: view.exts ?? [], tags: view.tags ?? [],
  }))
}

function onEvent(event: string, handler: (raw: unknown) => void): () => void {
  if (typeof window === 'undefined' || typeof window.mygo?.on !== 'function') return () => {}
  const unsub = window.mygo.on(event, handler)
  return () => typeof unsub === 'function' ? unsub() : window.mygo?.off?.(event, handler)
}

export const assetryClient = {
  isConnected: isDesktopConnected,
  async getBootstrap(): Promise<BootstrapDTO> {
    if (!isDesktopConnected()) return structuredClone(EMPTY_BOOTSTRAP)
    const raw = await callDesktop<BootstrapDTO>('GetBootstrap', '加载工作区信息')
    return { ...EMPTY_BOOTSTRAP, ...raw, mounts: raw.mounts ?? [], tags: raw.tags ?? [] }
  },
  async search(req: SearchReq): Promise<SearchResp> {
    if (!isDesktopConnected()) return { groups: [], total: 0, availableExts: [], topTags: [], revision: '', nextOffset: -1 }
    const raw = await callDesktop<SearchResp>('Search', '检索条目', req)
    return {
      ...raw, groups: raw.groups ?? [], availableExts: raw.availableExts ?? [], topTags: raw.topTags ?? [],
      revision: typeof raw.revision === 'string' ? raw.revision : '', nextOffset: typeof raw.nextOffset === 'number' ? raw.nextOffset : -1,
    }
  },
  async getItem(idOrUid: string): Promise<ItemDetailDTO> {
    const raw = await callDesktop<ItemDetailDTO>('GetItem', '读取条目详情', idOrUid)
    return { ...raw, tags: raw.tags ?? [], sourceLinks: raw.sourceLinks ?? [], derivedLinks: raw.derivedLinks ?? [], members: raw.members ?? [] }
  },
  /** Markdown 白名单 AST 渲染（017 M1-B2）；离线时返回空根节点安全降级，正文区不渲染残缺结构。 */
  async renderMarkdown(req: RenderMarkdownReq): Promise<MarkdownASTDTO> {
    if (!isDesktopConnected()) return { itemId: req.itemId, root: { type: 'root', children: [] } }
    const raw = await callDesktop<MarkdownASTDTO>('RenderMarkdown', '渲染 Markdown 预览', req)
    return { itemId: raw.itemId ?? req.itemId, root: raw.root ?? { type: 'root', children: [] } }
  },
  /** 文档单文件监听启停（017 M1-B1）：空串停止；非空且文件不存在后端会抛错，调用方需安静捕获。 */
  async watchDocument(itemId: string): Promise<void> {
    if (!isDesktopConnected()) return
    await callDesktop<unknown>('WatchDocument', '监听文档变化', itemId)
  },
  /** 智能视图全量落盘 preferences.json（017 M1-B3），返回后端规范化后的列表。 */
  async saveSmartViews(views: SmartViewPreset[]): Promise<SmartViewPreset[]> {
    const raw = await callDesktop<SmartViewPreset[]>('SaveSmartViews', '保存智能视图', normalizeSmartViews(views))
    return normalizeSmartViews(raw)
  },
  readTextFile: (itemId: string) => callDesktop<TextFileDTO>('ReadTextFile', '读取文档正文', itemId),
  saveTextFile: (req: SaveTextFileReq) => callDesktop<TextFileDTO>('SaveTextFile', '保存文档正文', req),
  saveTextFileCopy: (req: SaveTextFileReq) => callDesktop<TextFileDTO>('SaveTextFileCopy', '另存文档副本', req),
  createNote: (req: CreateNoteReq) => callDesktop<ItemDetailDTO>('CreateNote', '新建笔记', req),
  updateItemMeta: (req: UpdateItemMetaReq) => callDesktop<ItemDetailDTO>('UpdateItemMeta', '更新条目信息', req),
  renameItem: (req: RenameItemReq) => callDesktop<ItemDetailDTO>('RenameItem', '重命名文件', req),
  addTag: (req: AddTagReq) => callDesktop<BatchMutationResp>('AddTag', '添加标签', req),
  removeTag: (req: RemoveTagReq) => callDesktop<BatchMutationResp>('RemoveTag', '移除标签', req),
  setTier: (req: SetTierReq) => callDesktop<BatchMutationResp>('SetTier', '切换精选状态', req),
  moveToMount: (req: MoveToMountReq) => callDesktop<BatchMutationResp>('MoveToMount', '移动到文件夹', req),
  deleteItems: (req: DeleteItemsReq) => callDesktop<DeleteItemsResp>('DeleteItems', '移入废纸篓', req),
  undoDelete: () => callDesktop<UndoDeleteResp>('UndoDelete', '撤回删除'),
  openItem: async (req: OpenItemReq) => { await callDesktop<unknown>('OpenItem', '打开条目', req) },
  copyRef: (req: CopyRefReq) => callDesktop<CopyRefResp>('CopyRef', '复制引用', req),
  retryOCR: async (itemId: string) => { await callDesktop<unknown>('RetryOCR', '重新识别文字', itemId) },
  relinkMissingFile: (itemId: string) => callDesktop<ItemDetailDTO>('RelinkMissingFile', '重新关联原文件', itemId),
  saveCollectionToAsset: (req: SaveCollectionReq) => callDesktop<BatchMutationResp>('SaveCollectionToAsset', '转存为资产', req),
  exportCollectionsMarkdown: () => callDesktop<ExportResultDTO>('ExportCollectionsMarkdown', '导出收藏夹'),
  exportMetadataJSON: () => callDesktop<ExportResultDTO>('ExportMetadataJSON', '导出元数据'),
  pickDirectory: (title = '选择文件夹') => callDesktop<string>('PickDirectory', title, title),
  addMount: (req: AddMountReq) => callDesktop<MountDTO>('AddMount', '挂载文件夹', req),
  createWorkspaceMount: (req: CreateWorkspaceMountReq) => callDesktop<MountDTO>('CreateWorkspaceMount', '新建文件夹', req),
  updateMountCapability: (mountUid: string, capability: MountCapability) =>
    callDesktop<MountDTO>('UpdateMountCapability', '切换文件夹权限', mountUid, capability),
  removeMount: async (mountUid: string) => { await callDesktop<unknown>('RemoveMount', '移除文件夹挂载', mountUid) },
  rescanMount: async (mountUid: string) => { await callDesktop<unknown>('RescanMount', '重扫文件夹', mountUid) },
  relocateMount: (req: RelocateMountReq) => callDesktop<MountDTO>('RelocateMount', '重新指定文件夹位置', req),
  ingestDroppedFiles: (req: IngestDroppedFilesReq) => callDesktop<BatchMutationResp>('IngestDroppedFiles', '收容拖入文件', req),
  async listTreeNodes(mountUid: string): Promise<TreeNodeDTO[]> {
    if (!isDesktopConnected()) return []
    return callDesktop<TreeNodeDTO[]>('ListTreeNodes', '读取子目录', mountUid)
  },
  getCorruptState: () => callDesktop<CorruptStateDTO>('GetCorruptState', '读取恢复状态'),
  recoverFromBackup: async () => { await callDesktop<unknown>('RecoverFromBackup', '从备份恢复') },
  openCorruptReadOnly: async () => { await callDesktop<unknown>('OpenCorruptReadOnly', '只读打开') },
  migrateHubDataDir: (newDir = '') => callDesktop<string>('MigrateHubDataDir', '迁移数据目录', newDir),
  getBridgeStatus: () => callDesktop<BridgeStatusDTO>('GetBridgeStatus', '读取扩展桥接状态'),
  resolvePairing: async (approve: boolean) => { await callDesktop<unknown>('ResolvePairing', '处理扩展配对', { approve }) },
  revokeAllPairings: async () => { await callDesktop<unknown>('RevokeAllPairings', '撤销全部配对') },
  async getPreferences(): Promise<PreferencesDTO> {
    const raw = await callDesktop<PreferencesDTO>('GetPreferences', '读取界面偏好')
    return { ...EMPTY_PREFERENCES, ...raw, smartViews: normalizeSmartViews(raw.smartViews) }
  },
  savePreferences: (req: PreferencesDTO) => callDesktop<PreferencesDTO>('SavePreferences', '保存界面偏好', req),
  getAISettings: () => callDesktop<AISettingsResp>('GetAISettings', '读取模型与规则'),
  saveAISettings: async (req: AISettings) => { await callDesktop<unknown>('SaveAISettings', '保存模型与规则', req) },
  testAIProvider: (provider: AIProvider, model: string) =>
    callDesktop<string>('TestAIProvider', '测试模型连通性', { provider, model }),
  fetchAIModels: (provider: AIProvider) => callDesktop<string[]>('FetchAIModels', '拉取模型列表', provider),
  runAIRuleTrial: (rule: AIFeatureRule, itemId: string) =>
    callDesktop<AIRuleTrialResult>('RunAIRuleTrial', '试跑 AI 规则', { rule, itemId }),
  applyAIRuleTrial: async (result: AIRuleTrialResult) => { await callDesktop<unknown>('ApplyAIRuleTrial', '写入 AI 规则结果', result) },
  startAISummaryBackfill: () => callDesktop<BatchMutationResp>('StartAISummaryBackfill', '补生成收藏夹摘要'),
  onFileDrop(handler: (payload: FileDropPayload) => void) {
    return onEvent('mygo:file-drop', (raw) => {
      const paths = (raw as Partial<FileDropPayload>)?.paths
      if (Array.isArray(paths)) handler({ paths: paths.filter((p): p is string => typeof p === 'string' && p.trim() !== '') })
    })
  },
  onAssetryChanged(handler: (reason: string) => void) {
    return onEvent('assetry:changed', (raw) => {
      const value = raw as { reason?: unknown; detail?: unknown } | null
      const reason = typeof raw === 'string' ? raw : String(value?.reason ?? value?.detail ?? '')
      handler(reason)
    })
  },
  onOpenSettings(handler: (section: string) => void) {
    return onEvent('assetry:open-settings', (raw) => {
      const sec = typeof raw === 'string' ? raw : String((raw as { section?: unknown } | null)?.section ?? 'general')
      handler(sec || 'general')
    })
  },
  onSelectItem(handler: (itemId: string) => void) {
    return onEvent('assetry:select-item', (raw) => {
      const id = typeof raw === 'string' ? raw : String((raw as { itemId?: unknown } | null)?.itemId ?? '')
      if (id.trim()) handler(id.trim())
    })
  },
  onFileChanged(handler: (event: FileChangedEvent) => void) {
    return onEvent('assetry:file-changed', (raw) => {
      const value = raw as Partial<FileChangedEvent> | null
      const itemId = typeof value?.itemId === 'string' ? value.itemId : ''
      if (itemId.trim()) handler({ itemId: itemId.trim(), mtimeNs: typeof value?.mtimeNs === 'string' ? value.mtimeNs : '' })
    })
  },
  onNotice(handler: (message: string) => void) {
    return onEvent('assetry:notice', (raw) => {
      const msg = typeof raw === 'string' ? raw : String((raw as { message?: unknown } | null)?.message ?? '')
      if (msg.trim()) handler(msg.trim())
    })
  },
}
