# 009 · 本地桥接动态端口 + 统一帖子卡片、内容摘要标题与详情页重构

- 创建：2026-12-03 ｜ 最近更新：2026-12-03
- 状态：已完成（两轮独立审查阻塞项全部清零，待秋老师复验合入 `main`）（2026-12-03 秋老师全选推荐：1→U1、2→C1、3→N1；BE-1/BE-2/FE 与两轮 DeepSeek 审查 5 条阻塞项及残余边界均已彻底根治）
- 关联：`docs/architecture.md`（第六、七节）、`docs/specs/004-browser-bridge-x-bookmark-sync.md`、`docs/specs/008-masonry-fluid-and-x-single-card.md`
- 约束：保持 `CGO_ENABLED=0`、零新增第三方 Go/Swift/npm 依赖、零 SQLite 表结构迁移（保持 V2）、零新增扩展权限

---

## 一、问题诊断（基于 2026-12-03 真机截图与源码核查）

1. **固定端口 41627 冲突导致桥接瘫痪（截图一）**
   - `internal/core/bridge/server.go:139-155` 硬绑定 `127.0.0.1:41627`，被旧进程/多开调试实例或其他本机程序占用时直接报错「本地桥接端口 41627 被占用，浏览器扩展暂不可用」。
2. **竖长图与无图帖子画廊观感割裂（截图二、截图三）**
   - `internal/ui/artwork.go:179` 仅写 `ui.Image(c, bmp).Size(width, height)`，未指定 `.Fit(ui.Cover)`，默认走 `ui.Contain`，导致竖长图在卡片左右留下大面积尴尬白边（截图二）。
   - 无图 X 帖子（纯文字 / 视频）调用 `drawLinkPreviewArtwork` / `drawTypographicQuoteArtwork`，直接在封面区堆砌 `x.com` + `@handle` + 截断正文（截图三），与图片帖子割裂，且和「正文放在右侧详情页」的信息层级冲突。
3. **帖子标题无信息量 + 卡片底栏多余「有字」标（截图二、截图三）**
   - 扩展与 `internal/core/external_ingest.go:997-1006` 把标题命名为 `X-<handle>-<tweet_id>`（如 `X-nozmen-212781831...`），用户完全看不懂帖子讲什么。
   - `internal/ui/mainwindow.go:669-673` 卡片底栏右下角渲染的「有字」小标对画廊浏览无必要干扰，应删除。
4. **右侧详情页预览框写死 `152 pt` 且缺少专属帖子内容区**
   - `internal/ui/mainwindow.go:852` 写死 `Height(152)`，长图被压扁、宽图上下留空，未能按图片真实比例自适应呈现。
   - 帖子作者、正文与引用混在 96 pt 小高度的「备注」输入框里，阅读困难。

---

## 二、总体设计方案

### 模块 A：本地桥接动态端口 + 浏览器扩展自动发现

#### 1. 桌面端动态端口分配（`internal/core/bridge/`、`internal/ui/bridge_wiring.go`）
- **候选端口区间**：`DefaultPortStart = 41627`、`DefaultPortEnd = 41646`（共 20 个端口，优先仍从 `41627` 起步，无缝兼容既有配对）。
- **两档启动模式**：
  - **默认动态模式**（未设置 `ASSETRY_BRIDGE_PORT` 且 `Options.Port == 0`）：按 `41627..41646` 顺序尝试 `net.Listen("tcp", "127.0.0.1:<p>")`；遇到端口被占自动顺延至下一个空闲端口；若 20 个候选端口全满，最终回退到 `127.0.0.1:0` 由操作系统分配空闲端口（保证永不因端口冲突导致桥接瘫痪）。
  - **显式锁定模式**（设置了 `ASSETRY_BRIDGE_PORT` 或 `Options.Port > 0`）：严格绑定该指定端口，被占仍返回明确错误（保留测试和高级用户的确定性）。
- **运行时状态记录**：启动成功后将 `{"port": actualPort, "pid": os.Getpid(), "started_at": ...}` 原子写入 `os.UserConfigDir()/assetry/bridge-runtime.json`（目录 `0700`、文件 `0600`，绝不写入资产库目录）；`Stop()` 时若文件中的 `pid` 与当前进程一致则删除，方便诊断与后续本地 MCP 发现。
- **提示与安全边界不变**：
  - 动态拿到可用端口后不再弹「端口被占用」横幅；
  - 只监听 `127.0.0.1`，`hostAllowed` 严格按当前实际监听 `actualPort` 校验，不放宽 `Origin` / CORS / Bearer 鉴权 / 限流规则。

