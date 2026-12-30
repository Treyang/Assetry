import type { CollectionPlatformDTO, ItemSummaryDTO, KindGroup, MountDTO } from '../types/ipc'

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

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB'] as const
const PAD2: string[] = Array.from({ length: 60 }, (_, i) => (i < 10 ? '0' + i : '' + i))
const KIND_LABELS: Record<string, string> = { image: '图片', video: '视频', audio: '音频', pdf: 'PDF', doc: '文档', text: '文本', code: '代码', archive: '压缩包', note: '笔记', web: '网页', link: '链接', other: '文件' }
const SHEET_EXTS = new Set(['xlsx', 'xls', 'csv', 'ods', 'numbers']), SLIDES_EXTS = new Set(['pptx', 'ppt', 'odp', 'key'])
const MODEL_EXTS = new Set(['blend', 'glb', 'gltf', 'obj', 'stl', 'fbx', 'ply', '3mf', 'dae']), FONT_EXTS = new Set(['ttf', 'otf', 'woff', 'woff2'])
export const cleanExt = (ext?: string) => (ext ? (ext.charCodeAt(0) === 46 ? ext.slice(1) : ext).toLowerCase() : '')

export function normalizePlatformHostInput(raw: string): string {
  const t = raw ? raw.trim() : ''; if (!t) return ''
  const schemeIdx = t.indexOf('://'), start = schemeIdx >= 0 ? schemeIdx + 3 : 0
  let end = t.length, hasDot = false, asciiHost = true, hasUpper = false
  for (let i = start; i < t.length; i++) {
    const c = t.charCodeAt(i); if (c <= 32) return ''
    if (c === 47 || c === 63 || c === 35 || c === 58) { end = i; break }
    if (c === 46) hasDot = true; else if (c >= 65 && c <= 90) hasUpper = true
    else if (!((c >= 97 && c <= 122) || (c >= 48 && c <= 57) || c === 45)) { asciiHost = false; break }
  }
  if (asciiHost && hasDot && end > start) {
    if (t.charCodeAt(end - 1) === 46) end--
    let h = t.slice(start, end); if (hasUpper) h = h.toLowerCase(); if (h.startsWith('www.')) h = h.slice(4)
    if (h.includes('.')) return h
  }
  try { const h = new URL(schemeIdx >= 0 ? t : 'https://' + t).hostname.toLowerCase().replace(/\.$/, '').replace(/^www\./, ''); return h.includes('.') ? h : '' } catch { return '' }
}

export function normalizeCollectionPlatforms(raw: readonly CollectionPlatformDTO[] | null | undefined): CollectionPlatformDTO[] {
  const byId = new Map<string, CollectionPlatformDTO>(), list: readonly CollectionPlatformDTO[] = Array.isArray(raw) ? raw : []
  for (let i = 0; i < list.length; i++) { const id = (list[i]?.id || '').trim().toLowerCase(); if (id) byId.set(id, list[i]) }
  const out: CollectionPlatformDTO[] = [], seen = new Set<string>()
  for (const def of DEFAULT_COLLECTION_PLATFORMS) {
    seen.add(def.id); const saved = byId.get(def.id)
    out.push(saved ? { id: def.id, label: (saved.label || def.label).trim() || def.label, hosts: [...new Set([...def.hosts, ...(saved.hosts ?? []).map(normalizePlatformHostInput).filter(Boolean)])], bookmarkUrl: (saved.bookmarkUrl || def.bookmarkUrl || '').trim(), enabled: Boolean(saved.enabled), builtin: true } : { ...def, hosts: [...def.hosts] })
  }
  for (const item of list) {
    const id = (item?.id || '').trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '').replace(/^[-_]+|[-_]+$/g, ''), label = (item?.label || '').trim()
    if (!id || !label || seen.has(id)) continue
    const hosts = [...new Set((item.hosts ?? []).map(normalizePlatformHostInput).filter(Boolean))]; if (!hosts.length) continue
    seen.add(id); let bm = (item.bookmarkUrl || '').trim(); if (bm && !/^https?:\/\//i.test(bm)) bm = 'https://' + bm
    out.push({ id, label, hosts, bookmarkUrl: bm, enabled: Boolean(item.enabled), builtin: false })
  }
  return out
}

