# 018 Pond 前端视觉与交互全量复刻 + 系统负载节流与防闪 + 分诊重温 + 基础 AI 动作 + 语义混合检索

- 创建：2026-12-10 ｜ 最近更新：2026-12-10
- 状态：已完成（分支 `feat/018-pond-ui-pace-triage-ai-hybrid`，两轮跨家族独立只读复审 8+1 项阻塞清零，待确认合入 `main`；执行路由：后端/算法 `Muse Ember 1.1 max`，前端 `Kimi K3.1 Pro xhigh`，独立审阅 `Claude Opus 5.5`）
- 关联：`docs/architecture.md` · `docs/progress.md` · `docs/specs/017-perf-plugins-clothesline-capture.md`

---

## 一、要做什么

把 `assetry` 现有 Vue 3 主窗与受信迷你浮窗整体升级为 **Pond v2.10.0 工艺级 UI/UX 设计体系**（含完整色板/浅暗主题、字体字阶、三栏悬浮壳体与可拖分割线、子界面前进/后退动效与物理弹簧微交互、四视图画廊调节面板），并按秋老师拍板方向落地 4 项核心能力升级：

1. **全面复刻 Pond 前端 UI/UX（覆盖现有前端视觉，软件图标暂留默认占位）**：
   - 逐值移植 Pond 的 219 项设计令牌（OKLCH + Display P3 宽色域、15 色 Accent 与 `oklch(from ...)` 动态衍生、`0.5px` Retina 细边框、精致高光与叠层阴影、7 档字号阶梯 `10/11/12/13/14/16/20px` + 5 档微调字重 `400..600` + `tabular-nums`/`optical-sizing`）。
   - 复刻 Pond 三栏 Island 悬浮壳体、44px 统一顶栏、可折叠侧栏/检查器平滑收展与可拖分割线（悬停亮出 28px 药丸）、子界面前进/后退方向性切换动画（`±8px` + `200ms snap`）、物理弹簧 `linear()` 菜单/弹窗开合、渐隐滚动边缘（`[data-scroll-fade]`）、指针 vs 键盘焦点分离、堆叠式 Toast，以及四视图网格切换调节面板（瀑布流 / 等格 / 等高 / 列表 + 密度滑杆 + 排序 + 卡片标题显隐）。
   - 完整保留并无缝视觉适配 `assetry` 既有核心能力：多文件夹零污染挂载树、资产/原始资料双层切换、收藏夹帖子流、文档/日记双栏工作台（零 `v-html` AST 预览）、双向血缘跳转、Untrusted 原生插件槽（含模态弹窗抑制）、零 TCC 截屏接管状态条与 5 分区设置、受信迷你浮窗 3 入口。
2. **替换系统负载节流与画廊防闪（对应原建议 4）**：
   - 新增纯 Go 零 CGO `internal/core/pace/` 三维系统负载节流（每 5s 采样 macOS 内核内存压力 `kern.memorystatus_vm_pressure_level` + 电池/电源态 + 热状态含 20s 冷却缓冲 + 窗口失焦），统一调节 OCR、缩略图、AI 与嵌入后台队列速率，并向前端推送 `assetry:pace-changed` 暂停非必要动效。
   - 落地 **BlurHash 占位**（Go 侧纯标准库编码、前端按可见卡片惰性 32×32 解码）+ **`useHeldImage` 双层暂留防闪切图**（旧图垫底直到新图 `decode()` 完成或 250ms 超时）+ **并发 3 / 队列 24 高清升级队列** + **侧栏/检查器动画期冻结瀑布流重排** + **4096 桶主色板轻量提取与按色筛选**。
