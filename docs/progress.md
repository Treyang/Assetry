# assetry · 进度总览

**更新**：2026-12-05　**整体进度**：v0.1/v0.2 主体代码与 006–013（含 013 三段整合：005 异步可取消收容与 B7/B8 修复、`internal/core` 9 子包分层与依赖守卫、SQLite V3 稳定资产 `uid` 与 `library_uid`）均已合入 `main` · `-race` 与 `verify.sh` 全绿

## 一、怎么看（状态约定）

- `[ ]` 待开发 → `[>]` 在开发 → `[x]` 已完成 → `[!]` 挂起/需拍板
- 本文件仅记录模块客观现状；技术架构图与数据契约统一在 `docs/architecture.md`。

## 二、功能模块进度

| 模块（大白话说明） | 阶段 | 对应 spec | 最近改动 |
|---|---|---|---|
| 工程初始化与 Refto 参照定调（建仓、技术栈切换 Go `mygo` + Swift OCR Helper） | `[x]` 已完成 | — | 2026-11-23 完成 `mygo` v0.10.0（`CGO_ENABLED=0`）+ `ocr-helper/` 底座切换与全量验证 |
| 工程清理与自检加固（gofmt 纳入 verify、Swift 构建缓存随目录搬迁自愈） | `[x]` 已完成 | — | 2026-11-24 清理完成，`./scripts/verify.sh` 6 步全绿 |
| 0. S0 决策与数据契约（10 项开放问题拍板、库布局/DDL/删除/备份/对账写入文档） | `[x]` 已完成 | `002-real-library.md`（已确认） | 2026-11-27 完成 spec 决策表、`architecture.md` 数据契约与 PRD/进度对齐 |
| 1. 存储路径引导与自包含库模型（首次指定文件夹、切换库、SQLite 建表与每日备份） | `[x]` 已完成 | `001-v01-ui-prototype.md` · `002-real-library.md`（S1） | 2026-11-27 完成 S1：`.assetry/assetry.sqlite` V1 建表迁移、WAL、每日首开双阶段原子备份（留 7 份）、损坏恢复/只读保护，彻底移除生产示例数据 |
| 2. 顶部刘海药丸与悬停操作盘（无刘海小细条 + 展开拖入/粘贴/搜索/拖出） | `[x]` 已完成 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（S2） | 2026-11-27 S2 完成：剪贴板/拖放图片字节直接进库（毫秒命名、同秒双粘不冲突）、全格式 managed 克隆或原地索引、系统废纸篓删除与原样撤回 |
| 3. 三栏极简主窗口（侧栏 + 瀑布流网格 + Quick Look + 轻检查器） | `[>]` 在开发 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（S5） | 2026-11-28 检查器已支持 OCR 失败手动重试；S5 缩略图与对账代码已合入，真机验收中 |
| 4. Apple Vision OCR 与中文 FTS5 搜索（入库自动识图文字与字符级秒搜） | `[x]` 已完成 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（S3/S4） | 2026-11-28 主窗与刘海已接 FTS；真实 Helper 队列固定并发 2、30 秒超时、自动/手动重试与重启恢复；全量验证、真实三态和独立审查通过 |
| 5. 真实本地库闭环（多格式托管 + SQLite 索引 + OCR 队列 + 字符级检索） | `[>]` 在开发 | `002-real-library.md`（进行中） | 2026-11-28 S0–S5 代码全部落地；引导窗尺寸修复与 15 项核心流程验收通过，真机 GUI 验收中 |
| 6. v0.2 浏览器扩展本地桥接与 X 书签同步 | `[>]` 在开发 | `004-browser-bridge-x-bookmark-sync.md` · `005-ingest-off-main-thread.md`（草稿） | 2026-11-29 扩展前端（`browser-extension/`，MV3 零构建原生 JS，Chrome/Edge 共用）与 Go 本地桥接服务（`127.0.0.1:41627`、SQLite V2 迁移、桌面端代下载图片）已合入 `main`；独立审查报出 8 个阻塞项，修复 6 个，B7、B8（单条写入中途不能取消）经秋老师确认记为已知边界、由 005 彻底修复；`verify.sh` 8 步全绿；桌面端 GUI 验收通过（配对确认卡、通用收集、X 书签同步、删除后不再同步回来）；待秋老师在真实 Chrome 登录 X 联调被动拦截 |