#### 2. 浏览器扩展零配置自动发现（`browser-extension/background.js`、`popup.html`、`popup.js`）
- **零新增权限**：`manifest.json` 已有 `http://127.0.0.1/*`，权限清单完全不动。
- **端口发现流程 `discoverBridgePort(options)`**：
  1. 先对当前记忆端口（默认 `41627`）发 `GET /v1/health`（超时 `800ms`）；若返回 `{app: "assetry", protocol: "v1"}` 直接复用。
  2. 未命中时，并发探测候选区间 `41627..41646`（每端口 `GET /v1/health`，超时 `600ms`，本机回环实测通常 `< 40ms` 全量返回）。
  3. 若发现多个 `assetry` 实例：当本地已有配对 token 时，并发查命中端口的 `GET /v1/status`，按「鉴权通过且 `library_status === "ready"` > 鉴权通过 > 首个合法实例」择优；无 token 时取首个合法实例。
  4. 发现新端口后自动写入 `chrome.storage.local` 的 `assetry_port` 并通知弹窗更新。
- **无感自动重试**：`checkBridgeStatus`、`pairWithDesktop`、`clip`、`x/bookmarks/check`、`x/bookmarks/sync` 在遇到连接失败（`status === 0` 或非 assetry 服务）且用户未开启「锁定手动端口」时，自动触发 1 次端口发现并用新端口重试。
- **弹窗交互**：副标题展示当前实际连接端口（如 `库：灵感库 · :41628`）；端口栏增加「自动检测」按钮，保留手动输入端口覆盖（适配 `ASSETRY_BRIDGE_PORT` 或极端 OS 随机端口）。

---

### 模块 B：统一帖子卡片呈现 + 删除「有字」标

#### 1. 帖子识别与统一视觉结构
- **适用范围**：所有 X 帖子组卡（`strings.HasPrefix(group.Key, "x:")` 或 `ExternalSource == "x_bookmark"`），以及所有图片卡的铺满裁剪修复。
- **统一两段式杂志画廊卡**：`上部满幅视觉封面区（零白边） + 底部固定两行信息栏（内容摘要标题 + 标签行）`。

#### 2. 上部视觉封面区（解决截图二白边与截图三文字堆砌）
- **有图卡片（含单图/多图 X 帖子 & 所有本地图片）**：
  - 封面图统一使用 **`ui.Image(c, bmp).Size(cardW, previewH).Fit(ui.Cover)`**，彻底消除左右/上下白边！
  - **智能焦点锚定**（借助 `mygo/ui` 原生 `.ObjectPosition(x, y)`）：
    - 当图片本身是竖长图（`bmpW/bmpH < 0.72`，如长网页截图/信息图）时，锚定顶部偏上 `ObjectPosition(0.5, 0.08)`，优先露出海报/网页头部主题而非腰部空白；
    - 常规图（横图/方图/标准竖图）居中 `ObjectPosition(0.5, 0.5)`。
  - 瀑布流画廊卡片高度钳制微调：图片卡高宽比钳制在 `[0.72, 1.50]`（`previewH ∈ [136, 260]`），视觉紧凑协调；无图帖子统一采用干净的 `4:3` 黄金比例（`ar = 1.32`），与邻近图片卡视觉重量一致。
- **无图帖子（纯文字推文 / 无本地封面图的视频推文）—— 彻底去掉正文堆砌**：
  - **不再在画廊卡片封面区塞整段正文！**（完整帖子正文全部移到右侧详情页阅读。）
  - 统一使用「帖子视觉封面卡面」（待拍板风格 U1 / U2）：
    - **风格 U1（推荐 · 暖纸极简引号/播放封面）**：
      - 纯文字帖：暖纸微妙渐变底面 + 左上角精致 `X 帖子` 小徽标与作者 `@handle` + 中央留白展示轻量排版引号装饰与「1 句高可读精炼导语（最多 2 行，与底栏标题互补或展示作者+字数徽标）」；
      - 视频帖：暖炭黑渐变画幅 + 左上角 `X 视频` 与 `@handle` + 居中简洁圆角播放三角徽标；
    - **风格 U2（更克制 · 纯图标视觉封面）**：
      - 封面区完全不放正文文字，纯文字帖用暖纸底面 + 居中轻量文章线条图标 + `@handle`，视频帖用暖炭黑底面 + 居中播放三角图标 + `@handle`，全部内容信息收敛到底栏摘要标题与右侧详情页。
