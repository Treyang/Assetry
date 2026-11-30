# assetry · 产品愿景、市场研判与长期架构蓝图（v2 · 深度核验与红蓝对抗校准版）

- **文档状态**：经过 7 路并行深度检索、一手源码核验与红蓝对抗评审校准后的长期产品与架构蓝图（2026-11-30 定稿）
- **关联文档**：`docs/prd.md`（v0.1 范围）、`docs/architecture.md`（v0.1 唯一技术契约）、`docs/progress.md`（实时研发进度）、`docs/references/refto-spec.md`（Refto 逆向参照）
- **范围纪律**：本文档为 `assetry` v0.2+ 的长期演进蓝图与止损规范，**不替代、不打断当前 `feat/s3-s4-search-ocr` 分支的 v0.1 实施契约**。

## 一、当前工作区工程基线（v0.1 现状）

- **技术栈**：Go `1.27.4`（`CGO_ENABLED=0` 纯 Go）+ `github.com/egoist/mygo v0.10.0`（Metal GPU 原生界面 + `mygo/plugins/sqlite` + 内置 `ui.WebView`）+ `github.com/ebitengine/purego v0.11.1`；端侧 OCR Helper 为独立 Swift 6 包（`ocr-helper/`），调用 macOS 原生 Apple `Vision`（`VNRecognizeTextRequest`，零模型下载）。本机使用 Homebrew Go 与 Apple Swift CommandLineTools（无完整 `Xcode.app`）。
- **验证体系**：`./scripts/verify.sh` 7 步全量检查（`gofmt`、`CGO_ENABLED=0 go build`、`internal/core` 单测、`assetry --check`、Swift 构建/单测/健康检查、正式产物不含 `--trash-selftest` 守卫）。
- **v0.1 进度（约 85%）**：S0 决策、S1 SQLite 持久化/WAL/每日原子备份/去示例、S2 同卷 `clonefile` + `in_place` 原地索引 + 废纸篓删除与原样撤回（含 3 轮返修与 M1–M3 人工终验）、S3（FTS5 中文字符级搜索，10k 两字基准 ~0.33ms）、S4（Apple Vision OCR 异步队列 + Swift Helper JSON 协议）、S5（三层缩略图基础 + `stat` 对账）代码均已合入 `main`，当前处于真机验收阶段；v0.2 浏览器扩展本地桥接代码已落地（待真实 Chrome 登录 X 联调）。
- **既有工程底线**：状态与 SQLite 写入仅限主线程；库数据严禁写入 `~/Library/Application Support`；严禁修改已落盘的历史迁移脚本。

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

> **`assetry` 是 AI 时代的个人本地多挂载资产总线与上下文工作台（Local-First Personal Asset & Agent Context Hub）**——底层以「文件系统为唯一真相源 + SQLite 可重建派生索引」保障绝对数据主权，对外通过统一 MCP 协议直连 OpenBot / Claude Code 与私有 Tailnet 下的 Grok Bot，对内以 Tendedero 式顶边挂线捕获、三大可复用原型与渐进式个性空间，服务个人长期的资产复用与 Recall。

## 四、核心产品哲学与六条设计公理

1. **双面接口（Agent-First 底座 + Human-First 界面）**：软件成为 Personal Agent 可直接调用的外置记忆库，同时为人类保留「仓鼠收集安全感、直观可视化与高掌控感」。
2. **唯一核心定义 = 「可复用」**：审美、质量等标尺会随时代与个人成长演化，唯独「可复用」不变；资产支持线性进化切片，淘汰权 **100% 归属用户**。
3. **工具降门槛，消费时顺手检验（Verify-on-Use）**：彻底避免前置审批队列与强迫打卡仪式；Agent 后台异步写入 `auto` 态，人类仅在真正翻阅或被 Bot 召回使用时顺手点 `✓ 有效 / ✕ 误收`（**热路径零 LLM 延迟**）。
4. **文件系统是唯一真相源 + 逻辑血缘解耦**：多目录原地挂载（零复制），跨目录的 1 对多蒸馏通过逻辑引用（`source_ref`）建图，不强制统一物理目录树。
5. **渐进式披露（Day 1 零配置 → Day 30 全火力）**：避免一上来抛出十几套概念制造“强迫症宫殿”；首日单文件夹自动推断原型，高级能力随使用信号自然解锁。
6. **微内核稳态优先**：任何新功能必须通过止损线（Kill-Criteria）与进程/模块隔离审视，绝不因外围扩张拖垮内核稳定性。

