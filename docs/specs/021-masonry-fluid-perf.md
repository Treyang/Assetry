# 021 瀑布流丝滑度与画廊全链路性能优化

- 创建：2026-12-13 ｜ 最近更新：2026-12-13
- 状态：已完成（2026-12-13 两轮跨模型独立只读复审清零，`verify.sh` 全绿并合入 `main`）
- 关联：`docs/architecture.md`、`docs/specs/018-pond-ui-overhaul-pace-triage-ai-hybrid.md`、`docs/specs/020-ui-alignment-hover-rich-preview.md`

## 要做什么

让主窗口「全部 / 文件夹」画廊（瀑布流为主，覆盖等格、等高、列表）在数千条素材下触控板滚动跟手不掉帧、选中卡片展开右侧检查器时不逐帧抖动、后台静默生成缩略图或识别文字时不打断用户滑动，且长时间来回滚动不会越用越占内存。

## 一、双盲诊断与源码核实结论

经总控与只读盲写顾问（Claude Opus 5.5）双盲交叉核验源码，确认当前瓶颈集中在 **4 组互相放大的前端与缓存问题**（后端 `facade` 检索与无锁 `MediaSnapshot` 在 `016`/`017` 已优化至亚毫秒级，非当前主因）：

### P0（直接导致卡顿、内存泄漏或滚动打断）

1. **高清解码队列永久死锁 + DOM 引用持续泄漏 + 首帧双解**
   - `frontend/src/composables/useHeldImage.ts:23-72`：`enqueueDecode` 在 `running` 未满 3 时直接写入 `running`，而 `pump()` 只从 `pending` 领任务，导致前 3 个 key 永远占坑、队列从第 1 张起永久不执行；且 `task` Map 与 `dropped` 数组对未执行/被丢弃的任务永不删除，闭包持续钉住 `HTMLImageElement` 造成 Detached DOM 泄漏。
   - `frontend/src/components/GalleryView.vue:315-326`：每次渲染都经内联 `ref` 回调向该死锁队列投递 `upgradeToHd`，且未校验 `cover.kind === 'image'`。实际上 `ocr-helper/Sources/AssetryOCRCore/ThumbnailGenerator.swift:7-8` 已生成 `512pt @ 2x = 1024px` 缩略图，远超卡片最大宽度（`264pt @ 2x = 528px`），卡片本身根本不需要解码数倍大的原图。
   - `frontend/src/composables/useHeldImage.ts:88-138`：`watch(source, ..., { immediate: true })` 在 DOM `<img>` 已挂载 `heldSrc` 的同时另起 `new Image().decode()` 对同一地址双解，且 `onBeforeUnmount` 未中断在途加载。
2. **滚动每帧全组件重渲染 + 模板 $O(V^2)$ + 冗余重算**
   - `frontend/src/components/GalleryView.vue:150-153`：每个 rAF 都写 `scrollTop` 触发 `visible` 与整组件全量 re-render；`:343-366` 缺少 `v-memo`；`:346` 对每张卡调用 `visible.some(...)` 造成每帧 $O(V^2)$ 扫描（V=400 时 ~16 万次比较）；单卡内 `blurHashUrl`（含同步 Canvas PNG 编码）、`coverThumbUrl`、`selectedIds.has`、`formatTimeShort`（`new Date()`）、`tags.slice().map().join()` 重复执行；`:135` 每帧拼接全体可见 ID 串并上报已就绪卡片。
   - `frontend/src/components/GalleryView.vue:90-112`：`layoutData` 读取 `prevColumnCount` 后由 `watch` 回写，导致列数变动必连算两遍；输入/输出多轮 `.map()` 每帧新建 ~3N 包装对象。
3. **后台队列事件风暴 + 强写 `scrollTop` 打断惯性滚动**
   - `internal/ui/app.go:571, 619, 692, 844, 881`：`ocr`/`thumb`/`ai:summary`/`visual`/`embeddings` 每完成 1 条即推送 `assetry:changed`。
   - `frontend/src/App.vue:703-706`：忽略已传回的 `reason` 参数，统一 120ms 防抖后并发拉取 4 路 IPC（`refreshBootstrap`、`searchNow('refresh')`、`refreshBridge`、`refreshPlugins`），按已载总条数重拉全部分页并整体替换 `groups.value`，随后 `restoreAnchor`（`:384`）直接改写 `scroller.scrollTop`，硬生生打断 macOS 原生触控板惯性滚动。
4. **未就绪缩略图永久毒化浏览器缓存（总控补充核实）**
   - `internal/facade/facade.go:804-806` 在 `ThumbPath` 为空时仍对图片下发 `assetry-media://thumb/<uid>?v=<ver>`；`internal/facade/media_handler.go:51-54, 138-145` 回落原图时仍按 `?v=` 打上 `Cache-Control: private, max-age=31536000, immutable`；而 `internal/core/thumb_queue.go:248, 293` 只在 `claimThumbJob` 升版本、`CompleteThumb` 写 `ready` 时未升版本——导致刚导入的原图被 WKWebView 缓存永久当作缩略图锁死 1 年。

### P1（放大 P0 开销与交互抖动）

