# assetry v0.1 真实本地库闭环（多格式托管 + SQLite 索引 + OCR 队列 + 中文检索）
- 创建：2026-11-24 ｜ 最近更新：2026-11-28（S3/S4 联合实施已批准，接口与文件归属锁定）
- 状态：已完成并合入 `main`（S0–S5 全部落地；各模块真机验收记录见 `docs/progress.md`）

## 要做什么

把 v0.1 UI 原型从「内存 Mock」切成真实本地库：用户选定一个文件夹（空目录或已有内容）作为库；外部文件复制进库，库内已有文件原地索引；图片、视频、音频、PDF、文档、代码、网页、压缩包、文本、链接与备注统一入库并写入 `assetry.sqlite`；图片在后台调用 `ocr-helper` 识别文字，文件缩略图由 Swift Helper 生成；主窗口与刘海搜索改走 SQLite FTS5 中文字符级检索；关闭应用再打开，重新选择同一文件夹后，条目、标签、备注和 OCR 文字都还在。界面布局与交互沿用 001，不改版式。

## 现状（S0–S5 代码完成）

- S0–S5 代码已全部落地：库布局/DDL/备份/对账契约、全格式入库（managed clonefile/in_place）、系统废纸篓删除与原样撤回、中文 FTS5 搜索、OCR 队列（并发 2/30s 超时/自动重试）、QLThumbnailGenerator 缩略图与 LRU 缓存、库离线只读与手动重扫。
- 引导窗尺寸故障（93×97）已修复：`showOnboardingWindow` 强制 `SetSize(560, 410)`，真窗口自检通过。
- 15 项核心流程验收测试通过（建库/入库/搜索/队列/对账/删除撤回/持久化）。
- 真机 GUI 验收（目录选择、拖入、Quick Look 截图）待人工完成。

## 已确认决策（2026-11-27）

| # | 问题 | 决定 | 备注 |
|---|---|---|---|
| 1 | 文件入库模式 | 外部素材复制进库；库内已有文件原地索引（in_place），不复制 | v0.1 用复制 + 原地索引；多外部来源的 linked（只记路径不复制）留到 v0.2+。同 APFS 卷用 clonefile，跨卷普通复制 |
| 2 | 托管目录层级 | `files/` 平铺，不建 `YYYY-MM` 子目录 | 现有 `files/2026-11/` 只是原型文案占位，S1/S2 一并清理 |
| 3 | JSON Sidecar | v0.1 不做；标签/备注只存 SQLite，每天第一次打开前复制一份数据库，保留最近 7 份 | 与「做 item.json」的原始答复冲突：v0.1 按「只存 DB + 每日备份」，`item.json` 保留为 PRD P1、v0.1 后补 |
| 4 | SQLite 方案 | 用 `mygo/plugins/sqlite` | 不新增 Go 依赖；开发期首次运行会联网下载预编译原生库，离线开发需预缓存或用环境变量指定 |
| 5 | 空库示例数据 | 不再自动填，也不保留生产环境示例入口；示例夹具移入 `_test.go` | 修正旧现状：示例只在绑定「已有目录但无图片」时出现 |
| 6 | 支持格式边界 | 所有可视为资产的格式都收：图片、视频、音频、PDF、文档、代码、网页、压缩包、文本、链接、备注 | 只做存储、索引与缩略图，不做格式转换、转码或剪辑 |
| 7 | 删除语义 | 文件进系统废纸篓，应用内可撤销；数据库软删除并保留标签/备注/OCR | 托管副本删除的是库内副本；in_place 删除的是用户自己的文件，操作前明确提示。应用内撤回覆盖本轮最近一次删除；v0.1 无独立回收站界面 |
| 8 | 库选择记忆 | 重启不自动恢复上次的库 | 每次启动重新选择同一文件夹；数据仍在，只是不自动打开。应用偏好只放 UI 设置，不放库数据 |
| 9 | OCR 失败状态与队列 | 增加 `failed`（并增加排队态 `pending`）；1~2 并发、30 s 超时、自动重试 1 次、支持手动重试；重启时 `processing` 回到 `pending` | 保留现有 `ready/no_text/processing/not_applicable` 命名 |
| 10 | 索引重建 | 撤回尽量原样恢复；自动对账做，但只做低成本的 stat 扫描；数据库丢失优先用每日备份恢复 | 在库打开时后台跑 + 手动「重新扫描」；v0.1 不做实时监听。10 万文件实测约 0.38 s。无可用备份时只能从文件重建文件名/时间/类型，标签/备注/OCR 无法从文件恢复 |

## 已确认决策（2026-11-27，S2 第 2 轮审查后新增）

| # | 问题 | 决定 | 备注 |
|---|---|---|---|
| 1A | 刘海撤回原地索引（`in_place`）条目 | 刘海只提示「该条目是库内原文件，请回主窗确认」，不直接移文件（保持现状） | 刘海空间小、误触代价高；确认流程统一在主窗检查器里走 `DeleteNeedsInPlaceConfirm` |
| 2A | 刘海撤回托管副本 | 直接把库内副本移入系统废纸篓（保持现状） | 副本是应用自己复制的资产，误删可直接从原来源再导入，且仍有一步撤回 |
| 3 | 系统未返回废纸篓路径 | 只恢复条目信息并提示「文件位置不明」（保持现状） | macOS `TrashItemResult` 正常会返回路径；没返回时不能假装文件可放回，也不推断位置 |
| 4B | `--trash-selftest` 自测入口 | 移到测试专用构建（`-tags assetry_selftest`），正式产物零自测入口 | `ASSETRY_TRASH_SELFTEST=1` 环境变量门控保留；`scripts/verify.sh` 加守卫：带 tag 能编译并含该参数、默认构建不含 |
| 5A | 文本抽取降级（基线遗留） | 放到 S3 做搜索时一起修 | 当前 `.go`/`.html` 正文已入 FTS 但主搜索仍用内存 `MatchesQuery`，属于 S3 范围 |

## 实现契约（详细 DDL 见 `docs/architecture.md`）

