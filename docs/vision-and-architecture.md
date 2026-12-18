# assetry · 产品愿景、市场研判与长期架构蓝图（v2 · 深度核验与红蓝对抗校准版）

- **文档状态**：经过 7 路并行深度检索、一手源码核验与红蓝对抗评审校准后的长期产品与架构蓝图（2026-11-30 定稿；2026-12-01 按秋老师拍板的产品主轴、真相源分层与多挂载方案修订，并校正第一节事实；同日按评审结论补入稳定资产身份、日记挂载前移与工程前置顺序，竞品矩阵迁至 `docs/references/market-2026-11.md`；同日再按秋老师拍板写入 MCP 增删改查与分级审批、资产区蒸馏规则与落盘关卡、启动恢复行为，并按矛盾清单 C1–C10 统一口径）
- **关联文档**：`docs/prd.md`（v0.1 范围）、`docs/architecture.md`（唯一技术契约）、`docs/progress.md`（实时研发进度）、`docs/references/refto-spec.md`（Refto 逆向参照）、`docs/specs/backlog-archetype-classifier.md`（三大原型自动推断规则草案）
- **范围纪律**：本文档为 `assetry` 后续版本的长期演进蓝图与止损规范，**不替代 `docs/architecture.md` 的实施契约**。本文的架构方向进入实施前，须先写单页 spec，拍板后的数据结构与接口契约写入 `docs/architecture.md`；两者冲突时以 `docs/architecture.md` 为准。
- **版本号约定**：v0.1 = 单库引擎（S0–S5）；v0.2 = 浏览器扩展与 X 书签同步（已按此命名进入代码与 `progress.md`）；本文路线图从 v0.3 起编号，见第六节。

## 一、当前工作区工程基线（2026-12-18 已刷新）

- **技术栈**：Go `1.27.4`（`CGO_ENABLED=0` 纯 Go）+ `github.com/egoist/mygo v0.10.0`（原生 Metal 挂线刘海 + Content 型唯一 Vue 3 主窗 WebView + `mygo/plugins/sqlite`）+ `github.com/ebitengine/purego v0.11.1`；单轨前端为 Vue 3 + TypeScript（`frontend/`，运行时 `dependencies` 锁定仅 `vue`，经 `go:embed` 随单二进制打包）；端侧 Helper 为独立 Swift 6 包（`ocr-helper/`，`--serve` 常驻 NDJSON 池覆盖 Apple Vision OCR、Quick Look 缩略图与 `NLContextualEmbedding`/`VNGenerateImageFeaturePrintRequest` 多模态嵌入）。
- **验证体系**：`./scripts/verify.sh` 11 步全量自检 + 全量架构安全守卫（R1–R7、`pace` 叶子包、`iframe` 禁令、`vue` 单依赖、扩展最小权限、默认构建零 selftest、UI 异步收容）+ `-race`（`core`/`facade`/`plugin`），以及零依赖 `node --test`（扩展逻辑 + 前端工具、Composable 响应式闭环与全仓 `.vue` SFC 双模编译/SSR 渲染）。
- **已落地能力（001–022）**：
  - **存储与多挂载底座（001–014、016）**：`~/assetry/` 可见数据目录 + 多文件夹原地挂载、SQLite V1–V6（V1–V5 冻结，V6 增 `item_visual`/`item_triage`/`item_embeddings` 三张派生表）、ULID `uid`、O(1) 内存索引与无锁 `MediaSnapshot`/`EmbeddingIndexSnapshot`、`internal/core` 11 子包单向依赖 DAG；
  - **单轨 Vue 3 主窗、挂线刘海、插件与截屏（016–021）**：Pond 219 令牌与 Island 三栏四视图画廊、`internal/core/pace` 三维负载节流、收件箱分诊/每日重温、按需三 AI 动作与双引擎 RRF（`k=60`）混合检索、插件标准 v1（Content 主窗 Untrusted 槽 + 快捷便签样板）、Tendedero 形态原生 Metal 挂线刘海与双槽迷你浮窗、零 TCC 截屏接管与自愈、缩略图幽灵自愈/可见优先/悬停多媒体预览与 021 瀑布流全链路丝滑优化；
  - **工程还债与调度治理（022）**：拆解 `core/store.go`、`facade`（并分组收口 `Options` 钩子）、`ui/app.go`（统一 5 条后台队列泛型调度 `queues.go` 与聚焦扫描跳过已健康监听挂载 `mount_scan.go`）、`App.vue`（抽出 3 个可单测 Composable），并为 Swift 常驻池增加交互高优抢占车道（实时混合搜索与可见区缩略图优先于后台回填）。
- **既有工程底线**：SQLite 写入与内存状态变更仅限主线程；库数据严禁写入 `~/Library/Application Support`；外部挂载目录零 `.assetry` 污染；V1–V5 历史迁移冻结不可改；本地 MCP 仍按既定拍板留待主体日常闭环跑通后实施。

## 二、竞品与开源生态检索（已迁出）

- 2026-11-29 的一手竞品矩阵与开源生态矩阵已原样迁至 `docs/references/market-2026-11.md`（易过期快照，单独维护）；本文只保留 3.1 的格局结论。

## 三、客观市场研判与生态定位校准

