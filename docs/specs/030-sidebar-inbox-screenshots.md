# 030 · 侧栏瘦身、废除「收件箱」兜底至 `files/` 与截屏独立区

状态：已获秋老师拍板（2026-12-31），在 `feat/030-032-sidebar-screenshots-dedup` 实施。

## 一、目标与范围

1. **废除「收件箱」并统一兜底目录至 `~/assetry/files/`**
   - `~/assetry/files/`（沿用已有常量 `libfs.FilesDirName = "files"`）作为「全部」唯一默认兜底目录，替代 `~/assetry/收件箱/`。
   - 已有旧库打开（可写模式）时执行**安全幂等迁移**（先备份 `hub.sqlite` → 迁文件 → 原子更新 `mounts.root_path` / `display_name` → 校验一致后移除已空的旧 `收件箱/` 目录，绝不丢文件；只读模式跳过迁移、仅兼容读取）。
   - `system_inbox` 挂载（内部仍保留 `MountKindSystemInbox` 枚举值以兼容历史库与迁移判定，或显示名改为「全部」）**不再在侧栏「文件夹」中渲染**；界面中移除面向用户的「收件箱 / 默认收件箱 / 内置收件箱」文案，统一改为「全部」。
2. **「文件夹（多挂载）」保持极简**
   - 侧栏「资产库 → 文件夹」保留标题行与极简 `+` 添加按钮，仅展示用户自己挂载的外部文件夹（`user` / `legacy_library`）。未挂载任何外部文件夹时不占多余列表行。
3. **「截屏」迁入独立栏（`PrimaryRail`）并配轻量抽屉**
   - 在 `PrimaryRail.vue` 中把「截屏」放在 **「收藏」下方**（「扩展」上方），作为一级入口，**不放进扩展**。
   - 保留现有截屏隔离规则：截屏不混入资产库「全部 / 未整理 / 搜索 / 去重」，仅在截屏区浏览与搜索。
   - 点击「截屏」打开**轻量次级抽屉**，支持 3 项时间筛选：
     - `全部截屏`
     - `今天`（本机日历今日 `created_at`）
     - `本周`（本机日历本周起 `created_at`）
   - 抽屉内提供**「清理过期截屏」**入口（独立模态 `<dialog>`，关闭保留 `×`）：
     - 预设阈值：`3 个月前` / `6 个月前` / `12 个月前`（默认按截屏 `created_at` 判定）。
     - **默认安全跳过**：打过标签（`len(Tags) > 0`）、写了非空备注（`strings.TrimSpace(Note) != ""`）、在资产树精选在用（`tree_placements` 且 `retired = 0`）、或存在 `item_relations` 血缘引用的截屏，并在预览摘要中如实写明「已跳过 N 项已标记/被引用的截屏」。
     - 流程：先预览待清理张数与逻辑大小（可展开查看列表）→ 用户确认后经既有废纸篓路径移入**系统废纸篓**并支持 `Cmd+Z` 单步撤回（复用 `DeleteItemGroups`）。
4. **截屏拖到独立栏「资产库」图标 → 正式移入「全部」（`~/assetry/files/`）**
   - 支持单张与多选批量截屏拖拽到 `PrimaryRail.vue` 的「资产库」图标上（`dragover` 显示明确高亮态）。
   - 后端新增 `MoveScreenshotsToDefaultMount(itemIDs []string)`（仅接受属于截屏挂载的条目）：
     - 优先同卷 `os.Rename` 原子移动至 `~/assetry/files/`（同名走 `libfs.CollisionName` 加 `(2)` 冲突后缀，绝不覆盖；跨卷回退复制 + SHA-256 校验 + 删原文件）。
     - 同一 SQLite 事务更新 `mount_id`（切至默认 `files` 挂载）、`rel_path`、`storage='managed'`、`updated_at`，**保留原 `id`、`uid`、标签、备注、OCR、缩略图与 `item_relations` 血缘**。
     - 移入后脱离截屏区、出现在资产库「全部」中，后续清理过期截屏不再扫描到它。
   - 若拖放来源为桌面/非截屏，不误触发截屏迁移。

