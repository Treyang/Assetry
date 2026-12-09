<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { assetryClient, EMPTY_PREFERENCES, normalizeNotchLine, notchLineEntryEnabled, notchLineEntryStyle } from '../api/client'
import type {
  AIEnabledModel, AISettings, AIRuleTrialResult,
  BridgeStatusDTO, CaptureStatusDTO, ItemGroupDTO, MountDTO, NotchEntryDescriptorDTO, PluginInfoDTO, PreferencesDTO, TileSkin, TileSize,
} from '../types/ipc'
import { AVATAR_TONES, THEME_PRESETS, normalizePreset } from '../utils/theme'
import { useNativeDialog } from '../utils/dialog'
import { permissionLabel, pluginNeedsApproval } from '../utils/pluginSlot'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ open: boolean; initialSection?: string; mounts: MountDTO[]; hubDataDir: string; libraryReadOnly: boolean; groups: ItemGroupDTO[] }>()
const emit = defineEmits<{ close: []; toast: [message: string]; changed: []; 'preferences-saved': [preferences: PreferencesDTO] }>()
const { dialogRef, outsideDown, outsideUp } = useNativeDialog(() => props.open)
type Section = 'general' | 'appearance' | 'notch' | 'models' | 'plugins'
const section = ref<Section>('general')
const sections = [{ id: 'general', label: '通用', icon: 'settings' }, { id: 'appearance', label: '外观', icon: 'palette' }, { id: 'notch', label: '挂线', icon: 'sidebar' }, { id: 'plugins', label: '插件', icon: 'grid' }, { id: 'models', label: '模型与规则', icon: 'model' }] as const
/** 017 M3 挂线配置：尺寸档 / 皮肤 / 强调色预设（与后端 TileSize/TileSkin 白名单一致）。 */
const TILE_SIZE_OPTIONS: { value: TileSize; label: string }[] = [{ value: 'S', label: 'S · 32×32 图标' }, { value: 'M', label: 'M · 88×64 标准卡' }, { value: 'L', label: 'L · 168×72 宽卡' }]
const TILE_SKIN_OPTIONS: { value: TileSkin; label: string }[] = [{ value: 'minimal', label: '极简图标' }, { value: 'capsule', label: '胶囊徽章' }, { value: 'clip-tag', label: '衣夹纸签' }, { value: 'charcoal', label: '暖炭卡片' }]
const ACCENT_PRESETS = ['#E8B04B', '#C66142', '#4D7C5D', '#3B6FA0', '#7D527B', '#B86E1A']
const preferences = ref<PreferencesDTO>({ ...EMPTY_PREFERENCES })
const bridge = ref<BridgeStatusDTO>({ running: false, port: 0, pairedCount: 0 })
const busy = ref(false)
const savingPrefs = ref(false)
const ai = ref<AISettings>({ version: 2, providers: [], features: {}, rules: [] })
const aiWarning = ref('')
const aiProgress = ref({ running: false, done: 0, total: 0, failed: 0, lastError: '' })
const providerId = ref('')
const ruleId = ref('')
const modelSearch = ref('')
const customModelId = ref('')
const trialItemId = ref('')
const trialResult = ref<AIRuleTrialResult | null>(null)
const trialBusy = ref(false)
const confirmRemoveProvider = ref(false)
const confirmRemoveRule = ref(false)
/** 插件分区状态（017 M2-B）：列表、权限确认卡、卸载确认。 */
const plugins = ref<PluginInfoDTO[]>([])
const pluginsBusy = ref(false)
const approvalPlugin = ref<PluginInfoDTO | null>(null)
const uninstallTargetId = ref('')
const uninstallRemoveData = ref(false)
/** 017 M4 截屏接管状态卡（独立于偏好草稿，经窄 IPC 读写真实接管状态）。 */
const captureStatus = ref<CaptureStatusDTO>({ enabled: true, active: false, targetDir: '', conflictKind: '', hasBackupLock: false })
const captureBusy = ref(false)
const captureStateText = computed(() => {
  if (captureStatus.value.active) return '已接管'
  if (captureStatus.value.conflictKind === 'tendedero_running') return '检测到 Tendedero 运行中'
  if (captureStatus.value.conflictKind === 'custom_location') return '自定义位置待确认'
  return captureStatus.value.enabled ? '未接管' : '已停用'
})
const captureAutoTakeover = computed({
  get: () => preferences.value.capture?.autoTakeover ?? true,
  set: (value: boolean) => { ensureCapturePrefs().autoTakeover = value },
})
function ensureCapturePrefs() {
  if (!preferences.value.capture) preferences.value.capture = { autoTakeover: true, allowOverrideCustom: false }
  return preferences.value.capture
}
async function loadCaptureStatus() {
  try { captureStatus.value = await assetryClient.getCaptureStatus() } catch { /* 状态读取失败只影响卡片显示，不打扰当前编辑 */ }
}
function onCaptureToggle() {
  flushPrefs()
  window.setTimeout(() => void loadCaptureStatus(), 700)
}
async function takeoverNow(confirmCustom: boolean) {
  if (captureBusy.value) return
  captureBusy.value = true
  try {
    captureStatus.value = await assetryClient.setCaptureTakeover({ enabled: true, confirmCustomOverride: confirmCustom })
    ensureCapturePrefs().autoTakeover = true
    emit('toast', captureStatus.value.active ? '截屏已接管到 assetry，退出时将原样还原' : (captureStatus.value.conflictMessage || '未接管，请查看下方状态'))
    emit('changed')
  } catch (error) { emit('toast', error instanceof Error ? error.message : '截屏接管失败') }
  finally { captureBusy.value = false }
}
async function restoreCaptureNow() {
  if (captureBusy.value) return
  captureBusy.value = true
  try {
    captureStatus.value = await assetryClient.restoreScreencaptureNow()
    emit('toast', '已按比较规则还原系统截图位置（中途手动改过的位置已保留）')
    emit('changed')
  } catch (error) { emit('toast', error instanceof Error ? error.message : '还原系统截图位置失败') }
  finally { captureBusy.value = false }
}
const { dialogRef: approvalDialogRef, outsideDown: approvalOutsideDown, outsideUp: approvalOutsideUp } = useNativeDialog(() => approvalPlugin.value !== null)
const status = reactive<Record<string, string>>({})
let prefTimer = 0
let prefsDirty = false
let loadSeq = 0
const provider = computed(() => ai.value.providers.find((item) => item.id === providerId.value))
const rule = computed(() => ai.value.rules.find((item) => item.id === ruleId.value))
const initials = computed(() => preferences.value.initials || Array.from(preferences.value.displayName.trim())[0] || 'A')
const writableMounts = computed(() => props.mounts.filter((mount) => mount.state === 'online' && mount.capability === 'read_write' && mount.kind !== 'system_collections'))
const modelChoices = computed(() => provider.value?.models.ids.filter((id) => id.toLowerCase().includes(modelSearch.value.trim().toLowerCase())) ?? [])
function feature(id: string) {
  return ai.value.features[id] ?? { enabled: false, provider_id: '', model: '' }
}
function setFeature(id: string, patch: Partial<{ enabled: boolean; provider_id: string; model: string }>) {
  ai.value.features = { ...ai.value.features, [id]: { ...feature(id), ...patch } }
}
function modelOptions(providerID: string, current = '') {
  const found = ai.value.providers.find((item) => item.id === providerID)
  const ids = [...new Set([...(found?.enabled_models ?? []).map((model) => model.id), ...(found?.models.ids ?? []), current].filter(Boolean))]
  return ids
}
function schedulePrefs() {
  prefsDirty = true
  window.clearTimeout(prefTimer)
  prefTimer = window.setTimeout(() => void savePrefs(), 320)
}
async function savePrefs() {
  if (savingPrefs.value || !prefsDirty) return
  savingPrefs.value = true
  try {
    while (prefsDirty) {
      prefsDirty = false
      const saved = await assetryClient.savePreferences({ ...preferences.value })
      emit('preferences-saved', saved)
    }
    emit('toast', '偏好已保存')
  } catch (error) { status.preferences = error instanceof Error ? error.message : '偏好保存失败'; emit('toast', status.preferences) }
  finally { savingPrefs.value = false }
}
function flushPrefs() { window.clearTimeout(prefTimer); if (prefsDirty) void savePrefs() }
async function migrateHub() {
  if (busy.value || props.libraryReadOnly) return
  busy.value = true
  try { const path = await assetryClient.migrateHubDataDir(); if (path) { emit('toast', `数据目录已迁移到 ${path}`); emit('changed') } }
  catch (error) { emit('toast', error instanceof Error ? error.message : '迁移失败') }
  finally { busy.value = false }
}
async function exportData(kind: 'markdown' | 'json') {
  if (busy.value) return
  busy.value = true
  try { const result = kind === 'markdown' ? await assetryClient.exportCollectionsMarkdown() : await assetryClient.exportMetadataJSON(); if (!result.canceled) emit('toast', `已导出 ${result.itemCount} 项到 ${result.outputPath}`) }
  catch (error) { emit('toast', error instanceof Error ? error.message : '导出失败') }
  finally { busy.value = false }
}
async function revoke() {
  if (busy.value) return
  busy.value = true
  try { await assetryClient.revokeAllPairings(); bridge.value = await assetryClient.getBridgeStatus(); emit('toast', '已撤销全部扩展配对') }
  catch (error) { emit('toast', error instanceof Error ? error.message : '撤销配对失败') }
  finally { busy.value = false }
}
function newProvider() {
  const id = `p_${crypto.randomUUID().replaceAll('-', '').slice(0, 8)}`
  ai.value.providers.push({ id, name: '新提供方', kind: 'openai_compat', base_url: '', api_key: '', timeout_sec: 20, models: { fetched_at: 0, ids: [], base_url: '' }, enabled_models: [] })
  providerId.value = id; confirmRemoveProvider.value = false
}
function removeProvider() {
  if (!provider.value) return
  const id = provider.value.id
  ai.value.providers = ai.value.providers.filter((item) => item.id !== id)
  for (const [key, value] of Object.entries(ai.value.features)) if (value.provider_id === id) setFeature(key, { provider_id: '', model: '' })
  for (const item of ai.value.rules) if (item.provider_id === id) { item.provider_id = ''; item.model = '' }
  providerId.value = ai.value.providers[0]?.id ?? ''; confirmRemoveProvider.value = false
}
function enabledModel(modelId: string): AIEnabledModel {
  return provider.value?.enabled_models?.find((model) => model.id === modelId) ?? { id: modelId, context_window: 32000, max_output_tokens: 1024, reasoning_effort: '', supports_vision: false }
}
function isEnabled(id: string) { return provider.value?.enabled_models?.some((model) => model.id === id) ?? false }
function toggleModel(id: string) {
  if (!provider.value) return
  const models = provider.value.enabled_models ?? []
  provider.value.enabled_models = isEnabled(id) ? models.filter((model) => model.id !== id) : [...models, enabledModel(id)]
}
function updateModel(id: string, patch: Partial<AIEnabledModel>) {
  if (!provider.value) return
  provider.value.enabled_models = (provider.value.enabled_models ?? []).map((model) => model.id === id ? { ...model, ...patch } : model)
}
async function testProvider() {
  if (!provider.value || busy.value) return
  busy.value = true; status.provider = ''
  try { status.provider = await assetryClient.testAIProvider(provider.value, provider.value.enabled_models?.[0]?.id ?? provider.value.models.ids[0] ?? '') }
  catch (error) { status.provider = error instanceof Error ? error.message : '测试失败' }
  finally { busy.value = false }
}
async function fetchModels() {
  if (!provider.value || busy.value) return
  busy.value = true; status.provider = ''
  try { const ids = await assetryClient.fetchAIModels(provider.value); provider.value.models = { fetched_at: Date.now(), ids, base_url: provider.value.base_url }; status.provider = `已获取 ${ids.length} 个模型，勾选后启用。` }
  catch (error) { status.provider = error instanceof Error ? error.message : '拉取模型失败' }
  finally { busy.value = false }
}
function addCustomModel() { if (customModelId.value.trim() && provider.value) { toggleModel(customModelId.value.trim()); customModelId.value = '' } }
function newRule() {
  const id = `r_${crypto.randomUUID().replaceAll('-', '').slice(0, 8)}`
  ai.value.rules.push({ id, name: `自定义规则 ${ai.value.rules.length + 1}`, kind: 'custom', enabled: false, provider_id: providerId.value, model: '', scope: { library_root: '', area: 'all', platforms: [], kinds: [], tags: [] }, prompt: '请根据条目内容提炼关键结论与可执行要点。', output: { target: 'meta', format: 'bullets', max_chars: 600 }, updated_at: Date.now() })
  ruleId.value = id; trialResult.value = null; confirmRemoveRule.value = false
}
function removeRule() { if (rule.value?.kind !== 'custom') return; ai.value.rules = ai.value.rules.filter((item) => item.id !== ruleId.value); ruleId.value = ai.value.rules[0]?.id ?? ''; confirmRemoveRule.value = false }
function listValue(value: string) { return value.split(/[,，\s]+/).map((item) => item.trim()).filter(Boolean) }
async function saveAI() {
  if (busy.value) return
  busy.value = true; status.ai = ''
  try { await assetryClient.saveAISettings(ai.value); status.ai = '模型与规则已保存'; emit('toast', status.ai); emit('changed') }
  catch (error) { status.ai = error instanceof Error ? error.message : 'AI 设置保存失败'; emit('toast', status.ai) }
  finally { busy.value = false }
}
async function runTrial() {
  if (!rule.value || !trialItemId.value || trialBusy.value) return
  trialBusy.value = true; trialResult.value = null; status.trial = '正在抓取内容并试跑，当前不会写入库。'
  try { trialResult.value = await assetryClient.runAIRuleTrial(rule.value, trialItemId.value); status.trial = '试跑完成。确认预览后才能写入。' }
  catch (error) { status.trial = error instanceof Error ? error.message : '试跑失败' }
  finally { trialBusy.value = false }
}
async function applyTrial() {
  if (!trialResult.value || trialBusy.value) return
  trialBusy.value = true
  try { await assetryClient.applyAIRuleTrial(trialResult.value); status.trial = '试跑产出已写入'; trialResult.value = null; emit('changed'); emit('toast', 'AI 规则产出已写入') }
  catch (error) { status.trial = error instanceof Error ? error.message : '写入失败' }
  finally { trialBusy.value = false }
}
async function backfill() {
  if (props.libraryReadOnly || busy.value) return
  busy.value = true
  try { const result = await assetryClient.startAISummaryBackfill(); aiProgress.value = { ...aiProgress.value, running: true, total: result.affected }; status.ai = result.message || '已加入摘要队列' }
  catch (error) { status.ai = error instanceof Error ? error.message : '补生成启动失败' }
  finally { busy.value = false }
}
function replacePlugin(next: PluginInfoDTO) {
  const index = plugins.value.findIndex((item) => item.id === next.id)
  if (index >= 0) plugins.value.splice(index, 1, next)
  else plugins.value = [...plugins.value, next]
}
async function rescanPlugins() {
  if (pluginsBusy.value) return
  pluginsBusy.value = true
  try {
    plugins.value = await assetryClient.rescanPlugins()
    status.plugins = `已扫描，发现 ${plugins.value.length} 个插件`
    emit('toast', status.plugins)
  } catch (error) {
    status.plugins = error instanceof Error ? error.message : '重新扫描插件失败'
    emit('toast', status.plugins)
  } finally { pluginsBusy.value = false }
}
async function setPluginEnabled(plugin: PluginInfoDTO, enabled: boolean) {
  const next = enabled
    ? await assetryClient.enablePlugin({ pluginId: plugin.id, permissions: plugin.permissions })
    : await assetryClient.disablePlugin(plugin.id)
  replacePlugin(next)
  emit('toast', enabled ? `已启用「${next.name || plugin.id}」` : `已停用「${next.name || plugin.id}」`)
  emit('changed')
}
async function togglePlugin(plugin: PluginInfoDTO, enabled: boolean) {
  if (pluginsBusy.value) return
  // 首次启用外部插件或扩权待重批：先弹权限确认卡，确认后才真正启用。
  if (enabled && pluginNeedsApproval(plugin)) {
    approvalPlugin.value = plugin
    return
  }
  pluginsBusy.value = true
  try { await setPluginEnabled(plugin, enabled) }
  catch (error) { emit('toast', error instanceof Error ? error.message : '插件启停失败') }
  finally { pluginsBusy.value = false }
}
async function approvePlugin() {
  const plugin = approvalPlugin.value
  if (!plugin || pluginsBusy.value) return
  approvalPlugin.value = null
  pluginsBusy.value = true
  try { await setPluginEnabled(plugin, true) }
  catch (error) { emit('toast', error instanceof Error ? error.message : '启用插件失败') }
  finally { pluginsBusy.value = false }
}
async function confirmUninstall() {
  const id = uninstallTargetId.value
  if (!id || pluginsBusy.value) return
  pluginsBusy.value = true
  try {
    const target = plugins.value.find((item) => item.id === id)
    await assetryClient.uninstallPlugin({ pluginId: id, removeData: uninstallRemoveData.value })
    plugins.value = plugins.value.filter((item) => item.id !== id)
    uninstallTargetId.value = ''
    uninstallRemoveData.value = false
    emit('toast', `已卸载「${target?.name || id}」（已沉淀的正式资产文件不受影响）`)
    emit('changed')
  } catch (error) {
    emit('toast', error instanceof Error ? error.message : '卸载插件失败')
  } finally { pluginsBusy.value = false }
}
/** 017 M3 挂线入口行 helpers：偏好缺省启用，按 order 排序后物化回写即时保存。
 *  只读视图恒走 notchLine（纯读 computed）；ensureNotchLine 仅允许 setter/事件处理器调用，
 *  严禁在 template/computed/getter 中调用——渲染期回写响应式状态会触发无限重渲染死循环。 */