- **角标与悬停层**：
  - 右上角常驻：多图显示 `1/N`（如 `1/10`），含视频显示 `视频`；
  - 悬停态：左上角类型/来源角标（X 帖子显示 `X 帖子`，其余按 `Kind.ShortLabel()`），右下角 `复制` / `预览`；
  - **底栏删除【有字】UI**：移除 `internal/ui/mainwindow.go:669-673` 的 `有字` 标签（OCR 功能和右侧详情页「图中文字」区块保持完整不变，仅去掉画廊卡片上的视觉噪音）。

---

### 模块 C：帖子内容总结标题（新入库 + 旧库零迁移同步生效）

#### 1. 确定性离线摘要算法 `SummarizeXPostTitle(input)`（纯 Go + 扩展侧同步）
- **输入来源优先级**：
  1. 原帖清洗后正文（剥离 `Author (@handle)` 头部、孤立 `https://t.co/...` 短链、行首多余装饰符号、`--- 引用 ... ---` 分隔块及连续换行空白）；
  2. 若原帖无实质文字（例如纯转发/纯配图），取被引用推文清洗后正文；
  3. 若仍为空，取封面图 `alt_text`；
  4. 若仍为空且组内已有 OCR 识别结果（如截图二长图里的 `Form in focus. Apple`），展示层取 OCR 首行有效标题作为摘要兜底；
  5. 最终兜底：`@handle 的图片帖` / `@handle 的视频帖` / `@handle 的帖子`（绝不出现 `X-nozmen-212781831...` 这种带长数字 ID 的机器名）。
- **断句与长度规则**：
  - 优先提取第一句完整语义（遇到换行、`。`、`！`、`？`、英文 `. ` / `! ` / `? ` 等自然收口；如果首句过短 `< 6` 字且有第二句，合并衔接）；
  - 目标长度：**中文为主 18~28 字 / 英文为主约 42 字符**，超出按字词边界截断并补 `…`（不劈断英文单词或 emoji UTF-8 序列）。

#### 2. 新入库与旧库双层生效（零表结构迁移）
- **新入库**：
  - `external_ingest.go` 保持磁盘落盘文件名安全短名（`X-<handle>-<tid>-1.png`），但数据库 `items.name` 写入总结标题（FTS5 索引同步受益，搜摘要词立刻命中！）；
  - `external_meta` 补存可选字段 `text`（纯推文正文，截断保 ≤ 16KB 预算），与既有 `author_name`/`author_handle`/`quoted_tweet` 一同保留结构化原文。
- **旧库历史数据自动焕新**：
  - 新增纯函数 `IsAutoGeneratedXTitle(title string) bool`（匹配 `^X-[^-]+-\d+(?:-\d+)?(?:\.[a-zA-Z0-9]+)?$`）；
  - 新增纯函数 `DisplayTitleForGroup(group core.ItemGroup) string`：若封面 `Title` 是机器生成的旧 `X-...` 名字，自动按上述摘要规则实时派生可读标题；一旦用户在右侧详情页手动修改过标题，立刻以用户手改标题为准！
  - **效果**：秋老师无需重导现有测试库，升级打开瞬间全库旧 X 书签全部换上人类可读的内容总结标题！

---

### 模块 D：右侧栏详情页重构（帖子内容专属呈现 + 图片自适应原比例）

#### 1. 详情页图片预览框按真实比例自适应（`internal/ui/mainwindow.go`）
- **替换写死 `Height(152)`**：
  - 新增纯函数 `computeInspectorPreviewHeight(previewW float32, aspectRatio float32, hasVisualMedia bool) float32`：
    - 宽高比来源优先级：`bmp.Size()` 真实像素比 > `activeMember.PixelWidth / PixelHeight` > `activeMember.AspectRatio`；
    - 目标高度 `h = previewW / ar`，按舒适边界钳制在 **`[110, 420]` pt**（`previewW ≈ 268 pt`）：
      - 16:9 横图 → `~151 pt`（完整贴合，无上下空边）；
      - 4:3 图 → `~201 pt`；
      - 1:1 方图 → `268 pt`；
      - 9:16 竖图 → `420 pt`（高占比看清画面）；
      - 极端超长图（如 1:4 网页长图）→ 钳制在 `420 pt` 并完整 `ui.Contain` 展示 + 轻微柔和衬底，悬停/底部「预览」一键进 Quick Look 看高清全貌。
    - 多图组点下方横排缩略图切图时，预览窗口高度随当前选中的图片比例实时自适应。
