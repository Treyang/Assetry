import type { PreferencesDTO } from '../types/ipc'

export type ThemeMode = 'system' | 'light' | 'dark'
export interface AccentPalette { hue: string; tint: string; border: string; contrast: string }
export interface ResolvedTheme { mode: ThemeMode; dark: boolean; accentTone: string; accentHex: string; fontScale: number; fontSizePx: number }
export const AVATAR_TONES = [
  { key: 'terracotta', color: '#b9654d', label: '陶土' }, { key: 'sage', color: '#5d8069', label: '松绿' },
  { key: 'blue', color: '#537797', label: '雾蓝' }, { key: 'plum', color: '#87657f', label: '梅紫' }, { key: 'amber', color: '#9d7846', label: '琥珀' },
]
export const ACCENT_TONES = ['red', 'orange', 'gold', 'yellow', 'lime', 'green', 'jade', 'teal', 'cyan', 'blue', 'indigo', 'violet', 'purple', 'magenta', 'pink'] as const
export type AccentToneName = (typeof ACCENT_TONES)[number]
export const ACCENT_TONE_LABELS: Record<AccentToneName, string> = {
  red: '朱红', orange: '橙', gold: '金', yellow: '明黄', lime: '青柠', green: '绿', jade: '翡翠',
  teal: '青', cyan: '靛青', blue: '蓝', indigo: '靛蓝', violet: '紫罗兰', purple: '紫', magenta: '品红', pink: '粉',
}

export function mapLegacyPreset(raw: string): { mode: ThemeMode; accentTone: AccentToneName } {
  const k = raw.replaceAll('-', '_')
  if (k === 'sage') return { mode: 'light', accentTone: 'green' }
  if (k === 'mist_blue') return { mode: 'light', accentTone: 'blue' }
  if (k === 'graphite' || k === 'ink') return { mode: 'dark', accentTone: 'orange' }
  return { mode: 'light', accentTone: 'orange' }
}
const validHex = (v: string) => /^#[0-9a-f]{6}$/i.test(v) ? v : ''

export function resolveTheme(p: Pick<PreferencesDTO, 'themePreset' | 'primaryHex' | 'fontSizePx' | 'fontScale'> & Partial<PreferencesDTO>): ResolvedTheme {
  const legacy = mapLegacyPreset(p.themePreset ?? 'warm_paper')
  const mode: ThemeMode = p.themeMode === 'light' || p.themeMode === 'dark' || p.themeMode === 'system' ? p.themeMode : legacy.mode
  const accentTone = p.accentTone?.trim() ? p.accentTone.trim() : p.primaryHex?.trim() ? 'custom' : legacy.accentTone
  return {
    mode, dark: mode === 'dark', accentTone,
    accentHex: validHex(p.accentHex ?? '') || validHex(p.primaryHex ?? ''),
    fontScale: Number.isFinite(p.fontScale) && (p.fontScale ?? 0) > 0 ? Number(p.fontScale) : 1,
    fontSizePx: Math.min(18, Math.max(10, p.fontSizePx || 13)),
  }
}
export const accentSourceHex = (theme: ResolvedTheme) => theme.accentTone === 'custom' && theme.accentHex ? theme.accentHex : ''

export function effectiveFontSizePx(fontSizePx?: number, fontScale?: number): number {
  const raw = Number(fontSizePx)
  if (Number.isFinite(raw) && raw > 0) return Math.min(18, Math.max(10, Math.round(raw)))
  const scale = Number(fontScale)
  return Math.min(18, Math.max(10, Math.round(13 * (Number.isFinite(scale) && scale > 0 ? scale : 1))))
}
export function resolveFontFamilyStack(fontFamily?: string): string {
  const clean = (fontFamily ?? '').replaceAll('"', '').trim()
  return clean
    ? `"${clean}", inter-variable, ui-sans-serif, system-ui, -apple-system, "PingFang SC", sans-serif`
    : 'inter-variable, ui-sans-serif, system-ui, -apple-system, "SF Pro Text", "PingFang SC", "Segoe UI", sans-serif'
}

export function applyPreferencesTheme(preferences: PreferencesDTO): void {
  const theme = resolveTheme(preferences), root = document.documentElement
  root.dataset.theme = theme.mode === 'system' ? (typeof window !== 'undefined' && window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light') : theme.mode
  root.style.colorScheme = theme.mode === 'system' ? 'light dark' : theme.mode
  const tone = theme.accentTone, custom = tone === 'custom' && theme.accentHex
  if (custom || !(ACCENT_TONES as readonly string[]).includes(tone)) {
    const hex = custom ? theme.accentHex : '#0078d6'
    root.dataset.accent = 'custom'
    root.style.setProperty('--accent-hue', hex)
    root.style.setProperty('--accent-hue-tint', `color-mix(in oklch, ${hex} ${theme.dark ? 16 : 12}%, transparent)`)
    root.style.setProperty('--accent-hue-border', `color-mix(in oklch, ${hex} 45%, transparent)`)
    root.style.setProperty('--accent-hue-contrast', '#ffffff')
  } else {
    root.dataset.accent = tone
    for (const [k, s] of [['--accent-hue', ''], ['--accent-hue-tint', '-tint'], ['--accent-hue-border', '-border'], ['--accent-hue-contrast', '-contrast']]) {
      root.style.setProperty(k, `var(--ds-${tone}${s})`)
    }
  }
  // 基准字号 fontSizePx 已由后端从 fontScale 折算得到，绝不二次乘 fontScale 造成双倍放大。
  const px = `${effectiveFontSizePx(preferences.fontSizePx, preferences.fontScale)}px`
  root.style.setProperty('--ds-ui-font-size', px); root.style.fontSize = px
  root.style.setProperty('--ds-ui-font-family', resolveFontFamilyStack(preferences.fontFamily))
}
