// 次级抽屉目录树纯逻辑（零运行时依赖，供 node --test 直接导入与组件复用）。
import type { TreeNodeDTO } from '../types/ipc'

/** 目录第 1、2 级沿用 20px 缩进，第 3 级起采用紧凑 12px 缩进避免深目录标签被压空。 */
export function drawerIndentPx(level: number): number {
  return level <= 2 ? 20 : 12
}

/** 当前节点（depth 为目录层级，挂载下首级为 1）展开子目录时，其子目录容器是否启用紧凑缩进。 */
export function treeNodeExpandedStyle(depth: number, isExpanded: boolean): boolean {
  return isExpanded && depth >= 2
}

/** 计算相对目录路径的全部祖先目录路径（不含自身，浅层在前）。 */
export function ancestorPathsOf(subPath: string): string[] {
  const parts = subPath.split('/').map(p => p.trim()).filter(Boolean)
  const out: string[] = []
  for (let i = 1; i < parts.length; i++) out.push(parts.slice(0, i).join('/'))
  return out
}

/** 将任意后端/IPC 返回的树数据安全归一化为 children 恒为数组的 TreeNodeDTO 树（兼容 null/缺失 children）。 */
export function normalizeTreeNodes(input: unknown): TreeNodeDTO[] {
  if (!Array.isArray(input)) return []
  const out: TreeNodeDTO[] = []
  for (const raw of input) {
    if (!raw || typeof raw !== 'object') continue
    const r = raw as Record<string, unknown>
    const path = String(r.path ?? '')
    if (!path) continue
    const name = String(r.name ?? path.split('/').pop() ?? path)
    const depth = Number.isFinite(Number(r.depth)) && Number(r.depth) > 0 ? Number(r.depth) : path.split('/').length
    const fileCount = Math.max(0, Number(r.fileCount) || 0)
    const totalCount = Math.max(fileCount, Number(r.totalCount) || 0)
    out.push({ path, name, depth, fileCount, totalCount, children: normalizeTreeNodes(r.children) })
  }
  return out
}

/** 按完整相对路径查找目录节点。 */
export function findTreeNodeByPath(nodes: TreeNodeDTO[], targetPath: string): TreeNodeDTO | null {
  if (!targetPath) return null
  for (const node of nodes) {
    if (node.path === targetPath) return node
    const hit = findTreeNodeByPath(node.children, targetPath)
    if (hit) return hit
  }
  return null
}
