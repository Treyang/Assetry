# 界面状态移出 core（纯搬迁）

- 创建：2026-12-01 ｜ 最近更新：2026-12-01
- 状态：已完成（2026-12-02，工程前置第 ① 步，见 `docs/vision-and-architecture.md` 6.2）

## 要做什么

秋老师使用时看不到任何变化。代码层面让 `internal/core` 不再保存刘海、主窗、提示条和卡片外观这些界面状态，只负责库、条目、检索、OCR / 缩略图队列、对账、删除撤回与备份。这样后面的 005（入库移到后台）、MCP 增删改查和拆包都有干净的落点，界面换实现时 core 不用跟着改。

## 现状（2026-12-01 实测）

`LibraryStore`（[store.go:77](/Volumes/Tree/AI-related/projects/assetry/internal/core/store.go)）与 `AssetItem`（[models.go:166](/Volumes/Tree/AI-related/projects/assetry/internal/core/models.go)）混入了以下界面状态（core 非测试代码中的出现次数）：

| 类别 | 字段 / 方法 | core 出现次数 |
|---|---|---|
| 刘海状态机 | `NotchState`、`NotchPresentationState`、`NotchStateKind`、`IsNotchPinned`、`IsNotchSearchExpanded`、`IsNotchQuickTextOpen`、`ExpandNotch`、`CollapseNotchIfUnpinned`、`ForceCollapseNotch`、`EnterNotchDropTarget`、`ExitNotchDropTarget`、`ToggleNotchPin`、`DismissOrganizeToast`、`ActiveOrganizeItem` | 约 50 |
| 提示文案 | `MainBannerToast`（72）、`bannerUndoToast`（17）、`NotchStatusHint`（23）、`CanUndoFromBanner` | 约 110 |
| 主窗视图 | `SelectedItemID`、`QuickLookItemID`、`IsInspectorVisible`、`IsSidebarCollapsed`、`SearchQuery`、`NotchSearchQuery`、`NotchFilterUntagged`、`SidebarFilter`（当前选择）、`SelectedItem()`、`QuickLookItem()`、`FilteredItems()`、`NotchFilteredItems()` | 约 65 |
| 原型演练 | `AnomalyMode`、`PrototypeAnomalyMode`、`relinkedInAnomalyIDs`、`ApplyAnomalyMode`、`Items()` 中的演练投影 | 约 35 |
| 卡片外观 | `MockVisualStyle`、`AccentHex`、`DimensionsText`、`FileSizeText`、`accentForKind`、`styleForKind` | 约 70 |

基线：`CGO_ENABLED=0 go test ./internal/...` 全绿；`internal/core` + `internal/ui` 共 177 个 `func Test`；`verify.sh` 第 3 步只跑 `./internal/core/...`，`internal/ui` 测试未纳入。

## 边界与规则

1. **搬到 `internal/ui`**：上表五类全部移出 core，放进 `internal/ui` 的视图状态（如 `viewstate.go` 中的 `ViewState`）与卡片展示函数（如 `cardpresent.go`）。刘海状态机的全部迁移规则原样搬过去。
2. **core 改为接收参数、返回结果**：
   - 检索：core 提供显式查询，如 `FilterItems(q ItemQuery) []AssetItem`（`ItemQuery{Text, Filter, UntaggedOnly}`）与 `ItemByID(id) (AssetItem, bool)`；当前搜索词、筛选、选中项由 UI 保存后作为参数传入。筛选条件类型可以留在 core 作为查询参数。
   - 提示：core 不再写提示文案字段，改为通过注入的小接口发通知，如 `Notifier.Notice(Notice{Channel, Kind, Text})`；`Channel` 区分主窗 / 刘海，`Kind` 至少区分「删除成功（可撤回）」「错误」「普通信息」「撤回结果」，足以让 UI 原样复现现有的 3 秒自动关闭、「撤回」按钮显示条件（`CanUndoFromBanner` 逻辑搬到 UI）与刘海错误时从投放态回到展开态。未注入时用空实现，不得 panic。
   - 收容后弹整理小条、撤回刚收容后回到展开态等刘海迁移：core 只返回结果，由 UI 决定状态迁移。
   - 现有 `fromNotch bool` 参数可以保留，只用来选择通知的 `Channel`。
3. **卡片外观改由 UI 计算**：core 的 `AssetItem` 只保留事实字段；UI 需要的原始数据缺什么补什么（如 `SizeBytes`、像素宽高、正文字数、外部来源 `ExternalSource`），格式化文字、配色、视觉样式全部在 UI 计算。`AspectRatio` 属于图片事实，可以留在 core。
4. **原型演练投影搬到 UI**：演练模式作为 UI 对 core 条目列表的展示投影，演练期间的「已重新关联」记录随之搬走；core 不再知道演练模式。
5. **行为完全不变**：
   - 所有用户可见文案逐字不变（含标点与全角符号）。
   - 刘海状态迁移、整理小条、删除撤回栈、提示条 3 秒自动关闭及其令牌防误关、`Cmd+Z`、in_place 删除二次确认、桥接写库后的刷新与队列调度全部保持现状。
   - SQLite 写入与状态变更仍只在主线程；不改线程模型。
