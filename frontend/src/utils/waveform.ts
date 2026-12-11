// 音频卡面波形（020）：按需解码真实音频数据生成峰值条，禁止伪造数据。
// 解码只在悬停/选中时触发，结果按媒体地址缓存；失败返回空数组由调用方回落占位。

const peaksCache = new Map<string, Promise<number[]>>()
const MAX_CACHE = 24

/** 从音频字节算 n 个峰值桶（每桶取最大绝对样本，归一化到 0.08–1）。 */
export function peaksFromSamples(samples: Float32Array, bars: number): number[] {
  const count = Math.max(1, Math.floor(bars))
  if (!samples.length) return []
  const per = Math.max(1, Math.floor(samples.length / count))
  const peaks: number[] = []
  let maxPeak = 0
  for (let i = 0; i < count; i++) {
    const start = i * per
    if (start >= samples.length) break
    const end = Math.min(samples.length, start + per)
    let peak = 0
    for (let j = start; j < end; j++) {
      const v = Math.abs(samples[j])
      if (v > peak) peak = v
    }
    peaks.push(peak)
    if (peak > maxPeak) maxPeak = peak
  }
  if (maxPeak <= 0) return peaks.map(() => 0.08)
  return peaks.map((p) => Math.max(0.08, p / maxPeak))
}

/** 解码音频 URL 的峰值（真实数据）；同 URL 并发合并、缓存有界，失败为空数组。 */
export function decodeAudioPeaks(url: string, bars = 48): Promise<number[]> {
  if (!url) return Promise.resolve([])
  const cached = peaksCache.get(url)
  if (cached) return cached
  const promise = (async () => {
    try {
      const response = await fetch(url)
      if (!response.ok) return []
      const bytes = await response.arrayBuffer()
      const Ctor = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
      if (!Ctor) return []
      const ctx = new Ctor()
      try {
        const buffer = await ctx.decodeAudioData(bytes)
        return peaksFromSamples(buffer.getChannelData(0), bars)
      } finally {
        void ctx.close().catch(() => {})
      }
    } catch {
      return []
    }
  })()
  peaksCache.set(url, promise)
  if (peaksCache.size > MAX_CACHE) {
    const oldest = peaksCache.keys().next().value
    if (oldest !== undefined && oldest !== url) peaksCache.delete(oldest)
  }
  return promise
}

/** 测试与显式失效用：清空波形缓存。 */
export function clearAudioPeaksCache(): void {
  peaksCache.clear()
}
