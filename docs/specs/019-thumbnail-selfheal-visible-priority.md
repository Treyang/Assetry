# 019 缩略图自愈、可见优先与卡片媒体降级

**状态**：已拍板（2026-12-10），实现中
**关联**：`docs/architecture.md` 4.5/11.2、`docs/specs/018-pond-ui-overhaul-pace-triage-ai-hybrid.md`

## 背景（2026-12-10 真实库只读核查）

- 真实 Hub 库 285 项 `thumb_status='ready'`，其中 98 项的缩略图文件不存在，全部集中在旧 V3 库导入挂载（`legacy_library`，原 `/Volumes/Tree/test`）：导入只搬了条目行（含 ready 状态），没搬 thumbs 文件，且旧 id≠新 id。
- 后果：`thumbDisplayPath` 只看状态不验文件 → 门面照常下发地址 → 媒体代理 404（非图片类）→ 前端破图占位（如「60·网页·中文」卡）。
- 状态机只要 ready 就不重排（队列只领 pending），无自愈校验，幽灵状态永久卡死。

## 设计（A+C+2+3+1，借鉴 Pond v2.10.0 的模式而非代码）

### A 后台自愈（core）

- 新增 `RepairMissingThumbs()`：可写库打开时逐项核对 `ready` 且在缩略图范围内的条目，其最终缩略图文件缺失 → 批量回退 `pending` 并同步内存状态一并失效一次缓存；随后既有泵队列自动重生成。只读/失联/未挂载时跳过。
- 调用点与既有 `ResetInterruptedThumb()` 并列：Hub/单库加载处（DB 已开、条目未载入阶段同样生效，靠 DB 扫描）与 UI onLibraryBound；顺序为先重置 processing、再修复缺失，之后照常 pump。
- 范围口径与领取 SQL 一致：`kind NOT IN (link,note) AND rel_path<>''`，或 link 且带 poster；删除行不算。

### C 前端体面降级（Pond onBroken 模式）

- `useHeldImage` 增加加载失败状态并对外暴露；消费端（画廊 HeldCardImage、帖子流、分诊、重温条、检查器、相似素材）失败时：图片类回退原图 mediaUrl，其余切文档占位；不再显示浏览器破图图标。
- 判据用真实解码失败（`img.decode()` 拒绝），250ms 超时强制切换的既有防闪语义不变。

### 2 可见优先调度

- 门面新增 `SetThumbPriority(uids)`（主线程串行）：前端把当前可见区卡片封面 uid 按序上报（防抖），core 在领取时先按该顺序取 pending，再按 created_at。
- 仅影响领取顺序，不动状态机与 pace 节流；列表为空时行为与今日一致。

### 3 视频悬停播

- 门面组 DTO 增加首个视频成员的 mediaUrl（`hoverVideoUrl`，无则空）；画廊卡面：封面为视频或组内有视频时，悬停播原视频（静音循环），离开暂停并回到静帧/poster；尊重减少动态与 pace 动效暂停。
- 悬停播放失败只禁本次悬停，不换卡面（hoverOnly 语义同 Pond）。

### 1 富占位

- 文本/笔记卡无图时先渲染正文节选（TextPreview 模式，门面下发截断的 previewText）。
- 文档占位面改大字标签面（径向渐变底 + 扩展名纸片标签，字号随卡自适应），替代现有小图标+标题堆叠。

## 不做

- 不引入 sharp/Electron 管线（保持 `CGO_ENABLED=0` 与零新增依赖）；生成仍走 Swift QL + 图标回退。
- 不搬 Pond 的 Save 多文件 kind 模型、3D/EPUB 富预览、宽度分桶（本地单机收益低）。
- 不迁移旧库 thumbs 文件（自愈重生成替代，旧库目录可独立存废）。

## 实施补充（乙，2026-12-10 追加拍板）

- 真机反馈：QL 方图当文本/代码卡面时文字小、被固定比例框裁切、内容不居中。故 text/code 类有正文节选时直接以节选为卡面（画廊与分诊卡同口径），不再用 QL 方图；QL 图保留给检查器详情。
- 节选来源：note 类用内存 Note；text/code 类经 `LibraryStore.TextExcerpts` 在分页（`paginateGroups`）与分组构建（`buildGroupsForItems`）时批量填充（SQL `substr(body,1,4096)` 限长、门面截断 600 rune），无正文则回落 QL 图。
- 真机二轮反馈修正：检查器堆叠层原用 Grid 使图片按自然宽度撑大轨道被裁切，改绝对定位填充；根因延伸核查发现检查器/分诊/重温/相似四处内层图片均在同文件子组件内渲染，父级作用域样式无法命中（图片按自然尺寸溢出被裁），统一改 `:deep()` 穿透；画廊非图片类 QL 图改 contain 居中完整显示，节选卡避让徽标/菜单区并加底部渐隐、方形框多显几行。

## 验收

1. core 单测：ready 缺文件→pending 且重生成 ready；ready 文件在→不动；只读→跳过；note/link 无 poster 不误伤。
2. 前端单测/类型检查通过；降级与悬停逻辑以纯函数用例覆盖关键分支。
3. `./scripts/verify.sh` 全绿。
4. 真机复核：重启后 98 项幽灵卡逐张补图（同卡对比截图）；可见区卡优先出图；视频卡悬停可播、离开回静帧。