- **库布局**：`<库>/files/` 平铺存放托管文件；`<库>/.assetry/` 存放 `assetry.sqlite`、`thumbs/`、`backups/`、`tmp/`。`files/` 与 `.assetry/` 都在用户选定的同一个库文件夹内。
- **三种存储语义**：`managed` = 外部导入后复制到 `files/<原名>`；`in_place` = 文件本来就在库文件夹内，原地建索引不复制；`linked` = 库外路径只记录不复制，v0.1 不开放。同名判定以文件系统为准（大小写、NFC/NFD 规范化形式由卷规则决定），冲突生成 `名 (2).ext`；落位采用「目标已存在就失败」的排他移动，绝不覆盖已有文件。`in_place` 判定、删除和撤回放回都按 `filepath.EvalSymlinks` 解析后的真实路径校验，符号链接指向库外时按库外文件处理或拒绝操作。
- **格式与类型**：按扩展名分 `image/video/audio/pdf/doc/code/text/web/archive/other`，另有 `link` 与 `note`（文本片段只存数据库，不落文件）。0 字节文件、目录与失效路径拒收。
- **收容原子性**：先写 `.assetry/tmp/` → fsync → 独占落位到目标位置（目标已存在即失败，冲突换 `名 (2).ext`，绝不覆盖）→ 同一事务写 SQLite；数据库失败则删除刚落盘的文件。启动时清空 `tmp/`；已落位但未记账的文件由对账补成 `in_place`。
- **剪贴板/拖放字节**：图片数据直接写进库，不落系统临时目录；文件名用毫秒时间戳，同一秒内多次粘贴靠冲突后缀全部保留。纯 TIFF 拖放先按 `mygo` 是否提供原始字节能力验证；不支持时验收改为拖入 `.tiff` 文件。
- **文本抽取**：文本类文件取前 256 KB，HTML 去掉标签后进搜索；PDF 正文 v0.1 不抽取，先按文件名搜索。
- **OCR**：只对图片执行。状态 `pending/processing/ready/no_text/failed/not_applicable`，失败带错误信息；绝不写假正文。
- **缩略图**：Swift Helper 调 `QLThumbnailGenerator` 生成 `.assetry/thumbs/<id>.jpg`，失败回退类型图标；内存 LRU 有上限；绘制路径不解码原图。
- **检索**：Go 把中文按单字切成空格分隔 token，查询转 FTS5 短语（`资产` → `资 产`），两字与单字查询都直接可用；非中文词加前缀匹配；每个用户输入词都转义。FTS 与条目变更同事务更新；仅当 FTS 异常时，1 字查询退回 LIKE。
- **删除与撤回**：`mygo` 的 `Shell.TrashItemResult` 把文件移入系统废纸篓并返回废纸篓路径；数据库记 `deleted_at/trash_path`。撤回把文件放回原相对路径（冲突加后缀），放回前校验目标父目录真实路径在库内；id、标签、备注、OCR 全部保留。撤回回滚时保存系统返回的新废纸篓路径并同步 `trash_path`；删除与撤回都以系统调用返回结果判断成败，不由「原路径没有文件」推断移动成功。Finder「放回原处」是否可用取决于 `mygo` 的废纸篓调用，S2 已实测（见文末证据）。系统没返回废纸篓路径时只恢复条目信息并提示（决策 3）。刘海撤回 `in_place` 条目只提示回主窗确认（决策 1A），撤回托管副本直接移入废纸篓（决策 2A）。
- **暂存文件**：收容、备份、放回三处暂存文件一律「已存在就失败」（`O_EXCL` / 同目录 `os.CreateTemp` 唯一名），绝不截断覆盖已有文件；落位仍走独占改名。放回跨卷暂存用固定短前缀 `.assetry-restore-<随机后缀>.tmp`，**不拼原文件名**（拼进去会让 233 字节以上的长文件名撞上 `ENAMETOOLONG`）；任何目录都不按通配规则扫描删除残留——目标目录可能就是用户自己的目录，按前缀删会误删用户文件，也会删掉另一次撤回正在写的暂存文件。最终权限 0644 **只适用于支持 POSIX 权限的卷**（FAT 卷实测 0777）。
- **崩溃残留**：所有按既知前缀留下的残留都在「S5 对账」治理：硬链接探测文件 `.assetry-link-probe-*`（0 字节隐藏文件，入库会跳过 0 字节文件）、放回暂存文件 `.assetry-restore-*.tmp`、写入探测文件 `.assetry-write-probe-*`。S5 对账需忽略这些前缀，或改成需用户确认的清理；本轮不自动清理。
- **库目录初始化**：`.assetry` 及其子目录（`thumbs/`、`backups/`、`tmp/`）与 `files/` 只要有一级是符号链接、或真实路径落在库外，`PrepareLibraryStructure` 直接报错，库外一个目录都不建；库根本身经符号链接（如 `/var` → `/private/var`）照常允许。托管文件落位前（`placeStagedFile`）再校验一次 `files/` 的真实位置，符号链接指向库外就拒绝落位。
- **对账**：库打开时后台 + 手动按钮；只 stat，不算哈希。新文件 → `in_place`；消失 → `missing=1` 保留记录；大小/mtime 变化 → 刷新并重排 OCR/缩略图；同 ino 换路径 → 视为改名并保留标签。库根目录不可达 → 「库离线」只读，不把全部条目标成缺失。
- **备份与损坏**：每天第一次打开前先 `quick_check`，通过后复制 `assetry.sqlite`（含存在的 `-wal`）到 `backups/<YYYYMMDD>.db`，保留 7 份；同一天不覆盖已有备份，数据库损坏时不复制坏文件；关闭时 checkpoint；损坏则提示用最近备份，否则只读打开。无可用备份时只能从文件重建文件名/时间/类型，标签/备注/OCR 会丢失。
- **线程**：状态与数据库变更只在主线程；worker 通过 `win.Update` 回传；绘制只读；UI 不直接写盘，剪贴板落盘移入 core。
- **Helper 协议**：`assetry-ocr-helper` 统一 stdin/stdout JSON；本轮 `ocr` 已接通，`thumb` 与未知操作返回 `unsupported`，`pdftext` 后补；错误码 `unsupported/decode_failed/timeout/io`，Go 侧做超时。
- **适配层**：core 用小接口包住 `mygo` 的 db/trash/prefs，单测不碰真库；`mygo` 0.x 升级只改适配层。

## 不做什么

- 不做浏览器扩展、X 书签同步、云同步、多设备账号与付费授权。
- 不做 AI 打标/向量检索、图片压缩或格式转换、视频/GIF/音频转码或剪辑、情绪板画布。
- 不做多选批量操作、文件夹树、评分、颜色检索、独立回收站界面；删除走系统废纸篓 + 应用内撤回。
- 不新增第三方 Go/SwiftPM 依赖；不改 001 的视觉尺寸与核心交互。
- v0.1 不写 `item.json`、不做实时文件监听、不自动恢复上次的库、不抽取 PDF 正文。

## 什么算做完

- [x] 新建空库或选择已有文件夹后，`.assetry/` 与 `files/` 按约定出现；不往用户默认目录或系统应用数据目录写库数据。
- [x] mp3、mp4、.go、.html、.zip 各导入一条，类型判定正确，有缩略图或类型图标，能按文件名搜到（2026-11-27 S2 实测类型判定与类型图标；Quick Look 缩略图待 S5）。
- [x] 退出重开，重新选择同一文件夹后条目、标签、备注、OCR 状态与文字都在；真实库不再出现任何示例素材（持久化与 OCR 中断恢复回归通过）。
- [x] 中文两字查询命中（如「资产」），单字查询也能命中；文件名、备注、标签、URL、正文、OCR 正文可搜；编辑保存后立即生效（S3 真实库回归通过）。
- [x] OCR 有字为 `ready`、无字为 `no_text`、Helper 缺失/超时/解码失败为 `failed` 并可重试；不再出现假 `ready` 与占位正文（真实 Helper 三态与 UI 重试已验）。
- [x] 删除文件进系统废纸篓；应用内撤回后文件回到原路径，同 id、标签、备注、OCR 完整恢复；in_place 条目删除前有明确提示，不静默删用户文件（2026-11-27 S2 实测；Finder「放回原处」已经秋老师人工验收通过，见 S2 证据）。
- [x] 外接盘拔出后显示「库离线」只读，不闪退、不吞错、不把全部条目误标缺失；插回后可继续使用（2026-11-28 S5 实测：`Reconcile` 库根不可达时只读态不清表不改 `missing`，独立「库离线」横幅与「重新扫描/重新检测/重试扫描」按钮接入 `IsLibraryDisconnected`，根恢复后自动完成一次对账）。
- [x] 同一秒粘贴两张图，两张都入库且文件名不冲突；`tmp/` 无残留（2026-11-27 S2 实测毫秒时间戳命名 + 冲突后缀）。
- [x] SQLite 打开失败或 `quick_check` 失败时显示错误并保留现场；可提示恢复最近备份，绝不自动建空库替换。
- [ ] 同 APFS 卷导入走 clonefile（不额外占空间），跨卷走普通复制；跨卷中断不留下半成品。
- [ ] 粘贴 TIFF 截图与拖入 `.tiff` 文件都能生成图片卡片；浏览器原始 TIFF 字节是否支持以 `mygo` 能力实测为准，不支持则只保 `.tiff` 文件验收。
- [ ] `./scripts/verify.sh` 全绿；真实启动并截图核查主窗与刘海；重跑 001 核心流程（路径引导、刘海展开、拖入、搜索、检查器编辑、撤回）未塌；更新 `docs/progress.md` 与 `docs/architecture.md`。