3. **借鉴收件箱单键分诊、Rediscover 重温与确定性规则铁律（对应原建议 5）**：
   - 新增「待整理」居中叠堆卡片分诊视图：支持 `P`（标为正式资产并加锁）/ `H`（Snooze 延后 3 天）/ `J/K`（下一条/上一条）/ `Space`（Quick Look）/ `Cmd+Z`（可撤回）与拖放印章反馈；自动屏蔽输入框聚焦与中文输入法 `isComposing` 组字期。
   - 在主页展示安静、可一键跳过/关闭的 **Rediscover 每日重温**（基于 `日期 + library_uid` 确定性抽取 30 天前 1–3 条旧资产）。
   - 落地**确定性规则铁律**：智能视图与规则过滤条件硬性禁止引用异步衍生字段（AI 摘要态/向量/主色/OCR 完成态），所有 AI 写回一律走「Diff 预览 → 人工确认 → 字段级 CAS」。
4. **基于 API 与本地模型补齐基础 AI 能力（对应原建议 1，不接订阅 CLI）**：
   - 复用既有 `OpenAICompatClient` 与模型池，增加 OpenAI 兼容 / Ollama（`127.0.0.1:11434/v1`）/ LM Studio（`127.0.0.1:1234/v1`）一键预设与自动探测模型。
   - 在检查器与文档工作台提供开箱即用的 **总结、翻译（自动检测中英互译/目标语可选）、提炼要点** 三个按需动作；长文自动分块 map-reduce；自动剥离 `<think>…</think>` 思考段；本地环回交互请求自动暂停后台摘要队列防止本地显卡互抢；结果支持复制、Diff+CAS 追加到备注、或另存为带双向血缘的派生 Markdown。
5. **替换现有单路检索为语义 + 关键词 RRF（k=60）混合检索（对应原建议 3）**：
   - 在不引入 CGO、`sqlite-vec` 扩展或重型运行时的前提下，以 SQLite V6 `item_embeddings` 存 `int8 + scale` 紧凑向量 BLOB，开库加载至只读内存矩阵（紧邻 `MediaSnapshot` 原子发布），纯 Go 分片并发暴力点积取 TopK，与现有中文 FTS5 按标准 **RRF（`Σ 1/(60 + rank)`）** 融合排序；检查器同步新增「相似素材」推荐。
   - 嵌入后端采用统一 `Embedder` 接口，默认支持双后端策略（经实测本机 macOS 26.5.2 / Swift 6.3.3 的 `NLContextualEmbedding(language: .simplifiedChinese)` 已原生就绪 `hasAssets: true`，零下载即可与 `VNGenerateImageFeaturePrintRequest` 协同；用户配置 Ollama/API 嵌入模型时优先走 `/v1/embeddings`）。

---

## 二、边界与规则

### 正常流程与核心契约
- **零污染与零 CGO 底线**：全程保持 `CGO_ENABLED=0`；所有派生数据（BlurHash、主色板、向量 BLOB、分诊延后与重温记录）只写 `~/assetry/.assetry/hub.sqlite`，绝不往任何用户挂载目录写入 `.assetry` 或 sidecar 文件。
- **单写主线程与只读快照**：SQLite 写入与内存状态变更仅限主线程；`MediaSnapshot` 与新的 `EmbeddingIndexSnapshot` 均采用 `atomic.Pointer` 不可变快照供查询协程无锁只读；`V1–V5` 历史 SQLite 迁移与字面量版本号继续冻结，新增 `V6` 强制生成独立不轮转 `pre-v6` 备份、单事务幂等建 3 张独立派生表（**不 ALTER 宽化 `items` 主表**）。
- **插件槽与原生刘海零回归**：原生 Metal 挂线刘海（`internal/ui/notch*.go`、`line_*.go`、`tokens.go`）维持 017 Tendedero 形态不变；主窗仍为 Content 型承载受信 Vue WebView + 单一复用 `Untrusted: true` 插件槽，`frontend/src/` 严禁 `iframe` 与 `assetry-plugin:`；所有新增弹窗/下拉/分诊抽屉开启时必须纳入 `pluginSlotSuppressed` 立即收起原生插件槽防压盖。
- **前端现代 Web 规范与可访问性**：遵循 Modern Web Guidance——所有弹窗用原生 `<dialog>` + `dialog:modal` / `::backdrop` 滚动隔离；弹层优先用原生 `popover` + CSS Anchor Positioning（不引 Floating UI / Base UI 等新 npm 依赖，`frontend/package.json` 生产依赖仍仅 `vue`）；减弱动态效果与 `machine-pace` 降级采用分组件语义规则（保留颜色反馈、关闭位移/缩放/弹簧/持续动效），绝不全局粗暴写 `animation-duration: .01ms`。
- **界面状态不回流 core**：`data-pace` 展示态、明暗主题、网格视图模式、侧栏折叠与宽窄、分诊当前游标全部留在 `internal/ui` 与 `frontend`，受 `verify.sh` 第 8 步强守卫。

