# assetry · 技术架构

**更新**：2026-12-19　**关联**：v0.1/v0.2 主体代码与 006–024 均已合入 `main`；数据模型、库布局与接口契约以本文为准

## 一、模块图（Mermaid）

> 依赖只能沿箭头方向流动，UI 层均经 `StorageCore` 或 `Facade` 访问本地库，不得绕过主线程写库约束；库数据不得写入系统应用数据目录。

```mermaid
flowchart TD
    Notch["NotchUI · mygo Panel 顶部药丸与刘海操作盘（Metal 原生）"] --> Core["StorageCore (internal/core) · 库路径 / 索引 / 收容 / 搜索 / OCR 队列 / 对账 / 备份"]
    VueUI["VueShell (frontend/) · 唯一默认主窗与设置抽屉（Vue 3 + TS · assetry-app://）"] -->|"mygo.BindAs IPC + assetry-media://"| Facade["Facade (internal/facade) · 主线程串行能力门面 + 无锁只读媒体服务"]
    Facade -->|"mygo.RunOnMain 串行写库"| Core
    Facade -.->|"atomic.Pointer[MediaSnapshot] 零主线程直读"| Core
    Core --> CoreSub["internal/core/{appconfig,ocrhelper,model,libfs,ai,identity,schema,ingest,capture,pace}"]
    Core --> Disk["可见数据目录 ~/assetry/（.assetry/hub.sqlite、files/「全部」、收藏夹/media/、screenshots/、workspaces/）+ 多用户挂载目录（零 .assetry 污染）"]
    Core -.->|"JSON / NDJSON 常驻池协议"| Helper["ocr-helper (Swift) · Apple Vision OCR + QLThumbnailGenerator + NLContextualEmbedding/FeaturePrint"]
    Core --> Adapters["mygo 适配层 · sqlite / 废纸篓 / prefs / win.Update"]
    Adapters --> Mygo["github.com/egoist/mygo"]
    Ext["browser-extension · MV3 扩展（Chrome / Edge）"] -->|"127.0.0.1:41627..41646 /v1/*"| Bridge["LocalBridge (internal/core/bridge) · 动态端口 / 配对 / 鉴权 / 限流 / 代下载"]
    Bridge -.->|"Backend 接口：由 internal/ui/bridge_wiring.go 实现，经 mygo.RunOnMain 投递主线程"| Core
```

## 二、模块说明

| 模块 | 职责（一句话） | 入口文件/目录 | 备注（坑/边界） |
|---|---|---|---|
| `NotchUI` | 管顶部刘海定位、无刘海药丸、悬停展开/收起与拖放接入 | `internal/ui/notch.go`、`notch_state.go`、`notch_darwin.go` | `mygo` `Panel` + `Frameless` + `Transparent`；非刘海屏收起宿主窗缩至 `84×18 pt`（`PillWidth+24`）防压状态栏图标；收起态仅覆盖药丸热区消除透明死区；暖炭黑 `#292923` 外壳 + `ui.Path` Metal 绘制顶部耳翼 |
| `VueShell` | 独立栏、可调抽屉、工作区、检查器组成的主窗与五分区设置抽屉：Pond 设计体系、四视图虚拟画廊（含 BlurHash/防闪/主色筛选）、分诊叠堆、收藏夹帖子流、文档与日记工作台、检查器（AI 动作与相似素材）、插件槽托管与受信迷你浮窗 | `frontend/src/`、`internal/ui/vue_window.go` | Content 型主窗并排承载受信 Vue WebView 与复用 `Untrusted: true` 插件槽（禁 `iframe`）；主包使用 `vue`，三个预览依赖按格式分包，静态产物 `go:embed` 随单二进制打包；经 `assetry:changed` / `assetry:notice` / `assetry:pace-changed` 等事件与原生刘海联动 |
| `StorageCore` | Hub 多挂载打开/迁移、工作台文件原语、O(1) 内存索引与无锁 `MediaSnapshot`/`EmbeddingIndexSnapshot`、OCR/缩略图/视觉/嵌入/AI 摘要队列调度、分诊重温与异步收容提交 | `internal/core/` + 11 个领域子包 | 唯一写库入口；子包单向依赖受 `verify.sh` R1–R7 及 `pace` 守卫强制约束，`CGO_ENABLED=0` |
| `StorageCore/identity` & `schema` | Crockford Base32 ULID、`assetry://` URI、SQLite V1–V6 迁移、不可轮转 pre-migration 副本、FTS5 分词与只读列探测 | `internal/core/identity/`、`internal/core/schema/` | V1–V5 历史 DDL 与字面量版本号冻结；V6 增量建 `item_visual`/`item_triage`/`item_embeddings` 三张派生表并保留独立 `pre-v6` 备份，不宽化 `items` 主表 |
| `StorageCore/ingest` | 本地/粘贴/外部图片三段式异步准备、库级取消与进程级卡死写盘上限（`stuckLimit=4`） | `internal/core/ingest/`、`internal/core/ingest_commit.go` | 只碰文件系统与 `model`/`libfs`，禁止依赖 `sqlite` 或 `schema`；取消或被拒时零分配 `uid` |
| `VisionOCRHelper` | 独立小型 Swift CLI / `--serve` 常驻池：Apple Vision 识字、Quick Look 缩略图、`NLContextualEmbedding` + `VNGenerateImageFeaturePrintRequest` 端侧嵌入 | `ocr-helper/` | 无网络依赖、零模型下载；JSON/NDJSON 协议；文本嵌入持锁串行统一走 `.simplifiedChinese` 向量空间 |
| `mygo 适配层` | 用小型接口包住 SQLite、系统废纸篓与应用偏好 | `internal/core/`、`internal/ui/preferences.go` | 单测不碰真库；`mygo` 0.x 升级只改这一层；库数据禁止放应用数据目录 |
| `LocalBridge` | 只监听 `127.0.0.1` 的本地 HTTP 服务：扩展配对、令牌鉴权、限流、请求校验、桌面端代下载图片 | `internal/core/bridge/` | 不碰 SQLite 与 `LibraryStore`，写库经 UI 层实现的 `Backend` 接口投递主线程；详见第七节 |
| `BrowserExtension` | Chrome / Edge 共用的 MV3 扩展：右键与快捷键收集、X 书签被动拦截与同步 | `browser-extension/` | 纯原生 JS、零构建，只申请最小权限；详见第六节 |
| `Facade` | 能力门面层：面向 Vue 3 主窗提供主线程串行 JSON IPC 接口（含 O(1) revision 缓存与单遍检索）及无锁 `assetry-media://` 只读流式媒体服务 | `internal/facade/` | 独立于 `internal/core` 与 `internal/ui`；写库经 `RunOnMain` 收敛主线程；`assetry-media://` 直读 `atomic.Pointer[MediaSnapshot]` 零阻塞主线程；详见第九节 |

## 三、库布局与数据契约

### 3.1 库布局（`<库>` 为用户选定的任意文件夹）

```text
<库>/
├── files/                    # managed 文件平铺；in_place 文件可位于库内任意子目录
└── .assetry/
    ├── assetry.sqlite        # 主索引库
    ├── library-id            # 26 位 ULID 库身份文本副本（0644 原子写入，与 meta.library_uid 互备）
    ├── thumbs/<item-id>.jpg  # 缩略图
    ├── backups/<YYYYMMDD>.db # 每日首开备份，保留 7 份（迁移副本 pre-v2-*/pre-v3-* 不参与轮转）
    └── tmp/                  # 收容临时文件，启动时清空
```

- v0.1 **不写 `item.json`**；`item.json` 为 PRD P1，v0.1 后用 SQLite + 每日备份兜底。标签、备注与 OCR 文本只存 SQLite，不随文件写 sidecar。
- 应用偏好（窗口设置、数据目录指针等）可放应用配置目录；库数据严禁放 `~/Library/Application Support`。014 Hub 自定义数据目录指针落盘于 `os.UserConfigDir()/assetry/hub-dir.json`（`internal/core/appconfig/hub_pointer.go`），历史单库指针 `last-library.json`（`internal/core/appconfig/library_pointer.go`）保留用于识别老 V3 资产库以引导只读导入（均目录 `0700`、文件 `0600`、同目录原子 rename，仅存路径指针）。
- `files/` 平铺存放全部托管文件，不建 `YYYY-MM` 子目录；代码与界面中已无 `files/2026-11/` 原型文案。启动清空 `.assetry/tmp/` 前先确认它是库内真实目录（`Lstat` 不是符号链接，且真实路径在库内），否则拒绝清理。
- 初始化库结构时 `files/`、`.assetry` 及其子目录（`thumbs/`、`backups/`、`tmp/`）都必须是库内真实目录：任何一级是符号链接、或真实路径落在库外，`PrepareLibraryStructure` 直接报错，库外一个目录都不建；库根本身经符号链接（如 `/var` → `/private/var`）照常允许。托管文件落位前（`placeStagedFile`）再校验一次 `files/`，符号链接指向库外就拒绝落位，否则托管文件会被写到用户库外。先校验再建的两步之间仍存在符号链接被替换的竞态窗口，单人本地使用记为已知边界。
- **崩溃残留**：可能留下的都是固定前缀的隐藏文件——硬链接探测文件 `.assetry-link-probe-*`（0 字节，入库会跳过 0 字节文件）、写权限探测文件 `.assetry-write-probe-*`、放回暂存文件 `.assetry-restore-*.tmp`。S5 对账要忽略这些前缀，或改成需用户确认的清理；当前不自动扫描删除（按前缀扫描删除会误删用户自己的同名文件）。

### 3.2 存储语义

| `storage` | 含义 | 落盘行为 | v0.1 |
|---|---|---|---|
| `managed` | 外部导入 | 复制到 `files/<原名>`；同 APFS 卷用 clonefile（编辑前不额外占空间），跨卷普通复制；同名判定以文件系统为准（大小写/规范化形式），冲突生成 `名 (2).ext`；落位为目标已存在即失败，绝不覆盖；收容/备份/放回的暂存文件都以 `O_EXCL` 或同目录 `os.CreateTemp` 唯一名创建，同名已存在即失败；最终权限 0644（仅限支持 POSIX 权限的卷，FAT 卷实测 0777） | 是 |
| `in_place` | 文件本来就在库文件夹内 | 原地建索引，不复制；`rel_path` 相对库根 | 是 |
| `linked` | 库外路径只记录、不复制 | 多个已有文件夹作为来源 | 否，v0.2+ |

`link` 与 `note` 不落文件，`storage` 与 `rel_path` 为空；`note` 的文本存 `body`，链接存 `url`。

**同名与符号链接边界（S2 返修第 1 轮）**：落位用 `os.Link` 的 `EEXIST` 按文件系统自己的判定挡住同名（覆盖大小写、NFC/NFD 与并发写入），失败后换下一个 `名 (N).ext`；文件系统确实不支持硬链接（`ENOTSUP`/`EOPNOTSUPP`/`ENOSYS`/跨卷 `EXDEV`）时退回「`Lstat` 检查 + `Rename`」，该回退存在极小的检查与改名竞态窗口。`EPERM` 不算「卷不支持硬链接」（S2 第 2 轮）：先用目标目录内的探测文件判断该卷是否支持硬链接，支持则直接报「权限被拒」错误，不静默降级。`in_place` 判定、删除与撤回放回都按 `filepath.EvalSymlinks` 真实路径校验，符号链接指向库外时按库外文件托管复制或拒绝操作。

**S2 实测事实**：`clonefile` 经 `purego` 调 `/usr/lib/libSystem.B.dylib` 符号实现（`CGO_ENABLED=0` 可用，未新增依赖）；同卷实测返回 `clone`、跨卷（启动卷 → `/Volumes/Tree`）返回 `copy`，克隆不可用时自动回退普通复制。`items.sha256` 在导入时计算并落库；`storage`、`rel_path`、`sha256` 每次读取回填到界面模型（`AssetItem.Storage/RelativePath/Sha256`）。

### 3.3 支持类型

所有可视为资产的格式都接收；0 字节文件、目录与失效路径拒收。类型按扩展名判定，未知扩展名归 `other`，仍可入库。

| `kind` | 扩展名示例 | 额外处理 |
|---|---|---|
| `image` | png/jpg/jpeg/webp/heic/heif/tiff/tif/gif/bmp | Apple Vision OCR + Quick Look 缩略图 |
| `video` | mp4/mov/m4v/mkv/webm/avi | Quick Look 缩略图，失败回退图标 |
| `audio` | mp3/wav/m4a/aac/flac/ogg | 类型图标 |
| `pdf` | pdf | Quick Look 缩略图；v0.1 不抽正文 |
| `doc` | doc/docx/pages/rtf/ppt/pptx/key/xls/xlsx/numbers | 类型图标 |
| `code` | go/py/js/ts/tsx/jsx/rs/java/kt/c/cpp/h/hpp/swift/sh/rb/php/sql | 文本前 256 KB 进搜索 |
| `text` | txt/md/log | 文本前 256 KB 进搜索 |
| `web` | html/htm/mhtml | 去标签后文本进搜索 |
| `archive` | zip/7z/rar/tar/gz/bz2/xz | 类型图标 |
| `link` / `note` | URL / 文本片段 | 只存数据库，不落文件 |
| `other` | 未识别扩展名 | 仍可入库，使用类型图标 |

### 3.4 SQLite 表结构与索引

`mygo/plugins/sqlite` 提供单连接（FULLMUTEX、操作串行）；打开参数 `BusyTimeout=5s`。迁移用 `PRAGMA user_version`，已落盘的历史迁移脚本严禁修改。打开时执行 `PRAGMA quick_check`。下面是 V1 建表语句（原样保留）；后续增量迁移依次为 V2（外部来源三列与去重索引，见 7.2）、V3（稳定 ULID `uid`，见 8.4）、V4（`mounts`、`item_relations`、`items` 四列与多挂载路径唯一索引，见 8.2 与 `docs/specs/014-multi-mount-direct-home.md`）、V5（`items.pixel_w`/`pixel_h` 持久化像素尺寸与 `idx_items_active_created` 活跃列表排序复合索引及独立 `pre-v5` 备份，见 `docs/specs/016-v2-perf-slim-overhaul.md`）。

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA user_version = 1;

CREATE TABLE items (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    kind          TEXT NOT NULL,
    storage       TEXT CHECK (storage IN ('managed','in_place','linked')),
    rel_path      TEXT,
    name          TEXT NOT NULL,
    ext           TEXT,
    size          INTEGER NOT NULL DEFAULT 0,
    mtime         INTEGER,
    inode         INTEGER,
    sha256        TEXT,
    source_path   TEXT,
    url           TEXT,
    body          TEXT,
    note          TEXT,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    deleted_at    INTEGER,
    trash_path    TEXT,
    missing       INTEGER NOT NULL DEFAULT 0,
    ocr_status    TEXT NOT NULL DEFAULT 'pending',
    ocr_error     TEXT,
    ocr_attempts  INTEGER NOT NULL DEFAULT 0,
    thumb_status  TEXT NOT NULL DEFAULT 'pending'
);

CREATE TABLE tags (
    id    INTEGER PRIMARY KEY,
    name  TEXT NOT NULL COLLATE NOCASE UNIQUE
);

CREATE TABLE item_tags (
    item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (item_id, tag_id)
);

