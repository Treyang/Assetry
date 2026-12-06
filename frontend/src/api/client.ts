import type {
  AddMountReq,
  AddTagReq,
  BatchMutationResp,
  BootstrapDTO,
  CopyRefReq,
  CopyRefResp,
  CreateNoteReq,
  CreateWorkspaceMountReq,
  DeleteItemsReq,
  DeleteItemsResp,
  ExtCountDTO,
  FileDropPayload,
  IngestDroppedFilesReq,
  ItemDetailDTO,
  MountCapability,
  MountDTO,
  MoveToMountReq,
  OpenItemReq,
  RemoveTagReq,
  SaveTextFileReq,
  SearchReq,
  SearchResp,
  SetTierReq,
  TagCountDTO,
  TextFileDTO,
  TreeNodeDTO,
  UndoDeleteResp,
  UpdateItemMetaReq,
} from '../types/ipc'

export class DesktopDisconnectedError extends Error {
  readonly code = 'DESKTOP_DISCONNECTED'

  constructor(action = '执行该操作') {
    super(`未连接桌面端，暂时无法${action}`)
    this.name = 'DesktopDisconnectedError'
  }
}

export function isDesktopConnected(): boolean {
  return typeof window !== 'undefined' && typeof window.mygo?.call === 'function'
}

async function callDesktop<T>(method: string, actionLabel: string, ...args: unknown[]): Promise<T> {
  if (!isDesktopConnected() || !window.mygo) {
    throw new DesktopDisconnectedError(actionLabel)
  }
  return window.mygo.call<T>(`Assetry.${method}`, ...args)
}

function normalizeTagCount(raw: unknown): TagCountDTO {
  const obj = (raw ?? {}) as Record<string, unknown>
  return {
    tag: String(obj.tag ?? obj.name ?? ''),
    count: Number(obj.count ?? 0),
  }
}

function normalizeExtCount(raw: unknown): ExtCountDTO {
  const obj = (raw ?? {}) as Record<string, unknown>
  return {
    ext: String(obj.ext ?? obj.name ?? ''),
    count: Number(obj.count ?? 0),
  }
}

export const EMPTY_BOOTSTRAP: BootstrapDTO = {
  hubDataDir: '',
  isReadOnly: true,
  counts: { all: 0, assets: 0, collections: 0, untagged: 0 },
  mounts: [],
  tags: [],
  canUndoDelete: false,
}

export const EMPTY_SEARCH_RESP: SearchResp = {
  groups: [],
  total: 0,
  availableExts: [],
  topTags: [],
}

