// 日记扩展打字防断触回归单测：在 node:vm 中加载真实 internal/plugin/builtin/diary/app.js，
// 模拟最小 DOM（移除焦点元素时同步触发 blur，贴近 WebKit 行为）、定时器与 fetch，
// 验证自动保存/错误提示/天气异步返回/输入法合成期间编辑焦点、DOM 实例与输入内容不丢失。
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import vm from 'node:vm'

const APP_JS_PATH = resolve(process.cwd(), 'internal/plugin/builtin/diary/app.js')
const APP_JS_SOURCE = readFileSync(APP_JS_PATH, 'utf8')

interface MiniEvent {
  type: string
  target: MiniNode | null
  currentTarget: MiniNode | null
  relatedTarget?: MiniNode | null
  key?: string
  keyCode?: number
  metaKey?: boolean
  ctrlKey?: boolean
  shiftKey?: boolean
  isComposing?: boolean
  defaultPrevented: boolean
  propagationStopped: boolean
  preventDefault(): void
  stopPropagation(): void
}

function makeEvent(type: string, extra: Partial<MiniEvent> = {}): MiniEvent {
  return {
    type,
    target: null,
    currentTarget: null,
    defaultPrevented: false,
    propagationStopped: false,
    preventDefault() { this.defaultPrevented = true },
    stopPropagation() { this.propagationStopped = true },
    ...extra,
  }
}

class MiniClassList {
  private readonly owner: MiniNode
  constructor(owner: MiniNode) { this.owner = owner }
  private items(): string[] {
    return this.owner.className.split(/\s+/).filter(Boolean)
  }
  add(cls: string): void {
    const list = this.items()
    if (!list.includes(cls)) list.push(cls)
    this.owner.className = list.join(' ')
  }
  remove(cls: string): void {
    this.owner.className = this.items().filter((c) => c !== cls).join(' ')
  }
  toggle(cls: string, active: boolean): void { if (active) this.add(cls); else this.remove(cls) }
  contains(cls: string): boolean {
    return this.items().includes(cls)
  }
}

class MiniNode {
  tagName: string
  nodeType: number
  className = ''
  classList: MiniClassList
  style: Record<string, string> & { setProperty(k: string, v: string): void; getPropertyValue(k: string): string }
  dataset: Record<string, string> = {}
  attrs = new Map<string, string>()
  children: MiniNode[] = []
  parentNode: MiniNode | null = null
  value = ''
  selectionStart = 0
  selectionEnd = 0
  selectionDirection = 'none'
  scrollTop = 0
  scrollHeight = 24
  offsetHeight = 24
  clientWidth = 800
  hidden = false
  private _text = ''
  private listeners = new Map<string, Array<(ev: MiniEvent) => void>>()
  private readonly doc: MiniDocument

  constructor(doc: MiniDocument, tagName: string, nodeType = 1) {
    this.doc = doc
    this.tagName = tagName.toUpperCase()
    this.nodeType = nodeType
    this.classList = new MiniClassList(this)
    const styleMap = new Map<string, string>()
    this.style = Object.assign({
      setProperty(k: string, v: string) { styleMap.set(k, v) },
      getPropertyValue(k: string) { return styleMap.get(k) ?? '' },
    }, {}) as MiniNode['style']
  }

  set innerHTML(v: string) { assert.equal(v, ''); this.textContent = '' }
  get textContent(): string {
    if (this.nodeType === 3) return this._text
    if (this.children.length === 0) return this._text
    return this._text + this.children.map((c) => c.textContent).join('')
  }
  set textContent(v: string) {
    const hadFocusedChild = this.doc.activeElement && this.contains(this.doc.activeElement)
      ? this.doc.activeElement
      : null
    const oldChildren = this.children
    this.children = []
    this._text = String(v ?? '')
    for (const ch of oldChildren) ch.parentNode = null
    if (hadFocusedChild) this.doc.notifyDetached(hadFocusedChild)
  }

  get firstChild(): MiniNode | null { return this.children[0] ?? null }

  appendChild(child: MiniNode): MiniNode {
    if (child.parentNode) child.parentNode.removeChild(child)
    child.parentNode = this
    this.children.push(child)
    return child
  }
  removeChild(child: MiniNode): MiniNode {
    const idx = this.children.indexOf(child)
    if (idx >= 0) {
      const hadFocusedChild = this.doc.activeElement && child.contains(this.doc.activeElement)
        ? this.doc.activeElement
        : null
      this.children.splice(idx, 1)
      child.parentNode = null
      if (hadFocusedChild) this.doc.notifyDetached(hadFocusedChild)
    }
    return child
  }
  replaceChild(next: MiniNode, prev: MiniNode): MiniNode {
    const idx = this.children.indexOf(prev)
    if (idx < 0) return next
    const hadFocusedChild = this.doc.activeElement && prev.contains(this.doc.activeElement)
      ? this.doc.activeElement
      : null
    prev.parentNode = null
    next.parentNode = this
    this.children[idx] = next
    if (hadFocusedChild) this.doc.notifyDetached(hadFocusedChild)
    return prev
  }
  replaceWith(next: MiniNode): void {
    if (this.parentNode) this.parentNode.replaceChild(next, this)
  }

