export interface Point { x: number; y: number }
export interface MenuRect { left: number; top: number; right: number; bottom: number }
export const SUBMENU_OPEN_DELAY_MS = 120, SUBMENU_CLOSE_DELAY_MS = 280
const cross = (o: Point, a: Point, b: Point) => (a.x - o.x) * (b.y - o.y) - (a.y - o.y) * (b.x - o.x)

export function isPointInTriangle(p: Point, a: Point, b: Point, c: Point): boolean {
  const d1 = cross(p, a, b), d2 = cross(p, b, c), d3 = cross(p, c, a)
  return !((d1 < 0 || d2 < 0 || d3 < 0) && (d1 > 0 || d2 > 0 || d3 > 0))
}
export const isPointInRect = (p: Point, r: MenuRect) => p.x >= r.left && p.x <= r.right && p.y >= r.top && p.y <= r.bottom
export function isMovingTowardSubmenu(cursor: Point, anchor: Point | null, rect: MenuRect, side: 'right' | 'left', tol = 8): boolean {
  if (isPointInRect(cursor, rect)) return true
  if (!anchor) return false
  const x = side === 'right' ? rect.left : rect.right
  return isPointInTriangle(cursor, anchor, { x, y: rect.top - tol }, { x, y: rect.bottom + tol })
}
export function computeSubmenuPosition(trigger: MenuRect, size: { width: number; height: number }, vp: { width: number; height: number }, gap = 4): { left: number; top: number; side: 'right' | 'left' } {
  const m = 8, fitsRight = trigger.right + gap + size.width <= vp.width - m, fitsLeft = trigger.left - gap - size.width >= m
  const side: 'right' | 'left' = fitsRight || !fitsLeft ? 'right' : 'left'
  const rawLeft = side === 'right' ? trigger.right + gap : trigger.left - gap - size.width
  return { left: Math.max(m, Math.min(rawLeft, vp.width - size.width - m)), top: Math.max(m, Math.min(trigger.top - 4, vp.height - size.height - m)), side }
}