const notchLine = computed(() => normalizeNotchLine(preferences.value.notchLine))
function ensureNotchLine() {
  preferences.value.notchLine = normalizeNotchLine(preferences.value.notchLine)
  return preferences.value.notchLine
}
const defaultItemSize = computed({
  get: () => notchLine.value.defaultItemSize,
  set: (value: TileSize) => { ensureNotchLine().defaultItemSize = value },
})
const defaultItemSkin = computed({
  get: () => notchLine.value.defaultItemSkin,
  set: (value: TileSkin) => { ensureNotchLine().defaultItemSkin = value },
})
const orderedLineEntries = computed<NotchEntryDescriptorDTO[]>(() => {
  const line = notchLine.value
  const orderOf = (key: string) => line.entries.find((entry) => entry.key === key)?.order ?? Number.MAX_SAFE_INTEGER
  return [...(preferences.value.availableNotchEntries ?? [])]
    .map((desc, index) => ({ desc, index }))
    .sort((a, b) => (orderOf(a.desc.key) - orderOf(b.desc.key)) || (a.index - b.index))
    .map((item) => item.desc)
})
function lineEntryEnabled(key: string) {
  return notchLineEntryEnabled(notchLine.value, key)
}
function materializeLineEntries(ordered: NotchEntryDescriptorDTO[], overrides: Record<string, boolean> = {}) {
  const line = ensureNotchLine()
  line.entries = ordered.map((desc, index) => ({
    key: desc.key,
    enabled: overrides[desc.key] ?? line.entries.find((entry) => entry.key === desc.key)?.enabled ?? true,
    order: index,
  }))
}
function setLineEntryEnabled(key: string, enabled: boolean) {
  materializeLineEntries(orderedLineEntries.value, { [key]: enabled })
  schedulePrefs()
}
function moveLineEntry(index: number, direction: -1 | 1) {
  const ordered = [...orderedLineEntries.value]
  const target = index + direction
  if (target < 0 || target >= ordered.length) return
  const [moved] = ordered.splice(index, 1)
  ordered.splice(target, 0, moved)
  materializeLineEntries(ordered)
  schedulePrefs()
}
function lineEntryStyle(desc: NotchEntryDescriptorDTO) {
  return notchLineEntryStyle(notchLine.value, desc)
}
function setLineEntryStyle(key: string, patch: Partial<{ size: TileSize; skin: TileSkin; accent: string }>) {
  const line = ensureNotchLine()
  const existing = line.styleOverrides[`entry:${key}`]
  line.styleOverrides[`entry:${key}`] = {
    size: patch.size ?? existing?.size ?? '',
    skin: patch.skin ?? existing?.skin ?? '',
    accent: patch.accent ?? existing?.accent ?? '',
  }
  schedulePrefs()
}
function resetDismissedFromLine() {
  ensureNotchLine().dismissed = []
  schedulePrefs()
  emit('toast', '已重置已隐藏的挂线项，之前点「×」移出的条目会重新挂到右区')
}
async function load() {
  const seq = ++loadSeq
  try {
    const [prefs, bridgeStatus, settings] = await Promise.all([assetryClient.getPreferences(), assetryClient.getBridgeStatus(), assetryClient.getAISettings()])
    if (seq !== loadSeq) return
    preferences.value = { ...EMPTY_PREFERENCES, ...prefs, notchLine: normalizeNotchLine(prefs.notchLine), availableNotchEntries: prefs.availableNotchEntries ?? [] }
    emit('preferences-saved', preferences.value)
    bridge.value = bridgeStatus
    ai.value = { ...settings.settings, providers: settings.settings.providers ?? [], features: settings.settings.features ?? {}, rules: settings.settings.rules ?? [] }
    aiWarning.value = settings.loadWarning ?? ''; aiProgress.value = settings.progress
    providerId.value = providerId.value || ai.value.providers[0]?.id || ''
    ruleId.value = ruleId.value || ai.value.rules[0]?.id || ''
    trialItemId.value = trialItemId.value || props.groups[0]?.cover.id || ''
    plugins.value = await assetryClient.listPlugins().catch(() => [])
    void loadCaptureStatus()
  } catch (error) { emit('toast', error instanceof Error ? error.message : '读取设置失败') }
}
watch(() => props.open, async (open) => {
  if (open) {
    window.clearTimeout(prefTimer); prefsDirty = false
    const sec = props.initialSection
    section.value = sec === 'appearance' || sec === 'notch' || sec === 'models' || sec === 'plugins' ? sec : 'general'
    approvalPlugin.value = null; uninstallTargetId.value = ''; uninstallRemoveData.value = false
    confirmRemoveProvider.value = false; confirmRemoveRule.value = false; await nextTick(); await load()
  } else { flushPrefs() }
})
onBeforeUnmount(() => flushPrefs())
</script>

