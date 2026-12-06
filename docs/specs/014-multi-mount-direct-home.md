# 014 · 去主库多文件夹挂载、资产/原始资料双层解耦、直进主页与文件夹工作台

- 创建：2026-12-05 ｜ 最近更新：2026-12-07（M0–M5 全量合入 `main` 并清零非阻塞旧债；同步更新状态行）
- 状态：已完成（2026-12-06 全量合入 `main` 并清理开发分支；界面减法与日常体验解锁由 `015-tree-plugin-gateway-vue-shell.md` 承接）

## 要做什么

彻底告别「先绑一个主库才能用」的单库心智，把 `assetry` 演进为**打开即进主页、文件夹与内容阶段解耦、支持双向血缘沉淀与文件夹工作台直接编辑**的本地资产管理器：

1. **打开即进主页，取消前置选库页**：不再弹出独立的启动选库引导窗，直接进入三栏主窗口；默认展示**「资产」可筛选总览页**，用户随时在侧栏点 `＋ 添加文件夹` 挂入日记库、学习库、设计参考、论文目录等任意自定义文件夹。
2. **「物理文件夹 × 内容生命周期」双层解耦（资产 / 原始资料 / 收藏夹）**：
   - **文件夹一律平等、默认 `read_write`**：无论挂入的是资产目录还是原始资料目录，在文件操作性质上完全一致——等于直接操作原文件夹，只是提供可视化工作台（单个目录仍可按需一键切 `read_only` 保护）。
   - **文件夹设「默认归属」三选一**：
     - `asset`（资产区）：新扫入/新建/拖入的文件默认归为「资产」（如日记库、设计参考）；
     - `source`（原始资料区）：默认归为「原始资料」（如截图目录、论文原文、内置收件箱）；
     - `mixed`（混合工作区）：同一文件夹同时放原始资料与沉淀资产（如学习库/科研库——外部扫入默认 `source`，在应用内新建的笔记/提炼默认 `asset`）。
   - **单条内容可原地一键切换，零复制**：任何一条文件都能在检查器或右键一键切换「标为资产 ↔ 归为原始资料」（原地锁定，原文件不动，主页「资产页」立刻生效）。
   - **双向血缘关联**：对着任意原始资料（或收藏夹条目）点击「基于此新建笔记 / 提炼资产」或「转存/提升为资产」，自动写入逻辑血缘关系；检查器支持双向跳转（资产看「来源资料」、资料看「已衍生 N 篇资产」）。
   - **收藏夹独立定位**：书签、网页剪藏、X/B站/知乎帖子与随手笔记存放在独立收藏空间（`space='collection'`），**不算正式资产、偏记事本与集中暂存**，不污染主页资产页，有价值时可一键「转存为资产」。
3. **「位置放侧栏 + 大类型/格式/标签放搜索栏」防臃肿检索**：
   - 侧栏移除现有 12 项细碎「类型」列表，只保留**空间入口（资产 / 原始资料 / 收藏夹）+ 自定义文件夹列表 + 折叠常用标签**。
   - 主页顶部可一键切换范围（默认「资产」，可切「原始资料 / 全部」）；搜索框最左侧放固定 **6 大类下拉**（图片 / 视频 / 音频 / 文档 / 代码 / 其他），选定大类后下方动态浮现**第二行筛选条**：仅展示当前范围真实存在的文件格式（超 6 个折叠「更多」）与高频子标签，点选即与关键词实时组合检索。
4. **自定义文件夹工作台 & 可视化直接编辑**：
   - 文件夹的**默认归属**（`asset` / `source` / `mixed`）与**工作台模板**（`gallery` 画廊 / `journal` 日记 / `docs` 文档）正交组合：如「日记库 = 资产 + 日记模板」，「科研库 = 混合 + 文档模板」。
   - 在可写文件夹内直接新建 Markdown（日记模板带「今天」一键建/开 `YYYY/MM/YYYY-MM-DD.md`）、用原生 `mygo/ui/editor` 编辑器原地编辑保存、重命名、建子目录、拖入文件、废纸篓删除与 `Cmd+Z` 撤回。