### 异常与安全兜底
- **嵌入与 AI 降级**：Ollama/API 未配置或离线、或 Swift `embed` 不可用时，检索自动无缝退回纯中文 FTS5（µs 级，绝不报错阻塞）；AI 动作超时或取消时明确白话提示并保留现场，所有网络请求统一经 `OpenAICompatClient.doGuardedRequest`（SSRF 守卫 + 1MB 响应上限 + 密钥脱敏）。
- **只读与离线保护**：只读挂载、离线挂载或库只读模式下，分诊写操作（`P`/`H`）、AI 写回备注/另存 Markdown 与重命名均禁用或如实提示；AI 写回经 CAS 校验原值，遇外部并发修改绝不覆盖。
- **性能红线（对比 016/017 基线，回退超 10% 即阻塞）**：
  - 3,000 条纯关键词检索保持 µs 级；
  - 画廊虚拟化 DOM 上限保持 `[40, 400]`，侧栏/检查器收展零抖动不丢失滚动锚点；
  - BlurHash 单卡 32×32 解码 ≤ 0.3 ms；
  - 10,000 条向量纯 Go 并发点积 ≤ 20 ms（查询嵌入另计），常驻内存增量 ≤ 1 KB/条。

---

## 三、不做什么

- **不做** 订阅制 LLM CLI（Claude Code / Codex CLI 封装）与 Apple Foundation Models；
- **不做** MCP Server（保留前序报告中的工程蓝本，排在软件成型后最后阶段）；
- **不做** App / Dock 图标重设计（保留现有默认位置与占位，后续专项设计）；
- **不做** 原生 Metal 刘海与挂线外观大改（保持 017 Tendedero 形态）；
- **不做** Electron/React/TanStack/Base UI/Floating UI 引入（不新增前端运行时 npm 依赖）；
- **不做** `sqlite-vec`（`mygo/plugins/sqlite` 不支持动态扩展）、进程内 ONNX/onnxruntime、跨模态 CLIP 大权重打包（留待 018 后评估）；
- **不做** Pond 的 21 平台爬虫、WARC 网页归档、Explore WebGL2 语义空间、无限画布、音视频转码与 3D/EPUB 预览器；
- **不提取** Pond 包内授权不明的 `allo-variable` 商业字体文件。

---

## 四、分阶段里程碑拆解（单 Spec 多里程碑，每阶段独立分支节点提交与验收）

依赖关系：`M0 → M1a → M1b → M2`；`M3` 与 `M4` 可在 M1b/M2 V6 落盘后与前端收口并行；`M5` 依赖 M0 嵌入实测结论与 M2 的 V6 迁移。

