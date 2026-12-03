# 瀑布流连续自适应平滑过渡 + X 帖子单卡呈现与重复修复

- 创建：2026-12-03 ｜ 最近更新：2026-12-03
- 状态：已拍板（2026-12-03 秋老师确认全按推荐：1=卡宽 `[168, 260]` 理想 `210`、2=方案 G 零迁移聚合组卡、3=同推文右键并入同组卡、4=标签/备注写全组且整组删/整组撤回），进入 Stage 2 隔离实施
- 基线分支：`feat/ui-masonry-and-copy-polish`（commit `8ef8d35`，包含文案精简与初版瀑布流改动；实施前可先或随本轮一并合入 `main`）
- 关联：`docs/architecture.md`（第六、七节）、`docs/specs/004-browser-bridge-x-bookmark-sync.md`

---

## 一、问题诊断与双盲方案对比

### 1. 瀑布流拖拽：既要连续自适应变大变小，又要消除跨列大小跳变

- **当前根因**：`feat/ui-masonry-and-copy-polish` 中的 `computeMasonryLayout` 将单卡宽死钳在 `[176, 192] pt` 并居中留白，导致窗口在大部分拖拽区间内卡片尺寸冻结不动、只增加两侧空白；而旧版满宽铺排算法在跨列阈值（`n → n+1`）的 1px 瞬间必然发生数学上的宽度骤降（如 `3→4` 缩约 25%）。
- **`mygo/ui` 能力源码核实**：
  - `ElementTransition` 明确不响应窗口尺寸变化（`transition.go`：“Changes made by resizing the window do not animate”）；
  - `Element.AnimateTo(key, target, ui.Smooth)`、`Element.Jump(key, value)` 与 `ui.Tester.Advance(d)` **均已正式导出**，支持弹簧平滑插值、速度继承与系统「减少动态效果」自动降级。
- **双盲合议采用方案（滞回列数规划 + 绝对定位逐卡平滑补间）**：
  1. **纯函数 `planMasonryColumns(availW float32, prevCols int) (cols int, colW float32)`**：
     - 区间参数（待拍板确认）：`masonryColGap = 14`，`masonryMinCardW = 168`，`masonryMaxCardW = 260`，`masonryIdealCardW = 210`（`Max/Min ≈ 1.55 > 1.5`，任意宽度均存在合法列数且形成滞回带）。
     - **连续铺满**：`colW` 始终等于 `naturalW = (availW - (cols-1)*gap) / cols`，不再钳死上限、不再大面积两侧留白，拖拽窗口时卡片 **1:1 实时变大变小**。
     - **滞回防抖**：只要 `naturalW(prevCols) ∈ [Min, Max]` 就保持当前列数不变，在切列边界来回微拖绝不反复横跳；超出区间才切到最接近 `Ideal` 的新列数（大屏自然扩展至 5/6/7+ 列）。
  2. **纯函数 `layoutMasonry(items, cols, colW)` + 固定底栏高度 `masonryFooterH`**：
     - 统一算出每张卡的精确 `(X, Y, W, H)` 与总高度 `totalH`，顺手修掉旧预估高度 `62` 与真实底栏高度可能不一致的误差。
  3. **渲染层丝滑过渡（`renderMasonryGrid`）**：
     - 改为 `Scroll > Box(FillWidth, Height(totalH))` + 每张卡 `.Absolute().Left(animX).Top(animY)`。
     - **同列数拖拽**：用 `Jump` 紧跟鼠标，1:1 实时跟手不拖泥带水；
     - **切列重排（`cols != prevCols`）**：开启 `350ms` 重排窗口，逐卡对 `(x, y, w, previewH)` 使用 `AnimateTo(..., ui.Smooth)`（无弹跳顺滑弹簧），卡片在列间移动和尺寸变化同步自然补间；动画结束后停止续帧、零空转。

### 2. X 帖子变成多张卡片：根因查明（与 OCR 无关）+ 闭环修复

