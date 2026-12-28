<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { assetryClient, isDesktopConnected } from '../api/client'
import type { AssetVersionDTO, ItemDetailDTO } from '../types/ipc'
import { formatDateTime } from '../utils/format'
import IconSvg from './IconSvg.vue'

const props = defineProps<{ item: ItemDetailDTO; isReadOnly: boolean }>()
const emit = defineEmits<{ toast: [message: string]; changed: [] }>()

const versions = ref<AssetVersionDTO[]>([])
const pinnedVersion = ref(0)
const latestVersion = ref(0)
const selectedNum = ref(0)
const previewText = ref('')
const loading = ref(false)
const busy = ref(false)
const commitOpen = ref(false)
const commitNote = ref('')
const commitDraft = ref('')

const displayedNum = computed(() => pinnedVersion.value > 0 ? pinnedVersion.value : latestVersion.value)
const activeVersion = computed(() => versions.value.find((v) => v.versionNum === selectedNum.value) ?? versions.value[versions.value.length - 1] ?? null)
const canEditText = computed(() => {
  const k = activeVersion.value?.contentKind || props.item.kind
  return k === 'text' || k === 'note' || k === 'code'
})

async function loadVersions(itemId: string) {
  if (!isDesktopConnected() || !itemId) { versions.value = []; pinnedVersion.value = 0; latestVersion.value = 0; selectedNum.value = 0; previewText.value = ''; return }
  loading.value = true
  try {
    const resp = await assetryClient.getAssetVersions(itemId)
    if (props.item.id !== itemId) return
    versions.value = resp.versions ?? []
    pinnedVersion.value = resp.pinnedVersion ?? 0
    latestVersion.value = resp.latestVersion ?? 0
    const nextSel = selectedNum.value && versions.value.some((v) => v.versionNum === selectedNum.value)
      ? selectedNum.value
      : (pinnedVersion.value > 0 ? pinnedVersion.value : latestVersion.value)
    selectedNum.value = nextSel
    if (nextSel > 0) await loadContent(itemId, nextSel)
    else previewText.value = ''
  } catch (e) {
    emit('toast', e instanceof Error ? e.message : '读取版本记录失败')
  } finally {
    loading.value = false
  }
}

async function loadContent(itemId: string, versionNum: number) {
  if (!isDesktopConnected() || versionNum <= 0) return
  try {
    const res = await assetryClient.readAssetVersionContent({ itemId, versionNum })
    if (props.item.id === itemId && selectedNum.value === versionNum) {
      previewText.value = res.text ?? ''
    }
  } catch {
    if (props.item.id === itemId && selectedNum.value === versionNum) previewText.value = ''
  }
}

watch(() => props.item.id, (id, prev) => {
  if (id !== prev) {
    selectedNum.value = 0
    commitOpen.value = false
    commitNote.value = ''
    commitDraft.value = ''
    previewText.value = ''
  }
  void loadVersions(id)
}, { immediate: true })

function selectVersion(num: number) {
  selectedNum.value = num
  void loadContent(props.item.id, num)
}

async function togglePin(num: number) {
  if (busy.value || props.isReadOnly) return
  busy.value = true
  try {
    await assetryClient.setAssetPinnedVersion({ itemId: props.item.id, versionNum: num })
    pinnedVersion.value = num
    emit('toast', num > 0 ? `展示已固定为 V${num}` : '已恢复跟随最新版本')
    emit('changed')
  } catch (e) {
    emit('toast', e instanceof Error ? e.message : '切换展示版本失败')
  } finally {
    busy.value = false
  }
}

function openCommit() {
  if (!commitOpen.value && canEditText.value) commitDraft.value = previewText.value
  commitOpen.value = !commitOpen.value
}

