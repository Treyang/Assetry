// 卡面保存实际绘制的透明首帧，不为每张卡长期持有场景、纹理或 WebGL 上下文。
const frames = new Map<string,string>()
let bytes = 0
export function modelFrame(url:string) {
  return frames.get(url)
}
export function rememberFrame(url:string, frame:string) {
  bytes += frame.length - (frames.get(url)?.length ?? 0)
  frames.delete(url)
  frames.set(url, frame)
  while (bytes > 12<<20 || frames.size > 80) {
    const first = frames.keys().next().value!
    bytes -= frames.get(first)!.length
    frames.delete(first)
  }
}

// Blender 的离线转换与轻量格式分开排队，详情不排卡面队列。
const queues = [Promise.resolve(), Promise.resolve()]
export function queueModelCard(blend:boolean, signal:AbortSignal, draw:()=>Promise<void>) {
  const index = blend ? 1 : 0
  const result = queues[index].then(() => {
    if (!signal.aborted) return draw()
  })
  queues[index] = result.catch(() => undefined)
  return result
}
