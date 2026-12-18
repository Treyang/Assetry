import type { HotkeyBindingDTO, HotkeysPrefsDTO } from '../types/ipc'

export type HotkeyActionKey = 'quickSearch' | 'quickNote' | 'toggleNotch'

export const DEFAULT_HOTKEYS_PREFS: HotkeysPrefsDTO = {
  quickSearch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+K' },
  quickNote: { enabled: true, accelerator: 'CmdOrCtrl+Shift+N' },
  toggleNotch: { enabled: true, accelerator: 'CmdOrCtrl+Shift+L' },
}

export const HOTKEY_ACTION_META: {
  key: HotkeyActionKey
  actionId: 'quick_search' | 'quick_note' | 'toggle_notch'
  label: string
  hint: string
}[] = [
  { key: 'quickSearch', actionId: 'quick_search', label: '迷你快搜', hint: '任意应用内随时呼出顶部全库搜索浮窗' },
  { key: 'quickNote', actionId: 'quick_note', label: '快速记录', hint: '任意应用内随时呼出快记浮窗，写完即入库' },
  { key: 'toggleNotch', actionId: 'toggle_notch', label: '展开 / 收起顶部挂线', hint: '随时展开顶部挂线查看固定与最新素材' },
]

/** 纯只读归一：后端旧版缺失 hotkeys 字段时回填默认 3 键，严禁修改入参。 */
export function normalizeHotkeysPrefs(raw: HotkeysPrefsDTO | null | undefined): HotkeysPrefsDTO {
  const norm = (b: HotkeyBindingDTO | undefined, fallback: HotkeyBindingDTO): HotkeyBindingDTO => ({
    enabled: typeof b?.enabled === 'boolean' ? b.enabled : fallback.enabled,
    accelerator: typeof b?.accelerator === 'string' && b.accelerator.trim() ? b.accelerator.trim() : fallback.accelerator,
  })
  return {
    quickSearch: norm(raw?.quickSearch, DEFAULT_HOTKEYS_PREFS.quickSearch),
    quickNote: norm(raw?.quickNote, DEFAULT_HOTKEYS_PREFS.quickNote),
    toggleNotch: norm(raw?.toggleNotch, DEFAULT_HOTKEYS_PREFS.toggleNotch),
  }
}

const SYMBOL_MAP: Record<string, string> = {
  cmdorctrl: '⌘',
  cmd: '⌘',
  command: '⌘',
  ctrl: '⌃',
  control: '⌃',
  alt: '⌥',
  option: '⌥',
  shift: '⇧',
  space: 'Space',
  enter: '↵',
  escape: 'Esc',
  backspace: '⌫',
  delete: '⌦',
  tab: '⇥',
  up: '↑',
  down: '↓',
  left: '←',
  right: '→',
}

/** 将标准快捷键串（如 CmdOrCtrl+Shift+K）格式化为 macOS 简洁符号（⌘⇧K）。 */
export function formatAcceleratorMac(accelerator: string): string {
  const trimmed = accelerator.trim()
  if (!trimmed) return '未设置'
  return trimmed
    .split('+')
    .map((part) => {
      const token = part.trim()
      return SYMBOL_MAP[token.toLowerCase()] ?? token.toUpperCase()
    })
    .join('')
}

export interface KeyCaptureInput {
  key: string
  code?: string
  metaKey: boolean
  ctrlKey: boolean
  altKey: boolean
  shiftKey: boolean
}

const CODE_KEY_MAP: Record<string, string> = {
  Space: 'Space',
  Tab: 'Tab',
  Enter: 'Enter',
  Backspace: 'Backspace',
  Delete: 'Delete',
  ArrowUp: 'Up',
  ArrowDown: 'Down',
  ArrowLeft: 'Left',
  ArrowRight: 'Right',
  Minus: '-',
  Equal: '=',
  BracketLeft: '[',
  BracketRight: ']',
  Backslash: '\\',
  Semicolon: ';',
  Quote: "'",
  Comma: ',',
  Period: '.',
  Slash: '/',
  Backquote: '`',
}

const MODIFIER_ONLY_KEYS = new Set(['Meta', 'Control', 'Alt', 'Shift', 'CapsLock', 'OS', 'Dead', 'Process'])

function extractKeyFromEvent(ev: KeyCaptureInput): string {
  const code = (ev.code ?? '').trim()
  // 优先读取物理按键 code，解决 macOS 按住 Option+字母时 ev.key 变成死键符号（如 ˚/˜）的问题。
  if (/^Key([A-Z])$/.test(code)) return code.slice(3)
  if (/^Digit([0-9])$/.test(code)) return code.slice(5)
  if (/^F([1-9]|1[0-9]|20)$/.test(code)) return code
  if (CODE_KEY_MAP[code]) return CODE_KEY_MAP[code]

  const key = (ev.key ?? '').trim()
  if (!key || MODIFIER_ONLY_KEYS.has(key)) return ''
  if (/^[a-zA-Z0-9]$/.test(key)) return key.toUpperCase()
  if (/^F([1-9]|1[0-9]|20)$/i.test(key)) return key.toUpperCase()
  if (key === ' ') return 'Space'
  return CODE_KEY_MAP[key] ?? ''
}

/** 从浏览器 keydown 事件解析全局快捷键；未按下修饰键或仅按 Shift 时拒绝并返回中文提示。 */
export function acceleratorFromKeyEvent(ev: KeyCaptureInput): { accelerator: string; error?: string } {
  if (MODIFIER_ONLY_KEYS.has(ev.key)) return { accelerator: '' }
  const key = extractKeyFromEvent(ev)
  if (!key) return { accelerator: '', error: '请按下字母、数字、空格或功能键' }
  if (!ev.metaKey && !ev.ctrlKey && !ev.altKey) {
    return { accelerator: '', error: '至少需同时按住 ⌘ / ⌃ / ⌥ 之一' }
  }
  const mods: string[] = []
  if (ev.metaKey) mods.push('CmdOrCtrl')
  if (ev.ctrlKey) mods.push('Ctrl')
  if (ev.altKey) mods.push('Alt')
  if (ev.shiftKey) mods.push('Shift')
  mods.push(key)
  return { accelerator: mods.join('+') }
}

/** 检查已启用的快捷键中是否存在重复绑定，冲突时返回中文提示。 */
export function findDuplicateHotkey(hotkeys: HotkeysPrefsDTO): string | null {
  const seen = new Map<string, string>()
  for (const item of HOTKEY_ACTION_META) {
    const binding = hotkeys[item.key]
    if (!binding?.enabled) continue
    const acc = binding.accelerator.trim().toLowerCase()
    if (!acc) continue
    const prev = seen.get(acc)
    if (prev) return `快捷键 ${formatAcceleratorMac(binding.accelerator)} 与「${prev}」重复，请更换`
    seen.set(acc, item.label)
  }
  return null
}
