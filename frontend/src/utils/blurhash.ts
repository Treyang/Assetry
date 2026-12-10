// BlurHash 零依赖纯 TS 解码器（算法参考 woltapp/blurhash，MIT）：
// 32×32 占位图解码 + 有界 LRU 缓存；不依赖 DOM，node --test 可直接测纯函数。

const BASE83 = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~'

function decode83(str: string, from: number, to: number): number {
  let value = 0
  for (let i = from; i < to; i++) {
    const digit = BASE83.indexOf(str[i])
    if (digit < 0) throw new Error(`BlurHash 含非法字符: ${str[i]}`)
    value = value * 83 + digit
  }
  return value
}

function srgbToLinear(value: number): number {
  const v = value / 255
  return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)
}

function linearToSrgb(value: number): number {
  const v = Math.max(0, Math.min(1, value))
  return Math.round(v <= 0.0031308 ? v * 12.92 * 255 : (1.055 * Math.pow(v, 1 / 2.4) - 0.055) * 255)
}

function signPow(value: number, exp: number): number {
  return Math.sign(value) * Math.pow(Math.abs(value), exp)
}

/** BlurHash 字符串合法性校验（长度与字符集），供懒加载前快速过滤脏数据。 */
export function isValidBlurHash(hash: string): boolean {
  if (hash.length < 6) return false
  const sizeFlag = BASE83.indexOf(hash[0])
  if (sizeFlag < 0) return false
  const numY = Math.floor(sizeFlag / 9) + 1
  const numX = (sizeFlag % 9) + 1
  return hash.length === 4 + 2 * numX * numY && [...hash].every((ch) => BASE83.includes(ch))
}

/**
 * 解码为 RGBA Uint8ClampedArray（width×height×4）。
 * 默认 32×32：解码为 O(numComponents × width × height)，单卡亚毫秒级。
 */
export function decodeBlurHash(hash: string, width = 32, height = 32, punch = 1): Uint8ClampedArray {
  if (!isValidBlurHash(hash)) throw new Error('BlurHash 长度或字符集非法')
  if (width <= 0 || height <= 0) throw new Error('解码尺寸必须为正数')
  const sizeFlag = decode83(hash, 0, 1)
  const numY = Math.floor(sizeFlag / 9) + 1
  const numX = (sizeFlag % 9) + 1
  const quantMax = decode83(hash, 1, 2)
  const maxValue = (quantMax + 1) / 166
  const colors: number[][] = new Array(numX * numY)
  for (let i = 0; i < colors.length; i++) {
    if (i === 0) {
      const value = decode83(hash, 2, 6)
      colors[i] = [srgbToLinear(value >> 16), srgbToLinear((value >> 8) & 255), srgbToLinear(value & 255)]
    } else {
      const value = decode83(hash, 4 + i * 2, 6 + i * 2)
      colors[i] = [
        signPow(Math.floor(value / (19 * 19)) / 9 - 1, 2) * maxValue * punch,
        signPow((Math.floor(value / 19) % 19) / 9 - 1, 2) * maxValue * punch,
        signPow((value % 19) / 9 - 1, 2) * maxValue * punch,
      ]
    }
  }
  const pixels = new Uint8ClampedArray(width * height * 4)
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      let r = 0, g = 0, b = 0
      for (let j = 0; j < numY; j++) {
        for (let i = 0; i < numX; i++) {
          const basis = Math.cos((Math.PI * x * i) / width) * Math.cos((Math.PI * y * j) / height)
          const color = colors[i + j * numX]
          r += color[0] * basis
          g += color[1] * basis
          b += color[2] * basis
        }
      }
      const idx = (y * width + x) * 4
      pixels[idx] = linearToSrgb(r)
      pixels[idx + 1] = linearToSrgb(g)
      pixels[idx + 2] = linearToSrgb(b)
      pixels[idx + 3] = 255
    }
  }
  return pixels
}

/** 有界 LRU：超过容量丢最久未访问条目（Map 迭代序即插入序，get 时重插提升为最新）。 */
export class LruCache<V> {
  private map = new Map<string, V>()
  private readonly capacity: number
  constructor(capacity: number) {
    if (!Number.isInteger(capacity) || capacity <= 0) throw new Error('LRU 容量必须为正整数')
    this.capacity = capacity
  }
  get size(): number { return this.map.size }
  get(key: string): V | undefined {
    if (!this.map.has(key)) return undefined
    const value = this.map.get(key) as V
    this.map.delete(key)
    this.map.set(key, value)
    return value
  }
  set(key: string, value: V): void {
    if (this.map.has(key)) this.map.delete(key)
    this.map.set(key, value)
    while (this.map.size > this.capacity) {
      const oldest = this.map.keys().next().value as string
      this.map.delete(oldest)
    }
  }
  clear(): void { this.map.clear() }
}

const dataUrlCache = new LruCache<string>(256)
const pixelsCache = new LruCache<Uint8ClampedArray>(256)

/** 带 LRU 的像素解码（同 hash 多次访问只算一次）。 */
export function decodeBlurHashCached(hash: string, width = 32, height = 32): Uint8ClampedArray {
  const key = `${hash}|${width}x${height}`
  const hit = pixelsCache.get(key)
  if (hit) return hit
  const pixels = decodeBlurHash(hash, width, height)
  pixelsCache.set(key, pixels)
  return pixels
}

/** 仅浏览器可用：解码为 dataURL（PNG），供 <img> 占位层直接使用。 */
export function blurHashToDataUrl(hash: string, width = 32, height = 32): string {
  const key = `${hash}|${width}x${height}`
  const hit = dataUrlCache.get(key)
  if (hit) return hit
  const pixels = decodeBlurHashCached(hash, width, height)
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext('2d')
  if (!ctx) return ''
  const imageData = new ImageData(new Uint8ClampedArray(pixels), width, height)
  ctx.putImageData(imageData, 0, 0)
  const url = canvas.toDataURL('image/png')
  dataUrlCache.set(key, url)
  return url
}

/** 测试用：清空缓存（生产路径无需调用）。 */
export function clearBlurHashCaches(): void {
  dataUrlCache.clear()
  pixelsCache.clear()
}
