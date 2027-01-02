<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { assetryClient, EMPTY_PREFERENCES, normalizeNotchLine, notchLineEntryEnabled, notchLineEntryStyle } from '../api/client'
import type { AIProvider, AISettings, BridgeStatusDTO, CaptureStatusDTO, DesktopIntegrationStatusDTO, EmbeddingStatusDTO, MountDTO, NotchEntryDescriptorDTO, PluginInfoDTO, PreferencesDTO, TileSize } from '../types/ipc'
import { writableAssetMounts } from '../utils/format'
import { ACCENT_TONES, ACCENT_TONE_LABELS, AVATAR_TONES, resolveTheme } from '../utils/theme'
import { DEFAULT_HOTKEYS_PREFS, HOTKEY_ACTION_META, type HotkeyActionKey, acceleratorFromKeyEvent, findDuplicateHotkey, formatAcceleratorMac, normalizeHotkeysPrefs } from '../utils/hotkeys'
import { useNativeDialog } from '../utils/dialog'
import { permissionLabel, pluginNeedsApproval } from '../utils/pluginSlot'
import IconSvg from './IconSvg.vue'
import MagneticSlider from './MagneticSlider.vue'
const props = defineProps<{ open: boolean; initialSection?: string; mounts: MountDTO[]; hubDataDir: string; libraryReadOnly: boolean }>()
const emit = defineEmits<{ close: []; toast: [message: string]; changed: []; 'preferences-saved': [preferences: PreferencesDTO] }>()
type Section = 'general' | 'appearance' | 'notch' | 'models' | 'plugins'
const sections = [{ id: 'general', label: '通用', icon: 'settings' }, { id: 'appearance', label: '外观', icon: 'palette' }, { id: 'notch', label: '顶部挂线', icon: 'sidebar' }, { id: 'plugins', label: '插件', icon: 'grid' }, { id: 'models', label: '模型', icon: 'model' }] as const
const TILE_SIZE_OPTIONS: { value: TileSize; label: string }[] = [{ value: 'S', label: 'S · 小（0.8×）' }, { value: 'M', label: 'M · 中（1.0× 默认）' }, { value: 'L', label: 'L · 大（1.35×）' }]
const ACCENT_PRESETS = ['#E8B04B', '#C66142', '#4D7C5D', '#3B6FA0', '#7D527B', '#B86E1A'], LIGHT_ACCENT_TONES = new Set(['yellow', 'lime', 'gold'])
const section = ref<Section>('general'), sectionDirection = ref<'forward' | 'back'>('forward'), initialOpenReveal = ref(true)
const preferences = ref<PreferencesDTO>({ ...EMPTY_PREFERENCES }), bridge = ref<BridgeStatusDTO>({ running: false, port: 0, pairedCount: 0 }), busy = ref(false), savingPrefs = ref(false)
const ai = ref<AISettings>({ version: 2, providers: [], features: {} }), aiWarning = ref(''), aiProgress = ref({ running: false, done: 0, total: 0, failed: 0, lastError: '' })
const primaryProviderId = ref('p_default'), primaryProviderName = ref('默认接口'), primaryBaseUrl = ref(''), primaryApiKey = ref(''), primaryDefaultModel = ref(''), primaryTimeoutSec = ref(20)
const fetchedModelIds = ref<string[]>([]), fetchedModelsAt = ref(0), titleSummaryEnabled = ref(false), embeddingModel = ref(''), embeddingProviderId = ref('')
const showApiKey = ref(false), modelDrawerOpen = ref(false), modelSearchQuery = ref('')
const embeddingStatus = ref<EmbeddingStatusDTO | null>(null), embeddingBusy = ref(false)
const plugins = ref<PluginInfoDTO[]>([]), pluginsBusy = ref(false), approvalPlugin = ref<PluginInfoDTO | null>(null), uninstallTargetId = ref(''), uninstallRemoveData = ref(false)
const captureStatus = ref<CaptureStatusDTO>({ enabled: true, active: false, targetDir: '', conflictKind: '', hasBackupLock: false }), captureBusy = ref(false)
const desktopStatus = ref<DesktopIntegrationStatusDTO>({ packaged: false, openAtLogin: false, loginError: '', hotkeys: [] }), loginBusy = ref(false), recordingHotkey = ref<HotkeyActionKey | null>(null), hotkeyError = ref('')
const { dialogRef: approvalDialogRef, outsideDown: approvalOutsideDown, outsideUp: approvalOutsideUp } = useNativeDialog(() => approvalPlugin.value !== null)
const status = reactive<Record<string, string>>({}), themeModeRef = ref<HTMLElement | null>(null), themeModePillStyle = ref<Record<string, string> | null>(null), accentHexError = ref('')
let prefTimer = 0, prefsDirty = false, loadSeq = 0
function selectSection(next: Section) { if (section.value !== next) { flushPrefs(); showApiKey.value = false; modelDrawerOpen.value = false } initialOpenReveal.value = false; sectionDirection.value = sections.findIndex((i) => i.id === next) >= sections.findIndex((i) => i.id === section.value) ? 'forward' : 'back'; section.value = next }
function onThemeSegmentKeydown(e: KeyboardEvent) {
  if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
  const btns = [...((e.currentTarget as HTMLElement | null)?.querySelectorAll<HTMLButtonElement>('button') ?? [])], i = btns.indexOf(document.activeElement as HTMLButtonElement)
  if (i < 0 || btns.length < 2) return; e.preventDefault(); const n = btns[(i + (e.key === 'ArrowRight' ? 1 : -1) + btns.length) % btns.length]; n.focus(); n.click()
}
const hotkeysView = computed(() => normalizeHotkeysPrefs(preferences.value.hotkeys))
const ensureHotkeys = () => (preferences.value.hotkeys = normalizeHotkeysPrefs(preferences.value.hotkeys))
const hotkeyStatusOf = (id: string) => desktopStatus.value.hotkeys.find((i) => i.action === id)
const loadDesktopStatus = async () => { try { desktopStatus.value = await assetryClient.getDesktopIntegrationStatus() } catch {} }
async function toggleOpenAtLogin(enabled: boolean) {
  if (loginBusy.value) return; loginBusy.value = true
  try { desktopStatus.value = await assetryClient.setOpenAtLogin({ enabled }); emit('toast', enabled ? '已开启开机自动启动（登录后静默驻留顶部刘海）' : '已关闭开机自动启动') }
  catch (e) { emit('toast', e instanceof Error ? e.message : '更新开机自动启动失败'); await loadDesktopStatus() } finally { loginBusy.value = false }
}
function toggleHotkeyEnabled(key: HotkeyActionKey, enabled: boolean) {
  hotkeyError.value = ''; const next = normalizeHotkeysPrefs(preferences.value.hotkeys); next[key] = { ...next[key], enabled }
  const dup = findDuplicateHotkey(next); if (dup) { hotkeyError.value = dup; emit('toast', dup); return }
  ensureHotkeys()[key].enabled = enabled; prefsDirty = true; void savePrefs()
}
const startRecordingHotkey = (k: HotkeyActionKey) => { hotkeyError.value = ''; recordingHotkey.value = k }
const stopRecordingHotkey = (k: HotkeyActionKey) => { if (recordingHotkey.value === k) recordingHotkey.value = null }
function onHotkeyKeydown(key: HotkeyActionKey, e: KeyboardEvent) {
  if (recordingHotkey.value !== key) return; e.preventDefault(); e.stopPropagation()
  if (e.key === 'Escape') { recordingHotkey.value = null; hotkeyError.value = ''; return }
  const parsed = acceleratorFromKeyEvent(e); if (parsed.error) { hotkeyError.value = parsed.error; return }; if (!parsed.accelerator) return
  const next = normalizeHotkeysPrefs(preferences.value.hotkeys); next[key] = { enabled: true, accelerator: parsed.accelerator }
  const dup = findDuplicateHotkey(next); if (dup) { hotkeyError.value = dup; return }
  hotkeyError.value = ''; recordingHotkey.value = null; ensureHotkeys()[key] = next[key]; prefsDirty = true; void savePrefs()
}
const resetHotkeys = () => { hotkeyError.value = ''; recordingHotkey.value = null; preferences.value.hotkeys = structuredClone(DEFAULT_HOTKEYS_PREFS); prefsDirty = true; void savePrefs() }
const captureStateText = computed(() => captureStatus.value.active ? '已接管' : captureStatus.value.conflictKind === 'tendedero_running' ? '检测到 Tendedero 正在运行' : captureStatus.value.conflictKind === 'custom_location' ? '自定义位置待确认' : captureStatus.value.enabled ? '未接管' : '已停用')
const ensureCapturePrefs = () => (preferences.value.capture ??= { autoTakeover: true, allowOverrideCustom: false })
const captureAutoTakeover = computed({ get: () => preferences.value.capture?.autoTakeover ?? true, set: (v: boolean) => { ensureCapturePrefs().autoTakeover = v } })
const loadCaptureStatus = async () => { try { captureStatus.value = await assetryClient.getCaptureStatus() } catch {} }
const onCaptureToggle = () => { flushPrefs(); window.setTimeout(() => void loadCaptureStatus(), 700) }
async function takeoverNow(confirmCustom: boolean) {
  if (captureBusy.value) return; captureBusy.value = true
  try { captureStatus.value = await assetryClient.setCaptureTakeover({ enabled: true, confirmCustomOverride: confirmCustom }); ensureCapturePrefs().autoTakeover = true; emit('toast', captureStatus.value.active ? '已接管截图，退出时自动还原' : (captureStatus.value.conflictMessage || '未接管，请查看下方状态')); emit('changed') }
  catch (e) { emit('toast', e instanceof Error ? e.message : '接管失败') } finally { captureBusy.value = false }
}
async function restoreCaptureNow() {
  if (captureBusy.value) return; captureBusy.value = true
  try { captureStatus.value = await assetryClient.restoreScreencaptureNow(); emit('toast', '已还原系统截图位置'); emit('changed') }
  catch (e) { emit('toast', e instanceof Error ? e.message : '还原系统截图位置失败') } finally { captureBusy.value = false }
}
const initials = computed(() => preferences.value.initials || Array.from(preferences.value.displayName.trim())[0] || 'A')
const appearance = computed(() => resolveTheme(preferences.value))
const themeMode = computed<PreferencesDTO['themeMode']>({ get: () => appearance.value.mode, set: (value) => { if (value) { preferences.value.themeMode = value; schedulePrefs() } } })
async function measureThemeModePill() {
  const c = themeModeRef.value; if (!c) { themeModePillStyle.value = null; return }
  await nextTick(); const a = c.querySelector<HTMLElement>('button[aria-pressed="true"]')
  themeModePillStyle.value = a && a.offsetWidth > 0 ? { width: `${a.offsetWidth}px`, height: `${a.offsetHeight}px`, transform: `translateX(${a.offsetLeft}px)`, top: `${a.offsetTop}px` } : null
}
watch([themeMode, () => props.open, section], () => void measureThemeModePill(), { immediate: true })
const accentTone = computed({
  get: () => (ACCENT_TONES as readonly string[]).includes(appearance.value.accentTone) ? appearance.value.accentTone : 'custom',
  set: (value: string) => { preferences.value.accentTone = value; if (value !== 'custom') preferences.value.accentHex = ''; else if (!/^#[0-9a-f]{6}$/i.test(preferences.value.accentHex ?? '')) preferences.value.accentHex = '#1B92F4'; schedulePrefs() },
})
const accentDotCheckColor = (t: string) => LIGHT_ACCENT_TONES.has(t) ? '#181818' : '#ffffff'
const customAccentHex = computed({ get: () => /^#[0-9a-f]{6}$/i.test(preferences.value.accentHex ?? '') ? preferences.value.accentHex! : '#1B92F4', set: (v: string) => { if (/^#[0-9a-f]{6}$/i.test(v)) { preferences.value.accentTone = 'custom'; preferences.value.accentHex = v.toUpperCase(); schedulePrefs() } } })
const normalizeHexInput = (raw: string) => { const c = raw.trim().replace(/^#*/, ''); return /^[0-9a-f]{6}$/i.test(c) ? `#${c.toUpperCase()}` : '' }
const onCustomAccentInput = (v: string) => { const n = normalizeHexInput(v); if (n) { accentHexError.value = ''; preferences.value.accentTone = 'custom'; preferences.value.accentHex = n; schedulePrefs() } }
const setCustomAccent = (v: string) => { const n = normalizeHexInput(v); if (!n) { if (v.trim()) accentHexError.value = '请输入 6 位十六进制色值，如 #0078D6'; return }; accentHexError.value = ''; preferences.value.accentTone = 'custom'; preferences.value.accentHex = n; schedulePrefs() }
const updateViewPreference = (patch: Partial<Pick<PreferencesDTO, 'gridView' | 'gridDensity' | 'showCardTitles'>>) => { Object.assign(preferences.value, patch); schedulePrefs() }
const resetAppearance = () => { Object.assign(preferences.value, { themeMode: 'system', accentTone: 'blue', accentHex: '', fontFamily: '', fontSizePx: 14, fontScale: 1, gridView: 'masonry', gridDensity: .5, showCardTitles: true }); schedulePrefs() }
const writableMounts = computed(() => writableAssetMounts(props.mounts))
const hasModelConfig = computed(() => Boolean(primaryBaseUrl.value.trim() || primaryApiKey.value.trim() || primaryDefaultModel.value.trim() || embeddingModel.value.trim()))
const schedulePrefs = () => { prefsDirty = true; window.clearTimeout(prefTimer); prefTimer = window.setTimeout(() => void savePrefs(), 320) }
async function savePrefs() {
  if (savingPrefs.value || !prefsDirty) return; savingPrefs.value = true
  try { while (prefsDirty) { prefsDirty = false; emit('preferences-saved', await assetryClient.savePreferences({ ...preferences.value })) }; void loadDesktopStatus(); emit('toast', '偏好已保存') }
  catch (e) { status.preferences = e instanceof Error ? e.message : '偏好保存失败'; emit('toast', status.preferences) } finally { savingPrefs.value = false }
}
const flushPrefs = () => { window.clearTimeout(prefTimer); if (prefsDirty) void savePrefs() }
async function withBusy(fn: () => Promise<void>, fallback: string, statusKey?: string) {
  if (busy.value) return; busy.value = true; if (statusKey) status[statusKey] = ''
  try { await fn() } catch (e) { const msg = e instanceof Error ? e.message : fallback; if (statusKey) status[statusKey] = msg; else emit('toast', msg) } finally { busy.value = false }
}
const migrateHub = () => props.libraryReadOnly ? undefined : withBusy(async () => { const p = await assetryClient.migrateHubDataDir(); if (p) { emit('toast', `数据目录已迁移到 ${p}`); emit('changed') } }, '迁移失败')
const exportData = (kind: 'markdown' | 'json') => withBusy(async () => { const r = await (kind === 'markdown' ? assetryClient.exportCollectionsMarkdown() : assetryClient.exportMetadataJSON()); if (!r.canceled) emit('toast', `已导出 ${r.itemCount} 项到 ${r.outputPath}`) }, '导出失败')
const revoke = () => withBusy(async () => { await assetryClient.revokeAllPairings(); bridge.value = await assetryClient.getBridgeStatus(); emit('toast', '已撤销全部扩展配对') }, '撤销配对失败')
function syncModelForm(settings: AISettings) {
  const titleBinding = settings.features?.title_summary
  const embedBinding = settings.features?.embedding
  const primary = (titleBinding?.provider_id ? settings.providers.find((p) => p.id === titleBinding.provider_id) : undefined) ?? settings.providers[0]
  primaryProviderId.value = primary?.id || 'p_default'
  primaryProviderName.value = primary?.name || '默认接口'
  primaryBaseUrl.value = primary?.base_url ?? ''
  primaryApiKey.value = primary?.api_key ?? ''
  primaryTimeoutSec.value = primary?.timeout_sec || 20
  primaryDefaultModel.value = (titleBinding?.provider_id === primary?.id ? titleBinding?.model : '') || primary?.default_model || primary?.enabled_models?.[0]?.id || ''
  fetchedModelIds.value = [...new Set([...(primary?.models?.ids ?? []), ...(primary?.enabled_models ?? []).map((m) => m.id), primaryDefaultModel.value].filter(Boolean))]
  fetchedModelsAt.value = primary?.models?.fetched_at ?? 0
  titleSummaryEnabled.value = Boolean(titleBinding?.enabled)
  embeddingModel.value = embedBinding?.enabled ? (embedBinding.model ?? '') : ''
  embeddingProviderId.value = embedBinding?.enabled ? (embedBinding.provider_id ?? '') : ''
}
function buildPrimaryProvider(): AIProvider {
  const existing = ai.value.providers.find((p) => p.id === primaryProviderId.value)
  const baseUrl = primaryBaseUrl.value.trim(), model = primaryDefaultModel.value.trim()
  const timeout = Math.min(120, Math.max(1, Math.round(Number(primaryTimeoutSec.value) || 20)))
  const ids = [...new Set(fetchedModelIds.value.filter(Boolean))]
  const enabledModels = [...(existing?.enabled_models ?? [])]
  if (model && !enabledModels.some((m) => m.id === model)) enabledModels.unshift({ id: model })
  return {
    id: primaryProviderId.value || 'p_default',
    name: primaryProviderName.value.trim() || '默认接口',
    kind: existing?.kind || 'openai_compat',
    base_url: baseUrl,
    api_key: primaryApiKey.value.trim(),
    timeout_sec: timeout,
    default_model: model,
    models: { fetched_at: fetchedModelsAt.value, ids, base_url: baseUrl },
    enabled_models: enabledModels,
  }
}
const filteredFetchedModels = computed(() => {
  const q = modelSearchQuery.value.trim().toLowerCase()
  return q ? fetchedModelIds.value.filter((id) => id.toLowerCase().includes(q)) : fetchedModelIds.value
})
function selectDefaultModel(id: string) {
  primaryDefaultModel.value = id
  modelDrawerOpen.value = false
  status.provider = `已选中默认模型：${id}，点击底部「保存模型设置」生效。`
}
const refreshEmbeddingStatus = async () => { try { embeddingStatus.value = await assetryClient.getEmbeddingStatus() } catch {} }
async function rebuildEmbeddings() {
  if (props.libraryReadOnly || embeddingBusy.value) return; embeddingBusy.value = true; status.embedding = ''
  try { await assetryClient.rebuildEmbeddings(); status.embedding = '已清空旧向量并启动后台重建'; emit('toast', status.embedding); await refreshEmbeddingStatus() }
  catch (e) { status.embedding = e instanceof Error ? e.message : '重建语义索引失败'; emit('toast', status.embedding) } finally { embeddingBusy.value = false }
}
const testAndFetchModels = () => withBusy(async () => {
  const provider = buildPrimaryProvider()
  const currentModel = primaryDefaultModel.value.trim()
  try {
    const ids = await assetryClient.fetchAIModels(provider)
    fetchedModelIds.value = ids
    fetchedModelsAt.value = Date.now()
    modelSearchQuery.value = ''
    modelDrawerOpen.value = true
    if (currentModel && ids.includes(currentModel)) {
      status.provider = `连接成功：已获取 ${ids.length} 个可用模型，当前默认「${currentModel}」可用，可在下方抽屉切换。`
    } else {
      status.provider = `连接成功：已获取 ${ids.length} 个可用模型，请在下方默认模型抽屉中点选。`
    }
  } catch (e) {
    const msg = e instanceof Error ? e.message : '连接测试失败'
    if (currentModel && /404|405|未返回可用模型列表/.test(msg)) {
      status.provider = await assetryClient.testAIProvider(provider, currentModel)
      return
    }
    throw e
  }
}, '测试连通失败', 'provider')
function clearModelConfig() {
  primaryBaseUrl.value = ''; primaryApiKey.value = ''; primaryDefaultModel.value = ''; primaryTimeoutSec.value = 20
  fetchedModelIds.value = []; fetchedModelsAt.value = 0; titleSummaryEnabled.value = false; embeddingModel.value = ''; embeddingProviderId.value = ''
  showApiKey.value = false; modelDrawerOpen.value = false; modelSearchQuery.value = ''
  status.provider = '已清空表单，点击「保存模型设置」后生效。'
}
const saveAI = () => withBusy(async () => {
  const baseUrl = primaryBaseUrl.value.trim(), apiKey = primaryApiKey.value.trim(), model = primaryDefaultModel.value.trim(), embedModel = embeddingModel.value.trim()
  const hasPrimary = Boolean(baseUrl || apiKey || model || titleSummaryEnabled.value || embedModel)
  const others = ai.value.providers.filter((p) => p.id !== primaryProviderId.value)
  const providers = hasPrimary ? [buildPrimaryProvider(), ...others] : others
  const embedPid = embedModel ? (embeddingProviderId.value && providers.some((p) => p.id === embeddingProviderId.value) ? embeddingProviderId.value : (hasPrimary ? primaryProviderId.value : '')) : ''
  const next: AISettings = {
    version: 2,
    providers,
    features: {
      title_summary: { enabled: titleSummaryEnabled.value, provider_id: hasPrimary ? primaryProviderId.value : '', model },
      embedding: { enabled: Boolean(embedModel), provider_id: embedPid, model: embedModel },
    },
  }
  await assetryClient.saveAISettings(next)
  ai.value = next; embeddingProviderId.value = embedPid
  status.ai = '模型设置已保存'; emit('toast', status.ai); emit('changed')
}, '模型设置保存失败', 'ai')
const backfill = () => props.libraryReadOnly ? undefined : withBusy(async () => { const r = await assetryClient.startAISummaryBackfill(); aiProgress.value = { ...aiProgress.value, running: true, total: r.affected }; status.ai = r.message || '已加入摘要队列' }, '补生成启动失败', 'ai')
const replacePlugin = (next: PluginInfoDTO) => { const i = plugins.value.findIndex((x) => x.id === next.id); if (i >= 0) plugins.value.splice(i, 1, next); else plugins.value = [...plugins.value, next] }
async function rescanPlugins() {
  if (pluginsBusy.value) return; pluginsBusy.value = true
  try { plugins.value = await assetryClient.rescanPlugins(); status.plugins = `已扫描，发现 ${plugins.value.length} 个插件`; emit('toast', status.plugins) }
  catch (e) { status.plugins = e instanceof Error ? e.message : '重新扫描插件失败'; emit('toast', status.plugins) } finally { pluginsBusy.value = false }
}
async function setPluginEnabled(p: PluginInfoDTO, enabled: boolean) {
  const next = enabled ? await assetryClient.enablePlugin({ pluginId: p.id, permissions: p.permissions }) : await assetryClient.disablePlugin(p.id)
  replacePlugin(next); emit('toast', enabled ? `已启用「${next.name || p.id}」` : `已停用「${next.name || p.id}」`); emit('changed')
}
async function togglePlugin(p: PluginInfoDTO, enabled: boolean) {
  if (pluginsBusy.value) return; if (enabled && pluginNeedsApproval(p)) { approvalPlugin.value = p; return }
  pluginsBusy.value = true; try { await setPluginEnabled(p, enabled) } catch (e) { emit('toast', e instanceof Error ? e.message : '插件启停失败') } finally { pluginsBusy.value = false }
}
async function approvePlugin() {
  const p = approvalPlugin.value; if (!p || pluginsBusy.value) return; approvalPlugin.value = null; pluginsBusy.value = true
  try { await setPluginEnabled(p, true) } catch (e) { emit('toast', e instanceof Error ? e.message : '启用插件失败') } finally { pluginsBusy.value = false }
}
async function confirmUninstall() {
  const id = uninstallTargetId.value; if (!id || pluginsBusy.value) return; pluginsBusy.value = true
  try {
    const t = plugins.value.find((i) => i.id === id); await assetryClient.uninstallPlugin({ pluginId: id, removeData: uninstallRemoveData.value })
    plugins.value = plugins.value.filter((i) => i.id !== id); uninstallTargetId.value = ''; uninstallRemoveData.value = false
    emit('toast', `已卸载「${t?.name || id}」（已沉淀的正式资产文件不受影响）`); emit('changed')
  } catch (e) { emit('toast', e instanceof Error ? e.message : '卸载插件失败') } finally { pluginsBusy.value = false }
}
const notchLine = computed(() => normalizeNotchLine(preferences.value.notchLine))
const ensureNotchLine = () => (preferences.value.notchLine = normalizeNotchLine(preferences.value.notchLine))
const defaultItemSize = computed({ get: () => notchLine.value.defaultItemSize, set: (v: TileSize) => { ensureNotchLine().defaultItemSize = v } })
const orderedLineEntries = computed<NotchEntryDescriptorDTO[]>(() => {
  const line = notchLine.value, orderOf = (k: string) => line.entries.find((e) => e.key === k)?.order ?? Number.MAX_SAFE_INTEGER
  return [...(preferences.value.availableNotchEntries ?? [])].map((desc, index) => ({ desc, index })).sort((a, b) => (orderOf(a.desc.key) - orderOf(b.desc.key)) || (a.index - b.index)).map((i) => i.desc)
})
const lineEntryEnabled = (k: string) => notchLineEntryEnabled(notchLine.value, k)
const materializeLineEntries = (ordered: NotchEntryDescriptorDTO[], overrides: Record<string, boolean> = {}) => { const line = ensureNotchLine(); line.entries = ordered.map((d, i) => ({ key: d.key, enabled: overrides[d.key] ?? line.entries.find((e) => e.key === d.key)?.enabled ?? true, order: i })) }
const setLineEntryEnabled = (k: string, enabled: boolean) => { materializeLineEntries(orderedLineEntries.value, { [k]: enabled }); schedulePrefs() }
const moveLineEntry = (i: number, dir: -1 | 1) => { const o = [...orderedLineEntries.value], t = i + dir; if (t < 0 || t >= o.length) return; const [m] = o.splice(i, 1); o.splice(t, 0, m); materializeLineEntries(o); schedulePrefs() }
const lineEntryStyle = (d: NotchEntryDescriptorDTO) => notchLineEntryStyle(notchLine.value, d)
const setLineEntryStyle = (k: string, patch: Partial<{ size: TileSize; accent: string }>) => { const l = ensureNotchLine(), ex = l.styleOverrides[`entry:${k}`]; l.styleOverrides[`entry:${k}`] = { size: patch.size ?? ex?.size ?? '', skin: ex?.skin ?? '', accent: patch.accent ?? ex?.accent ?? '' }; schedulePrefs() }
const resetDismissedFromLine = () => { ensureNotchLine().dismissed = []; schedulePrefs(); emit('toast', '已隐藏条目会重新显示') }
async function load() {
  const seq = ++loadSeq
  try {
    const [prefs, bs, settings] = await Promise.all([assetryClient.getPreferences(), assetryClient.getBridgeStatus(), assetryClient.getAISettings()]); if (seq !== loadSeq) return
    preferences.value = { ...EMPTY_PREFERENCES, ...prefs, notchLine: normalizeNotchLine(prefs.notchLine), availableNotchEntries: prefs.availableNotchEntries ?? [] }
    emit('preferences-saved', preferences.value); bridge.value = bs
    ai.value = { ...settings.settings, providers: settings.settings.providers ?? [], features: settings.settings.features ?? {} }
    syncModelForm(ai.value)
    aiWarning.value = settings.loadWarning ?? ''; aiProgress.value = settings.progress
    plugins.value = await assetryClient.listPlugins().catch(() => [])
    void refreshEmbeddingStatus(); void loadCaptureStatus(); void loadDesktopStatus()
  } catch (e) { emit('toast', e instanceof Error ? e.message : '读取设置失败') }
}
watch(() => props.open, async (open) => {
  if (open) {
    window.clearTimeout(prefTimer); prefsDirty = false; initialOpenReveal.value = true; accentHexError.value = ''
    const sec = props.initialSection; section.value = sec === 'appearance' || sec === 'notch' || sec === 'models' || sec === 'plugins' ? sec : 'general'
    recordingHotkey.value = null; hotkeyError.value = ''; approvalPlugin.value = null; uninstallTargetId.value = ''; uninstallRemoveData.value = false; status.provider = ''; status.ai = ''; showApiKey.value = false; modelDrawerOpen.value = false; modelSearchQuery.value = ''
    await nextTick(); await load()
  } else { showApiKey.value = false; modelDrawerOpen.value = false; flushPrefs() }
}, { immediate: true })
onBeforeUnmount(() => flushPrefs())
</script>
<template>
  <section v-if="open" class="settings-embedded" aria-labelledby="settings-title">
    <div class="settings-shell"><nav class="settings-nav" aria-label="设置分区"><header><h1 id="settings-title">设置</h1></header><button v-for="item in sections" :key="item.id" type="button" :class="{ 'is-active': section === item.id }" :aria-current="section === item.id ? 'page' : undefined" @click="selectSection(item.id)"><IconSvg :name="item.icon" :size="16" />{{ item.label }}</button><span class="settings-version">{{ preferences.appVersion ? `AsseTry ${preferences.appVersion}` : 'AsseTry' }}</span></nav>
      <div class="settings-content">
        <div :key="section" class="settings-body scroller" :class="initialOpenReveal ? 'ds-stagger' : `section-enter-${sectionDirection}`">
          <template v-if="section === 'general'">
            <section class="settings-section profile-section"><div class="profile-preview"><span class="profile-avatar" :style="{ backgroundColor: AVATAR_TONES.find((t) => t.key === preferences.avatarTone)?.color ?? '#b9654d' }">{{ initials }}</span><h3>本地档案</h3></div><div class="avatar-tones"><label v-for="tone in AVATAR_TONES" :key="tone.key" :class="{ 'is-active': preferences.avatarTone === tone.key }"><input v-model="preferences.avatarTone" type="radio" :value="tone.key" class="sr-only" @change="schedulePrefs" /><i :style="{ backgroundColor: tone.color }" />{{ tone.label }}</label></div><div class="form-grid"><label>显示名称<input v-model="preferences.displayName" autocomplete="name" @input="schedulePrefs" /></label><label>首字缩写<input v-model="preferences.initials" maxlength="2" @input="schedulePrefs" /></label><label>身份<input v-model="preferences.role" @input="schedulePrefs" /></label><label>邮箱<input v-model="preferences.email" type="email" autocomplete="email" @input="schedulePrefs" /></label><label class="span-2">个人简介<textarea v-model="preferences.bio" maxlength="200" rows="2" @input="schedulePrefs" /></label></div></section>
            <section class="settings-section"><div class="card-title"><h3>数据目录</h3><span class="state-chip" :class="{ 'is-ok': !libraryReadOnly }">{{ libraryReadOnly ? '只读' : '已连接' }}</span></div><code class="path-box">{{ hubDataDir || '尚未连接' }}</code><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || busy" @click="migrateHub"><IconSvg name="move" />迁移数据目录</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="exportData('markdown')"><IconSvg name="download" />导出收藏夹 Markdown</button><button type="button" class="btn btn-subtle" :disabled="busy" @click="exportData('json')"><IconSvg name="download" />导出元数据 JSON</button></div></section>
            <section class="settings-section"><div class="card-title"><h3>常驻与全局快捷键</h3><span class="state-chip" :class="{ 'is-ok': desktopStatus.packaged }">{{ desktopStatus.packaged ? 'AsseTry.app' : '开发运行态' }}</span></div><label class="switch-setting"><span class="switch-copy"><strong>开机自动启动</strong><small>登录 macOS 后仅静默驻留顶部挂线与菜单栏图标，不弹主窗口</small></span><input type="checkbox" role="switch" :checked="desktopStatus.openAtLogin" :disabled="loginBusy || !desktopStatus.packaged" @change="toggleOpenAtLogin(($event.target as HTMLInputElement).checked)" /></label><p v-if="desktopStatus.loginError" class="form-status">{{ desktopStatus.loginError }}</p><div class="hotkey-list"><div v-for="item in HOTKEY_ACTION_META" :key="item.key" class="hotkey-row"><div class="hotkey-info"><div class="hotkey-title"><strong>{{ item.label }}</strong><span class="state-chip" :class="{ 'is-ok': hotkeysView[item.key].enabled && hotkeyStatusOf(item.actionId)?.registered, 'is-warn': Boolean(hotkeyStatusOf(item.actionId)?.errorText) }">{{ hotkeyStatusOf(item.actionId)?.errorText ? '键位冲突' : !hotkeysView[item.key].enabled ? '未启用' : hotkeyStatusOf(item.actionId)?.registered ? '已生效' : '待生效' }}</span></div><small>{{ hotkeyStatusOf(item.actionId)?.errorText || item.hint }}</small></div><div class="hotkey-controls"><button type="button" class="hotkey-recorder" :class="{ 'is-recording': recordingHotkey === item.key }" :aria-label="`录制${item.label}快捷键`" @click="startRecordingHotkey(item.key)" @blur="stopRecordingHotkey(item.key)" @keydown="onHotkeyKeydown(item.key, $event)">{{ recordingHotkey === item.key ? '按下组合键…' : formatAcceleratorMac(hotkeysView[item.key].accelerator) }}</button><input type="checkbox" role="switch" :aria-label="`启用${item.label}快捷键`" :checked="hotkeysView[item.key].enabled" @change="toggleHotkeyEnabled(item.key, ($event.target as HTMLInputElement).checked)" /></div></div></div><p v-if="hotkeyError" class="error-text">{{ hotkeyError }}</p><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="savingPrefs" @click="resetHotkeys">恢复默认快捷键</button></div></section>
            <section class="settings-section"><div class="card-title"><h3>浏览器扩展桥接</h3><span class="bridge-dot" :class="{ 'is-online': bridge.running }" /></div><dl class="status-grid"><div><dt>监听状态</dt><dd>{{ bridge.running ? '运行中' : '未启动' }}</dd></div><div><dt>端口</dt><dd>{{ bridge.port || '—' }}</dd></div><div><dt>已配对扩展</dt><dd>{{ bridge.pairedCount }} 个</dd></div></dl><p v-if="bridge.errorText" class="error-text">{{ bridge.errorText }}</p><div class="button-row"><button type="button" class="btn btn-danger-quiet" :disabled="busy || !bridge.pairedCount" @click="revoke">撤销全部配对</button></div></section>
          </template>
          <template v-else-if="section === 'appearance'">
            <section class="settings-section"><div class="card-title"><h3>主题与配色</h3><button type="button" class="text-button" @click="resetAppearance">恢复默认</button></div><div class="setting-row"><strong>明暗模式</strong><div ref="themeModeRef" class="theme-mode-control ds-segments" role="group" aria-label="明暗模式" @keydown="onThemeSegmentKeydown"><span v-if="themeModePillStyle" class="ds-segment-pill" aria-hidden="true" :style="themeModePillStyle" /><button v-for="m in [{ value: 'system', label: '系统' }, { value: 'light', label: '浅色' }, { value: 'dark', label: '深色' }]" :key="m.value" type="button" :class="{ 'is-active': themeMode === m.value }" :aria-pressed="themeMode === m.value" @click="themeMode = m.value as 'system' | 'light' | 'dark'">{{ m.label }}</button></div></div><div class="setting-row accent-setting"><strong>强调色</strong><div class="accent-picker"><div class="accent-grid" role="group" aria-label="15 色强调色"><button v-for="tone in ACCENT_TONES" :key="tone" type="button" class="accent-dot" :style="{ backgroundColor: `var(--ds-${tone})`, color: accentDotCheckColor(tone) }" :class="{ 'is-active': accentTone === tone }" :aria-label="ACCENT_TONE_LABELS[tone]" :data-tooltip="ACCENT_TONE_LABELS[tone]" :aria-pressed="accentTone === tone" @click="accentTone = tone"><IconSvg v-if="accentTone === tone" name="check" /></button><button type="button" class="accent-dot custom-tone" :class="{ 'is-active': accentTone === 'custom' }" :style="{ backgroundColor: customAccentHex, color: '#ffffff' }" aria-label="自定义强调色" data-tooltip="自定义强调色" :aria-pressed="accentTone === 'custom'" @click="accentTone = 'custom'"><IconSvg v-if="accentTone === 'custom'" name="check" /></button></div><div class="custom-color"><input v-model="customAccentHex" type="color" aria-label="选择自定义强调色" /><input :value="preferences.accentHex" type="text" aria-label="自定义强调色 Hex" maxlength="7" placeholder="#1B92F4" @input="onCustomAccentInput(($event.target as HTMLInputElement).value)" @change="setCustomAccent(($event.target as HTMLInputElement).value)" /></div><p v-if="accentHexError" class="error-text">{{ accentHexError }}</p></div></div></section>
            <section class="settings-section"><h3>字体与字号</h3><div class="setting-row"><label for="appearance-font">界面字体</label><select id="appearance-font" v-model="preferences.fontFamily" @change="schedulePrefs"><option value="">默认字体</option><option value="SF Pro Text">SF Pro Text</option><option value="PingFang SC">PingFang SC</option><option value="Hiragino Sans GB">Hiragino Sans GB</option><option value="Noto Sans CJK SC">Noto Sans CJK SC</option><option value="Menlo">Menlo</option></select></div><div class="setting-row"><label for="appearance-size">基准字号</label><div class="range-control"><MagneticSlider id="appearance-size" :model-value="preferences.fontSizePx" :min="10" :max="18" :step="1" :default-value="14" label="基准字号" :value-label="`${preferences.fontSizePx} px`" show-readout @update:model-value="preferences.fontSizePx = $event; schedulePrefs()" /></div></div><p class="type-preview">AsseTry<span>中文排版与西文混排示例 · The quick brown fox jumps over the lazy dog.</span></p></section>
            <section class="settings-section"><h3>画廊默认视图</h3><div class="setting-row"><label for="appearance-grid">默认视图</label><select id="appearance-grid" :value="preferences.gridView ?? 'masonry'" @change="updateViewPreference({ gridView: ($event.target as HTMLSelectElement).value as 'masonry' | 'grid' | 'justified' | 'list' })"><option value="masonry">瀑布流</option><option value="grid">等格</option><option value="justified">等高</option><option value="list">列表</option></select></div><div class="setting-row"><label for="appearance-density">默认密度</label><div class="range-control"><MagneticSlider id="appearance-density" :model-value="preferences.gridDensity ?? .5" :min="0" :max="1" :step="0.01" :default-value="0.5" label="默认密度" :value-label="`${Math.round((preferences.gridDensity ?? .5) * 100)}%`" show-readout @update:model-value="updateViewPreference({ gridDensity: $event })" /></div></div><div class="setting-row"><strong>显示卡片标题</strong><input type="checkbox" role="switch" aria-label="默认显示卡片标题" :checked="preferences.showCardTitles ?? true" @change="updateViewPreference({ showCardTitles: ($event.target as HTMLInputElement).checked })" /></div></section>
          </template>
          <template v-else-if="section === 'notch'">
            <section class="settings-section"><h3>悬浮挂线</h3><label class="switch-setting"><strong>启用顶部挂线</strong><input v-model="preferences.notchEnabled" type="checkbox" role="switch" @change="schedulePrefs" /></label><label class="switch-setting"><strong>菜单栏中部悬停自动展开</strong><input v-model="preferences.notchHoverExpand" type="checkbox" role="switch" @change="schedulePrefs" /></label><div class="setting-row"><strong>悬停展开延迟</strong><div class="range-control"><MagneticSlider :model-value="preferences.notchHoverDelayMs" :min="0" :max="800" :step="20" :default-value="250" label="悬停展开延迟" :value-label="`${preferences.notchHoverDelayMs} ms`" show-readout @update:model-value="preferences.notchHoverDelayMs = $event; schedulePrefs()" /></div></div></section>
            <section class="settings-section"><div class="card-title"><h3>自动保存截图</h3><span class="state-chip" :class="{ 'is-ok': captureStatus.active, 'is-warn': Boolean(captureStatus.conflictKind) }">{{ captureStateText }}</span></div><dl class="status-grid status-grid-2"><div><dt>接管状态</dt><dd>{{ captureStateText }}</dd></div><div><dt>接管前原位置</dt><dd>{{ captureStatus.originalLocation || '系统默认（桌面）' }}</dd></div></dl><div class="path-field"><span class="path-label">截屏落盘路径</span><code class="path-box">{{ captureStatus.targetDir || '—' }}</code></div><p v-if="captureStatus.conflictMessage" class="error-text">{{ captureStatus.conflictMessage }}</p><label class="switch-setting"><strong>启动自动接管截屏</strong><input v-model="captureAutoTakeover" type="checkbox" role="switch" @change="onCaptureToggle" /></label><div class="button-row"><button v-if="captureStatus.conflictKind === 'tendedero_running'" type="button" class="btn btn-primary" :disabled="captureBusy" @click="takeoverNow(false)">已退出 Tendedero，立即接棒</button><button v-else-if="captureStatus.conflictKind === 'custom_location'" type="button" class="btn btn-primary" :disabled="captureBusy" @click="takeoverNow(true)">确认接管</button><button v-else type="button" class="btn btn-subtle" :disabled="captureBusy" @click="takeoverNow(false)">重试接棒</button><button type="button" class="btn btn-danger-quiet" :disabled="captureBusy || (!captureStatus.active && !captureStatus.hasBackupLock)" @click="restoreCaptureNow">立即还原系统截图位置</button></div></section>
            <section class="settings-section"><div class="card-title"><h3>居中常驻入口</h3><span class="state-chip">{{ orderedLineEntries.length }}</span></div><p v-if="!orderedLineEntries.length" class="empty-copy">暂无入口</p><div v-for="(desc, i) in orderedLineEntries" :key="desc.key" class="line-entry-row"><label class="switch-setting line-entry-switch"><input type="checkbox" role="switch" :checked="lineEntryEnabled(desc.key)" @change="setLineEntryEnabled(desc.key, ($event.target as HTMLInputElement).checked)" /><strong>{{ desc.title || desc.key }}</strong></label><div class="line-entry-order"><button type="button" class="btn btn-subtle" :disabled="i === 0" @click="moveLineEntry(i, -1)">上移</button><button type="button" class="btn btn-subtle" :disabled="i === orderedLineEntries.length - 1" @click="moveLineEntry(i, 1)">下移</button></div><label>尺寸<select :value="lineEntryStyle(desc).size" @change="setLineEntryStyle(desc.key, { size: ($event.target as HTMLSelectElement).value as TileSize })"><option v-for="o in TILE_SIZE_OPTIONS" :key="o.value" :value="o.value">{{ o.label }}</option></select></label><label>强调色<span class="color-input"><input type="color" :value="lineEntryStyle(desc).accent || '#C66142'" @input="setLineEntryStyle(desc.key, { accent: ($event.target as HTMLInputElement).value.toUpperCase() })" /><input type="text" placeholder="#C66142" pattern="#[0-9A-Fa-f]{6}" :value="lineEntryStyle(desc).accent" @change="setLineEntryStyle(desc.key, { accent: ($event.target as HTMLInputElement).value.toUpperCase() })" /></span></label><div class="accent-swatches"><button v-for="hex in ACCENT_PRESETS" :key="hex" type="button" :style="{ backgroundColor: hex }" :aria-label="`强调色 ${hex}`" @click="setLineEntryStyle(desc.key, { accent: hex })" /></div></div></section>
            <section class="settings-section"><h3>挂线卡片尺寸</h3><div class="form-grid"><label>默认尺寸<select v-model="defaultItemSize" @change="schedulePrefs"><option v-for="o in TILE_SIZE_OPTIONS" :key="o.value" :value="o.value">{{ o.label }}</option></select></label></div><div class="button-row"><button type="button" class="btn btn-subtle" @click="resetDismissedFromLine">恢复已隐藏条目（{{ notchLine.dismissed.length }}）</button></div></section>
            <section class="settings-section"><h3>收容浮条</h3><label class="switch-setting"><strong>收容后展示轻量磨砂整理条</strong><input v-model="preferences.notchShowOrganize" type="checkbox" role="switch" @change="schedulePrefs" /></label></section>
            <section class="settings-section"><h3>默认拖入落点</h3><label>文件夹<select v-model="preferences.defaultDropMountUid" @change="schedulePrefs"><option value="">全部</option><option v-for="m in writableMounts" :key="m.uid" :value="m.uid">{{ m.name }}</option></select></label></section>
          </template>
          <template v-else-if="section === 'plugins'">
            <section class="settings-section"><div class="card-title"><h3>本地插件</h3><button type="button" class="btn btn-subtle" :disabled="pluginsBusy" @click="rescanPlugins"><IconSvg name="refresh" />重新扫描</button></div><p v-if="status.plugins" class="form-status">{{ status.plugins }}</p><p v-if="!plugins.length" class="empty-copy">暂无插件</p><div v-else class="plugin-grid"><div v-for="p in plugins" :key="p.id" class="plugin-card"><div class="plugin-head"><div class="plugin-title"><strong>{{ p.name || p.id }}</strong><span class="state-chip">{{ p.source === 'builtin' ? '内置' : '外部' }}</span><span v-if="p.needsReapproval" class="state-chip is-warn">待确认权限</span></div><label class="switch-setting plugin-switch"><span class="sr-only">启用 {{ p.name || p.id }}</span><input type="checkbox" role="switch" :checked="p.enabled" :disabled="pluginsBusy || Boolean(p.loadError)" @change="togglePlugin(p, ($event.target as HTMLInputElement).checked)" /></label></div><p v-if="p.loadError" class="error-text">加载失败：{{ p.loadError }}</p><div v-if="p.permissions.length" class="plugin-perms"><span v-for="perm in p.permissions" :key="perm" class="perm-tag" :title="permissionLabel(perm)">{{ perm }}</span></div><p v-for="w in p.warnings ?? []" :key="w" class="error-text">{{ w }}</p><div v-if="p.source === 'external'" class="plugin-actions"><template v-if="uninstallTargetId !== p.id"><button type="button" class="btn btn-danger-quiet" :disabled="pluginsBusy" @click="uninstallTargetId = p.id; uninstallRemoveData = false">卸载</button></template><template v-else><label class="plugin-uninstall-data"><input v-model="uninstallRemoveData" type="checkbox" />同时清除插件数据</label><button type="button" class="btn btn-danger" :disabled="pluginsBusy" @click="confirmUninstall">确认卸载</button><button type="button" class="btn btn-subtle" @click="uninstallTargetId = ''">取消</button></template></div></div></div></section>
          </template>
          <template v-else>
            <p v-if="aiWarning" class="warning-card" role="alert">{{ aiWarning }}</p>
            <section class="settings-section">
              <div class="card-title"><h3>模型连接</h3></div>
              <div class="provider-editor">
                <div class="form-grid">
                  <label class="span-2">Base URL<input v-model="primaryBaseUrl" type="url" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="https://api.openai.com/v1、https://api.anthropic.com 或 http://127.0.0.1:11434" /></label>
                  <div class="secret-field span-2">
                    <label for="primary-api-key">API Key</label>
                    <div class="secret-input-wrap">
                      <input id="primary-api-key" v-model="primaryApiKey" :type="showApiKey ? 'text' : 'password'" autocomplete="current-password" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="填入对应接口 API Key（本机 Ollama 可留空）" />
                      <button type="button" class="icon-btn secret-toggle" :aria-pressed="showApiKey" :aria-label="showApiKey ? '隐藏 API Key' : '显示 API Key'" :data-tooltip="showApiKey ? '隐藏 API Key' : '显示 API Key'" @click="showApiKey = !showApiKey"><IconSvg :name="showApiKey ? 'eye-off' : 'eye'" :size="15" /></button>
                    </div>
                  </div>
                  <div class="model-picker-field">
                    <label for="primary-default-model">默认模型</label>
                    <div class="model-drawer-control">
                      <input id="primary-default-model" v-model="primaryDefaultModel" type="text" autocorrect="off" autocapitalize="none" spellcheck="false" placeholder="测试连通后点选，或手动输入" @focus="fetchedModelIds.length && (modelDrawerOpen = true)" />
                      <button type="button" class="icon-btn model-drawer-trigger" :class="{ 'is-open': modelDrawerOpen }" :aria-expanded="modelDrawerOpen" aria-controls="ai-model-drawer-panel" :aria-label="modelDrawerOpen ? '收起可用模型列表' : '展开可用模型列表'" :data-tooltip="modelDrawerOpen ? '收起模型列表' : '展开模型列表'" @click="modelDrawerOpen = !modelDrawerOpen"><IconSvg name="chevron-down" :size="15" /></button>
                    </div>
                  </div>
                  <label>超时（秒）<input v-model.number="primaryTimeoutSec" type="number" min="1" max="120" /></label>
                </div>
                <div v-if="modelDrawerOpen" id="ai-model-drawer-panel" class="model-drawer" role="region" aria-label="可用模型抽屉">
                  <div class="model-drawer-head">
                    <span>可用模型（{{ fetchedModelIds.length }}）</span>
                    <input v-if="fetchedModelIds.length >= 8" v-model="modelSearchQuery" type="search" class="model-drawer-search" aria-label="筛选可用模型" placeholder="筛选模型…" />
                  </div>
                  <div v-if="filteredFetchedModels.length" class="model-drawer-list scroller" role="listbox" aria-label="选择默认模型">
                    <button v-for="id in filteredFetchedModels" :key="id" type="button" role="option" class="model-option" :class="{ 'is-selected': primaryDefaultModel === id }" :aria-selected="primaryDefaultModel === id" @click="selectDefaultModel(id)">
                      <span class="model-option-id">{{ id }}</span>
                      <IconSvg v-if="primaryDefaultModel === id" name="check" :size="14" />
                    </button>
                  </div>
                  <p v-else class="model-drawer-empty">{{ fetchedModelIds.length ? '未找到匹配的模型名' : '填写 Base URL 与 API Key 后点击「测试连通」，自动识别接口并列出可用模型。' }}</p>
                </div>
                <div class="button-row"><button type="button" class="btn btn-subtle" :disabled="busy || !primaryBaseUrl.trim()" @click="testAndFetchModels">测试连通</button><button v-if="hasModelConfig" type="button" class="btn btn-danger-quiet" :disabled="busy" @click="clearModelConfig">清空配置</button></div>
                <p v-if="status.provider" class="form-status">{{ status.provider }}</p>
              </div>
            </section>
            <section class="settings-section"><h3>收藏夹自动整理</h3><label class="switch-setting"><span class="switch-copy"><strong>收藏夹自动标题与概要</strong><small>仅作用于浏览器剪藏与 X 书签，不触碰资产库</small></span><input v-model="titleSummaryEnabled" type="checkbox" role="switch" /></label><div class="backfill-row"><span>补生成进度：{{ aiProgress.done }} / {{ aiProgress.total }}<template v-if="aiProgress.failed"> · 失败 {{ aiProgress.failed }}</template></span><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || busy || aiProgress.running" @click="backfill">补生成收藏夹摘要</button></div></section>
            <section class="settings-section"><div class="card-title"><h3>语义搜索</h3><span class="state-chip">{{ embeddingStatus?.running ? '索引中' : '就绪' }}</span></div><dl class="status-grid"><div><dt>文本嵌入</dt><dd>{{ embeddingStatus?.textModel || 'swift:nl-contextual' }}</dd></div><div><dt>图片特征</dt><dd>{{ embeddingStatus?.imageModel || 'swift:vn-featureprint' }}</dd></div><div><dt>已索引条目</dt><dd>{{ embeddingStatus ? `${embeddingStatus.indexed} / ${embeddingStatus.total}` : '—' }}</dd></div></dl><label>外部文本嵌入模型（留空使用 Apple 端侧）<input v-model="embeddingModel" type="text" placeholder="留空默认使用 Apple 端侧嵌入" /></label><p v-if="embeddingStatus?.lastError" class="error-text">{{ embeddingStatus.lastError }}</p><p v-if="status.embedding" class="form-status">{{ status.embedding }}</p><div class="button-row"><button type="button" class="btn btn-subtle" :disabled="embeddingBusy" @click="refreshEmbeddingStatus"><IconSvg name="refresh" />刷新状态</button><button type="button" class="btn btn-subtle" :disabled="libraryReadOnly || embeddingBusy" @click="rebuildEmbeddings">重建语义索引</button></div></section>
            <div class="save-ai-bar"><span v-if="status.ai">{{ status.ai }}</span><button type="button" class="btn btn-primary" :disabled="busy" @click="saveAI"><IconSvg name="save" />保存模型设置</button></div>
          </template>
        </div>
      </div>
    </div>
  </section>
  <dialog ref="approvalDialogRef" class="assetry-dialog plugin-approval-dialog" aria-labelledby="plugin-approval-title" closedby="any" @close="approvalPlugin = null" @pointerdown="approvalOutsideDown" @pointerup="approvalOutsideUp">
    <div v-if="approvalPlugin" class="plugin-approval-body"><h3 id="plugin-approval-title">允许「{{ approvalPlugin.name || approvalPlugin.id }}」使用以下权限？</h3><ul class="plugin-approval-list"><li v-for="perm in approvalPlugin.permissions" :key="perm"><strong>{{ perm }}</strong><span>{{ permissionLabel(perm) }}</span></li></ul><p v-if="approvalPlugin.assetsWrite" class="form-status">写入范围：{{ approvalPlugin.assetsWrite.targets.join('、') }}；文件类型：{{ approvalPlugin.assetsWrite.kinds.join('、') }}。</p><div class="button-row"><button type="button" class="btn btn-primary" :disabled="pluginsBusy" @click="approvePlugin">允许并启用</button><button type="button" class="btn btn-subtle" @click="approvalPlugin = null">取消</button></div></div>
  </dialog>
</template>
<style scoped>
.settings-embedded { width: 100%; height: 100%; min-width: 0; min-height: 0; grid-column: 1 / -1; background: var(--ds-background-primary); color: var(--ds-foreground-primary); overflow: hidden; display: flex; }
.settings-shell { display: grid; grid-template-columns: var(--window-left-track, 200px) minmax(0, 1fr); width: 100%; min-height: 0; height: 100%; }
.settings-nav { padding: 0 var(--ds-space-md) var(--ds-space-xl); border-right: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-background-primary); display: flex; flex-direction: column; gap: var(--ds-space-2xs); min-width: 0; }
.settings-nav header { height: var(--window-header-height, 40px); margin: 0 calc(var(--ds-space-md) * -1) var(--ds-space-md); padding: 0 var(--ds-space-lg); border-bottom: var(--ds-border-width) solid var(--ds-border-subtle); display: flex; align-items: center; gap: var(--ds-space-sm); flex-shrink: 0; }
.settings-nav h1 { margin: 0; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); line-height: var(--ds-leading-body); }
.settings-nav > button { display: flex; align-items: center; justify-content: flex-start; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; gap: var(--ds-space-sm); min-height: var(--ds-size-sm); padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); text-align: left; font-size: var(--ds-text-body); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.settings-nav > button:hover { background: var(--ds-surface-primary); color: var(--ds-foreground-primary); }.settings-nav > button.is-active { background: var(--ds-nav-selected); color: var(--ds-foreground-primary); font-weight: var(--ds-weight-medium); }
.settings-version { margin-top: auto; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-micro); padding: var(--ds-space-sm); }
.settings-content { container-type: inline-size; display: flex; flex-direction: column; min-height: 0; min-width: 0; }
.settings-body { flex: 1; min-height: 0; width: 100%; padding: var(--ds-space-xl) var(--ds-space-2xl) var(--ds-space-3xl); display: flex; flex-direction: column; gap: var(--ds-space-2xl); overflow-y: auto; overflow-x: hidden; }
.settings-body > * { width: 100%; min-width: 0; }
.section-enter-forward { animation: ds-enter-forward var(--ds-duration-medium) var(--ds-easing-snap); }.section-enter-back { animation: ds-enter-back var(--ds-duration-medium) var(--ds-easing-snap); }
.settings-section { display: flex; flex-direction: column; gap: 12px; }
.settings-section > label, .provider-editor label { display: flex; flex-direction: column; gap: var(--ds-space-sm); color: var(--ds-foreground-secondary); font-size: var(--ds-text-small); }
.settings-section h3 { margin: 0; font-size: var(--ds-text-heading); font-weight: var(--ds-weight-semibold); color: var(--ds-foreground-primary); line-height: var(--ds-leading-heading); }
.card-title { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); }.empty-copy { margin: 0; color: var(--ds-foreground-tertiary); font-size: var(--ds-text-body); line-height: 1.6; }
.profile-preview { display: flex; gap: var(--ds-space-md); align-items: center; }.profile-avatar { width: 44px; height: 44px; border-radius: var(--ds-radius-full); color: #fff; display: grid; place-items: center; font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-title); line-height: 1; }
.avatar-tones { display: flex; flex-wrap: wrap; gap: var(--ds-space-sm); }
.avatar-tones label { display: flex; gap: var(--ds-space-xs); align-items: center; padding: var(--ds-space-xs) var(--ds-space-md); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-full); font-size: var(--ds-text-mini); cursor: pointer; }
.avatar-tones label.is-active { border-color: var(--ds-accent); background: var(--ds-accent-tint); }.avatar-tones i { width: 12px; height: 12px; border-radius: var(--ds-radius-full); }
.setting-row { display: grid; grid-template-columns: minmax(0, 1fr) 156px; gap: var(--ds-space-xl); align-items: center; min-height: 36px; font-size: var(--ds-text-body); color: var(--ds-foreground-secondary); }
.setting-row strong, .setting-row > label { color: var(--ds-foreground-primary); font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); }.setting-row > select { width: 156px; }
.theme-mode-control { position: relative; display: flex; width: 156px; padding: var(--ds-space-xs); gap: var(--ds-space-xs); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); }
.theme-mode-control .ds-segment-pill { top: 4px; height: 28px; border-radius: var(--ds-radius-md); }
.theme-mode-control button { flex: 1; min-height: 28px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.theme-mode-control button.is-active { background: transparent; color: var(--ds-foreground-primary); }
.accent-setting { grid-template-columns: 128px minmax(0, 1fr); align-items: start; }.accent-picker { min-width: 0; display: flex; flex-direction: column; align-items: flex-end; gap: var(--ds-space-md); }
.accent-grid { display: grid; grid-template-columns: repeat(8, 24px); gap: var(--ds-space-sm); padding: 4px; }
.accent-dot { width: 24px; height: 24px; padding: 0; display: grid; place-items: center; border-radius: var(--ds-radius-full); color: #fff; transition: transform var(--ds-duration-release) var(--ds-easing-spring-ui); }
.accent-dot:hover { transform: scale(1.12); }.accent-dot:active { transform: scale(.94); transition-duration: var(--ds-duration-press); }.accent-dot.is-active { outline: var(--ds-focus-width) solid var(--ds-accent); outline-offset: var(--ds-focus-offset); }
.custom-tone { border: var(--ds-border-width) solid var(--ds-border-strong); }.custom-color { display: flex; align-items: center; gap: var(--ds-space-sm); width: 156px; }
.custom-color input[type='color'], .color-input input[type='color'] { width: 36px; height: 32px; padding: 0; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); cursor: pointer; }
.custom-color input[type='text'] { min-width: 0; flex: 1; height: 32px; padding: 0 var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); font-family: var(--ds-code-font-family); font-size: var(--ds-text-mini); line-height: 30px; }
.range-control { width: 156px; display: flex; align-items: center; }.range-control .magnetic-slider-wrap { flex: 1; }.range-control output { min-width: 0; text-align: right; font-size: var(--ds-text-micro); color: var(--ds-foreground-secondary); }
.form-grid { display: grid; grid-template-columns: 1fr 1fr; gap: var(--ds-space-lg); }.form-grid label { display: flex; flex-direction: column; gap: var(--ds-space-xs); color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); min-width: 0; }.span-2 { grid-column: span 2; }
.form-grid input, .form-grid select, .settings-section > label input:not([type='range']):not([type='checkbox']), .settings-section > label select, .setting-row select { width: 100%; min-width: 0; height: 32px; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); padding: 0 var(--ds-space-md); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; line-height: 30px; }
.form-grid textarea { width: 100%; min-width: 0; border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); padding: var(--ds-space-sm) var(--ds-space-md); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; line-height: 1.6; resize: none; }
.button-row { display: flex; flex-wrap: wrap; gap: var(--ds-space-sm); }.button-row .btn, .backfill-row .btn { font-size: var(--ds-text-mini); }
.path-box { display: block; background: var(--ds-background-secondary); border-radius: var(--ds-radius-md); padding: var(--ds-space-md) var(--ds-space-lg); font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); overflow-wrap: break-word; }
.state-chip { display: inline-flex; align-items: center; height: 20px; padding: 0 var(--ds-space-sm); border-radius: var(--ds-radius-full); background: var(--ds-surface-secondary); color: var(--ds-foreground-secondary); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; font-size: var(--ds-text-micro); line-height: 1; white-space: nowrap; }
.state-chip.is-ok { background: var(--ds-green-tint); color: var(--ds-green-foreground); }.state-chip.is-warn { background: var(--ds-gold-tint); color: var(--ds-gold-foreground); }
.bridge-dot { width: 8px; height: 8px; border-radius: var(--ds-radius-full); background: var(--ds-foreground-tertiary); }.bridge-dot.is-online { background: var(--ds-green); }
.status-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: var(--ds-space-md); margin: 0; }.status-grid-2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.status-grid > div { min-width: 0; padding: var(--ds-space-lg); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); }
.status-grid dt { font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }.status-grid dd { margin: var(--ds-space-xs) 0 0; font-size: var(--ds-text-body); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.path-field { display: flex; flex-direction: column; gap: var(--ds-space-xs); min-width: 0; }.path-label { font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.color-input { display: flex; gap: var(--ds-space-sm); }.color-input input[type='text'] { min-width: 0; width: 100%; height: 32px; background: var(--ds-surface-primary); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); padding: 0 var(--ds-space-sm); line-height: 30px; }
.text-button { align-self: flex-start; color: var(--ds-accent-foreground); font-size: var(--ds-text-mini); padding: var(--ds-space-xs) 0; }.settings-section label output { color: var(--ds-foreground-primary); font-variant-numeric: tabular-nums; float: right; }
.type-preview { padding: var(--ds-space-lg); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); }
.type-preview span { display: block; color: var(--ds-foreground-tertiary); margin-top: var(--ds-space-sm); font-size: var(--ds-text-body); font-weight: var(--ds-weight-regular); }
.switch-setting { display: flex !important; flex-direction: row !important; align-items: center; justify-content: space-between; gap: var(--ds-space-xl); min-height: 36px; }
.switch-setting strong, .hotkey-title strong { color: var(--ds-foreground-primary); font-size: var(--ds-text-body); font-weight: var(--ds-weight-medium); }
.switch-copy, .hotkey-info { display: flex; flex-direction: column; gap: 2px; min-width: 0; }.switch-copy small, .hotkey-info small { color: var(--ds-foreground-tertiary); font-size: var(--ds-text-mini); line-height: 1.45; }
.hotkey-list, .plugin-grid { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--ds-space-sm); }
.hotkey-row { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-md); padding: var(--ds-space-md) var(--ds-space-lg); border-radius: var(--ds-radius-lg); background: var(--ds-surface-primary); }
.hotkey-title { display: flex; align-items: center; gap: var(--ds-space-sm); flex-wrap: wrap; }.hotkey-controls { display: flex; align-items: center; gap: var(--ds-space-md); flex-shrink: 0; }
.hotkey-recorder { min-width: 96px; height: 32px; padding: 0 var(--ds-space-md); border: var(--ds-border-width) solid var(--ds-border-strong); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", sans-serif; font-size: var(--ds-text-mini); font-weight: var(--ds-weight-medium); letter-spacing: 0.06em; font-variant-numeric: tabular-nums; white-space: nowrap; transition: border-color var(--ds-duration-fast), background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.hotkey-recorder:hover { border-color: var(--ds-accent); }.hotkey-recorder.is-recording { border-color: var(--ds-accent); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-family: "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif; }
.switch-setting input:not([role='switch']), .setting-row > input[type='checkbox']:not([role='switch']) { flex-shrink: 0; width: 16px; height: 16px; accent-color: var(--ds-accent); }
.provider-editor { display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.secret-input-wrap, .model-drawer-control { position: relative; display: flex; align-items: center; min-width: 0; }
.secret-input-wrap input, .model-drawer-control input { padding-right: 34px !important; }
.secret-toggle, .model-drawer-trigger { position: absolute; right: 4px; width: 26px; height: 26px; min-width: 26px; min-height: 26px; border-radius: var(--ds-radius-md); color: var(--ds-foreground-secondary); }
.secret-toggle:hover, .model-drawer-trigger:hover { background: var(--ds-surface-secondary); color: var(--ds-foreground-primary); }
.model-drawer-trigger :deep(.icon-glyph) { transition: transform var(--ds-duration-fast) var(--ds-easing-standard); }
.model-drawer-trigger.is-open :deep(.icon-glyph) { transform: rotate(180deg); }
.secret-field, .model-picker-field { display: flex; flex-direction: column; gap: var(--ds-space-xs); min-width: 0; }
.secret-field > label, .model-picker-field > label { color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.model-drawer { display: flex; flex-direction: column; gap: var(--ds-space-sm); padding: var(--ds-space-md); border-radius: var(--ds-radius-lg); border: var(--ds-border-width) solid var(--ds-border-subtle); background: var(--ds-surface-primary); }
.model-drawer-head { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-sm); font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }
.model-drawer-search { width: 168px; max-width: 60%; height: 26px; padding: 0 var(--ds-space-sm); border: var(--ds-border-width) solid var(--ds-border-subtle); border-radius: var(--ds-radius-md); background: var(--ds-background-primary); color: var(--ds-foreground-primary); font-size: var(--ds-text-mini); line-height: 24px; }
.model-drawer-list { display: flex; flex-direction: column; gap: 2px; max-height: 200px; overflow-y: auto; }
.model-option { width: 100%; min-height: 30px; padding: 0 var(--ds-space-md); border-radius: var(--ds-radius-md); justify-content: space-between; gap: var(--ds-space-sm); font-family: var(--ds-code-font-family); font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); text-align: left; transition: background-color var(--ds-duration-fast), color var(--ds-duration-fast); }
.model-option:hover { background: var(--ds-surface-secondary); }
.model-option.is-selected { background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-weight: var(--ds-weight-medium); }
.model-option-id { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.model-drawer-empty { margin: 0; padding: var(--ds-space-xs) 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); line-height: 1.5; }
.backfill-row { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.save-ai-bar { display: flex; align-items: center; justify-content: flex-end; gap: var(--ds-space-lg); }.save-ai-bar span { font-size: var(--ds-text-mini); color: var(--ds-foreground-tertiary); }
.form-status { margin: 0; font-size: var(--ds-text-mini); color: var(--ds-foreground-secondary); }.error-text, .warning-card { color: var(--ds-danger-foreground); font-size: var(--ds-text-mini); margin: 0; }.warning-card { padding: var(--ds-space-lg); border-radius: var(--ds-radius-lg); background: var(--ds-danger-tint); }
.plugin-card { border-radius: var(--ds-radius-3xl); padding: 16px; display: flex; flex-direction: column; gap: 12px; background: var(--ds-surface-primary); }
.plugin-head { display: flex; align-items: center; justify-content: space-between; gap: var(--ds-space-lg); }.plugin-title { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ds-space-sm); min-width: 0; }
.plugin-title strong { font-size: var(--ds-text-body); font-weight: var(--ds-weight-semibold); }.plugin-switch { flex-shrink: 0; }
.plugin-perms { display: flex; flex-wrap: wrap; gap: var(--ds-space-xs); }.perm-tag { padding: var(--ds-space-xs) var(--ds-space-sm); border-radius: var(--ds-radius-full); background: var(--ds-accent-tint); color: var(--ds-accent-foreground); font-size: var(--ds-text-mini); font-family: var(--ds-code-font-family); }
.plugin-actions { display: flex; flex-wrap: wrap; align-items: center; gap: var(--ds-space-sm); }.plugin-uninstall-data { display: flex; align-items: center; gap: var(--ds-space-sm); font-size: var(--ds-text-mini); color: var(--ds-foreground-primary); }
.plugin-approval-dialog { width: min(480px, calc(100vw - 48px)); }.plugin-approval-body { padding: var(--ds-space-xl); display: flex; flex-direction: column; gap: var(--ds-space-lg); }
.plugin-approval-body h3 { margin: 0; font-size: var(--ds-text-title); font-weight: var(--ds-weight-semibold); text-wrap: balance; }
.plugin-approval-list { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: var(--ds-space-sm); }
.plugin-approval-list li { display: flex; flex-direction: column; gap: var(--ds-space-xs); padding: var(--ds-space-md) var(--ds-space-lg); border-radius: var(--ds-radius-md); background: var(--ds-surface-primary); font-size: var(--ds-text-mini); }
.plugin-approval-list li strong { font-family: var(--ds-code-font-family); color: var(--ds-accent-foreground); }.plugin-approval-list li span { color: var(--ds-foreground-secondary); line-height: 1.6; }
.line-entry-row { display: grid; grid-template-columns: minmax(120px, 1.2fr) auto minmax(100px, .8fr) minmax(100px, .8fr) minmax(110px, 1fr) auto; align-items: end; gap: var(--ds-space-md); padding: var(--ds-space-lg); border-radius: var(--ds-radius-3xl); background: var(--ds-surface-primary); }
.line-entry-row label { display: flex; flex-direction: column; gap: var(--ds-space-sm); min-width: 0; color: var(--ds-foreground-secondary); font-size: var(--ds-text-mini); }
.line-entry-row :is(input, select):not([type='checkbox']):not([type='radio']):not([type='range']) { width: 100%; min-width: 0; }
.line-entry-switch { flex-direction: row !important; align-items: center; gap: var(--ds-space-sm) !important; }.line-entry-switch strong { color: var(--ds-foreground-primary); font-size: var(--ds-text-body); }
.line-entry-order { display: flex; gap: var(--ds-space-sm); }.accent-swatches { display: flex; gap: var(--ds-space-xs); padding-bottom: var(--ds-space-xs); }
.accent-swatches button { width: 20px; height: 20px; border-radius: var(--ds-radius-full); border: var(--ds-border-width) solid var(--ds-border-subtle); cursor: pointer; padding: 0; }
@media (prefers-reduced-motion: reduce) { .section-enter-forward, .section-enter-back { animation: none; }.accent-dot, .accent-dot:hover, .accent-dot:active { transform: none; transition: none; }.model-drawer-trigger :deep(.icon-glyph) { transition: none; } }
html[data-motion-paused='true'] .section-enter-forward, html[data-motion-paused='true'] .section-enter-back { animation: none; }
html[data-motion-paused='true'] .accent-dot, html[data-motion-paused='true'] .accent-dot:hover, html[data-motion-paused='true'] .accent-dot:active { transform: none; transition: none; }
html[data-motion-paused='true'] .model-drawer-trigger :deep(.icon-glyph) { transition: none; }
@container (min-width: 820px) { .hotkey-list, .plugin-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@container (min-width: 1120px) { .form-grid { grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); }.plugin-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); } }
@container (max-width: 560px) { .settings-body { padding-inline: var(--ds-space-xl); }.form-grid, .status-grid, .status-grid-2 { grid-template-columns: 1fr; }.span-2 { grid-column: auto; }.setting-row, .accent-setting { grid-template-columns: minmax(0, 1fr); }.accent-picker { align-items: flex-start; }.line-entry-row { grid-template-columns: 1fr 1fr; align-items: center; } }
@media (max-width: 780px) { .settings-shell { grid-template-columns: 48px minmax(0, 1fr); }.settings-nav { padding: 0 var(--ds-space-xs) var(--ds-space-xl); }.settings-nav header { justify-content: center; margin-inline: calc(var(--ds-space-xs) * -1); padding: 0; }.settings-nav header h1, .settings-version, .settings-nav > button { font-size: 0; }.settings-nav > button { justify-content: center; padding: var(--ds-space-md) var(--ds-space-xs); }.settings-body { padding-inline: var(--ds-space-xl); }.form-grid { grid-template-columns: 1fr; }.span-2 { grid-column: auto; }.setting-row, .accent-setting { grid-template-columns: minmax(0, 1fr); }.accent-picker { align-items: flex-start; }.line-entry-row { grid-template-columns: 1fr 1fr; align-items: center; } }
</style>
