import type { DuplicatesFoundEvent, LineFilterEvent, OpenPluginPageEvent, PaceChangedEvent, PluginPageCloseEvent, PluginPageResizeEvent, ToastActionEvent } from '../types/ipc.ts'
import { createRefreshScheduler, type RefreshAction } from '../utils/refreshPolicy.ts'

export interface DesktopEventSource {
  onAssetryChanged(cb: (reason: string) => void): () => void; onOpenSettings(cb: (section: string) => void): () => void
  onSelectItem(cb: (id: string) => void): () => void; onNotice(cb: (msg: string) => void): () => void
  onOpenPluginPage(cb: (event: OpenPluginPageEvent) => void): () => void; onPluginPageClose(cb: (event: PluginPageCloseEvent) => void): () => void
  onPluginPageResize(cb: (event: PluginPageResizeEvent) => void): () => void; onLineFilter(cb: (event: LineFilterEvent) => void): () => void
  onPaceChanged(cb: (event: PaceChangedEvent) => void): () => void; onToastAction?(cb: (event: ToastActionEvent) => void): () => void
  onDuplicatesFound?(cb: (event: DuplicatesFoundEvent) => void): () => void
}
export interface DesktopEventsOptions {
  source: DesktopEventSource; onRefresh: (action: RefreshAction, reasons?: readonly string[]) => void
  onOpenSettings: (section: string) => void; onSelectItem: (id: string) => void; onNotice: (msg: string) => void
  onOpenPluginPage: (event: OpenPluginPageEvent) => void; onPluginPageClose: (event: PluginPageCloseEvent) => void
  onPluginPageResize: (event: PluginPageResizeEvent) => void; onLineFilter: (event: LineFilterEvent) => void
  onPaceChanged: (event: PaceChangedEvent) => void; onToastAction?: (event: ToastActionEvent) => void
  onDuplicatesFound?: (event: DuplicatesFoundEvent) => void
  now?: () => number; setTimeoutFn?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>; clearTimeoutFn?: (id: ReturnType<typeof setTimeout>) => void
}

export function useDesktopEvents(options: DesktopEventsOptions) {
  let writeDepth = 0, unsubs: Array<() => void> = []
  const refreshScheduler = createRefreshScheduler({
    now: options.now ?? (() => performance.now()),
    setTimer: options.setTimeoutFn ? (fn, ms) => options.setTimeoutFn!(fn, ms) as unknown as number : undefined,
    clearTimer: options.clearTimeoutFn ? (id) => options.clearTimeoutFn!(id as unknown as ReturnType<typeof setTimeout>) : undefined,
    onRefresh: (action, reasons) => { if (writeDepth <= 0) options.onRefresh(action, reasons) },
  })
  async function localWrite<T>(op: () => Promise<T>): Promise<T> { writeDepth++; try { return await op() } finally { writeDepth--; refreshScheduler.cancel() } }
  const dispose = () => { refreshScheduler.cancel(); for (const fn of unsubs) fn(); unsubs = [] }
  function subscribe() {
    dispose(); const s = options.source
    unsubs = [
      s.onAssetryChanged((r) => { if (writeDepth > 0) refreshScheduler.cancel(); else refreshScheduler.notify(r) }),
      s.onOpenSettings(options.onOpenSettings), s.onSelectItem(options.onSelectItem), s.onNotice(options.onNotice),
      s.onOpenPluginPage(options.onOpenPluginPage), s.onPluginPageClose(options.onPluginPageClose), s.onPluginPageResize(options.onPluginPageResize),
      s.onLineFilter(options.onLineFilter), s.onPaceChanged(options.onPaceChanged),
      ...(s.onToastAction && options.onToastAction ? [s.onToastAction(options.onToastAction)] : []),
      ...(s.onDuplicatesFound && options.onDuplicatesFound ? [s.onDuplicatesFound(options.onDuplicatesFound)] : []),
    ]
  }
  return { refreshScheduler, localWrite, subscribe, dispose }
}
