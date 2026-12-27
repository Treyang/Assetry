# assetry · 项目开发规范

## 1. 项目定位

macOS 优先的原生轻量灵感与本地资产管家（供秋老师单人日常使用）：以屏幕顶部悬浮挂线与零 TCC 截屏接管为收容入口，结合统一可见数据目录（`~/assetry/`）+ 多文件夹原地挂载、Pond 四视图瀑布流、Apple Vision OCR、端侧语义混合检索、自定义平台收藏夹与安全插件槽，零负担管理截图、图片、链接、文档与笔记片段。

## 2. 技术栈与常用命令

- **主程序**：Go 1.27+（`CGO_ENABLED=0` 纯 Go）+ `github.com/egoist/mygo`（原生 Metal 挂线 + Content 型唯一 Vue 3 主窗 WebView + `purego` 系统桥接）+ SQLite（V1–V6，V1–V5 冻结）。
- **单轨前端（`frontend/`）**：Vue 3 + TypeScript + Vite（`pnpm` 管理，生产 `dependencies` 锁定仅 `vue`，产物经 `go:embed` 打包）；零新增依赖 `node --test` 覆盖纯工具、Composable、全量 `.vue` 编译/SSR 及界面规范守卫。`frontend/src/api/client.ts` 禁引入非 `type` 相对路径运行时导入以保 `node --test` 直引兼容。
- **端侧 Helper（`ocr-helper/`）**：独立 Swift 6 包，以 `--serve` 常驻池调用 Apple `Vision`、`QuickLookThumbnailing` 与 `NLContextualEmbedding`（零模型下载；本机无 `Xcode.app`，严禁 `xcodebuild` 或生成 `.xcodeproj`）。
- **浏览器扩展（`browser-extension/`）**：Chrome / Edge 共用 MV3 纯原生 JS（零构建、无 npm 依赖），经本地桥接（`127.0.0.1:41627..41646`）收集网页、同步已启用收藏夹平台配置与被动捕获 X 书签。
- **统一自检与构建顺序**：
  - 全量验证（11 步 + R1–R7 / `pace` / `iframe` / `vue` 单依赖 / `go:embed` 产物一致性 + `-race`）：`./scripts/verify.sh`
  - **前端改动重编铁律**：`bin/assetry` 静态 `go:embed` `frontend/dist`，改前端后**必须先执行 `pnpm --dir frontend build` 再执行 `CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry`**，严禁交付嵌有旧 `dist` 的二进制。
  - 核心单测：`go test ./internal/core/... ./internal/facade/... ./internal/plugin/... ./internal/ui/...` 与 `node --test test/frontend/ test/extension/`

## 3. 目录与依赖边界

- `cmd/assetry/`：主程序入口（`--check`、`--expand-notch`、`--start-hidden`、`--restore-screencapture`）。
- `internal/core/`：`LibraryStore` 领域协调与 SQLite 读写，下辖单向依赖子包 `appconfig`、`ocrhelper`、`model`、`libfs`、`ai`、`identity`、`schema`、`ingest`、`bridge`（独立不碰 DB）、`capture`（R7 守卫）、`pace`（纯叶子包）。
- `internal/facade/`：面向 Vue 主窗的主线程串行能力门面（含书签文件/链接导入）与无锁 `assetry-media://` 只读流式媒体服务。
- `internal/plugin/`：插件标准 v1 宿主引擎、受控 `assetry-plugin://` 协议与内置插件（`quicknote` / `diary`，R6 守卫）。
- `internal/ui/`：应用总控、后台队列调度、挂载监听、原生 Metal 挂线与双槽迷你浮窗、Vue 主窗与 Untrusted 插件槽接线、偏好持久化（`preferences.json`）。
- `frontend/` · `browser-extension/` · `ocr-helper/` · `test/` · `scripts/` · `docs/`（`architecture.md` 唯一架构权威，`progress.md` 唯一进度交接单，`specs/` 单功能规格）；`references/` 已由 `.gitignore` 忽略，严禁提交。

## 4. 界面极简与交互规范（UI 先行）

严格执行 `/Volumes/Tree/AI-related/rules/02-workflows/02-design-first.md`（先理流程与异常边界 → 基于 `frontend/src/styles/ds/` Pond 令牌搭可交互视图 → 给 1~2 条真实例卡由用户拍板 → 写 `docs/architecture.md` → 接后端），并强制遵守以下界面铁律（均由 `test/frontend/` 守卫）：