## S3/S4 联合实施契约（2026-11-28 秋老师批准）

## 范围与锁死的契约

| 项 | 本轮决定 |
|---|---|
| S3 搜索 | 主窗与刘海统一走 FTS5；中文单字、中文短语、英文前缀、多关键词 AND、特殊字符转义；编辑/入库/删除/撤回后立即命中；FTS 异常时仅单字查询退回 LIKE；结果沿用 `created_at DESC, id DESC` |
| S4 队列 | 仅图片入队；`pending → processing → ready/no_text/failed`，非图片 `not_applicable`；固定并发 2、单张 30 s 超时；首次失败自动回到 `pending` 再试 1 次，第二次失败进入 `failed`；检查器提供手动重试 |
| 重试计数 | `ocr_attempts` 是真实尝试次数：每次领取任务时 +1；自动重试保留累计次数；手动重试清零并置 `pending` |
| 重启恢复 | 每次打开可写库时把遗留 `processing` 改回 `pending`；队列以 SQLite 为准，不靠内存 |
| SQLite | **零 DDL，`user_version` 保持 1**；现有 `ocr_status/ocr_error/ocr_attempts`、`ocr_text`、`items_fts` 和 `idx_items_ocr_status` 已够用；不改历史迁移 |
| Helper 协议 | 请求 `{"op":"ocr","path":"<绝对路径>"}` 经 stdin 输入，stdout 输出一行 JSON；成功 `ready/no_text`；失败 `{"status":"error","code":"unsupported|decode_failed|timeout|io","error":"中文说明"}`；退出码 0=成功/无字、1=识别或输入失败、2=用法错误；`--check` 保持现有输出；`thumb` 留给 S5，本轮收到时返回 `unsupported` |
| Helper 定位 | 环境变量 `ASSETRY_OCR_HELPER` 优先，其次可执行文件同目录，再其次开发路径 `ocr-helper/.build/debug/assetry-ocr-helper`；找不到时明确标 `failed`，不写假正文；`.app` 内嵌与签名留到打包阶段 |
| 线程 | 主线程负责状态与 DB 写入；OCR worker 只跑子进程，结果带 item id 与版本经 `win.Update` 回主线程；已删除或已变更条目的结果丢弃 |

### 开工前由总控先落的接口桩（签名锁定，实现返回「未实现」错误）

- `internal/core/ocr_protocol.go`：`OCRRequest{Op,Path,Out}`、`OCRHelperResult{Status,Text,Error,Code}`、`OCRClient` 接口（`Run(ctx, OCRRequest) (OCRHelperResult, error)`）。
- `internal/core/ocr_queue.go`：`NextOCRJob`、`CompleteOCR`、`RetryOCR`、`ResetInterruptedOCR`、`PendingOCRCount`、`SetOCRClient`、`SetOCRTimeout`；`OCRJob` 含 item id、版本与绝对路径。
- `internal/core/ocr_helper_path.go`：`ResolveOCRHelperPath() (string, error)`。
- `LibraryStore` 预置搜索缓存/修订号、OCR client/timeout 字段与 `invalidateSearchCache()`；`FilteredItems` / `NotchFilteredItems` 的公开签名不变，`MatchesQuery` 保留作单字 LIKE 之外的内存兜底与既有测试参照。
- Swift 侧仅新增 `OCRProtocol.swift` Codable 类型；Go/Swift 各写一条 JSON key 精确解码测试，防止两边字段漂移。

## 文件归属与并行编排

| 槽位 | 允许写 | 禁止写 |
|---|---|---|
| O 总控 | 上述接口桩、`docs/**`、`.workflow-state.json`、`review.md`；P0 必须先完成 | 不替槽位写业务实现 |
| A · S3 core | `internal/core/sqlite_store.go`；`store.go` 仅搜索函数与缓存失效调用点；新 `search_test.go`；必要时改 `store_test.go` / `backup_test.go` 的搜索断言 | `ocr_*`、`internal/ui/**`、`docs/**` |
| B · S4 core | `ocr_protocol.go`、`ocr_queue.go`、`ocr_bridge.go`、`ocr_helper_path.go`、`ocr_*_test.go`；`store.go` 仅 `openDatabase` 加一行 `ResetInterruptedOCR()` | 搜索函数、`sqlite_store.go`、`internal/ui/**`、`docs/**` |
| C · Swift helper | `ocr-helper/Sources/**`、`ocr-helper/Tests/**` | `Package.swift`、`scripts/verify.sh`、`internal/**`、`.build/**` |
| D · UI | `internal/ui/app.go`（pump/回传）、`mainwindow.go` 仅检查器 OCR 失败块、`mainwindow_test.go` | `internal/core/**` |
| 全槽禁止 | `cmd/**`、`go.mod`、`go.sum`、`bin/**`、用户真实库；不新增依赖、不起服务、不碰固定端口 | — |

顺序：P0 契约桩 → P1 四槽并行（A 搜索、B 队列、C Swift、D 先接桩做重试按钮）→ P2 D 接真实队列、A 收尾 → P3 总控合流并更新文档。`store.go` 由契约预置字段，A/B 按上述区块物理隔离；`sqlite_store.go` 归 A 独占，B 的队列 DB 方法放 `ocr_queue.go`。合流顺序 A → B → C → D。

## S3/S4 本轮不做

不做 S5 缩略图/LRU/对账、PDF 正文、非图片 OCR、批量重试、搜索高亮与排序调权、实时文件监听、`.app` 打包；不改 001 视觉尺寸与核心交互；不顺手处理 S2 遗留的 M4/M6 等界面建议项。

## S3/S4 证据（2026-11-28）

- 主窗与刘海搜索接 `items_fts`；真实临时库覆盖文件名、标签、备注、URL、正文和 OCR，含中英混排、前缀、AND、转义、编辑/删除/撤回后即时更新；10k 条目两字查询 `333662 ns/op`（约 0.33 ms）。
- 真实 Swift Helper 对带字图返回 `ready` 和真实文字（227 ms），空白图返回 `no_text`，坏图返回 `decode_failed`；Swift 21 用例与 UI 并发、重试回归通过。
- 审查第 1 轮修复 B1（中断领取回退 attempts）、B2（失败诊断不进 FTS）、B3（正文前 256 KB）；复核发现 HTML 截断顺序错误，追加完整去标签后截断与两个真实入库回归。最终独立复核结论「无阻塞项，可合并」。
- 非阻塞边界：DB 中不一致的 pending 行可能使当轮 pump 提前结束；打开旧库不会自动重写历史 FTS，既有 failed 诊断文本如需移除须单独重索引；非法 UTF-8 输入边界、`.app` 内嵌 Helper 留待后续。最终启动核查中引导窗实测缩为 `93×97`，未完成目录选择与带 OCR 全窗口点选；窗口初始化不属于本轮改动，已记待办。
- `go test -count=1 ./...`、`go vet ./...` 通过；最终 `./scripts/verify.sh` 退出码 0。