  setAttribute(k: string, v: string): void {
    this.attrs.set(k, String(v))
    if (k === 'class') this.className = String(v)
  }
  getAttribute(k: string): string | null { return this.attrs.get(k) ?? null }
  addEventListener(type: string, fn: (ev: MiniEvent) => void): void {
    const list = this.listeners.get(type) ?? []
    list.push(fn)
    this.listeners.set(type, list)
  }
  removeEventListener(type: string, fn: (ev: MiniEvent) => void): void {
    const list = this.listeners.get(type)
    if (!list) return
    this.listeners.set(type, list.filter((x) => x !== fn))
  }
  dispatchEvent(ev: MiniEvent): void {
    ev.target = ev.target ?? this
    let cur: MiniNode | null = this
    while (cur) {
      ev.currentTarget = cur
      const list = cur.listeners.get(ev.type) ?? []
      for (const fn of list) fn(ev)
      if (ev.propagationStopped || ev.type === 'blur' || ev.type === 'focus') break
      cur = cur.parentNode
    }
  }
  focus(): void {
    if (this.doc.activeElement === this) return
    const prev = this.doc.activeElement
    this.doc.activeElement = this
    if (prev) prev.dispatchEvent(makeEvent('blur', { relatedTarget: this }))
    this.dispatchEvent(makeEvent('focus'))
  }
  blur(): void {
    if (this.doc.activeElement !== this) return
    this.doc.activeElement = null
    this.dispatchEvent(makeEvent('blur', { relatedTarget: null }))
  }
  select(): void {
    this.selectionStart = 0
    this.selectionEnd = this.value.length
  }
  setSelectionRange(start: number, end: number, dir = 'none'): void {
    this.selectionStart = start
    this.selectionEnd = end
    this.selectionDirection = dir
  }
  getBoundingClientRect() { return { top: 0, left: 0, right: 200, bottom: 40, width: 200, height: 40 } }
  contains(node: MiniNode | null): boolean {
    let cur = node
    while (cur) {
      if (cur === this) return true
      cur = cur.parentNode
    }
    return false
  }
  matches(selector: string): boolean {
    const attrMatches = [...selector.matchAll(/\[([a-z0-9-]+)(?:="([^"]*)")?\]/gi)]
    for (const m of attrMatches) {
      const val = this.getAttribute(m[1])
      if (val === null) return false
      if (m[2] !== undefined && val !== m[2]) return false
    }
    const base = selector.replace(/\[[^\]]+\]/g, '')
    const classes = [...base.matchAll(/\.([a-z0-9_-]+)/gi)].map((m) => m[1])
    for (const cls of classes) {
      if (!this.classList.contains(cls)) return false
    }
    const tag = base.replace(/\.[a-z0-9_-]+/gi, '').trim()
    if (tag && this.tagName.toLowerCase() !== tag.toLowerCase()) return false
    return true
  }
  closest(selector: string): MiniNode | null {
    let cur: MiniNode | null = this
    while (cur) {
      if (cur.matches(selector)) return cur
      cur = cur.parentNode
    }
    return null
  }
  querySelectorAll(selector: string): MiniNode[] {
    const out: MiniNode[] = []
    const walk = (n: MiniNode) => {
      for (const ch of n.children) {
        if (ch.nodeType === 1 && ch.matches(selector)) out.push(ch)
        walk(ch)
      }
    }
    walk(this)
    return out
  }
  querySelector(selector: string): MiniNode | null {
    return this.querySelectorAll(selector)[0] ?? null
  }
  get isConnected(): boolean {
    return this.doc.rootEl.contains(this)
  }
}

class MiniDocument {
  documentElement: MiniNode
  body: MiniNode
  rootEl: MiniNode
  activeElement: MiniNode | null = null
  private docListeners = new Map<string, Array<(ev: MiniEvent) => void>>()

