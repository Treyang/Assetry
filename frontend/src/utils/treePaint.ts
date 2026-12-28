import type { Season, Twig } from './assetTree.ts'

export type Pose = Twig & { growth: number }
type Point = { x: number; y: number }
const clamp = (v: number) => Math.max(0, Math.min(1, v))
const ease = (v: number) => clamp(v) ** 2 * (3 - 2 * clamp(v))
const mix = (a: number, b: number, t: number) => a + (b - a) * t
const pitch = 1.94

export function foliage(name: Season, t: number) {
  const phase = { 春: 0, 夏: 1, 秋: 2, 冬: 3 }[name] + clamp(t)
  const pulse = (a: number, b: number, c: number, d: number) => ease((phase - a) / (b - a)) - ease((phase - c) / (d - c))
  return {
    leaf: pulse(.05, .84, 2.25, 2.98), bloom: pulse(.08, .4, .56, .89), fruit: pulse(1.12, 1.85, 2.27, 2.83),
    snow: pulse(3, 3.42, 3.62, 4), moss: .12 + .88 * pulse(.04, .68, 2.05, 3),
    hue: 74 + 51 * pulse(.31, 1.37, 1.93, 2.4) - 48 * pulse(2, 2.63, 3.12, 3.94),
    amber: pulse(1.97, 2.52, 2.92, 3.46), frost: pulse(2.78, 3.25, 3.72, 4), green: pulse(.52, 1.35, 1.94, 2.43),
  }
}
export type Climate = ReturnType<typeof foliage>
export function blendFoliage(from: Climate, to: Climate, progress: number) {
  const state = { ...from }, p = ease(progress)
  for (const k of Object.keys(state) as (keyof Climate)[]) state[k] = mix(from[k], to[k], p)
  return state
}
export function grain(id: string) {
  let seed = 187
  for (const c of id) seed = (Math.imul(seed, 31) + c.charCodeAt(0)) >>> 0
  return seed
}
const randomSource = (seed: number) => () => ((seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0) / 4294967296)

export function createBreeze() {
  type Sample = Point & { time: number }
  type Sweep = Sample & { dx: number; dy: number; length2: number; radius: number; force: number }
  let previous: Sample | undefined
  const sweeps: Sweep[] = [], lifetime = 760
  const weight = (s: Sweep, x: number, y: number) => {
    const u = clamp(((x - s.x) * s.dx + (y - s.y) * s.dy) / s.length2), rx = x - s.x - u * s.dx, ry = y - s.y - u * s.dy
    return Math.max(0, 1 - (rx * rx + ry * ry) / (s.radius * s.radius)) ** 2
  }
  return {
    move(x: number, y: number, z: number, time: number, buds: Point[]) {
      const last = previous && time - previous.time < 140 ? previous : undefined
      const dx = x - (last?.x ?? x), dy = y - (last?.y ?? y), length = Math.hypot(dx, dy)
      if (last && length * z < 3) return false
      previous = { x, y, time }
      const speed = last ? length * z / Math.max(5, time - last.time) : .3
      const dir = Math.abs(dx) >= Math.abs(dy) * .4 ? Math.sign(dx) || 1 : Math.sign(dy)
      const force = dir * (.55 + .45 * clamp(speed / 1.8)) * (last ? Math.min(1, length * z / 35) : .45)
      const s = { x: x - dx, y: y - dy, dx, dy, time, length2: length ** 2 || 1, radius: Math.min(60, 42 / z + 9), force }
      if (!buds.some(p => weight(s, p.x, p.y) > 0)) return false
      sweeps.push(s); if (sweeps.length > 48) sweeps.shift()
      return true
    },
    at(x: number, y: number, time: number) {
      let sum = 0
      for (const s of sweeps) {
        const w = weight(s, x, y), age = Math.max(0, time - s.time)
        if (w && age < lifetime) sum += s.force * w * Math.sin(age * .019) * Math.exp(-age * .0053) * (1 - ease((age - 540) / 220))
      }
      return Math.tanh(sum * 1.65) * 11
    },
    active(time: number) { while (sweeps.length && time - sweeps[0].time >= lifetime) sweeps.shift(); return sweeps.length > 0 },
    leave() { previous = undefined },
    clear() { previous = undefined; sweeps.length = 0 },
  }
}