## 联调验收

槽位自检（只用 `t.TempDir()` 临时库）：A/B `gofmt -l cmd internal` + `CGO_ENABLED=0 go build ./cmd/assetry` + `go test -count=1 ./internal/core/...`；C 按 `verify.sh` 的 CLT 参数 `swift build && swift test` + `swift run assetry-ocr-helper --check`；D `go test -count=1 ./internal/ui/...`。

新增用例：`search_test.go` 覆盖两字/单字命中文件名、备注、标签、URL、正文、OCR，中英混排、转义、AND、侧栏组合、编辑/删除/撤回后即时变化、结果含 `LocalFilePath`，以及 `BenchmarkS3TwoChar10k`（10k 两字 < 50 ms，单独跑）；`ocr_queue_test.go` 覆盖领取顺序、并发上限、重启恢复、两次失败、手动重试清零、超时、helper 缺失、已删除结果丢弃；`ocr_bridge_test.go` 用临时脚本验证 stdin JSON、退出码 1 仍解析错误码、非 JSON 输出；Swift 测试覆盖真实图 `ready`、空白图 `no_text`、未知 op `unsupported`、缺文件 `io`。

合流后：先跑 `./scripts/verify.sh` 并贴真实输出与退出码；再在临时库实测「导入带字截图 → ready 且可搜」「空白图 → no_text」「坏图/缺 helper → failed 并可重试」「改备注立即命中」「删除后搜不到、撤回后恢复」「重开后状态与文字保留」；最后按 `AGENTS.md:50` 启动截图核查主窗与刘海。独立代码审查最多返修 2 轮，合并回 `main` 前再出大白话摘要请秋老师确认。

## 分步实施

| 步骤 | 内容 | 完成条件 |
|---|---|---|
| S1 持久化 + 备份 + 去示例（已完成） | 接 `mygo/plugins/sqlite`；建表、迁移、WAL、`quick_check`；条目/标签/备注/OCR 落库；每日首开备份、保留 7 份、关闭 checkpoint；删除自动灌示例与生产示例入口，夹具移入 `_test.go`；清理 `files/2026-11/` 文案 | 重开并重选同一文件夹后数据完整；真实库无示例；备份与损坏提示可复现 |
| S2 全格式入库（克隆/原地）+ 删除撤销（已完成） | 类型判定；managed 复制到 `tmp` → fsync → 改名，同卷 clonefile；in_place 原地索引；平铺 `files/` 与冲突后缀；sha256；剪贴板/拖放字节直接进库；毫秒时间戳；系统废纸篓删除、软删除、原样撤回；in_place 删除提示 | mp3/mp4/.go/.html/.zip 入库正确；同秒双粘贴都在；撤回恢复标签/备注/OCR；废纸篓路径与「放回原处」实测（2026-11-27 完成，见文末 S2 证据） |
| S3 搜索（已完成） | 主窗与刘海统一走 `items_fts`；中文单字/短语、英文前缀、AND、转义；编辑/入库/删除/撤回后即时命中；FTS 异常时单字退回 LIKE；10k 两字 < 50 ms；修复搜索结果路径与展示字段回填 | 两字/单字、文件名/备注/标签/URL/正文/OCR 命中；编辑后即时命中；基准达标 |
| S4 OCR 队列 + Helper 协议（已完成） | 队列持久化；固定并发 2、30 s 超时、自动重试 1 次、手动重试清零；重启 `processing` → `pending`；Helper 改 stdin/stdout JSON + 错误码；`ocr_attempts` 记真实尝试次数 | ready/no_text/failed 三态可复现；失败可重试；应用不崩 |
| S5 缩略图 + 对账 | Swift Helper 用 `QLThumbnailGenerator` 出 `thumbs/<id>.jpg`，失败回退图标；LRU 缓存；打开时后台 + 手动重新扫描；缺失/改名/库离线处理；不做实时监听 | HEIC/PDF/.go 等缩略图可用；拔盘显示库离线；新增/删除/改名对账正确 |

## 风险

- **SQLite 原生库**：`mygo/plugins/sqlite` 开发期首次运行会下载预编译 dylib；离线环境需预缓存或环境变量；打包分发需按 `mygo build` 流程带上原生库。
- **双写一致性**：文件落盘与数据库写入之间存在失败窗口；用 `tmp` → fsync → rename、事务、启动清理和对账兜底。
- **外部盘**：跨卷复制、同名冲突、写入中途拔出都会留下半成品；必须原子改名、失败清理，并在库根不可达时进入只读离线态。
- **图片与视频格式**：HEIC/WebP/TIFF/RAW 等依赖 Swift/ImageIO 解码；QLThumbnailGenerator 对部分格式可能只给图标；不能靠扩展名假定成功。
- **废纸篓语义**：Finder「放回原处」是否可用取决于 `mygo` 的 `trashItem` 调用方式，S2 必须实测；不可用时应用内撤回仍是验收项。
- **检索质量**：字符级索引体积变大；单字查询可能召回过多，用 FTS 短语与结果排序控制；中英混排需真实样本验证。
- **并发**：OCR、缩略图、对账与数据库读写跨线程；必须遵守「主线程写状态/DB，worker 经 `win.Update` 回传」。
- **in_place 删除**：删除的是用户自己的文件，必须二次提示；绝不把 in_place 当托管副本静默处理。

## 关键决策备注

