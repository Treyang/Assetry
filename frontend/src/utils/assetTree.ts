import type { AssetTreeNodeDTO } from '../types/ipc'

export interface Slice { body: string; note: string; date: string }
export interface TreeItem { id: string; parent: string; name: string; kind: 'branch' | 'note' | 'palette' | 'slides' | 'code' | 'image' | 'gallery'; versions?: Slice[]; usage?: string; pin?: number; retired?: boolean; offline?: boolean; source?: string }
export interface Twig extends TreeItem { x: number; y: number; depth: number; count: number; more?: boolean; pages: number }

export const displayVersion = (item: TreeItem) => item.versions?.[(item.pin ?? item.versions.length) - 1]
/** 仅非编排态下的普通资产果实节点允许直接拖出展示版副本，分支、「查看全部」和编排态保持原交互。 */
export const canDragTreeAsset = (editing: boolean, node: Pick<Twig, 'id' | 'kind' | 'more'>) =>
  !editing && node.kind !== 'branch' && !node.more && !node.id.startsWith('~')
export function commitVersion(item: TreeItem, body: string, note: string, date: string): TreeItem {
  if (!body.trim() || item.kind === 'branch' || item.offline) throw new Error('当前内容无法保存，请检查内容或来源。')
  return { ...item, retired: false, versions: [...(item.versions ?? []), { body, note: note.trim(), date }] }
}
export function moveNode(rows: TreeItem[], id: string, parent: string, before = '') {
  const byId = new Map<string, TreeItem>(); for (let i = 0; i < rows.length; i++) byId.set(rows[i].id, rows[i])
  const node = byId.get(id); if (!node || id === before || (before && byId.get(before)?.parent !== parent)) return rows
  for (let p = parent; p;) { const b = byId.get(p); if (id === p || b?.kind !== 'branch') return rows; p = b.parent }
  const next = rows.filter(x => x.id !== id); next.splice(before ? next.findIndex(x => x.id === before) : next.length, 0, { ...node, parent }); return next
}
function indexTree(rows: TreeItem[]) {
  const index = new Map<string, TreeItem[]>()
  for (let i = 0; i < rows.length; i++) {
    const item = rows[i]; if (item.retired || (item.kind !== 'branch' && !item.versions?.length)) continue
    const g = index.get(item.parent); if (g) g.push(item); else index.set(item.parent, [item])
  }
  return index
}
export function listAssets(rows: TreeItem[], parent = '') {
  const index = indexTree(rows), assets: TreeItem[] = []
  const collect = (id: string) => { const list = index.get(id); if (!list) return; for (let i = 0; i < list.length; i++) { const it = list[i]; if (it.kind === 'branch') collect(it.id); else assets.push(it) } }
  collect(parent); return assets
}
export const treeItem = (n: AssetTreeNodeDTO): TreeItem => ({
  id: n.id, parent: n.parentId, name: n.name, usage: n.usageHint, offline: n.offline, source: n.sourceLabel,
  kind: n.nodeKind === 'branch' ? 'branch' : (n.assetKind === 'image' ? 'image' : n.assetKind === 'code' ? 'code' : 'note'),
  pin: n.pinnedVersion && n.pinnedVersion > 0 ? n.pinnedVersion : undefined,
  versions: (n.versions ?? []).map((v) => ({ body: v.mediaUrl || v.note || `V${v.versionNum}`, note: v.note, date: v.createdAt })),
})