  constructor() {
    this.documentElement = new MiniNode(this, 'html')
    this.body = new MiniNode(this, 'body')
    this.rootEl = new MiniNode(this, 'div')
    this.rootEl.setAttribute('id', 'diary-app')
    this.documentElement.appendChild(this.body)
    this.body.appendChild(this.rootEl)
  }
  createElement(tag: string): MiniNode { return new MiniNode(this, tag, 1) }
  createElementNS(_ns: string, tag: string): MiniNode { return new MiniNode(this, tag, 1) }
  createTextNode(text: string): MiniNode {
    const n = new MiniNode(this, '#text', 3)
    n.textContent = text
    return n
  }
  getElementById(id: string): MiniNode | null {
    return id === 'diary-app' ? this.rootEl : null
  }
  addEventListener(type: string, fn: (ev: MiniEvent) => void): void {
    const list = this.docListeners.get(type) ?? []
    list.push(fn)
    this.docListeners.set(type, list)
  }
  notifyDetached(node: MiniNode): void {
    // 贴近 WebKit/Chromium 行为：焦点元素被从 DOM 移走时清空焦点并触发 blur
    this.activeElement = null
    node.dispatchEvent(makeEvent('blur', { relatedTarget: null }))
  }
}

interface FetchCall {
  url: string
  method: string
  body?: unknown
}

type FetchHandler = (url: string, init?: { method?: string; body?: string }) => Promise<{ ok: boolean; status: number; json(): Promise<unknown> }>

function makeJsonResponse(data: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => data,
  }
}

async function flushMicrotasks(rounds = 8): Promise<void> {
  for (let i = 0; i < rounds; i += 1) {
    await new Promise((r) => setImmediate(r))
  }
}

function createDiaryHarness(customFetch?: FetchHandler, initialBody = '## 卡片\n\n- 初始想法\n') {
  const doc = new MiniDocument()
  const calls: FetchCall[] = []
  let timerSeq = 0
  const timers = new Map<number, { fn: () => void; ms: number }>()
  let docBody = initialBody
  let docWeather = ''
  const todos = [{ text: '买牛奶', completed: false }]

  const defaultFetch: FetchHandler = async (url, init) => {
    const method = (init?.method ?? 'GET').toUpperCase()
    const parsedBody = init?.body ? JSON.parse(init.body) : undefined
    calls.push({ url, method, body: parsedBody })

    if (customFetch) {
      const res = await customFetch(url, init)
      if (res) return res
    }
    if (url.startsWith('/__diary/meta')) {
      return makeJsonResponse({ ok: true, today: '2026-12-26', weekday: '星期六', existsToday: true })
    }
    if (url.startsWith('/__diary/range')) {
      return makeJsonResponse({
        ok: true,
        granularity: 'month',
        anchor: '2026-12-26',
        start: '2026-12-01',
        end: '2026-12-31',
        days: { '2026-12-26': { date: '2026-12-26', chars: docBody.length, mtime: 1 } },
        stats: { days: 1, totalFiles: 1, chars: docBody.length, avg: docBody.length, streak: 1, best: { date: '2026-12-26', chars: docBody.length } },
      })
    }
    if (url.startsWith('/__diary/entry') && method === 'GET') {
      return makeJsonResponse({
        ok: true,
        date: '2026-12-26',
        exists: true,
        body: docBody,
        weather: docWeather,
        mtime: 1,
        chars: docBody.length,
        paragraphs: 1,
        cards: docBody.includes('## 卡片') ? [{ content: '初始想法', tags: [] }] : [],
      })
    }
    if (url.startsWith('/__diary/entry') && method === 'PUT') {
      const b = parsedBody as { body: string }
      docBody = b.body
      return makeJsonResponse({ ok: true, date: '2026-12-26', savedAt: '01:10:00', mtime: 2, chars: docBody.length, paragraphs: 1 })
    }
    if (url.startsWith('/__diary/cards') && method === 'PUT') {
      const b = parsedBody as { cards: Array<{ content: string; tags: string[] }> }
      docBody = '## 卡片\n\n' + b.cards.map((c) => `- ${c.content}`).join('\n')
      return makeJsonResponse({ ok: true, date: '2026-12-26', mtime: 2 })
    }
    if (url.startsWith('/__diary/tags')) {
      return makeJsonResponse({ ok: true, tags: ['随记'] })
    }
    if (url.startsWith('/__diary/todo') && method === 'GET') {
      return makeJsonResponse({ ok: true, date: '2026-12-26', items: todos })
    }
    if (url.startsWith('/__diary/todo') && method === 'POST') {
      return makeJsonResponse({ ok: true, date: '2026-12-26' })
    }
    if (url.startsWith('/__diary/weather') && method === 'PUT') {
      const b = parsedBody as { text: string }
      docWeather = b.text
      return makeJsonResponse({ ok: true, date: '2026-12-26', weather: docWeather })
    }
    if (url === '/__diary/asset' && method === 'POST') {
      const b = parsedBody as { name: string; data: string }
      return makeJsonResponse({ ok: true, path: `_assets/mock-${b.name}`, bytes: b.data.length })
    }
    return makeJsonResponse({ ok: false, error: `unexpected ${method} ${url}` }, 500)
  }

  const hostHandlers = new Map<string, Array<(payload: unknown) => void>>()
  let hitTarget: MiniNode | null = null
  const docWithHit = doc as MiniDocument & { elementFromPoint: (x: number, y: number) => MiniNode | null }
  docWithHit.elementFromPoint = () => hitTarget
  const win: Record<string, unknown> = {
    innerWidth: 1000,
    innerHeight: 700,
    localStorage: { getItem: () => null, setItem: () => {} },
    assetry: {
      on(name: string, fn: (payload: unknown) => void) {
        const list = hostHandlers.get(name) ?? []
        list.push(fn)
        hostHandlers.set(name, list)
      },
      host: { info: async () => ({ theme: 'light', fontSizePx: 13 }) },
    },
    setTimeout(fn: () => void, ms: number) {
      const id = ++timerSeq
      timers.set(id, { fn, ms })
      return id
    },
    clearTimeout(id: number) { timers.delete(id) },
    requestAnimationFrame(fn: () => void) { fn(); return 1 },
    addEventListener() {},
    removeEventListener() {},
    getComputedStyle() { return { lineHeight: '22px', paddingTop: '8px', paddingBottom: '8px', rowGap: '3px' } },
    FileReader: class MockFileReader {
      result: string | null = null
      onload: (() => void) | null = null
      onerror: (() => void) | null = null
      readAsDataURL(file: { name?: string; type?: string; content?: string }) {
        const mime = file.type || 'image/png'
        const b64 = Buffer.from(file.content || 'png-bytes').toString('base64')
        this.result = `data:${mime};base64,${b64}`
        this.onload?.()
      }
    },
  }
  win.window = win
  win.document = doc
  win.fetch = defaultFetch

  const ctx = vm.createContext(win)
  vm.runInContext(APP_JS_SOURCE, ctx, { filename: APP_JS_PATH })

  async function runTimers(): Promise<void> {
    const entries = [...timers.entries()]
    timers.clear()
    for (const [, entry] of entries) entry.fn()
    await flushMicrotasks()
  }

  return {
    doc, calls, timers, runTimers, flushMicrotasks,
    getDocBody: () => docBody,
    setHitTarget: (n: MiniNode | null) => { hitTarget = n },
    emitHost: (name: string, payload: unknown) => {
      for (const fn of hostHandlers.get(name) ?? []) fn(payload)
    },
  }
}

