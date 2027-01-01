import type * as T from '../types/ipc'

export class DesktopDisconnectedError extends Error {
  readonly code = 'DESKTOP_DISCONNECTED'
  constructor(action = '执行该操作') { super(`未连接桌面端，暂时无法${action}`); this.name = 'DesktopDisconnectedError' }
}
export const isDesktopConnected = () => typeof window !== 'undefined' && typeof window.mygo?.call === 'function'
export function isOptionalIPCUnavailable(error: unknown): boolean {
  if (error instanceof DesktopDisconnectedError) return true
  const msg = error instanceof Error ? error.message : String(error ?? '')
  return /^(?:unknown|undefined|missing|unsupported|unregistered|not found)(?:\s+(?:ipc|desktop|bridge|mygo|go|binding))?\s+(?:method|function|handler|binding)\b/i.test(msg)
    || /^(?:method|function|handler|binding)\b.*(?:not found|unknown|undefined|missing|unsupported|unregistered)/i.test(msg)
    || /^Assetry\.[A-Za-z]+\s+(?:not found|unavailable)/i.test(msg)
}
async function callDesktop<R>(method: string, actionLabel: string, ...args: unknown[]): Promise<R> {
  if (!isDesktopConnected() || !window.mygo) throw new DesktopDisconnectedError(actionLabel)
  return window.mygo.call<R>(`Assetry.${method}`, ...args)
}
const callVoid = async (method: string, label: string, ...args: unknown[]) => { await callDesktop<unknown>(method, label, ...args) }
const rpc = <A extends unknown[], R>(method: string, label: string) => (...args: A) => callDesktop<R>(method, label, ...args)
const vrpc = <A extends unknown[]>(method: string, label: string) => (...args: A) => callVoid(method, label, ...args)

export const EMPTY_BOOTSTRAP: T.BootstrapDTO = { hubDataDir: '', isReadOnly: true, counts: { all: 0, assets: 0, collections: 0, untagged: 0 }, mounts: [], tags: [], canUndoDelete: false }
export const EMPTY_NOTCH_LINE: T.NotchLinePrefsDTO = { entries: [], styleOverrides: {}, defaultItemSize: 'M', defaultItemSkin: 'clip-tag', pins: [], dismissed: [], clearedAt: 0 }
export const EMPTY_CAPTURE_STATUS: T.CaptureStatusDTO = { enabled: true, active: false, targetDir: '', conflictKind: '', hasBackupLock: false }
export const EMPTY_DESKTOP_STATUS: T.DesktopIntegrationStatusDTO = { packaged: false, openAtLogin: false, loginError: '', hotkeys: [] }
export const EMPTY_PREFERENCES: T.PreferencesDTO = {
  displayName: '本地用户', initials: '', avatarTone: 'terracotta', email: '', role: '', bio: '', themePreset: 'warm_paper', primaryHex: '', surfaceHex: '', fontFamily: '', fontSizePx: 13,
  notchEnabled: true, notchHoverExpand: true, notchHoverDelayMs: 250, notchShowRecent: true, notchShowQuickText: true, notchShowOrganize: true,
  defaultDropMountUid: '', lastWorkspaceDir: '', appVersion: '', collectionPlatforms: [], notchLine: structuredClone(EMPTY_NOTCH_LINE), availableNotchEntries: [],
  capture: { autoTakeover: true, allowOverrideCustom: false },
  hotkeys: { quickSearch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+K' }, quickNote: { enabled: true, accelerator: 'CmdOrCtrl+Shift+N' }, toggleNotch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+L' } },
}