const tone = (a: number, b: number, t: number) =>
  (Math.round(mix(a >> 16 & 255, b >> 16 & 255, t)) << 16) | (Math.round(mix(a >> 8 & 255, b >> 8 & 255, t)) << 8) | Math.round(mix(a & 255, b & 255, t))
function palette(c: Climate, dark: boolean) {
  const color = (a: number, b: number, d: number) => '#' + tone(tone(tone(a, b, c.amber), d, c.frost), 0xffffff, dark ? .13 : 0).toString(16).padStart(6, '0')
  return {
    wood: dark ? ['#eee9e2', '#c6bec0', '#aea9a8', '#777775'] : ['#161318', '#33232b', '#746765', '#99988b'],
    green: [color(0x537c0b, 0xa95421, 0x667f89), color(0x76c500, 0xe08928, 0x94aeb9), color(0xb6f804, 0xf7b82d, 0xc0d9e4), color(0xe0ff36, 0xffdc75, 0xe1f2ff)],
    fleck: color(0x7efb00, 0xc84112, 0xadc8dc),
  }
}

function branchLine(a: Point, b: Point, seed: number, tilt: number, finish: number) {
  const dx = b.x - a.x, dy = b.y - a.y, kink = Math.min(1, Math.abs(dx) / 145)
  return (t: number) => {
    const u = 1 - t, arc = u * t, ripple = kink * arc * arc * (Math.sin(seed % 17 + t * 10) * 80 + Math.sin(seed % 5 + t * 21) * 31)
    return { x: a.x + dx * t, y: a.y + dy * t + arc * ((dx * tilt - dy) * u - (dx * finish - dy) * t) + ripple }
  }
}
type Line = ReturnType<typeof branchLine>
export interface BranchEffect { climate: Climate; emphasis: number; swing: number; shed: number }

export function displayTree(scene: Pose[], zoom: number) {
  if (zoom >= .78) return scene
  const gap = (.78 - zoom) / zoom
  return scene.map(n => n.depth || n.y >= 0 ? n : n.x > 500 ? { ...n, x: n.x + 40 * gap } : { ...n, y: n.y - 32 * gap })
}

const twig = (axis: Line, at: number, dx: number, dy: number, seed: number) => { const p = axis(at); return branchLine(p, { x: p.x + dx, y: p.y + dy }, seed, dy / dx * 1.25, dy / dx * .38) }
const crest = { x: 22, y: -42 }, dip = { x: 249, y: 26 }, ridge = { x: 383, y: -12 }
const first = branchLine({ x: -172, y: 51 }, crest, 271, -.48, .02), middle = branchLine(crest, dip, 366, -.03, .01)
const rise = branchLine(dip, ridge, 144, -.04, -.03), tail = branchLine(ridge, { x: 552, y: -14 }, 99, .02, .05)
const pendant = branchLine(tail(.48), { x: 536, y: 95 }, 246, .84, 1.12)
const lowTwig = twig(middle, .24, 82, 72, 821), highTwig = twig(rise, .22, 49, -38, 432)
const shortTwig = twig(tail, .19, 45, 51, 221), tipTwig = twig(tail, .68, 77, -30, 444), hangingTwig = twig(pendant, .73, 48, -3, 301)
const fixed = [first, middle, rise, tail, pendant, lowTwig, highTwig, shortTwig, tipTwig, hangingTwig]

type Obstacle = { line: Line; side: number; growth: number; fixed?: boolean }
type BranchPath = { line: Line; at: number; peak: number; end: number; fork?: { line: Line; at: number; seed: number } }

