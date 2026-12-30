# 017 · 性能手感收口、插件标准 v1、Tendedero 挂线刘海与零 TCC 截屏接管

- 创建：2026-12-10 ｜ 最近更新：2026-12-10
- 状态：**已完成（已合入 `main`，跨模型复审与隔离真机复测全绿）**
- 关联文档：`docs/architecture.md` · `docs/progress.md` · `docs/vision-and-architecture.md` · `docs/specs/016-v2-perf-slim-overhaul.md`

---

## 要做什么

把 `assetry` 在 016 单轨高性能底座之上，分 **4 个独立可合入里程碑** 推进成「每天高频使用、能直接接棒取代本机 Tendedero、且具备标准化插件生态」的个人资产工作台：

1. **M1（性能深挖 + 016 日常手感收口）**：把 Swift OCR/缩略图改为常驻进程池消除冷启开销，组卡查询做到 O(1) 缓存，前端画廊/帖子流升级真分页与自适应虚拟挂载；同时恢复小型文本目录与文档工作台的实时文件监听，补齐 Markdown 渲染预览、检查器双向血缘跳转与智能视图持久化收口。
2. **M2（插件标准规范 v1 + Host SDK + 官方样板插件）**：重新建立安全、统一、零污染的轻量 Web 插件标准（`manifest.json` + 静态资源包 + `Untrusted` 沙箱 `WebView` + 标准化 `window.assetry` Host SDK），一次性定义 4 类标准扩展点与双层数据契约，并用官方样板插件「快捷便签」跑通全链路验真。
3. **M3（Tendedero 形态挂线刘海 + 居中常驻入口 + 迷你浮窗）**：保持原生 Metal 渲染底座，完整对齐本机 Tendedero 的挂线 UI、收展动效与丝滑交互，采用「左区 Pin ｜ 中央常驻入口 ｜ 右区最新流」同线中轴锚定排布；支持 `S / M / L` 三档尺寸 × 4 套皮肤的逐标签独立覆写，内置入口与外部插件复用同一描述符；轻量入口点击就地弹出池化迷你 `WebView` 浮窗。
4. **M4（零 TCC 截屏接管，直接接棒 Tendedero）**：应用启动自动接管 macOS 截屏落盘目录至 `~/assetry/screenshots/`（原始资料层），实时完成尾字节完整性校验并自动挂入挂线右区；具备首次 Tendedero 冲突提醒、比较后无损还原、崩溃残留自愈与独立 CLI 还原兜底。

```mermaid
flowchart TD
    FE["frontend/ Vue 3 主窗（受信）"] -->|"BindAs IPC"| FA["internal/facade（主线程写 + 无锁 MediaSnapshot）"]
    Notch["internal/ui · 原生 Metal 挂线刘海 + 迷你浮窗池 + 文件监听"] --> FA
    Notch --> Core["internal/core（LibraryStore · SQLite V5 · 零新增迁移）"]
    FA -->|"RunOnMain"| Core
    Plugin["internal/plugin（新）· manifest / 权限 / KV / 静态协议 / RPC"] -.->|"HostBackend 窄接口"| FA
    PluginPage["插件页（Untrusted 独立 WebView，禁 iframe 嵌主窗）"] -->|"assetry-plugin://<id>/__host/v1/rpc"| Plugin
    Plugin -->|"EmitPage 事件"| PluginPage
    Capture["internal/core/capture（新）· screencapture 接管 / 锁文件 / 尾字节校验"] -.->|"纯函数 + 窄接口"| Core
    Core -.->|"--serve NDJSON 常驻进程池"| Helper["ocr-helper（Swift 6）"]
```

上图说明：新增的 `internal/plugin` 与 `internal/core/capture` 均不直接持有 `LibraryStore` 或 SQLite 连接，分别通过窄接口与 `facade` / `ui` 接线；所有 SQLite 写入维持单主线程铁律，全仓保持 `CGO_ENABLED=0` 与 SQLite V5 零表结构变更（`idx_item_relations_to` 已在 V4 就位）。

---

## 边界与规则

