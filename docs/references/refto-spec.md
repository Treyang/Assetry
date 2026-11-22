# Refto.app 深度解析与 `astudio` 洁净室复刻规格

> **调查方式**：Craft Anything `v0.6.1` Deep Mode（静态深度解析，未触碰任何授权/试用校验逻辑）+ `cua-driver v0.38.0` macOS 运行态 UI 截图与像素边界测量  
> **分析目标**：`/Applications/Refto.app`（`0.1.0-beta.10`，Bundle ID：`dev.hehehai.refto`）  
> **完整证据账本**：已留存 237+ 条静态证据记录、运行时截图哈希账本及 `astudio` 设计指标（见 [refto-craft-report.md](file:///Users/tree/.gemini/antigravity/brain/3d764e12-cd36-436f-8b2a-6fa56ed7c6ff/scratch/refto-craft-report.md)）

---

## 1. 最核心的架构反转：Refto 到底是怎么写的？

静态解包打破了一个直觉误区——**Refto 主客户端不是 SwiftUI 也不是 Electron，而是一套极其硬核的多进程混血架构**：

```mermaid
flowchart LR
    Ext["浏览器扩展 (127.0.0.1:41617)"] -->|"/v1/items, /v1/collect/sync"| Main
    Agent["AI Agent (Claude Code / Codex)"] -->|"/mcp (JSON-RPC + refto://)"| Main
    Main["主进程 Contents/MacOS/Refto (Go + egoist/mygo + Metal/AppKit)"] -->|"JSON-RPC / IPC"| Engine["AI 引擎 refto-engine (Swift + MLX + Vision)"]
    Main -->|"子进程调度"| Rec["refto-recorder (Swift AVFoundation)"]
    Main -->|"媒体处理"| Helpers["ffmpeg / ffprobe / oxipng / cjxl"]
    Main -->|"purego + libmygo-sqlite3"| DB["独立库目录 act.db + JSON Sidecar"]
```

| 进程 / 组件 | 真实技术栈与证据 | 职责 |
| :--- | :--- | :--- |
| **主程序** `Contents/MacOS/Refto` (45.1 MB) | **纯 Go**（`CGO_ENABLED=0`，`github.com/hehehai/Act`）+ `egoist/mygo` + `purego` 直接调 AppKit / Metal / WebKit + `libmygo-sqlite3.dylib` | 除网页阅读器嵌入 `WKWebView` 外，侧边栏、刘海货架、瀑布流、检查器、白板全由原生窗口/Metal 绘制；内置 HTTP 服务与 MCP 服务；`LSUIElement = true`（无 Dock 驻留） |
| **端侧 AI 引擎** `refto-engine` (32.4 MB) | **Swift** + `MLX` / `MLXVLM` / `MLXEmbedders` / `MLXAudioSTT` + Apple `Vision` / `CoreML` | 本地推理：OCR、多模态向量嵌入、语音转写与时间轴对齐、VLM 理解、前景抠图、超分与擦除 |
| **录制助手** `refto-recorder` (332 KB) | **Swift** + `AVFoundation`（`Recording` / `VoiceRecording` / `Meter` / `KeyWatch`） | 负责刘海触发的区域/窗口/全屏录制与语音备忘录 |
| **媒体工具链** `Contents/Helpers/` | `ffmpeg`、`ffprobe`、`oxipng`、`cjxl` + `libwebp` | 图片压缩、格式转换（JXL/WebP/PNG）、视频抽帧、转 GIF、LivePhoto 合成 |
| **Safari / Chrome 扩展** `Refto Extension.appex` | Manifest V3 + `x-tap.js`（注入 X 页面 `MAIN` 世界） | 右键/拖拽收藏、区域与整页长截图、X 推文与书签被动拦截同步 |

---

## 2. UI 与交互全景拆解（我们要复刻什么、砍掉什么）

通过 `internal/ui/*` 全量包结构、`Assets.car`、`sounds/catalog.json` 及官方 Changelog 交叉验证，Refto 的界面分为 **6 个核心交互域**。

### 2.1 刘海货架（Notch Shelf · `internal/ui/collect/notch`）—— 最高频入口

Refto 把刘海设计成**双形态状态机**（`notch.Machine` + `notch.FlowSwitch` + `notch.Screens`）：

```mermaid
stateDiagram-v2
    [*] --> IdleHidden["平时隐身贴合屏幕顶部刘海"]
    IdleHidden --> DropZone["拖入文件/图片靠近刘海 (ToDrop)"]
    IdleHidden --> ShelfRow["鼠标悬停热区或快捷键唤起 (ToOpen -> Row)"]
    DropZone --> ShelfRow["松手入库 + 触发音效 (arrive/snap)"]
    ShelfRow --> ShelfMasonry["下拉/切换流视图 (FlowSwitch: feedRow -> feedFlow)"]
    ShelfRow --> OrganizeInline["内联打标签/分文件夹 (Organize)"]
    ShelfRow --> QuickCapture["截图 / 录屏 / 语音备忘 / 剪贴板快收"]
    ShelfRow --> IdleHidden["鼠标移出且未 Pin -> 自动收起 (Close)"]
```

**已核实的刘海货架全部子交互**（来自 `ui/collect` 与 `ui/collect/notch` 方法表）：
1. **多屏几何自适应**（`notch.Screens` / `ScreenOf` / `ShapeRect`）：有物理刘海的 MacBook 贴合刘海左右延展；无刘海的外接显示器自动退化为顶部居中胶囊。
2. **三类瞬时输入**：
   - **拖放吸纳**（`shelfDrops`）：任意图片/视频/链接/文本拖进刘海直接入库；
   - **快速采集条**（`Screenshot` / `Recording` / `SetVoiceMemo` / `Paste`）：区域截图、录屏、语音备忘、剪贴板一键收入；
   - **文件夹监听收件箱**（`AddWatch` / `watchFolderSelect`）：可指定系统目录（如“下载”或“桌面”）自动盯梢新文件入库提示。
3. **双态视图与反向拖出**（`FlowSwitch` + `shelfDragged`）：
   - 默认单行 **Row 模式**（展示最近收入的卡片 + 状态栏 + 快速搜索框）；
   - 向下拉开变成 **Masonry 瀑布流 / 搜索视图**；
   - 支持 **Pin 固定不收起**（`PinShelf`），以及直接从刘海卡片**往外拖拽到任何其他 App**（`DraggedFiles` / `DraggedItems`）；
   - 带极简内联整理态（`OrganizeInline`：直接在刘海里打标签、选目标库/文件夹、写备注）。
4. **拟音反馈**（`sounds/catalog.json`）：为 `arrive`、`snap`、`stack`、`bloom`、`receipt`、`undo` 等 27 个微动作配了轻量 WAV 音效（可开关）。

---

### 2.2 主库窗口（`internal/ui/shell` + `internal/ui/browser` + `internal/ui/inspector`）

- **整体三栏骨架**（`shell`）：
  - **左栏可折叠侧边栏**（`sidebar_fold`，约 0.25s 动画折叠为仅图标栏）：库切换器、全部素材 / 未整理 (`Uncategorized`) / 未打标 (`Untagged`) / 回收站 (`Trash`)、文件夹树、智能文件夹 (`smart_folders`)、标签页、画板入口、工具箱与设置页。
  - **中栏瀑布流/列表工作区**（`layout.Masonry` + `listview`）：
    - 顶部搜索框 + 筛选条（`filterbar`：类型、主色 `filtercolour`、长宽比/形状、评分、来源等）；
    - **卡片悬停动态预览**：悬停视频/GIF/LivePhoto/音频直接播放预览（`hoverframe`/`hovergif`/`hoverlive`/`hoveraudio`）；
    - **堆叠（Stacks）**：把一组关联图折叠成一摞，点击飞散展开；
    - **全局命令面板**（`⌘K`）与 **快速跳转**（`⌘J` / `⌘⇧J`，集成 `go-pinyin` 支持中文全拼和首字母搜索！）。
  - **右栏检查器**（`inspector`，可单选/多选）：
    - 名称、评分（0~5 星）、笔记（支持 Markdown）、来源 URL/来源 App、主色调色板；
    - 标签框（`tagfield`：支持拼音首字母、优先“创建新标签”、显示 AI 建议标签 `suggested` 一键采纳/拒绝）。

---

### 2.3 预览与详情体系（`internal/ui/viewer`）

- **Quick Look 极简悬浮窗**（`Space` 触发）：从瀑布流缩略图平滑放大弹出，再按 `Space` 或 `Esc` 飞回原位置；悬停才浮现标题与操作按钮，不挡视线。
- **独立详情页**（`viewer`）：
  - 默认以当前图片/封面图做**自适应模糊背景**（`blurbg`），文字与面板保持通透可读；
  - 底部隐藏式同类条（`strip`：鼠标移到底部上滑显示）；
  - 多图帖子（如 X 四图帖）可左右切换浏览并支持双指/缩放平移；
  - 针对不同资产内置专用视图：PDF 页条与搜索、文字/Markdown 编辑器、网页快照 + Readability 正文阅读视图、音视频时间轴字幕与右键截取当前帧。

---

### 2.4 其余模块（建议在 `astudio` 中后置或精简掉的部分）

- **情绪板画布**（`internal/ui/boardui`，181 个包模块）：支持无限画布、节点连线、便签、Tidy up (`⌥⌘T`)、按颜色/站点/时间自动分组——*复杂度很高，`astudio` v0.1~v0.2 建议直接砍掉以免陷入设计负担*。
- **内置工具箱**（`internal/plugins/builtin`，12+ 工具）：图片压缩/格式转换/缩放/裁剪/拼图/抠图/AI超分/AI擦除/视频剪辑/GIF/LivePhoto——*除轻量复制图片内文字（OCR）外，其余媒体处理第一版全部砍掉*。

---

### 2.5 运行态 UI 实测像素与几何规范（`cua-driver` macOS 1920×1080 1x 实测）

以下数据来自对真实运行中 `/Applications/Refto.app`（`pid 54725`）的原生窗口截图、AX 树框架与像素边界扫描（实测前临时开启「截图中显示操作盘」并在测毕立即还原关闭）：

#### A. 刘海操作盘（`window_id: 8045`，`layer: 27` 常驻透明托管层）

| 状态 / 控件 | 实测尺寸与坐标（逻辑 pt） | 实测视觉细节与默认值 |
| :--- | :--- | :--- |
| **宿主透明窗口** | `760 × 340 pt`（屏幕顶边居中 `x=580, y=0`） | 为外翻上耳角与底部柔和投影预留四周 `40 pt` 安全画布；默认设置勾选隐藏，不出现在用户日常截屏中 |
| **无刘海屏收起态药丸** | **`60 × 5 pt`**（窗口内 `x=350..409, y=0..4`） | 顶部居中贴边半透明灰黑细条，实测填充 **`RGBA(70, 70, 70, 140)`** |
| **展开态主体（空状态）** | **主体 `680 × 252 pt`**（`x=40..719, y=0..251`）；**顶部耳翼总宽 `692 pt`**（`y=0..10` 向左右各凹弧外扩 `6 pt`） | 纯黑 **`#000000`**（默认不透明度 **`100%`**，低于 100% 可启背景模糊）；底部两角默认圆角 **`26 pt`**；含外扩投影占 `714 × 278 pt`；悬浮压盖系统菜单栏上方 |
| **触发延迟与保活** | 指针悬停 **`200 ms`** 后展开 | 移出自动收起；右上 `钉住` 图标可锁定展开；默认开启「拖到刘海收集」与「保存后立刻整理」；多屏支持「有刘海屏 / 所有屏幕 / 主屏幕」 |
| **顶栏（第 1 行）** | 位于主体上方约 `0..37 pt` | 左：`Refto · <库名>`；右：3 个图标按钮（`钉住`、`打开 Refto`、`设置`） |
| **8 枚工具卡片（第 2 行）** | 单卡 **`75~76 × 72 pt`**（`y=38..109`），卡间距严格 **`6 pt`** | 左右距黑框内边距各 **`18 pt`**（`18 + 644 + 18 = 680`），卡片填充 **`#141414`**；顺序为 `区域 (⌥⇧⌘4) / 窗口 / 全屏 / 录制 (⌥⇧⌘5) / 录音备忘 / 链接 / 粘贴 (⌘V) / 上传`（支持勾选与排序） |
| **筛选与归类条（第 3 行）** | 筛选药丸高 `16 pt`；搜索框 **`220 × 22 pt`** | 左：`最近收集` 等分组胶囊 + `+` 添加分区 + `🔍 搜索`；右：`收进：<文件夹> ⌄` + `全部 >`；点放大镜后原地展开青绿描边 **`#2BB3A3`** 搜索框并让出右侧位置，面板总高保持 `252 pt` 不变 |
| **拖入态 vs 整理态尺度对比** | （设置预览区同源渲染实测：展开基准 `427 × 174`）<br/>• 拖入态：`386 × 122`（宽 ~`0.90x`，高 ~`0.70x`）<br/>• 整理态：`365 × 49`（高度仅为展开态约 **28%**） | • **拖入态**：缩窄并出现虚线圆角收集框 + 「松开即可收集」<br/>• **整理态**：紧致灵动岛通知条（左缩略图 + `已保存：文件名` + 5 个迷你操作 `文件夹/标签/备注/打开/撤回` + 右上绿色 `✓`） |

#### B. 主窗口与弹窗体系（`window_id: 8044`，`layer: 0`）

| 界面区域 | 实测尺寸 / 位置（pt） | 配色、线条与结构备注 |
| :--- | :--- | :--- |
| **主窗口整框** | **`1100 × 720 pt`**（默认居中 `x=410, y=166`） | 浅色极简风，主工作区纯白 `#FFFFFF` |
| **左侧边栏** | 宽 **`200 pt`**（`x=0..199`），右边 `1pt` 分割线 `#EEEEEE` | 背景色 **`#F7F7F7`**，左右内边距各 `10 pt`（控件实宽 `180 pt`）；内嵌库切换器（`36 pt` 高）、搜索框（`29.3 pt` 高，内含 `22 × 22` 按图搜索与 `⌘K` 命令面板图标）、列表行高 `26 pt`、底栏 3 按钮（设置/工具/通知，各 `26 × 28`） |
| **顶部工具栏** | 高 **`52 pt`**（内容画布 `y=52` 起） | 左：导航后退/前进与当前视图标题；右：计数、清空按钮、`筛选`、`显示检查器 (I)`（各 `28 × 28 pt`） |
| **素材卡片** | 示例卡片 **`283 × 160 pt`**（含外围间距） | 选中态描边为 **`2 pt` 青绿高亮 `#0D9384`** |
| **悬浮检查器面板** | **`x=780` 起至右外边距，高 `652 pt`**（`y=60..711`） | macOS 悬浮浮动卡片风格，底色 `#F7F7F7`、`1pt` 边框 `#F0F0F0`；顶部 `信息 | 相似` 分段开关、预览缩略图、可编辑标题 + AI 生成按钮、标签/文件夹/5 星评分/备注/来源/颜色 `#hex`/元信息/抽取正文 |
| **筛选弹出菜单** | AX 框架 **`280 × 394.3 pt`**（含投影 `302 × 417 pt`） | 12 维级联筛选项（每行 `25.3 pt`）+ 底部「保存的筛选 / 存成智能文件夹」 |
| **全局命令面板 (`⌘K`)** | 居中白色弹窗 **`558 × 419 pt`** | 浅灰背景遮罩，右上 `Esc` 提示 + 分组操作列表与快捷键徽章 |
| **设置弹窗 (`⌘,`)** | 居中大窗 **`800 × 620 pt`**（`x=150..949, y=50..669`） | 左侧导航宽带 `#F7F7F7` + 右侧 `#FFFFFF` 配置与实时刘海预览 |

> **说明（诚实边界）**：上述尺寸、坐标、色值与 `200 ms` 悬停延迟均为运行态截图、AX 树与像素边界脚本实测所得；由于本次通过单帧截图而非高速连续录屏采样，SwiftUI / Metal 弹簧动画的物理阻尼/刚度时间常数未做逐帧拟合。

---

## 3. 解耦的数据存储架构（最值得完整借鉴的精华）

Refto 的库目录设计完美解决了秋老师最在意的 **“路径解耦 + 数据不被锁死 + 防强迫症”** 难题：

```mermaid
erDiagram
    ITEMS ||--o{ ITEM_FOLDERS : belongs_to
    FOLDERS ||--o{ ITEM_FOLDERS : contains
    ITEMS ||--o{ ITEM_TAGS : tagged_with
    TAGS ||--o{ ITEM_TAGS : used_in
    ITEMS ||--o{ PALETTES : has_colors
    ITEMS ||--o{ TEXTS : has_extracted_text
    ITEMS ||--o{ SEGMENTS : has_vectors
    SEGMENTS ||--o| SEGMENT_VEC768 : rerank_vec
```

### 3.1 为什么 Refto 的目录不会绑死用户？
1. **单一指定目录即整个库**（`<库名>.actlib/`）：目录内既放实体文件，也放该库自己的 `act.db`（SQLite WAL 模式），库与库完全独立，**整个文件夹拷到另一台 Mac 或外接硬盘就能直接打开**。
2. **双保险存储哲学（SQLite 是索引，JSON Sidecar 是真相）**：
   - 用户手动产生的所有数据（资产记录、备注、评分、标签、文件夹结构）都会同步写进明文 JSON Sidecar（`items/<id>/item.json`、`folders.json`、`tags.json`）；
   - SQLite 里的全文索引、调色板、向量、OCR 文本本质都是**可再生派生缓存**——哪怕数据库坏了，只要跑一遍 `Repair`，就能从文件 + JSON Sidecar 100% 重建整个库！
3. **支持两种引入模式**：
   - `managed`：把文件收进库目录（在同盘 APFS 上使用系统 `clonefile`，**零额外磁盘占用**）；
   - `linked`：只建指针链接原位置文件（`abs_path`），并监控文件移动。
4. **中文与多模态检索黑科技**（完全可抄进 `astudio`）：
   - **中英文全拼/首字母快速跳转**：`folders` 与 `tags` 表专门冗余了 `pinyin` 字段；
   - **CJK 搜索不漏字**：`items_fts` 使用 FTS5 `unicode61` 分词器，由代码写入前将连续中日韩文字拆成**重叠二元组（overlapping bigrams）**，彻底解决英文分词器搜不出中文子串的痛点；
   - **色彩搜索**：`palettes` 表存 **OKLab 色彩空间**（`l, a, b, ratio`）而不是粗糙的 RGB，按颜色搜图更符合人眼直觉；
   - **向量分层加速**：`segments` 存 **256 维 int8 量化向量** 常驻内存做毫秒级粗排，只对 Top-K 候选读取 `segment_vec768`（768 维 fp16）重排。

---

## 4. 端侧 AI 引擎与扩展桥接协议（v0.2 接入 X 收藏的关键底座）

### 4.1 端侧 AI 模型矩阵（来自内嵌 `catalog` 清单）

| 任务 | Refto 选用的开源模型/框架 | 体积 / 备注 | `astudio` 怎么借鉴 |
| :--- | :--- | :--- | :--- |
| **图文文字识别 (OCR)** | Apple 原生 **Vision** (`vision.ocr` / `doc.ocr`) | 0 MB 额外下载，系统自带 | **v0.1 立即白嫖**：Swift 直接调 `VNRecognizeTextRequest`，中英混排极快 |
| **跨模态语义搜图/音/视频** | `mlx-community/embeddinggemma-2-8bit` | ~1.27 GB，支持 100+ 语言 | **v0.2/v0.3 可选**：接 MLX 或轻量 CLIP 向量检索 |
| **图像理解与自动标签** | `Qwen3.5-2B-4bit` / `Gemma-4-E4B-it-4bit` | 1.75 GB / 5.18 GB | 后台空闲时跑描述与标签建议 |
| **音视频转写与字幕对齐** | `Qwen3-ASR-0.6B-4bit` + `ForcedAligner` | 713 MB + 976 MB | 按需后置 |

### 4.2 浏览器扩展 & X（Twitter）同步黑科技（`127.0.0.1:41617`）

通过分析 `Refto Extension.appex` 中的 `background.js` 与 `x-tap.js`，Refto 和浏览器协作极其干净：
1. **零配置本地自动配对**：桌面端监听 `127.0.0.1:41617`，浏览器首次连接调用 `POST /v1/pair` 弹窗确认后拿到 Bearer Token，后续走 `/v1/status`、`/v1/folders`、`/v1/items`、`/v1/collect/sync`。
2. **X（Twitter）收藏同步的绝妙做法（`x-tap.js`）**：
   - Refto **没有调 X 付费 API，也没有自己发爬虫请求**；
   - 它在 `x.com` 的 `MAIN` 世界注入 8KB 的 `x-tap.js`，Hook `XMLHttpRequest.prototype` 和 `window.fetch`，**被动拦截**浏览器自己请求的 GraphQL 响应（`Bookmarks`、`BookmarkFolderTimeline`、`Likes`、`TweetDetail`）；
   - 同时读取响应头里的 `x-rate-limit-remaining`，扩展侧慢速平滑滚动书签页即可全量/增量同步推文全文、高清原图、视频/GIF 链接与引用帖，触发限流立即暂停，安全又稳定！

---

## 5. 映射到 `astudio` 的「去强迫症」极简复刻路线

结合秋老师之前拍板的 **Swift 原生路线 A** 与 **v0.2 再接 X 同步（选项 2）**，小鱼建议 **绝不照搬 Refto 的复杂大而全**，而是只复刻它最爽的 **20% 核心灵魂**（刚好解决 80% 日常痛点）：

| 模块 | Refto 原版（太重，容易诱发强迫症） | `astudio` 精简复刻版（Swift + SwiftUI + DynamicNotchKit） |
| :--- | :--- | :--- |
| **技术壳子** | Go + purego 自研 `mygo` + 单独编译 Swift AI 子进程 | **纯 Swift + SwiftUI 单工程**（界面、刘海、Vision OCR、FileManager 全在一个进程里，开发维护最省心） |
| **存储解耦** | `.actlib` 库 + 12 张表 + 双向 JSON Sidecar | **单文件夹自包含**：首次启动选定任意文件夹（随时可切换），内部只放 **`astudio.sqlite`**（4 张核心表：`items`、`tags`、`item_tags`、`items_fts`）+ **`files/YYYY-MM/`** + 可选 `item.json` sidecar |
| **刘海交互** | Drop + 截图 + 录屏 + 语音 + 盯梢文件夹 + 行/流切换 + 27 个音效 | **v0.1 聚焦核心闭环**：① 拖图片/文件/文本进刘海即收容；② 点刘海或快捷键展开轻量货架（最近条目 + 搜索框 + 往外拖拽复用 + 一键打开主库） |
| **主窗口 UI** | 10 种类型、智能文件夹、堆叠、画板、12 个处理工具、多级设置 | **v0.1 极简三要素**：① 极简左侧边栏（全部 / 未打标 / 常用标签 / 库目录切换）；② **瀑布流网格**（支持拖拽出图、悬停看摘要、空格 `Space` Quick Look 大图）；③ **右侧轻检查器**（备注/Prompt 一键复制 + 标签 + 来源 URL） |
| **AI & 搜索** | 8 个本地 MLX/CoreML 模型（几个 G 下载） | **v0.1 零下载启动**：直接白嫖系统 **Apple Vision OCR**（自动识别图片里的文字）+ SQLite **FTS5 CJK bigram 中文搜字**，搜文件名/Prompt/标签/图中文字毫秒命中；**v0.2** 再加 `127.0.0.1` 接口与 `x-tap` 式 X 书签脚本同步！ |

### 下一步待秋老师确认

静态逆向（`Craft Anything` Deep Mode）与运行态像素测量（`cua-driver`）均已闭环，核心交互尺寸与设计 Token 已完整锁定（展开刘海 `680 × 252 pt` / 含耳翼 `692 pt` / 底部圆角 `26 pt` / 悬停 `200 ms` / 无刘海药丸 `60 × 5 pt` / 主窗 `1100 × 720 pt` / 侧栏 `200 pt` / 检查器左起 `x=780` 高 `652 pt`）。

接下来秋老师可以拍板：
1. **直接进入「初始化项目」**：按规范在 `/Volumes/Tree/AI-related/projects/astudio` 创建 SwiftPM 工程（Pure Swift + SwiftUI + `DynamicNotchKit` + SQLite），先做出最小可运行闭环：**首次目录引导 → 顶部刘海药丸/悬停展开（`~680×252pt` 精简版）→ 拖放收容 + 瀑布流浏览**；
2. 或先**删减/微调**上面测量出的任意 UI 尺寸或控件清单，确认好最终设计后再初始化写代码！