function typeInto(el: MiniNode, nextValue: string, cursorPos = nextValue.length) {
  el.value = nextValue
  el.selectionStart = cursorPos
  el.selectionEnd = cursorPos
  el.dispatchEvent(makeEvent('input'))
}

test('卡片打字 900ms 自动保存与范围刷新期间不销毁 textarea 且不断焦', async () => {
  const h = createDiaryHarness()
  await h.flushMicrotasks()

  const cardMain = h.doc.rootEl.querySelector('.dd-ev-main')
  assert.ok(cardMain, '应渲染出初始卡片')
  cardMain.dispatchEvent(makeEvent('click'))

  const ta = h.doc.rootEl.querySelector('.dd-ev-input')
  assert.ok(ta, '点击卡片后应进入编辑态并挂载 textarea')
  assert.equal(h.doc.activeElement, ta, '进入编辑态后 textarea 应持有焦点')

  typeInto(ta, '初始想法，打字一半停顿一下', 12)
  await h.runTimers()

  // 确认确实发起了卡片保存与范围刷新
  assert.ok(h.calls.some((c) => c.url === '/__diary/cards' && c.method === 'PUT'), '应触发卡片保存请求')
  assert.ok(h.calls.some((c) => c.url.startsWith('/__diary/range') && c.method === 'GET'), '保存后应刷新统计范围')

  // 关键断言：同一个 textarea 实例仍在 DOM 中、保持聚焦、光标位置与文本未丢失
  assert.equal(ta.isConnected, true, '自动保存后 textarea 不应被重建或脱离 DOM')
  assert.equal(h.doc.activeElement, ta, '自动保存后 textarea 不应失焦')
  assert.equal(h.doc.rootEl.querySelector('.dd-ev-input'), ta, 'DOM 中应仍是同一个 textarea 实例')
  assert.equal(ta.selectionStart, 12)
  assert.equal(ta.selectionEnd, 12)

  // 继续打字应无缝保存最新内容
  typeInto(ta, '初始想法，打字一半停顿一下——继续流畅输入')
  await h.runTimers()
  assert.ok(h.getDocBody().includes('继续流畅输入'), '继续输入的内容应能正常落盘')
  assert.equal(h.doc.activeElement, ta)
})

