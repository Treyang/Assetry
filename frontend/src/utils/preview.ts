import type { Mesh, Object3D } from 'three'
import type { ItemSummaryDTO } from '../types/ipc'
import { cleanExt as extension } from './format.ts'
export { extension }
export function mediaTime(n: number) {
  if (!Number.isFinite(n) || n <= 0) return ''
  const seconds = Math.floor(n)
  return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2,'0')
}
export function previewFamily(ext: string) {
  switch (extension(ext)) {
    case 'blend': case 'glb': case 'obj': case 'stl': return 'model'
    case 'pdf': return 'pdf'
    case 'zip': case 'epub': case 'xlsx': case 'pptx': case 'docx': case 'csv': return 'document'
    default: return ''
  }
}
export async function readPreview(url: string, bytes: number, signal: AbortSignal, limit = 64 << 20) {
  if (!url) throw Error('未找到本地文件')
  if (bytes > limit) throw Error('文件超出预览上限，请用系统打开')
  const response = await fetch(url, {signal})
  if (!response.ok) {
    const message = url.endsWith('&preview=blend') ? (await response.text()).trim().slice(0,160) : ''
    throw Error(message || '无法读取原文件，请检查挂载状态')
  }
  if (Number(response.headers.get('Content-Length')) > limit) throw Error('文件超出预览上限')
  const buf = await response.arrayBuffer()
  if (buf.byteLength > limit) throw Error('文件超出预览上限')
  return buf
}

export function nativePhoto(ext: string) {
  return /^(psd|psb|tiff?|arw|cr[23w]|dng|erf|mrw|nef|nrw|orf|pef|raf|raw|rw2|sr2|srw|x3f|3fr|exr|hdr|tga|icns|jxl|hif)$/.test(extension(ext))
}
export function isNativeDocPreview(ext: string) {
  return /^(docx?|rtf|pages|odt)$/.test(extension(ext))
}
export async function pairedURL(item: ItemSummaryDTO, signal: AbortSignal) {
  if (!item.motionUid) return ''
  const res = await fetch(item.mediaUrl+'&preview=photo&motion='+encodeURIComponent(item.motionUid),{signal})
  if (!res.ok || !(await res.json()).paired) return ''
  return 'assetry-media://item/'+item.motionUid
}

// GLB 允许省略法线。沿用当前加载器的网格类型，避免主包引入三维引擎。
export function ensureModelNormals(model: Object3D, meshType: typeof Mesh) {
  model.traverse(node => {
    if (node instanceof meshType && !node.geometry.hasAttribute('normal')) node.geometry.computeVertexNormals()
  })
}

// 选择卡片会先卸载悬停视图。给检查器短暂的接手机会，避免重新启动 Blender。
interface BlendTask {
  controller: AbortController
  data: Promise<ArrayBuffer>
  users: number
  release?: ReturnType<typeof setTimeout>
}
const conversions = new Map<string,BlendTask>()
export function readBlend(url:string, signal:AbortSignal) {
  signal.throwIfAborted()
  let task = conversions.get(url)
  if (!task) {
    const controller = new AbortController()
    const data = readPreview(url+'&preview=blend',0,controller.signal)
    task = {controller,data,users:0}
    conversions.set(url,task)
    data.catch(() => { if (conversions.get(url) === task) conversions.delete(url) })
  }
  clearTimeout(task.release)
  task.users++
  signal.addEventListener('abort', () => {
    if (--task.users) return
    task.release = setTimeout(() => {
      task.controller.abort()
      if (conversions.get(url) === task) conversions.delete(url)
    },350)
  },{once:true})
  return task.data
}

export function fitSlide(w:number, h:number, width:number, height:number) {
  const scale = Math.min(w/width,h/height)
  return {scale, x:(w-width*scale)/2, y:(h-height*scale)/2}
}