export const assetryClient = {
  isConnected: isDesktopConnected,

  async getBootstrap(): Promise<BootstrapDTO> {
    if (!isDesktopConnected()) {
      return { ...EMPTY_BOOTSTRAP, counts: { ...EMPTY_BOOTSTRAP.counts }, mounts: [], tags: [] }
    }
    const raw = await callDesktop<BootstrapDTO>('GetBootstrap', '加载工作区信息')
    return {
      hubDataDir: raw?.hubDataDir ?? '',
      isReadOnly: Boolean(raw?.isReadOnly),
      counts: {
        all: raw?.counts?.all ?? 0,
        assets: raw?.counts?.assets ?? 0,
        collections: raw?.counts?.collections ?? 0,
        untagged: raw?.counts?.untagged ?? 0,
      },
      mounts: Array.isArray(raw?.mounts) ? raw.mounts : [],
      tags: Array.isArray(raw?.tags) ? raw.tags.map(normalizeTagCount).filter((t) => t.tag) : [],
      canUndoDelete: Boolean(raw?.canUndoDelete),
    }
  },

  async search(req: SearchReq): Promise<SearchResp> {
    if (!isDesktopConnected()) {
      return { ...EMPTY_SEARCH_RESP, groups: [], availableExts: [], topTags: [] }
    }
    const raw = await callDesktop<SearchResp>('Search', '检索条目', req)
    return {
      groups: Array.isArray(raw?.groups) ? raw.groups : [],
      total: Number(raw?.total ?? 0),
      availableExts: Array.isArray(raw?.availableExts)
        ? raw.availableExts.map(normalizeExtCount).filter((e) => e.ext)
        : [],
      topTags: Array.isArray(raw?.topTags)
        ? raw.topTags.map(normalizeTagCount).filter((t) => t.tag)
        : [],
    }
  },

  async getItem(idOrUid: string): Promise<ItemDetailDTO> {
    const raw = await callDesktop<ItemDetailDTO>('GetItem', '读取条目详情', idOrUid)
    return {
      ...raw,
      sourceLinks: Array.isArray(raw?.sourceLinks) ? raw.sourceLinks : [],
      members: Array.isArray(raw?.members) ? raw.members : [],
    }
  },

  async readTextFile(itemId: string): Promise<TextFileDTO> {
    return callDesktop<TextFileDTO>('ReadTextFile', '读取文档正文', itemId)
  },

  async saveTextFile(req: SaveTextFileReq): Promise<TextFileDTO> {
    return callDesktop<TextFileDTO>('SaveTextFile', '保存文档正文', {
      itemId: req.itemId,
      content: req.content,
      expected: {
        size: req.baseSize,
        mtimeNs: req.baseMtimeNs,
        sha256: req.baseSha256,
      },
    })
  },

  async createNote(req: CreateNoteReq): Promise<ItemDetailDTO> {
    return callDesktop<ItemDetailDTO>('CreateNote', '新建笔记', req)
  },

  async updateItemMeta(req: UpdateItemMetaReq): Promise<ItemDetailDTO> {
    return callDesktop<ItemDetailDTO>('UpdateItemMeta', '更新条目信息', req)
  },

  async addTag(req: AddTagReq): Promise<BatchMutationResp> {
    return callDesktop<BatchMutationResp>('AddTag', '添加标签', req)
  },

  async removeTag(req: RemoveTagReq): Promise<BatchMutationResp> {
    return callDesktop<BatchMutationResp>('RemoveTag', '移除标签', req)
  },

  async setTier(req: SetTierReq): Promise<BatchMutationResp> {
    return callDesktop<BatchMutationResp>('SetTier', '切换精选状态', req)
  },

  async moveToMount(req: MoveToMountReq): Promise<BatchMutationResp> {
    return callDesktop<BatchMutationResp>('MoveToMount', '移动到文件夹', req)
  },

  async deleteItems(req: DeleteItemsReq): Promise<DeleteItemsResp> {
    return callDesktop<DeleteItemsResp>('DeleteItems', '移入废纸篓', req)
  },

  async undoDelete(): Promise<UndoDeleteResp> {
    return callDesktop<UndoDeleteResp>('UndoDelete', '撤回删除')
  },

  async openItem(req: OpenItemReq): Promise<void> {
    await callDesktop<unknown>('OpenItem', '打开条目', req)
  },

  async copyRef(req: CopyRefReq): Promise<CopyRefResp> {
    return callDesktop<CopyRefResp>('CopyRef', '复制引用', req)
  },

  async addMount(req: AddMountReq): Promise<MountDTO> {
    return callDesktop<MountDTO>('AddMount', '挂载文件夹', {
      path: req.path,
      displayName: req.name ?? '',
      capability: req.capability,
    })
  },

  async createWorkspaceMount(req: CreateWorkspaceMountReq): Promise<MountDTO> {
    return callDesktop<MountDTO>('CreateWorkspaceMount', '新建文件夹', req)
  },

  async updateMountCapability(mountUid: string, capability: MountCapability): Promise<MountDTO> {
    return callDesktop<MountDTO>('UpdateMountCapability', '切换文件夹权限', mountUid, capability)
  },

  async removeMount(mountUid: string): Promise<void> {
    await callDesktop<unknown>('RemoveMount', '移除文件夹挂载', mountUid)
  },

  async rescanMount(mountUid: string): Promise<void> {
    await callDesktop<unknown>('RescanMount', '重扫文件夹', mountUid)
  },

  async ingestDroppedFiles(req: IngestDroppedFilesReq): Promise<BatchMutationResp> {
    return callDesktop<BatchMutationResp>('IngestDroppedFiles', '收容拖入文件', req)
  },

  async listTreeNodes(mountUid: string): Promise<TreeNodeDTO[]> {
    if (!isDesktopConnected()) {
      return []
    }
    const raw = await callDesktop<unknown[]>('ListTreeNodes', '读取子目录', mountUid)
    if (!Array.isArray(raw)) {
      return []
    }
    const normalizeNode = (item: unknown): TreeNodeDTO => {
      const obj = (item ?? {}) as Record<string, unknown>
      const children = Array.isArray(obj.children) ? obj.children.map(normalizeNode) : undefined
      return {
        name: String(obj.name ?? ''),
        relPath: String(obj.relPath ?? obj.path ?? ''),
        count: Number(obj.count ?? obj.totalCount ?? obj.fileCount ?? 0),
        children,
      }
    }
    return raw.map(normalizeNode).filter((n) => n.relPath !== '')
  },

  onFileDrop(handler: (payload: FileDropPayload) => void): () => void {
    if (typeof window === 'undefined' || typeof window.mygo?.on !== 'function') {
      return () => {}
    }
    const listener = (raw: unknown) => {
      const obj = (raw ?? {}) as Partial<FileDropPayload>
      const paths = Array.isArray(obj.paths)
        ? obj.paths.filter((p): p is string => typeof p === 'string' && p.trim().length > 0)
        : []
      if (paths.length > 0) {
        handler({ paths })
      }
    }
    const unsub = window.mygo.on('mygo:file-drop', listener)
    return () => {
      if (typeof unsub === 'function') {
        unsub()
      } else if (typeof window.mygo?.off === 'function') {
        window.mygo.off('mygo:file-drop', listener)
      }
    }
  },

  onAssetryChanged(handler: () => void): () => void {
    if (typeof window === 'undefined' || typeof window.mygo?.on !== 'function') {
      return () => {}
    }
    const listener = () => handler()
    const unsub = window.mygo.on('assetry:changed', listener)
    return () => {
      if (typeof unsub === 'function') {
        unsub()
      } else if (typeof window.mygo?.off === 'function') {
        window.mygo.off('assetry:changed', listener)
      }
    }
  },
}
