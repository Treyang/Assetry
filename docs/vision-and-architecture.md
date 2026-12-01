# assetry · 产品愿景、市场研判与长期架构蓝图（v2 · 深度核验与红蓝对抗校准版）

- **文档状态**：经过 7 路并行深度检索、一手源码核验与红蓝对抗评审校准后的长期产品与架构蓝图（2026-11-30 定稿；2026-12-01 按秋老师拍板的产品主轴、真相源分层与多挂载方案修订，并校正第一节事实）
- **关联文档**：`docs/prd.md`（v0.1 范围）、`docs/architecture.md`（唯一技术契约）、`docs/progress.md`（实时研发进度）、`docs/references/refto-spec.md`（Refto 逆向参照）、`docs/specs/backlog-archetype-classifier.md`（三大原型自动推断规则草案）
- **范围纪律**：本文档为 `assetry` 后续版本的长期演进蓝图与止损规范，**不替代 `docs/architecture.md` 的实施契约**。本文的架构方向进入实施前，须先写单页 spec，拍板后的数据结构与接口契约写入 `docs/architecture.md`；两者冲突时以 `docs/architecture.md` 为准。
- **版本号约定**：v0.1 = 单库引擎（S0–S5）；v0.2 = 浏览器扩展与 X 书签同步（已按此命名进入代码与 `progress.md`）；本文路线图从 v0.3 起编号，见第六节。

## 一、当前工作区工程基线（v0.1 现状）

- **技术栈**：Go `1.27.4`（`CGO_ENABLED=0` 纯 Go）+ `github.com/egoist/mygo v0.10.0`（Metal GPU 原生界面 + `mygo/plugins/sqlite` + 内置 `ui.WebView`）+ `github.com/ebitengine/purego v0.11.1`；端侧 OCR Helper 为独立 Swift 6 包（`ocr-helper/`），调用 macOS 原生 Apple `Vision`（`VNRecognizeTextRequest`，零模型下载）。本机使用 Homebrew Go 与 Apple Swift CommandLineTools（无完整 `Xcode.app`）。
- **验证体系**：`./scripts/verify.sh` 8 步全量检查（`gofmt`、`CGO_ENABLED=0 go build`、`internal/core` 单测、`assetry --check`、Swift 构建/单测、Helper 健康检查、正式产物不含 `--trash-selftest` 守卫、浏览器扩展 JS 语法与 MV3 清单权限守卫）。
- **v0.1 进度（约 85%）**：S0 决策、S1 SQLite 持久化/WAL/每日原子备份/去示例、S2 同卷 `clonefile` + `in_place` 原地索引 + 废纸篓删除与原样撤回（含 3 轮返修与 M1–M3 人工终验）、S3（FTS5 中文字符级搜索，10k 两字基准 ~0.33ms）、S4（Apple Vision OCR 异步队列 + Swift Helper JSON 协议）、S5（`QLThumbnailGenerator` 缩略图 + UI 类型图标回退 + `stat` 对账；5.4 节三层缩略图中的纯 Go 头部快解层与离屏回退层尚未实现）代码均已合入 `main`，当前处于真机 GUI 验收阶段。
- **v0.2 进度**：浏览器扩展（MV3，Chrome/Edge 共用）与本地桥接服务（`127.0.0.1:41627`、SQLite V2 迁移、桌面端代下载图片）已合入 `main`，桌面端 GUI 验收通过，待真实 Chrome 登录 X 联调；`docs/specs/005-ingest-off-main-thread.md`（入库写盘移出主线程）为草稿，待拍板。
- **既有工程底线**：SQLite 写入与 UI 状态变更仅限主线程（005 落地后文件 I/O 移到后台，SQLite 提交仍回主线程）；库数据严禁写入 `~/Library/Application Support`；严禁修改已落盘的历史迁移脚本。
- **已知工程债**：`internal/core` 已有 41 个文件（超过 `AGENTS.md`「单包 > 30 文件即拆分」信号，`store.go` 约 2000 行），在开工 MCP、蒸馏与多挂载前需按领域拆包。

## 二、全量一手竞品与开源生态检索（已纠偏）

### 2.1 核心商业竞品一手核验矩阵（截至 2026-11-29）