### 零、全阶段工程红线（逐阶段核验）
- **依赖边界**：保持 `CGO_ENABLED=0` 纯 Go、零新增 Go / SwiftPM 依赖；前端维持最小 5 依赖（如需新增必先单列征得同意）。
- **包依赖守卫**：`scripts/verify.sh` 新增 **R6**（`internal/plugin` 禁止引入 `internal/core` 根包、`internal/facade`、`mygo/ui`、SQLite）、**R7**（`internal/core/capture` 禁止引入 SQLite/`schema`/`mygo/ui`）、**iframe 安全守卫**（`frontend/src` 严禁出现 `assetry-plugin:`）、**UI 状态守卫**（`NotchLine`/`TileStyle`/`DismissedUIDs` 等标识严禁进入 `internal/core`）。
- **数据边界**：V1–V5 历史迁移冻结；挂载目录绝对零污染；库数据严禁写入 `~/Library/Application Support`（该目录仅存本机偏好、挂线展示状态与系统截屏接管锁文件；插件私有 KV 随库放 `~/assetry/.assetry/plugin-data/<id>/`）。

---

### 一、M1 · 性能优化（A1–A3）+ 日常手感补完（B1–B3）

1. **A1 · Swift OCR / 缩略图 Helper 常驻长连接**：
   - `ocr-helper` 保留现有单次调用模式（向后兼容），新增 `--serve` 常驻模式：启动先输出握手行 `{"proto":2,"status":"ready","pid":N}`，随后从 stdin 逐行读 NDJSON（新增关联 `id`，原有字段名保持不变），单进程串行执行并逐行写 stdout；stdin 遇 EOF 立即 `exit(0)` 防孤儿进程。
   - Go 侧 `internal/core/ocrhelper` 新增 `Pool`（实现现有 `OCRClient` 接口，调用点零改动）：默认 2 槽位并发（上限 4），单次超时沿用 30s（超时强杀该槽位进程并按 `id` 丢弃迟到行），空闲 60s 自动退出、单进程累计 500 次请求自动轮换防内存累积，stderr 独立排空保底 4 KiB 诊断；遇到不认 `--serve`（退出码 2）或握手失败时显式降级回单次 `exec` 模式并记录日志与通知，应用退出时 `Pool.Close()` 先关 stdin 等待 2s 后强杀。
2. **A2 · `LibraryStore` 组卡视图 O(1) 缓存**：
   - 在 `internal/core` 中按 `readRevision` 惰性维护 `groupIndex`（`keyByID` + 已排序 `membersIdx`），直接遍历零拷贝 `ReadItemsView()`，复用 `model` 纯函数排序与封面选定规则；`GroupMemberIDs`、`GroupForItem` 与 `expandBatchItemIDs` 降至 O(k)（k 为单组成员数，零全库深拷贝）。
   - 用 200 步随机操作属性测试（增删改、打标、移动、撤回）逐帧对拍暴力 `model.GroupItems`，锁死缓存一致性。
3. **A3 · 前端真分页加载与视口自适应虚拟挂载**：
   - `facade.SearchRequest` 新增 `Offset`（默认 0），`SearchResponse` 新增 `Revision`（字符串防精度截断）与 `NextOffset`（无下一页返回 `-1`）；缓存键剥离 `Limit`/`Offset`，按 `(revision, 查询条件)` 缓存完整分组与统计，翻页仅切片构建当前页 DTO（默认每页 300 组，单页上限 1000）。
   - 前端滚动距底部 ≤ 2 视口高度自动续载；后台变更导致 `revision` 变化时，按「锚点 `uid` + 相对视口偏移」无缝恢复滚动位置防跳动。
   - `GalleryView` 与 `CollectionsFeed` 移除硬顶 `.slice(0, 40)`，按 `clamp(ceil((viewportH + 2*buffer) / minCardH) * columns * 1.5, 40, 400)` 自适应上限，且按列做 `y` 坐标二分查找（O(cols·log n)）。
4. **B1 · 恢复实时文件监听**：
   - `internal/ui/mount_watch.go` 接回 `mygo.WatchFiles`：对在线、非隐藏且满足 `core.IsSmallTextMount` 的文本/日记挂载开启防抖（300ms）递归监听（全局上限 8 个，遇 `ErrWatchLimit` 或离线自动回退聚焦扫描）。
   - 文档工作台打开单文件时绑定单文件监听，带 500ms 自写回声抑制（保存后同 mtime 忽略）；外部改写时无草稿自动刷新、有未保存草稿立即弹出三元组冲突横幅。
