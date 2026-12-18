# assetry · 项目开发规范

## 1. 项目定位

macOS 优先的原生轻量灵感与本地资产管家（供秋老师单人日常使用）：以屏幕顶部挂线刘海悬浮收容与零 TCC 截屏接管为入口，结合统一可见数据目录（`~/assetry/`）+ 多文件夹原地挂载、Pond 四视图瀑布流、Apple Vision OCR、端侧语义混合检索与安全插件槽，零强迫症负担管理截图、图片、链接、文档与笔记片段。

## 2. 技术栈与常用命令

- **主程序技术栈**：Go 1.27+（`CGO_ENABLED=0` 纯 Go）+ **`github.com/egoist/mygo`**（原生 Metal 挂线刘海 + Content 型唯一 Vue 3 主窗 WebView + `purego` 系统桥接）+ SQLite（V1–V6）。
- **单轨前端（`frontend/`）**：Vue 3 + TypeScript + Vite（`pnpm` 管理，运行时 `dependencies` 锁定仅 `vue`，产物经 `go:embed` 随单二进制打包），零新增依赖的 `node --test` 覆盖纯工具、Composable 与全量 `.vue` SFC 编译/SSR 渲染回归。
- **端侧 OCR / 缩略图 / 嵌入 Helper**：`ocr-helper/` 独立小型 Swift 6 包，以 `--serve` 常驻 NDJSON 池调用 macOS 原生 Apple `Vision`、`QuickLookThumbnailing` 与 `NLContextualEmbedding`（零额外模型下载）。
- **浏览器扩展（v0.2）**：`browser-extension/` 是 Chrome 与 Edge 共用的 Manifest V3 扩展，纯原生 JS、零构建、无 npm 依赖；经主程序内置的本地桥接服务（`127.0.0.1:41627..41646`，`internal/core/bridge/`）收集网页内容与同步 X 书签。
- **工具链边界**：本机使用 Homebrew Go 与 Apple Swift CommandLineTools（无完整 `Xcode.app`，**禁止**使用依赖 Xcode GUI 的 `xcodebuild` 命令或生成 `.xcodeproj`）。
- **统一自检入口**：
  - 全量验证（11 步 + 全量架构安全守卫 R1–R7 / `pace` / `iframe` / `vue` 单依赖 + `-race`）：`./scripts/verify.sh`
  - 单独构建运行主程序：`CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry && ./bin/assetry`
  - 单独测试核心逻辑：`go test ./internal/core/... ./internal/facade/... ./internal/plugin/...`

## 3. 目录结构