## 五、核心架构与关键技术方案（经硬核审计修正）

### 5.1 存储模型、三大原型与渐进式数据演进
- **物理存储（Multi-Mount）**：以 `(mount_id, rel_path)` 索引用户挂载的任意本地文件夹，SQLite 仅作可随时重建的派生索引。挂载区可按需声明角色（`source` 原始流/原料区 vs `vault` 可复用沉淀区），默认全自动推断，**Day 1 不要求手写 YAML 配置**。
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

- **传输层 1 · 本地 `stdio` + `127.0.0.1` Streamable HTTP**（v0.2 优先）：
  - 直接服务 **Claude Code、Cursor、Codex、Grok Build** 以及两类开源 Personal Agent——**[regnull/openbot](https://github.com/regnull/openbot)**（原生 `stdio` + Streamable HTTP）与 **[CopilotKit/OpenBot](https://github.com/CopilotKit/OpenBot)**（Streamable HTTP + `OPENBOT_ALLOW_LOOPBACK_MCP=1`）。
- **传输层 2 · 私有 `Tailscale Serve` HTTPS MCP 网关**（服务云端 **Grok Bot**）：
  - 依托 Tailscale OAuth Apps GA 与 Grok Bot 原生内置 Tailscale 插件，**直接走私有 Tailnet（`*.ts.net`）访问本机 HTTPS MCP，无需公网 Tailscale Funnel**；配合 Tailscale ACL（`custom:grokbot == true` 仅放行目标端口）+ Bearer Token/OAuth 鉴权。
  - **协议兼容细节**：远程 HTTP 端点采用**无状态单请求 JSON-RPC 响应**，规避 Grok Bot 远程客户端不复用 `Mcp-Session-Id` 与 GET SSE 挂起的实测问题。
- **分级信任与 Rubric 防护**：
  - 主动收藏直通入库（零 HITL）；认知类产出由 Agent 后台异步写 `auto` 态 + 人类消费时顺手点 `✓/✕`；高危覆盖/批量修改强制 `propose_changes → confirm → undo`；
  - 确定性校验（文件头/尺寸/Schema）下沉纯 Go；LLM 审核全异步且缓存键绑定 `(asset_hash, rubric_version, model_id)`；每个分区负样本严格控制在 **3–5 条正交边界样本**防过拟合误杀。
- **认知蒸馏的模型来源与隐私默认**：PRD 技术约束「零外部大模型权重下载」仅为 v0.1 阶段的范围声明，不适用于 v0.4+；v0.4 认知型蒸馏允许内置小型 Agent、引入本地小模型或接入云端 API。默认优先本地模型处理日记/反思等强隐私内容，云端 API 仅作用户显式开启的可选项，不默认启用。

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
  - v0.4 采用**声明式数据驱动 Slot 配置（JSON/TOML）+ L1 动态 `tokens.go` 资产反哺主题/字体**，不造第三方代码插件 UI 引擎；实施前直接读取本地 `dsh-UIform` 原文档并将规范内联至本仓 `docs/`。

### 5.5 保持内核稳定的四道架构防火墙
1. **微内核职责锁死**：`internal/core` 永远只管挂载对账、元数据与 FTS5 索引、血缘与切片记录、安全文件操作、事务备份。
2. **重型解析全子进程隔离**：保持 `CGO_ENABLED=0`，OCR/缩略图/外部解码走超时可控子进程；所有自研 `purego` 回调按签名单例分配防表耗尽。
3. **单一主线程写入收敛口**：UI、刘海、外部目录、`ui.WebView`、MCP 全部归口统一写入管线与单事务模型。
4. **UI 配置与资产库彻底隔离**：Slot 布局、主题 Token、WebView 状态独立存储，清空 UI 配置不影响底层资产库分毫。

## 六、渐进式披露 UX 与止损线驱动路线图（v0.1 → v0.4）

### 6.1 渐进式披露（零配置首日体验）
- **Day 1**：首次启动只选 1 个文件夹，默认隐藏多挂载、Rubric、切片与 Slot 定制；按草案启发式规则（设计未验证，见第七节）初步归类三大原型，允许误判，检查器随时手动纠偏；开箱即用极速搜图搜字不依赖分类准确度。
- **Day 7**：添加第 2 个挂载目录时浮现 Mount 切换器；资产被 MCP 命中或翻阅时轻柔浮现 `✓/✕` 校验微按钮；同一资产出现多版本时折叠显示进化切片。
- **Day 30**：按需开启高级配置、自定义 Rubric 负样本、声明式 Slot 编排与多 Agent 权限隔离。

### 6.2 分期路线图与明确止损线（Kill-Criteria）

| 阶段 | 核心交付 | 验收标准（Exit Criteria） | 明确止损线（Kill-Criteria） |
|---|---|---|---|
| **v0.1（当前收尾）** | 完成 S3（FTS5 中文秒搜）+ S4（Vision OCR 队列）+ S5（三层缩略图基础 + `stat` 对账与库离线只读） | 单库引擎零丢数据、`./scripts/verify.sh` 全绿、完成真机截图核查 | — |
| **v0.2a（多目录挂载）** | **多目录原地挂载（Filesystem = 真相源）** | 你本人连续 14 天每天在真实工作流中用它搜资料，多挂载无数据丢失 | 若上线 2 周后你仍习惯用 Spotlight/Finder 找文件，**立刻暂停挂载相关新功能**，回头打磨启动速度与检索排序 |
| **v0.2b（MCP Server）** | **统一 MCP Server（本地 `stdio`/HTTP 接 OpenBot/Claude Code + 私有 `Tailscale Serve` HTTPS 接 Grok Bot）** | 你本人连续 14 天把它接入真实 Agent 工作流且确实被调用 | 若 2 周后 MCP 从未被真实调用、或调用后体验不稳定，**暂停 MCP 新协议扩展**，只保留能跑通的最小协议面 |
| **v0.3（体验增强模块）** | **单进程 Tendedero 挂线刘海 UI + 零 TCC 截屏接管** + **Verify-on-Use 顺手 `✓/✕`** + **受控 `ui.WebView`（1–2 池化实例，`Untrusted: true`）轻量 Web Pins 快照** | 彻底消灭桌面截屏垃圾；各模块支持独立开关，关闭不影响 Core | 若 `ui.WebView` 网页抓取/登录态维护成本失控，直接退回「URL + Readability Markdown 离线保存」；挂线特效调试超期则先保核心截屏入库与一键复制 |
| **v0.4（实验性 Backlog，满 500+ 真实资产后启动）** | **四段式展签与 DAG 1 对多血缘** + **Bundle 原子包** + **APFS 同卷进化胶片条与三档主权淘汰** + **`dsh-UIform` 声明式 Slot 编排与 L1 主题反哺** | 由 500+ 真实高频资产的真实痛点驱动字段与视图演化，不靠臆测设计 | 真实数据不足 500 条前绝不提前写通用 Schema/插件引擎；某 Backlog 连续 30 天无实际痛点倒逼即移出路线图 |

## 七、剩余未完全闭环的核验记录（Unresolved）

- **SOOTY `1.6.1 → 1.7.0` 增量差异**：官网首页已标 `1.7.0` 下载，但各语言公开 Changelog 页面目前仅更至 `1.6.1`（2026-11-12），1.7.0 增量细节待官方补登日志后核对。
- **`Treyang/dsh-UIform` 源码细节**：因私有仓库 GitHub MCP 未返回单文件正文，本文对其 Slot 模型的引用基于提交记录；v0.4 正式动工前需直接核对本机原文档。
- **`CopilotKit/OpenBot` 的 `mcp-by-url.md` 与 `iordv/Droppy` 主仓**：抓取受限未直读原页，不构成当前 v0.2 架构决策阻断。
- **三大原型自动推断启发规则（三方评审融合草案，待真实资产验证，非已拍板规格）**：

  **总体机制**：以 Opus 的**顺序规则表**为骨架，吸收 Neon 的 **L0 硬约束、OCR 回流重算与双重蒸馏保护**；删除加权打分层，不做难以解释、需要调权的分数仲裁。分类器设计为纯函数 `classify(条目信息, OCR 文本) → (archetype, reason_code)`，检查器展示稳定原因码及对应中文解释（如「用户手动指定」「命中代码特征」「带来源的摘录」），`reason_code` 随分类计算产生，首版不新增持久化字段。

  **L0 硬约束 + L1 顺序规则表**（自上而下，第一条命中即生效）：

  | 层级 / 顺序 | 判定条件 | 分类结果 | 原因码示例 |
  |---|---|---|---|
  | L0-1 | 用户已手动分类 | 用户选择的原型，锁定并跳过后续所有自动重算 | `user_override` |
  | L0-2 | 压缩包、大 PDF、长音视频、未拆解混合目录 | Source | `source_container` |
  | L1-1 | `kind=code`，或命中工程/制品扩展名（如 `css/fig/glb`） | Artifact | `artifact_file_kind` |
  | L1-2 | 文本含代码块或 Prompt 模板标记（如 `{{var}}`） | Artifact | `artifact_structured_text` |
  | L1-3 | 应用内主动撰写的文本，且 `url` / `source_path` 均为空 | Cognitive | `cognitive_authored_note` |
  | L1-4 | 带 `url` / `source_path` 等来源的文本，按摘录处理 | Source，不进入自动蒸馏 | `source_excerpt` |
  | L1-5 | 图片 OCR 为 `pending/processing/no_text`，或 OCR 已完成但文字很少 | Sensory | `sensory_image_default` |
  | L1-6 | 来自设计类站点的链接 | Sensory | `sensory_design_source` |
  | L1-7 | 其余情况保守兜底 | 图片归 Sensory，其他归 Source | `fallback_image` / `fallback_source` |

  「大 PDF」「长音视频」「文字很少」及设计站点域名表的阈值均为待验证参数，不在真实资产测试前假装已经定型。首版不引入「同目录聚簇即 Bundle」规则；Bundle 聚合仍属后续独立能力，避免把混放目录误判为制品包。

  **最小数据变更**：首版仅通过**新迁移脚本**为 `items` 增加 `archetype`（`sensory/artifact/cognitive/source`）与 `archetype_source`（`auto/user`）两列，严禁修改已落盘的历史迁移。`archetype_source=user` 即表示用户锁定；图片是否暂定由 `ocr_status ∈ {pending, processing}` 推导，不另存 `auto_provisional/auto_final`。`ocr_text_len` 由现有 OCR 文本计算；`bundle_id`、`image_meta`、`classification_feedback` 表及 `classification_dirty` 均不进入首版。

  **用户纠偏必须跨索引重建保留**：手动改类后，除更新 SQLite 派生状态外，还要把用户选择写回库内 `.assetry/overrides.json`；重建索引时重新应用覆盖记录，再恢复为 `archetype_source=user`，不能让重建索引抹掉用户决定。覆盖文件位于用户资产库内，不写入 `~/Library/Application Support`；其稳定身份键、原子写入与损坏恢复细节须在实施 Spec 中补齐。

  **重算时序与规则版本**：入库时立即按顺序规则表定类，图片 OCR 未完成时先保守落入 Sensory；OCR 回流后仅重算 `archetype_source=auto` 的条目，用户锁定项永远跳过。当前规则版本写入现有 `meta` 表；版本升级后对全部自动分类条目重算，用户覆盖不变。首版纠偏只锁定当前条目，不做「一次纠偏即学习」「累计 ≥3 次加权」或时间衰减；后续如需批量纠偏，只提供用户显式触发的「同类都改」，不做隐式学习。

  **认知型与蒸馏红线**：自动规则必须区分「自写」与「摘录」，只有自写文本才自动进入 Cognitive；摘录默认落 Source，用户仍可显式改类。蒸馏采用**白名单入队 + Worker 执行前二次复核**：队列仅消费 `archetype=cognitive` 且已非暂定的条目；Worker 执行前重新读取类目与锁定状态，若已改为 Sensory/Source/Artifact 或又回到暂定态，立即取消并丢弃本次蒸馏结果。任何自动重算、备注编辑或 OCR 回流都不能绕过这两道检查；云端处理仍遵守 5.3 节的显式开启与强隐私默认本地原则。

  **延后与止损**：小鱼的 S6「大体积长期未碰」仅保留为 v0.3+ 候选信号，届时再评估 `last_opened_at`，首版不为它新增字段。首版也不实现打分权重、反馈表、时间衰减、自动跨条目纠偏和 Bundle 专用字段。

  **已知局限**：带大量文字的文章截图默认归 Sensory，以较低误判代价守住「图片不自动进入蒸馏」红线；代码与反思混排的 Markdown 难以靠静态规则稳定区分；同一图片作为配色参考、生成成品或复盘证据的用途无法从内容推断，仍须检查器手动纠偏。整套规则与阈值必须用真实资产库验证后再转为实施规格，搜索能力不得依赖分类准确率。