5. **B2 · 文档工作台 Markdown 预览 + 检查器双向血缘**：
   - `DocsWorkbench.vue` 顶栏新增「编辑 ｜ 分屏 ｜ 预览」切换（只读目录默认预览，超 256 KB 文件仅手动切预览渲染一次，常规防抖 150ms）；优先在 M1 首日验证复用 `mygo/ui/markdown/parser` 输出白名单 AST 交 Vue `h()` 渲染（结构化零 XSS），若 parser AST 未导出则无缝采用纯 TS 零依赖安全渲染器。原始 HTML 降级纯文本，远程图默认不加载，库内相对图经 `assetry-media://` 解析，相对 `.md` 链接支持工作台内跳转。
   - `facade.buildDetail` 补齐 `DerivedLinks []RelationLinkDTO`（读取 `RelationsForUID` 第二个返回值，直接命中 V4 既有索引 `idx_item_relations_to`）；`InspectorPanel.vue` 同栏展示「来源」与「衍生与转存」，缺失目标置灰不可点，点击统一经 `jump-to-item` 跨空间定位。
6. **B3 · 智能视图持久化收口与文档刷新**：
   - 补齐 `UIPreferences.SmartViews` 缺失字段（`scope / platform / scopePinned / relPath / createdAt`）与限额（名称 ≤ 40 字，上限 100 条），`PreferencesDTO` 透出并新增 `SaveSmartViews` 窄接口。
   - 前端首启执行一次性无损合并迁移（后端优先，写入后端确认成功后才清理 `localStorage` 并落迁移标记，失败则保留本地并提示）。同步刷新 `docs/progress.md` 与 `016` 合入状态。

---

### 二、M2 · 插件标准规范 v1 + Host SDK + 官方「快捷便签」

内置扩展共用主窗明暗、强调色和字号。日记默认顶部周历，下方铺满正文，可切月、年；待办和统计按需展开，切日先保存，失败留在原日。保留旧正文、卡片、天气、标签和拖图。便签板保留置顶、颜色、编辑与写入收件箱，挂线小窗保留自动保存。

1. **目录布局与生命周期**：
   - 内置插件经 `go:embed` 打包（与外部插件走同一套 `Untrusted` 沙箱与 SDK）；用户外部插件放 `~/assetry/.assetry/plugins/<id>/`（目录名须严格等于 `manifest.id`，`Lstat` 拒符号链接，单插件 ≤ 20 MB / ≤ 500 文件）；宿主私有数据托管在 `~/assetry/.assetry/plugin-data/<id>/{grant.json, kv.json, owned.json}`。
   - 新发现的外部插件默认停用，首次启用或版本升级新增权限时弹出权限确认卡（复用桥接配对确认交互）；卸载走系统废纸篓，默认保留已生成的用户正式资产文件不动。
2. **`manifest.json`（`manifestVersion: 1`）与权限白名单**：
   - 校验字段：`manifestVersion`、`id`（`^[a-z0-9]+(\.[a-z0-9-]+){1,4}$`，兼作协议 host）、`name`、`version`（SemVer）、`minHostVersion`、`permissions`、`assetsWrite`（声明 `assets:write` 时必填 `targets` 与 `kinds`）、`contributes`（4 类扩展点每类每插件 ≤ 4 个，所有 `page` 必须在插件目录内）。
   - v1 权限全集：`kv:own`（私有 KV）、`assets:read`（检索每页 ≤ 100、读详情与文本 ≤ 1 MiB、无绝对路径泄漏）、`assets:write`（仅可在白名单目标目录新建文件，仅可更新宿主 `owned.json` 记录的己方条目且强制三元组基线防冲突，禁止删除）、`notch:badge`（更新己方挂线入口角标与 L 档摘要/进度）。v1 明确不开放网络权限、剪贴板、删除与批量改写。