### 3.1 市场格局的真实判断（去盲目乐观，去过度悲观）
- **「原地挂载 + 本地 AI + 安全 MCP」已成底座标配，不再是独家壁垒**：DEVONthink 4、Refern、Refto、Spacedrive v2、Cull 已把这条底层能力拉成 2026 年底的新一代及格线。
- **但核心产品形态的组合缝隙依然真实存在**：现有竞品分别受限于各自基因（Eagle/SOOTY/Refern 偏设计师看图与画布、DEVONthink 偏重型传统文档归档、Spacedrive 偏全盘分布式文件管理器、Tendedero 偏临时工作线）。**尚无成熟产品将「macOS 原生轻量壳 + Tendedero 式顶边挂线捕获 + 广义可复用三大资产原型 + 个人认知 Recall 与演化 + Personal Agent MCP 底座」自然串联。**
- **受众定位清醒认知**：本项目定位为**个人长期自用底座 + 开源极客小众精品**（面向重度使用多 Agent 工作流的开发者、科研人员、写作者与多模态创作者），不幻想靠基础 DAM 功能在大众买断红海打价格战。

### 3.2 `assetry` 终局定位

> **`assetry` 是个人非实体资产的管理、沉淀与收集工具，同时作为 Personal Agent 可检索的资产上下文与私人图书馆（Local-First Personal Asset Library & Agent Context Hub）。**

- **目的与手段（2026-12-01 秋老师拍板）**：「收」与「搜」是手段；**非实体资产的管理、沉淀与使用**才是目的。
- **Agent 方向的边界（2026-12-01 修订）**：`assetry` 是外置 Agent 的资产库与脚手架。产品内由内置本地模型或用户显式开启的远端 API 按资产区规则蒸馏与整理（见 5.6）；外置 Agent（OpenBot / Claude Code / 私有 Tailnet 下的 Grok Bot 等）经 MCP 可以检索、读取、新增、标注、修改、删除资产并提交蒸馏产物，按 5.3 权限分级执行：读取与低风险的新增、标注直接执行并记录，修改、移动、删除与蒸馏落盘须经人工审批。
- **底层保障**：内容以文件系统为准、用户元数据以 SQLite 为准、派生索引可重建（分层规则见 5.1）；对内以 Tendedero 式顶边挂线捕获、三大可复用原型与渐进式个性空间，服务个人长期的资产复用与 Recall。

```mermaid
flowchart LR
    C["收：刘海 / 浏览器扩展 / 拖入 / 截图接管"] --> L["主库：原文件 + 外部挂载 + SQLite 索引"]
    L --> D["蒸馏：内置本地模型 / 显式开启的远端 API"]
    D --> O["沉淀：库内 Markdown 资产文件"]
    L --> M["MCP：检索 / 读取 / 增删改（分级审批）"]
    O --> M
    M --> A["外置 Agent"]
    A -.->|"新增 / 修改 / 删除 / 提交产物"| M
```

上图说明：蒸馏产物与原始资产存放在同一主库中；MCP 是双向的，外置 Agent 既读取资产，也按权限分级写回资产库。

## 四、核心产品哲学与六条设计公理

1. **双面接口（Agent-First 底座 + Human-First 界面）**：软件成为 Personal Agent 可直接调用的外置记忆库，同时为人类保留「仓鼠收集安全感、直观可视化与高掌控感」。
2. **唯一核心定义 = 「可复用」**：审美、质量等标尺会随时代与个人成长演化，唯独「可复用」不变；资产支持线性进化切片，淘汰权 **100% 归属用户**。
3. **工具降门槛，消费时顺手检验（Verify-on-Use）**：日常收集与产品内规则产生的内容不设前置审批队列与强迫打卡仪式；内置模型后台异步写入 `auto` 态，人类仅在真正翻阅或被 Bot 召回使用时顺手点 `✓ 有效 / ✕ 误收`（**热路径零 LLM 延迟**）。外置 Agent 的修改、移动、删除与蒸馏落盘按 5.3 走人工审批，审批只针对这类操作，不针对日常收集（C8）。
4. **内容以文件为准 + 逻辑血缘解耦**：原文件与蒸馏产物都是真实文件，文件系统是内容的真相源；标签、备注、分类锁定等用户元数据以 SQLite 为准（每日备份兜底）；FTS、OCR、缩略图等派生数据可随时重建（详见 5.1「真相源分层」）。多目录原地挂载（零复制），跨目录的 1 对多蒸馏通过逻辑引用（`source_ref`）建图，不强制统一物理目录树。
5. **渐进式披露（Day 1 零配置 → Day 30 全火力）**：避免一上来抛出十几套概念制造“强迫症宫殿”；首日单文件夹自动推断原型，高级能力随使用信号自然解锁。资产区的蒸馏规则同样以预设模板提供，Day 1 只选预设、不展示规则编辑（C10）。
6. **微内核稳态优先**：任何新功能必须通过止损线（Kill-Criteria）与进程/模块隔离审视，绝不因外围扩张拖垮内核稳定性。

## 五、核心架构与关键技术方案（经硬核审计修正）