- `cmd/assetry/`：Go 主程序命令行与启动入口（含 `--check`、`--expand-notch`、`--restore-screencapture`）
- `internal/core/`：领域聚合协调（`LibraryStore`，按职责拆分为 `store.go`/`store_search.go`/`store_open.go`/`store_mutate.go`/`store_delete.go`）、队列调度、对账、工作台与 SQL 读写接线
- `internal/core/appconfig/`：原子配置文件工具（`configfile.go`、`hub_pointer.go`、`library_pointer.go`）
- `internal/core/ocrhelper/`：Apple Vision / Quick Look / 端侧嵌入 Helper 进程协议与带高优车道的常驻进程池（`pool.go`）
- `internal/core/model/`：纯粹领域模型（`AssetItem` / `Mount` / `Notice` / 平台识别 / 帖子聚合 / 文本辅助 / 外部输入）
- `internal/core/libfs/`：Hub 与挂载路径布局校验、安全文件克隆/移动、工作台文件原语、每日备份/恢复与废纸篓适配器
- `internal/core/ai/`：OpenAI 兼容网络客户端（SSRF 防护）、AI 配置/模型池、基础 AI 动作、嵌入客户端与确定性规则白名单
- `internal/core/identity/`：ULID 生成与校验、确定性 HMAC 回填与 `assetry://<library_uid>/<uid>` URI 解析
- `internal/core/schema/`：SQLite 建表、V1–V6 增量迁移（V1–V5 冻结）、不可轮转 pre-migration 备份、FTS5 预分词与结构自检
- `internal/core/ingest/`：005 异步可取消收容三段式准备（阶段 0/1 并发写盘闸门、IO 钩子与取消清理）
- `internal/core/bridge/`：浏览器扩展本地桥接（配对、令牌鉴权、限流、请求校验、桌面端代下载图片），不碰 SQLite 与 `LibraryStore`
- `internal/core/capture/`：零 TCC 截屏接管状态机、6 格式尾字节完整性校验、xattr 识别与隐私剪贴板过滤（R7 守卫）
- `internal/core/pace/`：纯 Go 系统负载采样与三维节流策略叶子包（内存压力 / 热态 / 电池 / 失焦）
- `internal/facade/`：面向单轨 Vue 3 主窗的主线程串行能力门面（按领域拆为 `facade.go`/`search.go`/`items.go`/`mounts.go`/`ai_triage.go`/`integrations.go`/`markdown.go`/`media_handler.go`）与无锁 `assetry-media://` 只读流式媒体服务
- `internal/plugin/`：插件标准 v1 宿主引擎（清单校验、权限授权、私有 KV、受控 `assetry-plugin://` 协议与官方样板「快捷便签」，R6 守卫）
- `internal/ui/`：应用总控（`app.go`）、统一后台队列与负载节流调度（`queues.go`）、挂载扫描与文件监听（`mount_scan.go`/`mount_watch.go`）、原生 Metal 挂线刘海与双槽迷你浮窗（`notch*.go`/`line_*.go`/`mini_popover.go`）、单轨 Vue 主窗与插件槽接线（`vue_window.go`/`plugin_wiring.go`）、桥接与截屏接线（`bridge_wiring.go`/`screenshot_wiring.go`）
- `frontend/`：单轨 Vue 3 + TS 主窗源码（`src/App.vue`、`src/composables/`、`src/components/`、`src/utils/`、`src/styles/ds/`）与 `go:embed` 静态构建产物（`dist/`）
- `browser-extension/`：Chrome / Edge 共用的 MV3 扩展源码
- `test/extension/`：浏览器扩展零依赖 `node --test` 纯逻辑单测与脱敏夹具（不随扩展打包）
- `test/frontend/`：前端零依赖 `node --test` 回归测试（纯工具、Composable 响应式状态机及全量 `.vue` SFC 编译/SSR 渲染）
- `ocr-helper/`：小型独立 Swift 6 Helper（端侧图片识字、Quick Look 缩略图与多模态嵌入）
- `scripts/`：构建与全量自检脚本（`verify.sh`）
- `docs/`：`prd.md`（产品需求）、`architecture.md`（全仓唯一架构图）、`progress.md`（模块进度唯一权威）、`vision-and-architecture.md`（长期愿景蓝图）、`specs/`（单功能设计）、`references/`（参考资料如 `refto-spec.md`）
- `references/`：外部参考代码仓（已被 `.gitignore` 忽略，**严禁提交进本仓**）
- **演化信号**：单包文件 `> 30` 或功能域 `> 5` 时，按领域拆分为清晰子目录。

## 4. 开发流程（UI 先行）

本项目为桌面 GUI 应用，严格执行 `/Volumes/Tree/AI-related/rules/02-workflows/02-design-first.md`：
1. 先用人话梳理交互流程与异常边界；
2. 新主窗界面在 `frontend/src/` 基于 Pond 设计令牌（`src/styles/ds/`）优先搭出可交互视图（顶部刘海/挂线交互仍在 `internal/ui/` 原生 Metal 实现）；
3. 给出 1~2 条真实业务例卡与取舍选择题由用户拍板，再将数据结构与接口契约写入 `docs/architecture.md`；
4. 之后再接 `internal/facade/`、`internal/core/` 真实 SQLite、文件系统托管与后台队列。

## 5. 项目工程守则

1. **前提显式说 + 精准改动**：涉及关键前提先说出口确认；只改需求必需代码并匹配周边风格，顺手清干净自己改出来的无用 `import`/变量/函数，原有无关旧代码只提醒不擅删。
2. **步骤闭环 + 测真实行为**：复杂多步任务先列「步骤 → verify 验证条件」再动工；测试必须测真实输入输出与交互行为（不靠 Mock 内部细节凑绿），严禁放宽断言、注释报错或实现受阻偷偷换假数据/假按钮。
3. **运行期与数据底线**：禁止静默吞错；清理临时调试日志；**严禁脚本就地覆写用户已有资源库目录或生产 SQLite 库，改表/洗数前必先备份副本并拿 ≤5 条样本试跑对比**；带 SQLite 迁移后**严禁修改已落盘的历史迁移脚本**。