1. **`groups` 深响应式代理**：`frontend/src/App.vue:71` 对上千个 `ItemGroupDTO` 做深 `ref` 代理（已 grep 核实全仓无原地修改 `groups.value[i]` 字段，可安全改 `shallowRef`）。
2. **选中首卡展开检查器未冻结布局**：`frontend/src/App.vue:536` 仅监听 `[sidebarOpen, inspectorEnabled]` 而漏了 `showInspector`，导致空选点击首卡滑出右栏的 200ms 动画期间瀑布流逐帧全量重排十余次。
3. **拖拽调节宽度缺少 rAF 合并**：`GalleryView.vue:191-197` 的 `ResizeObserver` 未合并到帧周期。

### P2（合成层与细节开销，按阶段 D 实测收益决定去留）

1. `.media-blurhash` 常驻 `filter: blur(12px) saturate(1.1)` + `scale(1.15)`，主图加载完未卸载；32×32 小图拉伸本身已柔化，主图覆盖后底图仍消耗离线合成。
2. `.badge` 上的 `backdrop-filter: blur(8px)`（`016` 曾移除、`018` 回流）。
3. 虚拟化已接管的 `<img>` 仍挂 `loading="lazy"`；卡片未设 `contain: layout style paint`。
4. `:where(*) { corner-shape: superellipse(1.25); }` 全树选择器范围过宽。

---

## 二、分阶段实施方案

所有阶段遵循奥卡姆剃刀原则，保持 `CGO_ENABLED=0`、SQLite 表结构零改动、前端仅 `vue` 单运行时依赖：

### 阶段 A：止血清理与精确修 bug（最小改动、确定正收益）
- **删除死锁高清队列**：移除 `GalleryView.vue` 的 `upgradeToHd` / `hd-ready` / 内联 `ref` 回调，以及 `useHeldImage.ts` 中仅服务于它的 `createHdDecodeQueue` / `hdDecodeQueue` / `enqueueDecode` / `completeDecode`（同步清理 `pond-ds.test.ts` 中对应的纯死代码用例）。
- **修 `useHeldImage` 首帧双解与卸载残留**：初次挂载当 `heldSrc === source` 且 DOM `<img>` 已加载时不再额外创建重复 `Image()`；卸载时中止未完成解码引用。
- **补检查器滑出冻结**：`App.vue:536` 将 `showInspector` 纳入 `freezeLayoutForTransition()` 监听，消除点击首卡展开检查器时的逐帧重排抖动。
- **修缩略图缓存毒化（Go 侧最小 2 处，≤15 行）**：`media_handler.go` 在 `route == "thumb"` 回落原图时返回 `Cache-Control: no-store`（仅命中真实 `ThumbPath` 等正式媒体才返 `immutable`）；`thumb_queue.go` `CompleteThumb` 成功写 `ready` 时调用 `s.bumpItemRevision(job.ItemID)`，确保缩略图就绪后前端切到轻量 JPEG。

### 阶段 B：滚动分档、`v-memo` 与布局去冗余
- **滚动按 150px 分档**：在 `frontend/src/utils/virtualLayout.ts` 新增纯函数 `scrollBand(scrollTop, step = 150)`（小于 `VIRTUAL_BUFFER_PX=600`，保留 ≥450px 上下缓冲防露白），`visible` 仅在档位变化时重算。
- **视图模型缓存 + `v-memo`**：利用 `WeakMap<ItemGroupDTO, CardVM>` 一次性预计算卡片展示字段（`thumbUrl`、`blurUrl`、`title`、`foot`、`timeLabel`、`mediaHeight`、`baseColor`），`<article>` 加 `v-memo` 覆盖 `[item, selected, focusable, hoverKey, broken, gridView, showCardTitles]`；`focusId` 改为独立 `computed` 消除 $O(V^2)$。
- **可见区上报收敛**：可见 ID 签名改用 `band + 首尾 id`，且优先只上报尚未就绪（或缺失缩略图）的条目。
- **布局去冗余**：`prevColumnCount` 改普通变量在 `computed` 内读写消除二次布局计算；输出仅映射一次；`ResizeObserver` 非冻结分支合并进 rAF。

### 阶段 C：后台刷新分流、滚动延后与结构共享
- **按 `reason` 分流与滚动退让**：新增纯函数模块 `frontend/src/utils/refreshPolicy.ts`。后台派生类 reason（`thumb`/`ocr`/`visual`/`embeddings`/`ai:summary`）走首尾节流（默认 1000ms），且只刷新搜索结果（不连带拉 `refreshBridge`/`refreshPlugins`）；若距最后一次 `scroll` 事件不足 300ms，则延后至滚动空闲后再刷新，严禁在惯性滚动中强写 `scrollTop`。用户主动操作类（`ingest`/`line:*`/`notch:*`/`mount:scan` 等）维持 120ms 即时响应。
- **结构共享 + `shallowRef`**：在 `App.vue` 新增纯函数 `reuseUnchanged(prev, next)`（基于 `groupKey` 对比封面与成员受控字段集，未变组沿用旧对象引用），并将 `groups` 改为 `shallowRef<ItemGroupDTO[]>`。

