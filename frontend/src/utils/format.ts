import type { CollectionPlatformDTO, KindGroup, MountDTO } from '../types/ipc'

export const KIND_GROUP_OPTIONS: ReadonlyArray<{ value: KindGroup; label: string }> = [
  { value: '', label: '全部类型' }, { value: 'image', label: '图片' }, { value: 'video', label: '视频' },
  { value: 'audio', label: '音频' }, { value: 'document', label: '文档' }, { value: 'code', label: '代码' }, { value: 'other', label: '其他' },
]
export const DEFAULT_COLLECTION_PLATFORMS: ReadonlyArray<CollectionPlatformDTO> = [
  { id: 'x', label: 'X', hosts: ['x.com', 'twitter.com'], bookmarkUrl: 'https://x.com/i/bookmarks', enabled: true, builtin: true },
  { id: 'zhihu', label: '知乎', hosts: ['zhihu.com', 'zhuanlan.zhihu.com'], bookmarkUrl: 'https://www.zhihu.com/collections', enabled: true, builtin: true },
  { id: 'bilibili', label: 'B站', hosts: ['bilibili.com', 'b23.tv'], bookmarkUrl: 'https://space.bilibili.com', enabled: true, builtin: true },
  { id: 'youtube', label: 'YouTube', hosts: ['youtube.com', 'youtu.be'], bookmarkUrl: 'https://www.youtube.com/feed/playlists', enabled: true, builtin: true },
  { id: 'douyin', label: '抖音', hosts: ['douyin.com', 'iesdouyin.com'], bookmarkUrl: 'https://www.douyin.com/user/self?showTab=favorite_collection', enabled: true, builtin: true },
  { id: 'xiaohongshu', label: '小红书', hosts: ['xiaohongshu.com', 'xhslink.com'], bookmarkUrl: 'https://www.xiaohongshu.com', enabled: false, builtin: true },
  { id: 'github', label: 'GitHub', hosts: ['github.com', 'gist.github.com'], bookmarkUrl: 'https://github.com/stars', enabled: false, builtin: true },
  { id: 'reddit', label: 'Reddit', hosts: ['reddit.com'], bookmarkUrl: 'https://www.reddit.com', enabled: false, builtin: true },
  { id: 'weibo', label: '微博', hosts: ['weibo.com', 'weibo.cn'], bookmarkUrl: 'https://weibo.com/fav', enabled: false, builtin: true },
  { id: 'douban', label: '豆瓣', hosts: ['douban.com'], bookmarkUrl: 'https://www.douban.com', enabled: false, builtin: true },
]

export function normalizePlatformHostInput(raw: string): string {
  const t = (raw || '').trim()
  if (!t || /\s/.test(t)) return ''
  try {
    const u = new URL(t.includes('://') ? t : `https://${t}`)
    const h = u.hostname.toLowerCase().replace(/\.$/, '').replace(/^www\./, '')
    return h.includes('.') ? h : ''
  } catch {
    return ''
  }
}

export function normalizeCollectionPlatforms(raw: readonly CollectionPlatformDTO[] | null | undefined): CollectionPlatformDTO[] {
  const byId = new Map<string, CollectionPlatformDTO>()
  const list: readonly CollectionPlatformDTO[] = Array.isArray(raw) ? raw : []
  for (const item of list) {
    const id = (item?.id || '').trim().toLowerCase()
    if (id) byId.set(id, item)
  }
  const out: CollectionPlatformDTO[] = []
  const seen = new Set<string>()
  for (const def of DEFAULT_COLLECTION_PLATFORMS) {
    seen.add(def.id)
    const saved = byId.get(def.id)
    if (saved) {
      const hosts = [...new Set([...def.hosts, ...(saved.hosts ?? []).map(normalizePlatformHostInput).filter(Boolean)])]
      out.push({
        id: def.id,
        label: (saved.label || def.label).trim() || def.label,
        hosts,
        bookmarkUrl: (saved.bookmarkUrl || def.bookmarkUrl || '').trim(),
        enabled: Boolean(saved.enabled),
        builtin: true,
      })
    } else {
      out.push({ ...def, hosts: [...def.hosts] })
    }
  }
  for (const item of list) {
    const id = (item?.id || '').trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '').replace(/^[-_]+|[-_]+$/g, '')
    const label = (item?.label || '').trim()
    if (!id || !label || seen.has(id)) continue
    const hosts = [...new Set((item.hosts ?? []).map(normalizePlatformHostInput).filter(Boolean))]
    if (!hosts.length) continue
    seen.add(id)
    let bm = (item.bookmarkUrl || '').trim()
    if (bm && !/^https?:\/\//i.test(bm)) bm = `https://${bm}`
    out.push({ id, label, hosts, bookmarkUrl: bm, enabled: Boolean(item.enabled), builtin: false })
  }
  return out
}

export function buildPlatformNavOptions(platforms: readonly CollectionPlatformDTO[] | null | undefined): Array<{ value: string; label: string; bookmarkUrl?: string }> {
  const list = normalizeCollectionPlatforms(platforms).filter((p) => p.enabled)
  return [{ value: '', label: '全部平台' }, ...list.map((p) => ({ value: p.id, label: p.label, bookmarkUrl: p.bookmarkUrl }))]
}
const KIND_LABELS: Record<string, string> = { image: '图片', video: '视频', audio: '音频', pdf: 'PDF', doc: '文档', text: '文本', code: '代码', web: '网页', link: '链接', note: '笔记', archive: '压缩包' }
const cleanExt = (ext?: string) => (ext || '').replace(/^\./, '').toLowerCase()
const pad2 = (n: number) => String(n).padStart(2, '0')

