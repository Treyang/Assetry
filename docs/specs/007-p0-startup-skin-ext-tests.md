# P0 提效与体验闭环（启动自动恢复 + 暖纸换肤 + M4/M6 修复 + 扩展单测 + 文档校准）

- 创建：2026-12-03 ｜ 最近更新：2026-12-03
- 状态：已完成（2026-12-03：BE/FE 隔离实现合流、10 步 `verify.sh` 全绿、真机隔离 HOME 截图验收通过、Pi GLM-5.4 独立审查 PASS 且已顺手修复 S1/S2/S3/S5，待秋老师确认合入 `main`）
- 关联：`docs/architecture.md`（3.1、4.6、4.8、6、8.6）、`docs/specs/005-ingest-off-main-thread.md`、`docs/prototypes/claude-redesign.html`

## 要做什么

把目前最影响“每天真正用起来”的 4 项 P0 工作一次收齐（005 入库后台化的 ~2300 行实现维持 P1，本轮仅把拍板结论固化到 spec）：

1. **P0-1 重启自动恢复上次主库**（提前落地 `architecture.md` 8.6）：完全退出后重开，直接打开上次的主库并显示主窗口默认视图；目录失联时按 4.6 进入「库离线」只读态且支持重新检测恢复，绝不静默建新库。
2. **P0-2 原生 UI 暖纸换肤（路线 A 第 1 步）+ M4/M6/最小窗修复**：将 [claude-redesign.html](/Volumes/Tree/AI-related/projects/assetry/docs/prototypes/claude-redesign.html) 的暖纸/陶土红/暖炭色设计语言迁入原生 `mygo/ui`，同步修掉无刘海屏药丸重叠（M4）、刘海长文案压按钮（M6）及 860×560 最小窗搜索框/检查器占位文案裁切。
3. **P0-3 浏览器扩展纯逻辑 `node --test` 单测**：不破坏 MV3 零构建原生运行，在仓库根 `test/extension/` 用 `node:vm` 覆盖 `x-bridge.js` 解析器与 `background.js` 拆卡/分片/限流纯逻辑，并接入 `scripts/verify.sh` 第 10 步。
4. **P0-4 文档口径刷新 + `005` 拍板固化**：同步 `prd.md`、`progress.md`、`architecture.md`、`AGENTS.md`，并在 `docs/specs/005-ingest-off-main-thread.md` 写入已拍板的 A / A（文案「收纳中...」） / B 及实测核实的 `mygo.QuitEvent` 拦截技术结论。

---

## 三方盲写方案对比与代码核实取舍

本方案由 **总控（Gemini 4 Neon）+ Claude Opus 5.5 + Kiro Opus 5.5** 三方独立盲写后逐条对照源码去伪存真形成：

| 议题 | 三方分歧 | 代码核实后的最终采用方案 |
|---|---|---|
| **P0-1 路径指针存放** | Claude/Kiro 主张在 `os.UserConfigDir()/assetry/` 自写原子 JSON；总控曾备选 `mygo/plugins/preferences` | 核实 `mygo/plugins/preferences` 用包级全局缓存、单测难隔离。**采用自写 `internal/core/library_pointer.go`**（落 `os.UserConfigDir()/assetry/last-library.json`，目录 0700/文件 0600，路径可注入防污染 HOME），与 `bridge-pairing.json` 同口径 |
| **P0-1 不可达与目录被清空** | Claude 建议直接调 `selectLibrary(path, true)` | 核实 `allowNonEmptyDirectly=true` 会在 `.assetry` 丢失时**静默新建空库**，且 `SelectDirectory` 对 `DirectoryMissing` 不进库离线态。**采用总控 + Kiro 方案**：新增 `RestoreLastLibrary()` 区分 5 种状态；目录丢失进主窗「库离线」；目录存在但无 `.assetry` 严禁自动建库并回引导窗报错；并修 `reconcile.go` 在 `db==nil` 时不提前清除 `IsLibraryDisconnected`，点「重新检测 / 重试扫描」自动走 `selectLibrary` 恢复挂载 |
| **P0-2 M4 无刘海屏药丸** | Claude 建议把药丸 `y` 下移到菜单栏下方；Kiro 指出根因是收起宿主窗固定 `160×18` 过宽 | 下移会遮挡前台应用标题栏且破坏贴顶药丸交互。**采用 Kiro 方案**：通过 `mygo.Display.WorkArea` + `notch_darwin.go` 判定是否有物理刘海，无刘海屏将收起态宿主窗宽从 `160` 缩至 `84`（`PillWidth+24`），保留 `y=0` 居中贴顶 |
| **P0-2 M6 与最小窗裁切** | Claude 建议 `TruncateMiddle`；Kiro 指出顶栏 3 按钮缺 `Shrink(0)` 且实算出 860 宽中栏工具栏仅剩 60pt 给搜索框 | 核实 `mygo/ui.Element` 原生提供 `.Ellipsis("…")`、`.Shrink(0)`。**合并两者**：M6 用 `Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")` + 3 按钮 `Shrink(0)` + Tooltip 完整提示；最小窗工具栏在窄宽下进入紧凑模式并缩短搜索框/检查器占位文案 |
| **P0-3 扩展单测组织** | Claude 放在 `browser-extension/test/` + `package.json` 并在 IIFE 末尾加 `module.exports`；Kiro 放仓库根 `test/extension/` 用 `node:vm` | 核实 `x-bridge.js` 第 5 行直接读 `window.location.origin`，Node 直接 `require` 会崩溃；且测例放进 `browser-extension/` 会污染扩展打包与 `verify.sh` 扫描。**采用 Kiro 方案**：测试放 `test/extension/*.test.cjs`，`load.cjs` 用 `node:vm` 注入最小替身；`background.js` 与 `x-tap.js`（MAIN 世界）零改动；`x-bridge.js`（ISOLATED 世界）仅末尾加一行 `globalThis.__ASSETRY_EXT_TEST__ === true` 门控导出 |
| **005 第 3 题选 B 核实** | 三方均核实了 `mygo@v0.10.0` `QuitEvent` | 确认 `OnBeforeQuit` 可调 `e.PreventDefault()` 拦截退出，`SessionEnding=true`（关机/注销）不可拦截必须退回快速清理；确认可用 `mygo.Dialog.Message`（含 `DestructiveButtons`）；关键注意：实现 P1 时必须把 `ctrl.quitting = true` 移到用户确认退出之后，且用 `quitConfirmed` 标记避免二次调 `Quit()` 死循环 |