test('卡片保存失败（HTTP 500）时就地显示错误而不打断打字', async () => {
  const h = createDiaryHarness(async (url, init) => {
    if (url === '/__diary/cards' && init?.method === 'PUT') {
      return makeJsonResponse({ ok: false, error: '磁盘忙' }, 500)
    }
    return undefined as never
  })
  await h.flushMicrotasks()

  h.doc.rootEl.querySelector('.dd-ev-main')!.dispatchEvent(makeEvent('click'))
  const ta = h.doc.rootEl.querySelector('.dd-ev-input')!
  typeInto(ta, '写到一半保存报错')
  await h.runTimers()

  assert.equal(ta.isConnected, true, '保存失败不应销毁 textarea')
  assert.equal(h.doc.activeElement, ta, '保存失败不应让 textarea 失焦')
  const errEl = h.doc.rootEl.querySelector('.dd-err')!
  assert.equal(errEl.hidden, false)
  assert.match(errEl.textContent, /磁盘忙/)
})

test('保存请求在途时继续输入，旧保存完成不会把状态覆盖成已保存', async () => {
  let resolvePut!: (res: { ok: boolean; status: number; json(): Promise<unknown> }) => void
  const h = createDiaryHarness(async (url, init) => {
    if (url === '/__diary/cards' && init?.method === 'PUT') {
      return new Promise((r) => { resolvePut = r })
    }
    return undefined as never
  })
  await h.flushMicrotasks()

  h.doc.rootEl.querySelector('.dd-ev-main')!.dispatchEvent(makeEvent('click'))
  const ta = h.doc.rootEl.querySelector('.dd-ev-input')!
  typeInto(ta, '第一段')
  await h.runTimers()

  // 保存尚未返回时继续输入
  typeInto(ta, '第一段，又补了第二段')
  assert.match(h.doc.rootEl.querySelector('.dd-status')!.textContent, /未保存/)

  // 旧保存返回
  resolvePut(makeJsonResponse({ ok: true, date: '2026-12-26', mtime: 2 }))
  await h.flushMicrotasks()

  assert.match(h.doc.rootEl.querySelector('.dd-status')!.textContent, /未保存/, '仍有新改动时状态不能被旧保存覆盖为已保存')
  assert.equal(h.doc.activeElement, ta)
})

test('原文模式打字 900ms 自动保存后不销毁 textarea、不失焦、光标不变', async () => {
  const h = createDiaryHarness(undefined, '旧正文内容\n\n## 卡片\n\n- 卡片1\n')
  await h.flushMicrotasks()

  const rawBtn = h.doc.rootEl.querySelector('.dd-rawbtn')!
  rawBtn.dispatchEvent(makeEvent('click'))
  const rawTa = h.doc.rootEl.querySelector('.dd-textarea')!
  rawTa.focus()
  typeInto(rawTa, '旧正文内容\n新写的一行', 8)
  await h.runTimers()

  assert.ok(h.calls.some((c) => c.url === '/__diary/entry' && c.method === 'PUT'))
  assert.equal(rawTa.isConnected, true)
  assert.equal(h.doc.activeElement, rawTa)
  assert.equal(rawTa.selectionStart, 8)
  assert.equal(rawTa.selectionEnd, 8)
})

test('天气保存异步返回不会打断已经点开正在输入的新卡片', async () => {
  let resolveWeather!: (res: { ok: boolean; status: number; json(): Promise<unknown> }) => void
  const h = createDiaryHarness(async (url, init) => {
    if (url === '/__diary/weather' && init?.method === 'PUT') {
      return new Promise((r) => { resolveWeather = r })
    }
    return undefined as never
  })
  await h.flushMicrotasks()

  h.doc.rootEl.querySelector('.dd-weather')!.dispatchEvent(makeEvent('click'))
  const weatherInput = h.doc.rootEl.querySelector('.dd-weather-input')!
  weatherInput.value = '晴 12°'
  weatherInput.blur()

  h.doc.rootEl.querySelector('.dd-ev-main')!.dispatchEvent(makeEvent('click'))
  const ta = h.doc.rootEl.querySelector('.dd-ev-input')!
  typeInto(ta, '刚切进卡片开始打字')

  resolveWeather(makeJsonResponse({ ok: true, date: '2026-12-26', weather: '晴 12°' }))
  await h.flushMicrotasks()

  assert.equal(ta.isConnected, true, '天气响应返回不应销毁正在编辑的卡片 textarea')
  assert.equal(h.doc.activeElement, ta, '天气响应返回不应让卡片失焦')
  assert.equal(h.doc.rootEl.querySelector('.dd-weather')!.textContent, '晴 12°')
})