CREATE TABLE ocr_text (
    item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    text    TEXT NOT NULL
);

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- 正文由 Go 预切分：中文单字、其他词按空格分隔；使用 FTS5 默认 tokenizer
CREATE VIRTUAL TABLE items_fts USING fts5(body);
```

- `items.id` 为自增整数，`items_fts.rowid = items.id`；插入/更新/删除 FTS 行都直接按 id 定位，不依赖隐式 rowid。任何条目、标签、备注、OCR 变化都在同一事务内先删后插该行 FTS。
- `items_fts` 的正文由 `name + 标签 + note + url + body + OCR 文本` 拼接后预切分；中文单字用空格分隔，其他词保留原词。
- 时间字段统一 Unix 毫秒；`mtime` 保留文件原始修改时间；`missing` 为 0/1；`sha256` 在导入时计算，用于重复提示。
- `ocr_status`：`pending / processing / ready / no_text / failed / not_applicable`；`thumb_status`：`pending / ready / failed / not_applicable`。
- 索引：

```sql
CREATE INDEX idx_items_kind          ON items(kind);
CREATE INDEX idx_items_name          ON items(name);
CREATE INDEX idx_items_missing       ON items(missing);
CREATE INDEX idx_items_deleted       ON items(deleted_at);
CREATE INDEX idx_items_ocr_status    ON items(ocr_status);
CREATE INDEX idx_items_thumb_status  ON items(thumb_status);
CREATE INDEX idx_item_tags_tag       ON item_tags(tag_id);
CREATE UNIQUE INDEX idx_items_rel_path
    ON items(rel_path)
    WHERE rel_path IS NOT NULL AND deleted_at IS NULL;
```

## 四、核心流程与接口契约

### 4.1 收容（文件 / 文本 / URL / 备注）

1. 判定类型与来源：库外文件 → `managed`；库内文件 → `in_place`；URL → `link`；文本片段 → `note`。
2. `managed`：写入 `.assetry/tmp/<临时名>` → fsync → 独占落位到 `files/<原名>`（同卷优先 clonefile；目标已存在即失败，冲突换 `名 (2).ext` 重试，绝不覆盖）。落位前校验 `files/` 是库内真实目录（符号链接指向库外就拒绝）。`in_place` 不复制，只记录相对路径；是否 in_place 按真实路径（解析符号链接）判定，链接指向库外按 managed 处理。
3. 同一 SQLite 事务写 `items`、标签、`items_fts`，并投递 OCR/缩略图任务；数据库失败则删除刚落盘的 managed 文件。
4. 启动时清空 `tmp/`；已落位但未记账的文件由对账补成 `in_place`。
5. 剪贴板或拖放图片字节直接写入库内（不落系统临时目录，`UI` 不再写系统临时文件），文件名 `剪贴板-<yyyyMMdd-HHmmss.SSS><ext>`（毫秒时间戳）；同一秒乃至同一毫秒多次粘贴通过 `名 (2).ext` 冲突后缀全部保留（S2 实测）。图片字节优先按文件头嗅探 PNG/JPEG/GIF/TIFF；嗅探不出但调用方给出的扩展名属于图片类型（如 `.heic`/`.webp`/`.bmp`）时按该扩展名接收；两者都识别不出才拒收并提示，不造卡片。
6. 文本类文件取前 256 KB，HTML 去标签后写入 `body` 并进搜索；PDF 正文 v0.1 不抽取，先按文件名搜索。

**约束**：库外文件只读；绝不覆写用户原有文件；0 字节文件、目录、失效路径拒收。托管副本与 in_place 原文件必须区分，删除时提示不同。删除、撤回放回与 tmp 清理都必须先校验真实路径（解析符号链接后）在库内，指向库外的操作一律拒绝并明确报错。

### 4.2 检索

- 中文按单字切 token；查询转 FTS5 短语：`资产` → `"资 产"`，因此单字查询无需 LIKE。
- 非中文词按原词加前缀匹配（`word*`）；每个用户输入词都加引号并转义，防止 FTS5 语法注入。
- 兜底：正常路径两字与单字都走 FTS 短语，不依赖 LIKE；仅当 FTS 异常时，1 字查询退回 LIKE。
- 范围：文件名、标签、备注、来源 URL、文本正文、OCR 正文；多条关键词沿用「同时满足」语义。OCR `failed` 的诊断文本只供展示，不进入 FTS。
- 主窗 `FilteredItems` 与刘海 `NotchFilteredItems` 已接 `items_fts`，查询结果回填路径与展示字段；缓存按搜索条件与修订号复用，内容变更使查询缓存失效，媒体属性补齐只更新对应分组和检索修订号。
- 普通文本/代码读取前 256 KB；HTML 完整读取并去标签，再按可见正文的前 256 KB 做 UTF-8 边界截断。打开可写库时会自动执行一次幂等清理（`meta['fts_failed_ocr_cleaned']='1'`），清除早期旧库可能残留进 `items_fts` / `ocr_text` 的 `failed` OCR 诊断文本；同时提供 `LibraryStore.RebuildFTS()` 支持按需全量重索引。
- 目标：10k 条目常用两字查询 < 50 ms；S3 真实临时库基准 `333662 ns/op`（约 0.33 ms）。

#### 4.2.1 个人标签与历史检索（033）

- 主库的正式标签沿用 `tags`、`item_tags` 和 `meta.user_tags_v1`。个人词表 `meta.personal_tags_v1` 记录别名、归档状态、按标签和资产 UID 排除的候选、最近一次删除可恢复的关联。无组名继承。主库操作跳过收藏及截屏，合并与改名保留旧名为别名，标签关联与 FTS 同事务更新，素材撤回快照同步跟随。归档保留精确搜索和已有关系。
- `Search` 的主库查询将时间、显示方向、像素、比例、主色、大小、时长与格式解析为必须同时满足的条件。比例按宽高交叉相乘，未知属性不匹配。多个 `#标签` 取交集。整句加引号按全文词检索。普通检索先返回直接命中，再补充相似项。时间词在执行时按本地日历解释。
- `relatedTag` 只在主动查看单个标签的相关素材时传入，跳过已标、已拒绝和缺失项。以直接文本、画面分类、文字向量和最多 8 个已标图片样本召回。明确筛选先于相似度排名，文字和图片的余弦阈值分别为 0.65、0.83，向量补充最多 32 项。检查器最多建议 5 个现存未归档标签，点击才写入。阈值属于初始经验值。
- `NextVisualIndexJob` 分批检查主色队列并逐项在后台调用 Swift `media_facts`。ImageIO 和 AVFoundation 读取显示尺寸与时长，Vision 分类保留高置信度词及部分中文对应词。仅在 UID、文件时间及大小仍匹配时写入 `meta` 的 `media_facts_v1:<uid>`，不上传图像。损坏时记录日志并重算，分类失败保留可用尺寸，下次开库重试。用户另行配置的文字向量服务沿用现有设置。
- `SaveSmartViews` 将查询、筛选、范围、排序、语义开关以及 035 智能标签规则组的 `tags`（ALL）/ `tagsAny`（ANY）/ `tagsNot`（NOT）写入偏好（旧配置缺省 `tags_any` / `tags_not` 视为空切片）。侧栏仅列出已保存的条件，点击按最新索引重新执行，编辑或移除不改原标签与资产；单标签重命名/合并/删除同步更新三槽引用。`Search` 非收藏范围含任意标签槽时统一经 `discover` 解析别名并执行三槽交并排除，收藏搜索保留原有独立范围与排序。

### 4.3 删除与撤回

- 文件条目：`mygo` 的 `Shell.TrashItemResult` 移入系统废纸篓并返回废纸篓路径；数据库软删除：写 `deleted_at/trash_path`，保留标签、备注、OCR 与 id，同时删除该条目的 FTS 行（避免删掉的条目仍被搜到）。
- `in_place` 条目删除的是用户自己的文件，必须明确提示后执行；`linked`（v0.2+）所在挂载默认 `read_only`，永远不删库外原文件；仅用户显式授权 `managed_trash` 的挂载允许移入系统废纸篓且可撤回（8.2）。
- 撤回：把文件从 `trash_path` 放回原 `rel_path`（冲突加后缀），恢复同 id、同标签、同备注、同 OCR 文本，并重建 FTS 行。应用内撤回按本次启动内删除记录的后进先出顺序逐条恢复；v0.1 无独立回收站界面。Finder「放回原处」是否可用取决于 `mygo` 的废纸篓调用，S2 实测；不可用时应用内撤回仍须成立。
- 文件若被 Finder 放回原路径，对账在 `rel_path` 重新出现且 inode 与软删除记录一致时清除 `deleted_at/trash_path`，恢复原条目与 FTS，不新建重复行。
- 普通 `note`/`link` 软删除满 30 天后物理清除（打开可写库或对账时执行）；普通文件条目的废纸篓路径在对账时若确认废纸篓目录在线且文件已不存在（`os.ErrNotExist`），则物理清除该行、其 FTS 行、关联血缘与孤立标签，并同步剔除内存撤回栈（外接盘/废纸篓目录不可达时保守跳过）。**凡带 `external_source` + `external_id` 的外部书签/剪藏软删除行永久保留作墓碑**，绝不物理清除（保障 7.6 永不重同步契约）。

**S2 实现契约（已落地、单测覆盖）**：

- 废纸篓经 `TrashService` 小接口包住（`MoveToTrash` / `PutBack`）；生产实现走 `mygo.Shell.TrashItemResult`，单测注入临时目录实现，普通单测绝不触碰真实废纸篓。真实废纸篓只在门控集成测试 `ASSETRY_TRASH_INTEGRATION=1` 中经 `go run -tags assetry_selftest ./cmd/assetry --trash-selftest …`（需 `ASSETRY_TRASH_SELFTEST=1`）实测；自测入口只存在于测试专用构建，默认 `go build ./cmd/assetry` 产物里没有这个参数。
- 刘海撤回语义（S2 第 2 轮拍板）：撤回 `in_place` 条目只提示「库内原文件，请回主窗确认」，不在刘海直接移文件；撤回托管副本直接移入系统废纸篓。系统调用成功但未返回废纸篓路径时只恢复条目信息并提示，不推断文件位置。
- 删除顺序：先按真实路径确认文件在库内，再执行废纸篓移动，最后软删除数据库。废纸篓调用报错时不再由「原路径没有文件」推断移动成功：文件仍在原位 → 中止并保留现场；原路径已无文件但调用报错 → 状态不明，明确报错并中止，不写软删除。数据库写入失败 → 尝试 `PutBack` 回原位；回滚失败时明确写出文件仍在废纸篓的真实路径，不再声称「文件与条目均已保留」。系统调用成功但未返回废纸篓路径时，继续软删除并提示「撤回只能恢复条目信息」。
- `in_place` 删除必须二次确认：`DeleteItem` 返回 `DeleteNeedsInPlaceConfirm` 并挂起 `PendingInPlaceDelete`，检查器展示「确认移入废纸篓 / 取消」，确认走 `ConfirmPendingInPlaceDelete`。`DeleteItem` 返回 `DeletePerformed / DeleteNeedsInPlaceConfirm / DeleteFailed`。
- 撤回：`PutBack` 到原 `rel_path`，放回前校验目标父目录真实路径在库内（符号链接指向库外时拒绝放回，文件留在废纸篓并明确报错），路径被占用时落位 `名 (2).ext` 并同步更新 `rel_path`；同一事务清 `deleted_at/trash_path`、重建 FTS 行，id、标签、备注、OCR 文本原样保留。文件放回失败或数据库恢复失败都显式报错，不静默变更。
- 撤回回滚：数据库恢复失败时把文件重新移入废纸篓，用 `MoveToTrash` 返回的新路径（系统可能改名）同时更新撤回快照与数据库 `trash_path`；数据库写不进去时至少更新内存快照，并在错误信息里写明文件当前位置。
- 同名与符号链接（返修第 1 轮）：入库落位用「目标已存在即失败」的排他移动（`os.Link` 的 `EEXIST`，失败后换下一个 `名 (N).ext`），同名判断交给文件系统，覆盖大小写、NFC/NFD 与并发撞名；不支持硬链接的卷退回 `Lstat` 检查 + `Rename` 并记录竞态窗口。入库判定 in_place、删除、撤回放回与启动清空 `tmp/` 都按 `filepath.EvalSymlinks` 真实路径校验。
- 切库（包括新库挂载失败）与退出时清空连续撤回栈及待确认删除；快照记录所属库根路径，撤回前再次校验，避免跨库误用废纸篓路径。
- 主窗提示条与 `Cmd+Z` 都可逐条撤回删除；提示条只在当前提示由删除流程产生、且没有待确认的 in_place 删除时显示「撤回」（`CanUndoFromBanner`），`HasUndoableDelete` 表示内存撤回栈非空。待确认期间删除托管条目会清掉待确认状态，原文件不动。
- 删除成功提示 3 秒后自动关闭，递增令牌避免旧定时器误关新提示；手动关闭也会使旧定时器失效。错误、待确认与撤回结果提示不自动关闭。刘海「撤回刚收容」不进入连续删除撤回栈，也不清掉此前删除记录。
- `~/.Trash/.DS_Store` 的 put-back 记录受 macOS TCC 保护（读取报 `operation not permitted`），自动化只能观察到系统在移入瞬间改写该文件；`ptbL/ptbN` 内容需人工确认。
- 真实废纸篓移入 + 取回实测（S2 第 2 轮）：内置盘与本项目外接盘（`/Volumes/Tree`，系统废纸篓落在 `/Volumes/Tree/.Trashes/501/`）各跑一次，系统均返回废纸篓路径；生产代码 `PutBack` 放回后原路径内容逐字节一致、废纸篓里那一项消失、目标目录无 `.assetry-restore-*` 暂存残留，两块盘均未出现 EPERM。
- 跨卷门控实测（S2 第 3 轮）`TestS2RealSystemTrashCrossVolumePutBack`：需同时设置 `ASSETRY_TRASH_INTEGRATION=1` 与 `ASSETRY_TRASH_INTEGRATION_XVOL_BASE`；探针放内置盘系统临时目录 → 移入真实废纸篓（启动卷）→ 生产 `PutBack` 放回到目标盘目录，走 EXDEV 暂存复制分支。断言四点：内容逐字节一致、废纸篓内那一项已消失、目标目录预置的用户文件原样保留、目标目录无暂存残留。
- 放回跨卷暂存文件名为 `.assetry-restore-<随机后缀>.tmp`（同目录 `os.CreateTemp` 创建，权限 0644 仅适用于支持 POSIX 权限的卷），固定短前缀、不拼原文件名（原文件名 233 字节以上时拼出来会撞 `ENAMETOOLONG`）；不再使用固定名字避免截断同名文件。**任何目录都不按通配规则扫描删除残留**：目标目录可能就是用户自己的目录，按前缀删会误删用户文件，也会删掉另一次撤回正在写的暂存文件（S2 第 3 轮 B4）。崩溃遗留的 `.assetry-restore-*.tmp` 由 S5 对账忽略或走需用户确认的清理，本轮不自动清理。

### 4.4 OCR 队列

- 仅图片入队；状态 `pending → processing → ready | no_text | failed`，非图片为 `not_applicable`。
- 并发固定为 2；单张 30 s 超时；失败自动重试 1 次，之后进入 `failed`，检查器支持手动重试（清零 attempts）；错误写入 `ocr_error`、次数写入 `ocr_attempts`。队列按 `created_at` 升序取 `pending`。
- 应用重启时把 `processing` 全部改回 `pending`，并对本次中断领取的 attempts 回退 1（下限 0）；真实失败次数保留，避免吞掉自动重试预算。队列持久化在 SQLite，不靠内存。
- 禁止占位实现：不得直接写 `ready` 或假正文；Helper 缺失、超时、解码失败都必须显示 `failed` 且可重试。
- 已交付接口：`NextOCRJob`、`CompleteOCR`、`RetryOCR`、`ResetInterruptedOCR`、`PendingOCRCount`、`SetOCRClient`、`SetOCRTimeout`、`OCRContext`、`RunOCRJob`；队列 DB 方法位于 `internal/core/ocr_queue.go`。

