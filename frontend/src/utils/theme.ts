import type { PreferencesDTO } from '../types/ipc'

export type ThemeMode = 'system' | 'light' | 'dark'
/** 旧主题预设卡片定义（M1b 设置窗迁移前保留，避免破坏既有 UI；M1a 运行时按 mapLegacyPreset 一次性映射）。 */
export interface ThemePresetDef {
  key: string; title: string; subtitle: string; paper: string; surface: string; accent: string; dark: boolean
}
export const THEME_PRESETS: readonly ThemePresetDef[] = [
  { key: 'warm_paper', title: '暖纸', subtitle: '羊皮纸与陶土红', paper: '#f7f5f0', surface: '#fcfbf8', accent: '#c66142', dark: false },
  { key: 'sage', title: '鼠尾草', subtitle: '林雾灰绿与松叶青', paper: '#eff3ee', surface: '#f9fbf8', accent: '#4d7c5d', dark: false },
  { key: 'mist_blue', title: '雾海蓝', subtitle: '冷雾纸感与海盐蓝', paper: '#eef2f7', surface: '#f9fbfd', accent: '#3b6fa0', dark: false },
  { key: 'graphite', title: '石墨暗色', subtitle: '低眩光与暖陶高亮', paper: '#1e2022', surface: '#272a2e', accent: '#e08a68', dark: true },
]
export const AVATAR_TONES = [
  { key: 'terracotta', color: '#b9654d', label: '陶土' },
  { key: 'sage', color: '#5d8069', label: '松绿' },
  { key: 'blue', color: '#537797', label: '雾蓝' },
  { key: 'plum', color: '#87657f', label: '梅紫' },
  { key: 'amber', color: '#9d7846', label: '琥珀' },
]
export function normalizePreset(raw: string): string {
  const key = raw.replaceAll('-', '_')
  return key === 'ink' ? 'graphite' : THEME_PRESETS.some((preset) => preset.key === key) ? key : 'warm_paper'
}
export interface AccentPalette {
  hue: string; tint: string; border: string; contrast: string
}
export interface ResolvedTheme {
  mode: ThemeMode
  dark: boolean
  accentTone: string
  accentHex: string
  fontScale: number
  fontSizePx: number
}

/** Pond 15 色强调色盘：与 ds/colors.css 的 --ds-<tone> 令牌逐值对齐。 */
export const ACCENT_TONES = [
  'red', 'orange', 'gold', 'yellow', 'lime', 'green', 'jade', 'teal',
  'cyan', 'blue', 'indigo', 'violet', 'purple', 'magenta', 'pink',
] as const
export type AccentToneName = (typeof ACCENT_TONES)[number]

export const ACCENT_TONE_LABELS: Record<AccentToneName, string> = {
  red: '朱红', orange: '橙', gold: '金', yellow: '明黄', lime: '青柠', green: '绿', jade: '翡翠',
  teal: '青', cyan: '靛青', blue: '蓝', indigo: '靛蓝', violet: '紫罗兰', purple: '紫', magenta: '品红', pink: '粉',
}

/** 旧四预设一次性自动映射（Q4）：暖纸→橙 / 鼠尾草→翡翠 / 雾海蓝→蓝 / 石墨→深色+橙。 */
export function mapLegacyPreset(raw: string): { mode: ThemeMode; accentTone: AccentToneName } {
  switch (raw.replaceAll('-', '_')) {
    case 'sage': return { mode: 'light', accentTone: 'green' }
    case 'mist_blue': return { mode: 'light', accentTone: 'blue' }
    case 'graphite':
    case 'ink': return { mode: 'dark', accentTone: 'orange' }
    case 'warm_paper':
    default: return { mode: 'light', accentTone: 'orange' }
  }
}

/** 解析最终主题：新字段优先；新字段缺省时走旧预设映射（一次性、无副作用纯函数）。 */
export function resolveTheme(preferences: Pick<PreferencesDTO, 'themePreset' | 'primaryHex' | 'fontSizePx' | 'fontScale'> & Partial<PreferencesDTO>): ResolvedTheme {
  const legacy = mapLegacyPreset(preferences.themePreset ?? 'warm_paper')
  const mode: ThemeMode = preferences.themeMode === 'light' || preferences.themeMode === 'dark' || preferences.themeMode === 'system'
    ? preferences.themeMode
    : legacy.mode
  const accentTone = preferences.accentTone?.trim()
    ? preferences.accentTone.trim()
    : preferences.primaryHex?.trim()
      ? 'custom'
      : legacy.accentTone
  const fontScale = Number.isFinite(preferences.fontScale) && (preferences.fontScale ?? 0) > 0 ? Number(preferences.fontScale) : 1
  return {
    mode,
    dark: mode === 'dark',
    accentTone,
    accentHex: validHex(preferences.accentHex ?? '') || validHex(preferences.primaryHex ?? ''),
    fontScale,
    fontSizePx: Math.min(18, Math.max(10, preferences.fontSizePx || 13)),
  }
}

function validHex(value: string): string {
  return /^#[0-9a-f]{6}$/i.test(value) ? value : ''
}

/** hex #rrggbb → OKLCH 相对色调用 oklch(from ...) 的源色（直接给 hex 即可，相对色语法自动转换）。 */
export function accentSourceHex(theme: ResolvedTheme): string {
  if (theme.accentTone === 'custom' && theme.accentHex) return theme.accentHex
  return ''
}

export function applyPreferencesTheme(preferences: PreferencesDTO): void {
  const theme = resolveTheme(preferences)
  const root = document.documentElement
  root.dataset.theme = theme.mode === 'system'
    ? (typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')
    : theme.mode
  root.style.colorScheme = theme.mode === 'system' ? 'light dark' : theme.mode
  const tone = theme.accentTone
  const custom = tone === 'custom' && theme.accentHex
  if (custom || !(ACCENT_TONES as readonly string[]).includes(tone)) {
    // 自定义或未知色名：走 [data-accent] 动态派生（hex → oklch(from ...) 相对色语法）。
    const hex = custom ? theme.accentHex : '#0078d6'
    root.dataset.accent = 'custom'
    root.style.setProperty('--accent-hue', hex)
    root.style.setProperty('--accent-hue-tint', `color-mix(in oklch, ${hex} ${theme.dark ? 16 : 12}%, transparent)`)
    root.style.setProperty('--accent-hue-border', `color-mix(in oklch, ${hex} 45%, transparent)`)
    root.style.setProperty('--accent-hue-contrast', '#ffffff')
  } else {
    root.dataset.accent = tone
    root.style.setProperty('--accent-hue', `var(--ds-${tone})`)
    root.style.setProperty('--accent-hue-tint', `var(--ds-${tone}-tint)`)
    root.style.setProperty('--accent-hue-border', `var(--ds-${tone}-border)`)
    root.style.setProperty('--accent-hue-contrast', `var(--ds-${tone}-contrast)`)
  }
  root.style.setProperty('--font-ui', preferences.fontFamily.trim()
    ? `"${preferences.fontFamily.replaceAll('"', '')}", var(--ds-ui-font-family)`
    : 'var(--ds-ui-font-family)')
  root.style.fontSize = `${theme.fontSizePx * theme.fontScale}px`
  // 深色时若用浅色派生的 tint/border，15 色令牌已按 [data-theme=dark] 切换，无需额外处理。
}