3. **4 类标准扩展点 + 严格沙箱隔离**：
   - 扩展点：`notchEntries`（挂线常驻入口，与内置入口共用 `NotchEntryDescriptor`）、`sidebarPages`（主窗侧栏页）、`mountViews`（文件夹 1 对多视图，绑定落本机/库配置零污染目录）、`inspectorSections`（检查器底部折叠扩展卡）。
   - **安全红线**：所有插件页强制 `PageOptions{Untrusted: true, Session: 独立 Session, ContentRules: 拦截 http/https/ws/assetry-app/assetry-media}` + 严格 CSP（`default-src 'self'; object-src 'none'; frame-ancestors 'none'`）；**严禁通过 `<iframe>` 将插件页嵌入受信 Vue 3 主窗**。
   - **主窗插件区载体（待拍板项 #1）**：主窗升级为 Content 型窗口，原生布局承载「受信 Vue `ui.WebView` + 复用 Untrusted 插件槽 `ui.WebView`」（Vue 上报槽位矩形，原生层精准贴位），切走 30s 导航 `about:blank`、5 分钟销毁回收。
4. **标准化 Host SDK（`window.assetry`）与双层存储**：
   - 同源加载 `/__host/sdk.js`，RPC 统一走 `POST assetry-plugin://<id>/__host/v1/rpc`（上限 2 MiB，限流 50 rps / 突发 100）；handler 强制校验 `CallerPage(ctx)` 登记身份与 URL host 一致，防跨插件伪造写请求；媒体经同源 `/__media/{item|thumb}/<uid>` 验 `assets:read` 后无锁复用 `MediaSnapshot`；宿主通过 `Event.EmitPage` 推送主题/上下文/可见性变更。
   - 双层数据契约：私有 KV 限额单插件 ≤ 1 MiB / ≤ 1000 键 / 单值 ≤ 64 KiB，采用每插件互斥锁 + `appconfig` 原子写 + `revision` CAS 事务（`transact` 全有或全无），损坏时保留 `.corrupt-<ts>` 留证；用户可见文件走 005 异步收容管线回主线程提交，成功后同回调追加 `owned.json`（无跨层事务，推荐先 `createText` 再 `kv.transact`）。
5. **官方样板插件「快捷便签（`dev.assetry.quicknote`）」**：
   - 挂线入口默认 `M` 档衣夹纸签（显示未沉淀便签计数角标），点击弹迷你浮窗即写即存（500ms 去抖写 KV）；侧栏「便签板」支持排序/颜色/置顶（验证 `kv.transact`）与一键「沉淀为资产」（写收件箱真实 `.md` 文件并可被主窗 FTS 检索，卸载插件原文件完好）。

---

### 三、M3 · Tendedero 形态挂线刘海 + 居中常驻入口 + 迷你浮窗

1. **视觉与交互基线（开工前 Spike）**：
   - 经秋老师确认后将 Tendedero（MIT）拉入已被 `.gitignore` 忽略的 `references/` 做只读动效参数审计，并录制本机 Tendedero 展开/挂卡/Pin/拖出/收起基线，仓库补齐 MIT `NOTICE` 署名并使用 `assetry` 原创命名与图标。
2. **窗口形态、透明穿透与全屏避让**：
   - 沿用 `Panel + layer 27 + NonactivatingPanel`；收起态维持紧致药丸热区，展开态窗口取三区内容包围盒，卡片间隙经动态 `setIgnoresMouseEvents` 穿透不遮下层窗口；物理刘海屏中轴锚定在刘海下沿，无刘海屏维持 84pt 药丸落位。
   - 全屏避让：通过 purego 调整 `collectionBehavior` 去除 `fullScreenAuxiliary`（备选兜底：`NSWorkspaceActiveSpaceDidChangeNotification` + `CGWindowListCopyWindowInfo` 前台全屏判定）。
3. **三区中轴锚定排布**：
   - `[ ← 左区 Pin 固定项 ]  │  [ 中轴常驻入口（居中固定，最多 6 个） ]  │  [ 右区最新截屏与临时流 → ]`
   - 溢出屏宽时外侧显示 `+N` 溢出口，点击跳主窗并带对应筛选；布局逻辑抽成纯函数 `internal/ui/line_layout.go` 方便无头单测。
4. **S / M / L × 4 皮肤标准化与逐项覆写**：
   - 尺寸：`S`（`32×32pt` 纯图标/微标）、`M`（`88×64pt` 图标+短标签/标准衣夹卡）、`L`（`168×72pt` 宽卡+实时摘要或进度条）。
   - 皮肤：`minimal`（极简图标）、`capsule`（胶囊徽章）、`clip-tag`（衣夹纸签）、`charcoal`（暖炭卡片），支持逐入口/Pin 项在设置页覆写尺寸、样式、强调色（合法 `#RRGGBB`）与拖拽排序；持久化入 `preferences.json` 的 `notch.line`（`pins ≤ 24`，`dismissed ≤ 500` 自动修剪）。
