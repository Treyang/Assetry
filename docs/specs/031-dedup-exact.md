# 031 · 资产库精确去重（M1）：入口、入库提醒、血缘与备注增量合并

状态：已获秋老师拍板（2026-12-31），待 `030` 完成后在 `feat/030-032-sidebar-screenshots-dedup` 实施。

## 一、目标与范围

1. **唯一入口**：在侧栏「资产库 → 未整理」下方新增 **「去重」** 入口（带重复组数角标，0 组时不打扰），打开**独立去重中心界面**（工作区视图或独立模态 `<dialog>`，全仓唯一入口；遵循 `AGENTS.md` §4）。
2. **范围严格限定为资产库**：
   - **包含**：资产库普通条目（`space = 'mount'`、非收藏绑定 `IsCollectionBoundItem`、非截屏挂载 `system_screenshots`、未软删除 `deleted_at IS NULL`、未缺失 `missing = 0`）。
   - **排除**：收藏夹（由浏览器扩展 + 墓碑机制去重，不混入）、截屏（独立功能区，不管）。
3. **两阶段精确字节扫描（零 DDL 变更，不升 SQLite V8）**：
   - 阶段 1（SQL）：按 `size > 0` 分组，仅筛选 `COUNT(*) >= 2` 的资产库候选条目。
   - 阶段 2（异步 worker）：对候选中 `sha256` 为空（如挂载扫描进来的 `in_place` 文件）或磁盘 `size`/`mtime` 与库记录不符的文件，经 `libfs.RealPathWithin` 校验后计算 `sha256` 并回填 `items.sha256`；离线/不可读文件跳过并计数。
   - 按 `sha256` 聚类生成重复组，并标注每项属性：`managed` / `in_place`、所属挂载与相对路径、是否只读挂载、是否在资产树精选在用（`tree_placements` 且 `retired = 0`）、是否有 `item_relations` 血缘、标签/备注/来源数。
4. **入库非阻塞查重提醒**：
   - 拖入 / 导入 / 粘贴图片字节时，**绝不打断批量拖入流程**。
   - 整批提交完成后，若本批有条目与库内已有资产库条目同 `sha256`，弹出居中毛玻璃细条提醒「发现 N 项与库内文件完全相同」，附「查看去重」快捷动作（直接打开去重页并定位）。
5. **合并规则：血缘继承 + 标签并集 + 备注离线增量合并（可选 AI 整理）**：
   - **推荐保留主卡优先级**（用户可手动点击切换任意项为保留项）：资产树精选在用 > `in_place` 用户原文件 > 标签/备注/OCR 更丰富 > 最早入库时间。
   - **硬保护**：只读挂载条目、资产树精选在用条目**禁止作为移除对象**（后端硬拒绝，前端按 `v-if` 隐藏移除控制）。若组内存在 ≥2 个受保护项，则整组标记「受保护，仅展示」。
   - **血缘继承（`item_relations`）**：在合并事务中把被移除项的 `derived_from` / `promoted_from` / `saved_from`（无论是 `from_uid` 还是 `to_uid`）改挂到保留项 `keep.uid`；跳过自环（`from_uid == to_uid`）和已有同 `(from_uid, to_uid, kind)` 记录（`INSERT OR IGNORE`），避免主键冲突。
   - **来源出处可追溯**：若被移除项带保留项没有的 `source_url` 或原外部位置信息，追加记入保留项备注/补充出处区（不覆盖保留项原有主 `source_url`），符合路线图「*每次引用的位置、用途与作者仍可追溯*」。
   - **标签并集**：忽略大小写合并去重，保留原有首次出现的大小写。
   - **备注增量合并（默认零 AI 离线规则）**：
     - 若仅一方非空，直接保留非空方；
     - 若双方均非空：按行/句归一去重（去首尾空白、折叠内部空白、忽略常见末尾标点差异，跳过已被另一方完整包含的句子），按「保留项原文在前 → 被移除项新增差异句在后」拼接；前端合并前展示预览。
     - **可选 AI 同义整理**：若用户配置了 AI 模型，在合并预览区提供显式「AI 整理重复意思」按钮（仅预览 diff，用户确认后才采用；未配置模型或未点击时零网络请求，完全符合路线图公理 6）。
   - **删除可撤回**：先将待移除副本经既有 `DeleteItemGroups` 移入**系统废纸篓**（若包含 `in_place` 用户原文件，须明确二次确认），成功后再落库合并结果，支持 `Cmd+Z` 单步撤回。
     - 补充一致性：撤回删除后被删除项恢复，但已并入保留项的标签/备注/血缘不损坏（合并前记录快照以便清晰提示）。
6. **一键去重与空间诚实文案**：
   - 界面提供「一键去重（安全项）」：仅自动处理**不存在受保护冲突、且不含需二次确认的 `in_place` 用户原文件**的精确重复组（含 `in_place` 的组引导逐组确认或勾选「含原文件确认」后一起移入废纸篓）。
   - 空间文案诚实标注：「预计移除 N 个副本文件（逻辑大小 XX MB；同卷 APFS 克隆文件共享磁盘块，实际释放空间可能小于显示大小）」。

## 二、约束与不变量

- **不改 SQLite 历史迁移、不升 V8**。
- **严禁静默删文件**：仅移入系统废纸篓，不直接 `os.Remove` 用户文件。
- **严禁把收藏夹或截屏混入资产库去重**。
- **无 AI 依赖**：核心扫描、备注增量合并与一键去重在未配置 AI 模型时 100% 可用。

## 三、主要改动面

- `internal/core/dedup.go`（新文件）：`ScanExactDuplicates`、`PreviewDuplicateMerge`、`MergeDuplicateGroup`、`MergeNotesIncremental`、`FindExistingBySHA256`。
- `internal/core/dedup_test.go`（新文件）：覆盖全部边界条件与安全护栏。
- `internal/facade/dedup.go`（新文件）+ `internal/facade/types.go`：IPC `ScanDuplicates`、`PreviewDuplicateMerge`、`MergeDuplicateGroup`、`BatchMergeSafeDuplicates`、`AIMergeDuplicateNotes`。
- `internal/ui/` / `internal/core/ingest.go`：批量收容提交后异步发 `assetry:duplicates-found`（或通知条附动作），不阻塞批处理。
- `frontend/src/components/SidebarNav.vue`：「未整理」下方新增「去重」按钮及计数徽标。
- `frontend/src/components/DedupModal.vue`（新文件）：去重中心界面（精确重复组列表、保留切换、元数据合并预览、可选 AI 同义整理、单组清理、一键去重、诚实空间文案）。

## 四、验收判据（`verify`）

- Go 单测：
  - 同 size 不同内容不误判；
  - `in_place` 空 `sha256` 扫描自动补算并回填；
  - 收藏绑定项与截屏挂载项均不出现在扫描结果；
  - 资产树精选在用项与只读挂载项硬拒绝移除；
  - 合并后 `item_relations` 双向正确改挂、无自环、无主键冲突；标签忽略大小写并集；备注离线增量合并保留双方新增信息且不重复收录完全一致/被包含句；
  - 副本进废纸篓且可 `Cmd+Z` 恢复。
- 前端单测：`test/frontend/` 覆盖 `SidebarNav`「去重」入口位置（紧随「未整理」）、`DedupModal.vue` 编译/SSR、切换保留项、受保护项禁用/隐藏、APFS 诚实提示文案。
- `./scripts/verify.sh` 全绿 + 重编产物并核查运行态逻辑。
