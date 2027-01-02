<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { branchCamera, canDragTreeAsset, createBranchTrail, glide, scaleCamera, treeLayout, wheelCamera, type Season, type TreeItem, type Twig } from '../utils/assetTree.ts'
import { blendFoliage, createBreeze, createTreeRoutes, displayTree, type Climate, foliage, grain, paintTree, type Pose } from '../utils/treePaint.ts'
import IconSvg from './IconSvg.vue'
const props = defineProps<{ season: { name: Season; progress: number }; rows: TreeItem[]; editing: boolean; selected: string; opened: Set<string>; startExpanded?: boolean }>()
const emit = defineEmits<{ pick: [item: TreeItem]; preview: [item: TreeItem]; 'quick-look': [item: TreeItem]; 'drag-asset': [event: PointerEvent, item: TreeItem]; toggle: [id: string]; gallery: [parent: string]; move: [id: string, parent: string, before: string]; blank: [] }>()
const surface = ref<HTMLElement>(), canvas = ref<HTMLCanvasElement>(), pages = ref(new Map<string, number>()), visible = ref<Pose[]>([])
const sprouts = new Map<string, HTMLElement>(), buttons = new Map<string, HTMLElement>(), sideBuds: { id: string; x: number; y: number }[] = []
const season = computed(() => foliage(props.season.name, props.season.progress)), cues = { 春: '轻摇新芽', 夏: '轻摇枝叶', 秋: '轻触落叶', 冬: '抖落积雪' }
const pageEnds = computed(() => { const all = visible.value, seen = new Set<string>(), out: Pose[] = []; for (let i = all.length - 1; i >= 0; i--) { const n = all[i]; if (!seen.has(n.parent)) { seen.add(n.parent); if (n.pages > 1) out.push(n) } }; return out.reverse() })
let prevEdit = false, prevRows: Array<{ id: string; parent: string; retired?: boolean }> = [], action = '', scene: Pose[] = [], frame = 0, mounted = false, ro: ResizeObserver, theme: MutationObserver
const sameRows = (a: typeof prevRows, b: readonly TreeItem[]) => a.length === b.length && a.every((x, i) => x.id === b[i].id && x.parent === b[i].parent && Boolean(x.retired) === Boolean(b[i].retired)); const layout = computed<Twig[]>((previous) => { const same = Boolean(previous) && prevEdit === props.editing && sameRows(prevRows, props.rows); const res = treeLayout(props.rows, props.opened, same ? previous : undefined, pages.value, props.editing); prevEdit = props.editing; prevRows = props.rows.map(n => ({ id: n.id, parent: n.parent, retired: n.retired })); return res })
const width = ref(0), height = ref(0), zoom = ref(1), view = { x: 0, y: 0 }, trail = createBranchTrail()
const cap = (n: number) => Math.max(0, Math.min(n, 1)); const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches || document.documentElement.dataset.motionPaused === 'true'
const toggle = (id: string) => { action = id; emit('toggle', id) }; const changePage = (n: Twig) => { trail.clear(); pages.value.set(n.parent, ((pages.value.get(n.parent) ?? 0) + 1) % n.pages) }
type Animation = (now: number, instant: boolean) => boolean
let growth: Animation | undefined, flight: Animation | undefined, hover = '', focusPath = '', climate = season.value, weatherStart = -Infinity, targetClimate = season.value, lastTime = 0, wheelTarget: number | undefined
const breeze = createBreeze(), routes = createTreeRoutes(), accents = new Map<string, number>(), pulses = new Map<string, number>(), climates = new Map<string, Climate>()
const requestDraw = () => { if (mounted && !frame) frame = requestAnimationFrame(tick) }
function tick(now: number) { frame = 0; const instant = reduced(); if (growth?.(now, instant)) growth = undefined; if (flight?.(now, instant)) stopFollow(); if (draw(now, instant) || growth || flight) requestDraw() }
const localSeason = (id: string, now: number) => { const t = (now - weatherStart - (id ? grain(id) % 286 : 0)) / 1120; return t >= 1 ? targetClimate : blendFoliage(climates.get(id) ?? climate, targetClimate, t) }
watch(season, dest => { const now = performance.now(), prev = new Map(scene.map(n => [n.id, localSeason(n.id, now)])); climate = localSeason('', now); climates.clear(); for (const [id, c] of prev) climates.set(id, c); targetClimate = dest; weatherStart = now; requestDraw() }, { flush: 'sync' })
const touch = (id: string, e: MouseEvent) => { if ((moved && e.detail) || reduced()) return; pulses.set(id, performance.now()); requestDraw() }; const pointAt = (id: string) => { hover = id; requestDraw() }
watch(() => props.selected, requestDraw)
function place(n: Pose, x: number, y: number, amount: number) {
  const el = sprouts.get(n.id); if (!el) return; const z = zoom.value; el.style.transform = `translate3d(${x * z + view.x}px,${y * z + view.y}px,0) translate(-50%,-50%) scale(${Math.max(.86, z)})`
  el.tabIndex = amount > .8 ? 0 : -1; el.style.opacity = String(amount); el.style.pointerEvents = amount > .8 ? '' : 'none'
}
function draw(now = performance.now(), instant = reduced()) {
  const ctx = canvas.value?.getContext('2d'); if (!ctx || !mounted) return false; const elapsed = Math.min(40, Math.max(1, now - lastTime)); lastTime = now; const scale = Math.min(2, devicePixelRatio || 1)
  ctx.setTransform(scale, 0, 0, scale, 0, 0); ctx.clearRect(0, 0, width.value, height.value); ctx.translate(view.x, view.y); ctx.scale(zoom.value, zoom.value)
  if (instant) { weatherStart = -Infinity; pulses.clear(); breeze.clear() }
  const windy = breeze.active(now), route = new Set<string>(), target = hover || props.selected || focusPath; let active = windy || now - weatherStart < 1420, node = scene.find(n => n.id === target)
  while (node && !route.has(node.id)) { route.add(node.id); node = scene.find(n => n.id === node!.parent) }
  const approach = (a: number, b: number) => instant || Math.abs(a - b) < .003 ? b : (active = true, a + (b - a) * (1 - Math.exp(-elapsed / 86)))
  for (const n of scene) accents.set(n.id, approach(accents.get(n.id) ?? 1, (route.has(n.id) || n.parent === target || !route.size) ? 1 : (hover || props.selected) ? .66 : .82))
  function effect(id: string) {
    const age = Math.max(0, now - (pulses.get(id) ?? -Infinity)), auto = (now - weatherStart - grain(id) % 286 - 480) / 1030; let swing = 0, shed = 0
    if (age < 1280) { swing = Math.sin(age * .020) * Math.exp(-age * .0036); shed = cap((age - 90) / 1120); active = true }
    else { pulses.delete(id); if (targetClimate.amber > .6 && auto > 0 && auto < 1 && grain(id) % 3 !== 1) { shed = auto; active = true } }
    return { climate: localSeason(id, now), swing, shed, emphasis: accents.get(id) ?? 1 }
  }
  sideBuds.length = 0; const displayed = displayTree(scene, zoom.value)
  paintTree(ctx, displayed, document.documentElement.dataset.theme === 'dark', effect, place, (id, p) => sideBuds.push({ id, ...p }), windy ? (x, y) => breeze.at(x, y, now) : undefined, routes(scene, displayed))
  for (const n of displayed) {
    const btn = buttons.get(n.id); if (!btn) continue; const reveal = n.depth ? .78 : n.x < 300 ? .55 : n.x < 480 ? .68 : .78, z = zoom.value, a = glide((n.growth - reveal) / (1 - reveal))
    btn.style.transform = `translate3d(${n.x * z + view.x}px,${n.y * z + view.y + 6 - 5 * (1 - a)}px,0) translateX(-50%) scale(${Math.max(.78, Math.min(1.1, z)) * (.94 + .06 * a)})`
    btn.tabIndex = a > .55 ? 0 : -1; btn.style.opacity = String(a * (.48 + .52 * (accents.get(n.id) ?? 1))); btn.style.pointerEvents = a > .55 ? '' : 'none'
  }
  return active
}
const snapshot = () => { stopFollow(); return { ...view, zoom: zoom.value } }; const restore = (pos: ReturnType<typeof snapshot>) => { resize(); zoom.value = pos.zoom; pan(pos.x, pos.y, false) }
const stopFollow = () => { flight = undefined; wheelTarget = undefined; trail.finish() }
function pan(x: number, y: number, animate = true, duration = 440, toZoom = zoom.value) {
  wheelTarget = undefined; const ox = view.x, oy = view.y, oz = zoom.value, start = performance.now()
  if (!animate || reduced()) { stopFollow(); view.x = x; view.y = y; zoom.value = toZoom; requestDraw(); return }
  flight = (now, instant) => { const t = instant ? 1 : cap((now - start) / duration), u = glide(t); view.x = ox + (x - ox) * u; view.y = oy + (y - oy) * u; zoom.value = oz + (toZoom - oz) * u; return t === 1 }; requestDraw()
}
function fit(animate = true) {
  trail.clear(); focusPath = ''; const nodes = layout.value, right = Math.max(220, ...nodes.map(n => n.x)), first = Math.min(0, ...nodes.map(n => n.y)), last = Math.max(0, ...nodes.map(n => n.y))
  const z = Math.max(.4, Math.min(1.12, (width.value - 104) / right, (height.value - 128) / (last - first || 1))); pan(Math.max(0, (width.value - right * z - 20) * .32), (height.value - (first + last) * z) / 2 - 16, animate, 560, z)
}
function follow(nodes: Twig[]) {
  if (!nodes.length) return
  const z = zoom.value, w = width.value, h = height.value; let x = view.x, y = view.y
  const right = Math.max(...nodes.map(n => n.x)) * z, left = Math.min(...nodes.map(n => n.x)) * z, bottom = Math.max(...nodes.map(n => n.y)) * z, top = Math.min(...nodes.map(n => n.y)) * z
  if (right + x > w - 100) x = w - 100 - right; if (left + x < 84) x = 84 - left
  if (bottom + y > h - 76) y = h - 76 - bottom; if (top + y < 32) y = 32 - top
  if (x !== view.x || y !== view.y) pan(x, y)
}
function locate(id: string) { const parent = props.rows.find(r => r.id === id)?.parent; const node = layout.value.find(n => n.id === id) ?? layout.value.find(n => n.more && n.parent === parent); if (node) follow([node]) }
function transition(initial = false) {
  if (!mounted) return
  const clicked = action; action = ''; const old = new Map(scene.map(n => [n.id, n])), next = new Map(layout.value.map(n => [n.id, n]))
  if (!initial && !clicked && scene.length === next.size && scene.every(n => { const d = next.get(n.id); return n.growth === 1 && d?.x === n.x && d.y === n.y && d.parent === n.parent })) {
    scene = layout.value.map(node => ({ ...node, growth: 1 })); visible.value = scene; return
  }
  const added = layout.value.filter(n => !old.has(n.id)), order = new Map(added.map((n, i) => [n.id, i])), removed = scene.filter(n => !next.has(n.id)), target = [...layout.value, ...removed]
  const deepest = Math.max(0, ...removed.map(n => n.depth)), removeLevels = deepest - Math.min(...removed.map(n => n.depth)) + 1
  const firstDepth = Math.min(...added.map(n => n.depth)), levels = Math.max(1, ...added.map(n => n.depth - firstDepth + 1)), start = performance.now()
  let duration = initial ? 1150 : (clicked && props.opened.has(clicked)) ? 828 : removed.length ? 584 : 740; visible.value = target.map(n => ({ ...n, growth: 0 }))
  if (clicked) {
    const from = { ...view, zoom: zoom.value }, children = layout.value.filter(n => n.parent === clicked)
    const to = children.length ? (focusPath = clicked, branchCamera(trail.open(clicked, from), children, width.value, height.value, next.get(clicked))) : (focusPath = next.get(clicked)?.parent ?? '', trail.close(clicked, next))
    if (to) {
      const anchor = next.get(clicked), dz = to.zoom - from.zoom
      duration = Math.max(duration, Math.min(1160, 354 + Math.hypot(to.x - from.x + (anchor?.x ?? 0) * dz, to.y - from.y + (anchor?.y ?? 0) * dz) * 1.32)); pan(to.x, to.y, true, duration, to.zoom)
    } else stopFollow()
  } else if (!initial && added.length) { trail.clear(); follow(added) }
  growth = (now, instant) => {
    const t = instant || (initial && props.startExpanded) ? 1 : cap((now - start) / duration)
    scene = target.map(node => {
      const prev = old.get(node.id), leaving = !next.has(node.id), stagger = Math.min(.19, (order.get(node.id) ?? 0) * .062)
      const p = leaving ? cap(t * removeLevels - (deepest - node.depth)) : prev ? t : cap((t * levels - (node.depth - firstDepth) - stagger) / (1 - stagger)); const prog = prev?.growth ?? 0
      return { ...node, x: node.x + ((prev?.x ?? node.x) - node.x) * (1 - glide(t)), y: node.y + ((prev?.y ?? node.y) - node.y) * (1 - glide(t)), growth: prog + ((leaving ? 0 : 1) - prog) * glide(p) }
    })
    if (t === 1) { scene = scene.filter(n => next.has(n.id)); visible.value = scene; for (const n of removed) { accents.delete(n.id); pulses.delete(n.id) }; if (!next.has(hover)) pointAt('') }
    return t === 1
  }
  requestDraw()
}
watch(layout, () => transition(), { flush: 'post' })
const scaleBy = (factor: number, x = width.value / 2, y = height.value / 2, animate = true) => { trail.clear(); const d = scaleCamera({ ...view, zoom: zoom.value }, x, y, factor); pan(d.x, d.y, animate, 260, d.zoom) }
function wheel(e: WheelEvent) {
  breeze.leave(); if (drag) return; trail.clear(); const rect = surface.value!.getBoundingClientRect(), x = e.clientX - rect.left, y = e.clientY - rect.top
  if (e.ctrlKey || e.metaKey) return scaleBy(Math.exp(-e.deltaY * .01), x, y, false)
  if (Math.abs(e.deltaX) > Math.abs(e.deltaY)) return pan(view.x - e.deltaX, view.y - e.deltaY, false)
  if (!e.deltaY) return
  const origin = zoom.value, goal = wheelCamera({ ...view, zoom: wheelTarget ?? origin }, x, y, e.deltaY, e.deltaMode).zoom; stopFollow()
  if (reduced() || goal === origin) return scaleBy(goal / origin, x, y, false)
  wheelTarget = goal; const start = performance.now(), from = { ...view, zoom: origin }
  flight = (now, instant) => { const t = instant ? 1 : cap((now - start) / 145), next = scaleCamera(from, x, y, (goal + (origin - goal) * (1 - t) ** 3) / origin); view.x = next.x; view.y = next.y; zoom.value = next.zoom; return t === 1 }
  requestDraw()
}
const dragId = ref(''), over = ref(''), ghost = ref({ x: 0, y: 0 }); let drag: { x: number; y: number; ox: number; oy: number; id: string; pointer: number } | undefined, moved = false
const worldPointer = (e: PointerEvent) => { const r = surface.value!.getBoundingClientRect(); return { x: (e.clientX - r.left - view.x) / zoom.value, y: (e.clientY - r.top - view.y) / zoom.value } }
const budAt = (e: PointerEvent, pt = worldPointer(e)) => (e.target as HTMLElement).closest('button') ? undefined : sideBuds.find(p => Math.hypot(pt.x - p.x, pt.y - p.y) < Math.max(12 / zoom.value, 15))
const leave = () => { breeze.leave(); surface.value!.style.cursor = ''; if (!moved) drag = undefined; if (hover) pointAt('') }
function down(e: PointerEvent) {
  breeze.leave(); if (e.button !== 0 || !e.isPrimary) return; const target = e.target as HTMLElement, btn = target.closest<HTMLElement>('[data-id]'); moved = false
  if (target.closest('.page') || (btn && (!props.editing || btn.dataset.id?.startsWith('~')))) return
  if (!target.closest('.sprout') && !budAt(e)) stopFollow()
  drag = { x: e.clientX, y: e.clientY, ox: view.x, oy: view.y, id: btn?.dataset.id ?? '', pointer: e.pointerId }
}
function move(e: PointerEvent) {
  if (!drag) {
    const p = worldPointer(e); surface.value!.style.cursor = budAt(e, p) ? 'pointer' : ''
    if (!e.buttons && e.pointerType !== 'touch' && !reduced() && breeze.move(p.x, p.y, zoom.value, performance.now(), sideBuds)) requestDraw()
    return
  }
  if (drag.pointer !== e.pointerId) return
  const dx = e.clientX - drag.x, dy = e.clientY - drag.y; if (!moved && Math.hypot(dx, dy) < 5) return; trail.clear(); moved = true
  if (!surface.value!.hasPointerCapture(e.pointerId)) surface.value!.setPointerCapture(e.pointerId)
  if (!drag.id) { pan(drag.ox + dx, drag.oy + dy, false); return }
  const rect = surface.value!.getBoundingClientRect(); ghost.value = { x: e.clientX - rect.left, y: e.clientY - rect.top }; dragId.value = drag.id
  over.value = document.elementFromPoint(e.clientX, e.clientY)?.closest<HTMLElement>('[data-id]')?.dataset.id ?? ''
}
function up(e: PointerEvent) {
  if (!drag || drag.pointer !== e.pointerId) return
  if (dragId.value && e.type === 'pointerup' && over.value !== drag.id) {
    const dest = scene.find(n => n.id === over.value)
    if (dest?.kind === 'branch') emit('move', drag.id, dest.id, '')
    else if (dest && !dest.more) emit('move', drag.id, dest.parent, dest.id)
    else if (!dest && ghost.value.x < 84) emit('move', drag.id, '', '')
  } else if (!moved && !drag.id && e.type === 'pointerup' && !(e.target as HTMLElement).closest('.sprout')) { const bud = budAt(e); if (bud) touch(bud.id, e); else { focusPath = ''; requestDraw(); emit('blank') } }
  drag = undefined; dragId.value = ''; over.value = ''
}
const activate = (node: Twig, e: UIEvent) => { if (moved && e.detail) return; if (node.more) emit('gallery', node.parent); else if (node.kind === 'branch' && !props.editing) toggle(node.id); else emit('pick', node) }
const onNodePointerDown = (e: PointerEvent, node: Twig) => { if (canDragTreeAsset(props.editing, node)) emit('drag-asset', e, node) }
function keyboard(node: Twig, e: KeyboardEvent) {
  if (e.repeat) return
  if (props.editing || node.more || node.kind === 'branch') activate(node, e)
  else if (e.key === ' ') emit('quick-look', node)
  else emit('preview', node)
}
const preview = (node: Twig) => { if (node.more) emit('gallery', node.parent); else if (node.kind !== 'branch' && !props.editing) emit('preview', node) }
function resize() {
  const el = surface.value!, w = el.clientWidth, h = el.clientHeight
  if (!w || !h || (width.value === w && height.value === h)) return
  const first = !width.value, dpr = Math.min(2, devicePixelRatio || 1); view.y += (h - height.value) / 2; width.value = w; height.value = h; canvas.value!.width = w * dpr; canvas.value!.height = h * dpr
  if (first) fit(false); else if (props.selected) locate(props.selected)
  draw()
}
onMounted(() => { mounted = true; resize(); transition(true); ro = new ResizeObserver(resize); ro.observe(surface.value!); theme = new MutationObserver(requestDraw); theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-motion-paused'] }) })
onBeforeUnmount(() => { mounted = false; cancelAnimationFrame(frame); stopFollow(); ro.disconnect(); theme.disconnect() }); defineExpose({ fit, scaleBy, locate, zoom, snapshot, restore })
</script>
<template>
  <div ref="surface" class="wood" :data-season="props.season.name" @wheel.prevent="wheel" @pointerdown="down" @pointermove="move" @pointerup="up" @pointercancel="up" @pointerleave="leave">
    <canvas ref="canvas" aria-hidden="true" />
    <button v-for="n in visible" :key="'bud-' + n.id" class="sprout" :ref="el => el ? sprouts.set(n.id, el as HTMLElement) : sprouts.delete(n.id)" :aria-label="cues[props.season.name] + ' · ' + n.name" :data-tooltip="cues[props.season.name]" @click="touch(n.id, $event)" />
    <button v-for="n in visible" :key="n.id" :ref="el => el ? buttons.set(n.id, el as HTMLElement) : buttons.delete(n.id)" :class="{ chosen: selected === n.id, hovered: over === n.id, branch: n.kind === 'branch', more: n.more, inline: !n.depth && n.y < 0 }" :data-id="n.id" :aria-label="n.name" :aria-expanded="n.kind === 'branch' ? opened.has(n.id) : undefined" @pointerenter="pointAt(n.id)" @pointerleave="pointAt('')" @dragstart.prevent @pointerdown="onNodePointerDown($event, n)" @click="activate(n, $event)" @dblclick="preview(n)" @keydown.space.stop.prevent="keyboard(n, $event)" @keydown.enter.stop.prevent="keyboard(n, $event)" @focus="($event.target as HTMLElement).matches(':focus-visible') && follow([n])">
      <IconSvg :name="n.kind === 'branch' ? (opened.has(n.id) ? 'folder-open' : 'folder') : n.kind === 'image' ? 'gallery' : n.kind" :size="n.kind === 'branch' ? 24 : 20" disable-motion />
      <span>{{ n.name }}<small v-if="n.more"> · {{ n.count }}</small><small v-if="n.offline"> · 离线</small></span>
    </button>
    <button v-for="(n, i) in pageEnds" :key="'page-' + n.parent" class="page" :style="{ top: (12 + i * 36) + 'px' }" @click="changePage(n)">{{ rows.find(r => r.id === n.parent)?.name ?? '主干' }} · 下一组 {{ (pages.get(n.parent) ?? 0) + 1 }} / {{ n.pages }}</button>
    <template v-if="dragId"><div class="root-target">主干</div><div class="ghost" :style="{ left: ghost.x + 'px', top: ghost.y + 'px' }">{{ rows.find(x => x.id === dragId)?.name }}</div></template>
  </div>
</template>
<style scoped>
.wood { position: relative; flex: 1; min-width: 0; overflow: clip; touch-action: none; cursor: grab; user-select: none; } .wood:active { cursor: grabbing; }
canvas { position: absolute; inset: 0; width: 100%; height: 100%; pointer-events: none; }
button { position: absolute; top: 0; left: 0; opacity: 0; flex-direction: column; gap: 4px; transform-origin: top center; padding: 0 4px 4px; color: var(--ds-foreground-secondary); border-radius: var(--ds-radius-xs); }
button[data-id] { cursor: pointer; } button[data-id] span:not(.icon-svg) { white-space: nowrap; max-width: 156px; text-overflow: ellipsis; overflow: hidden; line-height: 20px; }
button.inline { flex-direction: row; gap: 6px; } button[data-id].inline span:not(.icon-svg) { max-width: 84px; }
button[data-id] :deep(.icon-svg) { opacity: .57; } button[data-id] :deep(svg [stroke-width]) { stroke-width: 1.4; }
button[data-id]:is(:hover, :focus-visible, [aria-expanded=true], .chosen) :deep(.icon-svg) { opacity: 1; color: var(--ds-foreground-primary); }
button[data-id]:hover { color: var(--ds-foreground-primary); } button.chosen, button.more { color: var(--ds-green-foreground); }
button.chosen span:not(.icon-svg), button.hovered, .ghost, .root-target { background: var(--ds-green-tint); border-radius: var(--ds-radius-xs); } button.chosen span:not(.icon-svg) { padding: 0 8px; }
.ghost, .root-target { pointer-events: none; position: absolute; padding: 8px 12px; color: var(--ds-green-foreground); } .root-target { left: 4px; top: 5%; height: 90%; width: 76px; display: grid; place-items: center; }
.page { margin-top: var(--tree-page-offset, 0px); opacity: 1; left: auto; right: 12px; padding: 6px 10px; background: var(--ds-surface-secondary); } .sprout { width: 52px; height: 48px; border-radius: 50%; transform-origin: center; cursor: pointer; padding: 0; }
@media (prefers-reduced-motion: no-preference) { html:not([data-motion-paused=true]) button[data-id] :deep(.icon-svg) { transition: translate .28s ease-out, scale .24s ease-out, color .2s, opacity .18s; } html:not([data-motion-paused=true]) button[data-id]:hover :deep(.icon-svg) { translate: 0 -2px; scale: 1.08; } html:not([data-motion-paused=true]) button[data-id]:active :deep(.icon-svg) { translate: 0 1px; scale: .94; } }
</style>
