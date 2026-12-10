# 工程前置整合：后台可取消收容 + `internal/core` 拆包 + SQLite V3 `uid`

- 创建：2026-12-04 ｜ 最近更新：2026-12-04
- 状态：已完成并合入 `main`（后台可取消收容、`internal/core` 拆包与 SQLite V3 `uid` 全量落地 · D1=A / D2=A / D3=A / D4=B / D5=A / D6=A / D7=A / D8=A / D9=A / D10=A）
- 关联文档：
  - 继承与合并：[005-ingest-off-main-thread.md](file:///Volumes/Tree/AI-related/projects/assetry/docs/specs/005-ingest-off-main-thread.md)（2026-12-03 已拍板第 1–3 题结论原样并入本文第 1 阶段）
  - 技术架构：[architecture.md](file:///Volumes/Tree/AI-related/projects/assetry/docs/architecture.md)（第 3.4、4.1、4.6、4.8、7.1、7.5、7.7、8.4 节）
  - 长期蓝图：[vision-and-architecture.md](file:///Volumes/Tree/AI-related/projects/assetry/docs/vision-and-architecture.md)（第 5.1、6.2 节）

---

## 要做什么

将路线图中的工程前置两项核心重构整合成一份分期可验证、可回退的统一方案，打通「大文件不卡界面」「代码底座按领域解耦」「外部引用拥有永久稳定身份」三件事：

1. **阶段 P1 · 入库写盘移出主线程（原 005）**：把拖入/导入文件、剪贴板文件与截图、浏览器右键收图、X 书签同步图片的磁盘 I/O（复制、写盘、fsync、SHA-256、正文/尺寸读取与文件落位）全部迁到后台可取消协程，仅把最终极短的 SQLite 元数据提交留在主线程；慢盘收容时主窗提示条与刘海展示「收纳中...」与「取消」按钮；退出时若有在途收容则弹窗二次确认；同步根治桥接审查遗留的 B7/B8（单条写入不可取消、扩展报超时但后端已写入）。
2. **阶段 P2 · `internal/core` 按领域拆包**：`internal/core` 目前已有 33 个非测试文件、38 个测试文件（超过 `AGENTS.md` 单包 > 30 信号的拆分阈值）。通过纯搬迁将高内聚的叶子领域拆为独立无环子包，根包只保留 `LibraryStore` 状态编排与 SQLite 仓储入口，并用 `./scripts/verify.sh` 守卫在编译器级别锁死「后台收容不碰 SQLite」「桥接不碰 core」「core 不碰 UI」。
3. **阶段 P3 · SQLite V3 稳定资产身份 `uid`**：在 V1/V2 历史迁移零改动的前提下执行 V3 增量迁移，为每条资产生成永久不变的 ULID `uid`（含历史行确定性回填），为库生成 `library_uid` 并同步写 `.assetry/library-id`，提供 `assetry://<library_uid>/<uid>` 对外统一标识，为后续 v0.3 本地 MCP 与 v0.4 蒸馏血缘打底。

---

## 总体执行顺序与阶段依赖

```mermaid
flowchart LR
    P1["P1 · 005 后台可取消收容<br/>（新增自由函数 + 三段式接缝 + 桥接 B7/B8）"] --> P2["P2 · internal/core 按领域拆包<br/>（纯搬迁 + 依赖守卫，行为零变化）"]
    P2 --> P3["P3 · SQLite V3 稳定身份 uid<br/>（落入 schema / identity 子包）"]
    P3 --> V03["v0.3 本地 MCP 与后续版本"]
```

这张图说明：P1 先行剖出「后台准备 / 主线程提交」接缝并解决慢盘痛点与 B7/B8；P2 顺势把稳定下来的文件与后台准备逻辑迁入独立子包，靠 Go 编译边界固化隔离；P3 直接在新拆好的 `schema` 与 `identity` 子包中落地 V3 迁移，避免代码写一遍再搬一遍。每阶段单独建分支、单独过 `./scripts/verify.sh` 全量门禁后再进入下一阶段。

---

## 边界与规则

### 一、阶段 P1 · 入库写盘移出主线程（继承 005 已拍板方案）

#### 1.1 已继承拍板前提（2026-12-03）
- **落位位置**：正式落位到 `files/` 放在后台执行，每库使用独立落位互斥锁串行，并维护「在途落位表」与对账协同（选 A）。
- **大文件界面提示**：超过 300ms 未完成时，主窗提示条与刘海统一显示「收纳中...」与「取消」按钮，**不显示「N/M」进度计数**（选 A）。
- **退出确认**：仍有在途收容时，通过 `mygo.Dialog.Message` 弹窗确认「还有 N 项在收容，仍要退出吗？」；`QuitEvent.SessionEnding == true`（系统关机/注销）直接快速清理放行退出（选 B）。

#### 1.2 三段式收容契约
适用范围：本地拖入/导入文件、`in_place` 文件、剪贴板文件与图片字节、浏览器拖入图片字节、桥接右键收图、桥接 X 书签图片。纯文本/链接（`IngestTextOrURL`）只写 SQLite 不碰盘，维持主线程同步写入。

| 阶段 | 执行线程 | 核心职责 | 自由函数与不变式 |
|---|---|---|---|
| 0 检查与取票 | 主线程（只读内存） | 校验库已挂载、未失联、非只读、卡死数未超限；捕获不可变快照 `IngestTicket`（`loc`、库代号 `ingestGen`、库级取消 `ctx`、当前库 `ingestRuntime`、`now` 时间戳、测试钩子 `ioHooks`） | 书签同步先在主线程批量查询已存在的 `external_id`（含软删除行），已存在条目直接跳过写盘 |
| 1 后台准备 | 后台协程（或桥接 HTTP handler 协程） | 受 `ingestGate`（全局并发上限 2）与取消 `ctx` 约束：执行 `Stat` + `RealPathWithinLibrary`；库外文件写入 `.assetry/tmp/`（`O_EXCL`），先试 `tryCloneFile`（成功则 fsync 后分块读算 SHA-256），克隆不可用时按 **1 MiB** 分块复制并用 `io.MultiWriter` 边写边算 SHA-256（每块检查 `ctx`）；`in_place` 分块算 SHA-256；图片字节分块写 tmp（内存算 SHA-256）；读取前 256 KB 文本正文或图片尺寸；持库级 `placeMu` 独占落位到 `files/` 并把 `files/<名>` 登记进 `inflight` 表 | **严禁读取或修改 `LibraryStore` 任何字段**；P1 即以自由函数 `RunIngestJob` 实现，参数仅接收不可变任务票据；`lastManagedCopyStrategy` 延至提交阶段更新 |
| 2 主线程提交 | 主线程（`win.Update` / `mygo.RunOnMain`） | 复验 `ticket.gen == s.ingestGen`、库未关闭/失联/只读、未取消（桥接走 `call.Guard`）；单事务写入 SQLite（超时 `min(15s, 剩余截止时间)`，不再用 `context.Background()`）；注销在途落位路径、更新 `baseItems`、刷新修订号与搜索缓存、入队 OCR/缩略图/AI 摘要 | 逐条提交，批量拖入卡片陆续出现；提交被拒或写库失败时仅由后台 `DiscardPrepared` 删除本次落位的单个文件并注销在途路径，绝不触碰 `in_place` 用户原文件，绝不按前缀通配扫描删除 |

- **同步接口保留策略**：`IngestFiles`、`IngestImageBytes`、`IngestClipboard` 保留为「在当前协程顺序执行三段」的兼容组合函数，供既有 `internal/core` 测试使用；UI 生产代码全部切到异步入口（`BeginFileIngest` / `BeginImageBytesIngest`），并在 `./scripts/verify.sh` 增加守卫禁止 `internal/ui` 非测试代码直接调用同步文件收容入口。

#### 1.3 取消、卡死上限与状态机
- 每个任务维护原子状态机：`preparing` → `ready` → `committing`（或 `abandoned`）。
- 取消竞争由 CAS 裁决：
  - 排队阶段取消：`gate.Acquire(ctx)` 立即返回，零磁盘写入；
  - 准备阶段取消：CAS `preparing → abandoned`，若底层的 `clonefile` / `Write` / `Sync` 阻塞于不可中断系统调用，外层立即返回「已取消」并让卡死计数 +1，同时立刻归还写盘并发槽位；待阻塞系统调用最终返回时，工作协程识别到 `abandoned` 自动清理 `tmp/` 与落位文件、注销在途路径并让卡死计数 -1，永不提交；
  - 已进入 `committing`：忽略取消，以 SQLite 事务提交/回滚结果为准（依赖 `mygo/plugins/sqlite` 既有语义）。
- **卡死防护**：进程级 `stuckCount` 超过 **4** 时，新收容直接快速失败并提示「磁盘写入卡住了，请检查外接盘」。
- **切库与失联隔离**：`closeDatabaseQuietly`、`enterDisconnectedState`、`OpenInReadOnlyProtection` 及可写 `openDatabase` 时推进 `ingestGen` 并 cancel 旧库 `ingestRuntime`；旧任务持有旧 runtime 的锁与在途表，绝不阻塞或污染新库。

#### 1.4 后台落位与对账（Reconcile）协同
- `ingestRuntime.inflight` 以标准化相对路径 `files/<名>`（`filepath.ToSlash`）为键记录正在收容中的落位目标。
- `Reconcile` 扫描磁盘新增文件时，凡命中 `inflight` 直接跳过；即使极罕见情况下 `reconcileInsertItem` 仍撞上 `items.rel_path` 唯一约束（`UNIQUE constraint failed: items.rel_path`），按「已由正常收容入库」跳过而不中止整轮对账（`ReconcileResult` 新增 `SkippedInFlight` 统计）。
- `in_place` 条目提交时若撞上 `idx_items_rel_path` 唯一索引，返回「已在库中」结果并保留用户磁盘原文件零改动。

#### 1.5 UI 提示与退出拦截顺序
- 收容启动 300ms 内完成：沿用现有「已收容：X」/ 批量汇总文案；超过 300ms：在主窗提示条与刘海同时显示「收纳中...」与「取消」按钮（不显示具体计数）；结束时按实际提交/放弃情况汇报（如 `已收容 N 项，已放弃 M 项`）。
- 整理小条正在编辑时，后台后续完成的收容只加入最近收容架，不抢夺输入焦点。
- **退出流程实现顺序（严守 `mygo@v0.10.0` 事件语义）**：
  1. 若 `e.SessionEnding == true`：不可拦截，立刻置 `quitting = true`、取消在途任务、刷盘偏好、停桥接、`store.Close()` 并放行。
  2. 若 `InFlightIngestCount() > 0 && !ctrl.quitConfirmed`：先调用 `e.PreventDefault()`，**此时绝不置 `ctrl.quitting = true`**（保证确认弹窗期间点关窗仍按隐藏处理），在独立 goroutine 中调用 `mygo.Dialog.Message`（支持注入替身方便单测），待用户点击「退出」后通过 `mainWin.Update` 置 `ctrl.quitConfirmed = true` 并再次调用 `mygo.App.Quit()` 避免二次弹窗循环。
  3. 确认退出无阻滞后：置 `ctrl.quitting = true` → 取消全部在途任务 → 刷盘偏好 → 停止本地桥接（待确认配对按拒绝处理）→ 最多等待 **1 秒**让未卡死任务完成清理 → `store.Close()`（卡死任务不拖死进程退出）。

#### 1.6 本地桥接修复（B7 / B8）
- 保持 `internal/core/bridge` 零依赖 `internal/core` 根包与 SQLite 的架构红线；在 `internal/core/bridge/call.go` 为 `Call` 增加阶段标记 `CallPhase`（`PhaseMainThread` 默认 / `PhaseStorage`），并在 `server.go` 为超时等待增加 `ctx`（`r.Context()` 客户端断开监听）与 `Server.stopCtx`（服务停止通知）：
  - `PhaseStorage` 超时返回 `500 storage_write_timeout`（「写入磁盘超时，本次未入库，可重试」）；
  - 服务退出返回 `500 bridge_stopped`；
  - 客户端断开同步取消工作 `ctx` 并由后台清理残留。
- **右键收图（B8）**：`bridgeBackend.Clip` 图片分支拆成：主线程只读取票（不调 `call.Guard`，不占 `started`）→ `call.SetPhase(PhaseStorage)` 后直接在 HTTP handler 协程执行写盘准备（multipart 从收包起 30s 截止；JSON 代下载从下载完成起 30s、下载本身 30s，总上限 60s < 扩展 65s）→ 主线程 `call.Guard` 极短写库提交（超时或被拒则 handler 协程调用 `DiscardPrepared` 删盘清理）。
- **X 书签同步（B7）**：`bridgeBackend.SyncBookmarks` 入口标记 `call.MarkStarted()` 确保 handler 等待批次按自身截止时间（50s）收尾：主线程只读批量查询 `external_id` 去重 → handler 协程在批次截止时间内逐条写盘 → 每条各自使用独立 `bridge.Call` 投递主线程带剩余截止时间的单条事务提交（撞 `idx_items_external_ref` 计 `skipped` 并清理文件；超时则撤销该条投递并清理文件，计 `failed`「桌面端处理超时，本次未写入，下次同步会重试」）→ 整批结束后主线程异步合并刷新界面一次。**严格保持不变式：凡对扩展返回失败的条目，数据库内一定未写入。**

---

### 二、阶段 P2 · `internal/core` 按领域拆包

#### 2.1 目标包结构与依赖 DAG（零新增第三方依赖，保持 `CGO_ENABLED=0`）

| 包路径 | 职责归属 | 核心迁移来源（对照现仓 33 个非测试文件） | 允许依赖 |
|---|---|---|---|
| `internal/core/model` | 领域实体、枚举、通知契约、平台识别、组卡聚合、帖子与 `external_meta` 纯解析、桥接 DTO | `models.go`、`notifier.go`（接口与常数）、`item_groups.go`（纯函数与 `ItemGroup`）、`platform.go`、`post_content.go`、`external_ingest.go` 纯 DTO 与错误类型、`sqlite_repo.go` 外部元信息解析 | 标准库 |
| `internal/core/identity` | ULID 生成/校验与 `assetry://` URI 解析（P3 填充或 P2 建骨架） | P3 新增 | 标准库 |
| `internal/core/appconfig` | 原子配置文件读写与上次主库指针持久化 | `configfile.go`、`library_pointer.go` | 标准库 |
| `internal/core/libfs` | 库目录布局与路径安全校验、克隆/独占落位、系统废纸篓适配、原子备份与恢复 | `library.go`（除应用版本号）、`fileops.go`、`clonefile_*.go`、`trash.go`、`backup.go` | 标准库、`purego`、`mygo`（仅 `Shell` 废纸篓） |
| `internal/core/ocrhelper` | Swift Helper 协议、进程调用与可执行路径推导 | `ocr_bridge.go`、`ocr_protocol.go`、`ocr_helper_path.go` | 标准库 |
| `internal/core/ai` | AI 配置 v1/v2、防 SSRF OpenAI 兼容客户端、模型池拉取、规则校验与匹配 | `ai_client.go`、`ai_config.go`、`ai_rules.go`、`ai_contracts.go`、`ai_models.go`、`ai_settings.go`（不含 `LibraryStore` 方法） | `model`、`appconfig` |
| `internal/core/schema` | SQLite 文件头预检、`quick_check`、V1/V2/V3 迁移、`SelfCheck`、FTS5 分词与查询表达式纯函数 | `sqlite_repo.go`（迁移/预检/FTS）、`CorruptError` | `model`、`libfs`、`identity`、`mygo/plugins/sqlite` |
| `internal/core/ingest` | 阶段 1 后台可取消文件/字节收容准备器、分块写盘与正文/尺寸提取、卡死闸门与落位协调器 | P1 新增后台准备与纯函数（`buildFileItemForDB` 纯函数版、`readBodyForKind`、`readImageDimensions`、`normalizeImageExt` 等） | `model`、`libfs`（**严禁引入 `sqlite`**） |
| `internal/core/bridge` | 本地回环 HTTP 服务（不变） | 保持独立 | 标准库（**严禁引入 `core*`**） |
| `internal/core`（根包） | `LibraryStore` 主控编排、内存视图维护、删除撤回栈、`dbStore` 仓储与对账、队列调度（OCR/Thumb/AI 摘要/AI 试跑）、`update.go` | `store.go`、`sqlite_store.go`、`reconcile.go`、`clipboard_ingest.go`、`external_ingest.go`（方法）、`ocr_queue.go`、`thumb_queue.go`、`ai_summary_queue.go`、`ai_rule_trial.go`、`ingest_commit.go`、`update.go` | 上述全部子包 |

```mermaid
flowchart BT
    model["model"] --> ai["ai"]
    appconfig["appconfig"] --> ai
    model --> schema["schema"]
    libfs["libfs"] --> schema
    identity["identity"] --> schema
    model --> ingest["ingest (禁 sqlite)"]
    libfs --> ingest
    model & identity & appconfig & libfs & ocrhelper & ai & schema & ingest --> core["core (LibraryStore)"]
    core --> ui["internal/ui"]
    core --> cmd["cmd/assetry"]
    bridge["bridge (禁 core*)"] --> ui
```

这张图说明：箭头由被依赖方指向依赖方，全仓包依赖严格单向无环；`ingest` 不接触 SQLite，由 Go 编译器保证后台写盘阶段无法偷写数据库；`bridge` 保持与 `core` 零耦合。

#### 2.2 拆包守卫与搬迁纪律
- 拆包阶段**严格零行为修改**：只做 `git mv`、跨包导出首字母调整与全仓 import 更新；对应纯函数/叶子测试随代码迁入子包，驱动 `LibraryStore` 的集成/验收测试保留在根包 `internal/core`。
- **更新 `./scripts/verify.sh`**：
  - 保留第 7 步测试构建守卫（`cmd/assetry/selftest_trash.go` 同步改用新导出方法）与第 8 步 `internal/core` 递归界面状态标识守卫；
  - 新增 **包依赖守卫步骤**：通过 `go list` 检查 R1（子包禁引根包 `assetry/internal/core`）、R2（`bridge` 非测试禁引 `core*`）、R3（`ingest` 禁引 `sqlite`）、R4（`core/...` 禁引 `mygo/ui`）、R5（全仓 `CgoFiles` 为空）、R6（`ui` 非测试禁调同步文件收容接口）。

---

### 三、阶段 P3 · SQLite V3 稳定资产身份 `uid`

#### 3.1 身份格式与生成规则
- **格式**：标准 26 字符大写 Crockford Base32 ULID（48-bit Unix ms + 80-bit 载荷），使用 Go 标准库（`crypto/rand`、`crypto/hmac`、`crypto/sha256`）实现于 `internal/core/identity`，零新增第三方依赖。
- **新条目 `uid`**：在主线程提交插入前生成，时间部分取条目的 `created_at` 毫秒，随机部分取 `crypto/rand`。
- **历史行确定性回填**：时间部分取该行 `created_at` 毫秒，80-bit 载荷取 `HMAC-SHA256(key = library_uid, msg = "assetry-uid-v3|" + id + "|" + created_at)` 的前 10 字节，确保从同一 V2/pre-v3 备份恢复并重新迁移时得到完全一致的 `uid`。
- **库身份 `library_uid`**：生成为 ULID 存入 `meta` 表（`key='library_uid'`），并在主库 `.assetry/library-id`（`0644` 原子写入）保留副本；若两者冲突以 `meta` 为准并提示，绝不静默覆写。
- **对外 URI**：`assetry://<library_uid>/<uid>`（无 query/fragment，解析时对两段做大小写不敏感 Crockford 校验并归一为大写）。

#### 3.2 V3 DDL 与安全迁移契约
- **关键历史 Bug 修正**：`internal/core/sqlite_repo.go:189` 当前使用 `fmt.Sprintf("PRAGMA user_version = %d", DatabaseUserVersion)` 写入 V2 版本号。在将 `DatabaseUserVersion` 升至 `3` 时，**必须把 V2 步骤改为字面量 `"PRAGMA user_version = 2"`**，V1 与 V2 的所有 DDL 语句保持一字不动，并新增 `TestHistoricalMigrationSQLFrozen` 对 V1+V2 SQL 做 SHA-256 锁定。
- **V3 增量迁移语句（单事务原子提交，支持中间态幂等续跑）**：
  1. `ALTER TABLE items ADD COLUMN uid TEXT`（`pendingV3Statements` 先查 `PRAGMA table_info(items)`）；
  2. 分批/逐行对所有 `uid IS NULL OR uid = ''` 的历史行（含软删除行）回填确定性 ULID；
  3. `CREATE UNIQUE INDEX idx_items_uid ON items(uid)`；
  4. `CREATE TRIGGER trg_items_uid_required BEFORE INSERT ON items WHEN NEW.uid IS NULL OR length(NEW.uid) <> 26 BEGIN SELECT RAISE(ABORT, 'items.uid 缺失或格式错误'); END`；
  5. `CREATE TRIGGER trg_items_uid_immutable BEFORE UPDATE OF uid ON items WHEN OLD.uid IS NOT NULL AND NEW.uid IS NOT OLD.uid BEGIN SELECT RAISE(ABORT, 'items.uid 不可修改'); END`；
  6. `INSERT OR IGNORE INTO meta(key, value) VALUES ('library_uid', ?)`；
  7. `PRAGMA user_version = 3`。
- **迁移路径与前置备份**：支持 `0→V1→V2→V3`、`1→V2→V3`、`2→V3`、`3→不动`；版本 `>3` 拒绝打开。已有库（版本 `<3` 且有文件）升级 V3 前复用当日每日备份或强制生成 `.assetry/backups/pre-v3-<YYYYMMDD-HHMMSS>.db`（不进入 7 份轮转），副本失败则拒绝改表。

#### 3.3 `uid` 读取与不变性边界
- `itemSelectColumns` 在末尾新增列序号 21 `uid`（不打乱现有 0..20 序号），`model.AssetItem` 新增 `UID string`，`LibraryStore` 提供 `LibraryUID() string` 与 `ItemByUID(uid string) (AssetItem, bool)`。
- 对账改名、内容变化重写、编辑标题/备注/标签、删除与撤回（含 Finder 放回）、重新关联缺失文件、X 书签重复同步：**一律保持原 `uid` 不变**；005 后台取消或被拒时**绝不分配 `uid`**。
- **真实库演练安全守则**：V3 落地前，若涉及秋老师真实使用库，须先按 `AGENTS.md` 第 5.3 条在克隆副本上执行迁移并输出 ≤5 条样本对比，确认后再打开真实库。

---

## 不做什么

- **不把 SQLite 移出主线程**：SQLite 连接与 `baseItems` 状态变更仍在主线程单一收敛；盘若在提交那几毫秒彻底卡死，属于已知边界，写入 [architecture.md](file:///Volumes/Tree/AI-related/projects/assetry/docs/architecture.md#L405)。
- **不改 `Reconcile` 全盘扫描为后台并发**：对账与提交仍在主线程串行，本次仅补充「跳过在途路径」与唯一索引冲突容错；FSEvents 增量监听留待 v0.4/v0.5。
- **不做跨进程/跨重启持久化收容队列、断点续传或独立传输管理窗口**。
- **不做 `group_uid` 组卡身份、UI「复制资产链接」按钮或独立 MCP 工具面**（留待 v0.3 spec）。
- **不新增任何第三方 Go / SwiftPM 依赖**，全程保持 `CGO_ENABLED=0`。

---

## 需要秋老师拍板的开放决策（Plan Gate）

以下技术默认值（**D3** 8 子包粒度、**D5** SQLite 触发器+唯一索引守卫 `uid` 非空不可变、**D7** V3 仅给成员赋 `uid` 暂不做 `group_uid`、**D9** 保留同步组合接口供旧单测使用且用守卫禁止 UI 调用、**D10** 卡死任务计数进程级共享）如无异议将直接按默认值实施；以下 **5 项关键取舍**请秋老师拍板：

| 决策项 | 备选方案对比 | 推荐项 |
|---|---|---|
| **D1 · 三部分实施顺序** | **A：P1（005 后台化）→ P2（core 拆包）→ P3（V3 `uid`）**<br/>B：P2（拆包）→ P1（005）→ P3（V3 `uid`）<br/>C：P1（005）→ P3（V3 `uid`）→ P2（拆包） | **选 A**：005 先剖出准备/提交接缝且直接给用户除卡顿、修 B7/B8；拆包顺便固化边界；V3 直接落进新子包写一次完成 |
| **D2 · 拆包后根包是否保留兼容性门面** | **A：全仓一次切换子包 import，根包不留类型别名与转发函数**<br/>B：根包永久保留大量别名与转发，UI 几乎不改 import<br/>C：先留临时别名，下一轮再删 | **选 A**：UI 引用超百个类型/函数/常量，Go 别名无法转发常量和自由函数，留双套名字反增后续 MCP 维护负担 |
| **D4 · SQLite 彻底丢失后的 `uid` 容灾策略** | A：仅靠 V3 每日备份 + 定位提示重新匹配<br/>**B：A + 确定性 HMAC 回填 + `.assetry/library-id`**（从 V2/pre-v3 备份升级 `uid` 完全一致，丢库重开也能找回同一 `library_uid`）<br/>C：B + 定期导出 `.assetry/identity-map.jsonl`（丢库无备份时也能从哈希+路径映射表找回原条目 `uid`） | **选 B**（最轻便无冗余写盘负担）；若希望零备份丢库也能精准找回每条 `uid` 可选 **C** |
| **D6 · 整个库文件夹被拷贝成两份时的 `library_uid` 冲突** | **A：V3 暂记为已知边界**（单库使用，v0.5 多挂载前暂不处理跨库副本冲突）<br/>B：挂载时检查跨路径同 `library_uid` 并提示生成新 `library_uid` | **选 A**：保持 V3 范围克制，聚焦单库稳定身份 |
| **D8 · `./scripts/verify.sh` 是否常驻 `-race` 检测** | **A：在 `verify.sh` 中对 `./internal/core/...` 启用 `go test -race`**（005 引入并发写盘与桥接竞争，每次门禁自动护航）<br/>B：仅在验收与 CI 手动跑 `-race`，日常 `verify.sh` 不跑 | **选 A**：`internal/core/...` 跑 `-race` 耗时可控，且纯 Go `CGO_ENABLED=0` 注意事项：`go test -race` 需本机可用编译器环境（已在 011/012 实测可用，见 `progress.md` 第 3 行） |

---

## 什么算做完（总验收标准）

### P1（005 后台收容 + 桥接 B7/B8）
- [x] 慢盘模拟钩子（写块、fsync、克隆延迟且响应 `ctx`）：验证拖入/导入/粘贴期间主线程派发零阻塞，取消后 100ms 内停止且 `.assetry/tmp/`、`files/` 与数据库零残留。
- [x] 卡死盘模拟钩子（阻塞不可中断）：
  - 右键收图在超时/服务关闭/扩展断开后 50ms 内返回 `storage_write_timeout` / `bridge_stopped` 或退出清理；放行后后台清理残留、库内 0 条；
  - 书签同步 3 图第 2 张卡死时，按截止时间返回 `inserted 1, failed 2`，放行后库内行数不再增加；
  - 卡死任务 `> 4` 时新收容立即失败提示。
- [x] 并发与竞争测试：切库取消旧库任务、不支持硬链接卷（`ENOTSUP`）并发同名生成 `名 (N).ext`、后台落位后提交前触发 `Reconcile` 不生成重复记录、`in_place` 撞唯一索引零删文件。
- [x] 退出确认测试：有在途任务非关机退出弹确认框（选择继续后关窗仍隐藏；选择退出只触发一次 `Quit`），`SessionEnding=true` 不弹窗直退。
- [ ] 手测真机核查：拖入 1–2 GB 视频进慢盘/外接盘时流畅滚动瀑布流与悬停刘海，出现「收纳中...」与「取消」；`Cmd+Q` 弹窗确认；粘贴截图撤回与扩展收图/X 同步正常，并按 `AGENTS.md` 第 7 节完成运行态截图检查（留待秋老师实机手测）。

### P2（`internal/core` 拆包）
- [x] 逐包搬迁每个 commit 均通过 `gofmt`、`CGO_ENABLED=0 go build`、`go test ./internal/...`，且全仓 `^Test` 用例数不少于基线 **398 个**（拆包期保持 436 个，P3 增至 450+ 个）。
- [x] `./scripts/verify.sh` 新增包依赖守卫 R1–R6 全绿（并验证故意引入违规依赖可被拦截）。
- [x] 第 7 步测试专用构建守卫与第 8 步界面状态守卫持续生效。

### P3（SQLite V3 `uid`）
- [x] `TestHistoricalMigrationSQLFrozen` 通过，确认 V1/V2 语句及 V2 版本号字面量未被改坏。
- [x] 覆盖 `0→V3`、`1→V3`、`2→V3`、`3→不动`、`>3` 拒绝、中间态断点续跑、`pre-v3` 迁移前备份生成且不进 7 份轮转；`ALTER/INSERT/UPDATE` 触发器有效拦截空 `uid` 与篡改 `uid`；pre-V3 V1/V2 只读保护与三方 `library_uid` 校验通过。
- [x] 确定性验证（同 V2 库副本两次升级 `uid` 100% 一致）、`uid` 不变性全场景验证（改名/对账改名/内容更新/删除撤回/重连/书签重同步）与 10 万行回填性能基准（`-race` 下 ~1.0s）。
- [ ] 若操作真实本地库：先在克隆副本迁移并展示 ≤5 条样本前后对照，确认后再打开真实库（本轮未触碰秋老师真实库）。

### 全链路收尾
- [x] `go test -race ./internal/core/...` 与 `./scripts/verify.sh` 全部通过并贴出真实命令输出。
- [x] 同步更新 [architecture.md](file:///Volumes/Tree/AI-related/projects/assetry/docs/architecture.md)、[AGENTS.md](file:///Volumes/Tree/AI-related/projects/assetry/AGENTS.md) 第 3 节目录结构与 [progress.md](file:///Volumes/Tree/AI-related/projects/assetry/docs/progress.md)。

---

## dev-relay 执行路由规划（拍板后启动 Stage 2）

| 阶段 | 独立分支 | Stage 2 实现槽位分工 | Stage 3/4 验收与独立审查 |
|---|---|---|---|
| **P1（005）** | `feat/013-p1-async-ingest`（分流子 Worktree：`p1-backend` / `p1-frontend`） | **后端槽位**（`pi` / 高推理）：`ingest_stage.go`、`ingest_commit.go`、`fileops.go`、`reconcile.go`、`bridge/`<br/>**前端槽位**（总控或独立 worktree）：`bridge_wiring.go`、`app.go` 退出与提示条/刘海「收纳中...」 | 测试验收 + **跨家族只读审查**（`magpie-codex` + `group/kimi-k3.1-pro` 高推理，聚焦并发竞态/B7-B8/退出重入） |
| **P2（拆包）** | `feat/013-p2-core-split` | 总控按叶子顺序单步稳健 `git mv` + 更新全仓 import + `verify.sh` 依赖守卫（严禁多线并发改同一批 import） | 全仓编译/测试基线对账 + 守卫负测 + 跨家族只读审查 |
| **P3（V3 `uid`）** | `feat/013-p3-v3-uid` | **后端槽位**：`identity/`、`schema/` V3 迁移、`sqlite_store.go`、`external_ingest.go` 与全场景单测 | 迁移/冻结/性能实测 + 跨家族只读审查（最高档审查数据迁移安全） |

---

## 关键决策备注

- 2026-12-04：综合总控独立核查与 `kiro/claude-opus-5.5` 盲写顾问方案后决定将原 005 草案与「`core` 拆包 + V3 `uid`」整合并入本 Spec，按「P1 005 → P2 拆包 → P3 V3 `uid`」三期串联交付。同时核实并锁定关键隐患：`sqlite_repo.go:189` 当前用常量拼接 V2 版本号，升至 V3 前必须先固化为字面量 `2` 并用测试锁死；`bridge/server.go:508` 需补 `r.Context()` 断开感知。
