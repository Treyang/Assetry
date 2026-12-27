// BlurHash 零依赖纯 TS 解码器（可分离 2D DCT + cosTableCache + LINEAR_TO_SRGB LUT + 有界 LRU）。
const BASE83 = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~'
const BASE83_LUT = new Int8Array(128).fill(-1)
for (let i = 0; i < BASE83.length; i++) BASE83_LUT[BASE83.charCodeAt(i)] = i

const SRGB_TO_LINEAR = new Float32Array(256)
for (let i = 0; i < 256; i++) { const v = i / 255; SRGB_TO_LINEAR[i] = v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4) }

const LINEAR_LUT_MAX = 4095, LINEAR_TO_SRGB = new Uint8Array(LINEAR_LUT_MAX + 1)
for (let i = 0; i <= LINEAR_LUT_MAX; i++) { const v = i / LINEAR_LUT_MAX; LINEAR_TO_SRGB[i] = Math.round(v <= 0.0031308 ? v * 12.92 * 255 : (1.055 * Math.pow(v, 1 / 2.4) - 0.055) * 255) }

const cosTableCache = new Map<string, Float32Array>()
function getCosTable(size: number, count: number): Float32Array {
  const key = `${size}:${count}`; let tbl = cosTableCache.get(key)
  if (!tbl) {
    tbl = new Float32Array(size * count); const step = Math.PI / size
    for (let pos = 0; pos < size; pos++) { const base = pos * count; for (let k = 0; k < count; k++) tbl[base + k] = Math.cos(step * pos * k) }
    if (cosTableCache.size < 32) cosTableCache.set(key, tbl)
  }
  return tbl
}
function decode83(str: string, from: number, to: number): number {
  let value = 0
  for (let i = from; i < to; i++) {
    const code = str.charCodeAt(i), digit = code < 128 ? BASE83_LUT[code] : -1
    if (digit < 0) throw new Error(`BlurHash 含非法字符: ${str[i]}`)
    value = value * 83 + digit
  }
  return value
}
const linearToSrgb = (v: number) => v <= 0 ? 0 : v >= 1 ? 255 : LINEAR_TO_SRGB[(v * LINEAR_LUT_MAX + 0.5) | 0]
const signPow2 = (v: number) => v < 0 ? -(v * v) : v * v

export function isValidBlurHash(hash: string): boolean {
  if (hash.length < 6) return false
  const c0 = hash.charCodeAt(0), sizeFlag = c0 < 128 ? BASE83_LUT[c0] : -1
  if (sizeFlag < 0) return false
  const numY = ((sizeFlag / 9) | 0) + 1, numX = (sizeFlag % 9) + 1
  if (hash.length !== 4 + 2 * numX * numY) return false
  for (let i = 1; i < hash.length; i++) { const c = hash.charCodeAt(i); if (c >= 128 || BASE83_LUT[c] < 0) return false }
  return true
}

export function decodeBlurHash(hash: string, width = 32, height = 32, punch = 1): Uint8ClampedArray {
  if (!isValidBlurHash(hash)) throw new Error('BlurHash 长度或字符集非法')
  if (width <= 0 || height <= 0) throw new Error('解码尺寸必须为正数')
  const sizeFlag = decode83(hash, 0, 1), numY = ((sizeFlag / 9) | 0) + 1, numX = (sizeFlag % 9) + 1
  const maxValue = ((decode83(hash, 1, 2) + 1) / 166) * punch, count = numX * numY
  const cr = new Float32Array(count), cg = new Float32Array(count), cb = new Float32Array(count)
  const dc = decode83(hash, 2, 6)
  cr[0] = SRGB_TO_LINEAR[dc >> 16]; cg[0] = SRGB_TO_LINEAR[(dc >> 8) & 255]; cb[0] = SRGB_TO_LINEAR[dc & 255]
  for (let i = 1; i < count; i++) {
    const v = decode83(hash, 4 + i * 2, 6 + i * 2)
    cr[i] = signPow2(((v / 361) | 0) / 9 - 1) * maxValue; cg[i] = signPow2((((v / 19) | 0) % 19) / 9 - 1) * maxValue; cb[i] = signPow2((v % 19) / 9 - 1) * maxValue
  }
  const cosX = getCosTable(width, numX), cosY = getCosTable(height, numY)
  const rowR = new Float32Array(numX), rowG = new Float32Array(numX), rowB = new Float32Array(numX)
  const pixels = new Uint8ClampedArray(width * height * 4)
  for (let y = 0; y < height; y++) {
    const yBase = y * numY
    for (let i = 0; i < numX; i++) {
      let rr = 0, rg = 0, rb = 0
      for (let j = 0; j < numY; j++) { const cy = cosY[yBase + j], ci = i + j * numX; rr += cr[ci] * cy; rg += cg[ci] * cy; rb += cb[ci] * cy }
      rowR[i] = rr; rowG[i] = rg; rowB[i] = rb
    }
    const rowOff = y * width * 4
    for (let x = 0; x < width; x++) {
      const xBase = x * numX; let r = 0, g = 0, b = 0
      for (let i = 0; i < numX; i++) { const cx = cosX[xBase + i]; r += rowR[i] * cx; g += rowG[i] * cx; b += rowB[i] * cx }
      const idx = rowOff + x * 4
      pixels[idx] = linearToSrgb(r); pixels[idx + 1] = linearToSrgb(g); pixels[idx + 2] = linearToSrgb(b); pixels[idx + 3] = 255
    }
  }
  return pixels
}