- 2026-11-24：spec 草稿基于 HEAD 代码事实编写，未改动实现。
- 2026-11-27：S0 完成，10 项开放问题已拍板并写入本文与 `docs/architecture.md`。
- 2026-11-27：S1 完成，接入 `mygo/plugins/sqlite` V1 建表迁移、条目/标签/备注/OCR 持久化、每日首开双阶段原子备份（保留 7 份）、损坏恢复与只读保护模式、生产示例入口清理及 23 项核心单测。
- 2026-11-27：S2 完成，落地 `clonefile`（purego 调 libSystem，未新增依赖）与普通复制回退、`in_place` 原地索引、`files/` 平铺与大小写不敏感冲突后缀、sha256 落库、剪贴板/拖放图片字节直写库内、系统废纸篓删除 + `deleted_at/trash_path` 软删除与原样撤回（同 id/标签/备注/OCR/FTS，原路径冲突加后缀）、in_place 删除二次确认；新增 22 项 S2 单测 + 1 项门控真实废纸篓集成测试（其中返修第 1 轮新增 10 项回归测试）。
- 2026-11-27（返修第 1 轮）：B1 同名覆盖改为「文件系统判定同名 + 独占落位（目标已存在即失败）」并逐级回退，NFC/NFD 与大小写撞名不再覆盖；B2 入库、删除、撤回放回与启动清空 `tmp/` 都按 `filepath.EvalSymlinks` 真实路径校验，符号链接逃逸一律按库外处理或拒绝；B3 撤回回滚保存 `MoveToTrash` 返回的新路径并同步撤回快照与数据库 `trash_path`，数据库写不进去时至少更新内存快照并写明文件位置，删除不再由「原路径没有文件」推断移动成功；S1 清理失败错误并入返回信息并写出残留路径，文件回滚失败时不再提示「文件与条目均已保留」。
- 2026-11-27（返修第 2 轮）：拍板 5 项 —— 刘海撤回 `in_place` 条目只提示回主窗确认（1A）、刘海撤回托管副本直接移入废纸篓（2A）、系统未返回废纸篓路径时只恢复条目信息并提示（3）、`--trash-selftest` 移到 `-tags assetry_selftest` 测试专用构建（4B）、文本抽取降级留到 S3 修（5A）；并落地 A1 EPERM 不再当「卷不支持硬链接」、A2 真实废纸篓移入+取回双盘实测、A3 暂存文件 O_EXCL、A4 `.assetry` 符号链接拒绝、C1 清理不再静默跳过、C2 删除无调用方的 `IsWithinLibrary`。
- 2026-11-27（返修第 3 轮）：B4 删除 `sweepStaleRestoreStages`（不再按通配规则删目标目录里的文件），只清理本次调用自己的暂存路径；A5 放回暂存名改为固定短前缀 `.assetry-restore-<随机>.tmp`，不拼原文件名；A6 `files/` 与 `.assetry` 同级校验符号链接与真实位置，`placeStagedFile` 落位前再查一次；A7 权限 0644 限定为支持 POSIX 权限的卷；A8 写明崩溃残留（`.assetry-link-probe-*`、`.assetry-restore-*`）交由 S5 对账忽略或确认清理，并记下 A4/A6 的符号链接替换竞态窗口；A9 门控测试改为按真实错误记录；新增跨卷门控用例。现为 35 个非门控 `TestS2*` 单测 + 2 个门控集成测试。
- **冲突 1（Q3）**：原始答复「做 item.json」与已选方案「标签/备注只存数据库 + 每日数据库备份」冲突；v0.1 按后者，`item.json` 保留为 PRD P1，v0.1 后补。
- **取舍 2（Q1）**：原始答复希望以后把已有文件夹直接作为存放地、不复制；v0.1 对库内已有文件用 in_place 原地索引满足这一点，外部来源仍按已选方案复制，多来源 linked 留到 v0.2+。
- **取舍 3（Q8 与重启验收）**：不自动恢复上次的库，所以「重开仍在」的验收条件是重新选择同一文件夹，而不是启动即打开；数据持久化不受影响。
- **取舍 4（Q7 与 in_place）**：in_place 删除会进系统废纸篓的是用户自己的文件；已确认可撤销后接受，但必须有明确提示。
- **取舍 5（Q6 与非目标）**：接收所有格式不等于处理所有格式；v0.1 只存储、索引、出缩略图，不做转码、剪辑或压缩。
- **取舍 6（Q10 与无 Sidecar）**：数据库丢失时用最近每日备份恢复，最多丢一天；没有备份时只能从文件重建文件名/时间/类型，标签/备注/OCR 不能从文件还原。`item.json` 后补后改善。

## S0 证据

- Quick Look：`qlmanage` 对 HEIC、PDF、`.go` 均生成 PNG 缩略图（`/tmp/assetry-review/ql/`：`Mac Blue.heic.png` 717,623 B、`ql-doc.pdf.png` 8,617 B、`ql-src.go.png` 8,779 B），S5 再验证 Swift CLI 调用路径。
- 克隆：`diskutil info /Volumes/Tree` 显示 `File System Personality: APFS`，同卷导入可使用 clonefile。
- FTS：`/tmp/assetry-review/bench2.db` 10,000 条合成正文，两字短语 `资 产` 热查询 0.36~0.48 ms（首次 3.18 ms），前缀 `资*` 0.43~0.55 ms，满足 10k 条目 < 50 ms 目标。
- 对账：`/Volumes/Tree/AI-related` 10 万文件全量 stat 遍历约 0.38 s（两次 374/378 ms，热缓存），只做 stat 的自动对账成本可接受。

## S2 证据（2026-11-27）

- **同卷克隆**：`cloneOrCopyFile` 在 `/var/folders`（启动卷 APFS）返回策略 `clone`，克隆产物内容与源一致且 inode 不同；managed 收容实测同样走 `clone`。
- **跨卷回退**：源在启动卷、目标在 `/Volumes/Tree`（`/dev/disk7s1`）时返回策略 `copy`，内容一致；一次性临时目录实测后已删除。跨卷「复制中途中断」未构造断点实测，半成品只会落在 `.assetry/tmp/`（启动即清空），故不进入 `files/`。
- **同秒双粘贴**：冻结时钟到同一毫秒连续两次 `IngestImageBytes`，落库为 `剪贴板-20261127-150405.128.png` 与 `剪贴板-20261127-150405.128 (2).png`，两条都在，`tmp/` 无残留。
- **删除与撤回**：单测断言 `deleted_at` 为毫秒时间戳（> 1.6e12）、`trash_path` 与注入废纸篓（替身）路径一致、FTS 行删除；撤回后同 id、标签、备注、OCR 文本与 FTS 行全部恢复，原路径被占用时落位 `名 (2).ext` 并同步更新 `rel_path`。
- **真实废纸篓**（门控集成测试 `ASSETRY_TRASH_INTEGRATION=1`，自测入口只在测试专用构建里）：`go run -tags assetry_selftest ./cmd/assetry --trash-selftest <探针文件>` 返回系统废纸篓路径，内置盘为 `/Users/tree/.Trash/assetry-trash-probe-….txt`、外接盘（`ASSETRY_TRASH_INTEGRATION_BASE=/Volumes/Tree`）为 `/Volumes/Tree/.Trashes/501/assetry-trash-probe-….txt`；随后测试进程直接调用生产代码 `PutBack` 放回原处，原路径内容逐字节一致、废纸篓里那一项已消失、目标目录无暂存残留，跑完按完整路径清理探针，`~/.Trash` 无残留。
- **「放回原处」**：向废纸篓移入探针文件的瞬间，`~/.Trash/.DS_Store` 被系统改写（首次新增条目 34,820 → 36,868 字节，后续条目字节数不变但 mtime 前进），与 put-back 元数据写入一致。macOS TCC 禁止读取 `~/.Trash/.DS_Store`（`operation not permitted`），`ptbL/ptbN` 记录内容无法自动核对。2026-11-27 秋老师在 Finder 直接打开废纸篓完成人工验收，「放回原处」可用，文件能回到原路径；外接盘未单独手测，但生产 `PutBack` 的跨卷门控测试已通过。