test('输入法合成期间延后卡片自动保存且不因回车误提交', async () => {
  const h = createDiaryHarness()
  await h.flushMicrotasks()

  h.doc.rootEl.querySelector('.dd-ev-main')!.dispatchEvent(makeEvent('click'))
  const ta = h.doc.rootEl.querySelector('.dd-ev-input')!
  ta.dispatchEvent(makeEvent('compositionstart'))
  typeInto(ta, 'nihao')
  await h.runTimers()
  assert.equal(h.calls.some((c) => c.url === '/__diary/cards' && c.method === 'PUT'), false, '合成期间不应提前落盘半截拼音')

  // 合成期间 Cmd+Enter / Escape 不应退出编辑
  ta.dispatchEvent(makeEvent('keydown', { key: 'Enter', metaKey: true, isComposing: true }))
  ta.dispatchEvent(makeEvent('keydown', { key: 'Escape', keyCode: 229 }))
  assert.equal(h.doc.activeElement, ta, '合成期间快捷键不应退出卡片编辑')

  // 合成结束后恢复保存
  ta.value = '你好'
  ta.dispatchEvent(makeEvent('compositionend'))
  await h.runTimers()
  assert.equal(h.calls.some((c) => c.url === '/__diary/cards' && c.method === 'PUT'), true, '合成结束后应正常触发保存')
  assert.ok(h.getDocBody().includes('你好'))

  // 标签弹窗输入法回车不误添加标签
  h.doc.rootEl.querySelector('.dd-ev-side')!.dispatchEvent(makeEvent('click'))
  const tagInput = h.doc.rootEl.querySelector('.dd-taginput')!
  tagInput.value = 'ce'
  tagInput.dispatchEvent(makeEvent('keydown', { key: 'Enter', isComposing: true }))
  assert.equal(h.calls.some((c) => c.url === '/__diary/tags/name' && c.method === 'POST'), false, '标签输入法回车不应误提交')
})

test('顶部待办输入期间后台范围刷新会延后而不是销毁输入框', async () => {
  let weekRequests = 0
  let resolveWeekRange: ((res: { ok: boolean; status: number; json(): Promise<unknown> }) => void) | null = null
  const h = createDiaryHarness(async (url) => {
    if (url.startsWith('/__diary/range?granularity=week') && ++weekRequests > 1) {
      return new Promise((r) => { resolveWeekRange = r })
    }
    return undefined as never
  })
  await h.flushMicrotasks()

  // 发起一次异步范围刷新（如点击“周”视图按钮），在请求未返回时点开待办输入框打字
  h.doc.rootEl.querySelectorAll('button').find((b) => b.textContent === '月')!.dispatchEvent(makeEvent('click'))
  await h.flushMicrotasks()
  assert.ok(h.doc.rootEl.querySelector('.dd-grid'))
  h.doc.rootEl.querySelector('.dd-toggle-todo')!.dispatchEvent(makeEvent('click'))
  const buttons = h.doc.rootEl.querySelectorAll('button')
  const weekBtn = buttons.find((b) => b.textContent === '周')!
  weekBtn.dispatchEvent(makeEvent('click'))
  assert.ok(resolveWeekRange, '应发起周视图 range 请求')

  h.doc.rootEl.querySelector('.dd-todo-add')!.dispatchEvent(makeEvent('click'))
  const todoInput = h.doc.rootEl.querySelector('.dd-todo-edit')!
  assert.equal(h.doc.activeElement, todoInput)
  typeInto(todoInput, '写到一半的待办')

  // 输入法合成回车不应误提交
  todoInput.dispatchEvent(makeEvent('keydown', { key: 'Enter', isComposing: true }))
  assert.equal(todoInput.isConnected, true)
  assert.equal(h.doc.activeElement, todoInput)
  assert.equal(h.calls.some((c) => c.url === '/__diary/todo' && c.method === 'POST'), false)

  // 后台 range 请求返回，此时正在编辑待办，不应销毁输入框
  resolveWeekRange!(makeJsonResponse({
    ok: true,
    granularity: 'week',
    anchor: '2026-12-26',
    start: '2026-12-21',
    end: '2026-12-27',
    days: { '2026-12-26': { date: '2026-12-26', chars: 42, mtime: 3 } },
    stats: { days: 1, totalFiles: 1, chars: 42, avg: 42, streak: 1, best: { date: '2026-12-26', chars: 42 } },
  }))
  await h.flushMicrotasks()
  assert.equal(todoInput.isConnected, true, '后台 range 刷新不应销毁正在输入的待办框')
  assert.equal(h.doc.activeElement, todoInput, '后台 range 刷新不应让待办框失焦')

  // 取消待办编辑后，延后的侧栏刷新应立即生效（显示周视图单元格）
  todoInput.dispatchEvent(makeEvent('keydown', { key: 'Escape' }))
  assert.ok(h.doc.rootEl.querySelector('.dd-weeks'), '结束待办输入后应补上延后的侧栏刷新')
})

