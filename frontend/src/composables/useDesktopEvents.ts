// 022 从 App.vue 抽离的桌面事件订阅与后台刷新节流 Composable：
// 统一管理 refreshPolicy 后台节流/滚动退让、localWrite 写入期回声抑制及全量事件解绑。

import type {
  LineFilterEvent, OpenPluginPageEvent, PaceChangedEvent, PluginPageCloseEvent, PluginPageResizeEvent,
} from '../types/ipc.ts'
import { createRefreshScheduler, type RefreshAction } from '../utils/refreshPolicy.ts'

export interface DesktopEventSource {
  onAssetryChanged(cb: (reason: string) => void): () => void
  onOpenSettings(cb: (section: string) => void): () => void
  onSelectItem(cb: (id: string) => void): () => void
  onNotice(cb: (msg: string) => void): () => void
  onOpenPluginPage(cb: (event: OpenPluginPageEvent) => void): () => void
  onPluginPageClose(cb: (event: PluginPageCloseEvent) => void): () => void
  onPluginPageResize(cb: (event: PluginPageResizeEvent) => void): () => void
  onLineFilter(cb: (event: LineFilterEvent) => void): () => void
  onPaceChanged(cb: (event: PaceChangedEvent) => void): () => void
}

export interface DesktopEventsOptions {
  source: DesktopEventSource
  onRefresh: (action: RefreshAction) => void
  onOpenSettings: (section: string) => void
  onSelectItem: (id: string) => void
  onNotice: (msg: string) => void
  onOpenPluginPage: (event: OpenPluginPageEvent) => void
  onPluginPageClose: (event: PluginPageCloseEvent) => void
  onPluginPageResize: (event: PluginPageResizeEvent) => void
  onLineFilter: (event: LineFilterEvent) => void
  onPaceChanged: (event: PaceChangedEvent) => void
  now?: () => number
  setTimeoutFn?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  clearTimeoutFn?: (id: ReturnType<typeof setTimeout>) => void
}

export function useDesktopEvents(options: DesktopEventsOptions) {
  let writeDepth = 0
  let unsubs: Array<() => void> = []

  const refreshScheduler = createRefreshScheduler({
    now: options.now ?? (() => performance.now()),
    setTimer: options.setTimeoutFn
      ? (fn, ms) => options.setTimeoutFn!(fn, ms)
      : undefined,
    clearTimer: options.clearTimeoutFn
      ? (id) => options.clearTimeoutFn!(id as ReturnType<typeof setTimeout>)
      : undefined,
    onRefresh: (action) => {
      if (writeDepth > 0) return
      options.onRefresh(action)
    },
  })

  async function localWrite<T>(operation: () => Promise<T>): Promise<T> {
    writeDepth++
    try {
      return await operation()
    } finally {
      writeDepth--
      // 各业务处理器在完成时刷新；通知只负责外部与异步变更。
      refreshScheduler.cancel()
    }
  }

  function subscribe() {
    dispose()
    unsubs = [
      options.source.onAssetryChanged((reason) => {
        if (writeDepth > 0) {
          refreshScheduler.cancel()
          return
        }
        refreshScheduler.notify(reason)
      }),
      options.source.onOpenSettings(options.onOpenSettings),
      options.source.onSelectItem(options.onSelectItem),
      options.source.onNotice(options.onNotice),
      options.source.onOpenPluginPage(options.onOpenPluginPage),
      options.source.onPluginPageClose(options.onPluginPageClose),
      options.source.onPluginPageResize(options.onPluginPageResize),
      options.source.onLineFilter(options.onLineFilter),
      options.source.onPaceChanged(options.onPaceChanged),
    ]
  }

  function dispose() {
    refreshScheduler.cancel()
    for (const fn of unsubs) fn()
    unsubs = []
  }

  return {
    refreshScheduler,
    localWrite,
    subscribe,
    dispose,
  }
}