export function buildPlatformNavOptions(platforms: readonly CollectionPlatformDTO[] | null | undefined): Array<{ value: string; label: string; bookmarkUrl?: string }> {
  const opts: Array<{ value: string; label: string; bookmarkUrl?: string }> = [{ value: '', label: '全部平台' }]
  for (const p of normalizeCollectionPlatforms(platforms)) if (p.enabled) opts.push({ value: p.id, label: p.label, bookmarkUrl: p.bookmarkUrl })
  return opts
}
export const kindGroupLabel = (group: KindGroup) => KIND_GROUP_OPTIONS.find((o) => o.value === group)?.label ?? '全部类型'
export const kindDisplayLabel = (kind: string, ext?: string) => KIND_LABELS[kind] ?? (ext ? cleanExt(ext).toUpperCase() : '文件')
export function kindPlaceholderIcon(kind: string, ext?: string): 'video' | 'music' | 'archive' | 'globe' | 'gallery' | 'code' | 'file-text' | 'pdf' | 'doc' | 'sheet' | 'slides' | 'book' | 'model' {
  const e = cleanExt(ext)
  if (kind === 'video') return 'video'; if (kind === 'audio') return 'music'; if (kind === 'archive') return 'archive'; if (kind === 'pdf') return 'pdf'
  if (kind === 'doc') return SHEET_EXTS.has(e) ? 'sheet' : SLIDES_EXTS.has(e) ? 'slides' : e === 'epub' ? 'book' : 'doc'
  if (kind === 'web' || kind === 'link') return 'globe'; if (kind === 'image') return 'gallery'; if (kind === 'code') return 'code'
  return kind === 'other' && MODEL_EXTS.has(e) ? 'model' : 'file-text'
}
export const isFontExt = (ext?: string) => FONT_EXTS.has(cleanExt(ext))
export const isEpubExt = (ext?: string) => cleanExt(ext) === 'epub'

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  let val = bytes, idx = 0; while (val >= 1024 && idx < 4) { val /= 1024; idx++ }
  if (idx === 0) return Math.round(val) + ' B'
  if (val >= 10) { const n = Math.round(val * 10), w = (n / 10) | 0; return w + '.' + (n - w * 10) + ' ' + BYTE_UNITS[idx] }
  const n = Math.round(val * 100), w = (n / 100) | 0, f = n - w * 100
  return w + '.' + (f < 10 ? '0' + f : f) + ' ' + BYTE_UNITS[idx]
}

let cachedNowYear = 0, cachedNowTs = 0
const timeShortCache = new Map<string, { ts: number; val: string }>(), domainCache = new Map<string, string>()
function fastParseIsoMs(iso: string): number {
  const len = iso.length
  if (len >= 20 && iso.charCodeAt(4) === 45 && iso.charCodeAt(7) === 45 && iso.charCodeAt(10) === 84 && iso.charCodeAt(len - 1) === 90) {
    const d2 = (i: number) => (iso.charCodeAt(i) - 48) * 10 + (iso.charCodeAt(i + 1) - 48)
    return Date.UTC(d2(0) * 100 + d2(2), d2(5) - 1, d2(8), d2(11), d2(14), d2(17))
  }
  return Date.parse(iso)
}
export function formatTimeShort(iso: string): string {
  if (!iso) return ''
  const nowMs = Date.now(), hit = timeShortCache.get(iso); if (hit && nowMs - hit.ts < 5000 && nowMs >= hit.ts) return hit.val
  const ms = fastParseIsoMs(iso); if (Number.isNaN(ms)) return iso
  const min = Math.floor((nowMs - ms) / 60000); let val: string
  if (min >= 0 && min < 1) val = '刚刚'
  else if (min >= 1 && min < 60) val = min + ' 分钟前'
  else {
    const hr = Math.floor(min / 60)
    if (hr >= 1 && hr < 24) val = hr + ' 小时前'
    else {
      if (nowMs - cachedNowTs > 60000 || nowMs < cachedNowTs) { cachedNowTs = nowMs; cachedNowYear = new Date(nowMs).getFullYear() }
      const d = new Date(ms), md = PAD2[d.getMonth() + 1] + '-' + PAD2[d.getDate()]
      val = d.getFullYear() === cachedNowYear ? md : d.getFullYear() + '-' + md
    }
  }
  if (timeShortCache.size >= 512) timeShortCache.clear(); timeShortCache.set(iso, { ts: nowMs, val }); return val
}
export function formatDateTime(iso: string): string {
  if (!iso) return ''
  const ms = fastParseIsoMs(iso); if (Number.isNaN(ms)) return iso
  const d = new Date(ms); return d.getFullYear() + '-' + PAD2[d.getMonth() + 1] + '-' + PAD2[d.getDate()] + ' ' + PAD2[d.getHours()] + ':' + PAD2[d.getMinutes()]
}
export function extractDomain(rawUrl: string): string {
  if (!rawUrl) return ''
  const hit = domainCache.get(rawUrl); if (hit !== undefined) return hit
  const val = normalizePlatformHostInput(rawUrl) || rawUrl
  if (domainCache.size >= 512) domainCache.clear(); domainCache.set(rawUrl, val); return val
}
export const isScreenshotItem = (item: Pick<ItemSummaryDTO, 'mountUid'>, mounts: readonly MountDTO[]) =>
  mounts.some((mount) => mount.kind === 'system_screenshots' && mount.uid === item.mountUid)