test('拖入图片到卡片：正常 MIME 与空 MIME 按扩展名都能上传并写入卡片', async () => {
  const h = createDiaryHarness()
  await h.flushMicrotasks()

  const card = h.doc.rootEl.querySelector('.dd-ev')!
  const dropWithMime = makeEvent('drop', {
    dataTransfer: {
      types: ['Files'],
      files: [{ name: 'shot.png', type: 'image/png', content: 'abc' }],
      dropEffect: '',
    },
  })
  card.dispatchEvent(dropWithMime)
  await h.flushMicrotasks()
  await h.runTimers()
  assert.ok(h.calls.some((c) => c.url === '/__diary/asset' && c.method === 'POST'), '应发起图片上传请求')
  assert.ok(h.getDocBody().includes('![](_assets/mock-shot.png)'), '卡片应写入上传后的图片引用')

  // WKWebView / Finder 某些拖拽场景下 File.type 为空字符串，应按扩展名兜底识别
  const card2 = h.doc.rootEl.querySelector('.dd-ev')!
  card2.dispatchEvent(makeEvent('drop', {
    dataTransfer: {
      types: ['Files'],
      files: [{ name: 'photo.JPG', type: '', content: 'xyz' }],
      dropEffect: '',
    },
  }))
  await h.flushMicrotasks()
  await h.runTimers()
  assert.ok(h.getDocBody().includes('![](_assets/mock-photo.JPG)'), '空 MIME 的合法图片也应成功上传')
})

test('拖入无扩展名图片按 MIME 补全后缀；不支持格式显示提示且不留空卡片', async () => {
  const h = createDiaryHarness()
  await h.flushMicrotasks()

  const cardsWrap = h.doc.rootEl.querySelector('.dd-cards')!
  // 空白区拖入无扩展名 PNG：应先快照 files 再 addCard，并自动补 .png 后缀
  const dt = {
    types: ['Files'],
    files: [{ name: 'clipboard-img', type: 'image/png', content: 'raw' }],
    dropEffect: '',
  }
  cardsWrap.dispatchEvent(makeEvent('drop', { dataTransfer: dt }))
  await h.flushMicrotasks()
  const assetCall = h.calls.find((c) => c.url === '/__diary/asset' && c.method === 'POST')
  assert.ok(assetCall, '空白区拖入图片应上传')
  assert.equal((assetCall.body as { name: string }).name, 'clipboard-img.png', '无扩展名图片应补全后缀')

  // 空白区拖入不支持格式：应显示错误且不保留多余空白卡片
  const beforeCount = h.doc.rootEl.querySelectorAll('.dd-ev').length
  h.doc.rootEl.querySelector('.dd-cards')!.dispatchEvent(makeEvent('drop', {
    dataTransfer: {
      types: ['Files'],
      files: [{ name: 'notes.pdf', type: 'application/pdf' }],
      dropEffect: '',
    },
  }))
  await h.flushMicrotasks()
  assert.equal(h.doc.rootEl.querySelectorAll('.dd-ev').length, beforeCount, '失败后不应留下空草稿卡片')
  const errEl = h.doc.rootEl.querySelector('.dd-err')!
  assert.match(errEl.textContent, /暂仅支持/, '应显示清晰的格式限制提示')
})

test('宿主原生 diary.drop-assets 事件：按坐标命中卡片、空白新建卡片并报错不支持格式', async () => {
  const h = createDiaryHarness()
  await h.flushMicrotasks()

  const card = h.doc.rootEl.querySelector('.dd-ev')!
  assert.ok(card.getAttribute('data-card-id'), '卡片必须带有 data-card-id 供命中测试')

  // 1) 命中现有卡片：直接插入到该卡片并立即展开编辑态（不新增多余卡片）
  h.setHitTarget(card)
  h.emitHost('diary.drop-assets', { x: 400, y: 120, paths: ['_assets/native-1.heic'], errors: [] })
  await h.runTimers()
  assert.equal(h.doc.rootEl.querySelectorAll('.dd-ev').length, 1, '命中现有卡片不应新建卡片')
  assert.ok(h.getDocBody().includes('![](_assets/native-1.heic)'), '应把 HEIC 配图写入命中卡片')
  assert.ok(h.doc.rootEl.querySelector('.dd-ev.is-editing'), '拖入后卡片应展开编辑态方便立刻看到图片')

  // 2) 命中空白区：新建一张卡片写入配图，并同时展示部分失败原因
  h.setHitTarget(null)
  const before = h.doc.rootEl.querySelectorAll('.dd-ev').length
  h.emitHost('diary.drop-assets', { x: 400, y: 400, paths: ['_assets/native-2.png'], errors: ['notes.pdf：暂仅支持图片'] })
  await h.runTimers()
  assert.equal(h.doc.rootEl.querySelectorAll('.dd-ev').length, before + 1, '空白区应新增卡片')
  assert.ok(h.getDocBody().includes('![](_assets/native-2.png)'), '新增卡片应写入图片')
  assert.match(h.doc.rootEl.querySelector('.dd-err')!.textContent, /notes\.pdf/, '错误提示应展示在日记内')
})