| 里程碑 | 核心交付内容 | 独立验收出口 |
|---|---|---|
| **M0 · 拍板、基线采集与嵌入实测** | 锁定 Q1–Q5 拍板；隔离 HOME 采集现网 UI 基线截图与 016/017 性能基准；在临时目录对比 Swift `NLContextualEmbedding` 与 Ollama（如 `bge-m3` / `qwen3-embedding`）的中文召回与耗时；一次性冻结 V6 三张派生表 DDL | 基线台账 + V6 DDL 锁定（不改产品代码） |
| **M1a · Pond 设计令牌与 Island 三栏壳体** | 建立 `frontend/src/styles/ds/`（219 令牌、OKLCH+P3、浅/暗/跟随系统、7 档字号阶梯、物理弹簧 `linear()` 曲线、渐隐滚动、指针/键盘焦点分离）；重构 `App.vue` Island 悬浮三栏壳体、44px 顶栏、可折叠侧栏与可拖分割线、`SidebarNav`、`TopToolbar`、`GalleryView`（含四视图：瀑布流/等格/等高/列表 + 密度滑杆与排序）、`CollectionsFeed`、`BatchBar`；旧令牌暂用别名层平滑过渡 | `verify.sh` 全绿 + 主窗三栏/画廊/四视图隔离真机浅暗双态截图验收 |
| **M1b · 子界面切换、组件复刻与清旧** | 迁移 `InspectorPanel`、`SettingsModal`（36px 行高/128px 控件列 + Pond 浅/暗/15 色强调色主题偏好迁移）、`DocsWorkbench`、`MarkdownPreview`、`ContextMenu`、`ModalDialogs`、`MiniPopoverView`、`AssetTreeStage`、`PluginSlotHost`（几何/边框对齐）；落地前进/后退 `_enter-forward`/`_enter-back` 方向性切换动画、原生 Popover + Anchor 定位、堆叠 Toast；彻底移除旧 `tokens.css` 与别名层 | `verify.sh` 全绿 + 全 15 组件与插件槽抑制/迷你浮窗 3 入口隔离真机对照验收 |
| **M2 · `machine-pace` 节流、V6 派生表与画廊防闪** | 新增 `internal/core/pace/`（R1–R5 叶子包登记）统一节流后台队列并派发 `assetry:pace-changed`；落地 SQLite V6（`item_visual`、`item_triage`、`item_embeddings` + `pre-v6` 备份）；缩略图完成顺带计算纯 Go 4×3 BlurHash 与 4096 桶 Top5 主色板；前端落地 BlurHash 惰性解码、`useHeldImage` 双层暂留切图（250ms 封顶）、并发 3/队列 24 高清解码、侧栏动画期冻结重排与按色筛选 | `verify.sh` 全绿 + V6 迁移/pace/BlurHash/主色单测 + 切图/侧栏动画零闪烁实测 |
| **M3 · 待整理单键分诊、Rediscover 与规则铁律** | 实现居中叠堆卡片分诊视图（`P`/`H`/`J`/`K`/`Space`/`Cmd+Z`、IME 防误触、整批单步撤回）；主页安静展示 Rediscover 每日重温卡片条；在 `ai_rules.go` 与智能视图保存校验落地「禁异步衍生字段」白名单与 AI 写回强制 Diff + CAS | 分诊/撤回/IME/规则白名单单测 + 隔离真机键鼠交互验收 |
| **M4 · API 与本地模型基础 AI 动作** | 新增 OpenAI 兼容 / Ollama / LM Studio 一键预设与模型探测；新增 `summarize` / `translate` / `key_points` 绑定与检查器/工作台动作面板；支持长文 map-reduce、`<think>` 剥离、本地环回请求暂停后台摘要互斥、结果复制 / Diff+CAS 追加备注 / 另存带血缘 Markdown | `<think>` 剥离 / map-reduce / SSRF / CAS 单测 + 真机检查器与工作台联调 |
| **M5 · 双后端语义检索 + RRF（k=60）融合与相似素材** | 落地 `Embedder` 接口（Ollama/API `/v1/embeddings` + Swift `ocr-helper` `--serve` 新增 `embed`：`NLContextualEmbedding` + `VNGenerateImageFeaturePrintRequest`）；实现 `EmbeddingIndexSnapshot` 内存矩阵 + 纯 Go 并发 TopK + FTS5/向量 RRF（k=60）融合替换默认排序；关键词即出、停顿 300ms/回车触发语义重排；检查器新增「相似素材」 | Swift `embed` 单测 + RRF/TopK 黄金向量与 10k 基准（≤20ms）+ 真机搜索/相似素材验收 |