5. **点「×」只移出挂线 + 防误移安全拖出**：
   - 点「×」严格只写入 UI `dismissed` 列表，绝不调用 `DeleteItems` 或触碰磁盘文件（单测断言 core 零写入）；彻底删除走右键「移入废纸篓」（可 `Cmd+Z` / Toast 撤回），留精走一键「标精选/入藏」。
   - 原生拖出强制限制为 Copy 操作；若 `mygo` 拖出 API 无法锁死 Copy 防同卷移动，则拖出前先在 `.assetry/tmp/` 用 `clonefile` 零拷贝造临时副本再拖出副本，确保原文件永不被 Finder 移走。
6. **双槽池化迷你 `WebView` 浮窗**：
   - 维护 2 个懒创建的独立 Panel 浮窗槽：**受信槽**（承载内置入口 `assetry-app://app/#/mini/<entry>`）与 **Untrusted 槽**（承载插件 `mini` 浮窗），绝不混用；锚定在点击卡片正下方并防屏边溢出，按 `Esc` 或失焦收起前先发 `visibility:false` 落盘草稿（支持 Hold 钉住），隐藏 30s 跳 `about:blank`、5 分钟销毁回收。

---

### 四、M4 · 零 TCC 截屏接管（启动自动接棒 Tendedero）

截屏目录的既有和新增内容只在该目录浏览和检索，保留挂线和目录计数。全库、其他列表、推荐和精选树排除截屏。验收时用同名图片分别放入截屏和普通目录，确认总数、翻页、标签与搜索互不混入。

1. **接管与冲突保护**：
   - 内置受管截屏挂载目录 `~/assetry/screenshots/`（`default_tier = 'source'`，随 `MigrateHubDataDir` 同步切换）。
   - 启动接管前检测：① `NSWorkspace.runningApplications` 是否运行 `Tendedero`；② 当前 `com.apple.screencapture` 路径是否非默认/非 `~/Desktop`。若检测到 Tendedero 运行则**拒绝抢占**，弹友好提醒请用户先退出 Tendedero 后再点击接棒，防止双方退出时互相覆盖还原值。
   - 先在本机只读核验 `com.apple.screencapture` 实际生效键（`location` 及按运行时探测到的 `location-screenshot` / `location-screenrecording`），逐键记录 `{present, type, value}`（原不存在如实记 `absent`，还原时走 `defaults delete`）。
2. **崩溃残留自愈 + 比较后无损还原 + CLI 急救**：
   - 锁文件落 `~/Library/Application Support/assetry/screencapture-takeover.json`（`0700`/`0600` 原子写），记录 `pid / ours_path / original`。
   - **崩溃自愈（P0 铁律）**：启动发现旧 `pid` 已死且锁文件仍在时，直接沿用锁文件内的 `original` 作为用户原始设置，绝不把 `~/assetry/screenshots/` 重新快照覆盖原值；若发现用户在崩溃后已手改到其他路径，尊重用户新路径并清理锁文件。
   - **比较后还原**：正常退出与 `SIGINT/SIGTERM` 退出时，仅当系统当前值仍等于 `ours_path` 才执行还原，绝不覆盖运行期用户或他软手改的新值；额外提供设置页「立即还原」按钮与 CLI 逃生命令 `assetry --restore-screencapture`。
3. **实时入库、尾字节完整性校验与隐私过滤**：
   - `WatchFiles`（非递归 200ms 防抖）监听截屏目录并跳过点开头临时文件；纯 Go 校验 PNG（`IEND`）/ JPEG（`FFD9`）/ GIF（`3B`）/ WebP（RIFF 长度）/ HEIC & MOV & MP4（顶层 box 累加 + 视频 `moov`）+ 300ms 双 `stat` 稳定窗口，未写完则指数退避重试（30s 上限）；经 purego `getxattr` 读取 `kMDItemIsScreenCapture` 自动打 `#截图` 标签（非入库硬门槛），走窄接口 `RegisterMountFiles` 原地异步入库、触发 OCR 并挂上挂线右区。
   - 粘贴收容路径补齐 `IsSecureEventInputEnabled()` 与 `ConcealedType / TransientType / AutoGeneratedType` 隐私过滤（不做剪贴板历史监控）。