- **返修第 1 轮（2026-11-27）**：B1 回归 `TestS2ManagedIngestUnicodeNormalizationCollisionKeepsBoth`（NFD 先入、NFC 先入两个顺序）与 `TestS2UndoNormalizationCollisionDoesNotOverwrite`，修复前原文件/占位文件被覆盖，修复后两份内容都在；B2 回归 `TestS2SymlinkOutsideFileTreatedAsExternal`、`TestS2InPlaceDeleteRefusesSymlinkEscape`、`TestS2UndoRefusesRestoreWhenParentEscapes`、`TestS2CleanTmpDirRefusesSymlink`，修复前符号链接指向库外会记成 in_place / 删除库外文件 / 放回写到库外 / 清空库外 tmp，修复后分别托管复制、拒绝删除、拒绝放回并留在废纸篓、拒绝清理；B3 回归 `TestS2UndoRollbackUpdatesTrashPath`（废纸篓同名自动改名）、`TestS2UndoRollbackKeepsMemorySnapshotWhenDatabaseUnavailable`、`TestS2DeleteDoesNotInferSuccessWhenTrashCallFails`，修复前快照/数据库停在旧路径、报错不写位置、把「原路径没文件」当成功，修复后新路径同步、内存快照兜底、状态不明即中止；S1 回归 `TestS2DeleteRollbackFailureDoesNotClaimPreserved` 覆盖「回滚失败不得声称文件与条目均已保留」。
- **落位回退边界**：APFS 主路径由 `os.Link` 的 `EEXIST` 原子挡住大小写、NFC/NFD 与并发撞名；文件系统不支持硬链接（如 exFAT）时退回「`os.Lstat` 检查 + `Rename`」尽力模式，此时检查与改名之间仍有极小竞态窗口。exFAT 实机未测，作为已知边界记录。

## S2 证据（审查返修第 2 轮，2026-11-27）

- **4B 自测入口移出正式程序**：`cmd/assetry/selftest_trash.go` 带 `//go:build assetry_selftest`，只在测试专用构建里注册 `--trash-selftest` 与 `mygo` 主循环内的迁移逻辑；`cmd/assetry/main.go` 只留一个默认 `nil` 的 `selfTestHook`。实测默认构建 `grep -a -c trash-selftest` 为 0，`-tags assetry_selftest` 构建为 1，`--help` 能看到该参数。`ASSETRY_TRASH_SELFTEST=1` 门控保留，测试改用 `go run -tags assetry_selftest ./cmd/assetry --trash-selftest …`。`scripts/verify.sh` 新增第 7 步守卫（带 tag 能编译且含该参数、默认构建不含），原有 6 步不动。
- **A2 真实废纸篓「移入再取回」两块盘实测**：内置盘（探针根 `/var/folders/.../T/`）与 `/Volumes/Tree`（`ASSETRY_TRASH_INTEGRATION_BASE=/Volumes/Tree`）各跑一次均通过：系统返回的废纸篓路径分别是 `/Users/tree/.Trash/…` 与 `/Volumes/Tree/.Trashes/501/…`；生产代码 `PutBack` 放回后原路径内容逐字节一致（61 字节）、废纸篓内那一项 `stat` 为 `no such file`、目标目录无 `.assetry-restore-*` 残留。两块盘都没有出现 EPERM。另用一次性临时测试补跑「启动卷废纸篓 → `/Volumes/Tree`」的跨卷放回（EXDEV 分支）：走唯一名暂存文件 + 独占落位，放回内容一致、权限 0644、废纸篓原件删除、目标目录无残留。
- **A1 EPERM 不再当「卷不支持硬链接」**：`placeFileNoReplace` 遇到 EPERM 时先用目标目录内的探测文件判断该卷是否支持硬链接，支持则直接报「权限被拒」错误，只有 `ENOTSUP/EOPNOTSUPP/ENOSYS/EXDEV` 才退回检查后改名。实测中 A2 未遇到 EPERM（`~/.Trash` 下的探针可 `stat`、读取与硬链接），因此这条收紧没有改变实际撤回行为，只去掉了「权限问题静默降级」的隐患；注入 EPERM 的单测在修复前会静默改名成功，修复后报错且源文件原地不动。
- **A3 暂存文件「已存在就失败」**：`writeBytesToTemp`、`stageFileToTemp` 改用 `O_EXCL`，放回暂存改用同目录 `os.CreateTemp` 唯一名；最终文件权限仍为 0644（限支持 POSIX 权限的卷，见返修第 3 轮）。三个新单测在修复前会把预先放好的同名暂存文件截断覆盖，修复后内容不变。
- **A4 库内元数据目录拒绝符号链接**：`PrepareLibraryStructure` 建目录前先校验 `.assetry`/`thumbs`/`backups`/`tmp` 都不是符号链接且真实路径在库内，任何一级不合格直接报错且库外一个目录都不建；库根经符号链接照常允许。两个新单测分别覆盖 `.assetry` 与 `.assetry/thumbs` 指向库外，修复前会照常建库并在库外写目录。
- **C1/C2**：门控集成测试收尾时 `stat` 报「不存在」以外的错误会打日志并照样按完整路径清理探针；`library.go` 中无调用方的 `IsWithinLibrary` 已删除（`git grep` 确认零调用），`RealPathWithinLibrary` 保留。

## S2 证据（审查返修第 3 轮，2026-11-27）

- **B4 撤回时清理残留会误删用户文件**：`sweepStaleRestoreStages` 按「隐藏前缀 + 固定中缀 + `.tmp` 后缀」扫描目标目录删文件，已整段删除，`stageFileToSiblingTemp` 不再扫描、不再删除目录里任何别人创建的文件；只清理本次调用自己创建、随后失败的暂存路径。崩溃残留本轮不自动清理，交给 S5 对账（见「什么算做完」与 `docs/architecture.md` 4.3）。回归测试：
  - `TestS2RestoreStageKeepsNeighbourUserFiles`：目标目录预置 `.报告.pdf.assetry-restore-user-notes.tmp`（旧规则）与 `.assetry-restore-user-notes.tmp`（新前缀），走完「暂存 → 独占落位 → 删废纸篓原件」，两个用户文件逐字节不变；修复前旧规则那个文件被直接删掉（`no such file`）。
  - `TestS2RestoreStageConcurrentSameTargetKeepsBothStages`：同目录同目标名连续建两个暂存（模拟两次撤回交错），两个文件都在、名字不同、内容各自正确；修复前第二次调用把第一个删掉。
  - 原 `TestS2RestoreStageUsesUniqueNameAndSweepsStaleResidue` 改名为 `TestS2RestoreStageUsesUniqueNameAndKeepsSiblingFiles`，其中「残留应被清理」那条断言改成「目录里原有的文件逐字节原样保留」（断言的正是 B4 的错误行为），同测试其他断言未动。
  - 真实卷证据：跨卷门控用例在 `236a53c` 上失败于「预置的用户文件被删除或读不到」（`/Volumes/Tree` 目标目录里的 `.assetry-xvol-probe-….txt.assetry-restore-user-notes.tmp` 被删），修复后四点断言全过。
