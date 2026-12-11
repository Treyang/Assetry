<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { assetryClient, EMPTY_PREFERENCES, normalizeNotchLine, notchLineEntryEnabled, notchLineEntryStyle } from '../api/client'
import type {
  AIEnabledModel, AIProviderPresetDTO, AISettings, AIRuleTrialResult,
  BridgeStatusDTO, CaptureStatusDTO, EmbeddingStatusDTO, ItemGroupDTO, MountDTO, NotchEntryDescriptorDTO, PluginInfoDTO, PreferencesDTO, TileSkin, TileSize,
} from '../types/ipc'
import { ACCENT_TONES, ACCENT_TONE_LABELS, AVATAR_TONES, resolveTheme } from '../utils/theme'
import { useNativeDialog } from '../utils/dialog'
import { permissionLabel, pluginNeedsApproval } from '../utils/pluginSlot'
import IconSvg from './IconSvg.vue'
import MagneticSlider from './MagneticSlider.vue'
const props = defineProps<{ open: boolean; initialSection?: string; mounts: MountDTO[]; hubDataDir: string; libraryReadOnly: boolean; groups: ItemGroupDTO[] }>()
const emit = defineEmits<{ close: []; toast: [message: string]; changed: []; 'preferences-saved': [preferences: PreferencesDTO] }>()
const { dialogRef, outsideDown, outsideUp } = useNativeDialog(() => props.open)
type Section = 'general' | 'appearance' | 'notch' | 'models' | 'plugins'
const section = ref<Section>('general')
const sectionDirection = ref<'forward' | 'back'>('forward')
function selectSection(next: Section) {
  if (section.value !== next) flushPrefs()
  sectionDirection.value = sections.findIndex((item) => item.id === next) >= sections.findIndex((item) => item.id === section.value) ? 'forward' : 'back'
  section.value = next
}
const sections = [{ id: 'general', label: '通用', icon: 'settings' }, { id: 'appearance', label: '外观', icon: 'palette' }, { id: 'notch', label: '顶部小窗', icon: 'sidebar' }, { id: 'plugins', label: '插件', icon: 'grid' }, { id: 'models', label: '模型与规则', icon: 'model' }] as const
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
const aiPresets = ref<AIProviderPresetDTO[]>([])
const embeddingStatus = ref<EmbeddingStatusDTO | null>(null)
const embeddingBusy = ref(false)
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
  if (captureStatus.value.conflictKind === 'tendedero_running') return '检测到 Tendedero 正在运行'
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
    emit('toast', captureStatus.value.active ? '已接管截图，退出时自动还原' : (captureStatus.value.conflictMessage || '未接管，请查看下方状态'))
    emit('changed')
  } catch (error) { emit('toast', error instanceof Error ? error.message : '接管失败') }
  finally { captureBusy.value = false }
}
async function restoreCaptureNow() {
  if (captureBusy.value) return
  captureBusy.value = true
  try {
    captureStatus.value = await assetryClient.restoreScreencaptureNow()
    emit('toast', '已还原系统截图位置')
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
/** 外观只读归一视图：兼容旧四预设，绝不在 getter 内修改 preferences。 */
const appearance = computed(() => resolveTheme(preferences.value))
const themeMode = computed<PreferencesDTO['themeMode']>({
  get: () => appearance.value.mode,
  set: (value) => { if (value) { preferences.value.themeMode = value; schedulePrefs() } },
})
const themeModeRef = ref<HTMLElement | null>(null)
const themeModePillStyle = ref<Record<string, string> | null>(null)
async function measureThemeModePill() {
  const container = themeModeRef.value
  if (!container) { themeModePillStyle.value = null; return }
  await nextTick()
  const active = container.querySelector<HTMLElement>('button[aria-pressed="true"]')
  if (!active) { themeModePillStyle.value = null; return }
  const box = container.getBoundingClientRect()
  const rect = active.getBoundingClientRect()
  themeModePillStyle.value = {
    width: `${rect.width}px`,
    height: `${rect.height}px`,
    transform: `translateX(${rect.left - box.left + container.scrollLeft}px)`,
    top: `${rect.top - box.top + container.scrollTop}px`,
  }
}
watch(themeMode, () => void measureThemeModePill(), { immediate: true })
watch(() => [props.open, section.value] as const, () => void measureThemeModePill())
const accentTone = computed({
  get: () => (ACCENT_TONES as readonly string[]).includes(appearance.value.accentTone) ? appearance.value.accentTone : 'custom',
  set: (value: string) => {
    preferences.value.accentTone = value
    if (value !== 'custom') preferences.value.accentHex = ''
    else if (!/^#[0-9a-f]{6}$/i.test(preferences.value.accentHex ?? '')) preferences.value.accentHex = '#0078D6'
    schedulePrefs()
  },
})
const customAccentHex = computed({
  get: () => /^#[0-9a-f]{6}$/i.test(preferences.value.accentHex ?? '') ? preferences.value.accentHex! : '#0078D6',
  set: (value: string) => {
    if (!/^#[0-9a-f]{6}$/i.test(value)) return
    preferences.value.accentTone = 'custom'
    preferences.value.accentHex = value.toUpperCase()
    schedulePrefs()
  },
})
function setCustomAccent(value: string) {
  if (!/^#[0-9a-f]{6}$/i.test(value)) return
  preferences.value.accentTone = 'custom'
  preferences.value.accentHex = value.toUpperCase()
  schedulePrefs()
}
function updateViewPreference(patch: Pick<PreferencesDTO, 'gridView'> | Pick<PreferencesDTO, 'gridDensity'> | Pick<PreferencesDTO, 'showCardTitles'>) {
  Object.assign(preferences.value, patch)
  schedulePrefs()
}
function resetAppearance() {
  Object.assign(preferences.value, { themeMode: 'system', accentTone: 'blue', accentHex: '', fontFamily: '', fontSizePx: 13, fontScale: 1, gridView: 'masonry', gridDensity: .5, showCardTitles: true })
  schedulePrefs()
}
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
function applyProviderPreset(preset: AIProviderPresetDTO) {
  const id = `p_${crypto.randomUUID().replaceAll('-', '').slice(0, 8)}`
  ai.value.providers.push({
    id,
    name: preset.name,
    kind: preset.kind || 'openai_compat',
    base_url: preset.baseUrl,
    api_key: '',
    timeout_sec: 30,
    models: { fetched_at: 0, ids: [], base_url: preset.baseUrl },
    enabled_models: [],
  })
  providerId.value = id
  confirmRemoveProvider.value = false
  status.provider = preset.requiresApiKey ? `已按「${preset.name}」填充，请补充 API Key 后拉取模型。` : `已按「${preset.name}」填充，本机免 Key，可直接点击拉取模型。`
}
async function refreshEmbeddingStatus() {
  try { embeddingStatus.value = await assetryClient.getEmbeddingStatus() } catch { /* 静默保留上次状态 */ }
}
async function rebuildEmbeddings() {
  if (props.libraryReadOnly || embeddingBusy.value) return
  embeddingBusy.value = true
  status.embedding = ''
  try {
    await assetryClient.rebuildEmbeddings()
    status.embedding = '已清空旧向量并启动后台重建'
    emit('toast', status.embedding)
    await refreshEmbeddingStatus()
  } catch (error) {
    status.embedding = error instanceof Error ? error.message : '重建语义索引失败'
    emit('toast', status.embedding)
  } finally { embeddingBusy.value = false }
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
  emit('toast', '已隐藏条目会重新显示')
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
    aiPresets.value = await assetryClient.getAIProviderPresets().catch(() => [])
    void refreshEmbeddingStatus()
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
    <div class="settings-shell"><nav class="settings-nav" aria-label="设置分区"><header><span class="settings-mark"><IconSvg name="logo" :size="20" /></span><div><h1 id="settings-title">设置</h1><span>assetry · 本机偏好</span></div></header><button v-for="item in sections" :key="item.id" type="button" :class="{ 'is-active': section === item.id }" :aria-current="section === item.id ? 'page' : undefined" @click="selectSection(item.id)"><IconSvg :name="item.icon" />{{ item.label }}</button><span class="settings-version">{{ preferences.appVersion ? `assetry ${preferences.appVersion}` : '本地优先 · 零账号' }}</span></nav>
      <div class="settings-content"><header class="settings-top"><div><h2>{{ sections.find((item) => item.id === section)?.label }}</h2><p>{{ { general: '本地档案、数据目录与扩展连接', appearance: '一套顺手的工作环境，实时生效', notch: '屏幕顶部小窗：常驻入口与最新条目', plugins: '本地插件、权限确认与启停', models: '提供方、模型池与可确认的内容规则' }[section] }}</p></div><button type="button" class="icon-btn" aria-label="关闭设置" @click="emit('close')"><IconSvg name="close" /></button></header>
        <div :key="section" class="settings-body scroller ds-stagger" :class="`section-enter-${sectionDirection}`">
          <template v-if="section === 'general'">
            <section class="settings-card profile-card"><div class="profile-preview"><span class="profile-avatar" :style="{ backgroundColor: AVATAR_TONES.find((tone) => tone.key === preferences.avatarTone)?.color ?? '#b9654d' }">{{ initials }}</span><div><h3>本地账户档案</h3><p>仅用于本机展示，不上传云端。</p></div></div><div class="avatar-tones"><label v-for="tone in AVATAR_TONES" :key="tone.key" :class="{ 'is-active': preferences.avatarTone === tone.key }"><input v-model="preferences.avatarTone" type="radio" :value="tone.key" class="sr-only" @change="schedulePrefs" /><i :style="{ backgroundColor: tone.color }" />{{ tone.label }}</label></div><div class="form-grid"><label>显示名称<input v-model="preferences.displayName" autocomplete="name" @input="schedulePrefs" /></label><label>首字缩写<input v-model="preferences.initials" maxlength="2" @input="schedulePrefs" /></label><label>身份 / 副标题<input v-model="preferences.role" @input="schedulePrefs" /></label><label>邮箱<input v-model="preferences.email" type="email" autocomplete="email" @input="schedulePrefs" /></label><label class="span-2">个人简介<textarea v-model="preferences.bio" maxlength="200" rows="3" @input="schedulePrefs" /></label></div></section>
            <section class="settings-card"><div class="card-title"><div><h3>数据目录</h3><p>统一索引、每日备份与内置收件箱。</p></div><span class="state-chip">{{ libraryReadOnly ? '只读保护' : '已连接' }}</span></div><code class="path-box">{{ hubDataDir || '尚未连接' }}</code><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || busy" @click="migrateHub"><IconSvg name="move" />迁移数据目录…</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="exportData('markdown')"><IconSvg name="download" />导出收藏夹 Markdown</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="exportData('json')"><IconSvg name="download" />导出元数据 JSON</button></div><p class="card-note">迁移会逐个校验文件；目标文件夹须为空。</p></section>
            <section class="settings-card"><div class="card-title"><div><h3>浏览器扩展桥接</h3><p>只监听本机回环地址 127.0.0.1。</p></div><span class="bridge-dot" :class="{ 'is-online': bridge.running }" /></div><dl class="status-grid"><div><dt>监听状态</dt><dd>{{ bridge.running ? '运行中' : '未启动' }}</dd></div><div><dt>端口</dt><dd>{{ bridge.port || '—' }}</dd></div><div><dt>已配对扩展</dt><dd>{{ bridge.pairedCount }} 个</dd></div></dl><p v-if="bridge.errorText" class="error-text">{{ bridge.errorText }}</p><button type="button" class="btn btn-danger-quiet" :disabled="busy || !bridge.pairedCount" @click="revoke">撤销全部配对</button></section>
          </template>
          <template v-else-if="section === 'appearance'">
            <section class="settings-card"><div class="card-title"><div><h3>外观</h3><p>浅色、深色，15 种强调色。</p></div><button type="button" class="text-button" @click="resetAppearance">恢复默认</button></div><div class="setting-row"><span><strong>明暗模式</strong><small>跟随系统自动匹配 macOS 外观。</small></span><div ref="themeModeRef" class="theme-mode-control ds-segments" role="group" aria-label="明暗模式"><span v-if="themeModePillStyle" class="ds-segment-pill" aria-hidden="true" :style="themeModePillStyle" /><button v-for="mode in [{ value: 'system', label: '跟随系统' }, { value: 'light', label: '浅色' }, { value: 'dark', label: '深色' }]" :key="mode.value" type="button" :class="{ 'is-active': themeMode === mode.value }" :aria-pressed="themeMode === mode.value" @click="themeMode = mode.value as 'system' | 'light' | 'dark'">{{ mode.label }}</button></div></div><div class="setting-row accent-setting"><span><strong>强调色</strong><small>应用于选中、焦点与主要操作。</small></span><div class="accent-picker"><div class="accent-grid" role="group" aria-label="Pond 15 色强调色"><button v-for="tone in ACCENT_TONES" :key="tone" type="button" class="accent-dot" :style="{ backgroundColor: `var(--ds-${tone})` }" :class="{ 'is-active': accentTone === tone }" :aria-label="ACCENT_TONE_LABELS[tone]" :aria-pressed="accentTone === tone" @click="accentTone = tone"><IconSvg v-if="accentTone === tone" name="check" :size="10" /></button><button type="button" class="accent-dot custom-tone" :class="{ 'is-active': accentTone === 'custom' }" :style="{ backgroundColor: customAccentHex }" aria-label="自定义强调色" :aria-pressed="accentTone === 'custom'" @click="accentTone = 'custom'"><IconSvg v-if="accentTone === 'custom'" name="check" :size="10" /></button></div><div class="custom-color"><input v-model="customAccentHex" type="color" aria-label="选择自定义强调色" /><input :value="preferences.accentHex" type="text" aria-label="自定义强调色 Hex" maxlength="7" pattern="#[0-9A-Fa-f]{6}" @change="setCustomAccent(($event.target as HTMLInputElement).value)" /></div></div></div></section>
            <section class="settings-card"><h3>字体与字号</h3><div class="setting-row"><label for="appearance-font">界面字体</label><select id="appearance-font" v-model="preferences.fontFamily" @change="schedulePrefs"><option value="">默认字体</option><option value="SF Pro Text">SF Pro Text</option><option value="PingFang SC">PingFang SC</option><option value="Hiragino Sans GB">Hiragino Sans GB</option><option value="Noto Sans CJK SC">Noto Sans CJK SC</option><option value="Menlo">Menlo</option></select></div><div class="setting-row"><label for="appearance-size">基准字号</label><div class="range-control"><MagneticSlider id="appearance-size" :model-value="preferences.fontSizePx" :min="10" :max="18" :step="1" :default-value="13" label="基准字号" :value-label="`${preferences.fontSizePx} px`" show-readout @update:model-value="preferences.fontSizePx = $event; schedulePrefs()" /></div></div><p class="type-preview">好记性，不如 assetry。<span>The quick brown fox jumps over the lazy dog.</span></p></section>
            <section class="settings-card"><h3>画廊默认视图</h3><div class="setting-row"><label for="appearance-grid">默认视图</label><select id="appearance-grid" :value="preferences.gridView ?? 'masonry'" @change="updateViewPreference({ gridView: ($event.target as HTMLSelectElement).value as 'masonry' | 'grid' | 'justified' | 'list' })"><option value="masonry">瀑布流</option><option value="grid">等格</option><option value="justified">等高</option><option value="list">列表</option></select></div><div class="setting-row"><label for="appearance-density">默认密度</label><div class="range-control"><MagneticSlider id="appearance-density" :model-value="preferences.gridDensity ?? .5" :min="0" :max="1" :step="0.01" :default-value="0.5" label="默认密度" :value-label="`${Math.round((preferences.gridDensity ?? .5) * 100)}%`" show-readout @update:model-value="updateViewPreference({ gridDensity: $event })" /></div></div><div class="setting-row"><span><strong>显示卡片标题</strong><small>画廊下方展示标题与摘要信息。</small></span><input type="checkbox" role="switch" aria-label="默认显示卡片标题" :checked="preferences.showCardTitles ?? true" @change="updateViewPreference({ showCardTitles: ($event.target as HTMLInputElement).checked })" /></div></section>
          </template>
          <template v-else-if="section === 'notch'">
            <section class="settings-card"><h3>顶部小窗</h3><label class="switch-setting"><span><strong>显示顶部小窗</strong><small>在屏幕顶部显示小窗。</small></span><input v-model="preferences.notchEnabled" type="checkbox" role="switch" @change="schedulePrefs" /></label><label class="switch-setting"><span><strong>悬停自动展开</strong><small>关闭后可点击顶部药丸展开。</small></span><input v-model="preferences.notchHoverExpand" type="checkbox" role="switch" @change="schedulePrefs" /></label><label>悬停展开延迟 <output>{{ preferences.notchHoverDelayMs }} ms</output><MagneticSlider :model-value="preferences.notchHoverDelayMs" :min="0" :max="800" :step="20" :default-value="200" label="悬停展开延迟" @update:model-value="preferences.notchHoverDelayMs = $event; schedulePrefs()" /></label></section>
            <section class="settings-card"><div class="card-title"><div><h3>自动保存截图</h3><p>截图保存到 screenshots/ 并自动识别文字；退出时还原系统设置。</p></div><span class="state-chip">{{ captureStateText }}</span></div><dl class="status-grid"><div><dt>接管状态</dt><dd>{{ captureStateText }}</dd></div><div><dt>截屏落盘路径</dt><dd><code>{{ captureStatus.targetDir || '—' }}</code></dd></div><div><dt>接管前原位置</dt><dd>{{ captureStatus.originalLocation || '系统默认（桌面）' }}</dd></div></dl><p v-if="captureStatus.conflictMessage" class="error-text">{{ captureStatus.conflictMessage }}</p><label class="switch-setting"><span><strong>启动自动接管截屏</strong><small>打开软件时自动接管截图；与 Tendedero 同时运行时只提示。</small></span><input v-model="captureAutoTakeover" type="checkbox" role="switch" @change="onCaptureToggle" /></label><div class="button-row"><button v-if="captureStatus.conflictKind === 'tendedero_running'" type="button" class="btn btn-primary" :disabled="captureBusy" @click="takeoverNow(false)">已退出 Tendedero，立即接棒</button><button v-else-if="captureStatus.conflictKind === 'custom_location'" type="button" class="btn btn-primary" :disabled="captureBusy" @click="takeoverNow(true)">确认接管</button><button v-else type="button" class="btn btn-subtle" :disabled="captureBusy" @click="takeoverNow(false)">重试接棒</button><button type="button" class="btn btn-danger-quiet" :disabled="captureBusy || (!captureStatus.active && !captureStatus.hasBackupLock)" @click="restoreCaptureNow">立即还原系统截图位置</button></div><p class="card-note">开启系统浮动缩略图时，截图可能延迟约 5 秒落盘。</p></section>
            <section class="settings-card"><div class="card-title"><div><h3>居中常驻入口</h3><p>入口排序与样式对全部入口生效。</p></div><span class="state-chip">{{ orderedLineEntries.length }} 个入口</span></div><p v-if="!orderedLineEntries.length" class="empty-copy">暂无可用入口。</p><div v-for="(desc, index) in orderedLineEntries" :key="desc.key" class="line-entry-row">
              <label class="switch-setting line-entry-switch"><input type="checkbox" role="switch" :checked="lineEntryEnabled(desc.key)" @change="setLineEntryEnabled(desc.key, ($event.target as HTMLInputElement).checked)" /><span><strong>{{ desc.title || desc.key }}</strong><small>{{ desc.key }}<template v-if="desc.source === 'plugin'"> · 插件</template><template v-if="typeof desc.badge === 'number'"> · 角标 {{ desc.badge }}</template></small></span></label>
              <div class="line-entry-order"><button type="button" class="btn btn-subtle" :disabled="index === 0" @click="moveLineEntry(index, -1)">上移</button><button type="button" class="btn btn-subtle" :disabled="index === orderedLineEntries.length - 1" @click="moveLineEntry(index, 1)">下移</button></div>
              <label>尺寸<select :value="lineEntryStyle(desc).size" @change="setLineEntryStyle(desc.key, { size: ($event.target as HTMLSelectElement).value as TileSize })"><option v-for="opt in TILE_SIZE_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label>
              <label>皮肤<select :value="lineEntryStyle(desc).skin" @change="setLineEntryStyle(desc.key, { skin: ($event.target as HTMLSelectElement).value as TileSkin })"><option v-for="opt in TILE_SKIN_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label>
              <label>强调色<span class="color-input"><input type="color" :value="lineEntryStyle(desc).accent || '#C66142'" @input="setLineEntryStyle(desc.key, { accent: ($event.target as HTMLInputElement).value.toUpperCase() })" /><input type="text" placeholder="#C66142" pattern="#[0-9A-Fa-f]{6}" :value="lineEntryStyle(desc).accent" @change="setLineEntryStyle(desc.key, { accent: ($event.target as HTMLInputElement).value.toUpperCase() })" /></span></label>
              <div class="accent-swatches"><button v-for="hex in ACCENT_PRESETS" :key="hex" type="button" :style="{ backgroundColor: hex }" :aria-label="`强调色 ${hex}`" @click="setLineEntryStyle(desc.key, { accent: hex })" /></div>
            </div></section>
            <section class="settings-card"><h3>右区动态项</h3><div class="form-grid"><label>默认尺寸<select v-model="defaultItemSize" @change="schedulePrefs"><option v-for="opt in TILE_SIZE_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label><label>默认皮肤<select v-model="defaultItemSkin" @change="schedulePrefs"><option v-for="opt in TILE_SKIN_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select></label></div><p class="card-note">最新收容与截图自动显示在右区；已固定 {{ notchLine.pins.length }} 项 · 已隐藏 {{ notchLine.dismissed.length }} 项。点「×」只隐藏，不删文件。</p><div class="button-row"><button type="button" class="btn btn-subtle" @click="resetDismissedFromLine">恢复已隐藏条目</button></div></section>
            <section class="settings-card"><h3>面板模块</h3><label class="switch-setting"><span><strong>快记</strong><small>直接记录文本或链接。</small></span><input v-model="preferences.notchShowQuickText" type="checkbox" role="switch" @change="schedulePrefs" /></label><label class="switch-setting"><span><strong>整理条</strong><small>拖入后可快捷整理。</small></span><input v-model="preferences.notchShowOrganize" type="checkbox" role="switch" @change="schedulePrefs" /></label></section>
            <section class="settings-card"><h3>默认拖入落点</h3><label>文件夹<select v-model="preferences.defaultDropMountUid" @change="schedulePrefs"><option value="">内置收件箱</option><option v-for="mount in writableMounts" :key="mount.uid" :value="mount.uid">{{ mount.name }}</option></select></label><p class="card-note">只列出在线且可写的文件夹。</p></section>
          </template>
          <template v-else-if="section === 'plugins'">
            <section class="settings-card"><div class="card-title"><div><h3>本地插件</h3><p>插件在沙箱中运行，只能访问授权数据，不能联网或删除文件。</p></div><button type="button" class="btn btn-subtle" :disabled="pluginsBusy" @click="rescanPlugins"><IconSvg name="refresh" />重新扫描插件</button></div><p v-if="status.plugins" class="form-status">{{ status.plugins }}</p><p v-if="!plugins.length" class="empty-copy">尚未发现插件。把插件文件夹放进数据目录的 .assetry/plugins/ 后点「重新扫描插件」。</p><div v-for="plugin in plugins" :key="plugin.id" class="plugin-card"><div class="plugin-head"><div class="plugin-title"><strong>{{ plugin.name || plugin.id }}</strong><span class="state-chip">{{ plugin.source === 'builtin' ? '内置' : '外部' }}</span><span v-if="plugin.needsReapproval" class="state-chip is-warn">待重新确认权限</span><small>{{ plugin.id }} · v{{ plugin.version || '—' }}</small></div><label class="switch-setting plugin-switch"><span class="sr-only">启用 {{ plugin.name || plugin.id }}</span><input type="checkbox" role="switch" :checked="plugin.enabled" :disabled="pluginsBusy || Boolean(plugin.loadError)" @change="togglePlugin(plugin, ($event.target as HTMLInputElement).checked)" /></label></div><p v-if="plugin.description" class="card-note">{{ plugin.description }}</p><p v-if="plugin.loadError" class="error-text">加载失败：{{ plugin.loadError }}</p><div v-if="plugin.permissions.length" class="plugin-perms"><span v-for="perm in plugin.permissions" :key="perm" class="perm-tag" :title="permissionLabel(perm)">{{ perm }}</span></div><p v-for="warning in plugin.warnings ?? []" :key="warning" class="card-note">{{ warning }}</p><div v-if="plugin.source === 'external'" class="plugin-actions"><template v-if="uninstallTargetId !== plugin.id"><button type="button" class="btn btn-danger-quiet" :disabled="pluginsBusy" @click="uninstallTargetId = plugin.id; uninstallRemoveData = false">卸载</button></template><template v-else><label class="plugin-uninstall-data"><input v-model="uninstallRemoveData" type="checkbox" />同时清除插件私有数据</label><span class="card-note">卸载只移走插件本体到废纸篓，收藏夹与文件夹里的正式文件不受影响。</span><button type="button" class="btn btn-danger" :disabled="pluginsBusy" @click="confirmUninstall">确认卸载</button><button type="button" class="btn btn-subtle" @click="uninstallTargetId = ''">取消</button></template></div><p v-else class="card-note">内置插件不可卸载（可停用）。</p></div></section>
          </template>
          <template v-else>
            <p v-if="aiWarning" class="warning-card" role="alert">{{ aiWarning }}</p>
            <section class="settings-card"><div class="card-title"><div><h3>模型提供方</h3><p>支持 OpenAI 兼容 API 与本机 Ollama / LM Studio。密钥仅存本机。</p></div><button type="button" class="btn btn-subtle" @click="newProvider"><IconSvg name="plus" />添加提供方</button></div><div v-if="aiPresets.length" class="preset-bar"><span class="preset-label">一键预设</span><button v-for="preset in aiPresets" :key="preset.id" type="button" class="btn btn-subtle preset-btn" :title="preset.description" @click="applyProviderPreset(preset)">{{ preset.name }}</button></div><div v-if="ai.providers.length" class="provider-tabs"><button v-for="item in ai.providers" :key="item.id" type="button" :class="{ 'is-active': providerId === item.id }" @click="providerId = item.id; confirmRemoveProvider = false; status.provider = ''">{{ item.name || item.id }}</button></div><div v-if="provider" class="provider-editor"><div class="form-grid"><label>名称<input v-model="provider.name" /></label><label>超时（秒）<input v-model.number="provider.timeout_sec" type="number" min="1" max="120" /></label><label class="span-2">Base URL<input v-model="provider.base_url" type="url" placeholder="https://api.example.com/v1" /></label><label class="span-2">API Key<input v-model="provider.api_key" type="password" autocomplete="current-password" placeholder="本机 Ollama / LM Studio 可留空" /></label></div><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="busy" @click="testProvider">测试连通</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="fetchModels">拉取模型</button><button v-if="!confirmRemoveProvider" type="button" class="btn btn-danger-quiet" @click="confirmRemoveProvider = true">删除提供方</button><button v-else type="button" class="btn btn-danger" @click="removeProvider">确认删除并清除绑定</button></div><p v-if="status.provider" class="form-status">{{ status.provider }}</p></div><p v-else class="empty-copy">点上方预设或「添加提供方」，拉取模型列表后勾选。</p></section>
            <section v-if="provider" class="settings-card"><div class="card-title"><div><h3>启用模型池</h3><p>勾选模型并设置单模型参数。</p></div><span class="state-chip">{{ provider.enabled_models?.length ?? 0 }} 个启用</span></div><div class="model-search"><input v-model="modelSearch" type="search" placeholder="筛选模型 ID" aria-label="筛选模型" /><input v-model="customModelId" placeholder="手动输入模型 ID" aria-label="手动模型 ID" /><button type="button" class="btn btn-subtle" :disabled="!customModelId.trim() || isEnabled(customModelId.trim())" @click="addCustomModel">添加</button></div><div v-if="modelChoices.length" class="model-list"><details v-for="id in modelChoices" :key="id" class="model-row" :class="{ 'is-enabled': isEnabled(id) }"><summary><label><input type="checkbox" :checked="isEnabled(id)" @change="toggleModel(id)" />{{ enabledModel(id).alias || id }}</label></summary><div v-if="isEnabled(id)" class="model-params"><label>别名<input :value="enabledModel(id).alias" @input="updateModel(id, { alias: ($event.target as HTMLInputElement).value })" /></label><label>上下文<input type="number" min="1024" max="2000000" :value="enabledModel(id).context_window" @change="updateModel(id, { context_window: Number(($event.target as HTMLInputElement).value) })" /></label><label>最大输出<input type="number" min="64" max="65536" :value="enabledModel(id).max_output_tokens" @change="updateModel(id, { max_output_tokens: Number(($event.target as HTMLInputElement).value) })" /></label><label>思考强度<select :value="enabledModel(id).reasoning_effort" @change="updateModel(id, { reasoning_effort: ($event.target as HTMLSelectElement).value })"><option value="">默认</option><option value="off">关闭</option><option value="low">低</option><option value="medium">中</option><option value="high">高</option><option value="xhigh">极高</option></select></label><label>温度<input type="number" min="0" max="2" step="0.1" :value="enabledModel(id).temperature" @change="updateModel(id, { temperature: Number(($event.target as HTMLInputElement).value) })" /></label><label class="vision-check"><input type="checkbox" :checked="enabledModel(id).supports_vision" @change="updateModel(id, { supports_vision: ($event.target as HTMLInputElement).checked })" />支持视觉</label></div></details></div><p v-else class="empty-copy">先拉取模型，或手动输入模型 ID。</p></section>
            <section class="settings-card"><h3>功能绑定</h3><div v-for="binding in [{ id: 'title_summary', title: '标题与概要', desc: '收藏夹标题、完整概要与 OCR 上下文。' }, { id: 'summarize', title: '内容总结', desc: '检查器与文档工作台按需总结（未设时回落标题与概要）。' }, { id: 'translate', title: '智能翻译', desc: '自动识别中英互译或指定目标语言（未设时回落标题与概要）。' }, { id: 'key_points', title: '提炼要点', desc: '结构化关键结论与待办提炼（未设时回落标题与概要）。' }, { id: 'distill', title: '内容蒸馏', desc: '规则未绑定模型时的默认模型。' }, { id: 'embedding', title: '语义嵌入（可选）', desc: '优先走 Ollama/API /v1/embeddings；关闭或留空时自动用 macOS 原生嵌入。' }]" :key="binding.id" class="feature-binding"><label class="switch-setting"><span><strong>{{ binding.title }}</strong><small>{{ binding.desc }}</small></span><input type="checkbox" role="switch" :checked="feature(binding.id).enabled" @change="setFeature(binding.id, { enabled: ($event.target as HTMLInputElement).checked })" /></label><div class="binding-select"><select :value="feature(binding.id).provider_id" aria-label="选择提供方" @change="setFeature(binding.id, { provider_id: ($event.target as HTMLSelectElement).value, model: '' })"><option value="">未选择提供方</option><option v-for="item in ai.providers" :key="item.id" :value="item.id">{{ item.name }}</option></select><select :value="feature(binding.id).model" aria-label="选择模型" @change="setFeature(binding.id, { model: ($event.target as HTMLSelectElement).value })"><option value="">未选择模型</option><option v-for="id in modelOptions(feature(binding.id).provider_id, feature(binding.id).model)" :key="id" :value="id">{{ id }}</option></select></div></div><div class="backfill-row"><span>补生成进度：{{ aiProgress.done }} / {{ aiProgress.total }}<template v-if="aiProgress.failed"> · 失败 {{ aiProgress.failed }}</template></span><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || busy || aiProgress.running" @click="backfill">一键补生成收藏夹摘要</button></div></section>
            <section class="settings-card"><div class="card-title"><div><h3>语义搜索</h3><p>语义索引由系统模型自动生成；未配置远程模型时自动切换。</p></div><span class="state-chip">{{ embeddingStatus?.running ? '索引中' : '就绪' }}</span></div><dl class="status-grid"><div><dt>文本嵌入</dt><dd>{{ embeddingStatus?.textModel || 'swift:nl-contextual' }}</dd></div><div><dt>图片特征</dt><dd>{{ embeddingStatus?.imageModel || 'swift:vn-featureprint' }}</dd></div><div><dt>已索引条目</dt><dd>{{ embeddingStatus ? `${embeddingStatus.indexed} / ${embeddingStatus.total}` : '—' }}</dd></div></dl><p v-if="embeddingStatus?.lastError" class="error-text">{{ embeddingStatus.lastError }}</p><p v-if="status.embedding" class="form-status">{{ status.embedding }}</p><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="embeddingBusy" @click="refreshEmbeddingStatus"><IconSvg name="refresh" />刷新状态</button><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || embeddingBusy" @click="rebuildEmbeddings">重建语义索引</button></div></section>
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
      <p class="card-note">插件无法访问网络与本地文件，拒绝后保持停用。</p>
      <ul class="plugin-approval-list"><li v-for="perm in approvalPlugin.permissions" :key="perm"><strong>{{ perm }}</strong><span>{{ permissionLabel(perm) }}</span></li></ul>
      <p v-if="approvalPlugin.assetsWrite" class="card-note">写入范围：{{ approvalPlugin.assetsWrite.targets.join('、') }}；文件类型：{{ approvalPlugin.assetsWrite.kinds.join('、') }}。</p>
      <div class="button-row"><button type="button" class="btn btn-primary" :disabled="pluginsBusy" @click="approvePlugin">允许并启用</button><button type="button" class="btn btn-subtle" @click="approvalPlugin = null">取消</button></div>
    </div>
  </dialog>
</template>

<style scoped>
.settings-dialog { width: min(960px, calc(100vw - 48px)); height: min(700px, calc(100dvh - 48px)); border-radius: var(--ds-radius-4xl); }
.settings-shell { display: grid; grid-template-columns: 184px minmax(0, 1fr); min-height: 0; height: 100%; }
.settings-nav { padding: var(--ds-space-xl) var(--ds-space-lg) var(--ds-space-xl); border-right: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-secondary); display: flex; flex-direction: column; gap: var(--ds-space-xs); }
.settings-nav header { display: flex; align-items: center; gap: var(--ds-space-md); padding: var(--ds-space-xs) var(--ds-space-md) var(--ds-space-2xl); }
.settings-mark { width: 36px; height: 36px; display: grid; place-items: center; border-radius: var(--ds-radius-md); background: var(--ds-background-elevated); color: var(--ds-foreground-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.settings-mark :deep(.icon-svg) { width: 65%; height: 65%; }
.settings-nav h1 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-bold); }
.settings-nav header div > span { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); }
.settings-nav > button { display: flex; align-items: center; justify-content: flex-start; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; gap: var(--ds-space-md); min-height: 32px; padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); text-align: left; font-size: var(--ds-text-small); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.settings-nav > button:hover { background: var(--ds-surface-primary); }
.settings-nav > button.is-active { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-semibold); }
.settings-version { margin-top: auto; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); padding: var(--ds-space-md); }
.settings-content { display: flex; flex-direction: column; min-height: 0; min-width: 0; }
.settings-top { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); padding: 24px 32px 16px; border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); }
.settings-top h2 { margin: 0; font-size: var(--ds-text-display); line-height: 1.12; font-weight: var(--ds-weight-bold); letter-spacing: -0.03em; }
.settings-top p { margin: var(--ds-space-sm) 0 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.settings-body { flex: 1; min-height: 0; padding: 24px 32px 48px; display: flex; flex-direction: column; gap: 24px; overflow-y: auto; }
.section-enter-forward { animation: ds-enter-forward var(--ds-duration-medium) var(--ds-easing-snap); }
.section-enter-back { animation: ds-enter-back var(--ds-duration-medium) var(--ds-easing-snap); }
.settings-card { padding: 24px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-3xl); background: var(--ds-background-primary); display: flex; flex-direction: column; gap: 16px; }
.settings-card .btn { border-radius: var(--ds-radius-sm); }
.settings-card > :first-child { padding-top: 0; }
.settings-card > :last-child { padding-bottom: 0; }
.settings-card > label, .provider-editor label, .rule-editor label { display: flex; flex-direction: column; gap: var(--ds-space-sm); color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); }
.settings-card h3 { margin: 0; font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); }
.card-title { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--ds-space-lg); }
.card-title p, .card-note, .empty-copy { margin: var(--ds-space-xs) 0 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); line-height: 1.6; text-wrap: pretty; }
.profile-preview { display: flex; gap: var(--ds-space-lg); align-items: center; }
.profile-preview p { margin: var(--ds-space-xs) 0 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.profile-avatar { width: 44px; height: 44px; border-radius: var(--ds-radius-full); color: #fff; display: grid; place-items: center; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-title); line-height: 1; }
.avatar-tones { display: flex; flex-wrap: wrap; gap: var(--ds-space-md); }
.avatar-tones label { display: flex; gap: var(--ds-space-xs); align-items: center; padding: var(--ds-space-xs) var(--ds-space-md); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-full); font-size: var(--ds-text-mini); cursor: pointer; }
.avatar-tones label.is-active { border-color: var(--ds-accent); background: var(--ds-accent-tint); }
.avatar-tones i { width: 12px; height: 12px; border-radius: var(--ds-radius-full); }
.setting-row { display: grid; grid-template-columns: minmax(0, 1fr) 128px; gap: var(--ds-space-xl); align-items: center; min-height: 36px; font-size: var(--ds-text-small); color: var(--ds-foreground-secondary); }
.setting-row + .setting-row { border-top: var(--ds-border-width) solid var(--ds-border-subtle); padding-top: var(--ds-space-lg); }
.setting-row > span { display: flex; flex-direction: column; gap: var(--ds-space-2xs); }
.setting-row strong { color: var(--ds-foreground-primary); font-size: var(--ds-text-small); font-weight: var(--ds-weight-medium); }
.setting-row small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.setting-row > select { width: 128px; }
.theme-mode-control { position: relative; display: flex; width: 128px; padding: var(--ds-space-2xs); border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); }
.theme-mode-control .ds-segment-pill { top: 2px; height: 26px; border-radius: var(--ds-radius-sm); }
.theme-mode-control button { flex: 1; min-height: 26px; border-radius: var(--ds-radius-sm); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.theme-mode-control button.is-active { background: transparent; color: var(--ds-foreground-primary); }
.accent-setting { grid-template-columns: 128px minmax(0, 1fr); align-items: start; }
.accent-picker { min-width: 0; display: flex; flex-direction: column; align-items: flex-end; gap: var(--ds-space-lg); }
.accent-grid { display: grid; grid-template-columns: repeat(8, 22px); gap: var(--ds-space-sm); }
.accent-dot { width: 22px; height: 22px; padding: 0; display: grid; place-items: center; border-radius: var(--ds-radius-full); color: #fff; box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); }
.accent-dot.is-active { outline: var(--ds-focus-width) solid var(--ds-accent); outline-offset: var(--ds-focus-offset); }
.custom-tone { border: var(--ds-border-width) solid var(--ds-border-strong); }
.custom-color { display: flex; align-items: center; gap: var(--ds-space-sm); width: 128px; }
.custom-color input[type='color'] { width: 32px; height: 28px; padding: 0; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); background: var(--ds-background-primary); }
.custom-color input[type='text'] { min-width: 0; width: 88px; min-height: 28px; padding: var(--ds-space-xs) var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); background: var(--ds-surface-primary); font-family: var(--ds-code-font-family); font-size: var(--ds-text-mini); }
.range-control { width: 128px; display: flex; align-items: center; }
.range-control .magnetic-slider-wrap { flex: 1; }
.range-control output { min-width: 0; text-align: right; font-size: var(--ds-text-micro); color: var(--ds-foreground-secondary); }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: var(--ds-space-lg); }
.form-grid label { display: flex; flex-direction: column; gap: var(--ds-space-xs); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); min-width: 0; }
.span-2 { grid-column: span 2; }
.form-grid input, .form-grid select, .settings-card > label input:not([type='range']):not([type='checkbox']), .settings-card > label select, .setting-row select, .model-params input, .model-params select, .model-search input, .binding-select select, .rule-editor select, .rule-editor input:not([type='checkbox']) { width: 100%; min-width: 0; height: 32px; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); background: var(--ds-surface-primary); color: var(--ds-foreground-primary); padding: 0 var(--ds-space-md); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; line-height: 30px; }
.form-grid textarea { width: 100%; min-width: 0; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); background: var(--ds-surface-primary); color: var(--ds-foreground-primary); padding: var(--ds-space-sm) var(--ds-space-md); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; line-height: 1.6; }
.form-grid textarea { resize: vertical; }
.button-row { display: flex; flex-wrap: wrap; gap: var(--ds-space-md); }
.button-row .btn { font-size: var(--ds-text-mini); }
.path-box { display: block; background: var(--ds-background-secondary); border-radius: var(--ds-radius-sm); padding: var(--ds-space-lg); font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); overflow-wrap: break-word; }
.state-chip { display: inline-flex; align-items: center; height: 20px; padding: 0 var(--ds-space-md); border-radius: var(--ds-radius-full); background: var(--ds-surface-secondary); color: var(--ds-foreground-secondary); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-micro); line-height: 1; white-space: nowrap; }
.bridge-dot { width: 8px; height: 8px; border-radius: var(--ds-radius-full); background: var(--ds-foreground-tertiary); }
.bridge-dot.is-online { background: var(--ds-green); }
.status-grid { display: grid; grid-template-columns: repeat(3, 1fr); gap: var(--ds-space-md); margin: 0; }
.status-grid > div { padding: var(--ds-space-lg); border-radius: var(--ds-radius-sm); background: var(--ds-surface-primary); }
.status-grid dt { font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.status-grid dd { margin: var(--ds-space-xs) 0 0; font-size: var(--ds-text-small); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.color-input { display: flex; gap: var(--ds-space-md); }
.color-input input[type='color'] { width: 36px; height: 32px; padding: 0; border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); background: var(--ds-background-primary); }
.color-input input[type='text'] { min-width: 0; width: 100%; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-sm); padding: var(--ds-space-xs) var(--ds-space-md); }
.text-button { align-self: flex-start; color: var(--ds-accent-foreground); font-size: var(--ds-text-mini); padding: var(--ds-space-xs) 0; }
.settings-card label output { color: var(--ds-foreground-primary); font-variant-numeric: tabular-nums; float: right; }
.settings-card input[type='range'] { accent-color: var(--ds-accent); width: 100%; }
.type-preview { border-top: var(--ds-border-width) solid var(--ds-border-subtle); padding-top: var(--ds-space-xl); margin: 0; font-size: var(--ds-text-title); }
.type-preview span { display: block; color: var(--ds-foreground-tertiary); margin-top: var(--ds-space-md); font-size: var(--ds-text-small); }
.switch-setting { display: flex !important; flex-direction: row !important; align-items: center; justify-content: space-between; gap: var(--ds-space-xl); min-height: 36px; }
.switch-setting > span { display: flex; flex-direction: column; gap: var(--ds-space-xs); flex: 1; min-width: 0; }
.switch-setting strong { color: var(--ds-foreground-primary); font-size: var(--ds-text-small); }
.switch-setting small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); }
.switch-setting input, .setting-row > input[type='checkbox'] { flex-shrink: 0; width: 32px; height: 20px; accent-color: var(--ds-accent); }
.provider-tabs, .rule-tabs { display: flex; gap: var(--ds-space-xs); flex-wrap: wrap; }
.provider-tabs button, .rule-tabs button { padding: var(--ds-space-xs) var(--ds-space-md); border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.provider-tabs button.is-active, .rule-tabs button.is-active { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); }
.provider-editor, .rule-editor { display: flex; flex-direction: column; gap: var(--ds-space-xl); }
.model-search { display: grid; grid-template-columns: 1fr 1fr auto; gap: var(--ds-space-md); }
.model-list { display: flex; flex-direction: column; gap: var(--ds-space-xs); }
.model-row { background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-xs); }
.model-row summary { padding: var(--ds-space-md) var(--ds-space-lg); }
.model-row summary label { display: flex; align-items: center; gap: var(--ds-space-md); font-size: var(--ds-text-mini); }
.model-row.is-enabled summary { color: var(--ds-accent-foreground); }
.model-params { display: grid; grid-template-columns: repeat(3, 1fr); gap: var(--ds-space-md); border-top: var(--ds-border-width) solid var(--ds-border-subtle); padding: var(--ds-space-lg); }
.model-params label { display: flex; flex-direction: column; gap: var(--ds-space-xs); font-size: var(--ds-text-micro); color: var(--ds-foreground-tertiary); }
.model-params .vision-check { flex-direction: row; align-items: center; }
.feature-binding { border-top: var(--ds-border-width) solid var(--ds-border-subtle); padding-top: var(--ds-space-lg); display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.binding-select { display: grid; grid-template-columns: 1fr 1fr; gap: var(--ds-space-md); }
.backfill-row { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.backfill-row .btn { font-size: var(--ds-text-mini); }
.preset-bar { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ds-space-sm); }
.preset-label { font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.preset-btn { min-height: 26px; padding: 0 var(--ds-space-md); font-size: var(--ds-text-mini); }
.trial-result { padding: var(--ds-space-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-surface-primary); border-radius: var(--ds-radius-md); }
.trial-result > div { display: flex; gap: var(--ds-space-md); justify-content: space-between; font-size: var(--ds-text-mini); }
.trial-result span { color: var(--ds-foreground-tertiary); }
.trial-result pre { white-space: pre-wrap; text-wrap: pretty; font-family: inherit; font-size: var(--ds-text-small); line-height: 1.7; }
.save-ai-bar { display: flex; align-items: center; justify-content: flex-end; gap: var(--ds-space-lg); }
.save-ai-bar span { font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.form-status { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.error-text, .warning-card { color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); }
.warning-card { padding: var(--ds-space-lg); border: var(--ds-border-width) solid var(--ds-danger-border); border-radius: var(--ds-radius-md); background: var(--ds-danger-tint); margin: 0; }
.plugin-card { border-radius: var(--ds-radius-2xl); padding: 24px; display: flex; flex-direction: column; gap: 12px; background: var(--ds-background-secondary); border: var(--ds-border-width) solid var(--ds-border-subtle); }
.plugin-head { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--ds-space-lg); }
.plugin-title { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ds-space-sm); min-width: 0; }
.plugin-title strong { font-size: var(--ds-text-body); }
.plugin-title small { width: 100%; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); overflow-wrap: anywhere; }
.plugin-switch { flex-shrink: 0; }
.state-chip.is-warn { background: var(--ds-gold-tint); color: var(--ds-gold-contrast); }
.plugin-perms { display: flex; flex-wrap: wrap; gap: var(--ds-space-xs); }
.perm-tag { padding: var(--ds-space-2xs) var(--ds-space-md); border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-size: var(--ds-text-mini); font-family: var(--ds-code-font-family); }
.plugin-actions { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ds-space-md); border-top: var(--ds-border-width) solid var(--ds-border-subtle); padding-top: var(--ds-space-lg); }
.plugin-uninstall-data { display: flex; align-items: center; gap: var(--ds-space-sm); font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); }
.plugin-approval-dialog { width: min(480px, calc(100vw - 48px)); }
.plugin-approval-body { padding: var(--ds-space-2xl); display: flex; flex-direction: column; gap: var(--ds-space-xl); }
.plugin-approval-body h3 { margin: 0; font-size: var(--ds-text-title); text-wrap: balance; }
.plugin-approval-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: var(--ds-space-md); }
.plugin-approval-list li { display: flex; flex-direction: column; gap: var(--ds-space-2xs); padding: var(--ds-space-md) var(--ds-space-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); font-size: var(--ds-text-mini); }
.plugin-approval-list li strong { font-family: var(--ds-code-font-family); color: var(--ds-accent-foreground); }
.plugin-approval-list li span { color: var(--ds-foreground-secondary); line-height: 1.6; }
.line-entry-row { display: grid; grid-template-columns: minmax(120px, 1.2fr) auto minmax(100px, .8fr) minmax(100px, .8fr) minmax(110px, 1fr) auto; align-items: end; gap: var(--ds-space-md); padding: var(--ds-space-lg); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); box-shadow: inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle); }
.line-entry-row label { display: flex; flex-direction: column; gap: var(--ds-space-sm); min-width: 0; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.line-entry-row :is(input, select):not([type='checkbox']):not([type='radio']):not([type='range']) { width: 100%; min-width: 0; }
.line-entry-switch { flex-direction: row !important; align-items: center; gap: var(--ds-space-md) !important; }
.line-entry-switch strong { color: var(--ds-foreground-primary); font-size: var(--ds-text-small); }
.line-entry-switch small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); overflow-wrap: anywhere; }
.line-entry-order { display: flex; gap: var(--ds-space-sm); }
.accent-swatches { display: flex; gap: var(--ds-space-xs); padding-bottom: var(--ds-space-xs); }
.accent-swatches button { width: 18px; height: 18px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); cursor: pointer; padding: 0; }
@media (prefers-reduced-motion: reduce) { .section-enter-forward, .section-enter-back { animation: none; } }
html[data-motion-paused='true'] .section-enter-forward, html[data-motion-paused='true'] .section-enter-back { animation: none; }
@media (max-width: 780px) {
  .settings-shell { grid-template-columns: 52px minmax(0, 1fr); }
  .settings-nav { padding: var(--ds-space-lg) var(--ds-space-xs); }
  .settings-nav header { padding: var(--ds-space-xs); }
  .settings-nav header div, .settings-version, .settings-nav > button { font-size: 0; }
  .settings-nav > button { justify-content: center; padding: var(--ds-space-lg) var(--ds-space-xs); }
  .settings-body { padding: var(--ds-space-xl); }
  .settings-top { padding: var(--ds-space-xl); }
  .form-grid, .model-params { grid-template-columns: 1fr; }
  .span-2 { grid-column: auto; }
  .setting-row, .accent-setting { grid-template-columns: minmax(0, 1fr); }
  .accent-picker { align-items: flex-start; }
  .line-entry-row { grid-template-columns: 1fr 1fr; align-items: center; }
}
</style>
