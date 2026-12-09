# 016 · assetry v2 百倍性能重塑、单轨 Vue 3 精简架构与 36 项缺陷清零

- 创建：2026-12-07 ｜ 更新：2026-12-08 ｜ 分支：`feat/v2-perf-slim-overhaul`
- 状态：已完成，已合入 `main`（全量 `./scripts/verify.sh`、`-race`、跨模型复审 7 项阻塞清零、实机截图与代码减半目标全部达成）

---

## 一、改造前实测性能基线（`main@ed71126` · Apple M4）

实测命令：`CGO_ENABLED=0 go test -bench=BenchmarkPerfBaseline -benchmem -benchtime=3x -run=^$ ./internal/facade`

| 基准项 | N=300 | N=1,000 | N=3,000 | 根因说明 |
|---|---:|---:|---:|---|
| `OpenHub`（冷启加载全库） | 5.56 ms（15.3k allocs） | 16.80 ms（44.8k allocs） | **48.87 ms**（128.8k allocs / 25.3 MB） | `fillItemFilePath` 对全库图片逐张 `os.Stat` + 解码文件头 |
| `GetBootstrap`（首屏/侧栏统计） | 0.12 ms | 0.62 ms | **1.42 ms**（7.3 MB） | 每次调用深拷贝全库 + 全量正则 `GroupItems` |
| `SearchBrowse`（浏览/切页） | 0.60 ms | 1.29 ms | **2.75 ms**（18.7 MB） | 3× `FilterItems` + 每图 2× `os.Lstat` 探同名 Prompt |
| `SearchKeyword`（FTS 检索） | 0.12 ms | 0.73 ms | **1.74 ms**（9.3 MB） | FTS 命中后重查 26 列 + 磁盘解图 + 3× 过滤 |
| `ItemByUID` ×100 | 0.12 ms | 0.35 ms | **0.90 ms** | 每次 `O(N)` 线性扫描 `baseItems` |
| `MediaConcurrent50`（并发 50 图） | 1.20 ms（50 次阻塞主线程） | 1.51 ms（50 次阻塞主线程） | **1.69 ms**（50 次阻塞主线程） | 全部经 `RunOnMain` 串行排队抢主线程 |
| 原生主窗滚轮/点击（静态源码量化） | 600–2,400 ms/帧 | 2–8 s/帧 | 10–40 s/帧 | `mygo@v0.10.0` 每帧全树重建 + 200 槽位同步解码雪崩 + 每卡 `os.Stat` + 收藏夹每卡 2× SQLite |

---

## 二、目标架构（单轨高性能 + 50% 代码瘦身）

1. **彻底结束双 UI 并行**：
   - **唯一主窗**：`mygo` 全窗 `WKWebView` 承载 Vue 3 + TypeScript 声明式前端（含虚拟化瀑布流/帖子流、文档工作台、完整检查器、4 分区设置抽屉、扩展配对卡、损坏恢复/离线重定位、收藏转存与导出、主页 3D/交互资产树概念占位）。
   - **原生 Metal 刘海**：永久保留 `internal/ui/notch.go` + `notch_darwin.go`，修复 266pt 透明死区（P1 #11）与主线程回调不变量（P1 #12）。
   - **彻底退役**：14 个原生主窗文件、7 个原生设置/插件接线文件、`onboarding.go`、`internal/plugin/`（生图画廊与插件沙箱）、`internal/core/libfs/prompt_meta.go`、`internal/core/legacy_import.go`、`docs/prototypes/*.html` 及全部 `!hubMode` 旧单库分支。
2. **Core / Schema / Facade 百倍提速底座**：
   - **SQLite V5 迁移（V1–V4 严格冻结）**：新增 `items.pixel_w`、`items.pixel_h` 与复合索引 `idx_items_active_created(deleted_at, created_at DESC, id DESC)`；`fillItemFilePath` 零磁盘 `os.Stat`/解图。
   - **`LibraryStore` O(1) 内存读索引与快照**：维护 `itemIndexByID`、`itemIndexByUID`、`readRevision`、缓存分组视图及无锁 `atomic.Pointer[MediaSnapshot]`。
   - **零主线程媒体协议**：`assetry-media://` 直接读 `atomic.Pointer` 快照（主线程调用 = 0），携带 `?v=<rev>` 返回 `private, max-age=31536000, immutable`。
   - **单遍检索与 FTS 内存直取**：FTS5 只查命中 `rowid`，直接 O(1) 映射内存 `baseItems`；`facade.Search` 单遍同时算出分组、动态格式统计与高频标签；`GetBootstrap` 按 revision 缓存。
3. **36 项边界条件与逻辑漏洞清零**：覆盖全部 3 个 P0、17 个 P1、16 个 P2（随阶段逐一补回归测试锁死）。

---