---

## 五、已拍板决策与锁定契约（2026-12-10）

### 5.1 Q1–Q5 拍板结果（全部按 A 推荐项）
- **Q1 字体（A）**：已内嵌 SIL OFL 1.1 开源字体 `frontend/src/assets/fonts/{inter-variable,inter-variable-italic,jetbrains-mono-400,jetbrains-mono-500,jetbrains-mono-600}.woff2`（合计 `786.2 KB`），中文自然回落 `PingFang SC`，已在 `NOTICE` 声明开源授权；绝不抽取 `allo-variable`。
- **Q2 嵌入引擎（A）**：双后端自动切换——配置了 Ollama/OpenAI 兼容嵌入模型时优先走 `/v1/embeddings`；未配置或离线时文本走 Swift `NLContextualEmbedding`，图片相似始终走 `VNGenerateImageFeaturePrintRequest`。
  - **M0 实测基线（macOS 26.5.2 / Swift 6.3.3 / 本机 Ollama）**：
    - `Swift NLContextualEmbedding`（`zh-Hans`，`dim=512`）：`hasAssets=true` 零下载，加载 `299.6 ms`，单条 `10.6 ms/doc`，4 组语义查询 3/4 Top-1、4/4 Top-2。
    - `Ollama qwen3-embedding:0.6b`（`dim=1024`）：5 篇含模型热启 `1380.6 ms`，4 组语义查询 4/4 Top-1 且高信噪比拉开。
- **Q3 SQLite V6（A）**：一次 V6 迁移建齐 3 张独立派生表（见 5.2 冻结 DDL），不动 `items` 主表，前置强制生成独立 `pre-v6` 备份，落盘即冻结。
- **Q4 主题与待整理（A）**：全面切换为 Pond「浅色 / 深色 / 跟随系统 + 15 色（及自定义色相）强调色」，旧 `preferences.json` 暖纸/鼠尾草/雾海蓝/石墨四预设首次读取一次性自动映射；「待整理」定义为 `asset_tier='source' AND tier_locked=0` 且未延后的条目（含内置收件箱）。
- **Q5 节奏（A）**：保留本 `018` 单一份主规格，按 **M0 → M1a/M2 并行 → M1b → M3/M4 并行 → M5** 逐阶段独立验收。

### 5.2 锁定的 SQLite V6 DDL（落盘即冻结，严禁改动历史 V1–V5）

```sql
-- 视觉派生数据：BlurHash + 主色板（4096 桶 RGB 4:4:4 降序 Top5，JSON 数组如 ["#2b4c7e",...] 与桶索引数组）
CREATE TABLE IF NOT EXISTS item_visual (
    item_id         INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    blurhash        TEXT NOT NULL DEFAULT '',
    dominant_colors TEXT NOT NULL DEFAULT '[]',
    color_buckets   TEXT NOT NULL DEFAULT '[]',
    src_mtime       INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL DEFAULT 0
);

-- 待整理分诊延后与 Rediscover 重温记录
CREATE TABLE IF NOT EXISTS item_triage (
    item_id         INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    snooze_until    INTEGER NOT NULL DEFAULT 0,
    rediscovered_at INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_item_triage_snooze ON item_triage(snooze_until) WHERE snooze_until > 0;

-- 多模态量化向量派生表（int8 + float32 scale 紧凑 BLOB，可随时全量重建）
CREATE TABLE IF NOT EXISTS item_embeddings (
    item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    space      TEXT NOT NULL CHECK (space IN ('text', 'image')),
    model_key  TEXT NOT NULL,
    dim        INTEGER NOT NULL,
    scale      REAL NOT NULL,
    vec        BLOB NOT NULL,
    src_hash   TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (item_id, space, model_key)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_item_embeddings_model ON item_embeddings(space, model_key);
```