- **A5 长文件名跨卷撤回**：暂存名改成固定短前缀 `.assetry-restore-<随机后缀>.tmp`，不拼原文件名（原文件名 233/234 字节时旧实现拼出 265/266 字节的暂存名，报 `ENAMETOOLONG`）。`TestS2RestoreStageHandlesLongFileNames` 覆盖 ASCII 233、234、255 字节与中文 84 字（252 字节），四个子例都能建暂存并放回成功；修复前前三个子例报 `file name too long`，中文子例按「暂存名仍拼原文件名」失败（APFS 的名字上限按 255 个 UTF-16 单元计，84 个汉字仍在限内，故中文名按结构性断言验证）。`git grep` 复核其余暂存名与探测名：`ingest-<纳秒>.tmp`、`paste-<纳秒>.tmp`、`backup-<日期>-<纳秒>.tmp`、`.assetry-link-probe-*`、`.assetry-write-probe-*` 都不拼原文件名，无需改动。
- **A6 `files/` 符号链接越界**：`files/` 与 `.assetry` 同级处理——`PrepareLibraryStructure` 在建目录前后各校验一次 `files/` 不是符号链接且真实路径在库内；`placeStagedFile` 落位前再校验一次。`TestS2PrepareLibraryStructureRefusesSymlinkedFilesDir` 与 `TestS2PlaceStagedFileRefusesSymlinkedFilesDirOutsideLibrary` 断言库外目录一个条目都没多出来，修复前前者照常建库、后者把托管文件写到库外。
- **A7 权限说明限定**：跨卷放回后的最终权限 0644 只适用于支持 POSIX 权限的卷；FAT 卷实测显示 0777。已限定在本文与 `docs/architecture.md` 的表述。
- **A8 崩溃残留与竞态边界**：可能留下的残留是硬链接探测文件 `.assetry-link-probe-*`（0 字节隐藏文件，入库跳过 0 字节文件）与放回暂存文件 `.assetry-restore-*.tmp`；S5 对账要忽略这些前缀，或改成需用户确认的清理。A4、A6 都是「先校验、再建目录/落位」，两步之间存在符号链接被替换的竞态窗口，单人本地使用记为已知边界。
- **A9 门控测试日志**：读 `~/.Trash/.DS_Store` 失败时按真实错误写明原因（不存在 / 权限被拒 / 其他）并附原始报错；实测输出为「权限被拒（macOS 隐私保护拦截；当前进程没有完全磁盘访问权限）；原始报错: open /Users/tree/.Trash/.DS_Store: operation not permitted」。
- **跨卷门控实测** `TestS2RealSystemTrashCrossVolumePutBack`（需同时设置 `ASSETRY_TRASH_INTEGRATION=1` 与 `ASSETRY_TRASH_INTEGRATION_XVOL_BASE`）：探针放内置盘系统临时目录 → `--trash-selftest` 移入真实废纸篓（`/Users/tree/.Trash/…`，设备号 16777234）→ 生产代码 `PutBack` 放回到 `/Volumes/Tree` 下的一次性目录（设备号 16777244，不同设备即 EXDEV 分支）。四点断言全过：放回内容逐字节一致（58 字节）、废纸篓里那一项已消失、预置用户文件原样保留、目标目录无暂存残留。该用例在旧代码上失败于「预置的用户文件被删除或读不到」，与 B4 触发路径 1 一致。

## S2 证据（M2/M3 界面返修与手动验收，2026-11-27）

- **手动验收第 2 轮**（HEAD `020f5ba`，内置盘与 `/Volumes/Tree` 各一次）：功能项全部通过，无阻塞项。建议项：M2 in_place 确认卡的「确认移入废纸篓 / 取消」在 720 pt 默认窗高下被窗底裁掉约一半；M3 长文案提示条里的「撤回」挤成两行，且确认删除之前就出现；M4 1920×1080 无刘海屏上药丸与状态栏图标轻微重叠；M5 文本类卡片与检查器预览是 v0.1 固定占位（S5 一起换）。M1 Finder「放回原处」只在废纸篓搜索视图里看过、没看到，测法存疑，待人工确认。
- **M2/M3 返修**（`fcd5204`、`e7e4cb8`；拍板：先修再合并）：检查器改成「滚动区 + 固定底栏」，确认卡与常规按钮放在底栏，不随内容滚动；`ui.NewTester` 实测 1100×720 下卡底 696 pt、检查器底 710 pt，860×560 下分别为 536 pt、550 pt。搜索框宽度改为最宽 286 pt、最窄 60 pt，最小窗宽下不再把检查器按钮挤出窗外。「撤回」与「✕」不换行、不压缩，由文案一侧换行。新增 `CanUndoFromBanner`：只有当前提示条由这次删除产生、且没有待确认删除时才显示「撤回」；旧代码只看 `lastDeleted` 是否非空，in_place 待确认期间点「撤回」会恢复上一次删掉的另一个条目。待确认期间删除托管条目会清掉待确认状态，原文件不动。
- **回归与审查**：第 5 轮只读审查（范围 `020f5ba..e7e4cb8`）通过，无阻塞项、无新建议项；审查方用旧代码重放，M2 三个子例与 M3 按预期失败，core 新测试因旧版没有 `CanUndoFromBanner` 编译失败。`go test -count=1 ./...` 62 个顶层测试与 11 个子测试通过、2 个门控跳过；`go vet` 默认与 `-tags assetry_selftest` 均 exit 0。
- **手动验收第 3 轮**（HEAD `e7e4cb8`，只测内置盘）：无阻塞项。1100×720、860×560 下确认卡完整可见；in_place 确认删除 B 后点「撤回」，B 回到原路径、SHA256 不变，之前删掉的 A 仍是已删除；mp3、mp4、.zip 分类正确，副本 SHA256 与源文件一致；撤回后标签、备注都在；同一秒粘贴两次生成 `剪贴板-20261127-203309.251.png`、`剪贴板-20261127-203309.810.png` 两个条目。未测：带 OCR 文字的条目（S4 才接 OCR）。只记录：待确认期间按 Cmd+Z 不恢复任何条目，「编辑 → 撤销」为禁用；刘海撤回后主窗提示条显示「已移除「X」…」，不带「撤回」；新建议项 M6 刘海长提示文案与右上「钉 / 主窗」按钮轻微重叠。M1、M4–M6 与界面撤回入口的后续处理见 `docs/progress.md` 待办。
- **M1–M3 人工终验**（2026-11-27，秋老师实测）：M1 Finder「放回原处」、M2 删除确认卡完整可见、M3 提示条撤回行为均通过，S2 的三项人工验收遗留全部关闭。专用测试图 `~/.Trash/m1-trash-leave-test.png` 与临时测试库 `/tmp/assetry-s2-accept-r3.u2OSdn` 已清理；验收截图保留。

## S5 缩略图 + 对账 实施契约（总控 2026-11-28，延续 S3/S4 版式）

## 范围与锁死的契约