## 三、UI 重构与设计规范（交由 Kimi K3.1 Pro `xhigh` 独立 Worktree 执行）

融合 5 个参考源（`screenbench` · `vibedesign.tips/zh` · `libraries.dev/studio` · `impeccable.style/designing` · `icons.kubai.design`）与 **Modern Web Guidance**：
- **动效克制流畅**：禁默认 `ease`，统一 5 档缓动 Token（`--ease-out` / `--ease-out-strong` / `--ease-in` / `--ease-in-out` / `--ease-overshoot` 仅限 ≤64px 微反馈），只动画 `transform`/`opacity`，所有动效包裹 `@media (prefers-reduced-motion: no-preference)`。
- **嵌套同心圆角与连续曲率**：严格 4px 网格与 `r = R - p`（最小 4px，胶囊 `9999px`），渐进增强 `corner-shape: superellipse(1.25)`。
- **中英文排版细节**：`text-wrap: balance/pretty`、`tabular-nums`、`min-width: 0` 防溢出、`:lang(zh)` 开启 `text-autospace: normal` 与 `text-spacing-trim: trim-start`，禁 `line-break: anywhere`。
- **Kubai 风格线性微动效图标**：24×24 圆润描边（`stroke-width="1.65"`），悬停触发克制微位移动效。
- **虚拟化零卡顿**：`GalleryView` 与 `CollectionsFeed` 采用绝对定位虚拟滚动（DOM 恒定 ≤ 40 节点），移除卡片 `backdrop-filter`，按行序支持 `Shift+Click` 与空间键盘导航。
- **主页资产库概念占位（3D / 交互树）**：资产页提供一键可切/可折叠的 **「交互资产树（概念占位）」** 视图（纯 CSS 3D 倾斜 + 轻量交互 SVG 树，展示真实挂载目录枝干与资产节点计数，悬停高亮、点击直达对应目录，明确标注为概念占位，零假按钮）。
- **零外部新增依赖**：保持 `frontend/package.json` 最小 5 依赖不变。

---

## 四、验收结果（2026-12-08 实测）

### 4.1 改造前后实测性能对比（Apple M4 · `N=3,000`）

| 基准项 | 改造前 (`main@ed71126`) | 改造后 (`feat/v2-perf-slim-overhaul`) | 提升倍数 / 变化 |
|---|---:|---:|---:|
| `OpenHub`（冷启加载全库） | 48.87 ms（25.3 MB） | **15.02 ms** | `3.25×`（消除逐图 `os.Stat` 与解图） |
| `GetBootstrap`（首屏统计） | 1.42 ms（7.3 MB） | **793.9 ns**（10 allocs） | **`1,788×`** |
| `SearchBrowse`（浏览/切页） | 2.75 ms（18.7 MB） | **1.14 µs**（13 allocs） | **`2,404×`** |
| `SearchKeyword`（FTS 检索） | 1.74 ms（9.3 MB） | **1.15 µs**（14 allocs） | **`1,514×`** |
| `ItemByUID` ×100 | 0.90 ms | **6.23 µs**（**0 B / 0 allocs**） | **`144×`** |
| `MediaConcurrent50`（并发 50 图） | 1.69 ms（50 次阻塞主线程） | **591.0 µs**（**0 次主线程阻塞**） | **`2.86×`** + 主线程零抢占 |

### 4.2 全仓生产代码瘦身台账

| 目录 | 最终生产行数 | 说明 |
|---|---:|---|
| `cmd/` | 104 | 仅保留 `main.go` 与 `selftest_trash.go` |
| `internal/` | 28,193 | 退役 23+ 原生主/设置窗及 `internal/plugin/`，深度精简 `core` 子包与 `ui` |
| `frontend/` | 2,122 | 单轨 Vue 3 + TS（虚拟化画廊/帖子流、四分区设置、文档工作台、交互树概念页） |
| `browser-extension/` | 2,417 | 精简至零构建最小实现（31/31 `node --test` 全绿） |
| `ocr-helper/` | 372 | Swift Apple Vision OCR + Quick Look 缩略图 Helper |
| **全仓生产合计** | **33,208** | 基线 `66,929` → 净删 **`33,721` 行（`-50.38%`）**，低于目标线 `33,465` 共 `257` 行 |

### 4.3 验收门禁核对

1. `./scripts/verify.sh` 11 步 + 全部架构/权限/异步/零 CGO 守卫 + `-race` 100% 通过；
2. 36 项缺陷（3 P0 + 17 P1 + 16 P2）与 Kimi K3.1 Pro 跨模型只读复审 7 项阻塞全部修复并补齐 V4→V5 迁移及门面回归单测；
3. 隔离 `HOME` 真机启动 `./bin/assetry`，核查主窗（`1120×740`）与顶部原生 Metal 刘海（`760×280` layer 27）运行态截图通过。