1. **主次不重复标题与关闭叉号**：左侧次级抽屉或顶栏唯一开关已明确当前视图时，右侧主内容区（设置页、收藏夹流、扩展插件页等）与右侧详情检查器**严禁重复渲染同名顶部标题栏、顶部分割横线或 `×` 关闭/返回按钮**（用户直接点其他抽屉项或顶栏开关切换；仅独立模态 `<dialog>` 弹窗保留弹窗头与关闭钮）。
2. **唯一极简功能入口（零主次重复）**：同一功能全仓只留唯一最极简入口——新增与管理入口收口至对应分区/次级面板标题栏最右侧小号图标（禁在列表底部再摆单独一行「`+ 新建…`」或叠 `...` 重复菜单）；同步刷新仅留主栏左下角唯一入口；文件夹与标签（含「无标签」）统一归入「资产库」次级抽屉，平台管理与导出归入「收藏夹」次级抽屉标题栏右侧图标，主栏不拆重复分类 Tab；禁保留无实际过滤作用或仅跳转的伪筛选按钮。
3. **自适应铺满与防空洞重排**：设置页、收藏夹流与工作区内容默认 `width: 100%` 自适应铺满画布（禁写死窄 `max-width` 留大片空白）；拉伸窗口或点开右侧详情检查器收窄画布时，通过 `@container` / `ResizeObserver` 自动重排列数与表单栅格；卡片无真实图片/视频时不渲染空灰占位框，有正文或摘要必须回填展示，严守 4px 栅格与同心圆角（如 `24px = 16px + 8px`）。
4. **滚动边界防截断与侧栏图标共线**：一切滚动列表与虚拟画布须预留顶底安全内距（`padding-block` 或首行 `PAD_Y ≥ 16px`，紧凑列表用内缩 `outline-offset`），确保首尾卡片边框与选中焦点环绝不被上/下边界裁切；侧栏文件夹树不放左侧 `>` 折叠箭头（点击行即选目录并联动展开/收起子目录），同一层级所有行首图标严格共线竖向对齐。
5. **Kubai 利落线性图标与纯图标气泡**：界面与内置插件图标统一采用 `kubai-line` 利落风格（24×24、`outline`、`currentColor`、按尺寸 `≤16→1.5` / `17–22→2` / `≥23→2.25` 三档动态线宽、`plus` 用紧凑 `plus-small`、不同语义禁重样、`logo` 独立保留）；悬停动效热区覆盖「图标 + 所属按钮/行/标题宿主」并遵守减弱动态与 `data-motion-paused`；**所有无文字的纯图标按钮必须声明 `data-tooltip` 走顶层 `IconTooltipHost` 悬停气泡（且禁挂重叠原生 `title`）**。
6. **通用栏与分级栏功能入口分级存放 & 顶栏单行自适应**：通用栏（顶部全局工具栏 `TopToolbar`）仅放置跨视图通用的高频入口，各分级栏与专属视图仅放置该栏才会用到的专属功能入口，严禁将局部场景专属入口（如文档/日记/便签专属的「记一条」，仅归属 `DocsWorkbench`）常驻放置于通用栏；顶栏强制单行 `flex-wrap: nowrap`，中间搜索框随窗宽自适应收窄，严禁窄窗下把搜索框折到第二行；视图调节浮层用 Vue 控制的 `Teleport` 浮层（点击开合、点外部与 `Esc` 关闭），严禁叠加原生 `popover` 与 CSS `position-area`（会把面板推出视口）。
7. **功能入口按需展示（不摆无用的不可点入口）**：功能入口只在当前界面/条目真正支持该功能时用 `v-if` 渲染，不支持时直接隐藏；当前卡片或视图不支持的功能（如无本地文件或文件缺失条目的「在访达中显示」、只读条目的精选/删除/重命名/增删标签/重新识别/重新关联、非画廊视图的「视图调节」、库只读或无可写文件夹时的转存区、既无路径又无链接时的「复制路径」）直接不渲染，**严禁以灰置 `:disabled` 形式展示无用且不可点击的功能入口**；临时进行中状态（如空输入、AI 生成中）的短暂禁用不受此限。
8. **检查器头部、预览与复制菜单**：检查器头部不重复显示条目名/大标题，也不放 `×` 关闭按钮，仅保留按需展示的高频图标（精选、在访达中显示、复制菜单、移入废纸篓）；打开动作只保留直达「在访达中显示」，不混入「默认工具打开」或快速预览眼睛图标；复制菜单精简为 2 项——「复制资产」（原生文件列表，图片同时写入 PNG，无本地文件时回退主链接或正文）与「复制路径」（仅有来源链接时显示「复制链接」），不放冗余的 Markdown 链接；所有弹出菜单/popover 按钮严格左对齐（`justify-content: flex-start`）；检查器预览图不放「双击快速预览」浮层提示或文字角标，双击直接触发快速预览。
9. **卡片极简、信息去重与点击交互**：单击任意卡片即选中并自动展开右侧详情栏；双击按来源区分——资产卡片双击用默认应用打开（失败自动回退快速预览），收藏帖子卡片双击用系统浏览器打开原帖链接（无有效 `http`/`https` 链接时回退默认打开/快速预览），详情栏预览图双击保持快速预览本地媒体；卡片本体不放与详情栏重复的操作按钮（如收藏卡的「选择可写文件夹」「转存为资产」「...」、画廊卡悬停「更多操作」），右键菜单保留；收藏夹卡片左上角只展示主标签 + 发布时间，不重复展示来源域名、底部标签行或「X 媒体」计数，摘要行高与卡片高度精确匹配（正文各行 `flex-shrink: 0`、摘要 `max-height: calc(1.55em * 2)`），严禁文字纵向被裁半。
10. **通知浮条（Toast）**：位于顶栏正下方居中，采用浅色毛玻璃细条（约 30px 高），不用高反差反色大胶囊；关闭 `×` 完全静止（`disable-motion`，禁悬停旋转等动效）；插件槽打开时的原生覆盖层 Toast（`internal/ui/vue_window.go`）须与前端样式保持一致（顶栏下方、居中、浅色细条）。
11. **收藏夹与资产库严格数据隔离**：收藏帖（`space=collection` / `system_collections` 挂载）及其绑定的图片/视频与资产库完全无关，严禁出现在资产库列表、全部/无标签/标签筛选、默认跨范围搜索、混合检索、侧栏计数、挂载计数、标签统计、重发现、相似推荐、灵动岛列表与插件资产搜索中；收藏夹范围内浏览、搜索与详情栏查看帖子全套媒体照常可用；仅当用户主动「转存为资产」在可写目录生成新副本后，该新副本才进入资产库。统一经 `LibraryStore.IsCollectionBoundItem` 判定。
12. **性能与防卡顿红线**：万级资产、窗口缩放与 AI 异步任务须保持主线程畅通——窗口缩放不产生瀑布流列抖动与 rAF 滞后（`ResizeObserver` 同帧同步更新）；大原图不直接作为卡片缩略图回退（仅 `<= 256 KiB` 小图允许）；AI 总结批量/异步写回不得阻塞 UI，且支持真实后端取消（`CancelAIAction`）。

