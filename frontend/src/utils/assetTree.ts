// 树只接收已选内容及其逻辑分组。归属和文件路径互相独立。
export interface Slice { body: string; note: string; date: string }
export interface TreeItem {
  id: string; parent: string; name: string
  kind: 'branch' | 'note' | 'palette' | 'slides' | 'code' | 'image' | 'gallery'
  versions?: Slice[]; usage?: string; pin?: number; retired?: boolean; offline?: boolean; source?: string
}
export interface Twig extends TreeItem { x: number; y: number; depth: number; count: number; more?: boolean; pages: number }

export const displayVersion = (item: TreeItem) => item.versions?.[(item.pin ?? item.versions.length) - 1]
export function commitVersion(item: TreeItem, body: string, note: string, date: string): TreeItem {
  if (!body.trim() || item.kind === 'branch' || item.offline) throw new Error('当前内容无法保存，请检查内容或来源。')
  return { ...item, retired: false, versions: [...(item.versions ?? []), { body, note: note.trim(), date }] }
}
export function moveNode(rows: TreeItem[], id: string, parent: string, before = '') {
  const byId = new Map<string, TreeItem>(); for (let i = 0; i < rows.length; i++) byId.set(rows[i].id, rows[i])
  const node = byId.get(id)
  if (!node || id === before || (before && byId.get(before)?.parent !== parent)) return rows
  for (let p = parent; p;) { const branch = byId.get(p); if (id === p || branch?.kind !== 'branch') return rows; p = branch.parent }
  const next = rows.filter(x => x.id !== id)
  next.splice(before ? next.findIndex(x => x.id === before) : next.length, 0, { ...node, parent })
  return next
}
function indexTree(rows: TreeItem[]) {
  const index = new Map<string, TreeItem[]>()
  for (let i = 0; i < rows.length; i++) {
    const item = rows[i]
    if (item.retired || (item.kind !== 'branch' && !item.versions?.length)) continue
    const group = index.get(item.parent)
    if (group) group.push(item); else index.set(item.parent, [item])
  }
  return index
}
export function listAssets(rows: TreeItem[], parent = '') {
  const index = indexTree(rows), assets: TreeItem[] = []
  function collect(id: string) {
    const list = index.get(id); if (!list) return
    for (let i = 0; i < list.length; i++) { const it = list[i]; if (it.kind === 'branch') collect(it.id); else assets.push(it) }
  }
  collect(parent); return assets
}
export const seasons = ['春', '夏', '秋', '冬'] as const
export type Season = typeof seasons[number]
export function treeSeason(date: Date) {
  const month = date.getMonth(), year = date.getFullYear(), fraction = (date.getDate() - 1) / new Date(year, month + 1, 0).getDate(), offset = (month + 10) % 12
  return { name: seasons[Math.floor(offset / 3)], progress: (offset % 3 + fraction) / 3 }
}
type Camera = { x: number; y: number; zoom: number }
export function scaleCamera(view: Camera, x: number, y: number, factor: number): Camera {
  const zoom = Math.min(2, Math.max(.4, view.zoom * factor)), ratio = zoom / view.zoom
  return { zoom, x: x - (x - view.x) * ratio, y: y - (y - view.y) * ratio }
}
export function wheelCamera(view: Camera, x: number, y: number, delta: number, mode: number): Camera {
  return scaleCamera(view, x, y, Math.exp(Math.max(-.22, Math.min(.22, -delta * (mode === 1 ? 32 : mode === 2 ? 120 : 1) * .0018))))
}
export function createBranchTrail() {
  type Step = { id: string; from: Camera }
  const steps: Step[] = []; let returning: Step | undefined
  return {
    open(id: string, current: Camera) { const from = returning?.id === id ? returning.from : current; returning = undefined; steps.push({ id, from }); return from },
    close(id: string, visible: { has: (key: string) => boolean }) {
      const index = steps.findIndex(s => s.id === id); returning = undefined; if (index < 0) return
      let allHidden = true; for (let i = index + 1; i < steps.length; i++) if (visible.has(steps[i].id)) { allHidden = false; break }
      if (allHidden) returning = steps[index]
      for (let i = steps.length - 1; i >= index; i--) if (i === index || !visible.has(steps[i].id)) steps.splice(i, 1)
      return returning?.from
    },
    finish() { returning = undefined },
    clear() { steps.length = 0; returning = undefined },
  }
}
export function branchCamera(view: Camera, children: Twig[], w: number, h: number, parent?: Twig) {
  if (!children.length) return { ...view }
  let end = -Infinity, first = Infinity, last = -Infinity
  for (let i = 0; i < children.length; i++) { const n = children[i]; if (n.x > end) end = n.x; if (n.y < first) first = n.y; if (n.y > last) last = n.y }
  const origin = parent ? view.x + parent.x * view.zoom : w, room = Math.max(6, origin - 60), limit = Math.min(room, w * .36)
  const z = parent ? Math.min(view.zoom, Math.max(.4, Math.min((w - 92 - origin + limit) / Math.max(1, end - parent.x), (h - 128) / Math.max(1, last - first)))) : view.zoom
  const x = view.x + (parent?.x ?? 0) * (view.zoom - z), y = view.y + (parent?.y ?? 0) * (view.zoom - z)
  const right = end * z + x, top = first * z + y, bottom = last * z + y
  const pressure = Math.min(1, Math.max(0, (right / w - .76) * 5))
  const lead = Math.min(room, w * (.135 + .095 * pressure), (106 + 54 * pressure) * z)
  const travel = Math.max(lead, right - w + 92), center = (top + bottom) / 2, drift = (h * .46 - center) * .24, low = 48 - top, high = h - 80 - bottom
  return { x: x - travel, y: y + (low > high ? h / 2 - 16 - center : Math.max(low, Math.min(high, drift))), zoom: z }
}
export function glide(t: number) {
  if (t <= 0 || t >= 1) return t <= 0 ? 0 : 1
  const ramp = .32, rise = (p: number) => (p - ramp / Math.PI * Math.sin(Math.PI * p / ramp)) / (2 * (1 - ramp))
  return t < ramp ? rise(t) : t > 1 - ramp ? 1 - rise(1 - t) : (t - ramp / 2) / (1 - ramp)
}
const ROOT_SLOTS_2 = [[222, -55], [364, 17]] as const, ROOT_SLOTS_3 = [[222, -43], [600, -28], [364, 11]] as const
export function treeLayout(rows: TreeItem[], opened: Set<string>, previous: Twig[] = [], pages = new Map<string, number>()): Twig[] {
  const index = indexTree(rows), counts = new Map<string, number>()
  function count(parent: string): number {
    const list = index.get(parent); let total = 0
    if (list) for (let i = 0; i < list.length; i++) { const x = list[i]; total += x.kind === 'branch' ? count(x.id) : 1 }
    counts.set(parent, total); return total
  }
  count('')
  const groups = new Map<string, TreeItem[]>(), spans = new Map<string, number>()
  function measure(parent: string): number {
    const raw = index.get(parent); if (!raw || !raw.length) { groups.set(parent, []); spans.set(parent, 0); return 0 }
    let folders = 0, groupLen = 0
    for (let i = 0; i < raw.length; i++) { const n = raw[i]; if (counts.get(n.id) !== 0) { groupLen++; if (n.kind === 'branch') folders++ } }
    const limit = groupLen > 3 ? 2 - (folders % 3) : 3, list: TreeItem[] = []
    let files = 0, span = 0, page = 0
    for (let i = 0; i < raw.length; i++) {
      const n = raw[i]; if (counts.get(n.id) === 0) continue
      if (n.kind === 'branch' || ++files <= limit) list.push(n)
    }
    if (files > limit) list.push({ id: '~' + parent, parent, kind: 'gallery', name: '查看全部' })
    groups.set(parent, list)
    for (let i = 0; i < list.length; i++) {
      if (i % 3 === 0) page = 0
      const item = list[i]
      page += item.kind === 'branch' ? measure(item.id) : 88
      if (page > span) span = page
    }
    spans.set(parent, span); return span
  }
  measure('')
  const result: Twig[] = [], old = previous.length ? new Map<string, Twig>() : null
  if (old) for (let i = 0; i < previous.length; i++) old.set(previous[i].id, previous[i])
  function visit(parent: string, depth: number, x: number, y: number, center: number) {
    const list = groups.get(parent); if (!list || !list.length) return
    const total = Math.ceil(list.length / 3), start = ((pages.get(parent) ?? 0) % total) * 3
    const sliceLen = Math.min(3, list.length - start)
    const s0 = spans.get(list[start].id) ?? 88
    const s1 = sliceLen > 1 ? (spans.get(list[start + 1].id) ?? 88) : 0
    const s2 = sliceLen > 2 ? (spans.get(list[start + 2].id) ?? 88) : 0
    let top = center - (s0 + s1 + s2) / 2
    let c0 = (top += s0) - s0 / 2, c1 = sliceLen > 1 ? (top += s1) - s1 / 2 : 0, c2 = sliceLen > 2 ? (top += s2) - s2 / 2 : 0
    let r0 = 214, r1 = 268, r2 = 232
    if (!depth) {
      const middle = sliceLen === 3, axis = middle ? Math.max(-28, Math.min(44, (s0 - s2) / 2)) : 0, half = middle ? s1 / 2 : 0
      c0 = Math.min(-68, axis - half) - s0 / 2
      if (middle) c1 = axis
      if (sliceLen === 2) c1 = Math.max(64, axis + half) + s1 / 2
      else if (sliceLen === 3) c2 = Math.max(64, axis + half) + s2 / 2
    } else if (sliceLen === 3) {
      const outer = Math.max(232, Math.abs(c0 - y) * 1.4, Math.abs(c2 - y) * 1.4)
      r0 = outer - 18; r1 = Math.max(268, outer + 6); r2 = Math.max(232, outer - 18)
    } else if (sliceLen === 2 && center > y) { r0 = Math.max(278, (c1 - y) * 1.4 + 42); r1 = 215 }
    const slots = sliceLen === 2 ? ROOT_SLOTS_2 : ROOT_SLOTS_3
    for (let i = 0; i < sliceLen; i++) {
      const item = list[start + i], mid = i === 0 ? c0 : i === 1 ? c1 : c2, ri = i === 0 ? r0 : i === 1 ? r1 : r2
      const ty = depth ? mid : slots[i][1], length = depth ? Math.max(ri, Math.abs(ty - y) * 1.4) : slots[i][0]
      const node: Twig = { ...item, depth, more: item.kind === 'gallery', pages: total, count: counts.get(item.kind === 'gallery' ? parent : item.id) ?? 1, x: x + length, y: old?.get(item.id)?.y ?? ty }
      result.push(node)
      if (item.kind === 'branch' && opened.has(item.id)) visit(item.id, depth + 1, node.x, node.y, mid)
    }
  }
  visit('', 0, 0, 0, 0); return result
}