### 4.5 缩略图

- Swift Helper 用 `QLThumbnailGenerator` 生成 `.assetry/thumbs/<id>.jpg`；失败回退类型图标。
- 视频帖 `poster_url` 轻封面图拉取（010）：仅对 `kind='link'` 且 `external_meta` 含合法 `poster_url`（顶层或 `media_items[0]`）的条目入队，经注入的 `PosterFetchFunc`（UI 层复用 `bridge.ImageFetcher` 防 SSRF 与代理链路）拉取字节，并经图片魔数校验（PNG / JPEG / GIF / TIFF / WebP）后原子写入 `.assetry/thumbs/<id>.jpg` 并置 `thumb_status='ready'`；绝不写入 `files/`、不污染对账；拉取或格式失败时静默置 `failed`（不弹主窗错误横幅），由帖子流优雅回退为深炭暖灰小播放方卡，保留 `RetryThumb` 手动重试。
- 内存缩略图缓存有上限（LRU），绘制路径只读缓存与缩略图，绝不解码原图。
- 类型图标由 UI 绘制，不落盘；视频/音频/压缩包等没有可用 Quick Look 缩略图时使用图标。

### 4.6 对账与库离线

- 触发：库打开时后台执行 + 手动「重新扫描」按钮；v0.1 不做实时文件监听。
- 只做 `stat`，不算哈希；10 万文件实测约 0.38 s。
- 新文件 → 新增 `in_place`；文件消失 → `missing=1`，保留记录；文件重新出现 → `missing=0`；大小/mtime 变化或同路径 inode 变化 → 刷新并重排 OCR/缩略图；同 inode 且 size/mtime 与旧记录一致、本次扫描中一旧路径消失一新路径出现 → 视为改名，保留标签与备注并更新 FTS 文件名；inode 相同但 size/mtime 不符时按替换或新文件处理，避免 inode 复用误判。
- 库根目录不可达 → 「库离线」只读态：不标记 `missing`、不清表、不自动建新库；恢复后重新对账。启动恢复阶段遇到上次主库路径失联（`DirectoryMissing`）时同样进入「库离线」只读态（`db=nil`、不建目录）；`Reconcile()` 在 `db==nil` 时保留离线态，用户点击「重新检测 / 重试扫描」后由 UI 走 `selectLibrary` 重新挂载恢复。
- 启动时清空 `tmp/`；对账顺带处理「已改名但未记录」的文件。

### 4.7 备份与损坏恢复

- 每天第一次打开库前先执行 `quick_check`；通过后若当天还没有备份，复制 `assetry.sqlite`（若存在 `-wal` 一并复制）到 `.assetry/backups/<YYYYMMDD>.db`；同一天不覆盖已有备份，数据库损坏时不复制坏文件。保留最近 7 份。
- 关闭时 checkpoint WAL；`mygo` 的 SQLite 不支持 `VACUUM INTO`，备份用文件复制。
- 打开时 `quick_check` 失败 → 提示使用最近备份恢复；用户不恢复或备份不可用 → 只读打开，不静默重建空库。无可用备份、只能从文件重建时，仅能恢复文件名/大小/时间/类型为 `in_place` 条目，标签/备注/OCR 无法从文件还原。
- 库无写权限或原生库加载失败 → 白话错误 + 保留现场，不吞错。

### 4.8 线程与 UI 边界

- 状态与数据库变更只在主线程；OCR、缩略图、对账 worker 通过 `win.Update` 回传结果，再由主线程写库/刷新。
- 绘制代码只读；UI 不直接写盘，剪贴板落盘、文件复制、废纸篓操作全部在 core。
- 界面状态只在 `internal/ui`：刘海状态机、提示文案、主窗筛选/选中、原型演练投影与卡片外观均由 `ViewState` / `cardpresent` 持有与计算，core 不读写这些字段（`verify.sh` 第 8 步守卫）。
- core 不再直接写提示文案，改为经注入的 `Notifier.Notice(Notice{Channel, Kind, Text})` 通知界面：`Channel` 区分主窗与刘海，`Kind` 区分删除成功（可撤回）、错误、普通信息与撤回结果，界面据此更新提示文案、撤回按钮绑定与刘海错误回到展开态（删除成功提示的 3 秒自动关闭仍由删除调用点显式安排，沿用递增令牌防误关）；未注入时为空实现，不 panic。
- 检索由界面把 `ItemQuery{Text, Filter, UntaggedOnly}` 与条目 ID 作为参数传给 core（`FilterItems` / `ItemByID`），core 只返回结果，不保存搜索词或选中项。
- 所有跨线程结果携带条目 id 与版本，主线程丢弃过期结果；已删除或已变更条目的 OCR/缩略图结果不写回。
- S4 由 `AppController.pumpOCR` 在主线程最多领取 2 个任务；worker 只执行 Helper 子进程，结果经 `win.Update` 回到主线程调用 `CompleteOCR`。`ocrGeneration` 在切库时递增，旧库在途结果不再回写新库；退出与只读状态停止领取。

### 4.9 OCR Helper 协议

- 单次一个请求：无位置参数时从 stdin 读取 `{"op":"ocr","path":"<绝对路径>"}`，stdout 输出一行 JSON；`out` 留给 `thumb`。`--check` 保留健康检查；多余位置参数属于用法错误。
- 成功输出 `{"status":"ready","text":"..."}` 或 `{"status":"no_text"}`；失败输出 `{"status":"error","error":"中文说明","code":"unsupported|decode_failed|timeout|io"}`。退出码 0=成功/无字、1=识别或输入失败、2=用法错误。
- Go 侧设置 30 s 超时并负责终止子进程；退出码 1 时仍解析 stdout 的错误码；非 JSON 输出按 `io` 失败。Helper 不读网络、不下载模型。
- Helper 定位顺序：`ASSETRY_OCR_HELPER`（配置错误直接报错）→ 可执行文件同目录 → 从可执行文件位置推导项目根下的 `ocr-helper/.build/debug/assetry-ocr-helper` → 当前工作目录下的同一开发路径；`.app` 内嵌与签名留到打包阶段。
- S4 仅实现 `ocr`；`thumb` 与未知操作返回 `unsupported`。Swift 侧 `pdftext` 留到 v0.1 后，用 PDFKit 补；v0.1 不抽 PDF 正文。

### 4.10 收藏夹双区分离、可扩展设置与 AI 标题摘要队列（010）

- **平台识别与双区归属（`internal/core/platform.go`）**：按 `ExternalSource` 与 `SourceURL` 主机名识别外部内容平台（`x` / `douyin` / `bilibili` / `youtube` / `zhihu`）；命中平台且属于外部导入（`ExternalSource != ""` 或 `Storage == ""`）的条目归入「收藏夹」，固定使用横向帖子流（`internal/ui/feedview.go`）；本机拖入/粘贴/索引文件与普通网站剪藏归入「素材库」，保持瀑布流画廊。侧栏「类型」仅统计与筛选素材库；「收藏夹」下方动态列出组卡数 `> 0` 的平台子项；「标签」跨全库检索并在结果全为收藏夹组卡时切换帖子流；跨区搜无结果时展示跨区引导跳转。
- **AI 配置文件与 SSRF / 凭据安全（`internal/core/ai_config.go`、`internal/core/ai_client.go`）**：
  - 配置文件落盘于 `os.UserConfigDir()/assetry/ai-config.json`（目录 `0700`、文件 `0600`、复用 `internal/core/configfile.go` 的 `WriteConfigFileAtomic` 原子写入），绝不写入资产库目录或日志；011 升级为 v2 多提供方结构（`{ "version": 2, "providers", "features", "rules" }`），兼容读取 010 v1 扁平配置（仅在内存升级、首次保存前自动备份 `ai-config.v1.bak.json`），更高未知版本只读拒写，损坏文件保留原文件并另存 `.corrupt-` 备份。
  - `ValidateAIBaseURL` 仅放行本机环回 `http://`（`127.0.0.1` / `localhost` / `[::1]`，供 Ollama/LM Studio/Magpie 使用）与公网 `https://`；`OpenAICompatClient` 将 `chat` 与新增 `AIModelLister.ListModels`（`GET <BaseURL>/models`，兼容 `data[].id` 与 `models[].name`，去重排序上限 500）统一收敛到 `doGuardedRequest`，共用 `DialContext`/`Control` 防 DNS 重绑定、代理目标本地 DNS 预检、逐跳重定向守卫（最多 3 跳、禁 HTTPS→HTTP 降级、禁跳环回/内网、跨 Host 剥离 `Authorization`）、1MB 上限与 `redactAPIKey` 密钥脱敏。
  - 前端设置抽屉（`frontend/src/components/SettingsModal.vue`，016 已退役旧原生 `settingswindow.go`）以 `core.MaskAPIKey` 掩码展示密钥，密码输入框默认掩码防无障碍树与日志明文泄露，并提供 OpenAI 兼容 / Ollama / LM Studio 一键预设与模型探测。
- **异步 AI 标题摘要队列（`internal/core/ai_summary_queue.go`）**：
  - 按 `features["title_summary"]` 绑定的提供方与模型执行（任务记录 `ProviderID`），未开启或未配置时零网络请求；主线程由 `AppController.pumpAISummary` 按固定并发 2 调度，失败遇库只读/失联/写库错误立即止损停拉；批量补生成按 `aiBatchKeys` 优先领取且不作废在途自动任务。
  - 用户在详情页手动改名（`UpdateTitle` / `UpdateGroupTitle`）自动写入 `external_meta.title_locked = true`；队列写回时先在数据库侧复验 `title_locked` 并用原值 CAS 事务守卫提交，多成员组按 `processing > pending > failed > 全员 ready > ""` 聚合状态；成功同步更新同组全部成员 `items.name` 与 `items_fts`，失败仅记 `ai_title_status="failed"` 与脱敏 `ai_title_error`，绝不覆写原规则标题。
  - 只读打开（`OpenInReadOnlyProtection`）、失联（`enterDisconnectedState`）、关闭、切库与停止补生成（`StopAISummaryBackfill`）均推进队列代际作废在飞结果；`ResetInterruptedAISummary` 在可写开库时回收遗留 `processing` 状态。

### 4.11 账户卡片、独立原生设置窗口、动态主题字号与规则三段式试跑（011）

- **侧栏底部账户卡片与软件更新契约（`internal/ui/sidebar_account.go`、`internal/core/update.go`）**：主窗侧栏底部移除三排按钮，改为本地账户卡片（`ui.MenuBase` 向上弹出窗口顶层圆角菜单：设置 `⌘,`、重新扫描、切换资产库）与最右侧独立软件更新图标按钮；`UpdateService` 定义检查/下载/安装契约，本期默认注入 `UnconfiguredUpdateService` 如实反馈「尚未接入」，绝不伪造「已是最新」。
- **动态外观、统一字号 token 化与偏好持久化（`internal/ui/appearance.go`、`internal/ui/preferences.go`）**：`preferences.json` 存本地账户档案、外观（4 套预设含墨玉暗夜、主色/底色 `#RRGGBB` 自定义、`ui.FontFamilies()` 系统字体、`FontScale` 三档 `0.9/1.0/1.1`）与快捷栏开关（显隐刘海、悬停开关/延迟、快记/最近收容架/整理小条开关）；`applyAppearance` 集中重算 `tokens.go` 主色与全部派生别名并同步两窗 `SetBackgroundColor`，主窗/帖子流/设置窗统一经 `fs()` 缩放字号；刘海采用独立 `ColorNotch*`/`ColorNotchWarn` 与固定字号，隐藏最近收容架时同步收窄展开态窗口高度 102pt。
- **AI 功能规则与三段式单条试跑（`internal/core/ai_rules.go`、`internal/core/ai_rule_trial.go`）**：内置不可删「内容蒸馏」种子规则与可增删自定义规则（作用域含库路径/分区/平台/类型/标签，产出限定 `meta` 或 `note_append`，绝不抢写标题）；试跑分三段：`PrepareAIRuleTrial`（主线程抓取全组成员 `external_meta` 与 `note` 快照及 OCR 文本）→ `RunAIRuleTrial`（worker 经 `AIChatCompleter` 纯联网预览，不写库）→ `ApplyAIRuleTrial`（用户确认后在单事务内带 CAS 落库：`meta` 写入 `external_meta.ai_outputs[rule_id]` 并校验 16KB 上限；`note_append` 对 X 帖以 `ExtractGroupUserNote` 为基底、旧库帖先保全原帖正文到 `external_meta.text` 再同步写全组成员与重建 FTS）。

### 4.12 AI 完整标题与概要、多选参数模型池、调色盘与紧凑字号调节器（012）

- **标题与完整概要双输出闭环（`internal/core/ai_client.go`、`ai_summary_queue.go`、`sqlite_repo.go`）**：
  - 新增 `AITitleSummaryClient.SummarizeTitleAndSummary`（兼容既有 `AIClient.SummarizeTitle` 替身），单次请求结构化返回精炼标题与完整概要（100~300 字要点或段落，上限 1200 字，支持 JSON / Markdown 代码块 / 多行纯文本容错解析）；领取任务自动读入组内 `ocr_text`，并按所选模型的 `ContextWindow`、`MaxOutputTokens`、`ReasoningEffort`、`Temperature` 动态放大输入长度与输出上限，避免思考模型被截断。
  - 概要落盘于已有 `external_meta.ai_summary`（零 SQLite 迁移），`buildItemFTSBody` 同时索引 `AISummary` 与 `AIOutputs`；已总结条目在 `external_meta` 记 `ai_title_status="ready"` 与 `ai_summary`，再次触发批量总结时自动跳过不重复总结；帖子流卡片（`feedview.go`）不展示多余的 AI 成功/失败状态标，有概要时直接呈现 3 行概要；右侧检查器（`mainwindow.go`）展示「AI 概要」与「AI 规则产出」卡片（重新生成按钮仅保留 `↻` 图标与精简悬停提示，无冗余引导文案；锁定标题时走 `SummaryOnly=true` 仅更新概要）。
- **多选参数模型池与统一下拉搜索选择器（`internal/core/ai_contracts.go`、`ai_settings.go`、`internal/ui/settings_models.go`）**：
  - `AIProvider.EnabledModels []AIEnabledModel`（v2 向后兼容可选字段，旧配置无此字段时自动汇总已有功能/规则绑定模型兼容入池）支持单模型独立配置 `Alias`、`ContextWindow`（`1024..2000000`，默认 `32000`）、`MaxOutputTokens`（`64..65536`，默认 `1024`）、`ReasoningEffort`（默认/关闭/低/中/高/极高）、`Temperature`（可选 `0..2`）与 `SupportsVision`。
  - 提供方内采用「搜索框 + 多选列表 + 手动添加」一体式下拉面板勾选启用模型；下游「标题与概要」「内容蒸馏」「自定义规则」通过统一「下拉 + 搜索」控件直接从 `AISettings.AllEnabledModels()` 选定模型，请求自动携带该模型的配置参数。
- **外观调色盘与紧凑像素字号调节器（`internal/ui/settings_appearance.go`、`appearance.go`、`preferences.go`）**：
  - 强调主色与窗口背景色设置栏均接入原生 `ui.ColorWell` 调色盘（点击展开饱和度/明度色板、色相滑条与 Hex 输入，实时重算全量语义令牌并 0600 去抖落盘），与 `#RRGGBB` 精准输入并列。
  - 字号调节栏收敛为紧凑单行 `[ 13 ] px ⌄` 调节器（`ui.Popover` 下拉切档，覆盖 `10~18px`，按 `px / 13.0` 映射至 `FontScale`，基准 `13px = 1.0x`）；顶部刘海继续保持独立深炭外观与固定字号。