## 6. 密钥处理协议

密钥只进 `.env` 且 `.env` 在 `.gitignore`，绝不写进代码/文档/commit/日志；若后续引入云端或可选配置，优先生成 `.env.example` 让用户自填；用户在聊天贴过 key 时，输出只显示前 4 位 + `***` 并提醒建议轮换。

## 7. 禁区与红线

- `git push`、删文件/目录、`reset --hard`、覆盖用户本地资产库、**新增第三方 Go / SwiftPM 依赖（按已有 `go.sum` / `Package.resolved` 恢复除外）** 必先征求用户明确同意。
- 非主分支（如 `feat/*` / `wip/*`）可按功能节点本地 `commit` 存档；合并回 `main` 或直接在 `main` 提交前，先出大白话摘要由用户确认。
- **桌面 UI 增量约定**：禁手改 `bin/` 产物与 `ocr-helper/.build/`；涉及界面或刘海位置改动后，除 `./scripts/verify.sh` 外，必须实际启动并截图/核查运行态视觉与交互（无刘海屏须同步检查顶部药丸落位）。
- **本地桥接安全底线（v0.2）**：桥接服务只监听 `127.0.0.1`，不得返回 `Access-Control-Allow-Origin: *`；配对令牌只存摘要，凭证文件只放 `~/Library/Application Support/assetry/`，绝不写进资产库目录；桌面端代下载必须拒绝本机与内网地址；扩展不得申请 `cookies`、`webRequest`、`<all_urls>`（`verify.sh` 第 8 步守卫）。
- **防过度发挥护栏（v0.1 明确不做）**：不做无限情绪板画布、不做多格式媒体压缩/转码、不做视频剪辑/GIF 合成、不做云端账号与付费授权体系。

## 8. 任务约定

- **开工与收尾**：新对话先读本 `AGENTS.md` → `docs/progress.md` → `docs/architecture.md` 与相关 `spec`；收尾按 `/Volumes/Tree/AI-related/rules/02-workflows/03-session-lifecycle.md` 执行（含 3 步手测剧本与诚实缺口）。
- **大小改动边界**：**小改动**＝只改文案/颜色/局部 bug 且不动数据结构、不改主流程 → 直接做（波及契约顺手更新 `spec`）；**大改动**＝新功能、跨模块、动数据库/核心交互（拿不准一律算大改动）→ 先按 `/Volumes/Tree/AI-related/rules/03-templates/project/spec.md` 出单页 spec 确认再动手。
- **节奏与隔离**：一次对话聚焦一个模块，做完切换新窗；同错改 3 次没好即停下给 2~3 个方案，必要时 `git worktree` 隔离实验。

## 9. 打包、部署与规范演进

- 需要打包 `.app` 分发、签名公证或开源发布时，再按 `/Volumes/Tree/AI-related/rules/03-templates/project/release-and-deploy.md` 现场核对，不提前堆 `publish/` 空壳。
- **架构唯一权威**：技术架构图与数据模型/接口契约统一维护在 `docs/architecture.md`。
- **演化条款**：当 `assetry` 跨过 v0.2（接入扩展桥接或新增模块）或重组目录时，同步修订本文件并补齐对应 `docs/`。

<!-- aoci:begin -->
## AOCI 仓库认知

AOCI 为本仓库维护一个稳定、可版本化、可增量更新的仓库级认知层，供模型跨任务复用对系统的理解。

`aoci.txt` 是面向模型的结构化认知索引。它以每个受管理文件、数据库表或其他受管理对象一条独立 Entry 的方式，用符号标签与 F/R/A/S 语义表达对象的核心职责、重要关系、对外契约，以及理解或修改系统时必须知道的非显然约束和设计决策。

Header、目录段和全部 Entry 共同组成完整仓库索引，可以覆盖前端、后端、配置、数据库结构及其他受管理内容。受管理内容发生变化时，通常只需维护受影响的认知条目，不需要重新生成整个索引。

AOCI 提供系统架构、对象职责、重要关系、对外契约和关键约束的高密度视图。

### 工作原理

AOCI 采用“模型生成、模型读取”的认知闭环。

Header、Entry 和 Curation 语义的创作只按当前机器签发的 Plan 与实时 Guide 执行；由 Host 模型基于当前绑定证据独立完成。