export function normalizeNotchLine(line: T.NotchLinePrefsDTO | null | undefined): T.NotchLinePrefsDTO {
  if (!line) return structuredClone(EMPTY_NOTCH_LINE)
  return {
    entries: line.entries ?? [], styleOverrides: line.styleOverrides ?? {},
    defaultItemSize: line.defaultItemSize === 'S' || line.defaultItemSize === 'L' ? line.defaultItemSize : 'M',
    defaultItemSkin: line.defaultItemSkin === 'minimal' || line.defaultItemSkin === 'capsule' || line.defaultItemSkin === 'charcoal' ? line.defaultItemSkin : 'clip-tag',
    pins: line.pins ?? [], dismissed: line.dismissed ?? [], clearedAt: typeof line.clearedAt === 'number' ? line.clearedAt : 0,
  }
}
export const notchLineEntryEnabled = (line: T.NotchLinePrefsDTO, key: string) => line.entries.find((e) => e.key === key)?.enabled ?? true
export function notchLineEntryStyle(line: T.NotchLinePrefsDTO, desc: Pick<T.NotchEntryDescriptorDTO, 'key' | 'defaultStyle'>): { size: T.TileSize; skin: T.TileSkin; accent: string } {
  const ov = line.styleOverrides[`entry:${desc.key}`]
  return { size: (ov?.size || desc.defaultStyle?.size || 'M') as T.TileSize, skin: (ov?.skin || desc.defaultStyle?.skin || 'clip-tag') as T.TileSkin, accent: ov?.accent || desc.defaultStyle?.accent || '' }
}
function normalizeClientHotkeys(raw: T.HotkeysPrefsDTO | null | undefined): T.HotkeysPrefsDTO {
  const def = EMPTY_PREFERENCES.hotkeys!
  const norm = (b: { enabled?: boolean; accelerator?: string } | undefined, fb: { enabled: boolean; accelerator: string }) => ({ enabled: typeof b?.enabled === 'boolean' ? b.enabled : fb.enabled, accelerator: typeof b?.accelerator === 'string' && b.accelerator.trim() ? b.accelerator.trim() : fb.accelerator })
  return { quickSearch: norm(raw?.quickSearch, def.quickSearch), quickNote: norm(raw?.quickNote, def.quickNote), toggleNotch: norm(raw?.toggleNotch, def.toggleNotch) }
}
export const normalizeCapturePrefs = (c: T.CapturePrefsDTO | null | undefined): T.CapturePrefsDTO => ({ autoTakeover: c?.autoTakeover ?? true, allowOverrideCustom: c?.allowOverrideCustom ?? false })
export const normalizePlugins = (plugins: readonly T.PluginInfoDTO[] | null | undefined): T.PluginInfoDTO[] =>
  Array.isArray(plugins) ? plugins.map((p) => ({ ...p, permissions: p.permissions ?? [], grantedPermissions: p.grantedPermissions ?? [], warnings: p.warnings ?? [], sidebarPages: p.sidebarPages ?? [], mountViews: p.mountViews ?? [], inspectorSections: p.inspectorSections ?? [], notchEntries: p.notchEntries ?? [] })) : []

function onEvent(event: string, handler: (raw: unknown) => void): () => void {
  if (typeof window === 'undefined' || typeof window.mygo?.on !== 'function') return () => {}
  const unsub = window.mygo.on(event, handler)
  return () => typeof unsub === 'function' ? unsub() : window.mygo?.off?.(event, handler)
}
const strField = (raw: unknown, key: string) => typeof raw === 'string' ? raw : String((raw as Record<string, unknown> | null)?.[key] ?? '')