### 4.13 缩略图自愈、可见优先与卡片媒体降级（019）

- **幽灵 ready 自愈（`RepairMissingThumbs`，`internal/core/thumb_queue.go`）**：Hub/单库加载时在 `ResetInterruptedThumb` 之后扫描 `thumb_status='ready'` 且在缩略图范围内的条目，最终缩略图文件缺失/为空 → 批量回退 `pending`（同步内存状态并失效一次检索缓存），随后既有泵队列自动重生成；只读/失联/未挂载跳过。背景：旧 V3 库导入只搬条目行未搬 thumbs 文件，产生 98 项「状态 ready、文件不存在」的幽灵条目（2026-12-10 真实库只读核查），媒体代理对其返回 404、前端破图。以文件存在为准的校正是根治口径。
- **可见优先领取（`SetThumbPriority`）**：门面登记前端画廊可见区封面 id 的优先顺序（仅排序、主线程写、非法 id 剔除），`NextThumbJob` 先领优先列表内的 pending、其余按 `created_at`；不改变状态机与 pace 节流。前端在 GalleryView 可见集变化时 250ms 防抖上报，失败静默退回创建时间序。
- **悬停视频与富占位 DTO**：`ItemGroupDTO.hoverVideoUrl` 为组内首个视频成员媒体地址（画廊悬停播原视频，失败只禁本次悬停）；`ItemSummaryDTO.previewText`：note 类由内存 Note 截断填充，text/code 类在分页/分组构建时经 `LibraryStore.TextExcerpts`（substr 限长）批量填充（无正文则缺省）。前端 `useHeldImage` 增 `failed` 状态与 fallback（图片类原图）链，六界面共用；画廊图失败按 URL 记账切富占位——笔记显示正文节选（TextPreview 模式），其余显示大字标签面（FilePreview 模式）。**追加拍板（乙）**：text/code 卡有节选时直接以节选为封面、不再用 QL 方图当卡面（QL 图保留给检查器详情），分诊卡同口径。
- **悬停网页实时预览（020）**：`ItemSummaryDTO.hoverHtmlUrl` 仅本地 `.html/.htm` 条目填充，指向 `assetry-media://web/<uid>` 沙箱路由（见 9.1 无锁媒体协议）；画廊在指针悬停时以同尺寸沙箱 iframe 实时渲染动画（离屏放大反而被 WebKit 暂停 CSS 动画，故不缩放），检查器打开即渲染。音频卡面同手势解码真实波形（`utils/waveform.ts`，按媒体地址缓存、失败回落占位）；字体卡以 FontFace 实载字样、EPUB 以书名封面呈现，均为真实数据不伪造。检查器预览图另修复网格高度塌陷（预览栈改绝对定位填满）——此前恒空白而非本次引入。

## 五、数据流（核心路径）

1. **拖入收容**：文件/图片/音视频拖向刘海或主窗 → `StorageCore` 判定类型 → managed 复制（同卷 clonefile）或 in_place 索引 → 事务写 `items` + FTS → 缩略图/OCR 入队 → `win.Update` 刷新货架与刘海整理条。
2. **检索复用**：搜索框输入 → Go 切分中文单字 → FTS5 短语查询 → join `items` → 主窗瀑布流 → 选中在检查器展示备注/Prompt、复制或向外拖出。
3. **删除撤销**：删除 → 系统废纸篓 + 软删除 → 撤回 → 文件回原路径、数据库恢复同 id 标签/备注/OCR。
4. **对账恢复**：库打开 → 后台 stat 扫描 → 新增/缺失/改名/变更分别处理 → 库离线则只读等待恢复。

## 六、浏览器扩展架构（v0.2）

> 对应规格为 004 与 027。纯原生 JS、Manifest V3、零构建依赖，Chrome 与 Edge 共用 `browser-extension/` 目录。

```mermaid
flowchart LR
    XTap["content/x-tap.js<br/>(x.com MAIN · document_start)<br/>Hook fetch/XHR · 签名 postMessage"] -->|"同源防伪 postMessage"| XBridge["content/x-bridge.js<br/>(x.com ISOLATED · document_start)<br/>验签 · 解析 TimelineAddEntries · 慢速滚动"]
    Popup["popup.html / popup.js<br/>收集 / 选择与整理 / 连接 / 书签同步"] <-->|"chrome.runtime / tabs"| SW["background.js (Service Worker)<br/>Token · 去重拆卡 · 原图拉取 · 右键/快捷键"]
    XBridge -->|"chrome.runtime.sendMessage"| SW
    SW -->|"127.0.0.1:&lt;port&gt; /v1/*"| Bridge["assetry 本地桥接服务"]
```

### 6.1 文件与职责

| 文件 | 运行环境 | 职责 |
|---|---|---|
| `browser-extension/manifest.json` | 清单 | MV3 最小权限（`storage`/`activeTab`/`scripting`/`contextMenus` + 顶层 `commands`；`host_permissions` 限定 `x.com`/`twitter.com`/`pbs.twimg.com`/`127.0.0.1`；`optional_host_permissions` 仅 `http://*/*` 与 `https://*/*`，右键时按目标网站或媒体主机申请，不申请 `<all_urls>`） |
| `browser-extension/content/x-tap.js` | `MAIN` · `document_start` | 缓存原生 API 后非阻塞 Hook `window.fetch` 与 `XMLHttpRequest.prototype`，匹配 `Bookmarks`/`BookmarkFolderTimeline`，附带限流响应头通过签名同源 `postMessage` 转发 |
| `browser-extension/content/x-bridge.js` | `ISOLATED` · `document_start` | 生成一次性 256-bit 随机信道 ID 与签名种子（DOM 载体读后即焚），校验来源/单调序号/SHA-256 签名，解析 `TimelineAddEntries`（`sortIndex` 重排、`note_tweet` 长文、引用帖、原图/视频媒体、文件夹名），并执行 2.5~4s 随机抖动慢速滚动 |
| `browser-extension/background.js` | Service Worker | 管理本地端口（默认 `41627`）与配对 Token；直连 `/v1/health`、`/v1/pair`、`/v1/status`、`/v1/items/clip`、`/v1/x/bookmarks/check`、`/v1/x/bookmarks/sync`；实现高清原图下载、按图存储（`<tweet_id>#<序号>`，混合图+视频推文在 `#0` 附带 `media_items`，纯视频/GIF 推文传封面与原推链接，展示层按 008 聚合为单帖卡片）、分片防超限、限流暂停与中文错误提示 |
| `browser-extension/collect.js` | 弹窗与后台共用 | 用户打开弹窗、右键或按快捷键时，在活动标签页隔离环境识别作品与正文。目标链接无凭据读取，拒绝跳转，HTML 上限 4 MiB，仅在惰性模板解析。多项选择按标签页暂存于 session，超过 5 分钟或页面变化时丢弃 |
| `browser-extension/popup.html` / `popup.css` / `popup.js` | 扩展弹窗 | 当前页内容、选取多项、匹配平台单项收藏与标签、X 书签页同步及统计、配对和端口设置。无跨站清单 |
| `browser-extension/icons/icon-{16,48,128}.png` | 图标资产 | 标准 16/48/128 像素 PNG 图标 |

### 6.2 安全与接口边界

- **防伪信道**：`x-bridge.js` 与 `x-tap.js` 在 `document_start` 完成一次性随机 `channelId` + `channelSeed` 交接并立即擦除 DOM 属性；后续 `window.postMessage` 严格限定 `window.location.origin`（禁用 `"*"`），每条消息附带严格递增 `seq` 与 SHA-256 签名，防止页面脚本重放或冒充触发同步。
- **限流与早停**：命中 HTTP `429` 或 `x-rate-limit-remaining <= 5` 立即停止自动滚动并在弹窗展示倒计时，被动监听保持运行；快速增量模式下当整页推文全部命中 `check` 返回的 `existing_ids` 时自动早停。

### 6.3 纯逻辑单测（007）

- 测试位于仓库根目录 `test/extension/`（`load.cjs`、`x-bridge.test.cjs`、`background.test.cjs` 与 `fixtures/` 脱敏夹具），不放进 `browser-extension/`，不引入 `package.json` 或 npm 依赖。
- 加载器通过 Node 原生 `node:vm` 注入最小 `chrome`/`window`/`document`/`crypto` 替身加载原脚本：`background.js` 与运行在页面 `MAIN` 世界的 `x-tap.js` 零改动；运行在 `ISOLATED` 世界的 `x-bridge.js` 仅在 IIFE 末尾加一行受 `globalThis.__ASSETRY_EXT_TEST__ === true` 门控的只读测试出口。
- 纳入 `./scripts/verify.sh` 第 10 步，每次自检运行 `node --test test/extension/`，覆盖内容分流、授权、选择、目标作品识别、书签和握手。

### 6.4 X 帖子单卡逻辑聚合与统一呈现（008 / 009）

- 底层保持每张图片独立落盘于 `files/` 与独立 `items` 行（零 SQLite 迁移、不破坏对账/逐图 OCR/废纸篓，旧库既有拆卡数据自动生效）。
- `internal/core/item_groups.go` 与 `internal/core/post_content.go` 按 `SourceURL` 中的 `status/<tweet_id>`（或 `external_id` 推文 ID 前缀）派生内存分组键 `GroupKey`，通过 `GroupItems`、`GroupForItem`、`GroupMemberIDs` 聚合为单一帖子组卡，并从 `external_meta`（兼容旧库 `formatTweetNote` 文本）解析结构化作者、正文、引用与离线内容摘要标题（`DisplayTitleForGroup`；磁盘文件名仍保安全短名，数据库标题存可读摘要，旧库 `X-<handle>-<id>` 标题自动实时焕新，用户手改标题优先保留）。
- 主窗与刘海采用统一帖子画廊封面（有图一律 `ui.Cover` 满幅铺满并竖长图顶部偏上锚定，无图纯文字/视频走 U1 暖纸/暗炭封面；卡片底栏不展示「有字」角标）；右侧详情页对图片按真实比例自适应高度（`[110, 420]` pt，`ui.Contain` 无裁切），对无图 X 帖子渲染紧凑来源头卡，并提供专属「帖子内容」阅读与补充备注编辑卡片。

## 七、本地桥接服务与 SQLite V2（v0.2 / 009 动态端口）

### 7.1 本地桥接服务（`internal/core/bridge`）

- 只监听 `127.0.0.1:<port>`：默认采用动态区间 `41627..41646` 顺延监听（全满回退 OS 分配 `127.0.0.1:0`；若 20 个端口全满回退到系统随机端口，扩展无法在默认区间自动扫到，可在弹窗手动填入日志或 `bridge-runtime.json` 中的端口），并在 `os.UserConfigDir()/assetry/bridge-runtime.json`（目录 `0700`、文件 `0600`）原子记录当前端口与 PID（退出时仅在 PID 匹配时清理，绝不写资产库目录）；仅当显式设置 `ASSETRY_BRIDGE_PORT` 时严格锁定单端口，冲突才提示「本地桥接端口 <port> 被占用，浏览器扩展暂不可用」。
- 浏览器扩展自动发现零新增权限（已有 `http://127.0.0.1/*`）：所有带 `Authorization: Bearer` 的请求在发出第一跳前都必须先通过免鉴权 `GET /v1/health?nonce=<random>&extension_id=<id>` 与桌面端 `TokenSHA256` 派生的 `auth_proof` 校验，**在任何情况下均绝不向未验明身份的端口发送 Bearer Token**；真实 MV3 的 GET 请求可能没有 `Origin` 与 `Referer`，服务端以显式扩展 ID 选择已配对记录计算证明，其他写接口仍要求 `Origin` 与 Bearer。多实例按「已验明身份且库就绪 > 已验明身份」择优，记忆端口遇连接失败或非 assetry 404/错误响应时自动重发现并重试 1 次（手动锁定端口时保持锁定，弹窗支持「自动检测」解锁）。
- 每次请求校验 `RemoteAddr` 为回环、`Host` 等于 `127.0.0.1:<port>`、`Origin` 为 `chrome-extension://<32 位 a–p>`；写请求必须带已配对扩展的 `Origin`，`GET /v1/status` 允许不带 `Origin` 但仍需 Bearer。绝不返回 `Access-Control-Allow-Origin: *`，只对已配对来源回显精确值，并处理 `OPTIONS` 预检（`GET, POST` / `Authorization, Content-Type` / `Access-Control-Allow-Private-Network: true`）。
- 令牌为 `crypto/rand` 32 字节，明文只在配对成功响应出现一次；落盘只存 SHA-256 摘要、扩展 ID、客户端名与配对时间，位置 `os.UserConfigDir()/assetry/bridge-pairing.json`（目录 0700、文件 0600、临时文件 + rename），最多 8 个扩展，比对用常量时间；菜单「断开浏览器扩展连接」撤销全部配对。
- 失败尝试按来源统计：1 分钟内无效令牌或配对请求累计 10 次返回 `429 + Retry-After`；携带有效令牌的请求不受影响。同一时刻只允许 1 个待确认配对，其余返回 `429 pair_pending`；配对最长等待 60 秒，拒绝、超时与退出都按拒绝处理。
- 尺寸：JSON ≤ 4 MB、multipart ≤ 201 MiB（图片 ≤ 50 MiB，视频 ≤ 200 MiB）、sync 每批 ≤ 200 条、check 每次 ≤ 500 个 ID；`http.Server` 的 `WriteTimeout` 取 90 秒，必须大于 60 秒配对等待。
- 线程边界：handler 不碰 SQLite / `LibraryStore`，业务调用由 UI 层封装成闭包经 `mygo.RunOnMain` 投递到主线程，handler 最多等 30 秒（超时返回 500，不用 503）；base64 解码与参数校验在 handler 协程完成。写入成功后 UI 层调用 `invalidateAll` / `pumpOCR` / `pumpThumb`，新卡片立刻出现并进入既有队列。
- 投递取消标记：每次业务调用带一个 `bridge.Call`，闭包用 `call.Guard` 包裹。handler 到点而闭包还没开始执行时置取消标记并返回 `500 main_thread_timeout`（message 写明「本次未写入，可重试」），闭包之后即使被主线程执行也什么都不做；闭包已开始执行时 handler 等它跑完返回真实结果，绝不中途报失败。这样「扩展看到失败」与「库里没写入」始终一致，不会出现报错之后主线程又把整批写进库。等闭包跑完这段没有单独的时限：sync 闭包由下面的截止时间约束（每条之间检查），其余接口的闭包只做一次查询或一条写入；SQLite 每次操作自带 15 秒超时，不会无限期卡住。
- 接口与状态码：

| 接口 | 鉴权 | 说明 |
|---|---|---|
| `GET /v1/health` | 无（可选 nonce 质询） | `{"app":"assetry","protocol":"v1"}`；已配对扩展携带 `nonce` 时附带基于 `TokenSHA256` 派生的 `auth_proof` 供安全端口发现，不含库信息 |
| `POST /v1/pair` | 人工确认 | 阻塞等待主窗确认（≤60 秒）；允许返回 `{"token":...}`，拒绝/超时 403，已有待确认 429 |
| `GET /v1/status` | Bearer | `library_status` ∈ `ready/unmounted/read_only/disconnected` + `library_name`，不含路径，content_clip 表示支持显式内容归属 |
| `POST /v1/items/clip` | Bearer | JSON 笔记、图片、视频、收藏链接或 multipart 媒体。`destination` 为 `asset` 时进资产库，`collection` 时校验已启用平台并进收藏夹（视频一律转为 `kind=link` + `poster_url` 轻封面卡，不下载视频文件；multipart 视频在 `collection` 下明确拒绝），`tags` 为标签列表。省略归属保留旧客户端语义。原有链接接口仅兼容旧请求 |
| `POST /v1/x/bookmarks/check` | Bearer | 返回已完整归档的推文 ID（纯文字 `tid`；视频/GIF `tid#0` 且 `kind=link`；图片要求 `tid#0…tid#(media_total-1)` 全部存在） |
| `POST /v1/x/bookmarks/sync` | Bearer | 幂等写入，返回 `inserted/updated/skipped/failed/errors`；已存在条目只补缺失标签，绝不覆盖用户改过的名称与备注 |