---

## 详细设计与边界

### P0-1：重启自动恢复上次主库
- **新增 `internal/core/library_pointer.go`**（不 import `mygo`）：
  - `DefaultLibraryPointerPath() (string, error)` → `os.UserConfigDir()/assetry/last-library.json`
  - `LoadLibraryPointer(path string) (root string, ok bool, err error)`：文件不存在返回 `"", false, nil`；JSON 损坏返回错误但不删原文件。
  - `SaveLibraryPointer(path, root string, now time.Time) error`：目录 0700、文件 0600、同目录 `os.CreateTemp` + `Sync` + `Chmod` + `Rename`。内容 `{"version":1,"root_path":"<abs>","saved_at":<unix_ms>}`，严禁存库数据。
- **`LibraryStore` 新增接口**：
  - `SetLibraryPointerPath(p string)`（默认空 = 关闭持久化，保障所有既有单测不碰真实 HOME）。
  - `IsDatabaseOpen() bool`（返回 `s.db != nil`，供离线重连判断）。
  - `rememberCurrentLibrary()`：在 `mountLocation` 成功、`RestoreFromLatestBackup` 成功、`OpenInReadOnlyProtection` 成功后调用；写失败通过 `notifyMain(NoticeError, ...)` 显式提示，不吞错。
  - `RestoreLastLibrary() LaunchRestoreOutcome`（`RestoreNone / RestoreMounted / RestoreOffline / RestoreNotLibrary / RestoreFailed`）：
    1. 无指针或指针文件损坏 → `RestoreNone`，保持 `ShowOnboardingWindow = true`（坏文件发白话提示不阻断启动）。
    2. `DirectoryExistingLibrary` → `mountLocation`；成功返 `RestoreMounted`，数据库损坏自动进入既有损坏恢复卡片并返回 `RestoreFailed`。
    3. `DirectoryMissing` → `RestoreOffline`：设 `CurrentLocation = &loc`、`IsLibraryDisconnected = true`、`DisconnectedPathText = root`、`db = nil`、`ShowOnboardingWindow = false`，**不建任何目录**。
    4. `DirectoryEmpty` / `DirectoryNonEmptyNonLibrary` → `RestoreNotLibrary`：**绝不调 `PrepareLibraryStructure` 自动建库**，回到引导窗并写明「上次的资产库「X」中未找到 assetry 索引，请重新选择」。
    5. `DirectoryUnreadableOrUnwritable` / `DirectoryNotADirectory` → `RestoreFailed`，回引导窗显示白话错误。
- **离线 `db == nil` 安全守卫（核心边界）**：
  - 逐一检查并补测 `IsLibraryDisconnected == true && db == nil` 时：`FilterItems`、`Reconcile`、`NextOCRJob`、`NextThumbJob`、桥接 `/v1/status`（返回 `disconnected`）、编辑/删除/撤回均不 panic 且返回明确状态/错误。
  - `Reconcile()` 在 `s.db == nil` 时**不得提前清除 `IsLibraryDisconnected`**。
  - `AppController.rescanLibrary()` 遇到 `IsLibraryDisconnected && !IsDatabaseOpen()` 时改为调 `a.selectLibrary(a.disconnectedLibraryPath(), false)`，恢复后执行 `onLibraryBound()`；`pumpOCR` 补上 `|| a.store.IsLibraryDisconnected` 守卫。