<template>
  <dialog ref="dialogRef" class="assetry-dialog settings-dialog" aria-labelledby="settings-title" closedby="any" @close="emit('close')" @pointerdown="outsideDown" @pointerup="outsideUp">
    <div class="settings-shell"><nav class="settings-nav" aria-label="设置分区"><header><span class="settings-mark"><IconSvg name="logo" :size="20" /></span><div><h1 id="settings-title">设置</h1><span>assetry · 本机偏好</span></div></header><button v-for="item in sections" :key="item.id" type="button" :class="{ 'is-active': section === item.id }" :aria-current="section === item.id ? 'page' : undefined" @click="section = item.id"><IconSvg :name="item.icon" />{{ item.label }}</button><span class="settings-version">{{ preferences.appVersion ? `assetry ${preferences.appVersion}` : '本地优先 · 零账号' }}</span></nav>
      <div class="settings-content"><header class="settings-top"><div><h2>{{ sections.find((item) => item.id === section)?.label }}</h2><p>{{ { general: '本地档案、数据目录与扩展连接', appearance: '一套顺手的工作环境，实时生效', notch: '屏幕顶部挂线：常驻入口、最新流与逐项样式', plugins: '本地插件、权限确认与启停', models: '提供方、模型池与可确认的内容规则' }[section] }}</p></div><button type="button" class="icon-btn" aria-label="关闭设置" @click="emit('close')"><IconSvg name="close" /></button></header>
        <div class="settings-body scroller">
          <template v-if="section === 'general'">
            <section class="settings-card profile-card"><div class="profile-preview"><span class="profile-avatar" :style="{ backgroundColor: AVATAR_TONES.find((tone) => tone.key === preferences.avatarTone)?.color ?? '#b9654d' }">{{ initials }}</span><div><h3>本地账户档案</h3><p>仅用于本机展示，不上传云端。</p></div></div><div class="avatar-tones"><label v-for="tone in AVATAR_TONES" :key="tone.key" :class="{ 'is-active': preferences.avatarTone === tone.key }"><input v-model="preferences.avatarTone" type="radio" :value="tone.key" class="sr-only" @change="schedulePrefs" /><i :style="{ backgroundColor: tone.color }" />{{ tone.label }}</label></div><div class="form-grid"><label>显示名称<input v-model="preferences.displayName" autocomplete="name" @input="schedulePrefs" /></label><label>首字缩写<input v-model="preferences.initials" maxlength="2" @input="schedulePrefs" /></label><label>身份 / 副标题<input v-model="preferences.role" @input="schedulePrefs" /></label><label>邮箱<input v-model="preferences.email" type="email" autocomplete="email" @input="schedulePrefs" /></label><label class="span-2">个人简介<textarea v-model="preferences.bio" maxlength="200" rows="3" @input="schedulePrefs" /></label></div></section>
            <section class="settings-card"><div class="card-title"><div><h3>数据目录</h3><p>统一索引、每日备份与内置收件箱。</p></div><span class="state-chip">{{ libraryReadOnly ? '只读保护' : '已连接' }}</span></div><code class="path-box">{{ hubDataDir || '尚未连接' }}</code><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || busy" @click="migrateHub"><IconSvg name="move" />迁移数据目录…</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="exportData('markdown')"><IconSvg name="download" />导出收藏夹 Markdown</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="exportData('json')"><IconSvg name="download" />导出元数据 JSON</button></div><p class="card-note">迁移保留旧目录副本并逐文件校验。新位置须为空目录。</p></section>
            <section class="settings-card"><div class="card-title"><div><h3>浏览器扩展桥接</h3><p>只监听本机回环地址 127.0.0.1。</p></div><span class="bridge-dot" :class="{ 'is-online': bridge.running }" /></div><dl class="status-grid"><div><dt>监听状态</dt><dd>{{ bridge.running ? '运行中' : '未启动' }}</dd></div><div><dt>端口</dt><dd>{{ bridge.port || '—' }}</dd></div><div><dt>已配对扩展</dt><dd>{{ bridge.pairedCount }} 个</dd></div></dl><p v-if="bridge.errorText" class="error-text">{{ bridge.errorText }}</p><button type="button" class="btn btn-danger-quiet" :disabled="busy || !bridge.pairedCount" @click="revoke">撤销全部配对</button></section>
          </template>
          <template v-else-if="section === 'appearance'">
            <section class="settings-card"><div class="card-title"><div><h3>主题预设</h3><p>四套克制的桌面配色。</p></div><button type="button" class="text-button" @click="preferences.themePreset = 'warm_paper'; preferences.primaryHex = ''; preferences.surfaceHex = ''; schedulePrefs()">恢复默认</button></div><div class="theme-grid"><label v-for="theme in THEME_PRESETS" :key="theme.key" class="theme-card" :class="{ 'is-active': normalizePreset(preferences.themePreset) === theme.key }"><input v-model="preferences.themePreset" type="radio" :value="theme.key" class="sr-only" @change="preferences.primaryHex = ''; preferences.surfaceHex = ''; schedulePrefs()" /><span class="theme-preview" :style="{ backgroundColor: theme.paper }"><i :style="{ backgroundColor: theme.surface }" /><b :style="{ backgroundColor: theme.accent }" /></span><strong>{{ theme.title }}</strong><small>{{ theme.subtitle }}</small></label></div></section>
            <section class="settings-card"><h3>自定义颜色</h3><div class="color-grid"><label>强调主色<span class="color-input"><input v-model="preferences.primaryHex" type="color" :value="preferences.primaryHex || THEME_PRESETS.find((theme) => theme.key === normalizePreset(preferences.themePreset))?.accent" @input="schedulePrefs" /><input v-model="preferences.primaryHex" type="text" placeholder="#C66142" pattern="#[0-9A-Fa-f]{6}" @change="schedulePrefs" /></span></label><label>窗口背景色<span class="color-input"><input v-model="preferences.surfaceHex" type="color" :value="preferences.surfaceHex || THEME_PRESETS.find((theme) => theme.key === normalizePreset(preferences.themePreset))?.paper" @input="schedulePrefs" /><input v-model="preferences.surfaceHex" type="text" placeholder="#F5F3EE" pattern="#[0-9A-Fa-f]{6}" @change="schedulePrefs" /></span></label></div><button type="button" class="text-button" @click="preferences.primaryHex = ''; preferences.surfaceHex = ''; schedulePrefs()">清除自定义颜色，跟随预设</button></section>
            <section class="settings-card"><h3>字体与字号</h3><label>界面字体<select v-model="preferences.fontFamily" @change="schedulePrefs"><option value="">跟随系统（PingFang SC）</option><option value="SF Pro Text">SF Pro Text</option><option value="PingFang SC">PingFang SC</option><option value="Hiragino Sans GB">Hiragino Sans GB</option><option value="Noto Sans CJK SC">Noto Sans CJK SC</option><option value="Menlo">Menlo</option></select></label><label>基准字号 <output>{{ preferences.fontSizePx }} px</output><input v-model.number="preferences.fontSizePx" type="range" min="10" max="18" step="1" @input="schedulePrefs" /></label><p class="type-preview">好记性，不如 assetry。<span>The quick brown fox jumps over the lazy dog.</span></p></section>
          </template>
          <template v-else-if="section === 'notch'">
            <section class="settings-card"><h3>挂线显示</h3><label class="switch-setting"><span><strong>显示顶部挂线</strong><small>在屏幕顶部保留悬挂收容条。</small></span><input v-model="preferences.notchEnabled" type="checkbox" role="switch" @change="schedulePrefs" /></label><label class="switch-setting"><span><strong>悬停自动展开</strong><small>关闭后可点击顶部药丸展开。</small></span><input v-model="preferences.notchHoverExpand" type="checkbox" role="switch" @change="schedulePrefs" /></label><label>悬停展开延迟 <output>{{ preferences.notchHoverDelayMs }} ms</output><input v-model.number="preferences.notchHoverDelayMs" type="range" min="0" max="800" step="20" @input="schedulePrefs" /></label></section>
            <section class="settings-card"><div class="card-title"><div><h3>截屏接管（零 TCC）</h3><p>系统截图直接落入数据目录的 screenshots/，自动挂到挂线右区并排队识图；退出时原样还原系统位置，中途手动改过的新位置不会被覆写。</p></div><span class="state-chip">{{ captureStateText }}</span></div><dl class="status-grid"><div><dt>接管状态</dt><dd>{{ captureStateText }}</dd></div><div><dt>截屏落盘路径</dt><dd><code>{{ captureStatus.targetDir || '—' }}</code></dd></div><div><dt>接管前原位置</dt><dd>{{ captureStatus.originalLocation || '系统默认（桌面）' }}</dd></div></dl><p v-if="captureStatus.conflictMessage" class="error-text">{{ captureStatus.conflictMessage }}</p><label class="switch-setting"><span><strong>启动自动接管截屏</strong><small>打开 assetry 时自动接棒系统截图；Tendedero 运行中或自定义位置未确认时只提示、不强行覆盖。</small></span><input v-model="captureAutoTakeover" type="checkbox" role="switch" @change="onCaptureToggle" /></label><div class="button-row"><button v-if="captureStatus.conflictKind === 'tendedero_running'" type="button" class="btn btn-primary" :disabled="captureBusy" @click="takeoverNow(false)">已退出 Tendedero，立即接棒</button><button v-else-if="captureStatus.conflictKind === 'custom_location'" type="button" class="btn btn-primary" :disabled="captureBusy" @click="takeoverNow(true)">确认接管</button><button v-else type="button" class="btn btn-subtle" :disabled="captureBusy" @click="takeoverNow(false)">重试接棒</button><button type="button" class="btn btn-danger-quiet" :disabled="captureBusy || (!captureStatus.active && !captureStatus.hasBackupLock)" @click="restoreCaptureNow">立即还原系统截图位置</button></div><p class="card-note">若系统开启了『显示浮动缩略图』，截图需等缩略图消失后约 5 秒才落盘（assetry 不会擅自修改该系统选项）。</p></section>
            <section class="settings-card"><div class="card-title"><div><h3>居中常驻入口</h3><p>内置入口与已启用插件共用同一套排序与样式；浮窗中的入口点开为迷你窗口。</p></div><span class="state-chip">{{ orderedLineEntries.length }} 个入口</span></div><p v-if="!orderedLineEntries.length" class="empty-copy">暂无可用入口。</p><div v-for="(desc, index) in orderedLineEntries" :key="desc.key" class="line-entry-row">
              <label class="switch-setting line-entry-switch"><input type="checkbox" role="switch" :checked="lineEntryEnabled(desc.key)" @change="setLineEntryEnabled(desc.key, ($event.target as HTMLInputElement).checked)" /><span><strong>{{ desc.title || desc.key }}</strong><small>{{ desc.key }}<template v-if="desc.source === 'plugin'"> · 插件</template><template v-if="typeof desc.badge === 'number'"> · 角标 {{ desc.badge }}</template></small></span></label>
              <div class="line-entry-order"><button type="button" class="btn btn-subtle" :disabled="index === 0" @click="moveLineEntry(index, -1)">上移</button><button type="button" class="btn btn-subtle" :disabled="index === orderedLineEntries.length - 1" @click="moveLineEntry(index, 1)">下移</button></div>
              <label>尺寸<select :value="lineEntryStyle(desc).size" @change="setLineEntryStyle(desc.key, { size: ($event.target as HTMLSelectElement).value as TileSize })"><option v-for="opt in TILE_SIZE_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label>
              <label>皮肤<select :value="lineEntryStyle(desc).skin" @change="setLineEntryStyle(desc.key, { skin: ($event.target as HTMLSelectElement).value as TileSkin })"><option v-for="opt in TILE_SKIN_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label>
              <label>强调色<span class="color-input"><input type="color" :value="lineEntryStyle(desc).accent || '#C66142'" @input="setLineEntryStyle(desc.key, { accent: ($event.target as HTMLInputElement).value.toUpperCase() })" /><input type="text" placeholder="#C66142" pattern="#[0-9A-Fa-f]{6}" :value="lineEntryStyle(desc).accent" @change="setLineEntryStyle(desc.key, { accent: ($event.target as HTMLInputElement).value.toUpperCase() })" /></span></label>
              <div class="accent-swatches"><button v-for="hex in ACCENT_PRESETS" :key="hex" type="button" :style="{ backgroundColor: hex }" :aria-label="`强调色 ${hex}`" @click="setLineEntryStyle(desc.key, { accent: hex })" /></div>
            </div></section>
            <section class="settings-card"><h3>右区动态项</h3><div class="form-grid"><label>默认尺寸<select v-model="defaultItemSize" @change="schedulePrefs"><option v-for="opt in TILE_SIZE_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label><label>默认皮肤<select v-model="defaultItemSkin" @change="schedulePrefs"><option v-for="opt in TILE_SKIN_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label></div><p class="card-note">最新收容与截屏自动挂到右区；已固定 {{ notchLine.pins.length }} 项 · 已移出挂线 {{ notchLine.dismissed.length }} 项。点卡片右上角「×」只移出挂线、不删文件。</p><div class="button-row"><button type="button" class="btn btn-subtle" @click="resetDismissedFromLine">重置已隐藏的挂线项</button></div></section>
            <section class="settings-card"><h3>面板模块</h3><label class="switch-setting"><span><strong>快记</strong><small>直接记录文本或链接。</small></span><input v-model="preferences.notchShowQuickText" type="checkbox" role="switch" @change="schedulePrefs" /></label><label class="switch-setting"><span><strong>整理条</strong><small>拖入后可快捷整理。</small></span><input v-model="preferences.notchShowOrganize" type="checkbox" role="switch" @change="schedulePrefs" /></label></section>
            <section class="settings-card"><h3>默认拖入落点</h3><label>文件夹<select v-model="preferences.defaultDropMountUid" @change="schedulePrefs"><option value="">内置收件箱</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select></label><p class="card-note">只列出在线且可写的文件夹。</p></section>
          </template>
          <template v-else-if="section === 'plugins'">
            <section class="settings-card"><div class="card-title"><div><h3>本地插件</h3><p>插件页面运行在独立沙箱槽位中，只能通过标准 Host SDK 访问已授权数据；不开放联网与删除权限。</p></div><button type="button" class="btn btn-subtle" :disabled="pluginsBusy" @click="rescanPlugins"><IconSvg name="refresh" />重新扫描插件</button></div><p v-if="status.plugins" class="form-status">{{ status.plugins }}</p><p v-if="!plugins.length" class="empty-copy">尚未发现插件。把插件文件夹放入数据目录的 .assetry/plugins/（目录名须与 manifest.id 一致）后点「重新扫描插件」。</p><div v-for="plugin in plugins" :key="plugin.id" class="plugin-card"><div class="plugin-head"><div class="plugin-title"><strong>{{ plugin.name || plugin.id }}</strong><span class="state-chip">{{ plugin.source === 'builtin' ? '内置' : '外部' }}</span><span v-if="plugin.needsReapproval" class="state-chip is-warn">待重新确认权限</span><small>{{ plugin.id }} · v{{ plugin.version || '—' }}</small></div><label class="switch-setting plugin-switch"><span class="sr-only">启用 {{ plugin.name || plugin.id }}</span><input type="checkbox" role="switch" :checked="plugin.enabled" :disabled="pluginsBusy || Boolean(plugin.loadError)" @change="togglePlugin(plugin, ($event.target as HTMLInputElement).checked)" /></label></div><p v-if="plugin.description" class="card-note">{{ plugin.description }}</p><p v-if="plugin.loadError" class="error-text">加载失败：{{ plugin.loadError }}</p><div v-if="plugin.permissions.length" class="plugin-perms"><span v-for="perm in plugin.permissions" :key="perm" class="perm-tag" :title="permissionLabel(perm)">{{ perm }}</span></div><p v-for="warning in plugin.warnings ?? []" :key="warning" class="card-note">{{ warning }}</p><div v-if="plugin.source === 'external'" class="plugin-actions"><template v-if="uninstallTargetId !== plugin.id"><button type="button" class="btn btn-danger-quiet" :disabled="pluginsBusy" @click="uninstallTargetId = plugin.id; uninstallRemoveData = false">卸载</button></template><template v-else><label class="plugin-uninstall-data"><input v-model="uninstallRemoveData" type="checkbox" />同时清除插件私有数据</label><span class="card-note">卸载只移走插件本体{{ uninstallRemoveData ? '与私有数据' : '' }}到废纸篓；已沉淀到收件箱/文件夹的正式资产文件不受影响。</span><button type="button" class="btn btn-danger" :disabled="pluginsBusy" @click="confirmUninstall">确认卸载</button><button type="button" class="btn btn-subtle" @click="uninstallTargetId = ''">取消</button></template></div><p v-else class="card-note">内置插件不可卸载（可停用）。</p></div></section>
          </template>
          <template v-else>
            <p v-if="aiWarning" class="warning-card" role="alert">{{ aiWarning }}</p>
            <section class="settings-card"><div class="card-title"><div><h3>模型提供方</h3><p>OpenAI 兼容接口；密钥只保存在本机配置。</p></div><button type="button" class="btn btn-subtle" @click="newProvider"><IconSvg name="plus" />添加提供方</button></div><div v-if="ai.providers.length" class="provider-tabs"><button v-for="item in ai.providers" :key="item.id" type="button" :class="{ 'is-active': providerId === item.id }" @click="providerId = item.id; confirmRemoveProvider = false; status.provider = ''">{{ item.name || item.id }}</button></div><div v-if="provider" class="provider-editor"><div class="form-grid"><label>名称<input v-model="provider.name" /></label><label>超时（秒）<input v-model.number="provider.timeout_sec" type="number" min="1" max="120" /></label><label class="span-2">Base URL<input v-model="provider.base_url" type="url" placeholder="https://api.example.com/v1" /></label><label class="span-2">API Key<input v-model="provider.api_key" type="password" autocomplete="current-password" /></label></div><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="busy" @click="testProvider">测试连通</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="fetchModels">拉取模型</button><button v-if="!confirmRemoveProvider" type="button" class="btn btn-danger-quiet" @click="confirmRemoveProvider = true">删除提供方</button><button v-else type="button" class="btn btn-danger" @click="removeProvider">确认删除并清除绑定</button></div><p v-if="status.provider" class="form-status">{{ status.provider }}</p></div><p v-else class="empty-copy">添加提供方后，可拉取并配置模型池。</p></section>
            <section v-if="provider" class="settings-card"><div class="card-title"><div><h3>启用模型池</h3><p>勾选模型并设置单模型参数。</p></div><span class="state-chip">{{ provider.enabled_models?.length ?? 0 }} 个启用</span></div><div class="model-search"><input v-model="modelSearch" type="search" placeholder="筛选模型 ID" aria-label="筛选模型" /><input v-model="customModelId" placeholder="手动输入模型 ID" aria-label="手动模型 ID" /><button type="button" class="btn btn-subtle" :disabled="!customModelId.trim() || isEnabled(customModelId.trim())" @click="addCustomModel">添加</button></div><div v-if="modelChoices.length" class="model-list"><details v-for="id in modelChoices" :key="id" class="model-row" :class="{ 'is-enabled': isEnabled(id) }"><summary><label><input type="checkbox" :checked="isEnabled(id)" @change="toggleModel(id)" />{{ enabledModel(id).alias || id }}</label></summary><div v-if="isEnabled(id)" class="model-params"><label>别名<input :value="enabledModel(id).alias" @input="updateModel(id, { alias: ($event.target as HTMLInputElement).value })" /></label><label>上下文<input type="number" min="1024" max="2000000" :value="enabledModel(id).context_window" @change="updateModel(id, { context_window: Number(($event.target as HTMLInputElement).value) })" /></label><label>最大输出<input type="number" min="64" max="65536" :value="enabledModel(id).max_output_tokens" @change="updateModel(id, { max_output_tokens: Number(($event.target as HTMLInputElement).value) })" /></label><label>思考强度<select :value="enabledModel(id).reasoning_effort" @change="updateModel(id, { reasoning_effort: ($event.target as HTMLSelectElement).value })"><option value="">默认</option><option value="off">关闭</option><option value="low">低</option><option value="medium">中</option><option value="high">高</option><option value="xhigh">极高</option></select></label><label>温度<input type="number" min="0" max="2" step="0.1" :value="enabledModel(id).temperature" @change="updateModel(id, { temperature: Number(($event.target as HTMLInputElement).value) })" /></label><label class="vision-check"><input type="checkbox" :checked="enabledModel(id).supports_vision" @change="updateModel(id, { supports_vision: ($event.target as HTMLInputElement).checked })" />支持视觉</label></div></details></div><p v-else class="empty-copy">先拉取模型，或手动输入模型 ID。</p></section>
            <section class="settings-card"><h3>功能绑定</h3><div v-for="binding in [{ id: 'title_summary', title: '标题与概要', desc: '收藏夹标题、完整概要与 OCR 上下文。' }, { id: 'distill', title: '内容蒸馏', desc: '规则未绑定模型时的默认模型。' }]" :key="binding.id" class="feature-binding"><label class="switch-setting"><span><strong>{{ binding.title }}</strong><small>{{ binding.desc }}</small></span><input type="checkbox" role="switch" :checked="feature(binding.id).enabled" @change="setFeature(binding.id, { enabled: ($event.target as HTMLInputElement).checked })" /></label><div class="binding-select"><select :value="feature(binding.id).provider_id" aria-label="选择提供方" @change="setFeature(binding.id, { provider_id: ($event.target as HTMLSelectElement).value, model: '' })"><option value="">未选择提供方</option><option v-for="item in ai.providers" :key="item.id" :value="item.id">{{ item.name }}</option></select><select :value="feature(binding.id).model" aria-label="选择模型" @change="setFeature(binding.id, { model: ($event.target as HTMLSelectElement).value })"><option value="">未选择模型</option><option v-for="id in modelOptions(feature(binding.id).provider_id, feature(binding.id).model)" :key="id" :value="id">{{ id }}</option></select></div></div><div class="backfill-row"><span>补生成进度：{{ aiProgress.done }} / {{ aiProgress.total }}<template v-if="aiProgress.failed"> · 失败 {{ aiProgress.failed }}</template></span><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || busy || aiProgress.running" @click="backfill">一键补生成收藏夹摘要</button></div></section>
            <section class="settings-card"><div class="card-title"><div><h3>自定义 AI 规则</h3><p>只写附加元信息或备注，绝不抢写标题。</p></div><button type="button" class="btn btn-subtle" @click="newRule"><IconSvg name="plus" />新建规则</button></div><div v-if="ai.rules.length" class="rule-tabs"><button v-for="item in ai.rules" :key="item.id" type="button" :class="{ 'is-active': ruleId === item.id }" @click="ruleId = item.id; trialResult = null; confirmRemoveRule = false">{{ item.name }}</button></div><div v-if="rule" class="rule-editor"><label class="switch-setting"><span><strong>{{ rule.kind === 'distill' ? '内置内容蒸馏' : '自定义规则' }}</strong><small>{{ rule.enabled ? '已启用' : '已停用' }}</small></span><input v-model="rule.enabled" type="checkbox" role="switch" /></label><div class="form-grid"><label>规则名称<input v-model="rule.name" /></label><label>作用分区<select v-model="rule.scope.area"><option value="all">全部</option><option value="materials">资产与原始资料</option><option value="collections">收藏夹</option></select></label><label>模型提供方<select v-model="rule.provider_id" @change="rule.model = ''"><option value="">跟随内容蒸馏</option><option v-for="item in ai.providers" :key="item.id" :value="item.id">{{ item.name }}</option></select></label><label>模型<select v-model="rule.model"><option value="">跟随内容蒸馏</option><option v-for="id in modelOptions(rule.provider_id, rule.model)" :key="id" :value="id">{{ id }}</option></select></label><label>平台（逗号分隔）<input :value="rule.scope.platforms.join(', ')" @change="rule.scope.platforms = listValue(($event.target as HTMLInputElement).value)" /></label><label>标签（逗号分隔）<input :value="rule.scope.tags.join(', ')" @change="rule.scope.tags = listValue(($event.target as HTMLInputElement).value)" /></label><label>产出位置<select v-model="rule.output.target"><option value="meta">附加元信息</option><option value="note_append">追加到备注</option></select></label><label>产出样式<select v-model="rule.output.format"><option value="plain">纯文本</option><option value="bullets">要点列表</option><option value="markdown">Markdown</option></select></label><label>最大字数<input v-model.number="rule.output.max_chars" type="number" min="80" max="2000" /></label><label class="span-2">提示词<textarea v-model="rule.prompt" maxlength="4000" rows="4" /></label></div><div v-if="rule.kind === 'custom'" class="rule-delete"><button v-if="!confirmRemoveRule" type="button" class="btn btn-danger-quiet" @click="confirmRemoveRule = true">删除规则</button><button v-else type="button" class="btn btn-danger" @click="removeRule">确认删除此规则</button></div></div><p v-else class="empty-copy">新建一条规则开始配置。</p></section>
            <section v-if="rule" class="settings-card"><h3>三段式试跑</h3><p class="card-note">选择真实条目 → 模型生成预览 → 手动确认写入。</p><label>试跑条目<select v-model="trialItemId"><option value="" disabled>请选择条目</option><option v-for="group in groups.slice(0, 200)" :key="group.cover.id" :value="group.cover.id">{{ group.displayTitle || group.cover.title }}</option></select></label><div class="button-row"><button type="button" class="btn btn-primary" :disabled="!trialItemId || trialBusy" @click="runTrial">{{ trialBusy ? '试跑中…' : '1 · 抓取并试跑' }}</button><button v-if="trialResult" type="button" class="btn btn-subtle" :disabled="trialBusy" @click="applyTrial">3 · 确认写入</button></div><p v-if="status.trial" class="form-status">{{ status.trial }}</p><div v-if="trialResult" class="trial-result"><div><strong>2 · 预览 {{ trialResult.rule_name }}</strong><span>{{ trialResult.in_scope ? '命中规则范围' : '不在规则范围，后端将拒绝写入' }}</span></div><pre>{{ trialResult.output }}</pre></div></section>
            <div class="save-ai-bar"><span v-if="status.ai">{{ status.ai }}</span><button type="button" class="btn btn-primary" :disabled="busy" @click="saveAI"><IconSvg name="save" />保存模型与规则</button></div>
          </template>
        </div>
      </div>
    </div>
  </dialog>
  <dialog ref="approvalDialogRef" class="assetry-dialog plugin-approval-dialog" aria-labelledby="plugin-approval-title" closedby="any" @close="approvalPlugin = null" @pointerdown="approvalOutsideDown" @pointerup="approvalOutsideUp">
    <div v-if="approvalPlugin" class="plugin-approval-body">
      <h3 id="plugin-approval-title">允许「{{ approvalPlugin.name || approvalPlugin.id }}」使用这些权限？</h3>
      <p class="card-note">插件只能在沙箱槽位中运行，无法访问网络与你的其他文件；拒绝即保持停用。</p>
      <ul class="plugin-approval-list"><li v-for="perm in approvalPlugin.permissions" :key="perm"><strong>{{ perm }}</strong><span>{{ permissionLabel(perm) }}</span></li></ul>
      <p v-if="approvalPlugin.assetsWrite" class="card-note">写入范围：{{ approvalPlugin.assetsWrite.targets.join('、') }}；文件类型：{{ approvalPlugin.assetsWrite.kinds.join('、') }}。</p>
      <div class="button-row"><button type="button" class="btn btn-primary" :disabled="pluginsBusy" @click="approvePlugin">允许并启用</button><button type="button" class="btn btn-subtle" @click="approvalPlugin = null">取消</button></div>
    </div>
  </dialog>