async function submitCommit() {
  if (busy.value || props.isReadOnly) return
  busy.value = true
  try {
    const v = await assetryClient.commitAssetVersion({
      itemId: props.item.id,
      content: canEditText.value ? commitDraft.value : undefined,
      note: commitNote.value.trim(),
    })
    commitOpen.value = false
    commitNote.value = ''
    selectedNum.value = v.versionNum
    emit('toast', pinnedVersion.value > 0 ? `已保存 V${v.versionNum}（当前展示仍固定 V${pinnedVersion.value}）` : `已保存新版本 V${v.versionNum}`)
    await loadVersions(props.item.id)
    emit('changed')
  } catch (e) {
    emit('toast', e instanceof Error ? e.message : '保存新版本失败')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="inspector-section version-section" aria-label="资产进化切片">
    <div class="field-label-row">
      <h3 class="section-title">版本切片</h3>
      <div class="version-head-actions">
        <span v-if="pinnedVersion > 0" class="pin-badge">固定 V{{ pinnedVersion }}</span>
        <button v-if="!isReadOnly" type="button" class="text-button" :disabled="busy" @click="openCommit">保存新版本</button>
      </div>
    </div>

    <div v-if="versions.length" class="version-strip scroller" role="tablist" aria-label="版本时间线">
      <button
        v-for="v in versions"
        :key="v.versionNum"
        type="button"
        role="tab"
        class="version-chip"
        :class="{ 'is-selected': activeVersion?.versionNum === v.versionNum, 'is-displayed': displayedNum === v.versionNum }"
        :aria-selected="activeVersion?.versionNum === v.versionNum"
        @click="selectVersion(v.versionNum)"
      >
        <strong>V{{ v.versionNum }}</strong>
        <span v-if="displayedNum === v.versionNum" class="chip-tag">展示中</span>
        <span v-else-if="v.versionNum === latestVersion" class="chip-tag is-latest">最新</span>
      </button>
    </div>
    <p v-else-if="loading" class="muted-hint">读取版本记录…</p>
    <p v-else class="muted-hint">暂无快照记录</p>

    <div v-if="activeVersion" class="version-detail">
      <div class="version-meta">
        <span>V{{ activeVersion.versionNum }} · {{ formatDateTime(activeVersion.createdAt) }}</span>
        <div v-if="!isReadOnly" class="version-pin-actions">
          <button v-if="pinnedVersion !== activeVersion.versionNum" type="button" class="text-button" :disabled="busy" @click="togglePin(activeVersion.versionNum)">固定此版</button>
          <button v-else type="button" class="text-button" :disabled="busy" @click="togglePin(0)">跟随最新</button>
        </div>
      </div>
      <p v-if="activeVersion.note" class="version-note">{{ activeVersion.note }}</p>
      <img v-if="activeVersion.contentKind === 'image' && activeVersion.mediaUrl" :src="activeVersion.mediaUrl" :alt="`V${activeVersion.versionNum} 图像快照`" class="version-img" decoding="async" />
      <pre v-else-if="previewText" class="version-text scroller">{{ previewText }}</pre>
    </div>

    <form v-if="commitOpen && !isReadOnly" class="commit-form" @submit.prevent="submitCommit">
      <textarea v-if="canEditText" v-model="commitDraft" rows="3" class="field-input field-textarea scroller" placeholder="输入这一版的文本内容…" aria-label="新版本内容" />
      <input v-model="commitNote" class="field-input" placeholder="一句话说明改进了什么（可选）" aria-label="改进说明" />
      <div class="commit-actions">
        <button type="button" class="btn btn-subtle" @click="commitOpen = false">取消</button>
        <button type="submit" class="btn btn-primary" :disabled="busy || (canEditText && !commitDraft.trim())">
          <IconSvg name="plus" :size="14" />保存 V{{ latestVersion + 1 }}
        </button>
      </div>
    </form>
  </section>
</template>

<style scoped>
.version-section { gap: 8px; }
.version-head-actions { display: flex; align-items: center; gap: 6px; }
.pin-badge { padding: 1px 6px; border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); font-weight: var(--ds-weight-medium); }
.version-strip { display: flex; gap: 6px; overflow-x: auto; padding: 2px 0 4px; }
.version-chip { flex: none; display: inline-flex; align-items: center; gap: 4px; min-height: 28px; padding: 0 8px; border-radius: var(--ds-radius-md); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); font-variant-numeric: tabular-nums; transition: border-color var(--ds-duration-fast); }
.version-chip.is-selected { border-color: var(--ds-accent); color: var(--ds-foreground-primary); }
.version-chip.is-displayed strong { color: var(--ds-accent-foreground); }
.chip-tag { font-size: 10px; padding: 0 4px; border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); }
.chip-tag.is-latest { background: var(--ds-surface-secondary); color: var(--ds-foreground-secondary); }
.version-detail { display: flex; flex-direction: column; gap: 6px; padding: 8px 10px; border-radius: var(--ds-radius-lg); background: var(--ds-background-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.version-meta { display: flex; align-items: center; justify-content: space-between; gap: 6px; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); font-variant-numeric: tabular-nums; }
.version-pin-actions { display: flex; gap: 6px; flex: none; }
.version-note { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); line-height: 1.5; }
.version-img { width: 100%; max-height: 140px; object-fit: contain; border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); }
.version-text { margin: 0; max-height: 120px; overflow: auto; font-size: var(--ds-text-micro); line-height: 1.55; white-space: pre-wrap; word-break: break-word; color: var(--ds-foreground-primary); }
.commit-form { display: flex; flex-direction: column; gap: 6px; }
.commit-actions { display: flex; justify-content: flex-end; gap: 6px; }
.commit-actions .btn { min-height: 28px; height: 28px; font-size: var(--ds-text-mini); padding: 0 10px; gap: 4px; }
.field-input { width: 100%; min-width: 0; height: 30px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); padding: 0 8px; font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); }
.field-textarea { height: auto; padding: 6px 8px; resize: none; line-height: 1.5; }
.text-button { color: var(--ds-accent-foreground); font-size: var(--ds-text-micro); padding: 2px 4px; }
.muted-hint { margin: 0; font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); }
</style>