- **启动接线（新增 `internal/ui/launch.go`）**：
  - `Run()` 注入 `DefaultLibraryPointerPath()`；`WhenReady` 在 `!opts.ForceOnboarding` 时调用 `restoreLastLibraryOnLaunch()`；`--onboarding` 跳过恢复但不删除指针。

### P0-2：原生 UI 暖纸换肤（路线 A 第 1 步）+ M4 / M6 / 最小窗修复
- **配色迁移（[tokens.go](/Volumes/Tree/AI-related/projects/assetry/internal/ui/tokens.go) 等）**：
  - 主界面暖纸体系：`ColorPaper #F5F3EE`（侧栏/检查器/引导窗底）、`ColorSurface #FCFBF8`（中栏/卡片/输入框表面）、`ColorSoft #EEECE6`（悬停与次按钮底）、`ColorInk #292822`（主文字/主按钮）、`ColorMuted #716E65`（次文字）、`ColorLine #DEDBD3`（分割线与边框）、`ColorAccent #C66142`（陶土红强调色）、`ColorAccentSoft #F2E1D8`（柔和选中底）、`ColorDanger #A64538`、`ColorOnline #779079`。
  - 同步替换 `mainwindow.go`、`notch.go`、`onboarding.go`、`banner.go`、`artwork.go` 中的冷灰/青绿硬编码，更新 `app.go` 的 `lightTheme()`、`darkTheme()` 及窗口背景 `#F5F3EE`。
  - 刘海壳体底色（已拍板）：采用原型暖炭黑 `#292923`（`ColorNotchBlack` / 壳体主色改 `#292923`），内部卡片/文字/强调色改为暖色系（`#34342D` / `#414037` / `#F8F5ED` / `#AAA69C` / `#DFA183` / `#22221D`）。
  - 卡片强调色（已拍板）：保留按类型分色并统一改为低饱和暖色调（图片/笔记由 `#0D9384` → `#C66142`，保留 X 蓝 `#1D9BF0`），同步更新 `cardpresent_test.go` 期望色表并在提交说明写明属设计变更。
- **M4（无刘海屏药丸防状态栏重叠）**：
  - 新增纯函数 `collapsedNotchWidth(hasPhysicalNotch bool) int`：有刘海保持 `160`，无刘海缩至 `84`（`PillWidth+24`），保留 `y=0` 居中贴顶。
  - macOS 刘海判定：在 `notch_darwin.go` 优先读取 `NSScreen.mainScreen.safeAreaInsets.top > 0`（辅以 `Display.WorkArea.Y - Display.Bounds.Y > 30` 兜底；拿不到一律按无刘海 `84` 处理）。
- **M6（刘海头部长提示文案不压右上按钮）**：
  - 提示文本改为 `.Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")` 并附完整文案 Tooltip；库名加 `Shrink(1)`；移除多余 `ui.Box(c).Grow(1)`；右上「钉 / 主窗 / 切库」按钮均加 `Shrink(0)`。
- **最小窗（860×560）搜索框与检查器占位文字裁切**：
  - 工具栏在窄宽模式（主窗中栏宽 `< 420pt`）下紧凑化：隐藏「N 项素材」副标题、间距 `10 → 6`、搜索框 `MinWidth` 提升到 `140`、占位文字精简为「搜索素材或图中文字…」。
  - 检查器（296pt 宽）所有 `Placeholder(...)` 核查并精简，确保最小窗下完整展示；不改 `MainWindowMinW/MinH`。

### P0-3：浏览器扩展 `node --test` 零依赖单测
- 新增仓库根 `test/extension/`（不污染 `browser-extension/` 打包目录，不建 `package.json`）：
  - `test/extension/load.cjs`：使用 `node:vm` 创建受控上下文，注入最小 `chrome`/`window`/`document`/`crypto`/`TextEncoder`/`URL`/`btoa` 替身加载原脚本。
  - `browser-extension/background.js` 与 `browser-extension/content/x-tap.js`（MAIN 世界）**零改动**。
  - `browser-extension/content/x-bridge.js`（ISOLATED 世界）仅在 IIFE 末尾追加一行 `if (globalThis.__ASSETRY_EXT_TEST__ === true) { globalThis.__assetryXBridge = { ... }; }`。
  - `test/extension/x-bridge.test.cjs`、`test/extension/background.test.cjs` + `test/extension/fixtures/*.json`（纯手写脱敏最小夹具，无任何真实账号数据）：覆盖 `sha256Hex`、`compareSortIndexDesc`、`findTimelineInstructions`、`unwrapTweetResult`、`extractUserInfo`、`expandTextUrls`、`buildOriginalPhotoUrl`、`extractMediaList`、`parseBookmarkGraphQL`、`verifyEnvelope`（单调 `seq`/Origin/篡改 proof/非书签 URL）以及 `background.js` 的 `normalizePort`、`inferImageExt`、`sanitizeFilenamePart`、`formatTweetNote`、按图拆卡 `<tid>#<n>`、2.4MB `inline_omitted`、批次大小与限流判定。