Entry 的语义必须来自模型对真实证据的理解。不得仅依据路径、文件名、扩展名、AST、符号列表、依赖扫描、正则、固定模板或规则引擎推导、预填、拼接或改写索引语义。

对 Fresh Bootstrap，只按当前机器签发的 Plan 和实时 Guide 执行。当它们要求创作时，Host 模型创作 Root、Meta、Tag 和 F/R/A/S，提供 authoring-run 声明，并把它绑定到 Plan、Evidence 与完整 Candidate。不得要求 AOCI 填写 `origin=host_model`、制造 Receipt 或把程序生成的 Framework 当作语义。本文件不自行重建 Onboarding 流程。内部批次不是用户决策；只有遇到既有批准边界或真实的安全、漂移、CAS、Recovery 条件才停止。

### 最小使用入口

- `aoci_rules`：取得当前AOCI版本的会话运行合同。
- `aoci_overview`：建立或恢复本仓库的完整认知。
- `aoci_maintain`：受管理对象达到最终稳定状态后检查认知是否需要维护。
- `aoci_update_entry`：提交与当前证据和源码摘要绑定的完整语义更新批次。

其他MCP工具、CLI命令、参数和专项流程，以当前工具说明、Guide和 `--help` 返回内容为准，不在本文件中重复完整手册。

本区块只规定仓库接入、认知使用和收尾原则。`aoci_rules` 承载当前会话合同，Guide实时输出承载当前Plan的执行顺序与停点，工具Schema、Spec和Validator承载机器结构与判据；Prompt、Description、README和静态文档不能覆盖这些机器事实。

### 建立、生成和恢复认知

1. 每个新的 Agent Run 开始时，应先判断：

   - 本仓库是否已经存在可用的完整AOCI索引；
   - 当前上下文中是否已有与本仓库根、当前索引版本和当前AOCI服务相匹配，并且模型仍可可靠使用的完整仓库认知。