### 7.2 SQLite V2 与 V3（`internal/core/schema`）

- **V2（`PRAGMA user_version = 2`）**：`items` 追加 `external_source` / `external_id` / `external_meta`，并建部分唯一索引 `idx_items_external_ref(external_source, external_id) WHERE 三者非空 AND deleted_at IS NULL`。历史 V1 与 V2 语句（含字面量 `PRAGMA user_version = 1` / `2`）永久冻结并由 `TestHistoricalMigrationSQLFrozen` 做 SHA-256 锁定。
- **V3（`PRAGMA user_version = 3`）**：
  - `items` 新增 26 位大写 Crockford Base32 ULID 列 `uid`（`itemSelectColumns` 列序 21，旧 V1/V2 库在只读保护打开时经 `TableColumns` 自动补空列别名兼容展示，绝不返回虚假空列表）；建 `CREATE UNIQUE INDEX idx_items_uid ON items(uid)`，以及 `trg_items_uid_required`（拒绝 `NULL` / 非 26 位 / 非法字符写入）和 `trg_items_uid_immutable`（禁止修改非空 `uid`）。
  - 历史行（含软删除行）按 `DeterministicULID(library_uid, created_at, "assetry-uid-v3|<id>|<created_at>")` 在单事务内以 250 行分批 `CASE` 原子回填并核验受影响行数；负时间戳统一归零；存在非规范既有 `uid`、异常列类型或重复值时拒绝升级并保持原版本号不变。
  - `meta['library_uid']` 写入 26 位 ULID 并在主库 `.assetry/library-id` 保存 `0644` 副本；V3 迁移前执行 `meta` / 文件 / 传入参数三方校验（`meta` 优先；无 `meta` 且文件合法时采用文件身份；文件损坏时拒绝静默生成新身份；重开冲突时以 `meta` 为准提示且绝不覆写磁盘副本）。
  - 路径支持 `0 → V1 → V2 → V3`、`1 → V2 → V3`、`2 → V3`、`3 → 不动`、`>3` 拒绝打开；存在历史数据的库升级前先复用经 `VerifyAndCheckpointStagedDB` 校验通过的当日备份，否则强制生成不进 7 份轮转的 `pre-v2-*.db` / `pre-v3-*.db`，失败则拒绝迁移。

### 7.3 桌面端代下载图片与视频（`internal/core/bridge/imagefetch.go`）

扩展拿不到媒体字节时会提交 JSON `{kind:"image" | "video", url, source_url, external_id, ...}`；桌面端先查库状态（409/423/503 时直接返回、不下载），再在 handler 协程里下载，成功与否都不占主线程。**平台收藏夹（`destination=collection`）不下载视频文件**，视频帖统一落为 `kind=link` + `poster_url` + `media_type=video`，由既有轻封面队列安全拉取进 `.assetry/thumbs/`（不污染 `收藏夹/media/`），用户双击收藏卡片即可直达原网页；普通资产库收集仍保留图片 50 MiB / 直接 MP4·MOV·M4V·WebM 视频 200 MiB 下载上限，HLS/DASH、Blob 地址与受保护媒体明确拒绝。

普通媒体经 `BeginExternalMediaTicket` 落「全部」（`files/`），默认原始资料。显式收藏与 X 书签经 `BeginExternalImageTicket` 落收藏挂载。媒体以 `web:<媒体地址>` 或 `collection:<平台>:web:<媒体地址>` 分开查重，重复收藏只补标签。`source_url` 记录目标页，媒体地址保留在外部元数据。普通摘录独立于同帖 X 书签，无文件、无挂载的链接和笔记在可写库中可编辑、删除和撤销。旧桌面端未声明 `content_clip` 时新扩展停止提交并提示更新。

- 地址检查：只接受 http/https；拒绝带账号密码、空主机、超过 8 KB 的 URL；拒绝 `0.0.0.0/8`、`127.0.0.0/8`、`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`169.254.0.0/16`、`100.64.0.0/10`、`255.255.255.255`、组播、`::`、`::1`、`fc00::/7`、`fe80::/10`，IPv4 映射的 IPv6 写法先归一再判断；主机名 `localhost`、`*.localhost`、`*.local` 与 `2130706433` / `0x7f.1` / `0177.0.0.1` 这类非标准 IP 写法一律拒绝。**`198.18.0.0/15` 刻意不拦**：它是本机代理软件 fake-ip 模式的网段，拦了会让开 TUN 时的直连下载全部失败。
- 直连时在 `net.Dialer.ControlContext` 中按实际连接的 IP 复查，防 DNS 重绑定；走代理时先本地 DNS 解析，任一结果落在拒绝网段就拒绝（本地解析失败不拦截，交给代理远端解析）。只检查目标地址，代理本身在 `127.0.0.1` 不算违规。
- 重定向手动逐跳处理，最多 5 次，每一跳重新做地址检查与代理判定。
- 限制：单张总超时 30 秒（连接、TLS、响应头、正文）；`Content-Length` 或实际正文超过 50 MB 拒绝；只接受 2xx；空正文拒绝。全局最多同时 2 个下载。
- 请求头固定 `Accept: image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8`（不声明 avif）、`User-Agent: Mozilla/5.0 (Macintosh) assetry/0.2`，有 `source_url` 时带 `Referer`，不带 `Cookie`。
- 格式判定：先嗅探 PNG / JPEG / GIF / TIFF 文件头，再退到 `Content-Type` 推出的图片扩展名；都识别不出（含 AVIF）即拒绝。文件名取 URL 路径最后一段，没有就用 title，落位前由 core 消毒。
- 错误码：`422 image_url_rejected`（协议/凭据/内网/重定向超限）、`422 image_too_large`、`422 image_not_supported`、`502 image_download_failed`（网络、超时、非 2xx、空正文）；message 为中文原因并附「可以把图片直接拖到刘海收集」。

### 7.4 系统代理读取

从 Finder / Dock 启动的进程读不到 macOS 系统代理设置，因此按以下顺序判定：

1. 环境变量（`HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` 等）配置过代理时以它为准（含 `NO_PROXY` 决定的直连）。
2. 否则执行 `/usr/sbin/scutil --proxy`（绝对路径、固定参数、不经 shell、3 秒超时），结果缓存 30 秒，解析是纯函数。https 目标用 HTTPS 代理，http 目标用 HTTP 代理，对应项没开再用 SOCKS（`socks5://`）。
3. `ExceptionsList` 命中的主机直连：支持完全相同、`*.后缀`、CIDR（只对 IP 字面量主机生效），`<local>` 等写法忽略。
4. `ProxyAutoConfigEnable=1` 且没开手动代理时直连，并在下载失败信息里注明「系统使用 PAC 自动代理，桌面端暂不支持」。
5. `scutil` 不存在或执行失败：直连，不崩溃。

### 7.5 X 书签大图补齐

扩展对超过 2.4 MB 的原图只发 `inline_omitted`、不带字节。sync 里这类条目若 `image.url` 或 `image.fallback_url` 以 `https://pbs.twimg.com/` 开头，就由桌面端按 7.3 规则代下载（先 url 再 fallback），其他主机照旧计 failed。下载前先在主线程查一次已存在的 `external_id`（含软删除行），已存在的不重复下载。

整个 sync 请求从收到起有一个绝对截止时间（默认 50 秒，必须小于扩展侧 60 秒超时）：排队等全局下载槽位、每次下载、写库前的主线程等待都服从它。下载阶段的时间上限取「下载预算（默认 20 秒）」与「绝对截止时间减去写库预留（8 秒，且不超过截止时间的 1/5）」中更早的那个；剩余时间不够就停止下载，没下完的条目计 failed 并写「原图较大，桌面端下载超时，下次同步会重试」，不建空卡。截止时间到了还没进入写库阶段就不写库，直接返回结果：一条都不报 inserted / skipped，未失败的条目按「桌面端处理超时，本次未写入，下次同步会重试」计 failed（扩展重发是幂等的，不会产生重复卡）。

写库阶段同样服从截止时间：截止时间随批次传进 `SyncExternalXBookmarks`，每开始处理一条前检查，到点就不再开始新条目。每条各自一个事务，停在条目之间不会写一半；已写入的照实计 inserted / updated / skipped，剩下的按同一文案计 failed。所以写库闭包即使临近截止才被主线程执行，返回时间最多比截止时间多出正在处理的那一条，扩展超时前通常能拿到结果；扩展断开连接时请求上下文结束，剩余条目同样不再写入。

### 7.6 删除过的书签卡不会被再次同步回来

用户删掉的 X 书签卡（软删除行）视为已处理过：`check` 的「已存在」口径、sync 的去重、补图前的 `external_id` 去重都把软删除行算作已存在，再次同步时计 skipped，既不重建卡片、也不补标签、更不改那一行；唯一索引保持不变。想重新收回来要先撤回删除，否则重复建卡会与唯一索引冲突、导致撤回失败。

- 已落地（2026-12-06）：普通 `note`/`link` 软删除满 30 天及废纸篓已空的普通文件软删除行会自动物理清除；而带 `external_source` + `external_id` 的外部书签/剪藏软删除行被明确排除在自动清除之外、永久保留作轻量墓碑（其 FTS 行已删不占检索），无需额外建表即可永久保证删除过的书签卡不会再次同步回来。

### 7.7 已知边界

- 走代理时本地 DNS 与代理端 DNS 可能不一致：本地解析失败不拦截，实际目标以代理远端解析为准，这是代理链路的固有边界。
- 不支持 PAC 自动代理脚本，只读手动代理与例外列表。
- 代下载不带 `Cookie`：需要登录态才能访问的图片下载不了，扩展仍可把图片拖到刘海收集。
- 不支持 AVIF；按 `Accept` 协商格式的 CDN 会返回可识别格式。
- `scutil` 不可用（非 macOS 或权限异常）时一律直连；`198.18.0.0/15` 放行意味着该网段可达，这是为 fake-ip 代理模式保留的已知取舍。
- **005 / 013 已落地边界说明**（原 2026-11-29 遗留 B7、B8 已于 013 P1 修复）：拖入/导入/粘贴写盘及扩展收图/X 书签大图下载后的本地落位均已移出主线程（`internal/core/ingest`），支持任务级/批级与 `r.Context()` 取消、孤儿写盘句柄统一受进程级卡死上限（`limit=4`）约束，并在失败/取消/超时路径保留 `ErrIngestCleanup` 链；UI 非重入关闭在有在途任务时弹窗确认且通过 `verify.sh` 禁止直接调用同步文件收容接口。SQLite 事务写入那几毫秒仍在主线程串行收敛，这是单连接并发收敛的已知边界。
- 扩展收集链接与笔记的等待上限是 35 秒，大于桌面端开始写之前最多等的 30 秒（`CallTimeout`），避免主线程忙时「扩展报超时、卡片已写入」。查询类请求（`/v1/status`、`/v1/x/bookmarks/check`）的扩展等待仍短于 30 秒，超时只是查询作废，不会写库。

## 八、后续版本已拍板的架构方向（2026-12-01）

> 来源：`docs/vision-and-architecture.md` 5.1 与 6.2。本节只记录已拍板的方向与约束；具体 DDL、迁移与接口进入各阶段 spec 拍板后再补入本文对应章节。

### 8.1 真相源分层

| 数据 | 权威来源 | 兜底 |
|---|---|---|
| 原文件（`files/`、`in_place`、外部挂载） | 文件系统 | 用户文件，应用只读或经废纸篓操作 |
| 蒸馏 / 整理产物 | 主库内 Markdown 文件（frontmatter 记录 `source_ref`、模型标识、检验状态） | 本身是文件，可迁移、可被外部工具直接读取 |
| 标签、备注、原型分类锁定 | SQLite | 每日备份（4.7） |
| FTS、OCR 文本、缩略图 | 派生数据 | 可重建 |

- 不做逐文件 sidecar（取代 PRD P1「JSON Sidecar 容灾同步」）；如需轻量容灾，只在主库 `.assetry/` 内做库级导出。
- 原型分类锁定只存 SQLite，不另写 `.assetry/overrides.json`。
- 蒸馏产物检验状态以 frontmatter 为准：界面 `✓/✕` 只改 `status` 一行，写回前比对 mtime，文件已被外部编辑则提示冲突、不覆盖；统计从扫描 frontmatter 生成的 `derivations` 派生表计算。

### 8.2 多目录挂载与三层空间（014 拍板修订，2026-12-06）

- **「全部」兜底目录与截屏独立区（030）**：内置兜底目录统一为 `files/`（显示名「全部」），`system_inbox` 与 `system_screenshots` 不出现在资产库「文件夹」列表；截屏由独立栏进入，仅在截屏挂载内浏览与按 `created_at` 做「全部截屏 / 今天 / 本周」筛选。旧库 `收件箱/` 在可写模式启动时先备份 `hub.sqlite`、逐文件按 SHA-256 校验并入 `files/`（同名走 `CollisionName` 加 `(2)`，冲突改 `rel_path`），确认为空才移除旧目录，失败或残留则保留旧目录并告警。

- **去主库心智 + 可见数据目录**：取消「单主库」界面概念与启动前置选库窗。首启静默创建可见数据目录 `~/assetry/`（刻意避开 `~/Documents` 防 iCloud 同步损坏 SQLite，拒绝落入 `~/Library/Mobile Documents`，设置页可迁移），内含 `.assetry/hub.sqlite`（全局唯一索引，含每日 7 份备份与迁移不可轮转副本）、兜底目录 `files/`（「全部」）与 `收藏夹/media/`；「库数据不写入系统应用目录」红线原样保留。所有用户文件夹均为平级挂载点，外部文件夹内**绝不写入 `.assetry/`、标记文件或 sidecar**。
- **双层解耦模型（资产 vs 原始资料）**：
  - 文件夹级：在 `mounts` 表登记真实根路径、卷/dev/inode、工作台模板（`gallery / journal / docs`）、默认归属（`default_tier: asset / source / mixed`）与能力（`capability: read_write / managed_trash / read_only`）。**资产、原始资料、混合文件夹一律默认 `read_write`**（按需可切 `read_only` 保护），后台任务（OCR/缩略图/AI）对用户目录绝对零写入；删除一律走系统废纸篓 + 撤回，永不硬删。
  - 条目级：`items` 新增 `mount_id`、`space ('mount' | 'collection')`、`asset_tier ('asset' | 'source')`、`tier_locked`；单条文件可原地一键切换「资产 ↔ 原始资料」（零复制、置 `tier_locked=1`，重扫或改文件夹默认归属均不覆盖）；跨条目双向血缘由 `item_relations(from_uid, to_uid, kind)` 记录（支持 1 对多，供原始资料→提炼资产与收藏→转存资产复用）。
  - 收藏夹独立：`items.space='collection'`，承接浏览器剪藏、X 书签、刘海文本/URL 与记事本快记，不算正式资产、不污染主页资产页。
