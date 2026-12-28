const TAU = Math.PI * 2
const clamp = (v: number, a = 0, b = 1) => (v < a ? a : v > b ? b : v)
const f = (v: number) => +v.toFixed(3)

export interface MotionPose { x?: number; y?: number; r?: number; s?: number; sx?: number; sy?: number; gx?: number; gy?: number; a?: number; w?: number; o?: readonly [number, number] }
export interface MotionSpec {
  t: string; on?: 'all' | readonly (string | readonly string[])[]; by?: boolean; stagger?: number; o?: readonly [number, number]; oBadge?: boolean; ms?: number; delay?: number
  amp?: number; dir?: 'up' | 'down'; deg?: number; hz?: number; z?: number; turns?: number; R?: number; dip?: number; mode?: 'cumulative' | 'iterative'; step?: number
  ghost?: boolean; axis?: 'x' | 'y'; at?: readonly number[]; edge?: readonly [number, number]
  x?: number | readonly number[]; y?: number | readonly number[]; r?: number | readonly number[]; s?: number | readonly number[]
  sx?: number | readonly number[]; sy?: number | readonly number[]; gx?: number | readonly number[]; gy?: number | readonly number[]; a?: number | readonly number[]
  fill?: Partial<MotionSpec>
}
export interface MotionHandle { play(): void; hover(on: boolean): void; stop(): void; at(t: number): void; readonly length: number; readonly loops: boolean }
interface EffectDef { loop?: boolean; len: (p: MotionSpec, n: number) => number; pose: (p: MotionSpec, t: number, i: number, n: number) => MotionPose }

function impulse(t: number, hz = 1.8, z = 0.42): number {
  if (t <= 0) return 0
  const w = TAU * hz, wd = w * Math.sqrt(Math.max(1e-6, 1 - z * z)), tp = Math.atan(wd / (z * w)) / wd
  return (Math.exp(-z * w * t) * Math.sin(wd * t)) / (Math.exp(-z * w * tp) * Math.sin(wd * tp))
}
function settle(t: number, hz = 2.2, z = 0.55): number {
  if (t <= 0) return 1
  const w = TAU * hz, wd = w * Math.sqrt(Math.max(1e-6, 1 - z * z))
  return Math.exp(-z * w * t) * (Math.cos(wd * t) + ((z * w) / wd) * Math.sin(wd * t))
}
const easeOut = (u: number) => 1 - Math.pow(1 - clamp(u), 3)
const inOut = (u: number) => { const c = clamp(u); return c < 0.5 ? 2 * c * c : 1 - Math.pow(-2 * c + 2, 2) / 2 }
const ARGS: Record<string, number> = { m: 2, l: 2, h: 1, v: 1, c: 6, s: 4, q: 4, t: 2, a: 7, z: 0 }

function scalePath(d: string, kx = 1, ky = 1, ox = 12, oy = 12): string {
  const tok = d.match(/[a-z]|-?(?:\d+\.?\d*|\.\d+)(?:e[-+]?\d+)?/gi) || [], out: string[] = []
  let cmd = '', i = 0
  const sx = (v: number, rel: boolean) => f(rel ? v * kx : ox + (v - ox) * kx), sy = (v: number, rel: boolean) => f(rel ? v * ky : oy + (v - oy) * ky)
  while (i < tok.length) {
    if (/[a-z]/i.test(tok[i])) { cmd = tok[i++]; out.push(cmd); if (cmd.toLowerCase() === 'z') continue }
    const c = cmd.toLowerCase(), rel = cmd !== cmd.toUpperCase(), n = ARGS[c]; if (!n) break
    const a = tok.slice(i, i + n).map(Number); i += n
    if (c === 'h') out.push(String(sx(a[0], rel)))
    else if (c === 'v') out.push(String(sy(a[0], rel)))
    else if (c === 'a') { const flip = kx * ky < 0 ? 1 - a[4] : a[4]; out.push(String(f(a[0] * Math.abs(kx))), String(f(a[1] * Math.abs(ky))), String(a[2]), String(a[3]), String(flip), String(sx(a[5], rel)), String(sy(a[6], rel))) }
    else { for (let j = 0; j < n; j += 2) out.push(String(sx(a[j], rel)), String(sy(a[j + 1], rel))); if (c === 'm') cmd = rel ? 'l' : 'L' }
  }
  return out.join(' ')
}