| 竞品 | 最新版本与定价 | 存储模型 | 本地 AI / MCP 与核心差异 |
|---|---|---|---|
| **[Eagle](https://en.eagle.cool/store)** | 4.0（V5 仍在重构无 Beta）；**\$34.95** 买断（2 台，含终身更新及 V5） | 强制拷贝进 `.library`（[V5 官博](https://cn.eagle.cool/blog/post/eagle-v5-development-update)未提及原地索引，重心为自托管 Host 多端访问 + Audit Log） | AI Search/AI Action/MCP 已下放至 4.0 插件中心；[AI Search](https://eagle.cool/blog/post/eagle-plugin-ai-search) 自然语言目前仅搜文本元数据（不直接看图）；MCP 无协议级事务撤销护栏 |
| **[SOOTY](https://sooty.app/zh/)** | 首页 1.7.0（中文日志至 1.6.1）；\$29/\$39/\$99（¥168/¥228 起，**仅含 1 年更新**） | 单资产子目录 + `metadata.json`；1.1.1/1.3.0 起同步 Finder 目录变更，网盘/NAS 单写多读锁 | 92% Rust + GPUI（10 万条 0.14s 开库、6ms 视觉语义搜索）；1.5GB 本地模型 + OCR；13 工具 MCP 含 `propose/apply/undo_changes`；沙箱插件；1.5.1 新增画布，1.6.0 新增菜单栏拖拽面板 |
| **[Refto](https://refto.one/)** | `0.1.0-beta.16`；首发 \$12.99/\$16.99（1.0 后 \$18.99/\$24.99，含更新） | **拷贝（APFS clone）或原地链接**，自动追踪文件移动 | 纯 Go (`mygo`) + Swift MLX/Vision（基础 AI 1.3GB + 视觉理解 1.7GB）；刘海操作盘 + 画布 + 12 媒体工具 + 多端 E2EE 同步（LAN/NAS/WebDAV/S3）+ 本地 MCP；Windows 引擎正在密集落地 |
| **[DEVONthink 4](https://www.devontechnologies.com/apps/devonthink/releases)** | 4.4 Tycho（2026-08）；\$99–\$499（2 台，含 1 年更新） | **导入或外部文件夹原地索引**双模式 | 长期占据 macOS 高端文档/研究归档阵地；支持本地 Ollama/LM Studio，4.3 内置**近 60 命令级安全 MCP（含隐私脱敏）**，4.4 推出 **AI Library（Role/Prompt/Skills）**；缺轻量视觉展柜与刘海采集 |
| **[Refern](https://refern.app/)** | 1.11.1（跨 Win/Mac/Linux）；\$35 买断（3 台，含更新） | **普通工作区默认原地索引外部目录/外接盘** | 画师参考库 + 无限画布 + 关系图谱；内置本地 MCP（`read/write/organize` 分权令牌、全日志可撤销、禁删原文件）+ 本地 Auto Tagger + 语义搜索 |
| **[Refchi](https://refchi.com/)** | 2026-03 上线，免费闭源（Apple Silicon / Win） | Copy / Link 原地双模式 | 50+ 格式 + 端侧语义搜索/OCR/自动打标；无刘海与 MCP |
| **相邻分流产品** | [Fabric.so](https://fabric.so/)（云端虚拟盘 + Context Layer）、[Obsidian](https://slite.com/learn/obsidian-vs-notion) + 免费核心 **Bases**（单 Vault Markdown 视图 + 社区 MCP）、Readwise Reader（官方 MCP）、Billfish / Pixcall、Kosmik、mymind | 各偏云端、纯文本 Markdown 或单向阅读流 | 均未同时覆盖「多目录跨格式本地原生 + 顶边挂线捕获 + 可复用制品/认知沉淀」 |

### 2.2 全量开源生态核验矩阵

| 开源项目 | 状态与协议（2026-11-29） | 实证能力与对 `assetry` 的真实参照意义 |
|---|---|---|
| **[Spacedrive v2](https://github.com/spacedriveapp/spacedrive)** | 39.6k ★，**Apache-2.0**（2026-03 转宽松许可），v2.0 Beta 定于 2026-12-05 | **生态级头号开源参照**：Rust Daemon + SQLite FTS5 + BLAKE3 + in-place 监听，定位 *"One API for people and software"*，原生内置 MCP/CLI/Skills 与 Validate→Preview→Execute 三段式；但定位是跨设备重型分布式资源管理器，非轻量个人策展与 Recall 空间 |
| **[Cull](https://github.com/glebis/cull)** | 10 ★，Apache-2.0，v0.6.2（已 Apple 公证） | macOS 优先（Tauri 2 + Rust + SQLite + ONNX），in-place 浏览外接盘 + 端侧 CLIP/DINOv2 + 本地 MCP/CLI + Scoped Tokens + `cull://`；垂直聚焦摄影与 AI 生图挑图，无刘海与通用文档 OCR |
| **[Falcon](https://github.com/AhmedKhan-GH/falcon)** / **[yAssets](https://github.com/maosensen/yAssets)** | 极早期高频迭代（Falcon MIT/Apache-2.0；yAssets 已 Apple 公证） | Falcon 纯 Rust+egui 兼容 Eagle `.library` + 端侧 `candle` CLIP + Eagle MCP；yAssets Tauri 2 + 只读 Agent API/MCP；均偏早期单库视觉素材 |
| **[Tendedero](https://github.com/alejandrobujan/tendedero)** | 3.5k ★，**MIT**（排除名称与图标），v2.1.1（Swift/AppKit/SwiftUI） | **顶边挂线交互标杆**：无高危 TCC 权限接管截屏/录屏/剪贴板，内置本地 Vision OCR 搜索（`⌃⌥F`）、Pin 固定、Hold 悬浮置顶、Markup 标注与录屏裁剪；定位为临时工作线，无多目录 DAM 与 MCP |
| **[Karakeep](https://github.com/karakeep-app/karakeep)** | 30.9k ★，AGPL-3.0，v0.35.0 | Web 自托管书签/笔记/图片，已内置图片 OCR 与官方 `karakeep-mcp`；非桌面原生 in-place |
| **[TagStudio](https://github.com/TagStudioDev/TagStudio)** / **[TagSpaces](https://github.com/tagspaces/tagspaces)** | 7.3k ★ GPL-3.0 / 5.4k ★ AGPL-3.0 | 成熟原地标签工具；均无内置 OCR、AI 检索与 MCP |
| **[Deta Surf](https://github.com/deta/surf)** | 3.7k ★，Apache-2.0（**已事实停滞**） | 2025-11 托管服务关闭，近半年仅 dependabot 自动更新，无原生 MCP/OCR；**不再视为主要威胁** |
| **[Screenpipe](https://github.com/screenpipe/screenpipe)** / **[arkiv](https://github.com/vulture-s/arkiv)** | **Source-Available（非 OSI 开源）** | Screenpipe 走 24/7 录屏工作流发现；arkiv 走影视 DIT 垂直检索；场景均与静态可复用资产库错位 |
| **[TheBoringNotch](https://github.com/TheBoredTeam/boring.notch)** / **[NotchMore](https://github.com/Codseus/NotchMore)** / **[FunNotch](https://github.com/JoshuaT1105/FunNotch)** | 原生 SwiftUI 刘海工具 | 偏临时文件架/媒体控制（NotchMore 含基础剪贴板 OCR），均无持久化多挂载 DAM 与 MCP（注：Droppy 上游主仓为 `iordv/Droppy`） |

## 三、客观市场研判与生态定位校准

### 3.1 市场格局的真实判断（去盲目乐观，去过度悲观）
- **「原地挂载 + 本地 AI + 安全 MCP」已成底座标配，不再是独家壁垒**：DEVONthink 4、Refern、Refto、Spacedrive v2、Cull 已把这条底层能力拉成 2026 年底的新一代及格线。
- **但核心产品形态的组合缝隙依然真实存在**：现有竞品分别受限于各自基因（Eagle/SOOTY/Refern 偏设计师看图与画布、DEVONthink 偏重型传统文档归档、Spacedrive 偏全盘分布式文件管理器、Tendedero 偏临时工作线）。**尚无成熟产品将「macOS 原生轻量壳 + Tendedero 式顶边挂线捕获 + 广义可复用三大资产原型 + 个人认知 Recall 与演化 + Personal Agent MCP 底座」自然串联。**
- **受众定位清醒认知**：本项目定位为**个人长期自用底座 + 开源极客小众精品**（面向重度使用多 Agent 工作流的开发者、科研人员、写作者与多模态创作者），不幻想靠基础 DAM 功能在大众买断红海打价格战。

### 3.2 `assetry` 终局定位

> **`assetry` 是个人非实体资产的管理、沉淀与收集工具，同时作为 Personal Agent 可检索的资产上下文与私人图书馆（Local-First Personal Asset Library & Agent Context Hub）。**

- **目的与手段（2026-12-01 秋老师拍板）**：「收」与「搜」是手段；**非实体资产的管理、沉淀与使用**才是目的。
- **Agent 方向的边界**：当前聚焦**产品内部**——由内置本地模型或用户显式开启的远端 API，对可整理、可蒸馏的资产进行蒸馏与整理；蒸馏产物与其他资产一起，通过 MCP 等标准协议开放给外置 Agent（OpenBot / Claude Code / 私有 Tailnet 下的 Grok Bot 等）检索与使用。外置 Agent 是资产的使用方，不是产品内的整理执行者。
- **底层保障**：内容以文件系统为准、用户元数据以 SQLite 为准、派生索引可重建（分层规则见 5.1）；对内以 Tendedero 式顶边挂线捕获、三大可复用原型与渐进式个性空间，服务个人长期的资产复用与 Recall。

```mermaid
flowchart LR
    C["收：刘海 / 浏览器扩展 / 拖入 / 截图接管"] --> L["主库：原文件 + 外部挂载 + SQLite 索引"]
    L --> D["蒸馏：内置本地模型 / 显式开启的远端 API"]
    D --> O["沉淀：库内 Markdown 资产文件"]
    L --> M["MCP：检索与读取"]
    O --> M
    M --> A["外置 Agent"]
```

上图说明：蒸馏产物与原始资产存放在同一主库中，MCP 负责把两者开放给外置 Agent 使用。

## 四、核心产品哲学与六条设计公理

1. **双面接口（Agent-First 底座 + Human-First 界面）**：软件成为 Personal Agent 可直接调用的外置记忆库，同时为人类保留「仓鼠收集安全感、直观可视化与高掌控感」。
2. **唯一核心定义 = 「可复用」**：审美、质量等标尺会随时代与个人成长演化，唯独「可复用」不变；资产支持线性进化切片，淘汰权 **100% 归属用户**。
3. **工具降门槛，消费时顺手检验（Verify-on-Use）**：彻底避免前置审批队列与强迫打卡仪式；Agent 后台异步写入 `auto` 态，人类仅在真正翻阅或被 Bot 召回使用时顺手点 `✓ 有效 / ✕ 误收`（**热路径零 LLM 延迟**）。
4. **内容以文件为准 + 逻辑血缘解耦**：原文件与蒸馏产物都是真实文件，文件系统是内容的真相源；标签、备注、分类锁定等用户元数据以 SQLite 为准（每日备份兜底）；FTS、OCR、缩略图等派生数据可随时重建（详见 5.1「真相源分层」）。多目录原地挂载（零复制），跨目录的 1 对多蒸馏通过逻辑引用（`source_ref`）建图，不强制统一物理目录树。
5. **渐进式披露（Day 1 零配置 → Day 30 全火力）**：避免一上来抛出十几套概念制造“强迫症宫殿”；首日单文件夹自动推断原型，高级能力随使用信号自然解锁。
6. **微内核稳态优先**：任何新功能必须通过止损线（Kill-Criteria）与进程/模块隔离审视，绝不因外围扩张拖垮内核稳定性。

## 五、核心架构与关键技术方案（经硬核审计修正）

### 5.1 存储模型、三大原型与渐进式数据演进
- **物理存储（主库 + 外部挂载，Multi-Mount）**：以 `(mount_id, rel_path)` 索引用户挂载的任意本地文件夹。挂载区可按需声明角色（`source` 原始流/原料区 vs `vault` 可复用沉淀区），默认全自动推断，**Day 1 不要求手写 YAML 配置**。
- **多挂载落地方案（2026-12-01 拍板，原则：轻便、长期易维护）**：
  - **主库**：用户首次选定的库文件夹即主库，`.assetry/`（SQLite、缩略图、备份）与蒸馏产物全部留在主库内，「拷走主库文件夹即可迁移」继续成立，也不违反「库数据不写 `~/Library/Application Support`」。
  - **外部挂载**：其他文件夹作为外部挂载，登记在主库 SQLite 的 `mounts` 表（挂载路径 + 所在卷标识 + 角色 + 在线状态）；条目使用 V1 已预留的 `storage='linked'`。**assetry 不向外部挂载目录写入任何文件**（不建 `.assetry/`、不写 sidecar），删除时也永远不删库外原文件（沿用 `architecture.md` 4.3 约定）。
  - **离线与迁移**：外接盘未接入或换电脑后路径变化时，对应挂载显示「离线，可重新指定位置」，只读保留其条目，不标记 `missing`、不清表，其他挂载与主库照常使用。
  - **不采用的方案**：索引放应用数据目录（违反既有红线，且主库不再自包含）；每个挂载各放一份 `.assetry/` 再合并查询（双写与合并维护成本最高，且会污染用户目录）。
  - **实施前须在 spec 中补齐**：V3 迁移（`mounts` 表、`items.mount_id`、`idx_items_rel_path` 唯一索引加入挂载维度）、大目录排除规则（`.git`/`node_modules`/隐藏文件等）、FSEvents 增量对账、挂载桌面/文稿/外接盘时的 TCC 授权提示，以及「持久化挂载列表」与 v0.1「不自动恢复上次的库」的关系。
- **真相源分层（2026-12-01 拍板，原则：轻便、长期易维护）**：

  | 数据 | 权威来源 | 丢失时的兜底 |
  |---|---|---|
  | 原文件（主库 `files/`、`in_place` 文件、外部挂载文件） | 文件系统 | 用户自己的文件，应用只读或经废纸篓操作 |
  | **蒸馏 / 整理产物** | **主库内 Markdown 文件**（frontmatter 记录 `source_ref`、模型标识、`auto/curated/verified/deprecated` 检验状态） | 本身是文件，可迁移，外置 Agent 与 Obsidian 等工具可直接读取 |
  | 标签、备注、原型分类锁定 | SQLite | 每日备份（保留 7 份） |
  | FTS、OCR 文本、缩略图 | SQLite / `.assetry/thumbs` 派生数据 | 可随时重建 |

  - **不做逐文件 sidecar**：多挂载后 sidecar 会写进用户目录（如代码仓），双写同步也需要长期维护；PRD 中的 P1「JSON Sidecar 容灾同步」由本分层取代，后续若确需轻量容灾，仅在主库 `.assetry/` 内做库级导出。
  - 蒸馏产物的具体目录、文件命名与 frontmatter 字段在蒸馏 MVP spec 中拍板。
- **三大可复用资产原型（配合 `Source` 原料层覆盖 95%–99% 个人资产）**：
  - **感知型（Sensory）**：参考图、色卡、质感、光影图、字体、灵感视频片段。**严禁 AI 文字蒸馏**，只做色卡/尺寸/OCR/相似检索；纯视觉瀑布流呈现。
  - **制品型（Artifact / Bundle）**：CSS 动效组件、代码片段、AI 视频完整画布节点流、生图 Prompt + 成图、Agent Skill、3D 模型/场景包（`.blend`/`.glb`+贴图）、网文设定卡/桥段模板。**严禁胡乱概括**，只做结构化参数提取；支持把关联子目录聚合展示为单张原子 Bundle 卡片。
  - **认知型（Cognitive）**：日记反思、阅读批注 + 个人理解、拆书心得、项目复盘。**唯一需要 1 对多血缘蒸馏的原型**；以四段式展签（现场视觉/原句锚点 + 1 句触发语境 + 1–2 句核心判断 + `auto/curated/verified/deprecated` 检验状态）呈现，放弃廉价游戏化与强迫打卡式晚间复盘。
  - **Source 原料层**：承接整本网文 TXT、完整论文 PDF、长会议录音、临时截图目录等未拆解原料。

### 5.2 顶边刘海架构：单进程采用 Tendedero 挂线 UI 设计（Route A 升级版）

经对 [alejandrobujan/tendedero](https://github.com/alejandrobujan/tendedero)（v2.1.1）源码的硬核审计，**明确放弃「Fork Tendedero 作为第二套 SwiftUI 独立 UI 进程（双进程 Route B+）」**（原因：macOS 27 纯 CLT 缺 SwiftUI macro plugin 易断链；`Line.swift` 1050 行强耦合本地 `URL`/`UserDefaults` 需重写 ~2800 行；双 UI 进程会触发 TCC 分裂、macOS 14+ `yieldActivation` 抢焦点失败与孤儿进程）。

**最终拍板方案（单进程吸收 Tendedero 挂线 UI + 零 TCC 系统机制）**：
- **UI 设计语言**：在 `assetry` 单进程 `internal/ui/notch.go`（`mygo/ui`）中，**采用 Tendedero 的「顶边挂线（Clothesline）」作为刘海展示层 UI 设计**——保留其丝滑下滑挂线视觉、单击复制、**Pin** 固定左侧防挤出、**Hold** 脱离顶边悬浮置顶、拖出复用，并原生融合 `assetry` 的任意格式拖入收容、统一 FTS5/OCR 跨库秒搜、一键「入藏到 Vault」与打开主窗口入口（遵守 MIT 排除条款，使用 `assetry` 独立命名与原创图标）。
- **移植 Tendedero ~500 行零 TCC 核心系统机制**（经纯 Go / 极薄桥接或短生命周期 Helper 实现）：
  1. `com.apple.screencapture`（含 macOS 27 `location-screenshot`/`location-screenrecording`）无权限截屏目录接管与异常/正常退出还原；
  2. `kMDItemIsScreenCapture` xattr 识别 + PNG/JPEG/GIF/WebP/HEIC 文件尾字节完整性校验（防读半成品）；
  3. `IsSecureEventInputEnabled()` + `org.nspasteboard.ConcealedType/TransientType/AutoGeneratedType` 剪贴板隐私过滤；
  4. `.nonactivatingPanel` 不抢焦点面板 + 全屏避让。
- **截图目录托管**：用户自定义截屏落盘目录自动作为 `assetry` 的 `Source` 挂载区，全机只跑一份 Apple Vision OCR，未 Pin/未入藏的过期截图可按需一键清进废纸篓。

### 5.3 Personal Agent 统一 MCP 架构（OpenBot + 私有 Tailnet Grok Bot）

采用**「一套核心能力 + 双传输层」**，彻底覆盖本地与云端 Personal Agent：

- **传输层 1 · 本地 `stdio` + `127.0.0.1` Streamable HTTP**（v0.3 优先，首版只读）：
  - 直接服务 **Claude Code、Cursor、Codex、Grok Build** 以及两类开源 Personal Agent——**[regnull/openbot](https://github.com/regnull/openbot)**（原生 `stdio` + Streamable HTTP）与 **[CopilotKit/OpenBot](https://github.com/CopilotKit/OpenBot)**（Streamable HTTP + `OPENBOT_ALLOW_LOOPBACK_MCP=1`）。
  - **进程模型（实施 spec 须拍板，倾向方案 A）**：`stdio` MCP 由客户端自行拉起独立进程，而 SQLite 为单连接且写入只在 GUI 主线程，独立进程不得直接写库。
    - 方案 A：`stdio` 进程只做薄代理，转发到 App 内 `127.0.0.1` 本地服务，复用 `internal/core/bridge` 已有的鉴权、限流与 `RunOnMain` 投递（代价：App 未运行时 MCP 不可用）。
    - 方案 B：独立进程以只读方式打开 SQLite（WAL 允许并发读），写操作仍转发给 App。
  - **首版工具面待定**：工具清单、返回内容（路径 / OCR 文本 / 缩略图 / 蒸馏产物）与权限分级在 spec 中按 3 个以上真实调用场景确定（如「Claude Code 写前端时检索我收藏的 CSS 动效」）。
- **传输层 2 · 私有 `Tailscale Serve` HTTPS MCP 网关**（服务云端 **Grok Bot**；排在本地 MCP 稳定之后，见 6.2）：
  - 依托 Tailscale OAuth Apps GA 与 Grok Bot 原生内置 Tailscale 插件，**直接走私有 Tailnet（`*.ts.net`）访问本机 HTTPS MCP，无需公网 Tailscale Funnel**；配合 Tailscale ACL（`custom:grokbot == true` 仅放行目标端口）+ Bearer Token/OAuth 鉴权。
  - **协议兼容细节**：远程 HTTP 端点采用**无状态单请求 JSON-RPC 响应**，规避 Grok Bot 远程客户端不复用 `Mcp-Session-Id` 与 GET SSE 挂起的实测问题。
  - **待补**：上述 Grok Bot / Tailscale 产品行为需补充一手来源链接；远程访问的攻击面大于仅监听回环的桥接，实施前须单独写威胁模型，并明确云端 Agent 可访问的挂载范围、默认排除项与访问日志策略。
- **分级信任与 Rubric 防护**：
  - 主动收藏直通入库（零 HITL）；认知类产出由 Agent 后台异步写 `auto` 态 + 人类消费时顺手点 `✓/✕`；高危覆盖/批量修改强制 `propose_changes → confirm → undo`；
  - 确定性校验（文件头/尺寸/Schema）下沉纯 Go；LLM 审核全异步且缓存键绑定 `(asset_hash, rubric_version, model_id)`；每个分区负样本严格控制在 **3–5 条正交边界样本**防过拟合误杀。
- **认知蒸馏的模型来源与隐私默认**：PRD 技术约束「零外部大模型权重下载」仅为 v0.1 阶段的范围声明，不适用于 v0.4+；v0.4 认知型蒸馏允许内置小型 Agent、引入本地小模型或接入云端 API。默认优先本地模型处理日记/反思等强隐私内容，云端 API 仅作用户显式开启的可选项，不默认启用。
- **蒸馏执行位置**：蒸馏与整理由产品内部（内置本地模型 / 显式开启的远端 API）完成，产物按 5.1「真相源分层」落为主库内 Markdown 文件；外置 Agent 经 MCP 读取原始资产与蒸馏产物，首版不经 MCP 写入。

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
  - 线性里程碑切片（`v1 → v2 → v3` 横向视觉胶片条 + 一句话进化注记）；快照目录建在**每个挂载根所在的同一 APFS 卷**（探测 `VOL_CAP_INT_CLONE`），exFAT/NAS 显式降级；对 Safe-Save 大文件设配额与保留上限；在 `FSEvents` 2–5 秒静默窗口后触发快照并加 Time Machine 排除属性；原生 Git 仓直接只读复用提交历史。
  - 淘汰完全由用户决定，分三档：**标本归档（`archived`/`superseded`）**、**移出索引（Unindex，原文件不动）**、**系统废纸篓（Trash + 撤回）**，配合安静的「沉睡资产」可选视图。
- **`dsh-UIform` 定制降维落地**：
  - Backlog 阶段（见 6.2）采用**声明式数据驱动 Slot 配置（JSON/TOML）+ L1 动态 `tokens.go` 资产反哺主题/字体**，不造第三方代码插件 UI 引擎；实施前直接读取本地 `dsh-UIform` 原文档并将规范内联至本仓 `docs/`。

### 5.5 保持内核稳定的四道架构防火墙
1. **微内核职责锁死**：`internal/core` 永远只管挂载对账、元数据与 FTS5 索引、血缘与切片记录、安全文件操作、事务备份。
2. **重型解析全子进程隔离**：保持 `CGO_ENABLED=0`，OCR/缩略图/外部解码走超时可控子进程；所有自研 `purego` 回调按签名单例分配防表耗尽。
3. **单一主线程写入收敛口**：UI、刘海、外部目录、`ui.WebView`、MCP 的 SQLite 写入全部归口统一写入管线与单事务模型，提交只在主线程；按 005 草稿，复制、写盘、fsync、哈希等文件 I/O 在后台可取消协程完成，再回主线程提交。
4. **UI 配置与资产库彻底隔离**：Slot 布局、主题 Token、WebView 状态独立存储，清空 UI 配置不影响底层资产库分毫。

## 六、渐进式披露 UX 与止损线驱动路线图（v0.1 → Backlog）

### 6.1 渐进式披露（零配置首日体验）
- **Day 1**：首次启动只选 1 个文件夹，默认隐藏多挂载、Rubric、切片与 Slot 定制；按草案启发式规则（设计未验证，见 `docs/specs/backlog-archetype-classifier.md`）初步归类三大原型，允许误判，检查器随时手动纠偏；开箱即用极速搜图搜字不依赖分类准确度。
- **Day 7**：添加第 2 个挂载目录时浮现 Mount 切换器；资产被 MCP 命中或翻阅时轻柔浮现 `✓/✕` 校验微按钮；同一资产出现多版本时折叠显示进化切片。
- **Day 30**：按需开启高级配置、自定义 Rubric 负样本、声明式 Slot 编排与多 Agent 权限隔离。

### 6.2 分期路线图与明确止损线（Kill-Criteria）

> **2026-12-01 调整**：按 3.2 新主轴，蒸馏从原 v0.4 实验性 Backlog 提前为核心阶段；只读 MCP 工作量最小，排在蒸馏之前，用来验证外置 Agent 是否真的会调用；多挂载主要扩大收集面，排在蒸馏之后；远程 MCP 排在本地 MCP 稳定之后。原 v0.2a/v0.2b 的验收标准与止损线原样保留在对应新阶段中。

```mermaid
flowchart LR
    A["v0.1 真机验收"] --> B["v0.2 浏览器扩展 X 联调"]
    B --> P["工程前置：005 + core 拆包"]
    P --> C["v0.3 本地只读 MCP"]
    C --> D["v0.4 蒸馏 MVP"]
    D --> E["v0.5 多目录挂载"]
    E --> F["v0.6 体验增强"]
    E --> G["v0.7 远程 MCP"]
    F --> H["Backlog"]
    G --> H
```

| 阶段 | 核心交付 | 验收标准（Exit Criteria） | 明确止损线（Kill-Criteria） |
|---|---|---|---|
| **v0.1（当前收尾）** | 完成 S3（FTS5 中文秒搜）+ S4（Vision OCR 队列）+ S5（`QLThumbnailGenerator` 缩略图基础 + `stat` 对账与库离线只读） | 单库引擎零丢数据、`./scripts/verify.sh` 全绿、完成真机截图核查 | — |
| **v0.2（浏览器扩展，代码已合入）** | MV3 扩展 + 本地桥接服务 + X 书签被动同步（`docs/specs/004-browser-bridge-x-bookmark-sync.md`） | 秋老师在真实 Chrome 登录 X 完成联调：被动拦截、按图拆卡、限流暂停与右键收集 | — |
| **工程前置** | `docs/specs/005-ingest-off-main-thread.md`（文件 I/O 移出主线程，修复 B7/B8）+ `internal/core` 按领域拆包 | `verify.sh` 全绿；慢盘拖入大文件时界面不卡 | — |
| **v0.3（本地只读 MCP，原 v0.2b 本地部分）** | **本地 `stdio`/HTTP MCP Server 接 OpenBot/Claude Code**，首版只读（检索、取详情），进程模型与工具面见 5.3 | 你本人连续 14 天把它接入真实 Agent 工作流且确实被调用 | 若 2 周后 MCP 从未被真实调用、或调用后体验不稳定，**暂停 MCP 新协议扩展**，只保留能跑通的最小协议面 |
| **v0.4（蒸馏 MVP，由原 v0.4 Backlog 提前）** | 产品内本地模型 / 显式开启的远端 API 蒸馏可整理资产 → 主库 Markdown 产物（`source_ref` 1 对多血缘 + **四段式展签**）+ **Verify-on-Use 顺手 `✓/✕`** + MCP 可读取蒸馏产物；首版入队范围（用户显式触发，或采用 backlog 分类草案的白名单）在 spec 拍板 | 你本人连续 14 天内蒸馏产物被翻阅或被外置 Agent 经 MCP 调用，且 `✕ 误收` 比例可接受 | 若 2 周内产物几乎无人翻阅或调用，**暂停扩展新的蒸馏原型与自动入队**，只保留用户手动触发；不提前写通用 Schema/插件引擎 |
| **v0.5（多目录挂载，原 v0.2a）** | **多目录原地挂载**（主库 + 外部挂载，方案见 5.1） | 你本人连续 14 天每天在真实工作流中用它搜资料，多挂载无数据丢失 | 若上线 2 周后你仍习惯用 Spotlight/Finder 找文件，**立刻暂停挂载相关新功能**，回头打磨启动速度与检索排序 |
| **v0.6（体验增强模块，原 v0.3）** | **单进程 Tendedero 挂线刘海 UI + 零 TCC 截屏接管** + **受控 `ui.WebView`（1–2 池化实例，`Untrusted: true`）轻量 Web Pins 快照** | 彻底消灭桌面截屏垃圾；各模块支持独立开关，关闭不影响 Core | 若 `ui.WebView` 网页抓取/登录态维护成本失控，直接退回「URL + Readability Markdown 离线保存」；挂线特效调试超期则先保核心截屏入库与一键复制 |
| **v0.7（远程 MCP，原 v0.2b 远程部分）** | **私有 `Tailscale Serve` HTTPS 接 Grok Bot**（需先补来源与威胁模型，见 5.3） | 你本人连续 14 天在云端 Agent 工作流中确实调用 | 若 2 周后从未被真实调用、或调用后体验不稳定，**暂停远程传输扩展**，只保留本地 MCP |
| **Backlog（实验性，满 500+ 真实资产后启动）** | **DAG 血缘图谱视图** + **Bundle 原子包** + **APFS 同卷进化胶片条与三档主权淘汰** + **`dsh-UIform` 声明式 Slot 编排与 L1 主题反哺** | 由 500+ 真实高频资产的真实痛点驱动字段与视图演化，不靠臆测设计 | 真实数据不足 500 条前绝不提前写通用 Schema/插件引擎；某 Backlog 连续 30 天无实际痛点倒逼即移出路线图 |

- **止损线的度量**：「连续 14 天使用 / 被调用」需在对应阶段 spec 中给出本地记录手段（如本地搜索次数、MCP 调用次数、蒸馏产物翻阅次数，只存主库内、不上传），避免止损判断只凭感觉。

## 七、剩余未完全闭环的核验记录（Unresolved）

- **SOOTY `1.6.1 → 1.7.0` 增量差异**：官网首页已标 `1.7.0` 下载，但各语言公开 Changelog 页面目前仅更至 `1.6.1`（2026-11-12），1.7.0 增量细节待官方补登日志后核对。
- **`Treyang/dsh-UIform` 源码细节**：因私有仓库 GitHub MCP 未返回单文件正文，本文对其 Slot 模型的引用基于提交记录；Backlog 阶段正式动工前需直接核对本机原文档。
- **`CopilotKit/OpenBot` 的 `mcp-by-url.md` 与 `iordv/Droppy` 主仓**：抓取受限未直读原页，不构成当前 MCP 架构决策阻断。
- **三大原型自动推断启发规则**：三方评审融合草案（待真实资产验证，非已拍板规格）已原样迁至 `docs/specs/backlog-archetype-classifier.md`；v0.4 蒸馏 MVP 若采用自动白名单入队，须先在该草案基础上写实施 spec。
