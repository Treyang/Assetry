import type { PreferencesDTO } from '../types/ipc'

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
function validHex(value: string): string {
  return /^#[0-9a-f]{6}$/i.test(value) ? value : ''
}
function rgba(hex: string, alpha: number): string {
  return `color-mix(in srgb, ${hex} ${Math.round(alpha * 100)}%, transparent)`
}
export function applyPreferencesTheme(preferences: PreferencesDTO): void {
  const preset = THEME_PRESETS.find((item) => item.key === normalizePreset(preferences.themePreset)) ?? THEME_PRESETS[0]
  const paper = validHex(preferences.surfaceHex) || preset.paper
  const accent = validHex(preferences.primaryHex) || preset.accent
  const root = document.documentElement
  root.dataset.theme = preset.key
  root.style.colorScheme = preset.dark ? 'dark' : 'light'
  root.style.setProperty('--paper', paper)
  root.style.setProperty('--surface', validHex(preferences.surfaceHex) ? `color-mix(in srgb, ${paper} 90%, ${preset.dark ? '#ffffff' : '#ffffff'})` : preset.surface)
  root.style.setProperty('--accent', accent)
  root.style.setProperty('--accent-hover', `color-mix(in srgb, ${accent} 86%, ${preset.dark ? '#ffffff' : '#292923'})`)
  root.style.setProperty('--accent-soft', rgba(accent, preset.dark ? 0.2 : 0.13))
  root.style.setProperty('--accent-ring', rgba(accent, 0.24))
  root.style.setProperty('--font-ui', preferences.fontFamily.trim() ? `"${preferences.fontFamily.replaceAll('"', '')}", -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif` : '-apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Segoe UI", sans-serif')
  root.style.fontSize = `${Math.min(18, Math.max(10, preferences.fontSizePx || 13))}px`
}