export const isMountWritable = (mount: MountDTO | undefined | null) => Boolean(mount && mount.state === 'online' && mount.capability === 'read_write')
export const writableAssetMounts = (mounts: readonly MountDTO[]) => mounts.filter((m) => m.kind !== 'system_collections' && isMountWritable(m))
export const parseTagInput = (raw: string): string[] => [...new Set(raw.split(/[,，\s]+/).map((s) => s.trim().replace(/^#/, '')).filter(Boolean))]
export const SMALL_ORIGINAL_FALLBACK_MAX_BYTES = 256 * 1024
export const isSmallImageOriginalFallbackAllowed = (item: { kind: string; mediaUrl: string; sizeBytes?: number }) =>
  item.kind === 'image' && Boolean(item.mediaUrl) && typeof item.sizeBytes === 'number' && item.sizeBytes > 0 && item.sizeBytes <= SMALL_ORIGINAL_FALLBACK_MAX_BYTES
export const cardThumbnailUrl = (item: { kind: string; thumbUrl: string; mediaUrl: string; sizeBytes?: number }) => item.thumbUrl || (isSmallImageOriginalFallbackAllowed(item) ? item.mediaUrl : '')
export const cardFallbackImageUrl = (item: { kind: string; mediaUrl: string; sizeBytes?: number }) => isSmallImageOriginalFallbackAllowed(item) ? item.mediaUrl : ''
export const previewImageUrl = (item: { kind: string; thumbUrl: string; mediaUrl: string }) => item.thumbUrl || (item.kind === 'image' ? item.mediaUrl : '')
export function itemIsReadOnly(
  item: (Pick<ItemSummaryDTO, 'kind' | 'space' | 'mountUid'> & { relativePath?: string }) | null | undefined,
  mounts: ReadonlyMap<string, MountDTO>,
  libraryReadOnly: boolean,
) {
  if (!item || libraryReadOnly) return true
  if (item.space === 'collection') return false
  // 网页链接和摘录可以只存在数据库里，编辑和删除不需要文件夹权限。
  if (item.space === 'mount' && !item.mountUid && !item.relativePath && (item.kind === 'link' || item.kind === 'note')) return false
  return !isMountWritable(mounts.get(item.mountUid))
}
export const isEditableElement = (el: EventTarget | null) => el instanceof HTMLElement && (['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName) || el.isContentEditable)
export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false
  if (navigator.clipboard?.writeText) { try { await navigator.clipboard.writeText(text); return true } catch {} }
  const ta = document.createElement('textarea'); ta.value = text; ta.setAttribute('readonly', ''); ta.style.cssText = 'position:fixed;opacity:0'
  document.body.appendChild(ta); ta.select()
  try { return document.execCommand('copy') } finally { document.body.removeChild(ta) }
}