- **离线与兼容**：挂载不可达时仅该挂载置 `offline`，条目只读保留、不标缺失不清表，可「重新指定位置」（校验 `dev/inode` 或抽样 `sha256`）；「移除文件夹」仅软标记，原磁盘文件零改动。已有老 V3 资产库采用主页非阻塞横幅 → 只读 ≤5 样本预演 → 只读导入为「旧资产库」挂载，旧库磁盘零写入可回滚，并通过 `mounts.legacy_library_uid` 兼容旧 `assetry://` URI。
- 具体实施规格与 SQLite V4 DDL 见 `docs/specs/014-multi-mount-direct-home.md`。

### 8.3 MCP 进程边界与权限分级（v0.3 / v0.3.1）

- MCP 支持增删改查，按级授权（详见 `docs/vision-and-architecture.md` 5.3）：L0 读取（配对后默认，受资产区 `agent_visible` 限制）；L1 新增与标注（默认直接执行、记录、可撤回）；L2 修改、跨区移动、移入废纸篓、提交蒸馏产物、批量操作（始终 `propose → 人工批准 → 执行 → 可撤回`）；硬删除、写入或删除 `read_only` 挂载内文件、修改资产区规则与权限一律禁止。远程客户端默认只授予 L0。
- 进程模型定为「`stdio` 薄代理 → App 内 `127.0.0.1` 服务」：复用第七节桥接的配对、令牌鉴权与限流，每个客户端单独配对并记录授权级别；`stdio` 进程不得直接读写 SQLite；App 未运行时返回明确错误。
- 已核实 `mygo/plugins/sqlite` v0.10.0 支持 `OpenOptions.ReadOnly`（`database.go:34`），App 进程内可另开只读连接专供 MCP / 桥接查询，不必让查询经 `RunOnMain` 与界面争用主线程；写操作仍只走主线程。
- **外部 Agent 消费指引（原链接指路 vs 图片直读）**：凡带网页原链接（`source_url`）的卡片，其网页信息可作为外部 Agent 调用个人资产时的「指路提示」，便于按需跳转查阅完整视频、动态网页或上下文；对于图片类型卡片（`kind=image`），本地图片本身即为具体内容，外部 Agent 默认直接读取图片（或不可变快照），无需跳转到对应网页，除非当前任务明确需要网页上下文、作者信息或补充素材等其他操作。

### 8.4 稳定资产身份（V3，已落地）

- 每个条目已拥有永久不变的 `uid`（26 位大写 Crockford ULID），`meta` 与 `.assetry/library-id` 记录 `library_uid`（格式 `assetry://<library_uid>/<uid>`，支持大小写不敏感校验与 `LibraryStore.ItemByUID` 查询）；自增 `id` 仅作库内主键。
- 改名、移动、对账识别改名、编辑元数据、删除撤回、失联重连与书签重同步均保持原 `uid` 不变；005 后台取消或被拒时不分配 `uid`。多挂载（v0.5）下整库目录克隆带来的同 `library_uid` 碰撞记为 V3 已知边界，留待 v0.5 多挂载阶段处理。

### 8.5 资产区与蒸馏落盘关卡（v0.4）

- 资产区 = 一个外部挂载或主库内子目录；由用户定义是否蒸馏、按材料类型的规则、产物目的地、审批模式与 `agent_visible`，以预设模板提供。定义存主库 `.assetry/zones/`、`.assetry/rules/`。
- 内置模型与外置 Agent 的产物都先写 `.assetry/staging/`，经确定性校验（schema、来源 `uid` 存在且对提交方可见、目的地可写、仅 Markdown、大小与文件名、去重）后落盘；内部产物直接为 `auto`，外部产物进审批箱，批准后为 `curated`。`read_only` 挂载不能作为目的地。
- 产物标记 `role: derived`，默认不再被蒸馏；`derivations` 血缘表由扫描 frontmatter 生成、可重建。具体字段在 v0.4 spec 中拍板。

### 8.6 启动与恢复行为（014 修订：直进主页）

- **014 新口径（2026-12-06 拍板）**：取消独立启动选库前置引导窗，打开软件即自动打开可见数据目录 `~/assetry/`（或用户迁移后的数据目录）并直接进入三栏主窗口默认「资产」视图；若检测到旧版 `last-library.json` 指向老 V3 资产库，在主窗顶部展示非阻塞导入横幅（只读预演后可导入为挂载）。数据库损坏三选一恢复卡迁入主窗内完成。
- 关闭窗口 / 隐藏到 Dock 但进程未退出时，重新激活保持原界面（空间、文件夹、筛选、搜索词、选中项），不询问。
- 历史阶段（007，`last-library.json` 指针恢复）保留用于识别老 V3 资产库以便引导导入。

## 九、016 v2 单轨 Vue 3 主窗、百倍性能底座与 Go 能力门面（已落地，2026-12-08）

> 对应规格：`docs/specs/016-v2-perf-slim-overhaul.md`。`internal/facade` 作为 `internal/core` 同级包放置，保持 R1–R5 单向依赖与 `CGO_ENABLED=0` 零违例。已彻底退役原生主窗/设置窗、生图画廊与轻 Web 插件沙箱（`internal/plugin/`）及旧单库分支；本地 MCP（8.3 节）留待软件成型后最后阶段再行接入。

### 9.1 Go 能力门面与零主线程媒体协议（`internal/facade/`）

- **主线程串行与 O(1) 缓存**：`Service` 通过注入的 `RunOnMain` 调度对 `*core.LibraryStore` 的读写访问；`GetBootstrap` 与 `Search` 按库 `ReadRevision()` 缓存并单遍输出分组、动态格式统计与高频标签；FTS5 只查命中 `rowid` 直接映射内存索引，消除二次回表与逐图 `os.Stat`。
- **跨语言安全契约**：条目主键统一为字符串 ID；文件基线修改时间 `mtimeNs` 采用十进制字符串传输防 JS 53 位精度截断；删除需二次确认时做精确集合比对（`pendingExactMatches`）；`OpenHandler` 对 HTTP/HTTPS 链接定向至 `mygo.Shell.OpenExternal`；`BootstrapResponse.BannerToast` 与 `assetry:notice` 事件双向透出核心错误与异步收容汇总。
- **无锁只读媒体协议**：包级函数 `NewMediaHandler(svc)` 提供 `assetry-media://item/<uid>` 与 `assetry-media://thumb/<uid>`，直接读取 `LibraryStore` 发布在 `atomic.Pointer[MediaSnapshot]` 上的只读路径快照（零 `RunOnMain` 主线程排队），采用 `http.ServeContent` 流式响应，对带 `?v=<rev>` 的正式媒体与真缩略图请求附加 `Cache-Control: private, max-age=31536000, immutable`；**021 修正**：`thumb` 路由当缩略图未就绪而回落原图时强制返回 `Cache-Control: no-store`，且 `CompleteThumb` 写入 `ready` 前推进 `itemRevision`，杜绝原图永久缓存毒化。对 HTML/SVG/JS 强制 `text/plain` + `X-Content-Type-Options: nosniff`。**020 例外**：新增 `assetry-media://web/<uid>` 网页预览路由，仅放行 `.html/.htm/.xhtml` 文件，以 `text/html` + CSP（`default-src 'none'` 禁网、仅内联脚本样式与自带媒体）服务，供受信主窗沙箱 iframe 悬停播放本地动画；item 路由对 HTML 仍强制纯文本。SVG 改按 `image/svg+xml` 服务并加 CSP `sandbox` 头（脚本在图片与直开场景均不执行）。

### 9.2 单轨默认 Vue 3 主窗与原生 Metal 刘海（`frontend/` + `internal/ui/`）

- 启动直进默认「资产」主页，Vue 3 主窗为唯一默认主窗口，与原生 Metal 顶部刘海（`internal/ui/notch.go` + `notch_darwin.go`）同进程共存；四分区设置以原生 `<dialog>` 抽屉内嵌于主窗，覆盖账户档案、外观实时主题、快捷栏配置、AI 提供方/模型池/三段式规则试跑、数据目录迁移与扩展配对。
- 前端依赖最小化收敛在 `frontend/`（`vue` + `vite` / `@vitejs/plugin-vue` / `typescript` / `vue-tsc`，`pnpm` 锁文件管理），经 `frontend/embed.go` 嵌入主二进制并通过 `assetry-app://app/` 提供静态资源；文件拖入唯一入口为 Go 侧 `vueWin.OnFileDrop` 接入异步三段式收容管线。
- 虚拟瀑布流（`GalleryView.vue`）与收藏帖子流（`CollectionsFeed.vue`）采用绝对定位虚拟滚动（缓冲区 ±600px、DOM 上限 40 节点、卡片零 `backdrop-filter`），资产主页提供真实挂载数据驱动的「交互树（概念）」切换视图；文档工作台支持只读目录内嵌阅读与三元组冲突「重新载入 / 另存副本」。
- 原生菜单、顶部刘海与后台队列通过 `assetry:changed`、`assetry:notice`、`assetry:open-settings` 与 `assetry:select-item` 四个事件与 Vue 3 主窗实时联动。

## 十、017 性能深挖、插件标准 v1、Tendedero 挂线刘海与零 TCC 截屏接管（2026-12-10）

> 对应规格：`docs/specs/017-perf-plugins-clothesline-capture.md`（已在分支 `feat/017-perf-plugins-clothesline-capture` 完成并通过跨模型审查与隔离真机 GUI 复测）。全程保持 `CGO_ENABLED=0`、SQLite V5 零表结构变更、零新增 Go/SwiftPM/npm 依赖。

### 10.1 性能深挖与手感闭环（M1）

- **常驻 Swift Helper 进程池（`ocr-helper/` + `internal/core/ocrhelper/pool.go`）**：`assetry-ocr-helper --serve` 按 NDJSON 协议串行处理 `ping/ocr/thumb` 请求（启动先输出 `proto=2` 握手行，stdin EOF 退出码 0 防孤儿进程）；Go 侧 `Pool` 实现既有 `OCRClient` 接口，默认 2 并发槽位、60s 空闲回收、500 次请求自动轮换、超时强杀与按 `id` 丢弃残留行，旧二进制退码 2 时自动降级冷启模式；OCR 与缩略图队列共用进程池。
- **组卡 O(1) 缓存与真分页二分虚拟化（`internal/core/item_groups.go`、`internal/facade/`、`frontend/`）**：`LibraryStore` 按 `searchRevision` 惰性维护 `groupIndex`（`GroupMemberIDs`/`GroupForItem`/`ReadGroupsView` 零全库拷贝），批量操作与 AI 队列原地写回均同步推进修订号；`facade.Search` 支持 `offset` / `revision` / `nextOffset` 真分页（默认 300 组、单页上限 1000），缓存按 `(rev, 查询条件)` 缓存完整分组与统计；前端画廊与帖子流采用按列二分查找 + 视口自适应 DOM 上限（`[40, 400]`）+ `revision` 变化锚点保位。
- **实时文件监听、安全 Markdown 预览、双向血缘与智能视图收口**：`internal/ui/mount_watch.go` 接回 `mygo.WatchFiles`（小型文本挂载上限 8 个防抖重扫 + 文档工作台单文件监听带 500ms 自写回声抑制）；`internal/facade/markdown.go` 复用 `mygo/ui/markdown/parser` 输出白名单 AST（8 MiB 上限 + 64 层深度封顶，前端用 Vue `h()` 零 `v-html` 渲染）；`ItemDetailDTO` 补齐 `DerivedLinks` 双向血缘（直接复用 V4 索引 `idx_item_relations_to`）；智能视图收口持久化到 `preferences.json` 并兼容一次性无损迁移旧 `localStorage`。

### 10.2 标准化插件规范 v1 与 Content 主窗方案 A（M2）

- **内置扩展外观**。UI 层把 `frontend.PondFS` 注入插件协议处理器，只有内置日记和快捷便签可从各自同源路径加载主窗的颜色、排版令牌、离线字体与 `pond.js`。`host.info` 和 `theme` 事件提供明暗模式、强调色、字体与字号，跟随系统时由页面监听系统外观，便签小窗再次显示时重新读取。日记默认显示顶部周历和全宽正文，年、月、周可切换，待办与统计互斥展开。便签板与挂线小窗共用带版本校验的私有 KV。
- **独立插件底座（`internal/plugin/`，受 `verify.sh` R6 守卫约束）**：仅依赖 stdlib、`appconfig`/`identity`/`mygo` 根包，严禁反向依赖 `internal/core` 根包、`internal/facade`、`mygo/ui` 或 SQLite；全部业务操作经 `HostBackend` 窄接口投递主线程。
- **清单、双层数据与权限边界**：`manifestVersion: 1` 声明 4 类扩展点（`notchEntries` / `sidebarPages` / `mountViews` / `inspectorSections`，每类 ≤ 4）与最小权限白名单（`kv:own` / `assets:read` / `assets:write` / `notch:badge`）。用户可见资产经 SDK 写入可写挂载真实文件（并由主线程回调原子登记 `owned.json`，仅允许更新己方条目）；插件私有 KV 托管于 `~/assetry/.assetry/plugin-data/<id>/kv.json`（≤ 1 MiB / ≤ 1000 键，互斥锁 + `revision` CAS 事务 + 损坏 `.corrupt-` 留证），严禁污染用户挂载目录。外部插件首次启用或扩权须经权限确认弹窗。
- **严格沙箱与 Content 主窗方案 A（`internal/ui/vue_window.go`、`plugin_wiring.go`）**：主窗升级为 Content 型窗口承载受信 `vueWebView` + 单一复用 `Untrusted: true` 插件槽 `ui.WebView`（每插件独立 `Session` + `ContentRules` 阻断外网与 `assetry-app`/`assetry-media` + 导航/开窗/下载/权限四拒 + 30s `about:blank` / 5 分钟销毁回收）；`frontend/src/` 严禁 `assetry-plugin:`（`verify.sh` 强守卫；`iframe` 例外仅限受信主窗内本地 HTML 条目的沙箱预览——无 `allow-same-origin`、CSP 禁网，见 9.1，插件槽仍绝对禁止 iframe）；RPC 经 `assetry-plugin://<id>/__host/v1/rpc` 强制核对 `CallerPage(ctx)` 身份与 URL host、未知错误脱敏、`notch:badge` 强制限定本插件已声明 `badge:true` 入口；官方内置样板插件「快捷便签（`dev.assetry.quicknote`）」经 `go:embed` 走同一 Untrusted 通道全链路验真。

### 10.3 Tendedero 形态挂线刘海与双槽迷你浮窗（M3）

- **原生 Metal 挂线刘海（`internal/ui/line_*.go`、`notch_line_render.go`、`notch_darwin.go`）**：按 MIT 协议致谢 Tendedero（见 `NOTICE`）并原创 Go 实现三区中轴锚定纯函数布局（左区 Pin ｜ 中轴常驻入口 ≤ 6 ｜ 右区最新流，溢出 `+N`），内置入口与插件共用 `NotchEntryDescriptor`；支持 `S / M / L` 三档尺寸 × 4 皮肤（`minimal` / `capsule` / `clip-tag` / `charcoal`）与强调色逐项覆写，落盘 `preferences.json`（不进 `internal/core`，受第 8 步 UI 守卫约束）；点「×」仅写 UI `dismissed` 绝不删文件，原生拖出限定 `transfer.Copy` + 副本兜底防误移原文件，全屏 Space 自动避让。
- **双槽池化迷你浮窗（`internal/ui/mini_popover.go`）**：受信槽（`assetry-app://app/#/mini/<entry>`）与 Untrusted 插件槽彻底分离、各自维护独立代次与 30s/5m 回收计时器且解锁后销毁防死锁。

### 10.4 零 TCC 截屏接管与自愈（M4）

- 以载入时归一的 `system_screenshots` 挂载识别截屏条目。截屏目录及其子目录允许列出和搜索，挂线继续展示。其他列表、全库与插件检索、标签汇总、精选树、重温及相似推荐排除该挂载。目录计数独立保留。显式移出后按新归属处理，文件名和标签不决定隔离。

