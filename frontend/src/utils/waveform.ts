const peaksCache = new Map<string, Promise<number[]>>(), MAX_CACHE = 24

export function peaksFromSamples(samples: Float32Array, bars: number): number[] {
  const count = Math.max(1, Math.floor(bars))
  if (!samples.length) return []
  const per = Math.max(1, Math.floor(samples.length / count)), peaks: number[] = []
  let maxPeak = 0
  for (let i = 0; i < count; i++) {
    const start = i * per; if (start >= samples.length) break
    let peak = 0
    for (let j = start, end = Math.min(samples.length, start + per); j < end; j++) { const v = Math.abs(samples[j]); if (v > peak) peak = v }
    peaks.push(peak); if (peak > maxPeak) maxPeak = peak
  }
  return maxPeak <= 0 ? peaks.map(() => 0.08) : peaks.map((p) => Math.max(0.08, p / maxPeak))
}
export function decodeAudioPeaks(url: string, bars = 48): Promise<number[]> {
  if (!url) return Promise.resolve([])
  const cached = peaksCache.get(url); if (cached) return cached
  const promise = (async () => {
    try {
      const resp = await fetch(url); if (!resp.ok) return []
      const Ctor = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext
      if (!Ctor) return []
      const ctx = new Ctor()
      try { return peaksFromSamples((await ctx.decodeAudioData(await resp.arrayBuffer())).getChannelData(0), bars) }
      finally { void ctx.close().catch(() => {}) }
    } catch { return [] }
  })()
  peaksCache.set(url, promise)
  if (peaksCache.size > MAX_CACHE) { const oldest = peaksCache.keys().next().value; if (oldest !== undefined && oldest !== url) peaksCache.delete(oldest) }
  return promise
}
export const clearAudioPeaksCache = (): void => { peaksCache.clear() }
