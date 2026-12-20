import type { KindGroup, MountDTO, SmartViewPreset } from '../types/ipc'

export const KIND_GROUP_OPTIONS: ReadonlyArray<{ value: KindGroup; label: string }> = [
  { value: '', label: '全部类型' }, { value: 'image', label: '图片' }, { value: 'video', label: '视频' },
  { value: 'audio', label: '音频' }, { value: 'document', label: '文档' }, { value: 'code', label: '代码' }, { value: 'other', label: '其他' },
]
export const PLATFORM_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '', label: '全部平台' }, { value: 'x', label: 'X' }, { value: 'zhihu', label: '知乎' },
  { value: 'bilibili', label: 'B站' }, { value: 'youtube', label: 'YouTube' }, { value: 'douyin', label: '抖音' },
]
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
  try { return new URL(rawUrl.startsWith('http') ? rawUrl : `https://${rawUrl}`).hostname.replace(/^www\./, '') } catch { return rawUrl }
}
export const isMountWritable = (mount: MountDTO | undefined | null) => Boolean(mount && mount.state === 'online' && mount.capability === 'read_write')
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

const SMART_VIEWS_STORAGE_KEY = 'assetry.vue.smartViews.v1', SMART_VIEWS_MIGRATED_KEY = `${SMART_VIEWS_STORAGE_KEY}.migrated-v2`
export function loadSmartViews(): SmartViewPreset[] {
  try {
    const raw = window.localStorage.getItem(SMART_VIEWS_STORAGE_KEY); if (!raw) return []
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((i): i is SmartViewPreset => Boolean(i) && typeof i.id === 'string' && typeof i.name === 'string') : []
  } catch { return [] }
}
export const saveSmartViews = (presets: SmartViewPreset[]) => { try { window.localStorage.setItem(SMART_VIEWS_STORAGE_KEY, JSON.stringify(presets)) } catch {} }
export const smartViewsMigrationDone = () => { try { return window.localStorage.getItem(SMART_VIEWS_MIGRATED_KEY) === '1' } catch { return false } }
export const markSmartViewsMigrated = () => { try { window.localStorage.setItem(SMART_VIEWS_MIGRATED_KEY, '1') } catch {} }
export const clearStoredSmartViews = () => { try { window.localStorage.removeItem(SMART_VIEWS_STORAGE_KEY) } catch {} }