```mermaid
flowchart TB
  subgraph DataDir["统一可见数据目录 ~/assetry/（首启静默建、不弹窗、避开 iCloud、可迁移）"]
    HUB[".assetry/ · hub.sqlite 全局索引 + thumbs + backups + tmp"]
    INBOX["收件箱/ · 刘海与全局拖入默认落点（内置 · source · read_write）"]
    COLL["收藏夹/media/ · 剪藏图片与 X 媒体（内置 · collection）"]
  end
  M1["自定义文件夹：日记库（默认 asset · 日记模板 · read_write）"]
  M2["自定义文件夹：学习/科研库（混合 mixed · 文档模板 · read_write）"]
  M3["自定义文件夹：论文/截图（默认 source · 画廊模板 · read_write）"]
  HUB -->|"mounts 表登记，按 (mount_id, rel_path) 索引；原目录零 .assetry 污染"| M1 & M2 & M3 & INBOX
  HUB --> COLL
```

```mermaid
flowchart LR
  S["原始资料（tier=source）"] -->|"① 原地标为资产（零复制，原文件不动）"| A["正式资产（tier=asset · 主页默认展示）"]
  S -->|"② 整理复制/移动到目标文件夹"| A
  S -->|"③ 基于资料新建/提炼笔记（item_relations 双向血缘）"| A
  C["收藏夹（space=collection · 记事本/书签）"] -->|"转存为资产（媒体复制 / 帖转 .md + 血缘）"| A
```

上图说明：物理层所有用户文件夹平级挂载、零 `.assetry` 污染且默认可直接编辑；逻辑层通过「文件夹默认归属 + 条目级零复制切换 + 双向血缘表」把原始资料、正式资产与收藏夹干净解耦。

---

## 边界与规则

### 1. 数据目录与老 V3 库兼容（已拍板：1A + 2A）
- **可见数据目录 `~/assetry/`**：首次启动静默创建，绝不放 `~/Documents`（避免 iCloud「桌面与文稿」同步损坏 SQLite），拒绝落在 `~/Library/Mobile Documents` 下；设置页支持「移动数据目录…」。保留每日首开 7 份原子备份 + 迁移前不可轮转副本，并补充「导出收藏夹为 Markdown」与「导出元数据 JSON」。
- **老 V3 库零破坏导入**：启动发现 `last-library.json` 指向旧 V3 库时，主窗顶部出非阻塞横幅；先只读打开预演并展示 **≤5 条样本前后对比**；确认后以 `kind=legacy_library, default_tier=asset, capability=read_write` 挂载为「旧资产库」，完整保留 `uid`、标签、备注、OCR 文本（`link/note/X 帖` 归收藏夹），**对旧库磁盘字节零修改、旧版 App 仍可打开回滚**；旧 `assetry://<旧library_uid>/<uid>` 通过 `mounts.legacy_library_uid` 别名解析。

### 2. 资产 vs 原始资料双层规则与双向血缘（已拍板：A1 + A2）
- **归属优先级**：条目 `tier_locked = 1`（用户手动标记）永远优先于所属文件夹的 `default_tier`，重扫、改名、修改文件夹默认归属均不覆盖锁定条目。
- **混合工作区（`mixed`）初值规则**：后台扫描发现的已有/外部放入文件默认 `asset_tier = 'source'`；用户在应用内直接新建的 Markdown/日记/提炼笔记默认 `asset_tier = 'asset'`；两种条目均支持一键原地互切。
- **修改文件夹默认归属**：切换某文件夹的 `default_tier`（`asset ↔ source`）时，仅更新该文件夹下 `tier_locked = 0` 的条目，已锁定条目保持原态；切换为 `mixed` 不批量改动存量条目。
- **流转与双向血缘**：
  - 原地认领：仅更新 `asset_tier='asset', tier_locked=1`，不复制不移动文件。
  - 整理复制/移动：同卷走 APFS `clonefile` 零额外空间复制（跨卷普通复制），独占落位防覆盖；可写目录支持选择「移动」，移动后保留原 `uid` 并更新 `(mount_id, rel_path)`。
  - 基于资料新建/提炼笔记：在混合目录中默认就地新建在同文件夹（也可自选目标可写文件夹），新建 `.md` 并在 `item_relations` 记录 `derived_from`（支持 1 篇资产关联多份原始资料）；检查器双向展示「来源资料」与「衍生资产（N）」并可点击直跳。
  - 三大原型（感知型 / 制品型 / 认知型）暂不提前进入 014 主页筛选，待有真实高频资产后再演进。