function steer(base: Line, obstacles: Obstacle[], main: boolean) {
  const a = base(0), b = base(1), length = b.x - a.x
  if (length <= 0) return base
  const count = Math.max(8, Math.ceil(length / 5)), lower = new Float64Array(count + 1).fill(-Infinity)
  const upper = new Float64Array(count + 1).fill(Infinity), push = new Float64Array(count + 1)
  for (const { line, side, growth, fixed: isFix } of obstacles) {
    const x0 = line(0).x, x1 = line(1).x
    if (x1 <= x0 || x1 < a.x - 16 || x0 > b.x + 16) continue
    for (let i = 1; i < count; i++) {
      const t = i / count, p = base(t)
      if (p.x < x0 - 16 || p.x > x1 + 16) continue
      const u = clamp((p.x - x0) / (x1 - x0)), dy = (p.y - line(u).y) * side
      if (!isFix && dy < 228) push[i] += side * ease((growth - u + .18) / .36) * ease((228 - dy) / 148) * Math.sin(t * Math.PI) * 37
      for (const dx of [-14, 0, 14]) {
        const q = line(clamp((p.x + dx - x0) / (x1 - x0))), gap = side > 0 ? (isFix && x1 < a.x ? 12 : main ? 32 : 24) : (isFix ? 17 : 26)
        const bound = q.y - p.y + side * gap
        if (side > 0) lower[i] = Math.max(lower[i], bound); else upper[i] = Math.min(upper[i], bound)
      }
    }
  }
  const shift = new Float64Array(count + 1), step = length / count, win = Math.ceil(80 / step)
  for (let i = 1; i < count; i++) {
    let sum = 0, wSum = 0
    for (let j = Math.max(0, i - win); j <= Math.min(count, i + win); j++) { const w = ease(1 - Math.abs(i - j) * step / 80); sum += w * push[j]; wSum += w }
    shift[i] = 32 * Math.tanh(sum / wSum / 32) * ease(Math.min(i, count - i) * step / 74)
  }
  for (let pass = 0; pass < 8; pass++) {
    let pivot = 0, delta = 0
    for (let i = 1; i < count; i++) { const d = Math.max(lower[i], Math.min(upper[i], shift[i])) - shift[i]; if (Math.abs(d) > Math.abs(delta)) { pivot = i; delta = d } }
    if (Math.abs(delta) < .2) break
    for (let i = 1; i < count; i++) { const u = clamp(Math.abs(i - pivot) / Math.min(215 / step, i < pivot ? pivot : count - pivot)); shift[i] += delta * (1 - u * u) ** 2 }
  }
  return (t: number) => { const p = base(t), u = clamp(t) * count, i = Math.min(count - 1, Math.floor(u)); return { x: p.x, y: p.y + mix(shift[i], shift[i + 1], u - i) } }
}