- **纯 Go 接管子包（`internal/core/capture/`，受 `verify.sh` R7 守卫约束）**：自动在 Hub 内建立受管 `screenshots/` 挂载（V4 CHECK 兼容，按规范根路径归一为 `system_screenshots` 保护防重命名/移除）；按「先落锁后改偏好」原则原子写入 `~/Library/Application Support/assetry/screencapture-takeover.json`（`0700/0600`，含 `pid/exe/ours_path/original`，精确记录 `absent` 键）；启动前经 `pgrep -x Tendedero` 精确探测冲突并拒绝抢占，崩溃重启沿用锁内 `original` 绝不重快照，退出与 `SIGINT/SIGTERM` 执行比较后无损还原（绝不覆写中途手改路径），另提供 `assetry --restore-screencapture` CLI 逃生命令。
- **尾字节校验与隐私粘贴**：纯 Go 校验 PNG/JPEG/GIF/WebP/HEIC·MOV·MP4 完整尾字节 + 300ms 双 `stat` 稳定窗口，经 purego `getxattr` 读 `kMDItemIsScreenCapture` 自动加「截图」标签并走主线程 `RegisterMountFiles` 原地入库自动挂入挂线右区；剪贴板粘贴入口接入 `IsSecureEventInputEnabled` 与隐私 pasteboard marker 过滤。

## 十一、018 Pond 前端全量复刻、负载节流防闪、分诊重温、基础 AI 动作与语义混合检索（2026-12-10）

> 对应规格：`docs/specs/018-pond-ui-overhaul-pace-triage-ai-hybrid.md`（已完成开发、全量验证与两轮独立只读复审并合入 `main`）。全程保持 `CGO_ENABLED=0`、前端生产依赖锁定仅 `vue`、用户挂载目录零 `.assetry` 污染。

### 11.1 Pond 设计体系与 Island 三栏前端（`frontend/src/styles/ds/`、`App.vue`、`GalleryView.vue`、`TopToolbar.vue`）

- **设计令牌与字体**：移植 Pond v2.10.0 219 项语义令牌（OKLCH + Display P3、15 色 Accent、`0.5px` Retina 细边框、7 档字号阶梯与 `linear()` 弹簧/滑动曲线），配套 5 份 OFL 1.1 离线字体（Inter Variable + JetBrains Mono，致谢见 `NOTICE`），彻底移除旧 `styles/tokens.css` 与全部遗留变量。
- **Island 三栏与四视图**：主窗采用 Island 悬浮三栏（可折叠/拖拽调宽的侧栏与检查器，动画期冻结画廊重排防抖动、结束后按锚点恢复），支持瀑布流/等格/等高/列表四视图、卡片密度 `[0, 1]`（默认 `0.5`，Go/JSON 用 `*float64` 精确保存 `0` 值并兼容旧客户端 `nil`）、排序与主色筛选；原生 `popover` 视图调节面板全生命周期同步 `view-options-open` 并入 `pluginSlotSuppressed`，防止原生插件槽遮挡。

### 11.2 纯 Go 系统负载节流与 SQLite V6 派生层（`internal/core/pace/`、`schema/sqlite_repo.go`、`visual.go`）

- **三维负载节流（`internal/core/pace/`，受 `verify.sh` 叶子包守卫约束）**：每 5s 通过 purego/sysctl/IOKit/Foundation 采样内存压力（`kern.memorystatus_vm_pressure_level`）、电池态、热状态（含 20s 冷却缓冲）与窗口聚焦/隐藏态。高温、内存高压或窗口隐藏触发 `paused` 暂停后台队列；失焦（`2.5x`）、电池（`2.5x`）或 `fair` 热态（`2x`，封顶 `4x`）触发 `reduced` 延后重泵（经 `paceDelayedGrant` 一次性放行窗口，避免失焦卡死刘海收容或定时器死循环），同步向前端派发 `assetry:pace-changed` 控制 `html[data-motion-paused]`。
- **SQLite V6 派生表与视觉防闪**：`V1–V5` DDL 冻结不变；`V5 → V6` 强制生成独立不轮转 `pre-v6` 备份，单事务幂等建 3 张派生表（`item_visual`、`item_triage`、`item_embeddings`，`ON DELETE CASCADE`），不 `ALTER` 宽化 `items` 主表。Go 侧纯标准库生成 4×3 BlurHash 与 4096 桶 Top5 主色板；前端提供 32×32 BlurHash 惰性解码（单卡 ~0.14 ms）与 `useHeldImage` 双层暂留防闪切图（250ms 封顶；021 移除死锁的原图高清解码队列并改为首帧交由 DOM 直载、卸载与换源 URL 严格校验）。

### 11.3 待整理分诊、每日重温与确定性规则铁律（`internal/core/triage.go`、`TriageDeckView.vue`、`RediscoverStrip.vue`）

- **分诊与撤回闭环**：`TriageQueue` 展示未锁定且未延后到期的原始资料，支持 `P`（升为正式资产并加锁）/ `H`（延后 3 天）/ `J`/`K` / `Space` / `Cmd+Z` 撤回（撤回 `P` 经 `SetTierRequest.Unlock` 调用 `SetItemsAssetTierWithLock(..., source, false)` 恢复未锁定态回队，且分诊页 `Cmd+Z` 独立于删除撤回栈）；全部写操作后端均校验 `checkItemMetadataWritable` 拦截只读/离线挂载。
- **每日重温与规则白名单**：`RediscoverItems` 按 `日期 + library_uid` 确定性抽取 30 天前旧资产并支持 30 天内关闭去重；`ai_rules.go` 与智能视图硬性拒绝引用异步派生字段（`ai_summary`/`ocr_status`/`embedding`/`dominant_colors` 等）。

### 11.4 基础 AI 动作与安全写回（`internal/core/ai/ai_actions.go`、`ai_actions_store.go`、`AIActionPanel.vue`）

- **预设与按需三动作**：内置 OpenAI 兼容 / Ollama（`127.0.0.1:11434/v1`）/ LM Studio（`127.0.0.1:1234/v1`）预设；提供总结、翻译、提炼要点三动作，长文自动分块 map-reduce，剥离 `<think>` 思考段，全链路经 `doGuardedRequest` SSRF 与密钥脱敏守卫；面向环回地址的交互式请求经 `aiInteractiveLocal` 互斥暂停后台摘要队列防争抢本地算力。
- **Diff+CAS 与原帖守卫**：`ApplyAIActionNote` 强制校验 `checkItemMetadataWritable`、X 帖原帖正文守卫与 `preserveLegacyXPostMeta` 保全、SQL 级 CAS（`meta` 表 `NOT NULL` 约束守卫 + `ErrAIActionNoteConflict`）与同事务 FTS 重建；`SaveAIActionMarkdown` 复用工作台原语落盘在线可写挂载并写 `derived_from` 双向血缘。

### 11.5 双引擎语义嵌入与 RRF（k=60）混合检索（`ocr-helper/.../Embedder.swift`、`internal/core/embeddings.go`、`facade`）

- **双引擎策略与向量空间隔离**：文本嵌入优先使用配置的 Ollama/API `/v1/embeddings`，离线或未配置时无缝回退 Swift `NLContextualEmbedding(.simplifiedChinese)`（持锁串行推理规避 CoreML 多线程崩溃，中英共享 512 维统一空间；仅当本机缺失中文模型资产时回退 `.english` 并独立标示 `swift:nl-contextual-en-v1`）；图片特征走 `VNGenerateImageFeaturePrintRequest`（`swift:vn-featureprint-v1`）。API 回退 Swift 时按真实 `actualModelKey` 落库并对主目标模型记失败标记防止队列重复领取死循环；`writeItemEmbedding` 强制同 `(space, model_key)` 维度一致性守卫。
- **无锁量化矩阵与 RRF 融合**：向量以 `int8 + float32 scale` BLOB 落盘 `item_embeddings`，内存按 `atomic.Pointer[EmbeddingIndexSnapshot]` 无锁发布，纯 Go 分片并发暴力点积在 Apple M4 上 10k×1024 实测 **1.78 ms/op**；收藏检索在 `searchMode='hybrid'` 下与中文 FTS5 按标准 RRF（`Σ 1/(60 + rank)`）融合排序，前端采用 120ms 关键词首出 + 300ms/回车语义重排两段式策略，检查器提供 `GetSimilarItems` 相似素材推荐。

## 十二、021 瀑布流丝滑度与画廊全链路性能优化（2026-12-13）

> 对应规格：`docs/specs/021-masonry-fluid-perf.md`（已完成开发、全量验证与两轮跨模型独立只读复审并合入 `main`）。

- **前端渲染与滚动热路径（`GalleryView.vue`、`useHeldImage.ts`、`virtualLayout.ts`、`gridLayout.ts`、`components.css`）**：移除死锁 `hdDecodeQueue` 与 `upgradeToHd`，`useHeldImage` 首帧直交 DOM `<img>` 加载并在卸载/换源时中止在途解码与校验事件源 URL（覆盖画廊及四个复用组件 `onError`）；滚动位置经 `scrollBand(150px)` 分档，配合 `WeakMap` 卡片视图模型缓存、`<article>` `v-memo` 与独立 `focusableId` 消除模板 $O(V^2)$，并消除 `prevColumnCount` 二次布局与多余映射；移除 `.media-blurhash` 模糊滤镜（主图加载后按源卸载）、`.badge` `backdrop-filter` 与冗余 `loading="lazy"`，将 `contain: layout style paint` 置于 `.card-media` 防裁切焦点环。
- **后台刷新节流与结构共享（`App.vue`、`refreshPolicy.ts`）**：`groups` 改为 `shallowRef` 不可变快照；`assetry:changed` 按 `reason` 分流——后台派生队列（`thumb`/`ocr`/`visual`/`embeddings`/`ai:summary`）走 1000ms 首尾节流、仅重查搜索并在滚动 300ms 窗口内退让不强写 `scrollTop`，用户主动操作维持 120ms 即时刷新；`reuseUnchanged` 按封面与展示字段复用未变对象引用；`watch([sidebarOpen, inspectorEnabled, showInspector])` 补齐首卡展开检查器冻结。
- **媒体缓存防毒化（`media_handler.go`、`thumb_queue.go`）**：`thumb` 未就绪回落原图强制 `Cache-Control: no-store`，`CompleteThumb` 写 `ready` 前推进 `itemRevision` 驱动前端切换轻量缩略图。

## 十三、022 工程还债、调度痛点治理与零依赖前端组件回归（2026-12-18）

> 对应规格：`docs/specs/022-engineering-debt-refactor.md`。保持 `CGO_ENABLED=0`、SQLite V1–V6 零迁移与前端 `dependencies` 仅 `vue` 不变。

- **四大核心协调层拆解**：
  - `internal/core/store.go`（2,012 行）按职责拆分为 `store.go`、`store_search.go`、`store_open.go`、`store_mutate.go`、`store_delete.go`，对外导出 API 零变化；
  - `internal/facade/` 将 `facade.go` + `extended.go`（2,578 行）拆分为 `facade.go`、`search.go`、`items.go`、`mounts.go`、`ai_triage.go`、`integrations.go` 并移除 `extended.go`，同时把 `Options` 内 38 个平铺回调收口为 6 组强类型 Hook 结构（`SystemHooks`/`BackgroundHooks`/`BridgeHooks`/`PreferenceHooks`/`PluginHooks`/`CaptureHooks`）；
  - `internal/ui/app.go`（1,162 行）拆出 `queues.go`（泛型 `pumpAsyncQueue` 统一 5 条后台队列与 `pace` 节流）与 `mount_scan.go`；
  - `frontend/src/App.vue`（878 行）抽出 `useLayoutState.ts`、`useSearchState.ts`、`useDesktopEvents.ts` 三个可独立单测 Composable。
- **两处调度痛点治理**：
  - **Swift 常驻池高优车道（`internal/core/ocrhelper/pool.go`、`ocr_protocol.go`）**：新增 `WithHighPriority(ctx)` 与双等待队列（`highWaiters` / `normalWaiters`），槽位争抢时实时混合搜索（`EmbedTextForQuery`）与前端可见视口缩略图（`ThumbJob.HighPriority`）优先于后台 OCR / 嵌入回填获取空闲槽位，取消上下文自动接力唤醒不泄漏槽位；
  - **聚焦扫描降噪（`internal/ui/mount_scan.go`）**：窗口获焦触发 `scanUnwatchedMountsAsync()` 自动跳过已有健康 `FSEvents` 递归监听覆盖的小型文本挂载，监听失效或超限降级时自动恢复兜底，启动与手动重扫（`scanAllMountsAsync()`）仍全量扫描。
- **零依赖前端组件回归防线（`test/frontend/composables.test.ts`、`components-sfc.test.ts`）**：零新增 npm 依赖，直接复用 `vue/compiler-sfc`、`vue/server-renderer` 与 Vite 内置 `esbuild`，纳入 `./scripts/verify.sh` 覆盖 3 个 Composable 响应式闭环、全仓全部 `.vue` 客户端/SSR 双模编译与核心组件真实渲染输出。

## 十四、023 本地 macOS `.app` 打包、开机静默常驻与全局快捷键（2026-12-19）

> 对应规格：`docs/specs/023-macos-app-bundle-launch-hotkeys.md`。全程复用已有 `mygo` 原生能力与 macOS 工具链，零新增依赖、零 SQLite 迁移、零辅助功能 TCC 权限。

- **本地 `.app` 自包含打包（`scripts/package-app.sh`）**：
  - 依次构建 `frontend/dist`、默认标签 `CGO_ENABLED=0` 主二进制（严禁 `-trimpath` 与 `selftest` 符号）与 Swift release 版 `assetry-ocr-helper`；
  - 用系统原生 Swift CoreGraphics + `sips` + `iconutil` 生成 `AppIcon.icns`，并按 `mygo-plugin.json` 校验 SHA-256 后将原生 `libSqlitecore.dylib` 打入 `Contents/Frameworks/`（确保 `.app` 打包态零缓存/零网络依赖）；根目录 `LICENSE` 与 `NOTICE` 同步打入 `Contents/Resources/LICENSE.txt` 与 `Contents/Resources/ThirdPartyNotices.txt` 并在签名前逐字节比对，保证二进制分发随附 MIT 版权许可与第三方致谢；
  - 经 `plutil -lint`、`codesign --force --deep --sign -`、内嵌 `--check` 与 `--serve` ping 握手校验，支持 `--install` 安全安装至 `/Applications/Assetry.app`（运行态防覆盖拦截）。
- **单实例护栏与开机静默常驻（`cmd/assetry/main.go`、`internal/ui/app.go`、`internal/ui/hotkeys.go`）**：
  - 通过 `mygo.App.RequestSingleInstanceLock()` + `OnSecondInstance` 拦截重复启动并唤醒已有主窗；隔离冒烟脚本传 `ASSETRY_ALLOW_MULTI_INSTANCE=1` 跳过单实例锁，避免与生产 `/Applications/Assetry.app` 冲突；
  - 开机登录项经 `mygo.App.OpenAtLogin()` / `SetOpenAtLogin()` 对接 macOS `SMAppService`（非 `.app` 打包态如实拒绝并提示）；`WasOpenedAtLogin()` 或 `--start-hidden` 首启仅静默驻留顶部刘海，不弹主窗。
