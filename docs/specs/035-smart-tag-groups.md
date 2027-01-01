# 035 · 智能标签规则组（反膨胀方案）

**状态**：已在 `feat/035-smart-tag-groups` 实现，待合入 `main`（取代纯词抽屉版 `feat/tag-groups`）。

## 一、背景与要解决的问题

纯「标签组」（把标签词塞进一个折叠抽屉）等价于 `OR`，**无法严格约束资产归属**：例如建「AI 大头照」组并放入 `DeepSeek / 千问 / Claude / OpenAI` 后，只带 `#DeepSeek` 的风景图或截图也会混入。同时，扁平标签硬扛组合逻辑会引发 `M × N` 复合词膨胀（如 `#DeepSeek大头照`）。

本规格直接**复用并扩展现有 `SmartView`（已保存的搜索）**，把「规则组」做成真正可执行布尔组合的智能集合，**零 SQLite DDL / 零 V8 迁移**。

## 二、四层分工（防膨胀边界）

| 层级 | 负责内容 | 对应机制 |
|---|---|---|
| 物理位置 | 项目 / 工作区 | 文件夹（Mount） |
| 固有属性 | 竖版 / 9:16 / PDF / 颜色 / 时间 | 属性检索（033 已有） |
| 原子特征 | `大头照`、`DeepSeek`、`封面` | 扁平标签（只打单一概念） |
| 组合集合 | `AI 大头照 = 大头照 ∧ (DeepSeek ∨ 千问 ∨ Claude ∨ OpenAI)` | **智能标签规则组（升级版 `SmartView`）** |

## 三、数据契约（最小增量）

在现有 `SmartViewPreset`（`internal/ui/preferences.go`）、`SmartViewPresetDTO` / `SearchRequest`（`internal/facade/types.go`）、`SearchReq` / `SmartView`（`frontend/src/types/ipc.ts`）上仅新增两个可选字段：

```ts
tags?: string[]     // 必须全部包含（ALL / AND，保持兼容既有行为）
tagsAny?: string[]  // 包含任一（ANY / OR，可选）
tagsNot?: string[]  // 排除（NOT，可选）
```

- **过滤语义**（扩展 `internal/facade/search.go` `filterByTags` → `filterByTagRules`）：
  1. `tags` 中每个标签都必须存在于 `item.Tags`（空则不限）；
  2. `tagsAny` 非空时，`item.Tags` 至少命中其中一个；
  3. `tagsNot` 非空时，`item.Tags` 不得命中其中任何一个。
- **搜索缓存键**：必须纳入 `tagsAny` 与 `tagsNot`（排序去重），防止不同组合命中同一缓存。
- **兼容策略**：旧 `preferences.json` 缺省 `tagsAny` / `tagsNot` 时视为空切片，既有「已保存的搜索」零破坏。
- **撤掉纯词抽屉**：废弃 `feat/tag-groups` 中独立的 `tag_groups` 字段（不并入 `main`），避免双套概念并行。

## 四、界面与交互

1. **侧栏「标签」区**（`SidebarNav.vue`）：
   - 保留「标签」文字右侧向下/向右小三角线条，用于折叠/展开标签区（解决标签过长）。
   - 保留右上角单一 `+`，点击弹出**双页卡片**（`TagAndRuleDialogs.vue`）：
     - **`新建标签`**：输入名称创建原子标签。
     - **`新建规则组`**：填组名 + 三个标签勾选槽（**必须包含 ALL** / **包含任一 ANY** / **排除 NOT**），底部实时显示**「当前命中 N 项」**预览（复用搜索接口，防误配）。
   - 规则组统一收纳在「已保存的搜索 / 规则组」区，点击直接按当前最新索引执行筛选，竖三点菜单支持「编辑规则」「删除规则」（删除绝不动原标签和素材）。
2. **标签同步与词库瘦身**（防膨胀配套）：
   - 单标签重命名 / 合并 / 删除时，同步更新所有 `SmartView` 的 `tags` / `tagsAny` / `tagsNot` 引用。
   - **后续轻量增强（M2，按需单独排期）**：详情栏 `+` 输入框打字时实时联想已有标签及别名；标签管理中轻提示「仅使用 1 次的标签」与「疑似同义词」，一键合并或设为别名。

## 五、边界与不做的事

- 截屏与收藏隔离规则保持不变，规则组查询仍受当前可见范围约束。
- 不做无限层嵌套布尔树（如 `(A ∧ B) ∨ (C ∧ D)`），`ALL + ANY + NOT` 三槽已覆盖日常 95% 场景且最易理解。
- 不自动给素材补标，不改变资产树精选逻辑。

## 六、验证与三步验收

1. **单测**：Go 侧覆盖 `filterByTagRules`（`ALL`/`ANY`/`NOT` 组合、空槽、缓存键隔离）与 `SmartViewPreset` 序列化往返（含旧配置兼容）；前端覆盖双页弹窗渲染与 `SidebarNav` 折叠。
2. **实机场景（AI 大头照）**：
   - 素材 A 打 `#大头照 #DeepSeek`；素材 B 仅打 `#DeepSeek`；素材 C 打 `#大头照 #千问 #废稿`。
   - 新建规则组「AI 大头照」：`ALL = [大头照]`、`ANY = [DeepSeek, 千问, Claude, OpenAI]`、`NOT = [废稿]`。
   - 实时预览与点击结果**均仅命中素材 A**，B 与 C 严格排除。
3. **标签变更联动**：把 `#DeepSeek` 重命名为 `#DS` 后，打开「AI 大头照」规则组仍能精准命中素材 A。