6. **测试**：
   - 不删除测试；断言界面状态的测试随代码搬到 `internal/ui`，断言内容不变。
   - core 测试改用记录型 `Notifier` 断言通知文案，文案比对保持逐字相等。
   - **严禁放宽断言、注释报错或跳过测试**；`func Test` 总数不少于 177。
   - 新增测试覆盖：刘海状态机迁移表、`CanUndoFromBanner` 显示条件、卡片展示函数对每种 `kind` 的输出与搬迁前一致（可用搬迁前的输出作为期望值）。
7. **守卫**：`scripts/verify.sh`
   - 第 3 步改为 `go test -v ./internal/...`，把 UI 测试纳入。
   - 新增一步：`internal/core` 下非 `_test.go` 文件出现以下任一标识即失败：`NotchState`、`NotchPresentationState`、`IsNotchPinned`、`IsNotchSearchExpanded`、`IsNotchQuickTextOpen`、`NotchStatusHint`、`MainBannerToast`、`bannerUndoToast`、`SelectedItemID`、`QuickLookItemID`、`IsInspectorVisible`、`IsSidebarCollapsed`、`MockVisualStyle`、`AccentHex`、`DimensionsText`、`FileSizeText`、`AnomalyMode`。
   - 步骤编号与提示文案同步更新。

## 不做什么

- 不做 005、不按领域拆包、不加 `uid`、不改 SQLite 表结构与迁移、不新增第三方依赖。
- 不改桥接协议、扩展、`ocr-helper/`。
- 不改界面外观与交互，不顺手修 M4 / M6 等既有瑕疵。
- 库会话与引导相关字段（`ShowOnboardingWindow`、`OnboardingErrorMessage`、`PendingNonEmptyConfirmPath`、`PendingNonEmptyItemCount`、`DisconnectedPathText`、`RecentLocations`、`CorruptState`）本轮留在 core，在第 ③ 步拆包时随「库会话」用例一起处理；本 spec 的守卫不检查它们。

## 什么算做完

- [x] `./scripts/verify.sh` 全绿（含新增守卫与 UI 测试），贴真实输出；`func Test` 总数 ≥ 177（实际 192，core+ui；含 bridge 共 230）。
- [x] `git grep` 证明守卫列出的标识已不在 `internal/core` 非测试代码中。
- [x] 文案逐字不变：core+ui 生产代码中文（含全角标点）字符串字面量集合搬迁前后完全一致（745 个，无差异）；重复次数差异均来自合并到 `cardpresent.go` 的同一条渲染逻辑，见交付报告。
- [x] 本地实际启动 `./bin/assetry`（`--onboarding --expand-notch`）核查：`--check` 健康自检通过，隔离 HOME 启动后引导窗、主窗、刘海三窗均创建（窗口尺寸由 `--onboarding-size-check` 自检确认为 560×410）；屏幕锁定无法截图，改用真实 `mygo/ui` 渲染器逐视图断言关键文案与控件。
- [x] 更新 `docs/architecture.md`（模块说明表：StorageCore 不再持有界面状态，UI 持有视图状态；4.8 线程与 UI 边界补 Notifier）与 `docs/progress.md`；本 spec 状态改为「已完成」。
- [ ] 3 步手测清单：① 拖一张图到刘海 → 出现整理小条 → 撤回刚收容；② 主窗搜两个汉字 → 选中卡片 → `Space` Quick Look；③ 删除一张托管图 → 提示条出现「撤回」→ 3 秒后提示消失 → `Cmd+Z` 恢复。（本轮未做：机器屏幕处于锁定状态，无法进行真实鼠标拖放与键盘手测，留待秋老师解锁后执行。）

## 关键决策备注

- 2026-12-01：工程前置顺序定为「界面状态移出 core → 005 → 拆包 + V3 `uid`」——先做纯搬迁，现有测试即可证明行为未变；若先做 005，约 2300 行新代码会继续堆进 `store.go`。
- 2026-12-02：独立审查（Pi DeepSeek）后记录三处细微对齐口径：① 无效拖放时顶部面板统一从投放态回展开态，避免钉住时卡死在虚线框；② 卡片视觉样式与缺像素时的规格文字统一按「重开库后的稳定口径」计算，不再保留收容瞬间与重开库不一致的历史行为。
