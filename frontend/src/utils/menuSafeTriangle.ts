// 桌面端多级菜单安全三角区与延时常量（零 DOM 依赖，供 ContextMenu 与 node:test 复用）。

export interface Point {
  x: number
  y: number
}

export interface MenuRect {
  left: number
  top: number
  right: number
  bottom: number
}

/** 鼠标停留在父菜单项后打开子菜单的延时（ms）。 */
export const SUBMENU_OPEN_DELAY_MS = 120
/** 鼠标离开父项或子菜单后的关闭宽限延时（ms）。 */
export const SUBMENU_CLOSE_DELAY_MS = 280

function cross(o: Point, a: Point, b: Point): number {
  return (a.x - o.x) * (b.y - o.y) - (a.y - o.y) * (b.x - o.x)
}

/** 判断点 p 是否位于三角形 (a, b, c) 内（含边界，兼容顺/逆时针顶点顺序）。 */
export function isPointInTriangle(p: Point, a: Point, b: Point, c: Point): boolean {
  const d1 = cross(p, a, b)
  const d2 = cross(p, b, c)
  const d3 = cross(p, c, a)
  const hasNeg = d1 < 0 || d2 < 0 || d3 < 0
  const hasPos = d1 > 0 || d2 > 0 || d3 > 0
  return !(hasNeg && hasPos)
}

export function isPointInRect(p: Point, rect: MenuRect): boolean {
  return p.x >= rect.left && p.x <= rect.right && p.y >= rect.top && p.y <= rect.bottom
}

/**
 * 安全三角区判定：
 * 以离开起点 anchor（通常为上一次鼠标坐标）和子菜单靠近父菜单一侧的上下两个端点连成三角形。
 * 当当前鼠标位于该三角形或子菜单矩形内时，认为用户正在斜向移往子菜单，暂缓关闭或切换。
 */
export function isMovingTowardSubmenu(
  cursor: Point,
  anchor: Point | null,
  submenuRect: MenuRect,
  side: 'right' | 'left',
  tolerancePx = 8,
): boolean {
  if (isPointInRect(cursor, submenuRect)) return true
  if (!anchor) return false
  const edgeX = side === 'right' ? submenuRect.left : submenuRect.right
  const topCorner: Point = { x: edgeX, y: submenuRect.top - tolerancePx }
  const bottomCorner: Point = { x: edgeX, y: submenuRect.bottom + tolerancePx }
  return isPointInTriangle(cursor, anchor, topCorner, bottomCorner)
}

/** 计算侧滑二级菜单坐标：优先在右侧展开，空间不足时自动翻转至左侧，并按 8px 视口边距钳制。 */
export function computeSubmenuPosition(
  triggerRect: MenuRect,
  submenuSize: { width: number; height: number },
  viewport: { width: number; height: number },
  gap = 4,
): { left: number; top: number; side: 'right' | 'left' } {
  const margin = 8
  const fitsRight = triggerRect.right + gap + submenuSize.width <= viewport.width - margin
  const fitsLeft = triggerRect.left - gap - submenuSize.width >= margin
  const side: 'right' | 'left' = fitsRight || !fitsLeft ? 'right' : 'left'
  const rawLeft = side === 'right'
    ? triggerRect.right + gap
    : triggerRect.left - gap - submenuSize.width
  const left = Math.max(margin, Math.min(rawLeft, viewport.width - submenuSize.width - margin))
  const top = Math.max(margin, Math.min(triggerRect.top - 4, viewport.height - submenuSize.height - margin))
  return { left, top, side }
}