### 5.3 锁定的前后端共享接口与事件契约（M1/M2/M3/M4/M5 共用）
- **桌面事件**：新增 `assetry:pace-changed`（载荷 `{ level: 'normal'|'reduced'|'paused', thermal: string, memoryPressure: string, onBattery: boolean, motionPaused: boolean }`），前端据此切 `html[data-motion-paused="true"]`。
- **ItemSummaryDTO 可选扩展字段**：`blurhash?: string`、`dominantColors?: string[]`（M1a 前端先行兼容缺省，M2 后端回填真实值）。
- **SearchReq 可选扩展字段**：`colors?: string[]`（十六进制主色筛选，M2）、`searchMode?: 'keyword'|'hybrid'`（M5）、`sortBy?: 'newest'|'oldest'|'name_asc'|'name_desc'|'size_desc'`（M1a/M2）。
- **PreferencesDTO 扩展字段**：保留旧 `themePreset` 向后兼容读取；新增 `themeMode?: 'system'|'light'|'dark'`、`accentTone?: string`（15 色名或 `custom`）、`accentHex?: string`、`gridView?: 'masonry'|'grid'|'justified'|'list'`、`gridDensity?: number`、`showCardTitles?: boolean`（缺省安全回落）。
- **分诊与重温 IPC（M3）**：`GetTriageQueue(limit)`、`SnoozeItems(itemIds, days)`、`UnsnoozeItems(itemIds)`、`GetRediscover(limit)`、`DismissRediscover(itemId)`。
- **基础 AI 动作 IPC（M4）**：`RunAIAction({ itemId, action: 'summarize'|'translate'|'key_points', targetLang?, selection? })`、`ApplyAIActionNote({ itemId, content, expectedNote })`、`SaveAIActionMarkdown({ itemId, title, content, targetMountUid })`。
- **语义检索与相似素材 IPC（M5）**：`GetSimilarItems({ itemId, space?: 'auto'|'text'|'image', limit? })`、`GetEmbeddingStatus()`、`RebuildEmbeddings()`。

---

## 六、什么算做完（全量终验清单）

- [x] `./scripts/verify.sh` 11 步 + R1–R7 架构守卫（含新增 `internal/core/pace` 叶子包与前端 `vue` 单生产依赖守卫）+ `go test -race ./internal/core/... ./internal/facade/... ./internal/plugin/... ./internal/ui` 全绿（Swift 40 项、扩展 31 项、前端 37 项）
- [x] 全量新增行为单测与性能基准通过：Apple M4 实测 `BenchmarkEmbeddingTopK10K` = **1.78 ms/op**（目标 ≤ 20 ms）、`BenchmarkSearchPage`（N=10,000）= **139.5 µs / 135.4 µs**、BlurHash 32×32 单卡解码 **0.1395 ms**（目标 ≤ 0.3 ms）
- [ ] 隔离 `HOME` 真机 GUI 截图验收：本次收尾时宿主机处于锁屏态（`CGSSessionScreenIsLocked = true`），无法抓取真机 GUI 截图，留待秋老师解锁后按 3 步手测剧本复核浅/暗主题、四视图/分诊/设置与插件槽抑制
- [x] 独立跨家族只读代码审查（`magpie` / Claude Opus 5.5）两轮完成：R1 报 8 项阻塞（B1–B8）与建议项（A5/A6/A7/A9）全部修复并补齐回归单测；R2 核验全部通过并揪出 1 项回退键队列循环（N1），已按最小修复闭环并通过 `TestEmbeddingAPIFallbackQueueDrainsWithoutLivelock` 与全量 `verify.sh`
- [x] 同步更新 `docs/progress.md`、`docs/architecture.md`（含新增第十一节与清理过时 `settingswindow.go` 描述）、`NOTICE`（补齐 Pond MIT 与 OFL 1.1 开源字体致谢），并由总控统一执行 `aoci_maintain` 对齐仓库认知索引