## 5. 项目工程守则

1. **前提显式说 + 优雅精简**：关键前提先确认；新建函数前先全仓搜现有工具复用，只写需求必需代码并顺手清理冗余重复逻辑与无用 `import`/props/变量，原有无关旧代码只提醒不擅删。
2. **测真实行为 + 犯错即固化单测**：复杂多步任务先列「步骤 → verify 条件」；测试必须测真实输入输出与渲染行为，严禁放宽断言、注释报错或偷偷换假数据/假按钮；凡修 Bug 或用户指出的设计规范，必须同步写入自动化单测或 `verify.sh` 硬守卫防再犯。
3. **运行期与数据底线**：禁止静默吞错；清理临时调试日志；**严禁脚本就地覆写用户资源库目录或生产 SQLite 库，改表/洗数前必先备份副本并拿 ≤5 条样本试跑对比**；已落盘历史 SQLite 迁移严禁修改。

## 6. 密钥处理协议

密钥只进 `.env` 且 `.env` 在 `.gitignore`，绝不写进代码/文档/commit/日志；引入可选云端配置优先提供 `.env.example`；用户在聊天贴过 key 时，输出只显示前 4 位 + `***` 并提醒轮换。

## 7. 禁区与红线

- `git push`、删文件/目录、`reset --hard`、覆盖用户本地资产库、**新增第三方 Go / SwiftPM / npm 依赖（按已有锁文件恢复除外）** 必先征求用户明确同意；非主分支可按节点本地 `commit`，合入 `main` 前先出大白话摘要确认。
- **桌面 UI 核查底线**：禁手改 `bin/`、`frontend/dist/` 与 `ocr-helper/.build/`；界面或挂线改动后除 `./scripts/verify.sh` 外，必须重编并实际启动核查运行态视觉与交互。
- **本地桥接安全底线**：桥接只监听 `127.0.0.1`、禁 `Access-Control-Allow-Origin: *`；配对令牌只存摘要且凭证仅放 `~/Library/Application Support/assetry/`；代下载严拒本机与内网地址；扩展严禁申请 `cookies`、`webRequest`、`<all_urls>`。
- **不做护栏（v0.1）**：不做无限情绪板画布、多格式媒体压缩转码、视频剪辑/GIF 合成、云端账号与付费授权体系。

## 8. 任务与演进约定

- **开工与收尾**：新对话先读本 `AGENTS.md` → `docs/progress.md` → `docs/architecture.md` 与相关 `spec`；收尾按 `/Volumes/Tree/AI-related/rules/02-workflows/03-session-lifecycle.md` 执行（含 diff 自审、进度交接、3 步手测剧本与诚实缺口）。
- **大小改动边界**：只改文案/颜色/局部 bug 且不动数据结构与主流程 → 直接做；新功能、跨模块、动数据库/核心交互 → 先出单页 `spec` 确认再动手；同错改 3 次没好即停下给 2~3 个方案。
- **架构唯一权威**：技术架构图与数据模型/接口契约统一维护在 `docs/architecture.md`；跨阶段演进或重组目录时同步覆盖更新本文件与对应 `docs/`。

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