### 3. 检索与界面状态边界
- **6 大类型映射**（纯查询映射 `model.KindGroupOf(AssetKind)`，零 DDL）：`图片(image)` · `视频(video)` · `音频(audio)` · `文档(pdf/doc/text/web)` · `代码(code)` · `其他(archive/other)`；`link/note` 专属收藏夹不进大类。
- **动态二级筛选**：选定大类后动态聚合当前范围下真实存在的扩展名（按频次降序，超 6 个折叠「更多」）与前 6 个高频标签，AND 组合过滤；作用域跟随当前侧栏/顶栏位置，`⌘⇧F` 或下拉切「全部空间」可跨空间检索。
- **UI 状态守卫不变**：空间、资产/原始资料范围、挂载、大类、格式 chips 筛选状态全归 `internal/ui/ViewState`，经 `model.ItemQuery`（新增 `Space / AssetTier / MountUIDs / KindGroup / Exts`）传入 `core`，严禁回流 `internal/core`。

### 4. 文件夹权限与工作台直接编辑（已拍板：3 修订 A）
- **能力分级（修订 `architecture.md` 8.2）**：
  - `read_write`（**资产、原始资料、混合文件夹、收件箱、旧资产库全部默认**）：索引、搜索、预览、新建、直接编辑保存、重命名、建子目录、拖入复制、废纸篓删除与撤回。
  - `managed_trash`（按需可切）：只读浏览 + 允许移入系统废纸篓并撤回。
  - `read_only`（按需一键切保护，如代码仓/归档盘）：纯只读保护，禁用全部写删入口。
  - **不可逾越底线**：后台任务（OCR / 缩略图 / AI）对用户挂载目录**绝对零写入**；一切文件修改仅由用户显式操作触发；**绝不硬删除**，删除一律走系统废纸篓 + `Cmd+Z` 撤回（原有文件删除照旧弹二次确认卡）。
- **工作台编辑最小闭环（原生 `mygo/ui`，零新增依赖）**：
  - 编辑器采用 `mygo/ui/editor`（原生支持 Markdown 高亮、软换行、查找替换）或 `ui.TextArea`，仅对 UTF-8 文本类且 `≤ 2 MB` 文件开启直接编辑。
  - **防外部修改覆盖**：打开文件时记录基线 `(mtime, size, sha256)`，打开期间用 `mygo.WatchFiles` 仅监听该单文件；保存前复验基线，若被外部编辑器改过，弹冲突卡仅提供「重新载入 / 另存为副本」，**绝不静默覆盖**；保存走同目录 temp + `fsync` + `rename` 原子写并即时刷新 `sha256` 与 FTS5。
  - **目录操作安全**：新建（`O_EXCL` + `CollisionName`）、重命名（硬链接独占防覆盖语义，保留 `uid`）、建子目录、拖入（005 三段式异步收容）前后均复验真实路径在对应挂载根内。

### 5. 收藏夹独立边界
- 以 `items.space = 'collection'` 与资产/原始资料隔离，不污染主页资产页与大类筛选。
- 顶部提供「＋ 记一条」记事本快记；浏览器扩展 `/v1/clip` 与 X 书签同步全部落入收藏夹（**扩展侧零改动**，桥接安全守卫全保留）。
- 顶部刘海：拖入文件默认落「收件箱」（可在设置改为任一可写文件夹）；粘贴纯文本/URL 落「收藏夹」。
- 支持单条与 X 多图整组「转存为资产」（图片复制、纯文字帖渲染为 `.md` 并写入 `item_relations` 的 `saved_from` 血缘，原收藏保留并标「已转存」）。

