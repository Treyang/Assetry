import type {
  AddMountReq, AddTagReq, AIFeatureRule, AIProvider, AISettings, AISettingsResp,
  AIRuleTrialResult, BatchMutationResp, BootstrapDTO, BridgeStatusDTO, CapturePrefsDTO, CaptureStatusDTO,
  AIProviderPresetDTO, ApplyAIActionNoteReq, EmbeddingStatusDTO, GetSimilarItemsReq,
  RunAIActionReq, RunAIActionResp, SaveAIActionMarkdownReq, SnoozeItemsReq, UnsnoozeItemsReq,
  CopyRefReq, CopyRefResp, CorruptStateDTO, CreateNoteReq, CreateWorkspaceMountReq, DeleteItemsReq,
  DeleteItemsResp, DesktopIntegrationStatusDTO, EnablePluginReq, ExportResultDTO, FileChangedEvent, FileDropPayload, HotkeysPrefsDTO, IngestDroppedFilesReq, ItemDetailDTO, ItemGroupDTO,
  LineFilterEvent, MarkdownASTDTO, MountCapability, MountDTO, MoveToMountReq, NotchEntryDescriptorDTO, NotchLinePrefsDTO, OpenItemReq, OpenPluginPageEvent, PaceChangedEvent, PluginInfoDTO,
  PluginPageCloseEvent, PluginPageResizeEvent, PluginSlotReq, PreferencesDTO, RelocateMountReq,
  RemoveTagReq, RenameItemReq, RenderMarkdownReq, SaveCollectionReq, SaveTextFileReq, SearchReq, SearchResp,
  SetCaptureTakeoverReq, SetMountPluginViewReq, SetOpenAtLoginReq, SetThumbPriorityReq, SetTierReq, SmartViewPreset, TextFileDTO, TileSize, TileSkin, TreeNodeDTO, UndoDeleteResp, UninstallPluginReq, UpdateItemMetaReq,
} from '../types/ipc'

export class DesktopDisconnectedError extends Error {
  readonly code = 'DESKTOP_DISCONNECTED'
  constructor(action = '执行该操作') {
    super(`未连接桌面端，暂时无法${action}`)
    this.name = 'DesktopDisconnectedError'
  }
}
export const isDesktopConnected = () => typeof window !== 'undefined' && typeof window.mygo?.call === 'function'

/** 仅限桌面旧版缺少可选 IPC 的明确信号；业务失败（如嵌入模型报错）必须原样透传。 */
export function isOptionalIPCUnavailable(error: unknown): boolean {
  if (error instanceof DesktopDisconnectedError) return true
  const message = error instanceof Error ? error.message : String(error ?? '')
  return /^(?:unknown|undefined|missing|unsupported|unregistered|not found)(?:\s+(?:ipc|desktop|bridge|mygo|go|binding))?\s+(?:method|function|handler|binding)\b/i.test(message)
    || /^(?:method|function|handler|binding)\b.*(?:not found|unknown|undefined|missing|unsupported|unregistered)/i.test(message)
    || /^Assetry\.[A-Za-z]+\s+(?:not found|unavailable)/i.test(message)
}

async function callDesktop<T>(method: string, actionLabel: string, ...args: unknown[]): Promise<T> {
  if (!isDesktopConnected() || !window.mygo) throw new DesktopDisconnectedError(actionLabel)
  return window.mygo.call<T>(`Assetry.${method}`, ...args)
}
export const EMPTY_BOOTSTRAP: BootstrapDTO = {
  hubDataDir: '', isReadOnly: true, counts: { all: 0, assets: 0, collections: 0, untagged: 0 },
  mounts: [], tags: [], canUndoDelete: false,
}
export const EMPTY_NOTCH_LINE: NotchLinePrefsDTO = {
  entries: [], styleOverrides: {}, defaultItemSize: 'M', defaultItemSkin: 'clip-tag',
  pins: [], dismissed: [], clearedAt: 0,
}