export const assetryClient = {
  isConnected: isDesktopConnected,
  async getBootstrap(): Promise<T.BootstrapDTO> {
    if (!isDesktopConnected()) return structuredClone(EMPTY_BOOTSTRAP)
    const raw = await callDesktop<T.BootstrapDTO>('GetBootstrap', '加载工作区信息')
    return { ...EMPTY_BOOTSTRAP, ...raw, mounts: raw.mounts ?? [], tags: raw.tags ?? [] }
  },
  async search(req: T.SearchReq): Promise<T.SearchResp> {
    if (!isDesktopConnected()) return { groups: [], total: 0, availableExts: [], topTags: [], revision: '', nextOffset: -1 }
    const raw = await callDesktop<T.SearchResp>('Search', '检索条目', req)
    return { ...raw, groups: raw.groups ?? [], availableExts: raw.availableExts ?? [], topTags: raw.topTags ?? [], revision: typeof raw.revision === 'string' ? raw.revision : '', nextOffset: typeof raw.nextOffset === 'number' ? raw.nextOffset : -1 }
  },
  async getItem(idOrUid: string): Promise<T.ItemDetailDTO> {
    const raw = await callDesktop<T.ItemDetailDTO>('GetItem', '读取条目详情', idOrUid)
    return { ...raw, tags: raw.tags ?? [], sourceLinks: raw.sourceLinks ?? [], derivedLinks: raw.derivedLinks ?? [], members: raw.members ?? [] }
  },
  async renderMarkdown(req: T.RenderMarkdownReq): Promise<T.MarkdownASTDTO> {
    if (!isDesktopConnected()) return { itemId: req.itemId, root: { type: 'root', children: [] } }
    const raw = await callDesktop<T.MarkdownASTDTO>('RenderMarkdown', '渲染 Markdown 预览', req)
    return { itemId: raw.itemId ?? req.itemId, root: raw.root ?? { type: 'root', children: [] } }
  },
  watchDocument: async (itemId: string) => { if (isDesktopConnected()) await callVoid('WatchDocument', '监听文档变化', itemId) },
  readTextFile: rpc<[string], T.TextFileDTO>('ReadTextFile', '读取文档正文'),
  saveTextFile: rpc<[T.SaveTextFileReq], T.TextFileDTO>('SaveTextFile', '保存文档正文'),
  saveTextFileCopy: rpc<[T.SaveTextFileReq], T.TextFileDTO>('SaveTextFileCopy', '另存文档副本'),
  createNote: rpc<[T.CreateNoteReq], T.ItemDetailDTO>('CreateNote', '新建笔记'),
  updateItemMeta: rpc<[T.UpdateItemMetaReq], T.ItemDetailDTO>('UpdateItemMeta', '更新条目信息'),
  renameItem: rpc<[T.RenameItemReq], T.ItemDetailDTO>('RenameItem', '重命名文件'),
  addTag: rpc<[T.AddTagReq], T.BatchMutationResp>('AddTag', '添加标签'),
  removeTag: rpc<[T.RemoveTagReq], T.BatchMutationResp>('RemoveTag', '移除标签'),
  setTier: rpc<[T.SetTierReq], T.BatchMutationResp>('SetTier', '切换精选状态'),
  getAssetTree: async (): Promise<T.AssetTreeResp> => isDesktopConnected() ? { nodes: (await callDesktop<T.AssetTreeResp>('GetAssetTree', '读取资产树')).nodes ?? [] } : { nodes: [] },
  createTreeBranch: rpc<[T.CreateTreeBranchReq], T.AssetTreeNodeDTO>('CreateTreeBranch', '新建分支'),
  renameTreeBranch: vrpc<[T.RenameTreeBranchReq]>('RenameTreeBranch', '重命名分支'),
  deleteTreeBranch: vrpc<[string]>('DeleteTreeBranch', '删除分支'),
  moveTreeNode: vrpc<[T.MoveTreeNodeReq]>('MoveTreeNode', '移动节点'),
  getWorkDesk: rpc<[T.WorkQuery], T.WorkDesk>('GetWorkDesk', '读取作品'),
  editWork: rpc<[T.WorkEdit], string>('EditWork', '保存作品'),
  exportWork: rpc<[T.WorkExport], string>('ExportWork', '导出接续资料'),
  onWorkDrop: (h: (drop: { begin?: string; end?: string; ids?: string; message?: string }) => void) =>
    onEvent('assetry:work-drop', raw => { if (raw && typeof raw === 'object') h(raw) }),
  curateAsset: rpc<[T.CurateAssetReq], T.AssetVersionDTO>('CurateAsset', '精选上树'),
  commitAssetVersion: rpc<[T.CommitAssetVersionReq], T.AssetVersionDTO>('CommitAssetVersion', '保存新版本'),
  setAssetPinnedVersion: vrpc<[T.PinAssetVersionReq]>('SetAssetPinnedVersion', '切换展示版本'),
  retireTreeAsset: vrpc<[string]>('RetireTreeAsset', '取消精选'),
  getAssetVersions: async (itemId: string): Promise<T.AssetVersionsResp> => isDesktopConnected() ? await callDesktop<T.AssetVersionsResp>('GetAssetVersions', '读取版本切片', itemId) : { itemId, pinnedVersion: 0, latestVersion: 0, versions: [] },
  readAssetVersionContent: rpc<[T.ReadAssetVersionReq], T.AssetVersionContentDTO>('ReadAssetVersionContent', '读取版本内容'),
  moveToMount: rpc<[T.MoveToMountReq], T.BatchMutationResp>('MoveToMount', '移动到文件夹'),
  deleteItems: rpc<[T.DeleteItemsReq], T.DeleteItemsResp>('DeleteItems', '移入废纸篓'),
  previewExpiredScreenshots: (monthsAgo: number, cutoffMs = 0) => callDesktop<T.ScreenshotCleanupPreviewDTO>('PreviewExpiredScreenshots', '统计过期截屏', { monthsAgo, cutoffMs }),
  cleanupExpiredScreenshots: (monthsAgo: number, cutoffMs = 0) => callDesktop<T.ScreenshotCleanupResultDTO>('CleanupExpiredScreenshots', '清理过期截屏', { monthsAgo, cutoffMs }),
  createTag: (name: string) => callDesktop<T.TagMutationResp>('CreateTag', '新建标签', { name }),
  editTag: (action: string, name: string, value = '') => callDesktop<T.TagMutationResp>('EditTag', '管理标签', { action, name, value }),
  saveSmartViews: (views: T.SmartView[]) => callDesktop<T.SmartView[]>('SaveSmartViews', '保存搜索', views),
  renameTag: (oldName: string, newName: string) => callDesktop<T.TagMutationResp>('RenameTag', '重命名标签', { oldName, newName }),
  deleteTag: (name: string) => callDesktop<T.TagMutationResp>('DeleteTag', '删除标签', { name }),
  moveScreenshotsToLibrary: (itemIds: string[]) => callDesktop<T.MoveScreenshotsResultDTO>('MoveScreenshotsToLibrary', '把截屏移入全部', { itemIds }),
  // 031 精确去重：扫描/预览/合并/一键去重/AI 同义整理；未配置模型时前端不会调用 AI 方法。
  scanDuplicates: async (): Promise<T.DuplicateScanDTO> => {
    if (!isDesktopConnected()) return { groups: [], groupCount: 0, removableCount: 0, removableBytes: 0, safeGroupCount: 0, scanned: 0, hashed: 0, skipped: 0, canScan: false }
    const raw = await callDesktop<T.DuplicateScanDTO>('ScanDuplicates', '扫描重复文件')
    return { ...raw, groups: (raw.groups ?? []).map((g) => ({ ...g, items: g.items ?? [] })) }
  },
  duplicatesBadge: async (): Promise<T.DuplicateBadgeDTO> => isDesktopConnected() ? await callDesktop<T.DuplicateBadgeDTO>('DuplicatesBadge', '统计重复组数') : { groups: 0 },
  previewDuplicateMerge: (keepId: string, removeIds: string[]) => callDesktop<T.DuplicateMergePreviewDTO>('PreviewDuplicateMerge', '预览去重合并', { keepId, removeIds }),
  mergeDuplicateGroup: (req: T.DuplicateMergeReq) => callDesktop<T.DuplicateMergeResultDTO>('MergeDuplicateGroup', '合并重复项', req),
  batchMergeSafeDuplicates: () => callDesktop<T.BatchMergeDuplicatesResultDTO>('BatchMergeSafeDuplicates', '一键去重', {}),
  aiMergeDuplicateNotes: (keepId: string, removeIds: string[]) => callDesktop<T.DuplicateAINoteDTO>('AIMergeDuplicateNotes', 'AI 整理重复备注', { keepId, removeIds }),
  // 032 视觉相似图去重与 3D 建模弱提示（M2）：不进入一键去重，不删视觉相似图。
  scanVisualDuplicates: async (threshold: number): Promise<T.VisualDuplicateScanDTO> => {
    if (!isDesktopConnected()) return { imageGroups: [], modelGroups: [], indexed: 0, total: 0, threshold, running: false, canIndex: false }
    const raw = await callDesktop<T.VisualDuplicateScanDTO>('ScanVisualDuplicates', '扫描视觉相似图', { threshold })
    const normGroup = (g: T.VisualDuplicateGroupDTO) => ({ ...g, items: g.items ?? [], minSimilarity: typeof g.minSimilarity === 'number' ? g.minSimilarity : 0 })
    return {
      ...raw, imageGroups: (raw.imageGroups ?? []).map(normGroup), modelGroups: (raw.modelGroups ?? []).map(normGroup),
      indexed: raw.indexed ?? 0, total: raw.total ?? 0, threshold: typeof raw.threshold === 'number' ? raw.threshold : threshold,
      running: Boolean(raw.running), canIndex: Boolean(raw.canIndex),
    }
  },
  triggerVisualEmbeddingIndex: () => callDesktop<T.VisualIndexTriggerDTO>('TriggerVisualEmbeddingIndex', '补充视觉索引', {}),
  previewVisualDuplicateMerge: (keepId: string, removeIds: string[]) => callDesktop<T.DuplicateMergePreviewDTO>('PreviewVisualDuplicateMerge', '预览视觉相似合并', { keepId, removeIds }),
  mergeVisualDuplicateGroup: (req: T.DuplicateMergeReq) => callDesktop<T.DuplicateMergeResultDTO>('MergeVisualDuplicateGroup', '合并视觉相似图', req),
  ignoreVisualPair: (uidA: string, uidB: string) => callDesktop<T.VisualPairResultDTO>('IgnoreVisualPair', '忽略视觉相似对', { uidA, uidB }),
  unignoreVisualPair: (uidA: string, uidB: string) => callDesktop<T.VisualPairResultDTO>('UnignoreVisualPair', '撤销忽略视觉相似对', { uidA, uidB }),
  listIgnoredDuplicatePairs: async (): Promise<T.IgnoredDuplicatePairsDTO> => {
    if (!isDesktopConnected()) return { pairs: [], count: 0 }
    const raw = await callDesktop<T.IgnoredDuplicatePairsDTO>('ListIgnoredDuplicatePairs', '读取已忽略相似对')
    const pairs = (raw.pairs ?? []).map((p) => ({ ...p, aTitle: p.aTitle ?? '', bTitle: p.bTitle ?? '' }))
    return { pairs, count: pairs.length }
  },
  linkVisualPairAsRelated: (keepId: string, otherId: string) => callDesktop<T.VisualPairResultDTO>('LinkVisualPairAsRelated', '保留两份并关联', { keepId, otherId }),
  undoDelete: rpc<[], T.UndoDeleteResp>('UndoDelete', '撤回删除'),
  openItem: vrpc<[T.OpenItemReq]>('OpenItem', '打开条目'),
  startItemDrag: async (req: T.StartItemDragReq): Promise<T.StartItemDragResp> => {
    if (!isDesktopConnected()) return { started: false }
    try { return await callDesktop<T.StartItemDragResp>('StartItemDrag', '拖出原文件', req) }
    catch (err) { if (isOptionalIPCUnavailable(err)) return { started: false }; throw err }
  },
  copyRef: rpc<[T.CopyRefReq], T.CopyRefResp>('CopyRef', '复制引用'),
  retryOCR: vrpc<[string]>('RetryOCR', '重新识别文字'),
  relinkMissingFile: rpc<[string], T.ItemDetailDTO>('RelinkMissingFile', '重新关联原文件'),
  saveCollectionToAsset: rpc<[T.SaveCollectionReq], T.BatchMutationResp>('SaveCollectionToAsset', '转存为资产'),
  exportCollectionsMarkdown: rpc<[], T.ExportResultDTO>('ExportCollectionsMarkdown', '导出收藏夹'),
  exportMetadataJSON: rpc<[], T.ExportResultDTO>('ExportMetadataJSON', '导出元数据'),
  openExternalUrl: vrpc<[string]>('OpenExternalURL', '打开外部网页'),
  pickAndImportBookmarks: (req: T.ImportBookmarksReq = {}) => callDesktop<T.ImportBookmarksResultDTO>('PickAndImportBookmarks', '选择并导入收藏夹文件', req),
  importBookmarksContent: rpc<[T.ImportBookmarksContentReq], T.ImportBookmarksResultDTO>('ImportBookmarksContent', '导入收藏链接'),
  pickDirectory: (title = '选择文件夹') => callDesktop<string>('PickDirectory', title, title),
  addMount: rpc<[T.AddMountReq], T.MountDTO>('AddMount', '挂载文件夹'),
  createWorkspaceMount: rpc<[T.CreateWorkspaceMountReq], T.MountDTO>('CreateWorkspaceMount', '新建文件夹'),
  updateMountCapability: rpc<[string, T.MountCapability], T.MountDTO>('UpdateMountCapability', '切换文件夹权限'),
  renameMount: rpc<[T.RenameMountReq], T.MountDTO>('RenameMount', '重命名文件夹'),
  updateMountProps: rpc<[T.UpdateMountPropsReq], T.MountDTO>('UpdateMountProps', '编辑文件夹属性'),
  dissolveMount: rpc<[T.DissolveMountReq], T.DissolveMountResp>('DissolveMount', '解散文件夹分组'),
  removeMount: vrpc<[string]>('RemoveMount', '移除文件夹挂载'),
  rescanMount: vrpc<[string]>('RescanMount', '重扫文件夹'),
  relocateMount: rpc<[T.RelocateMountReq], T.MountDTO>('RelocateMount', '重新指定文件夹位置'),
  ingestDroppedFiles: rpc<[T.IngestDroppedFilesReq], T.BatchMutationResp>('IngestDroppedFiles', '收容拖入文件'),
  listTreeNodes: async (mountUid: string): Promise<T.TreeNodeDTO[]> => isDesktopConnected() ? callDesktop<T.TreeNodeDTO[]>('ListTreeNodes', '读取子目录', mountUid) : [],
  getCorruptState: rpc<[], T.CorruptStateDTO>('GetCorruptState', '读取恢复状态'),
  recoverFromBackup: vrpc<[]>('RecoverFromBackup', '从备份恢复'),
  openCorruptReadOnly: vrpc<[]>('OpenCorruptReadOnly', '只读打开'),
  migrateHubDataDir: (newDir = '') => callDesktop<string>('MigrateHubDataDir', '迁移数据目录', newDir),
  getBridgeStatus: rpc<[], T.BridgeStatusDTO>('GetBridgeStatus', '读取扩展桥接状态'),
  resolvePairing: (approve: boolean) => callVoid('ResolvePairing', '处理扩展配对', { approve }),
  revokeAllPairings: vrpc<[]>('RevokeAllPairings', '撤销全部配对'),
  async getPreferences(): Promise<T.PreferencesDTO> {
    if (!isDesktopConnected()) return structuredClone(EMPTY_PREFERENCES)
    const raw = await callDesktop<T.PreferencesDTO>('GetPreferences', '读取界面偏好')
    return { ...EMPTY_PREFERENCES, ...raw, collectionPlatforms: Array.isArray(raw.collectionPlatforms) ? raw.collectionPlatforms : [], screenshotCleanupRules: Array.isArray(raw.screenshotCleanupRules) ? raw.screenshotCleanupRules : undefined, notchLine: normalizeNotchLine(raw.notchLine), availableNotchEntries: raw.availableNotchEntries ?? [], capture: normalizeCapturePrefs(raw.capture), hotkeys: normalizeClientHotkeys(raw.hotkeys as T.HotkeysPrefsDTO | null | undefined) }
  },
  savePreferences: (req: T.PreferencesDTO) => callDesktop<T.PreferencesDTO>('SavePreferences', '保存界面偏好', { ...req, collectionPlatforms: Array.isArray(req.collectionPlatforms) ? req.collectionPlatforms : undefined, screenshotCleanupRules: Array.isArray(req.screenshotCleanupRules) ? req.screenshotCleanupRules : undefined, notchLine: normalizeNotchLine(req.notchLine), availableNotchEntries: req.availableNotchEntries ?? [], hotkeys: normalizeClientHotkeys(req.hotkeys) }),
  getAISettings: rpc<[], T.AISettingsResp>('GetAISettings', '读取模型与规则'),
  saveAISettings: vrpc<[T.AISettings]>('SaveAISettings', '保存模型与规则'),
  testAIProvider: (provider: T.AIProvider, model: string) => callDesktop<string>('TestAIProvider', '测试模型连通性', { provider, model }),
  fetchAIModels: rpc<[T.AIProvider], string[]>('FetchAIModels', '拉取模型列表'),
  runAIRuleTrial: (rule: T.AIFeatureRule, itemId: string) => callDesktop<T.AIRuleTrialResult>('RunAIRuleTrial', '试跑 AI 规则', { rule, itemId }),
  applyAIRuleTrial: vrpc<[T.AIRuleTrialResult]>('ApplyAIRuleTrial', '写入 AI 规则结果'),
  startAISummaryBackfill: rpc<[], T.BatchMutationResp>('StartAISummaryBackfill', '补生成收藏夹摘要'),
  getRediscover: async (limit = 3): Promise<T.ItemGroupDTO[]> => isDesktopConnected() ? (await callDesktop<T.ItemGroupDTO[]>('GetRediscover', '读取每日重温', limit)) ?? [] : [],
  dismissRediscover: vrpc<[string]>('DismissRediscover', '关闭重温卡片'),
  setThumbPriority: vrpc<[T.SetThumbPriorityReq]>('SetThumbPriority', '同步缩略图优先级'),
  getAIProviderPresets: async (): Promise<T.AIProviderPresetDTO[]> => isDesktopConnected() ? (await callDesktop<T.AIProviderPresetDTO[]>('GetAIProviderPresets', '读取模型提供方预设')) ?? [] : [],
  runAIAction: rpc<[T.RunAIActionReq], T.RunAIActionResp>('RunAIAction', '执行 AI 动作'),
  cancelAIAction: async (requestId: string): Promise<void> => { if (!isDesktopConnected()) return; try { await callVoid('CancelAIAction', '取消 AI 动作', requestId) } catch (err) { if (!isOptionalIPCUnavailable(err)) throw err } },
  applyAIActionNote: rpc<[T.ApplyAIActionNoteReq], T.ItemDetailDTO>('ApplyAIActionNote', '追加 AI 产出到备注'),
  saveAIActionMarkdown: rpc<[T.SaveAIActionMarkdownReq], T.ItemDetailDTO>('SaveAIActionMarkdown', '另存派生 Markdown'),
  async getSimilarItems(req: T.GetSimilarItemsReq): Promise<T.ItemGroupDTO[]> { if (!isDesktopConnected()) return []; try { return (await callDesktop<T.ItemGroupDTO[]>('GetSimilarItems', '查找相似素材', req)) ?? [] } catch (err) { if (isOptionalIPCUnavailable(err)) return []; throw err } },
  async getEmbeddingStatus(): Promise<T.EmbeddingStatusDTO | null> {
    if (!isDesktopConnected()) return null
    try { const r = await callDesktop<T.EmbeddingStatusDTO>('GetEmbeddingStatus', '读取语义索引状态'); return { textModel: r.textModel ?? '', imageModel: r.imageModel ?? '', indexed: r.indexed ?? 0, total: r.total ?? 0, running: Boolean(r.running), lastError: r.lastError } }
    catch (err) { if (isOptionalIPCUnavailable(err)) return null; throw err }
  },
  rebuildEmbeddings: vrpc<[]>('RebuildEmbeddings', '重建语义索引'),
  listPlugins: async () => isDesktopConnected() ? normalizePlugins(await callDesktop<T.PluginInfoDTO[]>('ListPlugins', '读取插件列表')) : [],
  rescanPlugins: async () => isDesktopConnected() ? normalizePlugins(await callDesktop<T.PluginInfoDTO[]>('RescanPlugins', '重新扫描插件')) : [],
  enablePlugin: async (req: T.EnablePluginReq) => { const r = await callDesktop<T.PluginInfoDTO>('EnablePlugin', '启用插件', req); return normalizePlugins([r])[0] ?? r },
  disablePlugin: async (pluginId: string) => { const r = await callDesktop<T.PluginInfoDTO>('DisablePlugin', '停用插件', pluginId); return normalizePlugins([r])[0] ?? r },
  uninstallPlugin: rpc<[T.UninstallPluginReq], unknown>('UninstallPlugin', '卸载插件'),
  setMountPluginView: vrpc<[T.SetMountPluginViewReq]>('SetMountPluginView', '切换文件夹插件视图'),
  getMountPluginView: async (mountUid: string) => { if (!isDesktopConnected()) return ''; const r = await callDesktop<string>('GetMountPluginView', '读取文件夹插件视图绑定', mountUid); return typeof r === 'string' ? r : '' },
  setPluginSlot: async (req: T.PluginSlotReq) => { if (isDesktopConnected()) { try { await callVoid('SetPluginSlot', '上报插件槽矩形', req) } catch {} } },
  setOverlayToasts: async (toasts: T.OverlayToastDTO[]) => { if (isDesktopConnected()) { try { await callVoid('SetOverlayToasts', '同步顶层提示', toasts) } catch {} } },
  setOverlayTooltip: async (tip: T.OverlayTooltipDTO) => { if (isDesktopConnected()) { try { await callVoid('SetOverlayTooltip', '同步顶层悬浮标签', tip) } catch {} } },
  getCaptureStatus: async () => isDesktopConnected() ? { ...EMPTY_CAPTURE_STATUS, ...(await callDesktop<T.CaptureStatusDTO>('GetCaptureStatus', '读取截屏接管状态')) } : structuredClone(EMPTY_CAPTURE_STATUS),
  setCaptureTakeover: async (req: T.SetCaptureTakeoverReq) => ({ ...EMPTY_CAPTURE_STATUS, ...(await callDesktop<T.CaptureStatusDTO>('SetCaptureTakeover', '切换截屏接管', req)) }),
  restoreScreencaptureNow: async () => ({ ...EMPTY_CAPTURE_STATUS, ...(await callDesktop<T.CaptureStatusDTO>('RestoreScreencaptureNow', '还原系统截图位置')) }),
  getDesktopIntegrationStatus: async (): Promise<T.DesktopIntegrationStatusDTO> => { if (!isDesktopConnected()) return structuredClone(EMPTY_DESKTOP_STATUS); const r = await callDesktop<T.DesktopIntegrationStatusDTO>('GetDesktopIntegrationStatus', '读取常驻与快捷键状态'); return { ...EMPTY_DESKTOP_STATUS, ...r, hotkeys: r.hotkeys ?? [] } },
  setOpenAtLogin: async (req: T.SetOpenAtLoginReq): Promise<T.DesktopIntegrationStatusDTO> => { const r = await callDesktop<T.DesktopIntegrationStatusDTO>('SetOpenAtLogin', '切换开机自动启动', req); return { ...EMPTY_DESKTOP_STATUS, ...r, hotkeys: r.hotkeys ?? [] } },
  onFileDrop: (h: (p: T.FileDropPayload) => void) => onEvent('mygo:file-drop', (raw) => { const p = (raw as Partial<T.FileDropPayload>)?.paths; if (Array.isArray(p)) h({ paths: p.filter((x): x is string => typeof x === 'string' && x.trim() !== '') }) }),
  onAssetryChanged: (h: (reason: string) => void) => onEvent('assetry:changed', (raw) => { const v = raw as { reason?: unknown; detail?: unknown } | null; h(typeof raw === 'string' ? raw : String(v?.reason ?? v?.detail ?? '')) }),
  onOpenSettings: (h: (section: string) => void) => onEvent('assetry:open-settings', (raw) => h(strField(raw, 'section') || 'general')),
  onSelectItem: (h: (itemId: string) => void) => onEvent('assetry:select-item', (raw) => { const id = strField(raw, 'itemId').trim(); if (id) h(id) }),
  onFileChanged: (h: (e: T.FileChangedEvent) => void) => onEvent('assetry:file-changed', (raw) => { const v = raw as Partial<T.FileChangedEvent> | null, id = typeof v?.itemId === 'string' ? v.itemId.trim() : ''; if (id) h({ itemId: id, mtimeNs: typeof v?.mtimeNs === 'string' ? v.mtimeNs : '' }) }),
  onNotice: (h: (msg: string) => void) => onEvent('assetry:notice', (raw) => { const m = strField(raw, 'message').trim(); if (m) h(m) }),
  onOpenPluginPage: (h: (e: T.OpenPluginPageEvent) => void) => onEvent('assetry:open-plugin-page', (raw) => { const v = raw as Partial<T.OpenPluginPageEvent> | null, pid = typeof v?.pluginId === 'string' ? v.pluginId.trim() : ''; if (pid) h({ pluginId: pid, pageId: typeof v?.pageId === 'string' ? v.pageId.trim() : '', page: typeof v?.page === 'string' ? v.page.trim() : '' }) }),
  onPluginPageClose: (h: (e: T.PluginPageCloseEvent) => void) => onEvent('assetry:plugin-page-close', (raw) => { const pid = typeof (raw as Partial<T.PluginPageCloseEvent> | null)?.pluginId === 'string' ? (raw as Partial<T.PluginPageCloseEvent>).pluginId!.trim() : ''; if (pid) h({ pluginId: pid }) }),
  onPluginPageResize: (h: (e: T.PluginPageResizeEvent) => void) => onEvent('assetry:plugin-page-resize', (raw) => { const v = raw as Partial<T.PluginPageResizeEvent> | null, pid = typeof v?.pluginId === 'string' ? v.pluginId.trim() : '', ht = Number(v?.height); if (pid && Number.isFinite(ht) && ht > 0) h({ pluginId: pid, height: Math.round(ht) }) }),
  onDuplicatesFound: (h: (e: T.DuplicatesFoundEvent) => void) => onEvent('assetry:duplicates-found', (raw) => { const n = Number((raw as Partial<T.DuplicatesFoundEvent> | null)?.count); if (Number.isFinite(n) && n > 0) h({ count: Math.round(n) }) }),
  onToastAction: (h: (e: T.ToastActionEvent) => void) => onEvent('assetry:toast-action', (raw) => { const v = raw as Partial<T.ToastActionEvent> | null, id = Number(v?.id); if ((v?.action === 'dismiss' || v?.action === 'undo') && Number.isFinite(id) && id > 0) h({ action: v.action, id }) }),
  onLineFilter: (h: (e: T.LineFilterEvent) => void) => onEvent('assetry:line-filter', (raw) => h({ filter: (raw as Partial<T.LineFilterEvent> | null)?.filter === 'pins' ? 'pins' : 'recent' })),
  onPaceChanged: (h: (e: T.PaceChangedEvent) => void) => onEvent('assetry:pace-changed', (raw) => { const v = raw as Partial<T.PaceChangedEvent> | null, level = v?.level === 'reduced' || v?.level === 'paused' ? v.level : 'normal'; h({ level, thermal: typeof v?.thermal === 'string' ? v.thermal : '', memoryPressure: typeof v?.memoryPressure === 'string' ? v.memoryPressure : '', onBattery: Boolean(v?.onBattery), motionPaused: Boolean(v?.motionPaused) || level === 'paused' }) }),
}