- **无图帖子（纯文字 / 无本地图视频帖）**：
  - 详情页顶部**不再渲染 `152 pt` 假图占位框**，改为紧凑的「帖子来源头卡」（约 `56 pt` 高：X 标志 + 作者名 `@handle` + 原帖「打开 ↗」/「视频」标识），把空间留给正文阅读！

#### 2. 右侧详情页专属「帖子内容」区块
- **解析器 `ParseExternalPost(item AssetItem) ExternalPostContent`**（`internal/core/post_content.go`）：
  - 新条目直接从 `external_meta`（`author_name`、`author_handle`、`text`、`quoted_tweet`）获取结构化字段；
  - 老条目自动解析 `Note` / `Body`（兼容 `formatTweetNote` 格式：`Author (@handle)\n\n正文\n\n--- 引用 @q ---\n引用正文`）。
- **详情页信息流顺序（针对 X 帖子）**：
  1. 自适应比例图片预览区 + 多图缩略图切换条（或无图时的紧凑帖子头卡）
  2. **标题**（单行输入框，默认显示摘要标题，支持随时手改覆盖）
  3. **帖子内容**（全新阅读卡片，自动撑高、支持 `Selectable()` 划词选中、右上角「复制正文」按钮）：
     - 作者名 + `@handle` + 发布时间
     - 完整帖子正文（保留换行段落）
     - 若含引用推文：内嵌带左竖线的引用卡片块（引用作者 + 引用正文 + 链接）
  4. **个人备注**（待拍板细节 3：默认折叠/独立留空供写心得，还是合并带「编辑原文」开关）
  5. **标签**（整组同步）
  6. **来源链接**（复制 + 打开 ↗）
  7. **图中文字**（有图片时保留 OCR 全组展示、复制与重试）
  8. **信息**（类型、尺寸、大小、保存时间）+ 固定底部操作栏

---

## 三、已拍板的 3 处细节（2026-12-03 秋老师全选推荐）

1. **无图帖子（纯文字 / 无封面视频）在画廊卡片的封面视觉风格** → **已定 U1**：暖纸/暗炭质感封面，顶部轻量 `X · @作者`，纯文字帖中央留白放 1 句高雅排版微摘录（最多 2 行，清爽不拥挤），视频帖居中放简洁播放三角图标；底栏统一显示摘要标题 + 标签。
2. **画廊图片卡的铺满策略（超长图）** → **已定 C1**：画廊卡片统一 `Cover` 满幅铺满（彻底消灭左右白边），竖长图智能锚定顶部偏上（优先露出标题头部），点击选中在右侧详情页按真实比例完整看全图，或按 `Space` 进 Quick Look，不额外叠「长图」角标保持画面干净。
3. **右侧详情页「帖子内容」与「备注」的关系** → **已定 N1**：对 X 帖子默认呈现精排只读「帖子内容」卡片（作者 + 完整正文 + 引用 + 一键复制），右上角带「编辑」按钮可按需切换编辑正文并同步全组；不再额外摆一个重复内容的备注框。

### BE ↔ FE 锁定公共契约（Stage 2 遵守）

- `internal/core/bridge`：
  - 常量 `DefaultPortStart = 41627`、`DefaultPortEnd = 41646`（`DefaultPort = DefaultPortStart`）；
  - `Options.Port == 0` 且未设 `ASSETRY_BRIDGE_PORT` 时动态在 `[DefaultPortStart, DefaultPortEnd]` 顺延监听，全满回退 `127.0.0.1:0`；显式设置端口（`Options.Port > 0` 或 `ASSETRY_BRIDGE_PORT`）严格绑定不换端口；
  - 新增 `ResolvePortFromEnv() (port int, explicit bool, err error)`（未设环境变量返回 `(0, false, nil)` 表示走动态区间；设置有效端口返回 `(p, true, nil)`；保留 `PortFromEnv()` 兼容既有测试）；
  - 新增 `Options.RuntimePortPath string` 与 `DefaultRuntimePortPath() (string, error)`：记录 `bridge-runtime.json`（含 `port`/`pid`/`started_at`），`Stop()` 时仅在 `pid` 匹配时清理，绝不写资产库目录。