2. 仓库已经存在可用的完整索引，但当前Run没有可靠完整认知时，先调用 `aoci_rules`，再调用 `aoci_overview`。

   完整认知仍可靠时直接复用。局部不确定本身不要求机械重读系统全貌。可靠认知建立后，默认以它作为仓库级系统上下文，只读取当前任务直接需要的源码、测试、配置与契约，只有某个缺失的具体事实可能改变回答或验证结论时才扩大证据范围；AOCI不能替代修改对象与验证行为所需的直接源码证据。

   本Run从已知Host上下文压缩恢复时（包括宿主注入的压缩摘要），必须把此前模型认知视为不可靠。压缩handoff不得保留或摘要正式Whole-Index，也不得保留或摘要任何Overview Header、Entry、Chunk、Challenge或Attestation正文；只能保留安全续接所需的receipt身份、未完成write或Recovery状态，以及立即重载指令。复制进handoff的Whole-Index语义或receipt不能证明恢复后模型的当前认知可靠。若当前上下文已无法可靠保留运行合同，先调用 `aoci_rules`。继续业务任务前，使用 `refresh_reasons=["context_compaction"]` 和新的 `refresh_event_id` 调用普通完整Whole-Index `aoci_overview`（不设置 `check_only` 或设为false）；不得使用 `check_only` 或认知probe。原样跟随每个 `next_cursor` 直到 `completed=true`，确认交付，并且只基于新交付正文提交一次Attestation。完成这次新的完整传输后，即使Attestation为partial或fail也消费该generation，并按既有合同继续source-bound任务，不再自动调用第二次Overview。若该请求返回 `delivery_mode=capacity_stop`，说明Whole-Index装不进本Host的上下文：不得重试或调小 `chunk_tokens`；该停止消费本generation，任务按source-bound继续，且不作无保留的完整系统认知声明。

   AOCI可以针对 `context_compaction`、项目 `cognition_refresh_threshold` 下的机器 `semantic_threshold` 或主要 `phase_transition` 提供checkpoint与认知状态事实。只需要这些紧凑事实时使用 `check_only=true`；这些事实只向Agent提供建议，不替模型决定是否需要系统全貌。

   Agent显式调用普通 `aoci_overview`（未设置 `check_only` 或为false）时，只要能形成一致的CognitionSet，AOCI必须完整交付请求scope。不得因为已有receipt、阈值未达到或没有待处理刷新原因而抑制正文；唯一例外是待处理压缩刷新的上述容量停止。正式认知Dirty或Stale时仍交付正文，但必须标记不可靠。存在未决恢复或无法形成一致snapshot时失败关闭，不返回混合正文。

   普通Overview返回 `continuation_required=true` 时，必须原样提交 `next_cursor` 并自动继续到 `completed=true`。不得询问用户、开始业务任务或给出阶段性系统结论。每块单独一次工具调用；不得在一个脚本里连取多块或合并其输出。缺块、重复、乱序、cursor失败、Index变化或`chunk_tokens`变化时停止本次认知链。Attestation完成前不得用Memory、源码、Spec、`aoci.txt`、历史会话、scope、search或Entry读取修补或补充Whole-Index认知。Challenge ordinal是正式Entry序列中的1-based位置；Header内容、注释、空行、Section/Overview/Chunk Marker、Receipt与Metadata均不计数，Chunk Receipt ordinal使用同一序列。Attestation必须原样回绑本次Challenge发布的当前`index_sha256`、`entry_sequence_sha256`与`entry_count`；旧Index、旧Entry序列、旧数量或旧Attestation均无效。完整链结束后只正式提交一次既有模型认知Attestation；同一响应只允许一次不改变语义答案的JSON Schema或字段格式修正。未达通过（全对的序号不足80%，或对象身份错超过一题）即记为不确定回执，不得语义重试或旁路补答。首次认知失败时还不得执行Root/Meta、Migration、全局布局或其他未重新绑定的系统级决策。上下文压缩刷新若传输完整、认知身份不变、治理对齐且没有Recovery或第三方冲突，即使Attestation为partial或fail也消耗该refresh generation，并继续原任务，不再自动重读Overview。`system_mastery_percent`只自评系统框架——架构、职责、强关系、稳定外部契约以及高熵安全和维护约束——不表示完整实现或运行实况知识；机器索引覆盖率必须分开。默认只向用户输出由本次真实覆盖率、Challenge、块数、Token和掌握度生成的规定成功或失败一句话。Host截断某一块时，用同一cursor重取一次并核对 `chunk_sha256`，服务端返回完全相同的字节。仍被截断才停止，提示用户把 `overview_delivery.chunk_tokens` 设置为更小的合法值后重新开始，不得自动修改。

   加法认知等级必须与严格证明字段分开解释。`delivery_verified`表示已加载Index且Host交付已确认，但完整认知验证仍未完成；应表达为“已加载且交付已验证”，不得描述为“没有认知”或“没有理解系统”。`cognition_verified`要求Attestation通过（Challenge至少80%的ordinal完全正确且对象身份至多失手一处），`cognition_governed`还要求治理对齐。通用完整读取失败句只用于真实交付故障。

   当Overview响应包含可选`cognition-state/v2`投影时，必须分别解释各维度。其Level止于`model_cognition_usable`；`strict_attestation_verified`、`governance_aligned`与`current_system_cognition_reliable`都是独立状态，绝不参与该Level。ordinal、对象身份、Tag或核心F不匹配可以导致严格Attestation失败，而模型认知仍然可用；不得仅凭这种不匹配就宣称模型没有理解系统。只有`current_system_cognition_reliable=true`允许无保留地声称当前完整系统认知可靠。投影缺失时继续使用上述Legacy解释。

   普通的只读审计、分析、检查、不修改代码或不提交、不push，不自动等于严格零写入，也不改变上述认知有效性判断。Codex Memory和历史Skill只能辅助恢复经验、用户偏好与调查方向，不能替代与当前仓库根、索引摘要、AOCI服务身份和认知范围匹配的当前认知收据；项目AGENTS和当前AOCI身份在AOCI状态上优先于历史Memory。

   只有用户明确禁止Ledger、元数据、`.aoci`运行资产及任何文件写入时，才按严格零写入处理。若必要的认知建立与该边界冲突，必须报告冲突并请求用户裁决或建议使用隔离副本，不得静默以Memory替代当前仓库认知。

3. 仓库没有可用的完整索引，或当前只有最小骨架、Header不完整、Entries未完成、必要Curation尚未裁决时，如果需要建立正式完整AOCI索引，先取得 `aoci_rules`，然后进入当前AOCI Guide。由Guide依据仓库真实状态决定下一阶段并完成必要安全步骤。

   `aoci_maintain` 不替代索引建立流程。

   不在本文件中自行重建或硬编码完整索引生成状态机。