### 5.1 存储模型、三大原型与渐进式数据演进
- **物理存储（主库 + 外部挂载，Multi-Mount）**：以 `(mount_id, rel_path)` 索引用户挂载的任意本地文件夹。挂载区可按需声明角色（`source` 原始流/原料区 vs `vault` 可复用沉淀区），默认全自动推断，**Day 1 不要求手写 YAML 配置**。
- **多挂载落地方案（2026-12-01 拍板，原则：轻便、长期易维护）**：
  - **主库**：用户首次选定的库文件夹即主库，`.assetry/`（SQLite、缩略图、备份）与蒸馏产物全部留在主库内，「拷走主库文件夹即可迁移」继续成立，也不违反「库数据不写 `~/Library/Application Support`」。
  - **外部挂载**：其他文件夹作为外部挂载，登记在主库 SQLite 的 `mounts` 表（挂载路径 + 所在卷标识 + 角色 + 在线状态）；条目使用 V1 已预留的 `storage='linked'`。外部挂载默认能力为 `read_only`：**assetry 不向其写入任何文件**（不建 `.assetry/`、不写 sidecar、不建快照），也不删除其中任何文件。用户可对单个挂载显式授权 `managed_trash`（如截图目录），只允许把其中文件移入系统废纸篓且可撤回，仍不写入新文件（C1）。哪些资产区可作为蒸馏产物目的地见 5.6。
  - **离线与迁移**：外接盘未接入或换电脑后路径变化时，对应挂载显示「离线，可重新指定位置」，只读保留其条目，不标记 `missing`、不清表，其他挂载与主库照常使用。
  - **不采用的方案**：索引放应用数据目录（违反既有红线，且主库不再自包含）；每个挂载各放一份 `.assetry/` 再合并查询（双写与合并维护成本最高，且会污染用户目录）。
  - **实施前须在 spec 中补齐**：新迁移（V3 已用于 `uid`，见下文「稳定资产身份」；`mounts` 表、`items.mount_id`、`idx_items_rel_path` 唯一索引加入挂载维度）、大目录排除规则（`.git`/`node_modules`/隐藏文件等）、FSEvents 增量对账、挂载桌面/文稿/外接盘时的 TCC 授权提示，以及挂载列表持久化（启动恢复行为已拍板，见下一条）。
  - **启动与恢复（2026-12-01 拍板，取代 v0.1「不自动恢复上次的库」）**：完全退出后再启动，直接打开上次的主库并显示主窗口默认视图，不询问；主库路径作为应用偏好只存路径指针，库数据仍留在主库内；上次的库不可达时按「库离线」处理（`architecture.md` 4.6），可重新选择。关闭窗口或隐藏到 Dock 但未退出时，重新激活保持原界面（筛选、搜索词、选中项），不询问。实现时间在 v0.4 日记挂载 spec 中确定。
- **真相源分层（2026-12-01 拍板，原则：轻便、长期易维护）**：

  | 数据 | 权威来源 | 丢失时的兜底 |
  |---|---|---|
  | 原文件（主库 `files/`、`in_place` 文件、外部挂载文件） | 文件系统 | 用户自己的文件，应用只读或经废纸篓操作 |
  | **蒸馏 / 整理产物** | **主库内 Markdown 文件**（frontmatter 记录 `source_ref`、模型标识、`auto/curated/verified/deprecated` 检验状态） | 本身是文件，可迁移，外置 Agent 与 Obsidian 等工具可直接读取 |
  | 标签、备注、原型分类锁定 | SQLite | 每日备份（保留 7 份） |
  | FTS、OCR 文本、缩略图 | SQLite / `.assetry/thumbs` 派生数据 | 可随时重建 |

  - **用户判断的归属（C3/C4）**：原型分类锁定只存 SQLite，不另写 `.assetry/overrides.json`；蒸馏产物的检验状态以 frontmatter 为准，界面点 `✓/✕` 时只改 `status` 一行，写回前比对 mtime，文件已被外部编辑则提示冲突、不覆盖；`✕` 比例等统计从扫描 frontmatter 生成的 SQLite `derivations` 派生表计算。
  - **不做逐文件 sidecar**：多挂载后 sidecar 会写进用户目录（如代码仓），双写同步也需要长期维护；PRD 中的 P1「JSON Sidecar 容灾同步」由本分层取代，后续若确需轻量容灾，仅在主库 `.assetry/` 内做库级导出。
  - 蒸馏产物的具体目录、文件命名与 frontmatter 字段在蒸馏 MVP spec 中拍板。
- **稳定资产身份（2026-12-01 拍板）**：
  - 每个条目新增永久不变的 `uid`（ULID，按创建时间可排序），主库在 `meta` 中记录 `library_uid`；SQLite 自增 `id` 只在库内使用。
  - 对外引用一律用 `uid`：MCP 返回值、蒸馏产物 frontmatter 的 `source_ref`、外部 Agent 引用、访问记录与后续导出。引用格式 `assetry://<library_uid>/<uid>`，附带定位提示（挂载 + `rel_path` + 大小 + `sha256`），文件丢失后据此重新关联。
  - 改名、移动、对账识别改名、切换挂载位置时 `uid` 保持不变；SQLite 丢失后从文件重建索引时能否找回原 `uid`，取决于备份或导出手段，在 V3 spec 中一并设计。
  - 落地：新迁移 V3 增加 `items.uid TEXT NOT NULL UNIQUE` 并回填历史行（严禁改已落盘迁移），排在 v0.3 MCP 之前；具体 DDL 在实施 spec 中拍板后写入 `docs/architecture.md`。