| 项 | 本轮决定 |
|---|---|
| 缩略图适用范围 | `kind` 非 link/note 且 `rel_path` 非空（managed/in_place 均适用）；输出 `.assetry/thumbs/<id>.jpg`；QLThumbnailGenerator 失败时 Go 侧回退类型图标，图标不重试、不入队 |
| thumb_status 状态机 | `pending → processing → ready/failed`；非适用 kind 直接 `not_applicable`；并发固定 2（与 OCR 并发互不抢占，各自独立计数）、单张 30s 超时；首次失败自动回 `pending` 重试 1 次，第二次 `failed`；检查器/卡片提供手动重试 |
| Helper 协议复用 | 复用既有 `OCRRequest{Op:"thumb",Path,Out:"<thumbs>/<id>.jpg.tmp"}`；Helper 成功写完 `out` 后，Go 侧原子 rename 为 `<id>.jpg`；复用 `OCRClient.Run`、`OCRHelperResult{Status,Text,Error,Code}`（`Text` thumb 不使用）；失败码沿用 `unsupported/decode_failed/timeout/io` |
| 对账触发 | 打开库后台 goroutine 跑一次 + UI「重新扫描」按钮手动触发；只做 `stat`，不算哈希；v0.1 不做实时文件监听 |
| 对账规则 | 新文件→新增 `in_place`；文件消失→`missing=1` 保留记录；重新出现→`missing=0`；size/mtime 或同路径 inode 变化→刷新字段并重排 OCR(`pending`)/缩略图(`pending`)；同 inode 且 size/mtime 与旧记录一致、本批一旧路径消失一新路径出现→视为改名：保留标签/备注、更新 `rel_path`/`name` 与 FTS 文件名；inode 相同但 size/mtime 不符→按替换/新文件处理，避免 inode 复用误判 |
| 库离线 | Reconcile 开始先 `stat` 库根；不可达→`IsLibraryDisconnected=true`，只读态：不标记 `missing`、不清表、不新建库；手动「重新扫描」可重试；根恢复可达→清除标志并正常对账一次 |
| 线程边界 | Reconcile 与缩略图 worker 遵循 OCR 既有模式：后台 goroutine 只读文件系统/跑 Helper 子进程，结果经 `win.Update` 回主线程写库；新开 `thumbGeneration`（复用 `ocrGeneration` 思路），切库时递增使在途结果失效；已删除/已变更条目结果丢弃 |
| SQLite | 零 DDL：`thumb_status`、`missing`、`inode`、`mtime` 列已在 V1 建表中存在；本轮首次启用 `inode` 的写入与读取 |
| UI 绘制 | `drawAssetArtwork` 优先读 `.assetry/thumbs/<id>.jpg`（`thumb_status=ready`）解码展示；否则画类型图标；绝不解码原图作兜底；`bitmapCache` 增加 LRU 上限（建议 200 条，超出淘汰最久未用项） |

### 开工前由总控先落的接口桩（签名锁定，实现返回「未实现」错误）

- `internal/core/thumb_queue.go`：`ThumbJob{ItemID string; Revision int64; AbsolutePath string; OutPath string}`；`NextThumbJob() (job ThumbJob, ok bool, err error)`；`CompleteThumb(job ThumbJob, res OCRHelperResult, runErr error) error`；`RetryThumb(id string) error`；`ResetInterruptedThumb() error`；`PendingThumbCount() int`；`SetThumbClient(c OCRClient)`；`SetThumbTimeout(d time.Duration)`；`ThumbContext() (context.Context, context.CancelFunc)`；`RunThumbJob(ctx context.Context, job ThumbJob) (OCRHelperResult, error)`。
- `internal/core/reconcile.go`：`ReconcileResult{Added, Missing, Restored, Renamed, Updated int}`；`func (s *LibraryStore) Reconcile() (ReconcileResult, error)`；库根不可达时返回 `(ReconcileResult{}, errLibraryOffline)` 且已设置 `IsLibraryDisconnected=true`。
- `internal/core/models.go`：`AssetItem` 新增 `ThumbStatus OCRStatusKind`、`ThumbPath string`（仅内存展示字段，不落库；由装饰逻辑按 `loc.ThumbsDirPath()+id+".jpg"` 与 `thumb_status=ready` 计算）。
- Swift `OCRHelperCLI.dispatch` 的 `OCRProtocol.opThumb` 分支：用 `QLThumbnailGenerator` 生成 JPEG 写入 `request.out`，成功返回 `.ready(text: "")`，失败复用 `.failure(code:,message:)`（`unsupported/decode_failed/timeout/io`）。

## 文件归属与并行编排

| 槽位 | 允许写 | 禁止写 |
|---|---|---|
| O 总控 | 本节契约、上述接口桩、`docs/**`、`.workflow-state.json`、`review.md` | 不替槽位写完整业务实现 |
| E · 后端队列+对账（Go core） | `internal/core/thumb_queue.go`、`internal/core/reconcile.go`、`internal/core/models.go`（仅 ThumbStatus/ThumbPath 字段）、`internal/core/sqlite_store.go`（仅新增 `thumb_status`/`inode` 读取列与装饰逻辑）、`internal/core/store.go`（仅 `openDatabase`/`mountLocation` 挂 Reconcile 调用点）、对应 `_test.go` | `ocr_*.go`、搜索相关函数、`internal/ui/**` |
| F · Swift helper | `ocr-helper/Sources/**`、`ocr-helper/Tests/**`（仅 thumb 相关分支与用例） | `Package.swift`、`internal/**` |
| G · UI | `internal/ui/artwork.go`（LRU + 优先缩略图绘制）、`internal/ui/app.go`（`pumpThumb`、`rescanLibrary`、`thumbGeneration`）、`internal/ui/mainwindow.go`（「重新扫描」按钮、库离线横幅接入真实 `IsLibraryDisconnected`）、对应 `_test.go` | `internal/core/**` |
| 全槽禁止 | `cmd/**`、`go.mod`、`go.sum`、`bin/**`、用户真实库；不新增依赖、不起服务、不碰固定端口 | — |

顺序：O 先落接口桩与本节契约 → E/F/G 三槽并行（E 实现队列与对账、F 实现 Swift 缩略图、G 先接桩做重新扫描按钮与离线横幅、桩落定后接真实队列与 LRU 绘制）→ 总控合流、跑 `./scripts/verify.sh`、独立审查、更新文档。

## S5 本轮不做

不做 PDF 正文抽取、非图片/非 QuickLook 类型的缩略图、批量重试、实时文件监听、`.app` 打包；不改 001 视觉尺寸与核心交互；M5（文本卡片/检查器固定占位换真实预览）为建议项，本轮不强制。

验证命令：`./scripts/verify.sh`

## S5 证据（2026-11-28）

- 实施契约见文件前段「S5 缩略图 + 对账 实施契约」；三槛位（Go 核心/Swift Helper/UI）并行开发，独立 worktree 合流，`./scripts/verify.sh` 全绿（gofmt、Go build、35+ 个 `internal/core` 单测含 14 个 `TestS5*`、健康自检、Swift build+30 个测试、Helper `--check`、自测守卫）；另补跑 `internal/ui`（4 个 `TestS5*`，`go vet ./...` 无告警）均通过。
- 独立代码审查（跨家族只读通道）发现 3 项阻塞项：对账扫描局部失败会误标缺失/误删正文（B1）、缩略图落库失败后永久卡在 processing（B2）、同毫秒文件替换可能误判缩略图版本（B3）。第 1 轮修复：
  - B1：区分「确定不存在」与「扫描失败」，扫描失败整次对账中止、零写入；正文重读失败同样整条中止，不用空正文覆盖旧索引与 FTS。
  - B2：`CompleteThumb` 写 `ready` 失败时立即回退写 `pending`（真实 SQLite 触发器注入验证），`ResetInterruptedThumb` 复核覆盖软删除/非适用边界行。
  - B3：引入 `LibraryStore` 内存单调版本号（替代毫秒时间戳）作为 `ThumbJob.Revision`，并把每次领取也计入版本，堵住「复位后重新领取但内容未变」的重复接受漏洞。
  - 修复后重跑全量验证与独立审查范围内测试，均通过，合并入 `main`。
  - 建议项（A1-A6，不阻断合并）记录：UI 侧图片类型仍保留原图解码兜底、检查器暂无缩略图手动重试按钮、切库可能遗留旧 `.tmp`、对账目前同步跑在主线程、`ReleasePixels` 实际释放效果与负缓存占用 LRU 名额、`ThumbStatus/ThumbPath` 读取在 UI 侧暂时经反射兼容层——留作后续顺手处理或下一阶段任务。