- `internal/core`（新增 `internal/core/post_content.go`）：
  - `type ExternalPostContent struct { IsPost bool; AuthorName string; AuthorHandle string; Text string; QuotedAuthor string; QuotedText string; QuotedURL string; PublishedAt string; AltText string }`
  - `func IsXPostItem(item AssetItem) bool` / `func IsXPostGroup(group ItemGroup) bool`
  - `func ParseExternalPost(item AssetItem) ExternalPostContent` / `func ParseGroupPost(group ItemGroup) ExternalPostContent`
  - `func IsAutoGeneratedXTitle(title string) bool`
  - `func SummarizeXPostTitle(post ExternalPostContent, ocrFallback string, kind AssetKind, hasVideo bool, imageCount int) string`
  - `func DisplayTitleForGroup(group ItemGroup) string`
  - `AssetItem` 补充从 `external_meta` 解析的轻量只读字段（不改表结构）：`ExternalAuthorName`、`ExternalAuthorHandle`、`ExternalPostText`、`ExternalQuotedAuthor`、`ExternalQuotedText`、`ExternalQuotedURL`、`ExternalPublishedAt`、`ExternalAltText`。

---

## 四、dev-relay 执行路由与并行分流规划（拍板后启动）

- **Stage 2 执行模型**：按秋老师指定使用 **`magpie` (`claudeAgent`) · `aws-quick/smart[1m]`**，思考档位 **`effort: "max"`**（`thinking: true`），采用 **2 个隔离 Git Worktree 并行槽位**（接口契约已完全解耦）：

| 槽位 | 通道与模型 | 隔离 Worktree 职责与文件白名单 |
|---|---|---|
| **BE · 动态端口 + 扩展自动发现 + 帖子内容解析与摘要标题** | `magpie` · `aws-quick/smart[1m]` (`effort: "max"`) | `internal/core/bridge/server.go`、`wire.go`、`runtime_port.go`（新增）、`server_test.go`；`internal/core/models.go`、`sqlite_repo.go`、`external_ingest.go`、`item_groups.go`、`post_content.go`（新增）、`post_content_test.go`（新增）、`external_ingest_test.go`、`item_groups_test.go`；`browser-extension/background.js`、`popup.html`、`popup.js`；`test/extension/background.test.cjs` |
| **FE · 统一帖子卡片 + Cover 铺满 + 删「有字」+ 详情页重构** | `magpie` · `aws-quick/smart[1m]` (`effort: "max"`) | `internal/ui/bridge_wiring.go`、`bridge_wiring_test.go`、`artwork.go`、`cardpresent.go`、`mainwindow.go`、`notch.go`、`layout_test.go`、`mainwindow_test.go`、`artwork_test.go`（或新增单测） |
| **Stage 4 · 独立代码审查（只读冷启动，跨家族）** | `pi` / `magpie-codex` 跨家族旗舰模型（或 `antigravity` 冷启动） | 审全量 diff：重点核查动态端口安全边界（Host/Origin/回环/无库目录污染）、旧库兼容性、瀑布流与详情页布局数值、无死锁/无空转 |

> 依赖处理：因 FE 会调用 BE 新增的 `core.DisplayTitleForGroup`、`core.ParseExternalPost` 与 `bridge.DefaultPortStart/End`，总控会在分流前先锁定精确的函数签名，或按 **BE 先合入集成分支 → FE 基于集成分支开发** 顺序推进，零接口错配、零返工！

---

## 五、验收标准（Exit Criteria）

- [ ] **动态端口**：先用测试/占位监听占住 `127.0.0.1:41627`，再启动 `assetry` → 自动落到 `41628` 且无「桥接不可用」横幅；扩展单测验证 41627 不可达时自动发现 `41628`、保存端口并成功完成 health/status/sync；显式 `ASSETRY_BRIDGE_PORT` 冲突时仍报明确错误。
- [ ] **统一帖子卡片与去白边**：竖长图（如 300×1200）在画廊卡片以 `Cover` 满幅渲染、无左右白边；无图 X 帖子（纯文字/视频）使用统一封面样式，不堆砌杂乱正文；画廊卡片上完全无「有字」UI。
- [ ] **内容总结标题**：新同步与旧库已有 `X-<handle>-<tid>` 推文均显示精炼内容总结标题；用户手改标题后以手改标题为准。
- [ ] **右侧详情页**：展示专属「帖子内容」区块（作者、正文、引用、一键复制）；图片预览窗口随图片真实比例自适应高度（16:9 横图 vs 1:1 方图 vs 9:16 竖图高度按比例变化且钳制在 `[110, 420]` pt），多图切图时实时适配。
- [ ] **全量自检 + 真机视觉验证**：`./scripts/verify.sh` 10 步全绿（含 Go 单测、Swift 单测、扩展 `node --test`、权限守卫、core 界面守卫）；实跑 `./bin/assetry` 截图复验画廊长图卡片、无图帖子卡片、摘要标题、详情页自适应预览与动态端口切换。