export function createTreeRoutes() {
  const saved = new Map<string, { parent: string; x: number; y: number; origin: Point; path: BranchPath }>()
  return (scene: Pose[], displayed = scene) => {
    const nodes = new Map(scene.map(n => [n.id, n])), groups = new Map<string, Pose[]>()
    for (const n of scene) if (n.parent) { const list = groups.get(n.parent) ?? []; list.push(n); groups.set(n.parent, list) }
    for (const [id, rec] of saved) {
      const n = nodes.get(id), orig = nodes.get(rec.parent)
      if (!n || rec.parent !== n.parent || rec.x !== n.x || rec.y !== n.y || orig?.x !== rec.origin.x || orig.y !== rec.origin.y) saved.delete(id)
    }
    const paths = [], anchors = displayed === scene ? nodes : new Map(displayed.map(n => [n.id, n]))
    for (const [parent, group] of groups) {
      const origin = nodes.get(parent); if (!origin) continue
      const start = origin.depth ? origin : origin.y < 0 ? { x: origin.x - 20, y: origin.y } : { x: origin.x + 18, y: origin.y + 4 }
      const anchor = anchors.get(parent)!, dx = anchor.x - origin.x, dy = anchor.y - origin.y
      const project = (line: Line): Line => !dx && !dy ? line : t => { const p = line(t), w = 1 - ease((p.x - start.x) / 140); return { x: p.x + dx * w, y: p.y + dy * w } }
      const main = group.reduce((a, b) => a.x > b.x ? a : b), length = main.x - start.x
      if (length <= 0) continue
      for (const node of [main, ...group.filter(n => n !== main)]) {
        let path = saved.get(node.id)?.path
        if (!path) {
          const obstacles: Obstacle[] = fixed.map(line => { const tip = line(1); return { line, side: (start.x > tip.x ? start.y >= tip.y : origin.y >= 0) ? 1 : -1, growth: 1, fixed: true } })
          for (const [id, other] of saved) {
            if (other.parent === parent || id === parent) continue
            const n = nodes.get(id)!, side = node.y >= n.y ? 1 : -1, grown = clamp((n.growth - other.path.at) / (1 - other.path.at))
            obstacles.push({ line: other.path.line, side, growth: grown })
            if (other.path.fork) obstacles.push({ line: other.path.fork.line, side, growth: clamp((grown - other.path.fork.at) / (1 - other.path.fork.at)) })
          }
          const seed = grain(node.id), side = node.y > main.y ? 1 : -1
          const at = node === main ? 0 : clamp(Math.min((node.x - start.x - 108) / length, side < 0 ? .14 : .38))
          const p = node === main ? start : saved.get(main.id)!.path.line(at), slope = (node.y - p.y) / Math.max(1, node.x - p.x)
          const tilt = node === main ? (saved.get(parent)?.path.end ?? slope) * .62 + slope * .48 - .24 : slope * .74 + side * .54
          const end = node === main ? slope * .45 + (seed % 2 ? -.28 : .19) : slope * .36 + side * .14
          const line = steer(branchLine(p, node, seed, tilt, end), obstacles, node === main)
          path = { line, at, end, peak: node !== main ? .42 : group.length === 1 ? .43 : .34 }
          if (group.length === 1 || (node !== main && seed % 3 === 1)) {
            const solo = group.length === 1, forkAt = solo ? .56 : .52, forkSeed = seed + (solo ? 53 : 1), riseY = solo ? -61 : side * 23
            for (const factor of [1, .58, -.58, -1]) {
              const br = twig(line, forkAt, solo ? 46 : 38, riseY * factor, forkSeed)
              const clear = obstacles.every(({ line: other }) => {
                const from = other(0).x, to = other(1).x
                if (to < br(0).x - 12 || from > br(1).x + 12 || to <= from) return true
                for (let j = 0; j <= 12; j++) { const bp = br(j / 12), q = other(clamp((bp.x - from) / (to - from))); if (Math.hypot(bp.x - q.x, bp.y - q.y) < 16) return false }
                return true
              })
              if (clear) { path.fork = { line: br, at: forkAt, seed: forkSeed }; break }
            }
          }
          saved.set(node.id, { parent, x: node.x, y: node.y, origin, path })
        }
        const growth = clamp((Math.min(node.growth, main.growth) - path.at) / (1 - path.at))
        paths.push({ ...path, line: project(path.line), fork: path.fork && { ...path.fork, line: project(path.fork.line) }, node, growth, main: node === main })
      }
    }
    return paths
  }
}