- **源码实证结论**：**与 OCR 完全无关**（`internal/core/ocr_queue.go` 只更新既有条目的 `ocr_status` 与 `ocr_text`，全仓无任何 OCR 路径会新建条目）。真正原因有 3 处：
  1. **主因 R1 · 扩展按 004 旧方案主动「按图拆卡」**：`browser-extension/background.js:882-894` 对带 2~4 张图的推文为每张图拆成独立 `image` 卡片（`external_id = <tweet_id>#0, #1, ...`），每张落成一条独立 `items` 行。
  2. **次因 R2 · 右键收集与书签同步互不去重**：在推文详情页右键「发送到 assetry」走 `/v1/items/clip`（`external_source = browser_clip`, `external_id = ""`），与 X 书签同步各自建卡。
  3. **附带缺陷 R3 · 图+视频混合推文丢视频**：`background.js:882-894` 命中 `photos.length > 0` 后直接 `continue`，同推文里的视频信息被丢弃。

- **双盲架构方案对比**：

  | 维度 | **方案 G · 逻辑聚合组卡（推荐）** | 方案 V · V3 真单行 + `item_attachments` 附件表 |
  |---|---|---|
  | 存储与迁移 | **零表结构迁移**：每张图仍是独立文件与 `items` 行，只从已有 `external_id`/`external_meta` 读入内存按 `GroupKey` 聚合 | 需 SQLite V3 迁移表，并须对秋老师已有生产库做“多行合并洗数”（高风险） |
  | 既有核心链路 | **100% 原生兼容**：`reconcile.go` 绝不会把附图误扫成新卡，逐图 OCR、缩略图、废纸篓全复用 | `reconcile`、OCR 队列、缩略图、FTS、废纸篓全套要重写多附件支持 |
  | **旧库已有拆卡数据** | **开箱即自动合为单卡**（秋老师当前 79 条测试库里的 X 多图拆卡打开即变一帖一卡，无需洗数） | 必须跑一次性旧数据合并迁移脚本 |
  | 工程复杂度 | 改动集中、风险极低、可回滚 | 改动面极大且侵入核心数据链路 |

- **方案 G 详细契约（一帖一卡）**：
  1. **统一分组键 `GroupKey`**（纯内存派生，不落库）：
     - 从 `SourceURL`（或 `external_id` 的 `<tid>#i` 前缀）提取 X 推文 ID：匹配 `^https?://(x|twitter)\.com/[^/]+/status/(\d+)`（忽略 handle、query、`/photo/N` 后缀）→ `GroupKey = "x:" + tweetID`；同时兜底 `ExternalSource == "x_bookmark"` 时解析 `ExternalID` 的 `tweetID` 部分。非 X 帖子 `GroupKey` 为空、不分组。
     - **一石三鸟**：自动同时收拢 R1（多图拆卡）、R2（同推文右键收集的图/链接）以及旧库里已同步的历史拆卡！
     - 组内成员排序：先按 `MediaIndex`（`#0, #1, ...`），再按 `CreatedAt`、`ID`；封面优先取序号最小的 `image`，无图则取 `link` 或 `note`。
  2. **Core 扩展（`internal/core/models.go`、`sqlite_repo.go`、`store.go`、新文件 `item_groups.go`）**：
     - `AssetItem` 补读事实字段 `ExternalID string`、`MediaIndex int`、`HasExternalVideo bool`（`sqlite_repo.go` 加载已有 `external_id`/`external_meta` 列，**不改表结构与历史迁移**）。
     - 纯函数 `GroupKeyForItem(item AssetItem) string` 与 `GroupItems(items []AssetItem) []ItemGroup`（`Cover AssetItem` + `Members []AssetItem`）。
     - 批量组操作：`DeleteItemGroup(ids []string)`（整组移入废纸篓并打包为单次撤销记录，一次 `Cmd+Z` 整组原样恢复，不破坏单条连续撤回）、`UpdateGroupTags` / `UpdateGroupNote`（组卡编辑同步全组成员）。
  3. **UI 展示（`internal/ui/viewstate.go`、`mainwindow.go`、`artwork.go`、`notch.go`）**：
     - **主窗画廊**：每组只渲染 **1 张帖子卡**；多图组封面右上角显示简洁图集角标（如 `1/4`），含视频加 `视频` 角标；底栏「有字」标在任一成员识别出文字时亮起。
     - **搜索与计数**：`FilterItems` 命中组内任一成员（如第 3 张图的 OCR 文字）即呈现该组卡；侧栏总数、未打标、类型与标签计数均按组去重，不再被多图拆卡虚增。
     - **右侧详情栏**：多图组在预览图下方展示简洁横排缩略图切换条，点击切换当前预览图；「图中文字」区按「图 1 / 图 2…」分段拼接展示全组识字结果并支持一键复制全部；标签与备注编辑同步全组成员。
     - **大图预览（Quick Look）**：多图组内支持 `←/→` 切换当前帖子的不同图片，顶部显示 `2/4`。
     - **删除与撤回**：删组卡走整组移入废纸篓，一次 `Cmd+Z` / 横幅「撤回」整组恢复；向外拖出支持携带整组原文件。
  4. **浏览器扩展小修（`browser-extension/background.js`）**：
     - 修复 R3：图+视频混合推文时把 `videos` 一并写入 `#0` 的 `media_items`，不再丢视频信息；`external_id` 与 `/v1/x/bookmarks/check` 契约完全兼容零破坏。

