// BlurHash 零依赖纯 TS 解码器（单遍解析 + 复用缓冲区 + Uint32 RGBA 写入 + cosTableCache + LUT + 有界 LRU）。
const BASE83 = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~'
const BASE83_LUT = new Int8Array(128).fill(-1)
for (let i = 0; i < BASE83.length; i++) BASE83_LUT[BASE83.charCodeAt(i)] = i

const SRGB_TO_LINEAR = new Float32Array(256)
for (let i = 0; i < 256; i++) { const v = i / 255; SRGB_TO_LINEAR[i] = v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4) }

const LINEAR_LUT_MAX = 4095, LINEAR_TO_SRGB = new Uint8Array(LINEAR_LUT_MAX + 1)
for (let i = 0; i <= LINEAR_LUT_MAX; i++) { const v = i / LINEAR_LUT_MAX; LINEAR_TO_SRGB[i] = Math.round(v <= 0.0031308 ? v * 12.92 * 255 : (1.055 * Math.pow(v, 1 / 2.4) - 0.055) * 255) }

const SIGN_POW2_19 = new Float32Array(19)
for (let i = 0; i < 19; i++) { const v = i / 9 - 1; SIGN_POW2_19[i] = v < 0 ? -(v * v) : v * v }

const IS_LITTLE_ENDIAN = new Uint8Array(new Uint32Array([1]).buffer)[0] === 1
const cosTableCache = new Map<string, Float32Array>()
function getCosTable(size: number, count: number): Float32Array {
  const key = size + ':' + count; let tbl = cosTableCache.get(key)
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
    if (digit < 0) throw new Error('BlurHash 含非法字符: ' + str[i])
    value = value * 83 + digit
  }
  return value
}

export function isValidBlurHash(hash: string): boolean {
  if (hash.length < 6) return false
  const c0 = hash.charCodeAt(0), sizeFlag = c0 < 128 ? BASE83_LUT[c0] : -1
  if (sizeFlag < 0) return false
  const numY = ((sizeFlag / 9) | 0) + 1, numX = (sizeFlag % 9) + 1
  if (hash.length !== 4 + 2 * numX * numY) return false
  for (let i = 1; i < hash.length; i++) { const c = hash.charCodeAt(i); if (c >= 128 || BASE83_LUT[c] < 0) return false }
  return true
}

const scratchCr = new Float32Array(81), scratchCg = new Float32Array(81), scratchCb = new Float32Array(81)
const scratchRowR = new Float32Array(9), scratchRowG = new Float32Array(9), scratchRowB = new Float32Array(9)

export function decodeBlurHash(hash: string, width = 32, height = 32, punch = 1): Uint8ClampedArray {
  if (hash.length < 6) throw new Error('BlurHash 长度或字符集非法')
  if (width <= 0 || height <= 0) throw new Error('解码尺寸必须为正数')
  const sizeFlag = decode83(hash, 0, 1), numY = ((sizeFlag / 9) | 0) + 1, numX = (sizeFlag % 9) + 1, count = numX * numY
  if (hash.length !== 4 + 2 * count) throw new Error('BlurHash 长度或字符集非法')
  const maxValue = ((decode83(hash, 1, 2) + 1) / 166) * punch, dc = decode83(hash, 2, 6)
  scratchCr[0] = SRGB_TO_LINEAR[dc >> 16]; scratchCg[0] = SRGB_TO_LINEAR[(dc >> 8) & 255]; scratchCb[0] = SRGB_TO_LINEAR[dc & 255]
  for (let i = 1; i < count; i++) {
    const v = decode83(hash, 4 + i * 2, 6 + i * 2)
    scratchCr[i] = SIGN_POW2_19[(v / 361) | 0] * maxValue
    scratchCg[i] = SIGN_POW2_19[((v / 19) | 0) % 19] * maxValue
    scratchCb[i] = SIGN_POW2_19[v % 19] * maxValue
  }
  const cosX = getCosTable(width, numX), cosY = getCosTable(height, numY)
  const pixels = new Uint8ClampedArray(width * height * 4)
  const pixels32 = IS_LITTLE_ENDIAN ? new Uint32Array(pixels.buffer) : null
  const lut = LINEAR_TO_SRGB, lutMax = LINEAR_LUT_MAX
  for (let y = 0; y < height; y++) {
    const yBase = y * numY
    for (let i = 0; i < numX; i++) {
      let rr = 0, rg = 0, rb = 0
      for (let j = 0; j < numY; j++) { const cy = cosY[yBase + j], ci = i + j * numX; rr += scratchCr[ci] * cy; rg += scratchCg[ci] * cy; rb += scratchCb[ci] * cy }
      scratchRowR[i] = rr; scratchRowG[i] = rg; scratchRowB[i] = rb
    }
    const rowOff = y * width
    if (pixels32 && numX === 4) {
      const r0 = scratchRowR[0], r1 = scratchRowR[1], r2 = scratchRowR[2], r3 = scratchRowR[3]
      const g0 = scratchRowG[0], g1 = scratchRowG[1], g2 = scratchRowG[2], g3 = scratchRowG[3]
      const b0 = scratchRowB[0], b1 = scratchRowB[1], b2 = scratchRowB[2], b3 = scratchRowB[3]
      for (let x = 0; x < width; x++) {
        const xb = x << 2, c1 = cosX[xb + 1], c2 = cosX[xb + 2], c3 = cosX[xb + 3]
        const rv = r0 + r1 * c1 + r2 * c2 + r3 * c3, gv = g0 + g1 * c1 + g2 * c2 + g3 * c3, bv = b0 + b1 * c1 + b2 * c2 + b3 * c3
        const r = rv <= 0 ? 0 : rv >= 1 ? 255 : lut[(rv * lutMax + 0.5) | 0]
        const g = gv <= 0 ? 0 : gv >= 1 ? 255 : lut[(gv * lutMax + 0.5) | 0]
        const b = bv <= 0 ? 0 : bv >= 1 ? 255 : lut[(bv * lutMax + 0.5) | 0]
        pixels32[rowOff + x] = 0xff000000 | (b << 16) | (g << 8) | r
      }
    } else {
      for (let x = 0; x < width; x++) {
        let rv = 0, gv = 0, bv = 0; const xBase = x * numX
        for (let i = 0; i < numX; i++) { const cx = cosX[xBase + i]; rv += scratchRowR[i] * cx; gv += scratchRowG[i] * cx; bv += scratchRowB[i] * cx }
        const r = rv <= 0 ? 0 : rv >= 1 ? 255 : lut[(rv * lutMax + 0.5) | 0]
        const g = gv <= 0 ? 0 : gv >= 1 ? 255 : lut[(gv * lutMax + 0.5) | 0]
        const b = bv <= 0 ? 0 : bv >= 1 ? 255 : lut[(bv * lutMax + 0.5) | 0]
        if (pixels32) pixels32[rowOff + x] = 0xff000000 | (b << 16) | (g << 8) | r
        else { const o = (rowOff + x) << 2; pixels[o] = r; pixels[o + 1] = g; pixels[o + 2] = b; pixels[o + 3] = 255 }
      }
    }
  }
  return pixels
}