### 6. SQLite V4 数据契约与防呆安全
- **严禁修改历史迁移**：V1/V2/V3 DDL、字面量版本号与 SHA-256 冻结守卫原样不动；`DatabaseUserVersion` 升至 `4`，升级前强制留存不可轮转的 `pre-v4-*` 备份副本。
- **核心表与索引变更**：
  ```sql
  CREATE TABLE mounts (
    id                 INTEGER PRIMARY KEY,
    uid                TEXT NOT NULL UNIQUE,              -- 26 位 ULID
    kind               TEXT NOT NULL CHECK (kind IN ('user','system_inbox','system_collections','legacy_library')),
    default_tier       TEXT NOT NULL DEFAULT 'asset' CHECK (default_tier IN ('asset','source','mixed')),
    template           TEXT NOT NULL DEFAULT 'gallery' CHECK (template IN ('gallery','journal','docs')),
    capability         TEXT NOT NULL DEFAULT 'read_write' CHECK (capability IN ('read_only','managed_trash','read_write')),
    display_name       TEXT NOT NULL,
    root_path          TEXT NOT NULL,                     -- EvalSymlinks 后绝对真实路径
    volume_uuid        TEXT,
    root_dev           INTEGER,
    root_inode         INTEGER,
    legacy_library_uid TEXT,                              -- 旧 V3 库导入幂等键 + URI 别名
    exclude_rules      TEXT,                              -- 用户追加排除规则（JSON）
    state              TEXT NOT NULL DEFAULT 'online' CHECK (state IN ('online','offline','removed')),
    sort_order         INTEGER NOT NULL DEFAULT 0,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    last_scan_at       INTEGER
  );
  CREATE UNIQUE INDEX idx_mounts_root   ON mounts(root_path) WHERE state != 'removed';
  CREATE UNIQUE INDEX idx_mounts_legacy ON mounts(legacy_library_uid) WHERE legacy_library_uid IS NOT NULL;

  CREATE TABLE item_relations (
    from_uid   TEXT NOT NULL,                             -- 衍生/提升/转存得到的资产 uid
    to_uid     TEXT NOT NULL,                             -- 来源原始资料或收藏条目 uid
    kind       TEXT NOT NULL CHECK (kind IN ('derived_from','promoted_from','saved_from')),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (from_uid, to_uid, kind)
  );
  CREATE INDEX idx_item_relations_to ON item_relations(to_uid);

  ALTER TABLE items ADD COLUMN mount_id    INTEGER REFERENCES mounts(id);
  ALTER TABLE items ADD COLUMN space       TEXT;          -- 'mount' | 'collection'；NULL 视为 'mount'
  ALTER TABLE items ADD COLUMN asset_tier  TEXT CHECK (asset_tier IN ('asset','source'));
  ALTER TABLE items ADD COLUMN tier_locked INTEGER NOT NULL DEFAULT 0;
  DROP INDEX idx_items_rel_path;
  CREATE UNIQUE INDEX idx_items_mount_rel_path
    ON items(mount_id, rel_path) WHERE rel_path IS NOT NULL AND deleted_at IS NULL;
  CREATE INDEX idx_items_mount ON items(mount_id);
  CREATE INDEX idx_items_space ON items(space);
  CREATE INDEX idx_items_tier  ON items(asset_tier);
  CREATE INDEX idx_items_ext   ON items(ext);
  PRAGMA user_version = 4;
  ```
- **防越界、防嵌套、扫描排除与离线**：
  - 拒绝挂载 `/`、家目录本身、`~/Library`、`/System`、`/Applications`，拒绝数据目录及已有挂载的任何祖先/子孙路径（真实路径 + `os.SameFile` 覆盖 APFS 大小写不敏感）。
  - 扫描内置排除（不可关）：隐藏项（`.` 开头，含 `.git`/`.assetry`/`.DS_Store`）、`node_modules`、`.Trash`/`.Trashes`、macOS 包目录（`.app`/`.photoslibrary`/`.fcpbundle` 等）、0 字节文件、既有崩溃残留探针前缀；符号链接不跟随出挂载根；单目录超 5 万文件先提示确认。
  - 外接盘拔出或目录不可达 → 仅该挂载置 `offline`，条目只读保留不标缺失不清表，其他挂载照常；「重新指定位置」校验 `root_dev/inode` 或抽样 `sha256` 后更新路径；「移除文件夹」仅软标记 `state='removed'` 与条目 `deleted_at`（30 天内可恢复），**原磁盘文件零改动**。
  - 非测试代码中约 68 处 `LibraryStore.CurrentLocation` 统一收口到按挂载解析的 `absPath(item)`，保持 `internal/core` 9 子包与 R1–R5 依赖守卫零破坏。

---

## 不做什么

