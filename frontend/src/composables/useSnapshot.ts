import { ref, shallowRef, watch } from 'vue'
import { assetryClient, isDesktopConnected } from '../api/client'
import type { AssetVersionContentDTO } from '../types/ipc'

// 零表示展示版，未选中时不读取。切换或重试时立即撤下旧内容。
export function useSnapshot(itemId: () => string, version: () => number | undefined, refresh: () => number | undefined) {
  const snapshot = shallowRef<AssetVersionContentDTO>(), error = ref(''), retryKey = ref(0)
  watch([itemId, version, refresh, retryKey], async ([id, num], _, cleanup) => {
    snapshot.value = undefined
    error.value = ''
    if (num === undefined || !id || !isDesktopConnected()) return
    let current = true
    cleanup(() => { current = false })
    try {
      const result = await assetryClient.readAssetVersionContent({ itemId: id, versionNum: num })
      if (current) snapshot.value = result
    } catch (e) {
      if (current) error.value = e instanceof Error ? e.message : '无法读取快照'
    }
  }, { immediate: true })
  return { snapshot, error, retry: () => { retryKey.value++ } }
}