const REST: Record<string, number> = { x: 0, y: 0, r: 0, s: 1, sx: 1, sy: 1, gx: 1, gy: 1, a: 1, w: 1 }
const KEY_PROPS = ['x', 'y', 'r', 's', 'sx', 'sy', 'gx', 'gy', 'a'] as const
const SEG = 150, HOME = 0.42

const EFFECTS: Record<string, EffectDef> = {
  bounce: {
    len: (p, n) => 720 + (p.by ? (n - 1) * (p.stagger ?? 90) : 0),
    pose(p, t, i) {
      const u = (t - (p.by ? i * (p.stagger ?? 90) : 0)) / 1000, amp = p.amp ?? 1.6
      const lift = impulse(u - 0.07, 1.9, 0.45), pre = u > 0 && u < 0.07 ? Math.sin((Math.PI * u) / 0.07) : 0, land = impulse(u - 0.07, 3.8, 0.5)
      return { y: p.dir === 'down' ? amp * lift : -amp * Math.max(lift, -0.35), sy: 1 - 0.07 * pre + 0.03 * Math.max(land, -0.6), sx: 1 + 0.04 * pre }
    },
  },
  beat: {
    len: () => 760,
    pose(p, t) {
      const b = (c: number) => { const u = (t - c) / 200; return u > 0 && u < 1 ? Math.sin(Math.PI * u) ** 2 : 0 }
      const amp = p.amp ?? 0.12
      return { s: 1 + amp * b(0) + amp * 0.7 * b(240) + 0.015 * Math.max(0, impulse((t - 420) / 1000, 3, 0.5)) }
    },
  },
  wiggle: {
    len: (p) => 1000 + (p.delay ?? 0),
    pose(p, t) { const u = (t - (p.delay ?? 0)) / 1000; return u <= 0 ? {} : { r: (p.deg ?? 10) * Math.exp(-u * 3.6) * clamp(u / 0.05) * Math.sin(TAU * (p.hz ?? 3) * u) } },
  },
  shake: {
    len: (p) => p.ms ?? 520,
    pose(p, t) { const u = t / (p.ms ?? 520); return { x: Number(p.x ?? 0.7) * Math.sin(TAU * 7 * u) * Math.sin(Math.PI * clamp(u)) } },
  },
  rotate: {
    len: (p) => (Math.abs(p.deg ?? 360) >= 180 ? 1050 : 820),
    pose(p, t) {
      const deg = p.deg ?? 360, big = Math.abs(deg) >= 180, L = big ? 1050 : 820
      const out: MotionPose = { r: deg * (1 - settle(t / 1000, big ? 1.25 : 1.9, big ? 0.62 : 0.5)) }
      if (p.dip) out.s = 1 - p.dip * clamp(t / 50) * clamp((L - t) / 260)
      return out
    },
  },
  orbit: {
    len: (p) => 700 * (p.turns ?? 1),
    pose(p, t) { const turns = p.turns ?? 1, q = TAU * turns * inOut(t / (700 * turns)), R = p.R ?? 0.9; return { x: R * Math.sin(q), y: R * (Math.cos(q) - 1) * 0.9 } },
  },
  draw: {
    len: (p, n) => 380 + (n - 1) * (p.stagger ?? 150) + 40,
    pose: (p, t, i) => ({ w: easeOut((t - i * (p.stagger ?? 150)) / 380) }),
  },
  variable: {
    loop: true, len: (p, n) => 120 + n * (p.step ?? 160) + 460,
    pose(p, t, i, n) {
      const step = p.step ?? 160, P = 120 + n * step + 460, q = t % P, DIM = 0.25, fade = (v: number) => clamp(v / 120)
      if (q < 120) return { a: 1 - (1 - DIM) * fade(q) }
      const on = q - 120 - i * step
      if (p.mode !== 'iterative') return { a: on < 0 ? DIM : DIM + (1 - DIM) * fade(on) }
      const lit = on < 0 ? 0 : on < step * 1.5 ? fade(on) : 1 - fade(on - step * 1.5)
      return { a: DIM + (1 - DIM) * Math.max(lit, q > P - 140 ? fade(q - (P - 140)) : 0) }
    },
  },
  keys: {
    len(p) {
      if (p.ms) return p.ms + HOME * 1000
      let k = 1; for (const key of KEY_PROPS) { const v = p[key]; if (Array.isArray(v) && v.length > k) k = v.length }
      return 190 + (k - 1) * SEG + HOME * 1000 + (p.by ? 70 : 0)
    },
    pose(p, t, i) {
      let k = 1; for (const key of KEY_PROPS) { const v = p[key]; if (Array.isArray(v) && v.length > k) k = v.length }
      const localT = t - (p.by ? i * (p.stagger ?? 70) : 0), go = p.ms ?? (190 + (k - 1) * SEG), out: Record<string, number> = {}
      for (const key of KEY_PROPS) {
        const raw = p[key]; if (raw == null) continue
        const v = Array.isArray(raw) ? raw : [Number(raw)], rest = REST[key], home = key === 'a' && p.ghost ? 0 : rest, last = v[v.length - 1]
        if (localT <= 0) { out[key] = home; continue }
        if (localT < go) {
          const pts = [home, ...v], seg = go / v.length, way = (q: number) => Math.sign(pts[q + 1] - pts[q])
          let a = Math.min(v.length - 1, Math.floor(localT / seg)), b = a + 1; const d = way(a)
          if (d) { while (a > 0 && way(a - 1) === d) a--; while (b < v.length && way(b) === d) b++ }
          const u = (localT - a * seg) / ((b - a) * seg)
          out[key] = pts[a] + (pts[b] - pts[a]) * (a === 0 ? easeOut(u) : inOut(u))
        } else out[key] = key === 'a' ? last + (home - last) * easeOut((localT - go) / (HOME * 600)) : rest + (last - rest) * settle((localT - go) / 1000)
      }
      return out as MotionPose
    },
  },
  turn: {
    loop: true, len: (p) => p.ms ?? 1100,
    pose(p, t, i) {
      const L = p.ms ?? 1100, rad = Math.PI / 180, at = p.at?.[i] ?? 0, q = at + (p.step ?? 30) * ((t % L) / L)
      const [e0, e1] = p.edge ?? [70, 90], off = Math.abs(((q + 540) % 360) - 180)
      return { gx: Math.sin(q * rad) / (Math.sin(at * rad) || 1), a: 1 - clamp((off - e0) / (e1 - e0)) }
    },
  },
  leaf: {
    len: (p, n) => (p.ms ?? 560) + (n - 1) * (p.stagger ?? 200),
    pose(p, t, i) { const u = (t - i * (p.stagger ?? 200)) / (p.ms ?? 560); return u <= 0 || u >= 1 ? { a: 0 } : { [p.axis === 'y' ? 'gy' : 'gx']: Math.cos(Math.PI * inOut(u)), a: 1 } },
  },
}