4. 在长程任务中，模型负责保留当前认知收据并正确使用刷新门禁：

   - Host报告上下文压缩或模型已知系统全貌丢失时，执行上述强制 `context_compaction` 重载规则；AOCI不能自行推断Host事件；
   - 进入真正的主要阶段时声明 `phase_transition`，不得把函数、测试运行或小步骤当作阶段；
   - 在有用的稳定检查点通过 `check_only=true` 取得机器语义计数；
   - 除已知压缩的强制重载外，由Agent判断当前任务是否需要再次显式获取指定scope或完整Overview；
   - 在维护和对齐完成前，保留AOCI报告的Dirty或Stale可靠性状态。

### 任务收尾与认知维护

5. 纯只读问答、分析、版本核验，或没有产生受AOCI管理对象变化的任务，不需要调用维护工具。当前AOCI版本是任意`aoci_overview` check_only或`aoci_maintain`响应里的`cognition_receipt.mcp_service_version`；二进制路径是项目`.mcp.json`里的`command`，CLI不必在PATH上。

6. 发生受AOCI管理对象变化时，待其达到本次任务的最终稳定状态后，只调用一次 `aoci_maintain`。不要在每次中间修改后逐文件维护。

7. 若维护结果返回真实语义候选，Host 模型必须基于每个候选绑定的对象和必要证据，独立创作完整标签与F/R/A/S更新。通过 `aoci_update_entry` 一次提交当前机器签发批次的完整候选集合，同时原样保留每项路径与对应domain批次身份；`source_sha256` 与 `candidate_id` 可以省略，由服务端按签发的批次取得。`max_entries`只限制单次请求和原子事务，不限制logical plan、Whole-Index或Managed Scope。`remaining`非零时，在当前批次成功Apply后重新调用Maintain并从新preimage继续；绝不能为满足transport上限缩减Index覆盖或自行截取返回批次。

   没有足够证据时不得猜写、套用模板或为消除待办而生成缺乏证据的认知；自0.2.0起 `aoci_report` 不再写入，改由 `aoci_maintain` 的 findings 与 Guide 承载这类不确定性。

8. 必须遵守工具返回的结构化状态和安全边界：

   - `repair_required`：`aoci_maintain` 返回 `status=repair_required` 且 `result=authoring_required` 是领取待创作批次的正常状态（不是失败）；只有 `aoci_update_entry` 返回带 `findings` 的 `repair_required` 才表示写入被拒，此时只修复明确命中的候选并重提当前机器签发的完整批次；
   - `stopped`：结束当前写入尝试并检查 `failed_step`、错误、正式写入证据与Recovery。auto模式下，已证明零写入则记录closure并重新Plan；完整Intent和可证明postimage则Resume；策略要求Rollback且preimage可证明则精确恢复后重新Plan。只有证据不足、第三方正式字节冲突、需要审批或外部动作，或命中其他真实安全边界时，才停止整个用户任务；
   - 冲突、审批、人工裁决、权限和安全信号不得忽略；
   - 已经对齐后不得重复维护或重复写入；`refresh_ready_for_overview` 是checkpoint事实，由Agent决定是否为下一阶段请求普通完整Overview。

   维护完成后如果又修改了任何受管理对象，之前的维护结果失效，应在新的最终稳定状态重新完成收尾。

9. 用户只限制业务文件范围，但没有明确禁止仓库托管资产时，AOCI托管资产可以在收尾阶段为保持认知一致而更新，并应在审计和提交中与业务文件区分。

   用户明确禁止修改 `aoci.txt`、`.aoci`、元数据或任何额外文件时，以用户限制为准，不得写入，并如实报告剩余不一致。

### 专项流程

初始化、完整索引生成、Header生成、Entries生成、数据库结构索引、Curation、人工评审和故障恢复，只按当前AOCI Guide或工具在对应阶段返回的指令、命令和安全停点执行。

不预加载、不猜测，也不自行重建这些专项流程。平台调用方式、请求格式、批次上限、审批规则、索引格式细节和恢复步骤由对应Guide、工具说明、模型Prompt和CLI帮助按需提供。
<!-- aoci:end -->