- **可配置全局快捷键（`internal/ui/hotkeys.go`、`frontend/src/utils/hotkeys.ts`、`SettingsModal.vue`）**：
  - 经 `mygo.GlobalShortcut` 默认注册三项高频操作（`⌘⇧K` 迷你快搜 / `⌘⇧N` 快速记录 / `⌘⇧L` 展开收起顶部挂线），偏好落盘 `preferences.json`（不污染 `internal/core` 与 SQLite），退出前经 `finalizeQuit` 统一 `UnregisterAll()`；
  - 门面在 `SystemHooks` 下新增 `GetDesktopIntegrationStatus` 与 `SetOpenAtLogin` 两项窄 IPC，设置页「通用 → 常驻与全局快捷键」支持逐项开关、物理键码防死键录入改键、重复键位拦截与实时生效/冲突状态展示。

## 十五、024 Tendedero 形态挂线重做（2026-12-19）

> 对应规格：`docs/specs/024-tendedero-clothesline-redesign.md`。零新增依赖、零 SQLite 迁移、`internal/core` 与 `internal/plugin` 零改动。

- **去刘海纯透明挂线窗口与点击穿透（`internal/ui/notch.go`、`line_reveal.go`、`notch_darwin.go`）**：
  - 彻底移除黑色刘海壳体、收起态药丸与顶底按钮栏，面板以 `NSFloatingWindowLevel`（3）+ `NonactivatingPanel` + `orderFrontRegardless` 紧贴系统菜单栏下沿横跨整屏宽；展开时从菜单栏下方弹簧滑出（`420ms / Bounce 0.18`），收起上滑（`220ms EaseIn`）后隐藏窗口实现桌面零残留；
  - 30Hz 纯状态机 `LineRevealMachine` 结合 purego `NSEvent.mouseLocation` / `pressedMouseButtons` / `NSPasteboard(Apple CFPasteboard drag).changeCount` 与 `NSScreen` 物理刘海扣除（菜单栏中段 1/3），实现静止 `6pt` 悬停触发（默认 `250ms`）、空白区动态 `SetIgnoreMouseEvents(true)` 点击穿透、离开 `500ms` 自动收回、点击菜单栏抑制、全屏空间与 Mission Control 避让，以及真实文件拖放靠近顶边唤醒磨砂接收浮条。
- **1:1 Tendedero 视觉、顺绳布局与物理动效（`internal/ui/line_layout.go`、`line_style.go`、`notch_line_render.go`）**：
  - 保持中轴常驻入口（≤6）居中锚定与左侧固定 Pin（深空灰夹 + 绳结），未固定最近截图（≤30）按两侧已占宽度实时均衡分布在中轴左右两侧（存在 Pin 时自动补偿右侧，超出双侧容量时仅右侧预留唯一 `+N` 胶囊防断代；关闭所有常驻入口且无 Pin 时自动收敛为纯 Tendedero 居中排布），每张卡顶沿衣夹精确贴合抛物线 `LineRopeY(cx, screenW) - 9.5pt`，图片按真实像素宽高比缩放，尺寸档对齐 Tendedero `S(0.8×) / M(1.0×) / L(1.35×)`；
  - 渲染三层描边 + 左右 8% 渐隐挂绳、Pin 区绳结与双绳尾、9×26pt 银色/深空灰拉丝铝夹、同心圆角（`16/12pt`）磨砂玻璃框与明暗自适应 `NoteSheet` 便签页（含惰性 1KiB 文本摘要缓存）；
  - 精确实现 `-2.5°~+2.5°` 确定性微倾、到达下落与解析解阻尼钟摆（`16°, k=46, c=2.6`）、周期错峰微风（`k=38, c=2.4`）、顶锚悬停 `1.035` 微抬、左上角 20×20 圆形磨砂角标（`×` 严守零 core 写入 / 解钉）、单击复制轻晃 `3°` + `✓ 已复制` 胶囊、弃置 520pt 立方加速下坠与空位保稳，以及超宽触控板沿绳横滚与边缘渐隐；
  - 拖入接收、收容整理（标签/备注/打开/撤回）与慢盘收容进度统一以轻量 `glass.Glass{Native: true}` 磨砂玻璃浮条呈现；`internal/ui/tray.go` 通过 `go:embed` 嵌入 `clothesline.png`（32×32 整像素对齐的无弧线平直横线、双短夹悬挂两张圆角卡片），以纯黑透明模板交由系统着色。设置页称「顶部挂线」。

## 十六、Kubai 利落线性图标体系、主次极简界面收口与收藏夹平台协同（2026-12-27）

- **Kubai 利落线性图标与宿主联动动效（`frontend/src/icons/`、`IconSvg.vue`、`IconTooltipHost.vue`、`internal/plugin/builtin/*/icons/`）**：
  - 69 个主窗界面图标（`data.ts`，`logo` 原样独立保留）与内置插件 SVG（`diary.svg`、`note.svg`）统一采用 `kubai-line` `STYLES.crisp` 纯线性（`outline`、`currentColor`），按尺寸 `≤16→1.5` / `17–22→2` / `≥23→2.25` 动态切换三档真实线宽，`plus` 采用紧凑 `plus-small`；移植零运行时依赖 `motion.ts` 并将悬停触发热区扩展至所属按钮/链接/行/标题宿主，联动 `prefers-reduced-motion` 与 `data-motion-paused`；
  - 顶层 `IconTooltipHost.vue`（`Teleport` + `popover="manual"` Top-Layer 提升 + 视口边缘翻转钳位）统一接管全仓纯图标按钮 `data-tooltip` 悬停气泡。
- **主次抽屉极简架构与滚动边界防截断（`PrimaryRail.vue`、`SidebarNav.vue`、`TopToolbar.vue`、`SettingsModal.vue`、`CollectionsFeed.vue`、`InspectorPanel.vue`）**：
  - 主级 Rail 收敛为「资产库 / 收藏夹 / 扩展」+ 左下角唯一同步刷新与设置入口；文件夹（去左侧 `>` 箭头、点击行即选目录并展开子目录）与标签（含无标签）统一归入「资产库」次级抽屉，所有同级行首图标共线竖向对齐；移除界面端智能视图与顶栏「仅看精选」等重复入口；
  - 次级抽屉文件夹目录树为不限深度递归结构（`SidebarTreeBranch.vue` + `drawerTree.ts`，对应 `docs/specs/026-drawer-infinite-tree.md`）：后端 `buildTreeNodes` 完整按 `RelativePath` 目录段建树且 `Children` 恒非 `null`，前端 `normalizeTreeNodes` 兜底归一化；第 1、2 级缩进 20px，第 3 级起 `.subtree.is-compact` 为 12px 且引导轴线/弯钩等比收敛；第 2 级及更深共用 `--directory-leaf` 弱明度；历史或外部跳转选中深层 `subPath` 时自动展开挂载与祖先链并触发 `expand-mount`；抽屉默认宽度 260px（左边界 `.edge-handle-left` 热区 12px 以 `var(--window-left-track)` 居中于右分界线，悬停/拖拽仅改变系统 `col-resize` 指针（无提示气泡、高亮线或手柄图标等装饰），支持左键拖拽、键盘微调与双击复位 260px；拖拽范围钳位 180–360px，前进箭头尖端始终按实时 `--window-left-track` 对齐右分界线）；
  - 设置页、收藏夹流、扩展插件页与右侧检查器全面移除重复顶部标题栏、分割线与 `×` 关闭钮；设置页与收藏夹流默认 `width: 100%` 自适应铺满并随容器宽度自动重排列数与栅格，后端 `buildSummary` 回填帖子正文/摘要至 `previewText` 且无真实媒体时不渲染右侧空框；画廊与收藏夹滚动容器统一预留 `≥16px` 顶底内距防止首尾卡片选中环截断。
- **收藏夹平台自定义、书签导入与扩展同步（`internal/core/model/platform.go`、`internal/ui/preferences.go`、`internal/facade/bookmarks_import.go`、`PlatformManagerModal.vue`、`browser-extension/`）**：
  - 支持 10 个内置平台开关（默认启用 X/知乎/B站/YouTube/抖音，可选开启小红书/GitHub/Reddit/微博/豆瓣）与最多 40 个自定义域名平台持久化至 `preferences.json`，实时原子同步 `model.SetActivePlatforms` 并经 `/v1/status` 的 `platforms` 字段下发浏览器扩展弹窗（自动识别当前页归属平台并提供收藏页快捷跳转）；
  - `facade` 新增 `ImportBookmarksContent` / `PickAndImportBookmarks` / `OpenExternalURL`，支持导入 Netscape 书签 HTML（保留目录层级为标签与 `<DD>` 备注）、JSON 与多行 Markdown/URL 列表，自动按已启用平台域名分流与规范化 URL 去重（扩展权限严守不变）。

## 十七、个人资产树、内容寻址快照与 SQLite V7（2026-12-28）

> 对应规格：`docs/specs/025-asset-tree.md`。V1–V6 冻结不变；V6→V7 强制生成不可轮转 `pre-v7` 备份。

- **内容寻址不可变快照（`internal/core/libfs/libfs.go`）**：
  - 统一存放于主库 `.assetry/snapshots/<sha[:2]>/<sha>`，在 `.assetry/tmp/` 写完同步后用 `PlaceFileNoReplace` 落位，已有对象须校验 SHA-256 后才可复用；单份快照上限 `64 MiB`，直接文本切片上限 `1 MiB`；严格校验 64 位小写 hex 并拒绝符号链接与库外路径。
- **SQLite V7 三表与一次性重置（`internal/core/schema/sqlite_repo.go`）**：
  - `tree_branches(id, parent_id, name, sort_order, created_at, updated_at)`：独立于磁盘路径的逻辑分组；
  - `tree_placements(item_uid, branch_id, sort_order, usage_hint, pinned_version, retired, updated_at)`：`pinned_version` 为 `NULL` 时跟随最新版本，`>=1` 时固定展示版本，`retired=1` 移出树但保留原文件与完整历史；
  - `asset_versions(item_uid, version_num, snapshot_sha, content_kind, byte_size, note, mime_type, ext, created_at)`（`WITHOUT ROWID`）：按 `(item_uid, version_num)` 线性追加不可变切片；
  - 以 `meta['asset_tree_v7_reset_done']='1'` 幂等守卫，仅在首次迁至 V7 时将非收藏空间旧 `asset` 身份重置为 `source`（`tier_locked=0`），原文件、路径、备注、标签、血缘与收藏原帖完整保留。
- **精选、读版本与取用**
  - `DefaultTierForScannedFile` / `DefaultTierForAuthoredFile` 恒返回 `source`；`UpdateMountDefaultTier` 不再批量升格已有条目；收藏转存副本默认落为 `source`；仅经 `CurateAsset` 写入 V1 快照成功后才登上资产树；
  - `internal/core/workbench_tree.go` 的 `ResolveAssetVersion` 用正版号预览指定版本，零取固定版或最新提交。预览不改固定，指定记录缺失时报告错误。原件离线不影响已保存的内容。
  - `ReadSnapshotBytes` 限量读取并核对内容摘要。文本、图片、普通文件与外部交付共享校验。媒体请求 `assetry-media://snapshot/<sha>` 从只读库位置取得快照，直接用本次校验的字节响应，保留私有 immutable 缓存语义。失败返回 404。界面可重试或改看其他版本。
  - `AssetTreeHome.vue` 的「查看全部」沿用树的子树计数，保留画布与镜头。树、分支画廊和相应检查器向 `OpenItem` 的 default / quicklook、`CopyRef` 的 asset、`StartItemDrag` 传 `displayed: true`。路径、访达、编辑和普通资料入口仍定位原件。空格只走一次快速查看。树上节点拖动仍用于编排。
  - `internal/facade/snapshot.go` 主线程解析版本，调用线程校验并写入独立临时目录，交接前复核条目与版本。每次交付保留版号与扩展名的副本，失败回收，成功留到正常退出。外部编辑须另存。取用不改历史与原件，主窗忽略自身回落的拖动副本。

## 十八、028 独立栏与本地预览（2026-12-30）

- 主窗与受信 WebView 共用透明背景。独立栏和工作区在同一窗口内排版，原生窗控随工作区右移。栏宽 44px，透明间隙 6px，原生命中检测同步。主窗可见时沿用挂线定时器检测两块透明间隔，按下鼠标时不切换命中。关闭挂线仍保留主窗检测。主窗图标取自 Assetry 的 AppIcon.icns（128px）。
- 独立栏取宿主已启用的页面贡献。扩展入口在悬停与点击固定间切换，固定状态仅在再次点击或无可用页面时解除。清单图标经过相对路径校验和 SVG 清洗后以内联数据传输。导航历史包含页面身份。主区仍由原生隔离 WebView 承载，离开后保留内置日记与便签页，禁用、换库或退出释放。第三方页面保留定时回收。
- 画廊与收藏流按可见条目标识过渡，退出层移除播放器、网页及画布。资产库沿用四视图，未设偏好时默认等高。检查器接管播放，Markdown 编辑使用文件快照校验。平台收藏只有封面与链接时仍需打开原帖。
- `assetry-media://item` 使用库内标识和既有挂载校验。照片请求加 `preview=photo`，可带候选 `motion` 标识。同一挂载、同一相对路径去后缀匹配的 MOV 仅是候选，排除丢失及收藏绑定项。辅助进程比对静态图和 MOV 的 Apple 内容标识，匹配才播放。ImageIO 输出最长边 2048px 的 JPEG 和可用拍摄信息。最多并发两个请求，超时 12 秒。无数据库迁移。
- `preview=blend` 仅接受已校验的 .blend 原件。通过 macOS 沙盒启动本机 /Applications/Blender.app，禁自动执行脚本和 IP 联网，写入限私有临时目录与空设备。单并发导出当前可见模型到 GLB 并检查头部与长度，完成后清理。卡面与检查器按带版本的地址复用转换，最后一个视图退出 350ms 后释放。
- PPTX 的应用内快速预览使用本地对话框，检查器和放大窗口共享当前文件版本的页码。按演示文稿关系表确定顺序，解析主题、布局和组合坐标，按页创建绘图层并整体等比缩放，换页释放图片地址。仅使用现有前端依赖。
- Vite 校验入口的静态依赖图。模型按格式导入 three 与加载器，PDF 使用本地 PDF.js 和工作线程，压缩文档按需加载 fflate。模型只解析内嵌资源，文档仅读取内容，表格不执行公式。大小、适用范围和实测记录见 [028 规格](specs/028-independent-rail-and-live-preview.md)。

## 十九、作品保存与接续（034）

- 作品视图从主库单选检查器或多选工具条打开。桌面拖入沿用普通文件收容，按本次拖入批次把成功条目交给当前视图，保存过程时才建立关联。收藏与截屏不可直接加入。
- 每件作品有独立 ULID。SQLite 的 `meta` 按 `work_v1:<ULID>` 存一份带修订号的记录，含名称、资料 UID 与确认时的内容摘要、关联状态、主成果 UID、版本来源和按稿件摘要记录的局部坐标与判断。更正保留原记录。资料可复用，主成果的版本链归属唯一。旧迁移不变。
- `GetWorkDesk` 读取作品和待选资料。主线程解析范围，调用线程核对文件摘要。变更或缺失明确标出，接受变化仅更新引用。`EditWork` 复核库、修订号、来源与版本，保存过程和判断不改精选。选稿与跨文件修订把指定来源的快照写到主成果的 V7 版本链，作品记录与版本、树位置同事务提交。取消精选保留历史。
- 保存新资料及精选前复核挂载写权限，跨文件修订同时检查主成果和来源。固定版本前核验快照。精确去重与视觉相似合并均保护作品引用的条目，取消精选后仍有效。
- `ExportWork` 由用户选目标目录，按展示版或单次指定的历史版本读取校验副本，仅复制勾选的手稿和判断，附 Markdown 说明。文件在独立新目录内排重，失败清理本次输出，不覆盖已有路径。导出不改变固定版、原件或作品。