- 本期不做全挂载 `FSEvents` 实时监听（仅正在编辑的单文件走 `mygo.WatchFiles`，目录对账走切回窗口 / 手动刷新后台异步扫描）。
- 本期不做三大资产原型（感知/制品/认知）自动分类与筛选（留待积累真实高频资产后再开）。
- 本期不往任何用户挂载文件夹内写入 `.assetry`、标记文件或 sidecar。
- 本期不做所见即所得富文本排版与图床内嵌、不做 iCloud 冲突自动合并、不做资产区 AI 蒸馏自动入队（v0.4）与 MCP（v0.3）、不做云端同步账号。

---

## 什么算做完（6 阶段里程碑）

每阶段在独立 `feat/014-*` 分支推进，均须通过 `./scripts/verify.sh`（含 R1–R5 与 `-race`）；涉及 UI 阶段须用隔离 `HOME` 真实启动并截图核查（含无刘海屏顶部药丸）：

| 里程碑 | 核心交付 | 验收标准 |
|---|---|---|
| **M0 规格与文档对齐** | 锁定拍板结论，同步修订 `architecture.md` 与 `AGENTS.md` 相关口径 | 文档与 `014` spec 完全一致，无冲突红线 |
| **M1 数据底座与 V4 迁移** | `~/assetry/` 自动创建、V4 迁移（`mounts` + `item_relations` + `items` 4 列）、嵌套/越界防护、排除规则、双层归属判定与原地切换/锁定、后台扫描主线程落库、68 处 `CurrentLocation` 收口 `absPath(item)` | V1–V3 SHA 冻结守卫不破；V3→V4 保留 `uid`/标签/OCR；双层归属/锁定/血缘增查删单测通过；嵌套与系统目录拒绝单测通过；`--check` 过 V4；`-race` 全绿 |
| **M2 直进主页 + 文件夹管理 + 旧库导入** | 取消启动引导窗直进主页；顶栏「资产 / 原始资料 / 全部」切换；侧栏空间与文件夹区（含 `asset/source/mixed` 归属与 `read_write/read_only` 切换）；单条原地标为资产/资料与血缘跳转；旧 V3 库 ≤5 样本预演与只读导入；数据库损坏卡迁入主窗 | 隔离 HOME 首启直达空主页；旧库导入条目/`uid`/标签逐条一致且旧库磁盘字节零改动；原地标为资产零复制且主页立即可见；拔盘仅对应目录离线 |
| **M3 防臃肿检索** | 移除侧栏 12 项类型；搜索栏 6 大类下拉 + 动态格式/标签 chips + 作用域跟随 + `⌘⇧F` 跨空间 | 10k 条目两字检索 + 大类 + 格式筛选 `< 50 ms`；UI 状态守卫全绿 |
| **M4 文件夹工作台** | `docs`/`journal` 模板；新建 md / 日记「今天」按钮 / 「基于此资料新建笔记（自动写血缘）」；原生编辑保存 + 三元组冲突卡 + 单文件 `WatchFiles`；重命名/建目录/拖入/废纸篓撤回 | 外部改文件后保存弹冲突卡且原文件未被覆盖；从资料新建笔记后检查器双向血缘可见可跳；重命名 `uid` 不变；`read_only` 零写入口；挂载目录无 `.assetry` 残留 |
| **M5 收藏夹独立 + 转存 + 导出** | `space='collection'` 独立收藏夹 + 「记一条」；桥接与刘海落点切换；收藏转存为资产（写 `saved_from` 血缘）；导出收藏夹 Markdown 与元数据 JSON | 扩展剪藏/X 同步落收藏夹且不污染资产页；转存后目标目录落真实文件并可双向溯源；扩展单测与桥接守卫全绿 |

---

## 关键决策备注

- 2026-12-06（全量拍板定稿）：
  1. 数据目录采用 `~/assetry/` 可见目录（1A），避开 `~/Documents` 防 iCloud 破坏 SQLite，保留「库数据不进系统应用目录」红线；
  2. 旧 V3 库采用只读预演（≤5 样本）后导入为「旧资产库」挂载（2A），旧库零写入可回滚；
  3. 资产与原始资料文件夹一律默认 `read_write`（3 修订 A），操作原文件夹性质一致，按需可单目录切只读保护；
  4. 资产与原始资料改为「文件夹默认归属（`asset/source/mixed`）× 条目级原地切换锁定（`asset_tier + tier_locked`）× 双向血缘表（`item_relations`）」双层解耦模型，零复制流转，为后续 v0.4 蒸馏与 v0.3 MCP 预留无缝衔接。