test('日记默认周历与全宽正文，辅助面板按需展开且不打断编辑', async () => {
  const h = createDiaryHarness()
  await h.flushMicrotasks()
  const root = h.doc.rootEl
  assert.equal(root.querySelectorAll('.dd-wcell').length, 7)
  assert.equal(root.querySelector('.dd-split'), null)
  assert.equal(root.querySelector('.dd-todo-list'), null)
  assert.equal(root.querySelector('.dd-stats'), null)
  root.querySelector('.dd-ev-main')!.dispatchEvent(makeEvent('click'))
  const input = root.querySelector('.dd-ev-input')!
  typeInto(input, '保留这段文字')
  root.querySelector('.dd-toggle-todo')!.dispatchEvent(makeEvent('click'))
  assert.ok(root.querySelector('.dd-todo-list'))
  root.querySelector('.dd-toggle-stats')!.dispatchEvent(makeEvent('click'))
  assert.ok(root.querySelector('.dd-stats'))
  assert.equal(root.querySelector('.dd-todo-list'), null)
  assert.equal(root.querySelector('.dd-ev-input'), input)
  assert.equal(input.value, '保留这段文字')
})

test('切换日期前保存失败，保留当天正文和错误提示', async () => {
  const h = createDiaryHarness(async (url) => url === '/__diary/cards'
    ? makeJsonResponse({ ok: false, error: '写入失败' }, 500) : undefined as never)
  await h.flushMicrotasks()
  const root = h.doc.rootEl
  root.querySelector('.dd-ev-main')!.dispatchEvent(makeEvent('click'))
  typeInto(root.querySelector('.dd-ev-input')!, '不能丢的内容')
  root.querySelector('.dd-wcell')!.dispatchEvent(makeEvent('click'))
  await h.flushMicrotasks()
  assert.equal(h.calls.filter(c => c.url.startsWith('/__diary/entry?')).length, 1)
  assert.equal(root.querySelector('.dd-ev-input')!.value, '不能丢的内容')
  assert.match(root.querySelector('.dd-err')!.textContent, /写入失败/)
})

test('便签板和小窗运行真实脚本，失败保留输入，快速新建先提交，跨页面保留其他便签', async () => {
  const source = readFileSync(resolve('internal/plugin/builtin/quicknote/app.js'), 'utf8')
  let notes: { text: string }[] = [], fail = true
  const kv = {
    get: async () => ({ value: structuredClone(notes), found: true }),
    transact: async ([op]: { value: typeof notes }[]) => {
      if (fail) throw new Error('磁盘忙')
      notes = structuredClone(op.value)
      return { revision: 2 }
    },
  }
  function open(page: string) {
    const doc = new MiniDocument(), nodes = new Map<string, MiniNode>()
    doc.body.dataset.page = page
    const html = readFileSync(resolve('internal/plugin/builtin/quicknote/' + page + '.html'), 'utf8')
    for (const m of html.matchAll(/<(\w+)[^>]* id="([^"]+)"/g)) {
      const node = doc.createElement(m[1])
      nodes.set(m[2], node)
      doc.rootEl.appendChild(node)
    }
    doc.getElementById = id => nodes.get(id) ?? null
    const assetry = { kv, notch: { setBadge: async () => {} }, ui: { toast: async () => {} } }
    vm.runInNewContext(source, { window: { assetry, addEventListener() {} }, document: doc, requestAnimationFrame: (fn: () => void) => fn(), setTimeout: () => 1, clearTimeout() {} })
    return (id: string) => nodes.get(page + '-' + id)!
  }
  const board = open('board'), mini = open('mini')
  await flushMicrotasks()
  typeInto(board('input'), '第一条')
  board('add').dispatchEvent(makeEvent('click'))
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(board('input').value, '第一条')
  assert.match(board('status').textContent, /磁盘忙/)
  fail = false
  board('add').dispatchEvent(makeEvent('click'))
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(board('input').value, '')
  assert.equal(board('grid').querySelectorAll('.note-card').length, 1)
  typeInto(mini('input'), '第二条')
  mini('add').dispatchEvent(makeEvent('click'))
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(mini('input').value, '')
  assert.equal(mini('list').querySelectorAll('li').length, 2)
  assert.equal(notes.map(n => n.text).join('/'), '第二条/第一条')
})