---

## 二、Stage 2 并行 Worktree 白名单与依赖顺序

| 槽位 | 建议模型 | 职责与允许修改文件 |
|---|---|---|
| **BE · Core 与扩展** | `Pi · DeepSeek-V4.1-Flash (max)`（独立 Worktree） | `internal/core/models.go`、`sqlite_repo.go`、`store.go`（批量组删除/单次整组撤回）、新增 `internal/core/item_groups.go` 与 `item_groups_test.go`、`browser-extension/background.js`（R3 混合媒体保视频）、`test/extension/background.test.cjs` |
| **FE · 瀑布流动画与组卡 UI** | `Antigravity · Gemini 4 Neon (medium)`（独立 Worktree） | `internal/ui/mainwindow.go`、`app.go`、`viewstate.go`、`artwork.go`、`notch.go`、`layout_test.go`、`mainwindow_test.go`、`viewstate_test.go` |
| **Stage 4 独立审查** | `Pi · GLM-5.4 (high)`（只读冷启动） | 审全量 diff，重点核查组删除/整组撤回原子性、滞回动画无空转、旧库兼容性 |

依赖顺序：BE 先落地 `ItemGroup` 契约与 `DeleteItemGroup` 并合入集成分支，FE 基于合入后基线完成瀑布流逐卡平滑过渡 + 组卡 UI 接入（避免接口返工），然后总控统一更新 `docs/architecture.md` / `docs/progress.md` / `docs/specs/004-browser-bridge-x-bookmark-sync.md` 并执行 10 步 `./scripts/verify.sh` + 真机验证！

---

## 三、验收标准（Exit Criteria）

- [x] **瀑布流**：① 同列数拖拽时单卡宽度严格等于 `naturalW` 实时铺满缩放；② 滞回测试（切列边界 ±1px 来回扫 20 次列数仅变 1 次）；③ `ui.Tester` 推进时钟验证切列后平滑过渡收敛且静置不空转；④ 大屏自动扩展至 ≥ 5 列；⑤ 既有 M4/M6/860×560 最小窗测试全绿。
- [x] **X 单卡化**：① 4 图推文（`#0..#3`）与同推文右键收集的链接/图片自动聚合为 1 张卡，封面为 `#0`；② 搜第 3 张图的 OCR 文字命中该组卡；③ 侧栏计数按组去重；④ 详情栏多图切换、分段图中文字、标签/备注同步全组；⑤ 整组删除进废纸篓 + 一次 `Cmd+Z` 整组恢复；⑥ 图+视频混合推文保留视频信息；⑦ 既有 `external_ingest_test.go` / `bridge/server_test.go` / `test/extension/` 全绿。
- [ ] `./scripts/verify.sh` 10 步全绿 + 真机 GUI 实跑验证（拉宽/缩窄主窗平滑过渡 + 4 图 X 书签单卡展示与检查器切图）。

---

## 四、已拍板的 4 处细节（2026-12-03 秋老师全按推荐确认）

1. **单卡自适应宽度区间** → **`168 ~ 260 pt`（理想 `210 pt`）**，同列数铺满 1:1 实时缩放，切列带滞回与 `ui.Smooth` 逐卡平滑补间。
2. **X 单卡化方案** → **方案 G（零迁移逻辑聚合组卡）**，不动 SQLite 表结构，旧库已有 X 拆卡打开即自动合为单卡。
3. **同推文右键收集** → **自动并入同一张帖子组卡**（由 `GroupKey` 统一按 X `status/<tweet_id>` 归组）。
4. **整组编辑与删除** → **标签/备注同步写入全组成员，删除整组并支持一次 `Cmd+Z` 整组撤回**。