- **三大可复用资产原型（配合 `Source` 原料层；实际覆盖面待 500 条以上真实资产验证）**：
  - **感知型（Sensory）**：参考图、色卡、质感、光影图、字体、灵感视频片段。**默认预设不做 AI 文字蒸馏**，只做色卡/尺寸/OCR/相似检索；纯视觉瀑布流呈现。
  - **制品型（Artifact / Bundle）**：CSS 动效组件、代码片段、AI 视频完整画布节点流、生图 Prompt + 成图、Agent Skill、3D 模型/场景包（`.blend`/`.glb`+贴图）、网文设定卡/桥段模板。**严禁胡乱概括**，只做结构化参数提取；支持把关联子目录聚合展示为单张原子 Bundle 卡片。
  - **认知型（Cognitive）**：日记反思、阅读批注 + 个人理解、拆书心得、项目复盘。**默认预设中唯一自动蒸馏的原型**；以四段式展签（现场视觉/原句锚点 + 1 句触发语境 + 1–2 句核心判断 + `auto/curated/verified/deprecated` 检验状态）呈现，放弃廉价游戏化与强迫打卡式晚间复盘。
  - **Source 原料层**：承接整本网文 TXT、完整论文 PDF、长会议录音、临时截图目录等未拆解原料。
  - **原型与蒸馏的关系（C9）**：是否蒸馏、怎么蒸馏由资产区规则决定（5.6）；上述「不蒸馏 / 自动蒸馏」是预设规则的默认匹配条件，用户可在资产区内显式改变。

### 5.2 顶边刘海架构：单进程采用 Tendedero 挂线 UI 设计（Route A 升级版）

