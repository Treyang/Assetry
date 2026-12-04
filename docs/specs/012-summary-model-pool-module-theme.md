# AI 完整标题与概要、多选参数模型池、原生调色盘与紧凑字号调节器
- 创建：2026-12-04 ｜ 最近更新：2026-12-04
- 状态：已完成（2026-12-04，分支 `feat/011-account-settings-models`）

## 要做什么

1. **修复并完善「AI 标题与概要」闭环**：一次模型调用同时生成「精炼标题（15~30 字）」与「完整概要（100~300 字要点或段落）」，输入自动带入组内图片 OCR 文字并按模型上下文窗口动态放宽正文长度、按模型输出预算放宽 `max_tokens`（避免思考模型被 200 token 截断）；概要写入 `external_meta.ai_summary` 并纳入 FTS5 检索；已总结帖子写入完成标记后，批量总结自动跳过不重复总结；帖子流卡片不展示多余 AI 成功/失败状态标，右侧详情检查器保留「AI 概要」正文、`↻` 纯图标重生成按钮（悬停显示精简提示、无冗余解释文字）与「AI 规则产出」卡片。
2. **模型多选池 + 下拉搜索一体 + 单模型详细参数**：在模型提供方内采用「搜索框 + 多选列表」一体式下拉选择器从 `/models` 列表同时勾选多个模型（保留手动添加自定义模型 ID 兜底）；为每个已选模型单独配置**上下文窗口、最大输出 Token、思考强度（默认/关闭/低/中/高/极高）、采样温度、别名与视觉支持**；下游「标题与概要」「内容蒸馏」「自定义规则」全部从已勾选并配好参数的模型池中挑选，请求时自动携带对应参数。
3. **外观调色盘与紧凑像素字号调节器**：在强调主色与窗口背景色设置栏分别加入原生调色盘（`ui.ColorWell`）支持可视化调色；将字号设置栏收敛为紧凑单行 `[ 13 ] px ⌄` 像素调节器（覆盖 `10~18px`）；分模块外观自定义延后至后续 UIform 阶段。

## 边界与规则

### 1. AI 标题与概要（修复 4 个根因）
- **结构化双产出**：`OpenAICompatClient` 实现 `AITitleSummaryClient.SummarizeTitleAndSummary`，要求模型输出 JSON `{"title": "...", "summary": "..."}`（容忍 Markdown 代码块包裹或退化为多行纯文本：首行作标题、余下作概要）；标题清洗上限放宽至中文 32 字 / 英文 18 词，概要保留完整段落/要点（上限 1200 字）。保留既有 `AIClient.SummarizeTitle` 接口与全部既有单测兼容。
- **完整输入与防截断**：`AISummaryInput` 增加 `OCRText`，队列领取任务时自动读取组内 `ocr_text` 文本；单字段输入上限按所选模型 `ContextWindow` 动态计算（32K→8000 字，128K→24000 字，上限 32000 字）；输出 `max_tokens` 使用模型配置（标题与概要最低保底 `1024`，思考模式下不截断）。
- **落库与检索**：标题未锁（`!TitleLocked`）时同步更新 `items.name` 与 `external_meta.ai_summary`、`ai_title_status="ready"`、`ai_title_model`；用户手动触发重新生成且标题已锁时，**只更新 `ai_summary`、绝不覆盖手改标题**；`buildItemFTSBody` 纳入 `AISummary` 与 `ai_outputs` 文本；写库前仍校验 `ExternalMetaMaxBytes`（16KB）与 CAS 原串。
- **界面真实可见**：
  - 收藏夹帖子流卡片（`feedview.go`）：有 `AISummary` 时优先展示「AI 概要」标签 + 最多 3 行概要预览，并展示轻量模型/状态标识；无概要时回退原帖摘录。
  - 右侧详情检查器（`mainwindow.go`）：新增「AI 概要」卡片（展示完整概要、生成模型、复制概要、重新生成/一键生成按钮与失败原因）和「AI 规则产出」卡片（展示该条目全部 `external_meta.ai_outputs` 条目，支持复制与删除单条产出）。

### 2. 模型多选池与单模型参数（`ai-config.json` v2 兼容扩展）
- **数据结构**：`AIProvider` 新增 `EnabledModels []AIEnabledModel`（`id`、`alias`、`context_window`、`max_output_tokens`、`reasoning_effort`、`temperature`、`supports_vision`）；读取旧版 v2（无 `enabled_models`）时自动把 `Features`/`Rules` 已引用的模型平滑补入对应提供方的 `EnabledModels`，零迁移成本、不改版本号（维持 `version: 2`）。
- **一体式下拉多选 + 搜索**：提供方内点击模型选择器弹出/展开带搜索框的多选列表，支持实时过滤、点击多选/取消勾选、查看已选数量与手动添加自定义模型 ID。
- **单模型参数透传**：`ResolveFeature` / `ResolveRuleConfig` 自动把对应 `AIEnabledModel` 的参数填充进 `AIConfig`；`OpenAICompatClient.chat` 透传 `max_tokens`、`temperature`（显式配置时）与 `reasoning_effort`（非空/非 `default`/非 `off` 时）。
- **下游统一从已选模型池挑选**：标题与概要、内容蒸馏、自定义规则均从所有提供方的 `EnabledModels` 合集中通过下拉搜索选择（标明提供方名称、模型名与上下文/思考强度摘要）。

### 3. 外观分模块独立自定义（`preferences.json` v1 兼容扩展）
- `AppearancePrefs` 新增 `Modules map[string]ModuleAppearancePrefs`（模块键：`sidebar`、`toolbar`、`materials`、`feed`、`inspector`、`settings`、`notch`）。
- 每个模块支持独立覆盖：`font_family`、`font_scale`（0 表示跟随全局，非 0 钳制在 `0.85..1.25`）、`bg_hex`、`surface_hex`、`text_hex`、`accent_hex`（非法 `#RRGGBB` 红框拦截不生效）。
- `notch` 模块全部留空时严格保持既有深炭配色与固定字号；仅当用户显式设置 `notch` 模块自定义项时生效。
- 所有 7 个模块在渲染层真实消费各自的 `resolveModuleStyle(key)`（颜色、字体与字号缩放）。

## 不做什么

- 本期不做整体 UI 视觉美化与重新排版（按秋老师指示先做全功能，后续统一做 UI 优化设计）。
- 本期不新增 SQLite Schema 迁移（维持 V2），不新增第三方依赖，保持 `CGO_ENABLED=0`。
- 本期不合入 `main`、不 `git push`（继续在 `feat/011-account-settings-models` 上叠加提交）。

## 什么算做完

- [ ] 后端单测全绿：标题+概要双产出解析（JSON / Markdown 包裹 / 退化纯文本）、OCR 喂入与动态上下文截断、思考强度与 `max_tokens`/`temperature` 透传、已启用模型池兼容升级、`ai_summary` 与 `ai_outputs` 读入 `AssetItem` 与 FTS5 检索、手改标题锁保护下只更新概要、单条重新生成与删除规则产出。
- [ ] 前端单测与 `-race` 全绿：帖子流卡片与右侧检查器真实渲染 AI 概要与规则产出（含重新生成与删除）、一体式搜索多选模型池 + 单模型参数编辑 + 下游从模型池挑选、7 个模块独立外观覆盖（含继承全局、非法 Hex 拦截与恢复默认）、完整 `./scripts/verify.sh`（10/10 项全绿并贴真实输出）。
- [ ] 同步更新 `docs/architecture.md` 与 `docs/progress.md`，在 `feat/011-account-settings-models` 提交干净检查点。