/** 挂线配置归一：后端为 nil/旧版缺字段时补默认形状，数组字段恒非空。 */
export function normalizeNotchLine(line: NotchLinePrefsDTO | null | undefined): NotchLinePrefsDTO {
  if (!line) return structuredClone(EMPTY_NOTCH_LINE)
  return {
    entries: line.entries ?? [],
    styleOverrides: line.styleOverrides ?? {},
    defaultItemSize: line.defaultItemSize === 'S' || line.defaultItemSize === 'L' ? line.defaultItemSize : 'M',
    defaultItemSkin: line.defaultItemSkin === 'minimal' || line.defaultItemSkin === 'capsule' || line.defaultItemSkin === 'charcoal' ? line.defaultItemSkin : 'clip-tag',
    pins: line.pins ?? [],
    dismissed: line.dismissed ?? [],
    clearedAt: typeof line.clearedAt === 'number' ? line.clearedAt : 0,
  }
}

/** 挂线入口是否启用（纯只读，缺省启用）：render/computed 只能读归一后视图，严禁借此回写偏好。 */
export function notchLineEntryEnabled(line: NotchLinePrefsDTO, key: string): boolean {
  return line.entries.find((entry) => entry.key === key)?.enabled ?? true
}

/** 挂线入口最终样式（纯只读）：逐项覆写优先，其次描述符默认，最后内置兜底。 */
export function notchLineEntryStyle(
  line: NotchLinePrefsDTO,
  desc: Pick<NotchEntryDescriptorDTO, 'key' | 'defaultStyle'>,
): { size: TileSize; skin: TileSkin; accent: string } {
  const override = line.styleOverrides[`entry:${desc.key}`]
  return {
    size: (override?.size || desc.defaultStyle?.size || 'M') as TileSize,
    skin: (override?.skin || desc.defaultStyle?.skin || 'clip-tag') as TileSkin,
    accent: override?.accent || desc.defaultStyle?.accent || '',
  }
}

export const EMPTY_PREFERENCES: PreferencesDTO = {
  displayName: '本地用户', initials: '', avatarTone: 'terracotta', email: '', role: '', bio: '',
  themePreset: 'warm_paper', primaryHex: '', surfaceHex: '', fontFamily: '', fontSizePx: 13,
  notchEnabled: true, notchHoverExpand: true, notchHoverDelayMs: 250,
  notchShowRecent: true, notchShowQuickText: true, notchShowOrganize: true,
  defaultDropMountUid: '', lastWorkspaceDir: '', appVersion: '', smartViews: [],
  notchLine: structuredClone(EMPTY_NOTCH_LINE), availableNotchEntries: [],
  capture: { autoTakeover: true, allowOverrideCustom: false },
  hotkeys: {
    quickSearch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+K' },
    quickNote: { enabled: true, accelerator: 'CmdOrCtrl+Shift+N' },
    toggleNotch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+L' },
  },
}
export const EMPTY_DESKTOP_STATUS: DesktopIntegrationStatusDTO = {
  packaged: false, openAtLogin: false, loginError: '', hotkeys: [],
}
function normalizeClientHotkeys(raw: HotkeysPrefsDTO | null | undefined): HotkeysPrefsDTO {
  const def = EMPTY_PREFERENCES.hotkeys!
  const norm = (b: { enabled?: boolean; accelerator?: string } | undefined, fallback: { enabled: boolean; accelerator: string }) => ({
    enabled: typeof b?.enabled === 'boolean' ? b.enabled : fallback.enabled,
    accelerator: typeof b?.accelerator === 'string' && b.accelerator.trim() ? b.accelerator.trim() : fallback.accelerator,
  })
  return {
    quickSearch: norm(raw?.quickSearch, def.quickSearch),
    quickNote: norm(raw?.quickNote, def.quickNote),
    toggleNotch: norm(raw?.toggleNotch, def.toggleNotch),
  }
}
export const EMPTY_CAPTURE_STATUS: CaptureStatusDTO = {
  enabled: true, active: false, targetDir: '', conflictKind: '', hasBackupLock: false,
}
/** 截屏偏好归一：后端缺字段（旧版）时补默认自动接管开启，与 Go 层 DefaultPreferences 对齐。 */
export function normalizeCapturePrefs(capture: CapturePrefsDTO | null | undefined): CapturePrefsDTO {
  return {
    autoTakeover: capture?.autoTakeover ?? true,
    allowOverrideCustom: capture?.allowOverrideCustom ?? false,
  }
}

/** 后端 Go 切片为 nil 时 JSON 为 null，智能视图的数组字段统一归一为空数组。 */
export function normalizeSmartViews(views: readonly SmartViewPreset[] | null | undefined): SmartViewPreset[] {
  if (!Array.isArray(views)) return []
  return views.map((view) => ({
    ...view, exts: view.exts ?? [], tags: view.tags ?? [],
  }))
}