经对 [alejandrobujan/tendedero](https://github.com/alejandrobujan/tendedero)（v2.1.1）源码的硬核审计，**明确放弃「Fork Tendedero 作为第二套 SwiftUI 独立 UI 进程（双进程 Route B+）」**（原因：macOS 27 纯 CLT 缺 SwiftUI macro plugin 易断链；`Line.swift` 1050 行强耦合本地 `URL`/`UserDefaults` 需重写 ~2800 行；双 UI 进程会触发 TCC 分裂、macOS 14+ `yieldActivation` 抢焦点失败与孤儿进程）。

**最终拍板方案（单进程吸收 Tendedero 挂线 UI + 零 TCC 系统机制）**：
- **UI 设计语言**：在 `assetry` 单进程 `internal/ui/notch.go`（`mygo/ui`）中，**采用 Tendedero 的「顶边挂线（Clothesline）」作为刘海展示层 UI 设计**——保留其丝滑下滑挂线视觉、单击复制、**Pin** 固定左侧防挤出、**Hold** 脱离顶边悬浮置顶、拖出复用，并原生融合 `assetry` 的任意格式拖入收容、统一 FTS5/OCR 跨库秒搜、一键「入藏到 Vault」与打开主窗口入口（遵守 MIT 排除条款，使用 `assetry` 独立命名与原创图标）。
- **移植 Tendedero ~500 行零 TCC 核心系统机制**（经纯 Go / 极薄桥接或短生命周期 Helper 实现）：
  1. `com.apple.screencapture`（含 macOS 27 `location-screenshot`/`location-screenrecording`）无权限截屏目录接管与异常/正常退出还原；
  2. `kMDItemIsScreenCapture` xattr 识别 + PNG/JPEG/GIF/WebP/HEIC 文件尾字节完整性校验（防读半成品）；
  3. `IsSecureEventInputEnabled()` + `org.nspasteboard.ConcealedType/TransientType/AutoGeneratedType` 剪贴板隐私过滤；
  4. `.nonactivatingPanel` 不抢焦点面板 + 全屏避让。
- **截图目录托管**：用户自定义截屏落盘目录自动作为 `assetry` 的 `Source` 挂载区，全机只跑一份 Apple Vision OCR，未 Pin/未入藏的过期截图可按需一键清进废纸篓（接管截图目录时由用户显式授权该挂载 `managed_trash`，见 5.1）。

### 5.3 Personal Agent 统一 MCP 架构（OpenBot + 私有 Tailnet Grok Bot）

采用**「一套核心能力 + 双传输层」**，彻底覆盖本地与云端 Personal Agent：

- **传输层 1 · 本地 `stdio` + `127.0.0.1` Streamable HTTP**（v0.3 优先，首版开放 L0 读取 + L1 新增与标注，v0.3.1 开放 L2 审批操作，见下方权限分级）：
  - 直接服务 **Claude Code、Cursor、Codex、Grok Build** 以及两类开源 Personal Agent——**[regnull/openbot](https://github.com/regnull/openbot)**（原生 `stdio` + Streamable HTTP）与 **[CopilotKit/OpenBot](https://github.com/CopilotKit/OpenBot)**（Streamable HTTP + `OPENBOT_ALLOW_LOOPBACK_MCP=1`）。
  - **进程模型（2026-12-01 定为方案 A）**：`stdio` MCP 由客户端自行拉起独立进程，而 SQLite 写入只在 GUI 主线程，独立进程不得直接写库。
    - 方案 A（采用）：`stdio` 进程只做薄代理，转发到 App 内 `127.0.0.1` 本地服务，复用 `internal/core/bridge` 已有的配对、令牌鉴权、限流与主线程写入投递。MCP 含写操作后，写入与审批都必须经过 App，方案 B 的独立读进程不再有优势。App 未运行时代理返回明确错误。
    - 读路径：App 进程内另开 SQLite 只读连接（`mygo/plugins/sqlite` 支持 `OpenOptions.ReadOnly`，WAL 并发读），查询不占界面主线程；写路径仍走主线程单一入口。
  - **权限分级（2026-12-01 拍板）**：每个 MCP 客户端单独配对、单独令牌，按级授权：

    | 级别 | 操作 | 执行方式 |
    |---|---|---|
    | L0 读取 | 检索、取详情、读正文 / OCR / 蒸馏产物、列标签 | 配对后默认授予；受资产区 `agent_visible` 限制 |
    | L1 新增与标注 | 收容新资产到指定可写资产区、加标签、追加备注 | 默认直接执行并记录、可撤回；用户可按客户端改为需审批 |
    | L2 修改与删除 | 改标题 / 覆盖备注、删标签、跨区移动、移入废纸篓、提交蒸馏产物、批量操作 | 始终 `propose → 人工批准 → 执行 → 可撤回` |
    | 禁止 | 硬删除、写入或删除 `read_only` 挂载内文件、修改资产区规则与权限、访问不可见资产区 | 任何级别都不开放 |

    - 所有写操作记录客户端、工具、参数摘要与结果，可在主窗查看并撤回；审批卡复用桥接配对确认卡的交互。
    - 废纸篓是唯一删除方式；审批超时按拒绝处理。
  - **首版工具面待定**：工具清单与返回内容（路径 / OCR 文本 / 缩略图 / 蒸馏产物）在 spec 中按 3 个以上真实调用场景确定（如「Claude Code 写前端时检索我收藏的 CSS 动效」「把这段生成的 Prompt 存进资产库并打标签」）；对外一律使用 `uid`（5.1）。
- **传输层 2 · 私有 `Tailscale Serve` HTTPS MCP 网关**（服务云端 **Grok Bot**；排在本地 MCP 稳定之后，见 6.2）：
  - 依托 Tailscale OAuth Apps GA 与 Grok Bot 原生内置 Tailscale 插件，**直接走私有 Tailnet（`*.ts.net`）访问本机 HTTPS MCP，无需公网 Tailscale Funnel**；配合 Tailscale ACL（`custom:grokbot == true` 仅放行目标端口）+ Bearer Token/OAuth 鉴权。
  - **协议兼容细节**：远程 HTTP 端点采用**无状态单请求 JSON-RPC 响应**，规避 Grok Bot 远程客户端不复用 `Mcp-Session-Id` 与 GET SSE 挂起的实测问题。
  - **待补**：上述 Grok Bot / Tailscale 产品行为需补充一手来源链接；远程访问的攻击面大于仅监听回环的桥接，实施前须单独写威胁模型，并明确云端 Agent 可访问的挂载范围、默认排除项与访问日志策略。
  - **远程权限默认值**：远程客户端默认只授予 L0；L1 须用户显式开启；L2 始终逐条审批。
- **分级信任与 Rubric 防护**：
  - 主动收藏直通入库（零 HITL）；产品内规则产物后台异步写 `auto` 态 + 人类消费时顺手点 `✓/✕`；外置 Agent 的写操作按上方 L0–L2 分级，高危覆盖/批量修改强制 `propose_changes → confirm → undo`；
  - 确定性校验（文件头/尺寸/Schema）下沉纯 Go；LLM 审核全异步且缓存键绑定 `(asset_hash, rubric_version, model_id)`；每个分区负样本严格控制在 **3–5 条正交边界样本**防过拟合误杀。
- **认知蒸馏的模型来源与隐私默认**：PRD 技术约束「零外部大模型权重下载」仅为 v0.1 阶段的范围声明，不适用于 v0.4+；v0.4 认知型蒸馏允许内置小型 Agent、引入本地小模型或接入云端 API。默认优先本地模型处理日记/反思等强隐私内容，云端 API 仅作用户显式开启的可选项，不默认启用。
- **蒸馏执行位置**：产品内部（内置本地模型 / 显式开启的远端 API）按资产区规则蒸馏；外置 Agent 也可经 MCP 提交蒸馏产物（L2，进审批箱）。两类产物都经 5.6 的落盘关卡校验后，按 5.1「真相源分层」落为可写资产区内的 Markdown 文件（C7）。

### 5.4 内置 `ui.WebView`、三层缩略图、进化切片与 `dsh-UIform` 工程边界

- **复用 `mygo` 原生内置 `ui.WebView`（不再手写 `WKScriptMessageHandler`）**：
  - **安全红线**：预览本地 `.html`/`.svg`、CSS 动效组件或网页快照时，**强制开启 `PageOptions.Untrusted: true` + `ContentRules`**，杜绝自定义协议默认全权限导致的 RCE 越权风险。
  - **内存红线**：全应用强制池化 **1–2 个复用 `ui.WebView` 实例**（内存控制在 ~60–150 MB），切离 3D/动效页时释放 WebGL/跳转 `about:blank`。
  - **定位克制**：仅作轻量「侧边栏 Web Pins 精选阅读/快照采集 + CSS 活态预览」，绝不重造多标签通用浏览器；外部 RSS/阅读器（Follow/NetNewsWire/Readwise）优先通过标准输入协议或挂载目录接入。
- **三层缩略图管线（修正 `QLThumbnailGenerator` 盲区）**：
  - ① **纯 Go 头部快解层**：直读 `.blend` `TEST` 缩略图块、RAW EXIF 内嵌 JPEG、PSD/AI 头部；
  - ② **系统 `QLThumbnailGenerator` 层**：处理 `.pdf`/`.mp4`/常规图片与已装第三方 QL 插件的格式；
  - ③ **按需离屏回退层**：对 `.glb`/`.fbx` 或缺兼容流的 `.psd`/`.ai` 走单实例按需渲染并写 LRU 缓存；重度专业格式（RAW 直方图/百万面 3D/Excel 公式）不硬卷解析器，双击直唤专业软件。
- **APFS `clonefile` 进化切片边界与三档主权淘汰**：
  - 线性里程碑切片（`v1 → v2 → v3` 横向视觉胶片条 + 一句话进化注记）；快照统一放主库 `.assetry/snapshots/`：与主库同一 APFS 卷的文件用 clonefile（探测 `VOL_CAP_INT_CLONE`），跨卷文件改为普通复制并受配额限制，或该挂载不提供切片；不在外部挂载所在卷写快照（C2），exFAT/NAS 显式降级；对 Safe-Save 大文件设配额与保留上限；在 `FSEvents` 2–5 秒静默窗口后触发快照并加 Time Machine 排除属性；原生 Git 仓直接只读复用提交历史。
  - 淘汰完全由用户决定，分三档：**标本归档（`archived`/`superseded`）**、**移出索引（Unindex，原文件不动）**、**系统废纸篓（Trash + 撤回）**，配合安静的「沉睡资产」可选视图。
- **`dsh-UIform` 定制降维落地**：
  - Backlog 阶段（见 6.2）采用**声明式数据驱动 Slot 配置（JSON/TOML）+ L1 动态 `tokens.go` 资产反哺主题/字体**，不造第三方代码插件 UI 引擎；实施前直接读取本地 `dsh-UIform` 原文档并将规范内联至本仓 `docs/`。

### 5.5 保持内核稳定的四道架构防火墙
1. **微内核职责锁死**：`internal/core` 永远只管挂载对账、元数据与 FTS5 索引、血缘与切片记录、安全文件操作、事务备份。
2. **重型解析全子进程隔离**：保持 `CGO_ENABLED=0`，OCR/缩略图/外部解码走超时可控子进程；所有自研 `purego` 回调按签名单例分配防表耗尽。
3. **单一主线程写入收敛口**：UI、刘海、外部目录、`ui.WebView`、MCP 的 SQLite 写入全部归口统一写入管线与单事务模型，提交只在主线程；按 005 草稿，复制、写盘、fsync、哈希等文件 I/O 在后台可取消协程完成，再回主线程提交。
4. **UI 配置与资产库彻底隔离**：Slot 布局、主题 Token、WebView 状态独立存储，清空 UI 配置不影响底层资产库分毫。

### 5.6 资产区、蒸馏规则与落盘关卡（2026-12-01 拍板）

- **资产区（Zone）**：一个外部挂载，或主库内的一个子目录，是规则的作用单位。每个资产区由用户定义：是否蒸馏、按材料类型的蒸馏规则、产物放到哪个资产区、审批模式（`auto_all / external_only / review_all`）、是否对外置 Agent 可见（`agent_visible`）。
- **蒸馏规则（Rule）**：「匹配哪些材料 → 用什么提示词与模型 → 产出什么结构 → 放到哪里」，带版本号；一个资产区可有多条规则（如日记区：`.md` 走反思卡、音频走转写 + 要点）。以预设模板提供（日记 / 阅读摘录 / 素材 / 代码片段），Day 1 只选预设，规则编辑属 Day 30 高级配置。
- **落盘关卡（Gate）**：内置模型与外置 Agent 的产物都先进主库 `.assetry/staging/`，经确定性校验（纯 Go，不调 LLM）后才进入目标资产区：
  1. frontmatter 符合 schema 版本，`sources` 中的 `uid` 全部存在；
  2. 目标资产区可写（`read_only` 挂载永远不能作为目的地），且允许接收该规则或该客户端的产物；
  3. 来源资产对提交方可见：外置 Agent 不能为它看不到的资产提交产物；
  4. 只接受 Markdown，限制大小，文件名消毒，禁止路径穿越；
  5. 同一规则、同一组来源、同一来源指纹已有产物时，按规则选择「跳过 / 新版本」。
- **分级核准（C8）**：内部规则产物通过校验后直接落盘为 `auto`，用时顺手 `✓/✕`；外置 Agent 提交的产物进审批箱，批准后落盘为 `curated`；资产区可改变该默认。产物自身标记 `role: derived`，默认不再被蒸馏，防止循环。
- **数据位置**：资产区与规则定义存主库 `.assetry/zones/`、`.assetry/rules/`（跟库走、可迁移，界面编辑）；产物是目标资产区内的 Markdown；血缘索引 `derivations` 由扫描 frontmatter 生成、可重建。字段与目录在 v0.4 spec 中拍板。

```mermaid
flowchart LR
    IN["内置模型 / 显式开启的远端 API"] --> ST["暂存区 .assetry/staging/"]
    EX["外置 Agent（MCP L2 提交）"] --> ST
    ST --> V{"确定性校验"}
    V -->|"不通过"| RJ["退回并写明原因"]
    V -->|"内部产物"| AUTO["落盘 status=auto"]
    V -->|"外部产物"| REV["审批箱"]
    REV -->|"批准"| CUR["落盘 status=curated"]
    AUTO --> Z["目标资产区 + 血缘索引"]
    CUR --> Z
```

上图说明：两类产物走同一个暂存区和同一套校验，区别只在通过校验后是否需要人工批准。

## 六、渐进式披露 UX 与止损线驱动路线图（v0.1 → Backlog）

### 6.1 渐进式披露（零配置首日体验）
- **Day 1**：首次启动只选 1 个文件夹，默认隐藏多挂载、Rubric、切片与 Slot 定制；按草案启发式规则（设计未验证，见 `docs/specs/backlog-archetype-classifier.md`）初步归类三大原型，允许误判，检查器随时手动纠偏；开箱即用极速搜图搜字不依赖分类准确度。
- **Day 7**：添加第 2 个挂载目录时浮现 Mount 切换器；资产被 MCP 命中或翻阅时轻柔浮现 `✓/✕` 校验微按钮；同一资产出现多版本时折叠显示进化切片。
- **Day 30**：按需开启高级配置、自定义 Rubric 负样本、资产区蒸馏规则编辑、声明式 Slot 编排与多 Agent 权限隔离。

### 6.2 分期路线图与明确止损线（Kill-Criteria）

> **2026-12-01 调整**：按 3.2 新主轴，蒸馏从原 v0.4 实验性 Backlog 提前为核心阶段；只读 MCP 工作量最小，排在蒸馏之前，用来验证外置 Agent 是否真的会调用；多挂载主要扩大收集面，排在蒸馏之后；远程 MCP 排在本地 MCP 稳定之后。原 v0.2a/v0.2b 的验收标准与止损线原样保留在对应新阶段中。同日评审后再调整两处：蒸馏 MVP 需要认知型输入，因此把「单个日记 / 笔记文件夹只读挂载」从 v0.5 前移到 v0.4（多挂载方案的最小子集）；工程前置固定为「界面状态移出 core → 005 → core 拆包 + V3 `uid`」三步。同日第三次调整：MCP 从「只读」改为增删改查 + 分级审批（5.3），v0.3 开放 L0/L1，新增 v0.3.1 审批箱开放 L2，v0.4 的外部蒸馏提交直接复用该审批箱。
>
> **2026-12-07 调整（015 生产实践审计定稿）**：014 多目录挂载已全量合入 `main`。按秋老师拍板的 **「同意减法 + 选 S2」**（见 `docs/specs/015-tree-plugin-gateway-vue-shell.md`）：① 将 **MCP（原 v0.3/v0.3.1）顺延至软件主体成型后最后做（015 M4）**，保持 `assetry` 为「本地文件夹资产管家 + Agent 外置图书馆」；② 优先执行 **015 M1（首页默认全部、全库搜索、默认 App 打开、多选批量、键盘流、复制引用 + 014 界面减法）** 与 **M2（极简 Go 门面 + S2 双窗开关逐页迁 Vue 3，保留 Metal 刘海与既有单测）**；③ 修订下方原「500 条前绝不写通用 Schema/插件引擎」止损线——砍掉 T0 声明式渲染器、延后 T2 子进程与无调用方空抽象，仅保留**单档轻 Web 插件（`ui.WebView`）**，且必须由真实痛点触发（先挂生图输出目录试用 14 天再决定是否启 M3）。

```mermaid
flowchart LR
    A["v0.1 真机验收"] --> B["v0.2 浏览器扩展 X 联调"]
    B --> P1["界面状态移出 core"]
    P1 --> P2["005 入库后台化"]
    P2 --> P3["core 拆包 + V3 uid"]
    P3 --> C["v0.3 本地 MCP：读取 + 新增标注"]
    C --> C1["v0.3.1 MCP 审批箱：修改 / 删除"]
    C1 --> D["v0.4 日记只读挂载 + 蒸馏 MVP"]
    D --> E["v0.5 多目录挂载"]
    E --> F["v0.6 体验增强"]
    E --> G["v0.7 远程 MCP"]
    F --> H["Backlog"]
    G --> H
```

| 阶段 | 核心交付 | 验收标准（Exit Criteria） | 明确止损线（Kill-Criteria） |
|---|---|---|---|
| **v0.1（当前收尾）** | S0–S5 代码已全部合入 `main`，剩真机 GUI 验收（目录选择、拖入、Quick Look、带 OCR 的完整窗口点选） | 单库引擎零丢数据、`./scripts/verify.sh` 全绿、完成真机截图核查 | — |
| **v0.2（浏览器扩展，代码已合入）** | MV3 扩展 + 本地桥接服务 + X 书签被动同步（`docs/specs/004-browser-bridge-x-bookmark-sync.md`） | 秋老师在真实 Chrome 登录 X 完成联调：被动拦截、按图拆卡、限流暂停与右键收集 | — |
| **工程前置** | ① 界面状态移出 `internal/core`（纯搬迁，行为不变）→ ② `docs/specs/005-ingest-off-main-thread.md`（文件 I/O 移出主线程，修复 B7/B8）→ ③ `internal/core` 按领域拆包 + V3 迁移加 `uid`（见 5.1） | 每步 `verify.sh` 全绿；① 完成后 `internal/core` 不再持有界面状态；慢盘拖入大文件时界面不卡；历史条目全部回填 `uid` | — |
| **v0.3（本地 MCP：读取 + 新增标注，原 v0.2b 本地部分）** | **本地 `stdio`/HTTP MCP Server 接 OpenBot/Claude Code**，首版开放 L0 读取 + L1 新增与标注（权限分级、进程模型与工具面见 5.3），附写操作记录与撤回 + 资产区 `agent_visible` 开关 | 你本人连续 14 天把它接入真实 Agent 工作流且确实被调用 | 若 2 周后 MCP 从未被真实调用、或调用后体验不稳定，**暂停 MCP 新协议扩展**，只保留能跑通的最小协议面 |
| **v0.3.1（MCP 审批箱）** | L2 操作（修改、删标签、跨区移动、移入废纸篓、批量操作）走 `propose → 人工批准 → 执行 → 可撤回`；审批卡复用桥接配对确认卡 | 真实 Agent 发起的修改 / 删除全部经审批后执行且可撤回，无绕过审批的路径 | 仅在 v0.3 验收通过后开工；若 2 周内无任何 L2 请求，审批箱停在最小实现，不扩展批量与规则化审批 |
| **v0.4（日记只读挂载 + 蒸馏 MVP）** | **单个日记 / 笔记文件夹只读挂载**（按 5.1 多挂载方案只登记 1 个外部挂载，不向该目录写入，为蒸馏提供认知型输入）+ 产品内本地模型 / 显式开启的远端 API 蒸馏可整理资产 → 主库 Markdown 产物（`source_ref` 1 对多血缘 + **四段式展签**）+ **Verify-on-Use 顺手 `✓/✕`** + 落盘关卡（内部产物直落 `auto`，外置 Agent 提交的产物复用 v0.3.1 审批箱，见 5.6）+ 日记资产区预设规则 + MCP 可读取蒸馏产物；首版入队范围（资产区预设规则 + 用户显式触发）在 spec 拍板 | 你本人连续 14 天内蒸馏产物被翻阅或被外置 Agent 经 MCP 调用，且 `✕ 误收` 比例可接受 | 若 2 周内产物几乎无人翻阅或调用，**暂停扩展新的蒸馏原型与自动入队**，只保留用户手动触发；不提前写通用 Schema/插件引擎 |
| **v0.5（多目录挂载，原 v0.2a）** | **多目录原地挂载**（在 v0.4 单挂载基础上扩展到任意数量，方案见 5.1） | 你本人连续 14 天每天在真实工作流中用它搜资料，多挂载无数据丢失 | 若上线 2 周后你仍习惯用 Spotlight/Finder 找文件，**立刻暂停挂载相关新功能**，回头打磨启动速度与检索排序 |
| **v0.6（体验增强模块，原 v0.3）** | **单进程 Tendedero 挂线刘海 UI + 零 TCC 截屏接管** + **受控 `ui.WebView`（1–2 池化实例，`Untrusted: true`）轻量 Web Pins 快照** | 彻底消灭桌面截屏垃圾；各模块支持独立开关，关闭不影响 Core | 若 `ui.WebView` 网页抓取/登录态维护成本失控，直接退回「URL + Readability Markdown 离线保存」；挂线特效调试超期则先保核心截屏入库与一键复制 |
| **v0.7（远程 MCP，原 v0.2b 远程部分）** | **私有 `Tailscale Serve` HTTPS 接 Grok Bot**（需先补来源与威胁模型，见 5.3） | 你本人连续 14 天在云端 Agent 工作流中确实调用 | 若 2 周后从未被真实调用、或调用后体验不稳定，**暂停远程传输扩展**，只保留本地 MCP |
| **Backlog（实验性，由真实痛点触发）** | **DAG 血缘图谱视图** + **Bundle 原子包** + **APFS 同卷进化胶片条与三档主权淘汰** + **`dsh-UIform` 声明式 Slot 编排与 L1 主题反哺** + **3D 树独立视角 / 桌面小面板 / 多端打包** | 由真实高频使用痛点驱动字段与视图演化，不靠臆测提前写空接口 | **2026-12-07 修订**：不提前写通用 Schema、T0 声明式渲染器或无调用方的重型插件引擎；单档轻 Web 插件（015 M3）须先以「挂载生图输出目录试用 14 天」验证痛点后再启动；某 Backlog 连续 30 天无实际痛点倒逼即移出路线图 |

- **止损线的度量**：「连续 14 天使用 / 被调用」需在对应阶段 spec 中给出本地记录手段（如本地搜索次数、MCP 调用次数、蒸馏产物翻阅次数，只存主库内、不上传），避免止损判断只凭感觉。

## 七、剩余未完全闭环的核验记录（Unresolved）

- 竞品相关的未闭环核验已随竞品矩阵迁至 `docs/references/market-2026-11.md` 第二节。
- **`Treyang/dsh-UIform` 源码细节**：因私有仓库 GitHub MCP 未返回单文件正文，本文对其 Slot 模型的引用基于提交记录；Backlog 阶段正式动工前需直接核对本机原文档。
- **三大原型自动推断启发规则**：三方评审融合草案（待真实资产验证，非已拍板规格）已原样迁至 `docs/specs/backlog-archetype-classifier.md`；v0.4 蒸馏 MVP 若采用自动白名单入队，须先在该草案基础上写实施 spec。