</template>

<style scoped>
.settings-dialog { width: min(900px, calc(100vw - 48px)); height: min(700px, calc(100dvh - 48px)); border-radius: 20px; }.settings-shell { display: grid; grid-template-columns: 184px minmax(0, 1fr); min-height: 0; height: 100%; }.settings-nav { padding: 20px 12px 16px; border-right: 1px solid var(--line); background: var(--paper); display: flex; flex-direction: column; gap: 4px; }.settings-nav header { display: flex; align-items: center; gap: 8px; padding: 4px 8px 28px; }.settings-mark { width: 36px; height: 36px; display: grid; place-items: center; border-radius: 12px; background: var(--accent-soft); color: var(--accent); }.settings-nav h1 { margin: 0; font-size: 16px; }.settings-nav header div > span { color: var(--muted); font-size: 9px; }.settings-nav > button { display: flex; align-items: center; gap: 8px; padding: 8px 12px; border-radius: 8px; color: var(--muted); text-align: left; font-size: 12px; }.settings-nav > button.is-active { background: var(--active-row); color: var(--ink); font-weight: 550; }.settings-version { margin-top: auto; color: var(--light-muted); font-size: 9px; padding: 8px; }.settings-content { display: flex; flex-direction: column; min-height: 0; min-width: 0; }.settings-top { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 24px 28px 20px; border-bottom: 1px solid var(--line-subtle); }.settings-top h2 { margin: 0; font-size: 20px; font-weight: 600; }.settings-top p { margin: 6px 0 0; color: var(--muted); font-size: 11px; }.settings-body { padding: 20px 28px 40px; display: flex; flex-direction: column; gap: 16px; overflow-y: auto; }.settings-card { padding: 20px; border-radius: 16px; background: var(--paper); border: 1px solid var(--line); display: flex; flex-direction: column; gap: 16px; }.settings-card > label, .provider-editor label, .rule-editor label { display: flex; flex-direction: column; gap: 8px; color: var(--muted); font-size: 11px; }.settings-card h3 { margin: 0; font-size: 13px; }.card-title { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }.card-title p, .card-note, .empty-copy { margin: 4px 0 0; color: var(--muted); font-size: 11px; line-height: 1.6; text-wrap: pretty; }.profile-preview { display: flex; gap: 12px; align-items: center; }.profile-preview p { margin: 4px 0 0; color: var(--muted); font-size: 10px; }.profile-avatar { width: 44px; height: 44px; border-radius: 50%; color: white; display: grid; place-items: center; font-size: 16px; }.avatar-tones { display: flex; flex-wrap: wrap; gap: 8px; }.avatar-tones label { display: flex; gap: 4px; align-items: center; padding: 4px 8px; border: 1px solid var(--line); border-radius: 9999px; font-size: 10px; cursor: pointer; }.avatar-tones label.is-active { border-color: var(--accent); background: var(--accent-soft); }.avatar-tones i { width: 12px; height: 12px; border-radius: 50%; }.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }.form-grid label { display: flex; flex-direction: column; gap: 4px; color: var(--muted); font-size: 10px; min-width: 0; }.span-2 { grid-column: span 2; }.form-grid input, .form-grid textarea, .form-grid select, .settings-card > label input:not([type='range']), .settings-card > label select, .model-params input, .model-params select, .model-search input, .binding-select select, .rule-editor select, .rule-editor input:not([type='checkbox']) { width: 100%; min-width: 0; min-height: 32px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); color: var(--ink); padding: 6px 8px; }.form-grid textarea { resize: vertical; }.button-row { display: flex; flex-wrap: wrap; gap: 8px; }.button-row .btn { font-size: 11px; }.path-box { display: block; background: var(--surface); border: 1px solid var(--line); border-radius: 8px; padding: 12px; font-size: 11px; color: var(--ink-secondary); overflow-wrap: break-word; }.state-chip { padding: 4px 8px; border-radius: 9999px; background: var(--soft); color: var(--muted); font-size: 9px; white-space: nowrap; }.bridge-dot { width: 8px; height: 8px; border-radius: 50%; background: var(--light-muted); }.bridge-dot.is-online { background: var(--online); }.status-grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; margin: 0; }.status-grid > div { padding: 12px; border-radius: 8px; background: var(--surface); }.status-grid dt { font-size: 10px; color: var(--muted); }.status-grid dd { margin: 4px 0 0; font-size: 12px; font-variant-numeric: tabular-nums; }.theme-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px; }.theme-card { display: flex; flex-direction: column; gap: 6px; padding: 8px; border: 1px solid var(--line); border-radius: 12px; cursor: pointer; background: var(--surface); }.theme-card.is-active { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent-ring); }.theme-card strong { font-size: 11px; }.theme-card small { font-size: 9px; color: var(--muted); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }.theme-preview { display: flex; height: 44px; border: 1px solid var(--line); border-radius: 8px; overflow: hidden; }.theme-preview i { flex: 1; margin: 8px; border-radius: 4px; }.theme-preview b { width: 16px; }.color-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }.color-grid > label { display: flex; flex-direction: column; gap: 8px; color: var(--muted); font-size: 11px; }.color-input { display: flex; gap: 8px; }.color-input input[type='color'] { width: 36px; height: 32px; padding: 0; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); }.color-input input[type='text'] { min-width: 0; width: 100%; background: var(--surface); border: 1px solid var(--line); border-radius: 8px; padding: 4px 8px; }.text-button { align-self: flex-start; color: var(--accent); font-size: 11px; padding: 4px 0; }.settings-card label output { color: var(--ink); font-variant-numeric: tabular-nums; float: right; }.settings-card input[type='range'] { accent-color: var(--accent); width: 100%; }.type-preview { border-top: 1px solid var(--line); padding-top: 16px; margin: 0; font-size: 16px; }.type-preview span { display: block; color: var(--muted); margin-top: 8px; font-size: 12px; }.switch-setting { display: flex !important; flex-direction: row !important; align-items: center; justify-content: space-between; gap: 16px; }.switch-setting > span { display: flex; flex-direction: column; gap: 4px; }.switch-setting strong { color: var(--ink); font-size: 12px; }.switch-setting small { color: var(--muted); font-size: 10px; }.switch-setting input { flex-shrink: 0; width: 32px; height: 20px; accent-color: var(--accent); }.provider-tabs, .rule-tabs { display: flex; gap: 4px; flex-wrap: wrap; }.provider-tabs button, .rule-tabs button { padding: 4px 8px; border-radius: 8px; color: var(--muted); font-size: 11px; }.provider-tabs button.is-active, .rule-tabs button.is-active { background: var(--accent-soft); color: var(--accent); }.provider-editor, .rule-editor { display: flex; flex-direction: column; gap: 16px; }.model-search { display: grid; grid-template-columns: 1fr 1fr auto; gap: 8px; }.model-list { display: flex; flex-direction: column; gap: 4px; }.model-row { background: var(--surface); border: 1px solid var(--line); border-radius: 8px; }.model-row summary { padding: 8px 12px; }.model-row summary label { display: flex; align-items: center; gap: 8px; font-size: 11px; }.model-row.is-enabled summary { color: var(--accent); }.model-params { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px; border-top: 1px solid var(--line); padding: 12px; }.model-params label { display: flex; flex-direction: column; gap: 4px; font-size: 9px; color: var(--muted); }.model-params .vision-check { flex-direction: row; align-items: center; }.feature-binding { border-top: 1px solid var(--line); padding-top: 12px; display: flex; flex-direction: column; gap: 12px; }.binding-select { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }.backfill-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 10px; color: var(--muted); }.backfill-row .btn { font-size: 10px; }.trial-result { padding: 12px; border: 1px solid var(--line); background: var(--surface); border-radius: 8px; }.trial-result > div { display: flex; gap: 8px; justify-content: space-between; font-size: 11px; }.trial-result span { color: var(--muted); }.trial-result pre { white-space: pre-wrap; text-wrap: pretty; font-family: inherit; font-size: 12px; line-height: 1.7; }.save-ai-bar { display: flex; align-items: center; justify-content: flex-end; gap: 12px; }.save-ai-bar span { font-size: 10px; color: var(--muted); }.form-status { margin: 0; font-size: 11px; color: var(--muted); }.error-text, .warning-card { color: var(--danger); font-size: 11px; }.warning-card { padding: 12px; border: 1px solid var(--danger-border); border-radius: 8px; background: var(--danger-bg); margin: 0; }.plugin-card { border: 1px solid var(--line); border-radius: 12px; padding: 16px; display: flex; flex-direction: column; gap: 10px; background: var(--surface); }.plugin-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }.plugin-title { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; min-width: 0; }.plugin-title strong { font-size: 13px; }.plugin-title small { width: 100%; color: var(--muted); font-size: 10px; overflow-wrap: anywhere; }.plugin-switch { flex-shrink: 0; }.plugin-switch input { width: 32px; height: 20px; accent-color: var(--accent); }.state-chip.is-warn { background: var(--warn-bg); color: var(--warn); }.plugin-perms { display: flex; flex-wrap: wrap; gap: 4px; }.perm-tag { padding: 2px 8px; border-radius: 9999px; background: var(--accent-soft); color: var(--accent); font-size: 10px; font-family: ui-monospace, monospace; }.plugin-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; border-top: 1px solid var(--line-subtle); padding-top: 10px; }.plugin-uninstall-data { display: flex; align-items: center; gap: 6px; font-size: 11px; color: var(--ink); }.plugin-approval-dialog { width: min(480px, calc(100vw - 48px)); border-radius: 16px; }.plugin-approval-body { padding: 24px; display: flex; flex-direction: column; gap: 14px; }.plugin-approval-body h3 { margin: 0; font-size: 15px; }.plugin-approval-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; }.plugin-approval-list li { display: flex; flex-direction: column; gap: 2px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); font-size: 11px; }.plugin-approval-list li strong { font-family: ui-monospace, monospace; color: var(--accent); }.plugin-approval-list li span { color: var(--muted); line-height: 1.6; }.line-entry-row { display: grid; grid-template-columns: minmax(150px, 1.2fr) auto minmax(130px, .8fr) minmax(130px, .8fr) minmax(170px, 1fr) auto; align-items: end; gap: 10px; padding: 12px; border: 1px solid var(--line); border-radius: 12px; background: var(--surface); }.line-entry-row label { display: flex; flex-direction: column; gap: 6px; color: var(--muted); font-size: 11px; }.line-entry-switch { flex-direction: row !important; align-items: center; gap: 10px !important; }.line-entry-switch strong { color: var(--ink); font-size: 12px; }.line-entry-switch small { color: var(--muted); font-size: 10px; overflow-wrap: anywhere; }.line-entry-order { display: flex; gap: 6px; }.accent-swatches { display: flex; gap: 4px; padding-bottom: 4px; }.accent-swatches button { width: 18px; height: 18px; border-radius: 50%; border: 1px solid var(--line); cursor: pointer; padding: 0; }
@media (max-width: 680px) { .settings-shell { grid-template-columns: 52px minmax(0, 1fr); }.settings-nav { padding: 12px 4px; }.settings-nav header { padding: 4px; }.settings-nav header div, .settings-version, .settings-nav > button { font-size: 0; }.settings-nav > button { justify-content: center; padding: 12px 4px; }.settings-body { padding: 16px; }.settings-top { padding: 16px; }.theme-grid { grid-template-columns: 1fr 1fr; }.settings-card { padding: 16px; }.form-grid, .color-grid, .model-params { grid-template-columns: 1fr; }.span-2 { grid-column: auto; } }
</style>