## 三、下一步（待办板）

- [x] S0：确认 `002-real-library.md` 的 10 项开放问题，把库布局、存储语义、DDL、删除/备份/对账契约写入 `docs/architecture.md`，并对齐 PRD 与进度（2026-11-27）。
- [x] S1 持久化 + 备份 + 去示例：接 `mygo/plugins/sqlite`、建表与迁移、WAL、每日首开双阶段原子备份（保留 7 份）、关闭 checkpoint、损坏恢复/只读保护；删除自动灌示例与生产示例入口，夹具移入 `_test.go`（2026-11-27）。
- [x] S2 全格式入库（克隆/原地）+ 删除撤销：managed 同卷 clonefile 复制/in_place 原地索引、平铺 `files/` 与文件系统判定同名的冲突后缀、sha256、剪贴板与拖放字节直接进库（毫秒命名）；系统废纸篓删除 + 软删除 `deleted_at/trash_path` + 原样撤回（同 id/标签/备注/OCR/FTS，原路径冲突加后缀）、in_place 删除二次确认（2026-11-27）；返修第 1 轮已修 NFC/NFD 同名覆盖（独占落位）、符号链接逃逸（真实路径校验）与撤回回滚废纸篓路径同步；返修第 2 轮把 `--trash-selftest` 移进 `-tags assetry_selftest` 测试专用构建（默认产物零自测入口 + `verify.sh` 守卫）、补真实废纸篓「移入→生产 `PutBack` 取回」双盘实测、EPERM 不再当卷不支持硬链接、暂存文件改 `O_EXCL`、`.assetry` 符号链接拒绝；返修第 3 轮删除撤回前的通配残留清理（不再误删目标目录里的用户文件、不干扰并发撤回）、放回暂存名改固定短前缀不拼原文件名、`files/` 符号链接与库外真实路径拒绝、权限 0644 限定 POSIX 卷、写明崩溃残留与竞态边界、补跨卷门控实测；验收第 3 轮通过后按秋老师拍板先修 M2/M3 再合并：检查器改成滚动区 + 固定底栏（确认卡与常规按钮不随内容滚动、不被窗底裁切），提示条「撤回」单行且只随有效删除横幅出现，补视口可见性与撤回按钮回归测试。
- [x] M1–M3 人工验收（2026-11-27 秋老师实测通过）：M1 Finder「放回原处」可用；M2 删除确认卡在默认与最小窗口完整可见；M3 提示条「撤回」的显示与撤回行为符合预期。S1/S2 分支均已完整合入 `main`，专用测试图与临时测试库已清理；外接盘 Finder「放回原处」未单独手测，但生产 `PutBack` 的跨卷门控测试已通过。
- [x] 刘海界面小瑕疵（S2 验收建议项，2026-12-03 已在 007 修复）：M4 无刘海屏收起态宿主窗由 `160` 缩至 `84`（`PillWidth+24`）避免压状态栏图标；M6 刘海头部长提示改为可收缩单行省略并给右上「钉 / 主窗 / 切库」按钮加 `Shrink(0)` 防重叠。
- [x] 删除撤回入口（2026-11-28 已修）：主窗快捷键新增 `Cmd+Z` 撤回删除（`handleMainWindowShortcuts` 中调用 `UndoLastDelete`），不再依赖提示条按钮。
- [x] 连续撤回 + 提示条自动消失（2026-11-28 真机验收通过）：`deleteUndoStack` 后进先出逐条恢复，支持连续 Cmd+Z；删除成功提示 3 秒自动消失，错误/待确认/恢复结果提示保留。`UndoJustCapturedItem` 不污染删除栈；`./scripts/verify.sh` 7 步全绿。
- [x] S2 审查建议项 A10（2026-11-28 已修）：`collisionName` 加冲突后缀前按 Unicode 码点截断主干，避免超长文件名加 " (2)" 后 `ENAMETOOLONG`。`writeBytesToTemp` 与 `stageFileToTemp` 合并留待后续。
- [x] `go mod tidy`（2026-11-27）：`github.com/ebitengine/purego` 已被 `internal/ui/notch_darwin.go` 与 `internal/core/clonefile_darwin.go` 直接引用，已在 `go.mod` 中改为直接依赖；版本保持 `v0.11.1`，其他依赖版本不变，`go.sum` 无变化。
- [x] S3 搜索（2026-11-28）：主窗与刘海接 `items_fts`；中文单字/短语、前缀、转义、AND 与缓存失效落地；真实临时库覆盖文件名/备注/标签/URL/正文/OCR；10k 条目两字基准约 0.33 ms。大文本按前 256 KB 索引，HTML 先完整去标签再截断。
- [x] S4 OCR 队列 + Helper 协议（2026-11-28）：固定并发 2、30 s 超时、自动重试 1 次、检查器手动重试；中断恢复回退领取计数；真实 Helper 三态、UI 调度和最终独立审查通过。`./scripts/verify.sh` 7 步全绿。
- [ ] S3/S4 遗留（不阻断）：DB 不一致 pending 行会中止当轮 pump；历史 failed 诊断若已写入旧库 FTS 不会自动清除，需单独重索引；`.app` 内嵌 Helper 留到打包。带 OCR 的完整窗口人工点选待秋老师试玩。
- [x] 桌面运行态缺口（2026-11-28 已修）：`./bin/assetry --onboarding --expand-notch` 引导窗实测仅 `93×97`，无法完成目录选择；修复为 `showOnboardingWindow` 强制 `SetSize(560, 410)`，真窗口自检验证通过（93×97 → 560×410）。审查第 1 轮修复：Cmd+Z 改用 `HasUndoableDelete`、A10 按 Unicode 码点截断、验收测试队列断言改状态检查、TIFF 用真实 TIFF 字节、verify.sh 守卫补 `onboarding-size-check`。
- [x] S5 缩略图 + 对账（2026-11-28 代码完成）：Swift `QLThumbnailGenerator` 出图、类型图标回退、LRU 缓存、库打开后台扫描 + 手动重新扫描、缺失/改名/库离线处理；独立审查发现 3 项阻塞项（B1 扫描容错、B2 缩略图落库失败兜底、B3 版本号精度）已修复并合入 `main`。15 项核心流程验收测试通过；真机 GUI 验收（目录选择、拖入、Quick Look 截图）待人工完成。
- [ ] 秋老师试玩真实库，反馈视觉、手感与多格式入库问题。
- [x] v0.2 浏览器扩展与本地桥接（2026-11-29 合入 `main`）：扩展前端与 Go 桥接服务按 `004-browser-bridge-x-bookmark-sync.md` 合流；独立审查修复 6 个阻塞项（IPv6 区域标识绕过内网检查、sync 超时与迟到写库、扩展图片下载无超时、删除后再同步重复建卡、写库阶段不服从截止时间）；扩展收集链接与笔记的等待从 20 秒改为 35 秒；`verify.sh` 新增第 8 步扩展 JS 语法与清单权限守卫，8 步全绿（268 个用例）；桌面端 GUI 验收通过。
- [ ] v0.2 真实浏览器联调：在 Chrome 加载 `browser-extension/` 并配对，登录 X 打开书签页，确认被动拦截、按图拆卡、限流暂停与右键收集。需要秋老师本人的 X 登录状态。
- [x] 005 / 013 入库写盘移出主线程、`internal/core` 拆包与 SQLite V3 稳定资产 `uid`（`docs/specs/013-async-ingest-core-split-v3-uid.md`，2026-12-05 已合入 `main`）：① **P1（005）**：文件/图片字节/外部收图与 X 书签写盘移入后台双阶段可取消流水线，修复 B7/B8、卡死句柄上限（`stuckLimit=4`）、在途任务期间非重入 `Cmd+Q` 退出二次确认，UI 异步守卫阻止调用同步入口；② **P2（`core` 拆包）**：按叶子 DAG 一次切换为 9 个子包（`appconfig` / `ocrhelper` / `model` / `libfs` / `ai` / `identity` / `schema` / `ingest` / `bridge`）+ 根包 `internal/core`，`verify.sh` 新增 R1–R5 子包依赖边界/零 CGO 守卫与 `-race` 常驻检查并经正反测试验证；③ **P3（V3 `uid`）**：落地 Crockford Base32 ULID、`assetry://<library_uid>/<uid>` URI、锁定冻结 V1+V2 DDL SHA-256 与字面量版本、单事务原子回填（10 万行 `-race` ~1.0s）、强制 `pre-v3` 安全副本、三方 `library_uid` 校验与 pre-V3 V1/V2 只读保护兼容查询。P1/P2/P3 均经 Kimi-K3.1-Pro（max）跨家族只读复审闭环全部阻塞项，并通过隔离沙盒真机 GUI（V2→V3 升级、标签/搜索/刘海快记、改名对账 `uid` 不变、`Cmd+Q` 退出归并）与真实同卷/跨卷系统废纸篓实测。
- [ ] Claude 风格 UI 探索原型（2026-12-01）：`docs/prototypes/claude-redesign.html` 为主方案，另有画廊与工作台对照稿；独立对抗审查后修正删除撤回、键盘焦点与误导性状态文案，合并批量拖入暂存整理。仅页面内存演示，未接真实库；供秋老师试玩后拍板，不计入原生 UI 完成度。
- [x] 愿景文档修订（2026-12-01）：按秋老师拍板的产品主轴（非实体资产管理与沉淀，Agent 方向聚焦产品内蒸馏 + MCP 开放）修订 `docs/vision-and-architecture.md`；定下真相源分层与「主库 + 外部挂载」方案（`architecture.md` 第八节）；路线图改为 v0.3 本地只读 MCP → v0.4 蒸馏 MVP → v0.5 多挂载 → v0.6 体验增强 → v0.7 远程 MCP；原型分类草案原样迁至 `docs/specs/backlog-archetype-classifier.md`。
- [x] 愿景文档评审后修正（2026-12-01）：竞品矩阵与竞品类未闭环核验迁至 `docs/references/market-2026-11.md`；补入稳定资产身份 `uid`（V3，排在 v0.3 前，`architecture.md` 8.4）；日记 / 笔记文件夹只读挂载前移到 v0.4；工程前置定为「界面状态移出 core → 005 → core 拆包 + V3 `uid`」；删除无依据的「覆盖 95%–99%」。文档内矛盾项的处理方案待秋老师确认后再写入。
- [x] 矛盾清单 C1–C10 与新拍板方向落地到文档（2026-12-01）：外部挂载默认 `read_only`、截图目录显式授权 `managed_trash`；切片快照统一放主库；分类锁定只存 SQLite；产物检验状态以 frontmatter 为准；MCP 改为增删改查 + L0–L2 分级审批（v0.3 开 L0/L1，新增 v0.3.1 审批箱）；资产区蒸馏规则与落盘关卡（vision 5.6、architecture 8.5）；启动恢复行为（architecture 8.6）。
- [x] 006 界面状态移出 core（`docs/specs/006-ui-state-out-of-core.md`，工程前置第 ① 步，纯搬迁、行为不变）：2026-12-02 完成。刘海状态机、提示文案、主窗筛选/选中、原型演练投影与卡片外观全部移入 `internal/ui`（`ViewState` / `cardpresent.go`）；core 改为 `FilterItems(ItemQuery)` / `ItemByID` 显式查询与注入式 `Notifier` 通知，`AssetItem` 只保留事实字段并补齐字节数、像素尺寸、正文字数、外部来源；`./scripts/verify.sh` 9 步全绿（含新增第 8 步 core 界面状态守卫，改用 `grep` 覆盖未跟踪文件），`func Test` 192 个（core+ui，含 bridge 共 230 个）；core+ui 生产代码中文字面量集合搬迁前后完全一致。Pi DeepSeek 独立审查报 2 阻塞项（B1 跨库切库撞号选错首条、B2 刘海整理小条缺端到端测试）与建议项（S4 守卫漏未跟踪文件、S6 `ApplyNotice` 未使用返回值与文档口径、S7 统计方法注释），已全部修复并重跑 9 步全绿后合入 `main`；真机 GUI 3 步手测（刘海收容整理撤回、主窗中文搜索与 Quick Look、托管图删除 3 秒自动消失与 `Cmd+Z` 恢复）全部通过并截图核查。
- [x] 007 P0 提效闭环（`docs/specs/007-p0-startup-skin-ext-tests.md`，2026-12-03 已合入 `main`）：① 提前落地重启自动恢复上次主库（`os.UserConfigDir()/assetry/last-library.json` 指针、`RestoreLastLibrary()` 五态、失联进主窗离线只读态且支持重新检测重连、`db==nil` 全守卫）；② 按路线 A 第 1 步将 `claude-redesign.html` 暖纸/陶土红/暖炭黑（`#292923`）视觉体系迁入原生 `mygo/ui`，卡片类型色改为低饱和暖色并同步更新 `cardpresent_test.go`；③ 修复 M4、M6 与 860×560 最小窗搜索框/检查器占位文字裁切；④ 新增零依赖 `test/extension/`（`node:vm` + `node --test` 24 个纯逻辑用例），`scripts/verify.sh` 升级至 10 步全绿；⑤ 固化 005 拍板结果并刷新全仓文档口径。
- [x] 008 瀑布流连续自适应平滑过渡 + 全界面文案精简 + X 帖子单卡聚合（`docs/specs/008-masonry-fluid-and-x-single-card.md`，2026-12-03 已合入 `main`）：① 瀑布流改用滞回列数规划（`[168, 260]` 理想 `210`、铺满缩放、大屏自然增列）+ 绝对定位逐卡 `ui.Smooth` 350ms 平滑补间与同列 `Jump` 实时跟手；② 全界面文案去重去专业名词（消双标题、去「原型异常态演示」与 `PROMPT`/`OCR`/`SQLite` 等技术词）；③ 查明 X 帖子多卡与 OCR 无关（系旧按图拆卡 + 右键未去重），采用方案 G 零迁移逻辑聚合单卡（`internal/core/item_groups.go` + 整组编辑/整组删除单次撤回 + 主窗/刘海/检查器多图切图与分段图中文字 + Quick Look 组内翻页 + 扩展 R3 混合媒体保视频），旧库既有拆卡数据开箱自动合为单卡；`verify.sh` 10 步全绿（扩展单测增至 25 项）。
- [x] 009 动态桥接端口 + 统一帖子卡片、内容摘要标题与详情页重构（`docs/specs/009-dynamic-bridge-port-and-post-cards.md`，2026-12-03 已合入 `main`）：① 本地桥接默认改动态区间 `41627..41646` 顺延监听（全满回退 OS 端口，显式 `ASSETRY_BRIDGE_PORT` 仍严格锁定）+ `bridge-runtime.json` 原子记录与 PID 归属清理；扩展侧实现全链路前置 `/v1/health?nonce` 密码学 `auth_proof` 校验（任何带鉴权请求第一跳前强制验明身份，绝不向伪造端口泄露 Bearer Token）、多实例择优与 404/断连自动重发现（扩展单测增至 31 项）；② 全画廊与刘海图片改 `ui.Cover` 满幅无白边 + 竖长图顶部偏上锚定，无图 X 帖子改统一 U1 暖纸/暗炭封面，删除卡片「有字」UI；③ 新增离线 X 帖子内容解析与摘要标题（新入库磁盘文件名与数据库可读标题分离，旧库机器标题实时焕新，手改标题优先保留）；④ 右侧详情页图片预览框改为按真实像素宽高比自适应高度（`[110, 420]` pt，`ui.Contain` 无裁切），无图 X 帖子改为紧凑来源头卡，并新增精排「帖子内容」区块与补充备注编辑切换（旧库首次写备注自动把原帖正文与引用原子回填进 `external_meta`，原帖零丢失）。两轮跨家族 DeepSeek 独立审查报出的全部 5 条阻塞项及残余边界均已根治并补齐回归单测，`verify.sh` 10 步全绿。
- [x] 010 收藏夹帖子流分区 + 可扩展设置详情页 + AI 标题摘要队列（`docs/specs/010-collections-feed-settings-ai-summary.md`，2026-12-04 已合入 `main`）：① 新增可扩展外部平台识别表（`internal/core/platform.go`，覆盖 X / 抖音 / B站 / YouTube / 知乎），将侧栏原「全部」改名为「素材库」（瀑布流画廊）并与「收藏夹」（动态隐藏 0 条平台子项）彻底分离，「类型」仅筛选素材库，新增双向跨区搜索引导；② 新增「收藏夹」固定统一横向帖子流视图（`internal/ui/feedview.go`），有图、视频（后台复用 `bridge.ImageFetcher` 安全拉取 `poster_url` 到 `.assetry/thumbs/` 并校验魔数，失败静默回退暖炭播放方卡）、纯文字三态视觉统一并支持整组拖出与 `Cmd+Z` 撤回；③ 新增可扩展双栏「设置」详情页与异步 AI 标题摘要队列，两轮跨家族 Kimi-K3.1-Pro 独立审查报出的全部阻塞项与建议项均已根治并补齐回归单测，合并进 `main`（`c4662ab`）。
- [x] 011 账户卡片上弹菜单 + 独立原生设置窗口 + 动态主题与统一字号 token 化 + 多提供方 `/models` 拉取与规则三段式试跑（`docs/specs/011-account-settings-window-and-models.md`，2026-12-04 已合入 `main`）：完成开发与两轮独立审查全部阻塞项修复，`-race` 与 `verify.sh` 10 步全绿。
- [x] 012 AI 完整标题与概要、多选参数模型池、原生调色盘与紧凑字号调节器（`docs/specs/012-summary-model-pool-module-theme.md`，2026-12-04 已合入 `main`）：① 根治 AI 概要不可见与易截断 4 个根因，单次请求产出精炼标题 + 完整概要（喂入图片 OCR、按上下文窗口放大输入、带入模型最大输出/思考强度/温度），持久化 `external_meta.ai_summary` 并进 FTS5；已总结条目在批量总结时自动跳过不重复总结；帖子流卡片不展示多余 AI 状态标，右侧检查器「AI 概要」仅保留 `↻` 图标与精简悬停提示（删除冗余说明文案）并展示「AI 规则产出」；② 模型提供方升级为「下拉 + 搜索」一体式多选模型池 + 单模型参数配置（别名/上下文/最大输出/思考强度/温度/视觉），下游功能统一从模型池下拉搜索选择并自动携带参数；③ 外观页主色/背景色接入原生 `ui.ColorWell` 调色盘，字号栏改为紧凑单行 `[ 13 ] px ⌄` 像素调节器（`10~18px`），分模块自定义按秋老师指示延后至后续 UIform 阶段。
- [ ] v0.2 遗留（不阻断）：MAIN 与 ISOLATED 世界经 DOM 属性握手的安全性依赖加载时序，未在真实 Chrome 里核实；架构文档 4.3 写的 `note`/`link` 30 天自动清除在代码里没有实现（扩展纯逻辑自动化单测与最小窗口裁切已于 007 解决）。