---

## 不做什么

- 不做在线插件商店、远程自动下载更新、数字签名分发市场与插件后台常驻页面；
- 不在 M2 开放插件网络权限（`net:*`）、本地子进程（T2）、删除或批量覆写他人文件的权限；
- 不做 SQLite V6 表结构变更，不把挂线展示状态写进 SQLite，不往任何用户挂载目录写配置/sidecar；
- 不做全盘剪贴板历史监控、不做自动过期清理截图（只保留手动废纸篓）、不做多显示器多挂线；
- 不提前合入本地 MCP 协议（仍按 `docs/architecture.md` 留待软件主体成型后单开 Spec）。

---

## 什么算做完（分阶段验收门禁）

- [x] **M1 验收**：`./scripts/verify.sh` 全绿 + `-race` 覆盖 `ocrhelper/core/facade/ui`；Apple M4 实测 `HelperColdVsWarm` `125.18 ms → 8.59 ms`（降幅 93%）、`GroupMemberIDs` `29.4 ns`（N=10k，1 alloc）/`AddTagToItems_100` `10.8 µs`、`SearchPage`（N=10k 单页 `116.3 µs`）；200 步分组属性测试通过；真机文档工作台外部改 `.md` 1s 内自动刷新/冲突条、MD 预览对齐、双向血缘跳转与智能视图无损迁移全过。
- [x] **M2 验收**：`verify.sh` 新增 R6 与 iframe 守卫全绿；`BenchmarkPluginKVReadRPC` `2.27 µs/op`；`internal/plugin` 单测覆盖 manifest 全部非法分支、路径穿越、跨插件伪造 RPC 403、角标冒号伪造拒载、错误路径脱敏、配额与 KV CAS 冲突、`owned.json` 越权拒绝；隔离真机跑通官方「快捷便签」便签板 → 一键沉淀 `.md` 主窗可搜 → 模态弹窗隐藏插件槽与关闭后自动恢复全链路。
- [x] **M3 验收**：`layoutLine` 纯函数单测覆盖三区排布与 `+N` 溢出、点叉路径断言 core 零写入、S/M/L × 4 皮肤覆写与持久化回归、双槽浮窗独立回收定时与解锁销毁；隔离真机核查挂线三区排布（宽至 `1014×196` 零裁切、零缺字形、悬停按钮完整、绳索不穿顶栏）、设置窗实时切换 S/M/L 与皮肤即时重绘、双槽迷你浮窗弹出与草稿保留、点「×」只移出挂线不删文件。
- [x] **M4 验收**：`verify.sh` 新增 R7 守卫全绿；单测覆盖快照/还原（含 `absent` 键）、先落锁后改偏好与崩溃三分支、比较后还原与多实例 PID 校验、6 格式截断尾字节与隐私粘贴过滤；隔离真机核查 Tendedero 冲突提示、`--restore-screencapture` CLI 逃生命令与宿主机 `com.apple.screencapture` 前后逐字一致零污染。
- [x] **每阶段收尾**：独立分支 `feat/017-perf-plugins-clothesline-capture` 经 Claude Opus 5.5（Kiro）跨模型审查清零 2 P1 + 10 P2 与 Gemini 4 Hydrogen（medium）两轮隔离真机复测 6/6 PASS，已同步更新 `docs/architecture.md` / `docs/progress.md` 并完成 AOCI 增量维护，已以快进方式合入 `main`（`7db35b7`）并删除特性分支。

---

## 关键决策备注（2026-12-10 秋老师已全票批准）

1. **M2 主窗插件区宿主形态**：采用 **方案 A**（主窗升级为 Content 型窗口，原生并排承载「受信 Vue `ui.WebView` + 复用 Untrusted 插件槽 `ui.WebView`」），从根源杜绝 `iframe` 越权风险，同时保持真正的侧栏内嵌体验。
2. **M3 Tendedero 对照审计**：已批准在 M3 开工前将 Tendedero（MIT）拉入 `.gitignore` 忽略的 `references/` 做只读动效参数审计，并补齐 MIT `NOTICE` 署名。
3. **M4 系统截屏生效方式**：先测零杀进程方案；若本机 macOS 26 实测改完 `com.apple.screencapture` 后必须刷新/重启 `SystemUIServer` 才会立即生效，已批准在接管与还原时执行。