export class LruCache<V> {
  private readonly map = new Map<string, V>()
  readonly capacity: number
  constructor(capacity: number) { if (!Number.isInteger(capacity) || capacity <= 0) throw new Error('LRU 容量必须为正整数'); this.capacity = capacity }
  get size(): number { return this.map.size }
  has(key: string): boolean { return this.map.has(key) }
  get(key: string): V | undefined {
    const val = this.map.get(key)
    if (val === undefined) return undefined
    this.map.delete(key); this.map.set(key, val); return val
  }
  set(key: string, value: V): void {
    if (this.map.has(key)) this.map.delete(key)
    else if (this.map.size >= this.capacity) { const oldest = this.map.keys().next().value; if (oldest !== undefined) this.map.delete(oldest) }
    this.map.set(key, value)
  }
  clear(): void { this.map.clear() }
}

export const BLURHASH_CACHE_CAPACITY = 256
const dataUrlCache = new LruCache<string>(BLURHASH_CACHE_CAPACITY), pixelsCache = new LruCache<Uint8ClampedArray>(BLURHASH_CACHE_CAPACITY)
let scratchCanvas: HTMLCanvasElement | null = null, scratchCtx: CanvasRenderingContext2D | null = null, scratchImageData: ImageData | null = null

export function decodeBlurHashCached(hash: string, width = 32, height = 32): Uint8ClampedArray {
  const key = hash + '|' + width + 'x' + height, hit = pixelsCache.get(key)
  if (hit) return hit
  const pixels = decodeBlurHash(hash, width, height); pixelsCache.set(key, pixels); return pixels
}
export function blurHashToDataUrl(hash: string, width = 32, height = 32): string {
  const key = hash + '|' + width + 'x' + height, hit = dataUrlCache.get(key)
  if (hit) return hit
  if (!scratchCanvas) { scratchCanvas = document.createElement('canvas'); scratchCtx = scratchCanvas.getContext('2d') }
  if (!scratchCtx || !scratchCanvas) return ''
  if (scratchCanvas.width !== width || scratchCanvas.height !== height) { scratchCanvas.width = width; scratchCanvas.height = height; scratchImageData = null }
  const pixels = decodeBlurHash(hash, width, height)
  if (!scratchImageData || scratchImageData.width !== width || scratchImageData.height !== height) scratchImageData = scratchCtx.createImageData(width, height)
  scratchImageData.data.set(pixels); scratchCtx.putImageData(scratchImageData, 0, 0)
  const url = scratchCanvas.toDataURL('image/png')
  dataUrlCache.set(key, url)
  return url
}
export const getBlurHashCacheStats = () => ({ dataUrlCount: dataUrlCache.size, pixelsCount: pixelsCache.size, capacity: BLURHASH_CACHE_CAPACITY })
export const clearBlurHashCaches = (): void => { dataUrlCache.clear(); pixelsCache.clear(); scratchImageData = null }