export class LruCache<V> {
  private map = new Map<string, V>()
  private readonly capacity: number
  constructor(capacity: number) { if (!Number.isInteger(capacity) || capacity <= 0) throw new Error('LRU 容量必须为正整数'); this.capacity = capacity }
  get size(): number { return this.map.size }
  get(key: string): V | undefined {
    if (!this.map.has(key)) return undefined
    const v = this.map.get(key) as V; this.map.delete(key); this.map.set(key, v); return v
  }
  set(key: string, value: V): void {
    if (this.map.has(key)) this.map.delete(key)
    this.map.set(key, value)
    while (this.map.size > this.capacity) this.map.delete(this.map.keys().next().value as string)
  }
  clear(): void { this.map.clear() }
}

export const BLURHASH_CACHE_CAPACITY = 256
const dataUrlCache = new LruCache<string>(BLURHASH_CACHE_CAPACITY), pixelsCache = new LruCache<Uint8ClampedArray>(BLURHASH_CACHE_CAPACITY)
let scratchCanvas: HTMLCanvasElement | null = null
let scratchCtx: CanvasRenderingContext2D | null = null
let scratchImageData: ImageData | null = null

export function decodeBlurHashCached(hash: string, width = 32, height = 32): Uint8ClampedArray {
  const key = `${hash}|${width}x${height}`, hit = pixelsCache.get(key)
  if (hit) return hit
  const pixels = decodeBlurHash(hash, width, height); pixelsCache.set(key, pixels); return pixels
}
export function blurHashToDataUrl(hash: string, width = 32, height = 32): string {
  const key = `${hash}|${width}x${height}`, hit = dataUrlCache.get(key)
  if (hit) return hit
  if (!scratchCanvas) {
    scratchCanvas = document.createElement('canvas')
    scratchCtx = scratchCanvas.getContext('2d')
  }
  if (!scratchCtx || !scratchCanvas) return ''
  if (scratchCanvas.width !== width || scratchCanvas.height !== height) {
    scratchCanvas.width = width
    scratchCanvas.height = height
    scratchImageData = null
  }
  // 直接解码写入复用 ImageData，避免在 pixelsCache 与 dataUrlCache 双份驻留像素内存
  const pixels = decodeBlurHash(hash, width, height)
  if (!scratchImageData || scratchImageData.width !== width || scratchImageData.height !== height) {
    scratchImageData = scratchCtx.createImageData(width, height)
  }
  scratchImageData.data.set(pixels)
  scratchCtx.putImageData(scratchImageData, 0, 0)
  const url = scratchCanvas.toDataURL('image/png')
  dataUrlCache.set(key, url)
  return url
}
export const getBlurHashCacheStats = () => ({ dataUrlCount: dataUrlCache.size, pixelsCount: pixelsCache.size, capacity: BLURHASH_CACHE_CAPACITY })
export const clearBlurHashCaches = (): void => { dataUrlCache.clear(); pixelsCache.clear(); scratchImageData = null }