// 与树枝计数共用同一遍历，历史版号有空缺时不能当成数组下标。
export function branchAssets(nodes: AssetTreeNodeDTO[], parent: string) {
  const byId = new Map(nodes.map(n => [n.id, n]))
  return listAssets(nodes.map(treeItem), parent).flatMap(row => {
    const node = byId.get(row.id)
    if (!node?.itemId) return []
    const num = node.pinnedVersion || node.latestVersion
    return [{ id: node.id, name: node.name, itemId: node.itemId, version: node.versions?.find(v => v.versionNum === num) }]
  })
}
export const seasons = ['春', '夏', '秋', '冬'] as const
export type Season = typeof seasons[number]
export function treeSeason(date: Date) {
  const m = date.getMonth(), frac = (date.getDate() - 1) / new Date(date.getFullYear(), m + 1, 0).getDate(), off = (m + 10) % 12
  return { name: seasons[Math.floor(off / 3)], progress: (off % 3 + frac) / 3 }
}
type Camera = { x: number; y: number; zoom: number }
export function scaleCamera(view: Camera, x: number, y: number, factor: number): Camera { const zoom = Math.min(2, Math.max(.4, view.zoom * factor)), r = zoom / view.zoom; return { zoom, x: x - (x - view.x) * r, y: y - (y - view.y) * r } }
export const wheelCamera = (view: Camera, x: number, y: number, delta: number, mode: number) => scaleCamera(view, x, y, Math.exp(Math.max(-.22, Math.min(.22, -delta * (mode === 1 ? 32 : mode === 2 ? 120 : 1) * .0018))))
export function createBranchTrail() {
  const steps: { id: string; from: Camera }[] = []; let returning: { id: string; from: Camera } | undefined
  return {
    open(id: string, current: Camera) { const from = returning?.id === id ? returning.from : current; returning = undefined; steps.push({ id, from }); return from },
    close(id: string, visible: { has: (key: string) => boolean }) {
      const idx = steps.findIndex(s => s.id === id); returning = undefined; if (idx < 0) return
      let allHidden = true; for (let i = idx + 1; i < steps.length; i++) if (visible.has(steps[i].id)) { allHidden = false; break }
      if (allHidden) returning = steps[idx]
      for (let i = steps.length - 1; i >= idx; i--) if (i === idx || !visible.has(steps[i].id)) steps.splice(i, 1)
      return returning?.from
    },
    finish() { returning = undefined }, clear() { steps.length = 0; returning = undefined },
  }
}
export function branchCamera(view: Camera, children: Twig[], w: number, h: number, parent?: Twig) {
  if (!children.length) return { ...view }
  let end = -Infinity, first = Infinity, last = -Infinity
  for (let i = 0; i < children.length; i++) { const n = children[i]; if (n.x > end) end = n.x; if (n.y < first) first = n.y; if (n.y > last) last = n.y }
  const origin = parent ? view.x + parent.x * view.zoom : w, room = Math.max(6, origin - 60), limit = Math.min(room, w * .36)
  const z = parent ? Math.min(view.zoom, Math.max(.4, Math.min((w - 92 - origin + limit) / Math.max(1, end - parent.x), (h - 128) / Math.max(1, last - first)))) : view.zoom
  const x = view.x + (parent?.x ?? 0) * (view.zoom - z), y = view.y + (parent?.y ?? 0) * (view.zoom - z)
  const right = end * z + x, top = first * z + y, bottom = last * z + y, pressure = Math.min(1, Math.max(0, (right / w - .76) * 5))
  const travel = Math.max(Math.min(room, w * (.135 + .095 * pressure), (106 + 54 * pressure) * z), right - w + 92)
  const center = (top + bottom) / 2, low = 48 - top, high = h - 80 - bottom
  return { x: x - travel, y: y + (low > high ? h / 2 - 16 - center : Math.max(low, Math.min(high, (h * .46 - center) * .24))), zoom: z }
}
export function glide(t: number) {
  if (t <= 0 || t >= 1) return t <= 0 ? 0 : 1
  const ramp = .32, rise = (p: number) => (p - ramp / Math.PI * Math.sin(Math.PI * p / ramp)) / (2 * (1 - ramp))
  return t < ramp ? rise(t) : t > 1 - ramp ? 1 - rise(1 - t) : (t - ramp / 2) / (1 - ramp)
}
const ROOT_SLOTS_2 = [[222, -55], [364, 17]] as const, ROOT_SLOTS_3 = [[222, -43], [600, -28], [364, 11]] as const
export function treeLayout(rows: TreeItem[], opened: Set<string>, previous: Twig[] = [], pages = new Map<string, number>(), showEmptyBranches = false): Twig[] {
  const index = indexTree(rows), counts = new Map<string, number>(), groups = new Map<string, TreeItem[]>(), spans = new Map<string, number>()
  const visibleNode = (n: TreeItem) => counts.get(n.id) !== 0 || (showEmptyBranches && n.kind === 'branch')
  const count = (parent: string): number => { const list = index.get(parent); let t = 0; if (list) for (let i = 0; i < list.length; i++) { const x = list[i]; t += x.kind === 'branch' ? count(x.id) : 1 }; counts.set(parent, t); return t }
  count('')
  function measure(parent: string): number {
    const raw = index.get(parent); if (!raw?.length) { groups.set(parent, []); spans.set(parent, 0); return 0 }
    let folders = 0, groupLen = 0, files = 0, span = 0, page = 0
    for (let i = 0; i < raw.length; i++) if (visibleNode(raw[i])) { groupLen++; if (raw[i].kind === 'branch') folders++ }
    const limit = groupLen > 3 ? 2 - (folders % 3) : 3, list: TreeItem[] = []
    for (let i = 0; i < raw.length; i++) { const n = raw[i]; if (visibleNode(n) && (n.kind === 'branch' || ++files <= limit)) list.push(n) }
    if (files > limit) list.push({ id: '~' + parent, parent, kind: 'gallery', name: '查看全部' })
    groups.set(parent, list)
    for (let i = 0; i < list.length; i++) { if (i % 3 === 0) page = 0; page += list[i].kind === 'branch' ? Math.max(88, measure(list[i].id)) : 88; if (page > span) span = page }
    spans.set(parent, span); return span
  }
  measure('')
  const result: Twig[] = [], old = previous.length ? new Map(previous.map(p => [p.id, p])) : null
  function visit(parent: string, depth: number, x: number, y: number, center: number) {
    const list = groups.get(parent); if (!list?.length) return
    const total = Math.ceil(list.length / 3), start = ((pages.get(parent) ?? 0) % total) * 3, sliceLen = Math.min(3, list.length - start)
    const s0 = spans.get(list[start].id) ?? 88, s1 = sliceLen > 1 ? (spans.get(list[start + 1].id) ?? 88) : 0, s2 = sliceLen > 2 ? (spans.get(list[start + 2].id) ?? 88) : 0
    let top = center - (s0 + s1 + s2) / 2, c0 = (top += s0) - s0 / 2, c1 = sliceLen > 1 ? (top += s1) - s1 / 2 : 0, c2 = sliceLen > 2 ? (top += s2) - s2 / 2 : 0, r0 = 214, r1 = 268, r2 = 232
    if (!depth) {
      const mid = sliceLen === 3, axis = mid ? Math.max(-28, Math.min(44, (s0 - s2) / 2)) : 0, half = mid ? s1 / 2 : 0
      c0 = Math.min(-68, axis - half) - s0 / 2; if (mid) c1 = axis
      if (sliceLen === 2) c1 = Math.max(64, axis + half) + s1 / 2; else if (sliceLen === 3) c2 = Math.max(64, axis + half) + s2 / 2
    } else if (sliceLen === 3) { const outer = Math.max(232, Math.abs(c0 - y) * 1.4, Math.abs(c2 - y) * 1.4); r0 = outer - 18; r1 = Math.max(268, outer + 6); r2 = Math.max(232, outer - 18) }
    else if (sliceLen === 2 && center > y) { r0 = Math.max(278, (c1 - y) * 1.4 + 42); r1 = 215 }
    const slots = sliceLen === 2 ? ROOT_SLOTS_2 : ROOT_SLOTS_3
    for (let i = 0; i < sliceLen; i++) {
      const item = list[start + i], mid = i === 0 ? c0 : i === 1 ? c1 : c2, ri = i === 0 ? r0 : i === 1 ? r1 : r2
      const ty = depth ? mid : slots[i][1], len = depth ? Math.max(ri, Math.abs(ty - y) * 1.4) : slots[i][0]
      const node: Twig = { ...item, depth, more: item.kind === 'gallery', pages: total, count: counts.get(item.kind === 'gallery' ? parent : item.id) ?? 1, x: x + len, y: old?.get(item.id)?.y ?? ty }
      result.push(node); if (item.kind === 'branch' && opened.has(item.id)) visit(item.id, depth + 1, node.x, node.y, mid)
    }
  }
  visit('', 0, 0, 0, 0); return result
}
