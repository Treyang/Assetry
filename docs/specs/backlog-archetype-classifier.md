# 三大原型自动推断启发规则（Backlog 草案）

- 创建：2026-11-30（原载于 `docs/vision-and-architecture.md` 第七节）｜ 迁入：2026-12-01（内容原样迁移，仅去除列表缩进）
- 状态：**三方评审融合草案，待真实资产验证，非已拍板规格**；转为实施规格前须用真实资产库验证规则与阈值
- 关联：`docs/vision-and-architecture.md` 5.1（三大原型与真相源分层）、6.1（Day 1 初步归类）、6.2（v0.4 蒸馏 MVP 入队范围可选用本草案白名单）


**总体机制**：以 Opus 的**顺序规则表**为骨架，吸收 Neon 的 **L0 硬约束、OCR 回流重算与双重蒸馏保护**；删除加权打分层，不做难以解释、需要调权的分数仲裁。分类器设计为纯函数 `classify(条目信息, OCR 文本) → (archetype, reason_code)`，检查器展示稳定原因码及对应中文解释（如「用户手动指定」「命中代码特征」「带来源的摘录」），`reason_code` 随分类计算产生，首版不新增持久化字段。

**L0 硬约束 + L1 顺序规则表**（自上而下，第一条命中即生效）：

| 层级 / 顺序 | 判定条件 | 分类结果 | 原因码示例 |
|---|---|---|---|
| L0-1 | 用户已手动分类 | 用户选择的原型，锁定并跳过后续所有自动重算 | `user_override` |
| L0-2 | 压缩包、大 PDF、长音视频、未拆解混合目录 | Source | `source_container` |
| L1-1 | `kind=code`，或命中工程/制品扩展名（如 `css/fig/glb`） | Artifact | `artifact_file_kind` |
| L1-2 | 文本含代码块或 Prompt 模板标记（如 `{{var}}`） | Artifact | `artifact_structured_text` |
| L1-3 | 应用内主动撰写的文本，且 `url` / `source_path` 均为空 | Cognitive | `cognitive_authored_note` |
| L1-4 | 带 `url` / `source_path` 等来源的文本，按摘录处理 | Source，不进入自动蒸馏 | `source_excerpt` |
| L1-5 | 图片 OCR 为 `pending/processing/no_text`，或 OCR 已完成但文字很少 | Sensory | `sensory_image_default` |
| L1-6 | 来自设计类站点的链接 | Sensory | `sensory_design_source` |
| L1-7 | 其余情况保守兜底 | 图片归 Sensory，其他归 Source | `fallback_image` / `fallback_source` |

「大 PDF」「长音视频」「文字很少」及设计站点域名表的阈值均为待验证参数，不在真实资产测试前假装已经定型。首版不引入「同目录聚簇即 Bundle」规则；Bundle 聚合仍属后续独立能力，避免把混放目录误判为制品包。

**最小数据变更**：首版仅通过**新迁移脚本**为 `items` 增加 `archetype`（`sensory/artifact/cognitive/source`）与 `archetype_source`（`auto/user`）两列，严禁修改已落盘的历史迁移。`archetype_source=user` 即表示用户锁定；图片是否暂定由 `ocr_status ∈ {pending, processing}` 推导，不另存 `auto_provisional/auto_final`。`ocr_text_len` 由现有 OCR 文本计算；`bundle_id`、`image_meta`、`classification_feedback` 表及 `classification_dirty` 均不进入首版。

**用户纠偏的保存（2026-12-01 修订，见 `docs/architecture.md` 8.1）**：手动改类只写 SQLite（`archetype_source=user`），由每日备份兜底，不另写 `.assetry/overrides.json`；与标签、备注同等对待。派生索引（FTS 等）重建不影响该列；SQLite 本身丢失且无备份时，用户纠偏与标签、备注一样无法从文件还原。

**重算时序与规则版本**：入库时立即按顺序规则表定类，图片 OCR 未完成时先保守落入 Sensory；OCR 回流后仅重算 `archetype_source=auto` 的条目，用户锁定项永远跳过。当前规则版本写入现有 `meta` 表；版本升级后对全部自动分类条目重算，用户覆盖不变。首版纠偏只锁定当前条目，不做「一次纠偏即学习」「累计 ≥3 次加权」或时间衰减；后续如需批量纠偏，只提供用户显式触发的「同类都改」，不做隐式学习。

**认知型与蒸馏红线**（自 2026-12-01 起本段降为「预设规则的默认值」：是否蒸馏、怎么蒸馏由资产区规则决定，见 `docs/vision-and-architecture.md` 5.6；用户可在资产区内显式改变）：自动规则必须区分「自写」与「摘录」，只有自写文本才自动进入 Cognitive；摘录默认落 Source，用户仍可显式改类。蒸馏采用**白名单入队 + Worker 执行前二次复核**：队列仅消费 `archetype=cognitive` 且已非暂定的条目；Worker 执行前重新读取类目与锁定状态，若已改为 Sensory/Source/Artifact 或又回到暂定态，立即取消并丢弃本次蒸馏结果。任何自动重算、备注编辑或 OCR 回流都不能绕过这两道检查；云端处理仍遵守 5.3 节的显式开启与强隐私默认本地原则。

**延后与止损**：小鱼的 S6「大体积长期未碰」仅保留为 v0.3+ 候选信号，届时再评估 `last_opened_at`，首版不为它新增字段。首版也不实现打分权重、反馈表、时间衰减、自动跨条目纠偏和 Bundle 专用字段。

**已知局限**：带大量文字的文章截图默认归 Sensory，以较低误判代价守住「图片不自动进入蒸馏」红线；代码与反思混排的 Markdown 难以靠静态规则稳定区分；同一图片作为配色参考、生成成品或复盘证据的用途无法从内容推断，仍须检查器手动纠偏。整套规则与阈值必须用真实资产库验证后再转为实施规格，搜索能力不得依赖分类准确率。