### 阶段 D：合成层轻量化（以实机对比测量为准，有效才保留）
- `.media-blurhash` 移除 `filter: blur(12px)` 与 `scale(1.15)`，主图 `load` 成功后隐藏/卸载占位层；
- `.badge` 移除 `backdrop-filter: blur(8px)`；
- 卡片 `<img>` 去掉多余 `loading="lazy"`；`.asset-card` 增加 `contain: layout style paint`；将 `corner-shape` 收窄到明确卡片容器类。

---

## 三、边界与规则

- **数据与外观一致**：`v-memo` 必须包含选中态、焦点、悬停态（视频/HTML/音频）、破图态、`gridView` 与 `showCardTitles`，确保视图切换与交互响应无陈旧残留。
- **禁止原地改写 `shallowRef`**：`groups.value` 元素视作不可变快照，禁止直接赋值 `groups.value[i].xxx = ...`。
- **实时性边界**：仅后台派生队列刷新允许节流与滚动延后；删除、撤回、手动入库、刘海操作与挂载变更必须即时刷新，不得延迟导致"删了还在"。
- **架构与依赖守卫**：前端运行时保持仅 `vue` 单依赖；后端保持 `CGO_ENABLED=0` 与 R1–R7/pace 守卫；不改动 SQLite 表结构与历史迁移；AOCI 仅总控在 Stage 5 统一调用 `aoci_maintain` 对齐。

## 四、不做什么

- 不重生成或批量缩小现有资产库缩略图规格（避免影响检查器放大清晰度与引发全库重算）。
- 不引入第三方虚拟滚动库、OffscreenCanvas 或 Web Worker 布局。
- 本轮不改 Go 后端 `MediaSnapshot` 重建逻辑与 Swift Helper 进程池拆池，待阶段 A–D 实测后按需另立任务。
- `CollectionsFeed`、`TriageDeckView` 本轮保持复用 `useHeldImage` 行为不变，不扩大改面。

## 五、什么算做完（三层量化验收目标）

1. **自动化测试与基准（`node --test test/frontend/` + `go test`）**
   - [x] 新增 `test/frontend/gallery-smoothness.test.ts`：`scrollBand` 200 步随机属性测试、`reuseUnchanged` 引用等价与 18 字段变更检测、`refreshPolicy` 1000ms 节流与 300ms 滚动退让、`createHeldImageController` 首帧零双解/覆盖中止/卸载中止/旧 URL 免疫、`layoutGallery` 性能回归（`N=3,000 <= 3 ms`、`N=10,000 <= 8 ms`）。
   - [x] Go 侧补 `TestMediaThumbFallbackNotCachedImmutable`（回落 `no-store`）与 `TestS5CompleteThumbBumpsMediaVersionBeforeReady`（`ready` 升版本）单测；重跑 `BenchmarkPerfBaseline` / `BenchmarkSearchPage` 确认零回退。
   - [x] `./scripts/verify.sh` 全量绿灯（11/11 步 + `vue-tsc --noEmit` + 前端仅 `vue` 守卫 + `-race` + R1–R7 守卫，前端 `test/frontend/` 68/68 通过）。
2. **真实运行态与 GUI 验收（隔离 `HOME` 321 项混合样本库，Apple M4）**
   - [x] 隔离 `HOME` 实机启动、全量扫描生成 321 条缩略图与 `item_visual`、`cua-driver` 连续滚动与点击首卡展开检查器（3 列切 2 列无跳动/破图/重影）、顶部刘海触发及 `com.apple.screencapture` 逐字一致验证通过。
   - [ ] 诚实缺口：3,000 卡长会话 rAF 帧间隔直方图与 WebContent 进程 RSS 3 轮连滚未做独立埋点采集（由 `layoutGallery` N=3,000/10,000 自动化基准、200 步 `scrollBand` 与 321 项实机滚动视觉验证覆盖）。
3. **跨模型审查与文档对齐**
   - [x] 经 `magpie-codex / group/kimi-k3.1-pro (xhigh)` 两轮只读独立复审（Round 1 报 2 阻塞 + 4 建议，已于 `b7a18dc` 全数修毕；Round 2 复审 `Blocking: 0`）。
   - [x] 更新 `docs/progress.md`、`docs/architecture.md`，并完成 `aoci_maintain` 对齐。

---

## 六、已拍板决策（Plan Gate）

1. **高清队列与首帧双解（选 1A）**：直接删除死锁 `hdDecodeQueue` 与画廊 `upgradeToHd`，并修复 `useHeldImage` 首帧双解与卸载清理。
2. **后台刷新节流参数（选 2A）**：后台派生类 `reason`（`thumb`/`ocr`/`visual`/`embeddings`/`ai:summary`）节流 `1000ms` + 滚动期间延后 `300ms`；用户操作保持 `120ms` 即时响应。
3. **Go 侧缓存毒化修复（选 3A）**：纳入阶段 A 修复——`media_handler.go` 回落原图时返回 `Cache-Control: no-store`，`thumb_queue.go` `CompleteThumb` 写 `ready` 时升 `itemRevision`。