const mergePose = (a: MotionPose, b: MotionPose): MotionPose => ({
  x: (a.x ?? 0) + (b.x ?? 0), y: (a.y ?? 0) + (b.y ?? 0), r: (a.r ?? 0) + (b.r ?? 0),
  s: (a.s ?? 1) * (b.s ?? 1), sx: (a.sx ?? 1) * (b.sx ?? 1), sy: (a.sy ?? 1) * (b.sy ?? 1),
  a: a.a == null ? b.a : b.a == null ? a.a : a.a * b.a, w: a.w == null ? b.w : b.w == null ? a.w : Math.min(a.w, b.w),
  gx: a.gx == null ? b.gx : b.gx == null ? a.gx : a.gx * b.gx, gy: a.gy == null ? b.gy : b.gy == null ? a.gy : a.gy * b.gy, o: b.o ?? a.o,
})

function transform(p: MotionPose, fit: readonly [number, number, number] | null): string {
  const [k, dx, dy] = fit || [1, 0, 0], o = p.o || [12, 12], ox = fit ? f(o[0] * k + dx) : o[0], oy = fit ? f(o[1] * k + dy) : o[1], s = p.s ?? 1
  return 'translate(' + f((p.x ?? 0) * k + ox) + ' ' + f((p.y ?? 0) * k + oy) + ') rotate(' + f(p.r ?? 0) + ') scale(' + f(s * (p.sx ?? 1)) + ' ' + f(s * (p.sy ?? 1)) + ') translate(' + (-ox) + ' ' + (-oy) + ')'
}