/** 插件列表归一：后端切片为 nil 时统一补空数组，扩展点贡献同理。 */
export function normalizePlugins(plugins: readonly PluginInfoDTO[] | null | undefined): PluginInfoDTO[] {
  if (!Array.isArray(plugins)) return []
  return plugins.map((plugin) => ({
    ...plugin,
    permissions: plugin.permissions ?? [],
    grantedPermissions: plugin.grantedPermissions ?? [],
    warnings: plugin.warnings ?? [],
    sidebarPages: plugin.sidebarPages ?? [],
    mountViews: plugin.mountViews ?? [],
    inspectorSections: plugin.inspectorSections ?? [],
    notchEntries: plugin.notchEntries ?? [],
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
    return {
      ...EMPTY_PREFERENCES, ...raw, smartViews: normalizeSmartViews(raw.smartViews),
      notchLine: normalizeNotchLine(raw.notchLine), availableNotchEntries: raw.availableNotchEntries ?? [],
      capture: normalizeCapturePrefs(raw.capture),
      hotkeys: normalizeClientHotkeys(raw.hotkeys as HotkeysPrefsDTO | null | undefined),
    }
  },
  savePreferences: (req: PreferencesDTO) => callDesktop<PreferencesDTO>('SavePreferences', '保存界面偏好', {
    ...req, notchLine: normalizeNotchLine(req.notchLine), availableNotchEntries: req.availableNotchEntries ?? [],
    hotkeys: normalizeClientHotkeys(req.hotkeys),
  }),
  getAISettings: () => callDesktop<AISettingsResp>('GetAISettings', '读取模型与规则'),
  saveAISettings: async (req: AISettings) => { await callDesktop<unknown>('SaveAISettings', '保存模型与规则', req) },
  testAIProvider: (provider: AIProvider, model: string) =>
    callDesktop<string>('TestAIProvider', '测试模型连通性', { provider, model }),
  fetchAIModels: (provider: AIProvider) => callDesktop<string[]>('FetchAIModels', '拉取模型列表', provider),
  runAIRuleTrial: (rule: AIFeatureRule, itemId: string) =>
    callDesktop<AIRuleTrialResult>('RunAIRuleTrial', '试跑 AI 规则', { rule, itemId }),
  applyAIRuleTrial: async (result: AIRuleTrialResult) => { await callDesktop<unknown>('ApplyAIRuleTrial', '写入 AI 规则结果', result) },
  startAISummaryBackfill: () => callDesktop<BatchMutationResp>('StartAISummaryBackfill', '补生成收藏夹摘要'),
  // ---- 018 M3 分诊与每日重温 ----
  async getTriageQueue(limit = 100): Promise<ItemGroupDTO[]> {
    if (!isDesktopConnected()) return []
    const raw = await callDesktop<ItemGroupDTO[]>('GetTriageQueue', '读取待整理队列', limit)
    return raw ?? []
  },
  snoozeItems: (req: SnoozeItemsReq) => callDesktop<BatchMutationResp>('SnoozeItems', '延后整理', req),
  unsnoozeItems: (req: UnsnoozeItemsReq) => callDesktop<BatchMutationResp>('UnsnoozeItems', '撤销延后', req),
  async getRediscover(limit = 3): Promise<ItemGroupDTO[]> {
    if (!isDesktopConnected()) return []
    const raw = await callDesktop<ItemGroupDTO[]>('GetRediscover', '读取每日重温', limit)
    return raw ?? []
  },
  dismissRediscover: async (itemId: string) => { await callDesktop<unknown>('DismissRediscover', '关闭重温卡片', itemId) },
  setThumbPriority: async (req: SetThumbPriorityReq) => { await callDesktop<unknown>('SetThumbPriority', '同步缩略图优先级', req) },
  // ---- 018 M4 基础 AI 动作 ----
  async getAIProviderPresets(): Promise<AIProviderPresetDTO[]> {
    if (!isDesktopConnected()) return []
    const raw = await callDesktop<AIProviderPresetDTO[]>('GetAIProviderPresets', '读取模型提供方预设')
    return raw ?? []
  },
  runAIAction: (req: RunAIActionReq) => callDesktop<RunAIActionResp>('RunAIAction', '执行 AI 动作', req),
  applyAIActionNote: (req: ApplyAIActionNoteReq) => callDesktop<ItemDetailDTO>('ApplyAIActionNote', '追加 AI 产出到备注', req),
  saveAIActionMarkdown: (req: SaveAIActionMarkdownReq) => callDesktop<ItemDetailDTO>('SaveAIActionMarkdown', '另存派生 Markdown', req),
  // ---- 018 M5 语义检索 / 相似素材：并发后端未就绪时优雅空回退，不伪造状态。 ----
  async getSimilarItems(req: GetSimilarItemsReq): Promise<ItemGroupDTO[]> {
    if (!isDesktopConnected()) return []
    try {
      const raw = await callDesktop<ItemGroupDTO[]>('GetSimilarItems', '查找相似素材', req)
      return raw ?? []
    } catch (error) {
      if (isOptionalIPCUnavailable(error)) return []
      throw error
    }
  },
  async getEmbeddingStatus(): Promise<EmbeddingStatusDTO | null> {
    if (!isDesktopConnected()) return null
    try {
      const raw = await callDesktop<EmbeddingStatusDTO>('GetEmbeddingStatus', '读取语义索引状态')
      return {
        textModel: raw.textModel ?? '', imageModel: raw.imageModel ?? '',
        indexed: raw.indexed ?? 0, total: raw.total ?? 0,
        running: Boolean(raw.running), lastError: raw.lastError,
      }
    } catch (error) {
      if (isOptionalIPCUnavailable(error)) return null
      throw error
    }
  },
  rebuildEmbeddings: async () => { await callDesktop<unknown>('RebuildEmbeddings', '重建语义索引') },
  // ---- 017 M2-B 插件管理与插件槽 IPC ----
  async listPlugins(): Promise<PluginInfoDTO[]> {
    if (!isDesktopConnected()) return []
    return normalizePlugins(await callDesktop<PluginInfoDTO[]>('ListPlugins', '读取插件列表'))
  },
  async rescanPlugins(): Promise<PluginInfoDTO[]> {
    if (!isDesktopConnected()) return []
    return normalizePlugins(await callDesktop<PluginInfoDTO[]>('RescanPlugins', '重新扫描插件'))
  },
  async enablePlugin(req: EnablePluginReq): Promise<PluginInfoDTO> {
    const raw = await callDesktop<PluginInfoDTO>('EnablePlugin', '启用插件', req)
    return normalizePlugins([raw])[0] ?? raw
  },
  async disablePlugin(pluginId: string): Promise<PluginInfoDTO> {
    const raw = await callDesktop<PluginInfoDTO>('DisablePlugin', '停用插件', pluginId)
    return normalizePlugins([raw])[0] ?? raw
  },
  uninstallPlugin: (req: UninstallPluginReq) => callDesktop<unknown>('UninstallPlugin', '卸载插件', req),
  setMountPluginView: async (req: SetMountPluginViewReq) => { await callDesktop<unknown>('SetMountPluginView', '切换文件夹插件视图', req) },
  async getMountPluginView(mountUid: string): Promise<string> {
    if (!isDesktopConnected()) return ''
    const raw = await callDesktop<string>('GetMountPluginView', '读取文件夹插件视图绑定', mountUid)
    return typeof raw === 'string' ? raw : ''
  },
  /** 槽位上报高频 fired-and-forget：未连接或失败时静默丢弃（下一次布局变化会重新上报）。 */
  async setPluginSlot(req: PluginSlotReq): Promise<void> {
    if (!isDesktopConnected()) return
    try { await callDesktop<unknown>('SetPluginSlot', '上报插件槽矩形', req) } catch { /* 下个布局周期重试 */ }
  },
  // ---- 017 M4 零 TCC 截屏接管 ----
  async getCaptureStatus(): Promise<CaptureStatusDTO> {
    if (!isDesktopConnected()) return structuredClone(EMPTY_CAPTURE_STATUS)
    const raw = await callDesktop<CaptureStatusDTO>('GetCaptureStatus', '读取截屏接管状态')
    return { ...EMPTY_CAPTURE_STATUS, ...raw }
  },
  async setCaptureTakeover(req: SetCaptureTakeoverReq): Promise<CaptureStatusDTO> {
    const raw = await callDesktop<CaptureStatusDTO>('SetCaptureTakeover', '切换截屏接管', req)
    return { ...EMPTY_CAPTURE_STATUS, ...raw }
  },
  async restoreScreencaptureNow(): Promise<CaptureStatusDTO> {
    const raw = await callDesktop<CaptureStatusDTO>('RestoreScreencaptureNow', '还原系统截图位置')
    return { ...EMPTY_CAPTURE_STATUS, ...raw }
  },
  // ---- 023 本地 .app 打包形态、开机登录项与全局快捷键状态 ----
  async getDesktopIntegrationStatus(): Promise<DesktopIntegrationStatusDTO> {
    if (!isDesktopConnected()) return structuredClone(EMPTY_DESKTOP_STATUS)
    const raw = await callDesktop<DesktopIntegrationStatusDTO>('GetDesktopIntegrationStatus', '读取常驻与快捷键状态')
    return { ...EMPTY_DESKTOP_STATUS, ...raw, hotkeys: raw.hotkeys ?? [] }
  },
  async setOpenAtLogin(req: SetOpenAtLoginReq): Promise<DesktopIntegrationStatusDTO> {
    const raw = await callDesktop<DesktopIntegrationStatusDTO>('SetOpenAtLogin', '切换开机自动启动', req)
    return { ...EMPTY_DESKTOP_STATUS, ...raw, hotkeys: raw.hotkeys ?? [] }
  },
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
  /** 宿主请求主窗打开某插件侧栏页（插件 ui.openSidebarPage / 挂线入口接线）。 */
  onOpenPluginPage(handler: (event: OpenPluginPageEvent) => void) {
    return onEvent('assetry:open-plugin-page', (raw) => {
      const value = raw as Partial<OpenPluginPageEvent> | null
      const pluginId = typeof value?.pluginId === 'string' ? value.pluginId : ''
      const pageId = typeof value?.pageId === 'string' ? value.pageId : ''
      const page = typeof value?.page === 'string' ? value.page : ''
      if (pluginId.trim()) handler({ pluginId: pluginId.trim(), pageId: pageId.trim(), page: page.trim() })
    })
  },
  /** 插件页自请求关闭（ui.close）：主窗应收起对应插件槽宿主。 */
  onPluginPageClose(handler: (event: PluginPageCloseEvent) => void) {
    return onEvent('assetry:plugin-page-close', (raw) => {
      const value = raw as Partial<PluginPageCloseEvent> | null
      const pluginId = typeof value?.pluginId === 'string' ? value.pluginId : ''
      if (pluginId.trim()) handler({ pluginId: pluginId.trim() })
    })
  },
  /** 插件页自适应高度请求（ui.resize）：检查器插件区据此调整占位宿主高度。 */
  onPluginPageResize(handler: (event: PluginPageResizeEvent) => void) {
    return onEvent('assetry:plugin-page-resize', (raw) => {
      const value = raw as Partial<PluginPageResizeEvent> | null
      const pluginId = typeof value?.pluginId === 'string' ? value.pluginId : ''
      const height = typeof value?.height === 'number' ? value.height : Number(value?.height)
      if (pluginId.trim() && Number.isFinite(height) && height > 0) handler({ pluginId: pluginId.trim(), height: Math.round(height) })
    })
  },
  /** 挂线溢出卡点击（017 M3）：主窗按筛选意图定位（pins 看全部固定线索 / recent 看最近条目）。 */
  onLineFilter(handler: (event: LineFilterEvent) => void) {
    return onEvent('assetry:line-filter', (raw) => {
      const value = raw as Partial<LineFilterEvent> | null
      handler({ filter: value?.filter === 'pins' ? 'pins' : 'recent' })
    })
  },
  /** 018 M2 系统负载节流：桌面 pace 变化驱动 html[data-motion-paused]，缺省静默不订阅失败。 */
  onPaceChanged(handler: (event: PaceChangedEvent) => void) {
    return onEvent('assetry:pace-changed', (raw) => {
      const value = raw as Partial<PaceChangedEvent> | null
      const level = value?.level === 'reduced' || value?.level === 'paused' ? value.level : 'normal'
      handler({
        level,
        thermal: typeof value?.thermal === 'string' ? value.thermal : '',
        memoryPressure: typeof value?.memoryPressure === 'string' ? value.memoryPressure : '',
        onBattery: Boolean(value?.onBattery),
        motionPaused: Boolean(value?.motionPaused) || level === 'paused',
      })
    })
  },
}