- `scripts/verify.sh` 升级为 **10 步**（更新 `[x/10]` 标题）：第 10 步检查 `node` 版本并运行 `node --test test/extension/`。

### P0-4：文档口径刷新与 `005` 决策固化
- 更新 `docs/specs/005-ingest-off-main-thread.md`：记录 2026-12-03 拍板（1→A，2→A 且文案统一为「收纳中...」，3→B 并附 `QuitEvent.PreventDefault`、`SessionEnding` 兜底、`Dialog.Message`、`ctrl.quitting` 后移与 `quitConfirmed` 防循环技术备注），状态改为「已拍板，待实现（P1）」。
- 两条代码线合并后再统一刷新 `docs/prd.md`、`docs/progress.md`、`docs/architecture.md`、`AGENTS.md` §2。

---

## Stage 2 并行 Worktree 白名单与路由

| 槽位 | 模型通道 | Worktree / 分支 | 允许修改的白名单 |
|---|---|---|---|
| **BE · 后端与扩展** | `Pi · DeepSeek-V4.1-Flash (max)` | 独立 Worktree (`feat/p0-restore-ext`) | `internal/core/library_pointer.go`（新）、`internal/core/*_test.go`、`internal/core/store.go`、`internal/core/reconcile.go`、`internal/ui/launch.go`（新）、`internal/ui/app.go`（仅上半段 `Run`/`WhenReady`/`pumpOCR`/`rescanLibrary`）、`browser-extension/content/x-bridge.js`（仅末尾测试出口）、`test/extension/**`（新）、`scripts/verify.sh`、`docs/specs/005-ingest-off-main-thread.md` |
| **FE · 原生暖纸 UI** | `Antigravity · Gemini 4 Neon (medium)` | 独立 Worktree (`feat/p0-warm-paper`) | `internal/ui/tokens.go`、`cardpresent.go`、`cardpresent_test.go`、`mainwindow.go`、`notch.go`、`notch_darwin.go`、`notch_other.go`、`onboarding.go`、`banner.go`、`artwork.go`、`internal/ui/app.go`（仅 `lightTheme`/`darkTheme` 与两处 `BackgroundColor`）、`internal/ui/layout_test.go`（新） |
| **Stage 4 独立审查** | `magpie-codex · Kimi-K3.1-Pro (high)` | 只读冷启动 | 仅审合流后全量 diff，产出 `review.md` |

合并顺序：BE 先合入集成分支，FE rebase 后合入（`app.go` 改动区间完全不重叠），再由总控补齐总文档刷新、跑通 `./scripts/verify.sh` 10 步全绿 + 真机 GUI 截图验收。

---

## 什么算做完（Exit Criteria）

- [x] `./scripts/verify.sh` 10 步全绿，贴出真实命令输出与退出码；既有核心测试与第 7/8/9 步守卫全部通过，严禁放宽既有行为断言。
- [x] 新增 core / UI / 扩展单测覆盖：指针原子读写与权限、5 种启动恢复结果（零误建目录）、离线态 `db==nil` 全调用不崩溃、`collapsedNotchWidth`、M6 长文案防挤压、最小窗 860×560 占位完整可见、`test/extension/` 全绿。
- [x] 真机运行 `./bin/assetry` 截图核查：暖纸配色、顶部收起窄药丸与展开暖炭黑刘海、隔离 HOME 下「启动自动恢复主窗」与「失联进离线只读态且零重建目录」完整闭环。
- [x] 提供给秋老师的「真机 Chrome 登录 X 书签联调 3 步手测剧本」。

---

## 已拍板的 4 处细节（2026-12-03 秋老师确认）

1. **刘海面板壳体底色** → **暖炭黑 `#292923`**（与 `claude-redesign.html` 一致，内部卡片/文字/强调色同步改暖色系）。
2. **卡片类型强调色** → **保留按类型分色并统一调为低饱和暖色调**（图片/笔记改为陶土红 `#C66142`，保留 X 蓝 `#1D9BF0`，同步更新 `cardpresent_test.go` 期望色表并标注设计变更）。
3. **启动时上次库路径不可达** → **按 `architecture.md` 8.6 直接进主窗「库离线只读态」**（带重试连接与切换库按钮，全面做 `db==nil` 守卫）。
4. **005 第 2 题文案** → **不带计数**，统一显示「收纳中...」+「取消」按钮。
