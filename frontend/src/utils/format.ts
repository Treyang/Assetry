import type { KindGroup, MountDTO, SmartViewPreset } from '../types/ipc'

export const KIND_GROUP_OPTIONS: ReadonlyArray<{ value: KindGroup; label: string }> = [
  { value: '', label: '全部类型' },
  { value: 'image', label: '图片' },
  { value: 'video', label: '视频' },
  { value: 'audio', label: '音频' },
  { value: 'document', label: '文档' },
  { value: 'code', label: '代码' },
  { value: 'other', label: '其他' },
]

export const PLATFORM_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '', label: '全部平台' },
  { value: 'x', label: 'X' },
  { value: 'zhihu', label: '知乎' },
  { value: 'bilibili', label: 'B站' },
  { value: 'youtube', label: 'YouTube' },
  { value: 'douyin', label: '抖音' },
]

export function kindGroupLabel(group: KindGroup): string {
  const match = KIND_GROUP_OPTIONS.find((opt) => opt.value === group)
  return match ? match.label : '全部类型'
}

export function kindDisplayLabel(kind: string, ext?: string): string {
  switch (kind) {
    case 'image':
      return '图片'
    case 'video':
      return '视频'
    case 'audio':
      return '音频'
    case 'pdf':
      return 'PDF'
    case 'doc':
      return '文档'
    case 'text':
      return '文本'
    case 'code':
      return '代码'
    case 'web':
      return '网页'
    case 'link':
      return '链接'
    case 'note':
      return '笔记'
    case 'archive':
      return '压缩包'
    default:
      return ext ? ext.replace(/^\./, '').toUpperCase() : '文件'
  }
}

/** 卡面/检查器兜底图标：无 QL 缩略图时按类型给大图标（对标 Pond 文件图标的分类呈现），图标名须与 IconSvg 类型联合一致。 */
export function kindPlaceholderIcon(kind: string, ext?: string): 'video' | 'music' | 'archive' | 'globe' | 'gallery' | 'code' | 'file-text' | 'pdf' | 'doc' | 'sheet' | 'slides' | 'book' | 'model' {
  const e = (ext || '').replace(/^\./, '').toLowerCase()
  switch (kind) {
    case 'video': return 'video'
    case 'audio': return 'music'
    case 'archive': return 'archive'
    case 'pdf': return 'pdf'
    case 'doc':
      if (['xlsx', 'xls', 'csv', 'ods', 'numbers'].includes(e)) return 'sheet'
      if (['pptx', 'ppt', 'odp', 'key'].includes(e)) return 'slides'
      if (e === 'epub') return 'book'
      return 'doc'
    case 'web':
    case 'link': return 'globe'
    case 'image': return 'gallery'
    case 'code': return 'code'
    case 'other':
      if (['glb', 'gltf', 'obj', 'stl', 'fbx', 'ply', '3mf', 'dae'].includes(e)) return 'model'
      return 'file-text'
    default: return 'file-text'
  }
}

/** 字体文件扩展（020 卡面字样预览走 FontFace 实载，见 GalleryView）。 */
export function isFontExt(ext?: string): boolean {
  const e = (ext || '').replace(/^\./, '').toLowerCase()
  return ['ttf', 'otf', 'woff', 'woff2'].includes(e)
}

/** EPUB 电子书扩展（020 卡面走书名封面，无真封面图时不伪造）。 */
export function isEpubExt(ext?: string): boolean {
  return (ext || '').replace(/^\./, '').toLowerCase() === 'epub'
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let val = bytes
  let idx = 0
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024
    idx += 1
  }
  return idx === 0 ? `${Math.round(val)} ${units[idx]}` : `${val.toFixed(val >= 10 ? 1 : 2)} ${units[idx]}`
}

export function formatTimeShort(iso: string): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  const now = new Date()
  const diffMs = now.getTime() - date.getTime()
  const diffMin = Math.floor(diffMs / 60000)
  if (diffMin >= 0 && diffMin < 1) return '刚刚'
  if (diffMin >= 1 && diffMin < 60) return `${diffMin} 分钟前`
  const diffHour = Math.floor(diffMin / 60)
  if (diffHour >= 1 && diffHour < 24) return `${diffHour} 小时前`
  const sameYear = date.getFullYear() === now.getFullYear()
  const mm = String(date.getMonth() + 1).padStart(2, '0')
  const dd = String(date.getDate()).padStart(2, '0')
  if (sameYear) return `${mm}-${dd}`
  return `${date.getFullYear()}-${mm}-${dd}`
}