function groups(spec: MotionSpec): string[][] {
  if (spec.on === 'all' || !spec.on) return [['all']]
  const list = spec.on.map((g) => (Array.isArray(g) ? [...g] : [g]))
  return spec.by || spec.t === 'draw' || spec.t === 'variable' || spec.t === 'turn' || spec.t === 'leaf' ? list : [list.flat()]
}

function isMotionDisabled(): boolean {
  try {
    if (typeof document !== 'undefined' && document.documentElement?.dataset?.motionPaused === 'true') return true
    if (typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches) return true
  } catch {}
  return false
}

export function attach(svg: SVGSVGElement, fx: MotionSpec | readonly MotionSpec[] | null | undefined): MotionHandle {
  const list: MotionSpec[] = fx ? (Array.isArray(fx) ? [...fx] : [fx as MotionSpec]) : []
  const raf = globalThis.requestAnimationFrame?.bind(globalThis) ?? ((fn: FrameRequestCallback) => window.setTimeout(() => fn(performance.now()), 16))
  const caf = globalThis.cancelAnimationFrame?.bind(globalThis) ?? ((id: number) => window.clearTimeout(id))
  const fill = svg.getAttribute('data-variant') === 'fill'
  const find = (name: string) => [...svg.querySelectorAll('[data-l="' + name + '"]')] as Element[]
  const pathsOf = (el: Element): Element[] => (el.tagName === 'path' ? [el] : [...el.querySelectorAll('path')])
  const pathCenter = (el: Element): [number, number] => {
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity
    const add = (px: number, py: number) => { if (px < x0) x0 = px; if (px > x1) x1 = px; if (py < y0) y0 = py; if (py > y1) y1 = py }
    for (const p of pathsOf(el)) {
      const tok = (p.getAttribute('d') || '').match(/[a-z]|-?(?:\d+\.?\d*|\.\d+)(?:e[-+]?\d+)?/gi) || []
      let cmd = '', i = 0, x = 0, y = 0, sx = 0, sy = 0
      while (i < tok.length) {
        if (/[a-z]/i.test(tok[i])) { cmd = tok[i++]; if (cmd.toLowerCase() === 'z') { x = sx; y = sy; continue } }
        const c = cmd.toLowerCase(), rel = cmd !== cmd.toUpperCase(), n = ARGS[c]; if (!n) break
        const a = tok.slice(i, i + n).map(Number); i += n
        if (c === 'h') { x = rel ? x + a[0] : a[0]; add(x, y) }
        else if (c === 'v') { y = rel ? y + a[0] : a[0]; add(x, y) }
        else if (c === 'a') { x = rel ? x + a[5] : a[5]; y = rel ? y + a[6] : a[6]; add(x, y) }
        else { for (let j = 0; j < n; j += 2) { const px = rel ? x + a[j] : a[j], py = rel ? y + a[j + 1] : a[j + 1]; add(px, py); if (j === n - 2) { x = px; y = py } } if (c === 'm') { sx = x; sy = y; cmd = rel ? 'l' : 'L' } }
      }
    }
    return x0 <= x1 ? [f((x0 + x1) / 2), f((y0 + y1) / 2)] : [12, 12]
  }
  const centre = (name: string): [number, number] => {
    const all = find(name), el = all.find((e) => !e.closest('mask'))
    if (el && 'getBBox' in el) { try { const b = (el as SVGGraphicsElement).getBBox(); if (b.width || b.height) return [b.x + b.width / 2, b.y + b.height / 2] } catch {} }
    const target = el || all.find((e) => e.closest('mask'))
    return target ? pathCenter(target) : [12, 12]
  }
  const fits = new Map<Element, readonly [number, number, number] | null>()
  const fitOf = (el: Element): readonly [number, number, number] | null => {
    if (!fits.has(el)) { const v = (el.getAttribute('data-fit') || '').split(' ').map(Number); fits.set(el, v.length === 3 && v.every(Number.isFinite) ? [v[0], v[1], v[2]] : null) }
    return fits.get(el) ?? null
  }
  const parts = list.map((given) => {
    const spec = fill && given.fill ? { ...given, ...given.fill } : given, gs = groups(spec), E = EFFECTS[spec.t]
    if (!E) throw new Error('Unknown icon effect: ' + spec.t)
    let o = spec.o
    if (spec.oBadge) { const c = centre(gs[0][0]), el = find(gs[0][0])[0], [k, dx, dy] = (el && fitOf(el)) || [1, 0, 0]; o = [(c[0] - dx) / k, (c[1] - dy) / k] }
    return { spec, gs, E, len: E.len(spec, gs.length), o }
  })
  const names = [...new Set(parts.flatMap((p) => p.gs.flat()))]
  const nodes: Record<string, Element[]> = Object.fromEntries(names.map((n) => [n, find(n)]))
  const ghost: Record<string, boolean> = Object.fromEntries(names.map((n) => [n, nodes[n].some((e) => e.getAttribute('opacity') === '0')]))
  const loops = parts.some((p) => p.E.loop), span = parts.length ? Math.max(...parts.map((p) => p.len)) : 0, rest = new Map<Element, string>()
  function paint(t: number, done: boolean) {
    const pose: Record<string, MotionPose> = {}
    for (const p of parts) p.gs.forEach((grp, i) => {
      let q: MotionPose = done ? {} : p.E.pose(p.spec, t, i, p.gs.length) || {}
      if (q.w != null && fill) q = { a: q.w, s: 0.7 + 0.3 * q.w }
      for (const n of grp) pose[n] = mergePose(pose[n] || {}, { ...q, o: p.o })
    })
    const bend = new Map<Element, { k: number; gx: number; gy: number; o: readonly [number, number] }>()
    for (const n of names) {
      const q = pose[n] || {}, gx = q.gx ?? 1, gy = q.gy ?? 1, isBent = Math.abs(gx - 1) > 1e-4 || Math.abs(gy - 1) > 1e-4
      for (const el of nodes[n]) {
        const fit = fitOf(el); el.setAttribute('transform', transform(q, fit))
        if (q.a != null || ghost[n]) el.setAttribute('opacity', String(f(clamp(q.a ?? 0)))); else el.removeAttribute('opacity')
        if (q.w != null && !fill) { el.setAttribute('stroke-dasharray', f(clamp(q.w)) + ' 2'); el.setAttribute('stroke-opacity', q.w < 0.01 ? '0' : '1') }
        else { el.removeAttribute('stroke-dasharray'); el.removeAttribute('stroke-opacity') }
        if (isBent) for (const p of pathsOf(el)) {
          let k = 0; for (let e: Element | null = p; e && e !== el; e = e.parentElement) k++
          const b = bend.get(p), [ox, oy] = q.o || [12, 12], at: readonly [number, number] = fit && !p.hasAttribute('transform') ? [ox * fit[0] + fit[1], oy * fit[0] + fit[2]] : [ox, oy]
          if (!b || k < b.k) bend.set(p, { k, gx, gy, o: at })
        }
      }
    }
    for (const [p, b] of bend) { if (!rest.has(p)) rest.set(p, p.getAttribute('d') || ''); const d = scalePath(rest.get(p) || '', b.gx, b.gy, b.o[0], b.o[1]); if (p.getAttribute('d') !== d) p.setAttribute('d', d) }
    for (const [p, d] of rest) if (!bend.has(p) && p.getAttribute('d') !== d) p.setAttribute('d', d)
  }
  let frame = 0, t0 = 0, running = false, hovered = false
  const stop = () => { caf(frame); frame = 0; running = false; paint(0, true) }
  const tick = (now: number) => {
    const t = now - t0
    if (loops ? (!hovered && t >= Math.ceil(Math.max(t, 1) / span) * span - 16) : t >= span) { stop(); return }
    paint(t, false); frame = raf(tick)
  }
  return {
    play() { if (isMotionDisabled() || !parts.length || (running && loops)) return; caf(frame); running = true; t0 = performance.now(); frame = raf(tick) },
    hover(on: boolean) { hovered = Boolean(on); if (hovered) this.play() },
    stop, at(t: number) { if (t >= span && !loops) paint(0, true); else paint(t, false) },
    get length() { return span }, get loops() { return loops },
  }
}