export function paintTree(ctx: CanvasRenderingContext2D, scene: Pose[], dark: boolean,
  effect: (id: string) => BranchEffect, place: (node: Pose, x: number, y: number, amount: number) => void,
  sideBud?: (id: string, p: Point) => void, wind?: (x: number, y: number) => number, paths = createTreeRoutes()(scene)) {
  const roots = scene.filter(n => !n.parent), nodes = new Map(scene.map(n => [n.id, n])), tr = ctx.getTransform()
  const left = -tr.e / tr.a - 52, right = left + ctx.canvas.width / tr.a + 104
  let state = effect(''), colors = palette(state.climate, dark), activeId = ''
  const use = (id: string) => { activeId = id; state = effect(id); colors = palette(state.climate, dark); ctx.globalAlpha = state.emphasis }
  const dot = (x: number, y: number, color: string, size = 1.91) => { ctx.fillStyle = color; ctx.fillRect(x, y, size, size) }

  function dust(line: Line, seed: number, growth: number, base: number, tip: number, cover: number, peak = .37) {
    const a = line(0), b = line(1)
    if (growth <= 0 || line(growth).x < left || a.x > right) return
    const steps = Math.ceil(Math.hypot(b.x - a.x, b.y - a.y) / pitch); if (!steps) return
    const { climate: c, swing } = state, coverScale = cover * (.09 + .56 * c.moss + .35 * c.leaf + .74 * c.snow) * 2.65 / pitch
    const progress = nodes.get(activeId)?.growth ?? growth, phase = seed % 23
    for (let i = 0; i <= steps * growth; i++) {
      const t = i / steps, p = line(t); if (p.x < left || p.x > right) continue
      const next = line(Math.min(1, t + 1 / steps)), angle = Math.atan2(next.y - p.y, next.x - p.x), nx = Math.sin(angle), ny = -Math.cos(angle)
      const random = randomSource(seed + Math.imul(i, 2654435761)), fade = clamp((growth - t) * steps / 5 + growth ** 10)
      const width = mix(base, tip, 1 - (1 - t) ** 1.26) * (.89 + .18 * random()), x = Math.round(p.x / pitch), y = Math.round(p.y / pitch)
      const radius = width / (2 * pitch), head = (1 - fade) * (random() - .5) * 9
      for (let j = -Math.ceil(radius); j <= Math.ceil(radius); j++) {
        if (Math.abs(j) > radius + random() * .64) continue
        const dist = Math.abs(j) / (radius + .01), check = (x + y + j) & 1
        if (random() < (j === 0 ? Math.max(.006, .32 - width * .17) : check ? .03 : .18 + dist * .23)) continue
        const ink = clamp(.39 + j / (radius + 1) * .41 + (random() - .5) * .76 + (check ? -.18 : .14))
        dot((x + Math.round(nx * j)) * pitch, (y + Math.round(ny * j)) * pitch + head, colors.wood[Math.round(ink * 3)])
      }
      if (!cover) continue
      const d = i * pitch, ridgeV = Math.sin(d * .058 + phase) * .19 + Math.sin(d * .151 + seed % 7) * .11 + Math.cos(d * .29 + phase) * .07
      const span = base > 10 ? .32 : .12 + seed % 11 * .013, carpet = Math.exp(-(((t - peak) / span) ** 4))
      const second = steps * pitch < 160 ? 0 : Math.exp(-(((t - (.66 + seed % 7 * .04)) / .098) ** 2)), taper = ease(Math.min(i, steps - i) * pitch / 22)
      const patch = mix(base > 10 && (i < steps / 2 || tip > 10) ? .38 : 0, Math.max(0, carpet * (.88 + ridgeV) + second * (.43 + ridgeV) + ridgeV * .43), taper)
      const tuft = patch * coverScale * ease((growth - t) * steps / 15 + growth ** 16) * ease((progress - .51 - t * .22) / .27) * (.84 + random() * .29)
      if (tuft < .36) continue
      const breeze = swing * 7 * (.35 + .65 * Math.exp(-(((t - peak) * 4) ** 2))), centerY = p.y - (radius + tuft) * pitch * .6
      if (i % 3 === 0) sideBud?.(activeId, { x: p.x, y: centerY })
      const bend = (wind?.(p.x, centerY) ?? 0) * (.45 + .55 * clamp(tuft / 7))
      for (let j = 0; j < tuft; j++) {
        const edge = j / (tuft + .01), check = (x + y - j) & 1
        if (random() < (check ? .025 : .09 + edge * .32)) continue
        const h = Math.floor(radius * .45) + j, bright = clamp(.16 + edge * .52 + (check ? .24 : -.2) + random() * .37 - .15)
        const accent = random() < .16, note = random(), lean = bend * (.16 + .84 * edge ** 1.5)
        const accColor = note < .08 * c.fruit ? '#f0b322' : note < .2 * c.bloom ? '#f9d6bd' : colors.fleck
        dot((x + Math.round(nx * h * .52)) * pitch + breeze * edge + lean, (y - Math.round(h * (.64 - .36 * ny))) * pitch - breeze * (.3 + edge) - Math.abs(lean) * (.45 + edge * .29), accent ? accColor : colors.green[Math.round(bright * 3)])
      }
      if (tuft > 1.2 && random() < .21) dot(x * pitch + breeze + bend, y * pitch - (radius * .5 + tuft + random() * 2) * pitch - breeze - Math.abs(bend) * .75, colors.green[2], 1.64)
    }
  }
  function patchAt(n: Pose, line: Line, at: number, growth: number) {
    const p = line(at), amount = ease((growth - at) * 5) * ease((n.growth - .58) / .34), oy = p.y - 6
    place(n, p.x, oy, amount)
    const { shed, climate: c, emphasis } = state
    if (shed <= 0 || shed >= 1 || amount < .5) return
    const random = randomSource(grain(n.id))
    ctx.globalAlpha = emphasis * (1 - ease((shed - .55) / .45))
    for (let i = 0; i < 12; i++) {
      const t = clamp(shed * 1.25 - random() * .24), drift = (random() - .5) * (18 + 54 * t) + Math.sin(t * 6 + i) * 11 * t
      dot(p.x + drift, oy + t * t * (28 + 44 * random()) - Math.sin(t * Math.PI) * (c.snow ? 17 : 8), colors.green[i % 4], 1.6 + random() * 1.2)
    }
    ctx.globalAlpha = emphasis
  }
  const fork = (line: Line, at: number, growth: number, seed: number) => dust(line, seed, clamp((growth - at) / (1 - at)), 2.1, .48, seed % 2 ? .84 : 0, .68)
  const initial = Math.max(0, ...roots.map(n => n.growth))
  const t1 = clamp(initial * 3), t2 = clamp((initial - .29) * 3), t3 = clamp((initial - .56) * 4), t4 = clamp((initial - .72) / .28), drop = clamp((t4 - .48) / .52)
  if (roots[0]) use(roots[0].id)
  dust(branchLine({ x: -980, y: 97 }, { x: -172, y: 51 }, 151, -.04, -.48), 151, t1, 17, 14, 8)
  dust(first, 271, t1, 15, 13, 11.4, .61); dust(middle, 366, t2, 13, 6, 10.2, .13); fork(lowTwig, .24, t2, 821)
  if (roots[0]) patchAt(roots[0], middle, .13, t2)
  const lower = roots.find(n => n.y >= 0), endNode = roots.find(n => n.x > 500)
  if (lower) use(lower.id)
  dust(rise, 144, t3, 6, 3.5, 4.4, .30); fork(highTwig, .22, t3, 432)
  if (lower) patchAt(lower, rise, .30, t3)
  if (endNode) use(endNode.id)
  dust(tail, 99, t4, 3.5, 1.4, 5.7, .3); fork(shortTwig, .19, t4, 221); fork(tipTwig, .68, t4, 444)
  dust(pendant, 246, drop, 2.8, 1.1, 1.5, .74); fork(hangingTwig, .73, drop, 301)
  if (endNode) patchAt(endNode, tail, .3, t4)
  for (const { node, line, growth, peak, main, fork: extra } of paths) {
    use(node.id)
    dust(line, grain(node.id), growth, main ? 7 : 3.5, node.kind === 'branch' ? (main ? 2.6 : 2.35) : (main ? 1.15 : .8), main ? 6 : 2.7, peak)
    if (extra) fork(extra.line, extra.at, growth, extra.seed)
    patchAt(node, line, peak, growth)
  }
  ctx.globalAlpha = 1
}