## 二、约束与不变量

- **零历史 SQLite 迁移改动**：V1–V7 冻结 DDL 不改字节，本规格**不升 V8**。
- **不直接删除用户数据**：旧 `收件箱/` 仅在全部内容迁移且校验无误、目录为空后移除；若有同名冲突则用 `CollisionName` 保留双方，若有非空残留文件则保留旧目录并记录明确告警，绝不静默 `RemoveAll`。
- **只读保护**：库只读或截屏挂载离线/只读时，后端硬拒绝迁移与清理，前端按 `v-if` 隐藏破坏性入口。
- **UI 规范**：遵循 `AGENTS.md` §4（`kubai-line` 图标 + `data-tooltip`，不重复顶部标题栏与 `×`，无死置灰按钮，4px 栅格）。
- **构建铁律**：前端改动后必先 `pnpm --dir frontend build`，再 `CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry`。

## 三、主要改动面

- `internal/core/libfs/libfs.go`：`PrepareHubStructure` 新建 `files/`；`ValidateMountCandidate` 保护 `files/` 不被用户重复挂载；新增安全迁移与目录移动辅助函数（先查仓库现有原语复用）。
- `internal/core/hub_mounts.go`：旧 `收件箱/` → `files/` 启动安全迁移（含先备份 `hub.sqlite`）；`system_inbox` 挂载显示名归一化为「全部」、默认落盘到 `files/`。
- `internal/core/screenshots.go`（新文件）：`PreviewExpiredScreenshots`、`CleanupExpiredScreenshots`、`MoveScreenshotsToLibrary`。
- `internal/facade/`：暴露截屏时间范围筛选、过期截屏预览/清理与移入资产库 RPC，并在 `types.go` 同步 DTO；兼容 `MountDTO` 标记隐藏 `system_inbox` 与 `system_screenshots`（不出现在资产库「文件夹」列表）。
- `frontend/src/components/PrimaryRail.vue`：`collections` 下方新增「截屏」入口；「资产库」按钮支持拖放截屏高亮与投放事件。
- `frontend/src/components/SidebarNav.vue`：资产库「文件夹」仅渲染用户挂载；截屏区渲染轻量抽屉（`全部截屏` / `今天` / `本周` + `清理过期截屏`）。
- `frontend/src/components/ScreenshotCleanupModal.vue`（新文件）：过期截屏预览与确认 `<dialog>`。
- `frontend/src/components/ModalDialogs.vue` / `MountDialogs.vue` / `SettingsModal.vue` / `App.vue` / `useSearchState.ts`：清理面向用户的「收件箱」文案，接通截屏筛选、清理弹窗与拖入资产库。

## 四、验收判据（`verify`）

- Go 单测：
  - 旧 `收件箱/`（含子文件与冲突同名）迁移到 `files/`：迁移前存在备份、文件内容与 SHA-256 逐字节一致、DB `mount_id`/`rel_path` 正确、旧空目录移除、二次打开幂等。
  - `PreviewExpiredScreenshots` / `CleanupExpiredScreenshots`：按 `created_at` 精确区分 3/6/12 个月前；自动跳过有标签、有备注、在资产树上、有血缘引用的截屏；移入废纸篓可 `Cmd+Z` 恢复。
  - `MoveScreenshotsToLibrary`：单张/多选移至 `files/`，冲突加 `(2)`，保留 `uid`/标签/备注/OCR/血缘，之后不在截屏列表而在「全部」列表，且不再被过期清理命中。
- 前端单测：`test/frontend/` 覆盖 `PrimaryRail` 截屏按钮与拖拽投放、`SidebarNav` 隐藏 `system_inbox`/`system_screenshots` 与截屏时间筛选抽屉、`ScreenshotCleanupModal` 渲染与跳过说明。
- 仓库自检：`./scripts/verify.sh` 全绿 + 重编产物并核查 `git diff`。