export function formatDateTime(iso: string): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  const yyyy = date.getFullYear()
  const mm = String(date.getMonth() + 1).padStart(2, '0')
  const dd = String(date.getDate()).padStart(2, '0')
  const hh = String(date.getHours()).padStart(2, '0')
  const mi = String(date.getMinutes()).padStart(2, '0')
  return `${yyyy}-${mm}-${dd} ${hh}:${mi}`
}

export function extractDomain(rawUrl: string): string {
  if (!rawUrl) return ''
  try {
    const parsed = new URL(rawUrl.startsWith('http') ? rawUrl : `https://${rawUrl}`)
    return parsed.hostname.replace(/^www\./, '')
  } catch {
    return rawUrl
  }
}

export function isMountWritable(mount: MountDTO | undefined | null): boolean {
  return Boolean(mount && mount.state === 'online' && mount.capability === 'read_write')
}

/** 图片标签只接受缩略图；仅图片条目允许回退原图，文档与视频绝不喂入 <img>。 */
export function previewImageUrl(item: { kind: string; thumbUrl: string; mediaUrl: string }): string {
  return item.thumbUrl || (item.kind === 'image' ? item.mediaUrl : '')
}

export function itemIsReadOnly(
  item: { mountUid: string; space: string } | undefined | null,
  mounts: MountDTO[],
  libraryReadOnly: boolean,
): boolean {
  if (!item || libraryReadOnly) return true
  if (item.space === 'collection') return false
  return !isMountWritable(mounts.find((m) => m.uid === item.mountUid))
}

export function isEditableElement(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  const tag = el.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (el.isContentEditable) return true
  return false
}

export async function copyToClipboard(text: string): Promise<boolean> {
  if (!text) return false
  if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // 回退到离屏 textarea 复制
    }
  }
  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.setAttribute('readonly', '')
  textarea.style.position = 'fixed'
  textarea.style.opacity = '0'
  document.body.appendChild(textarea)
  textarea.select()
  let copied = false
  try {
    copied = document.execCommand('copy')
  } finally {
    document.body.removeChild(textarea)
  }
  return copied
}

const SMART_VIEWS_STORAGE_KEY = 'assetry.vue.smartViews.v1'

export function loadSmartViews(): SmartViewPreset[] {
  try {
    const raw = window.localStorage.getItem(SMART_VIEWS_STORAGE_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter(
      (item): item is SmartViewPreset =>
        Boolean(item) && typeof item.id === 'string' && typeof item.name === 'string',
    )
  } catch {
    return []
  }
}

export function saveSmartViews(presets: SmartViewPreset[]): void {
  try {
    window.localStorage.setItem(SMART_VIEWS_STORAGE_KEY, JSON.stringify(presets))
  } catch {
    // 忽略隐私模式下的 localStorage 配额异常
  }
}

const SMART_VIEWS_MIGRATED_KEY = `${SMART_VIEWS_STORAGE_KEY}.migrated-v2`

/** 智能视图迁移完成标记（017 M1-B3）：后端落盘成功后才写入，避免重复合并。 */
export function smartViewsMigrationDone(): boolean {
  try {
    return window.localStorage.getItem(SMART_VIEWS_MIGRATED_KEY) === '1'
  } catch {
    return false
  }
}

export function markSmartViewsMigrated(): void {
  try {
    window.localStorage.setItem(SMART_VIEWS_MIGRATED_KEY, '1')
  } catch {
    // 忽略隐私模式下的 localStorage 配额异常
  }
}

/** 后端确认保存成功后才清理旧本地智能视图键。 */
export function clearStoredSmartViews(): void {
  try {
    window.localStorage.removeItem(SMART_VIEWS_STORAGE_KEY)
  } catch {
    // 忽略隐私模式下的 localStorage 配额异常
  }
}