export const kindGroupLabel = (group: KindGroup): string => KIND_GROUP_OPTIONS.find((o) => o.value === group)?.label ?? '全部类型'
export const kindDisplayLabel = (kind: string, ext?: string): string => KIND_LABELS[kind] ?? (ext ? ext.replace(/^\./, '').toUpperCase() : '文件')

export function kindPlaceholderIcon(kind: string, ext?: string): 'video' | 'music' | 'archive' | 'globe' | 'gallery' | 'code' | 'file-text' | 'pdf' | 'doc' | 'sheet' | 'slides' | 'book' | 'model' {
  const e = cleanExt(ext)
  if (kind === 'video') return 'video'
  if (kind === 'audio') return 'music'
  if (kind === 'archive') return 'archive'
  if (kind === 'pdf') return 'pdf'
  if (kind === 'doc') return ['xlsx', 'xls', 'csv', 'ods', 'numbers'].includes(e) ? 'sheet' : ['pptx', 'ppt', 'odp', 'key'].includes(e) ? 'slides' : e === 'epub' ? 'book' : 'doc'
  if (kind === 'web' || kind === 'link') return 'globe'
  if (kind === 'image') return 'gallery'
  if (kind === 'code') return 'code'
  if (kind === 'other' && ['glb', 'gltf', 'obj', 'stl', 'fbx', 'ply', '3mf', 'dae'].includes(e)) return 'model'
  return 'file-text'
}
export const isFontExt = (ext?: string) => ['ttf', 'otf', 'woff', 'woff2'].includes(cleanExt(ext))
export const isEpubExt = (ext?: string) => cleanExt(ext) === 'epub'

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']; let val = bytes, idx = 0
  while (val >= 1024 && idx < units.length - 1) { val /= 1024; idx++ }
  return idx === 0 ? `${Math.round(val)} ${units[idx]}` : `${val.toFixed(val >= 10 ? 1 : 2)} ${units[idx]}`
}
export function formatTimeShort(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso); if (Number.isNaN(d.getTime())) return iso
  const now = new Date(), min = Math.floor((now.getTime() - d.getTime()) / 60000)
  if (min >= 0 && min < 1) return '刚刚'
  if (min >= 1 && min < 60) return `${min} 分钟前`
  const hr = Math.floor(min / 60)
  if (hr >= 1 && hr < 24) return `${hr} 小时前`
  const md = `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`
  return d.getFullYear() === now.getFullYear() ? md : `${d.getFullYear()}-${md}`
}
export function formatDateTime(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso); if (Number.isNaN(d.getTime())) return iso
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}
export function extractDomain(rawUrl: string): string {
  if (!rawUrl) return ''
  return normalizePlatformHostInput(rawUrl) || rawUrl
}
export const isMountWritable = (mount: MountDTO | undefined | null) => Boolean(mount && mount.state === 'online' && mount.capability === 'read_write')
export const writableAssetMounts = (mounts: readonly MountDTO[]) => mounts.filter((m) => m.kind !== 'system_collections' && isMountWritable(m))
export const parseTagInput = (raw: string): string[] => [...new Set(raw.split(/[,，\s]+/).map((s) => s.trim().replace(/^#/, '')).filter(Boolean))]
export const SMALL_ORIGINAL_FALLBACK_MAX_BYTES = 256 * 1024
export const isSmallImageOriginalFallbackAllowed = (item: { kind: string; mediaUrl: string; sizeBytes?: number }): boolean =>
  item.kind === 'image' && Boolean(item.mediaUrl) && typeof item.sizeBytes === 'number' && item.sizeBytes > 0 && item.sizeBytes <= SMALL_ORIGINAL_FALLBACK_MAX_BYTES
/** 画廊/信息流卡片缩略图 URL：未就绪时不回退大图原图（仅 <=256KB 小原图允许回退），避免 WebKit 解码爆内存。 */
export const cardThumbnailUrl = (item: { kind: string; thumbUrl: string; mediaUrl: string; sizeBytes?: number }): string =>
  item.thumbUrl || (isSmallImageOriginalFallbackAllowed(item) ? item.mediaUrl : '')
/** 卡片缩略图加载失败时的安全回退 URL：大原图返回空串，交由 BlurHash / 占位图兜底。 */
export const cardFallbackImageUrl = (item: { kind: string; mediaUrl: string; sizeBytes?: number }): string =>
  isSmallImageOriginalFallbackAllowed(item) ? item.mediaUrl : ''
/** 详情面板 / 灯箱预览 URL：允许回退完整原图。 */
export const previewImageUrl = (item: { kind: string; thumbUrl: string; mediaUrl: string }) => item.thumbUrl || (item.kind === 'image' ? item.mediaUrl : '')
export const itemIsReadOnly = (item: { mountUid: string; space: string } | undefined | null, mounts: MountDTO[], libraryReadOnly: boolean) =>
  !item || libraryReadOnly ? true : item.space === 'collection' ? false : !isMountWritable(mounts.find((m) => m.uid === item.mountUid))
export const isEditableElement = (el: EventTarget | null) => el instanceof HTMLElement && (['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName) || el.isContentEditable)

export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false
  if (navigator.clipboard?.writeText) { try { await navigator.clipboard.writeText(text); return true } catch {} }
  const ta = document.createElement('textarea'); ta.value = text; ta.setAttribute('readonly', ''); ta.style.cssText = 'position:fixed;opacity:0'
  document.body.appendChild(ta); ta.select()
  try { return document.execCommand('copy') } finally { document.body.removeChild(ta) }
}
