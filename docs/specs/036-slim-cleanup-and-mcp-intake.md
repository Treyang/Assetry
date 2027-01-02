# 036 · P0 减负清理与最小本地 MCP 收稿闭环（T05 + T06）

**状态**：P0-A 已合入 `main`，P0-B 待开发　**日期**：2027-01-02　**依据**：[产品定位与路线图](../vision-and-architecture.md) · [技术架构 8.3 / 19](../architecture.md)

## 一、目标与拆期

本规格将当前 P0 拆分为两个可独立验证与合入的子阶段：

- **P0-A（T05 · 系统减负清理与设置瘦身）**：砍掉已确认偏离生产主线的冗余界面与重型 AI 控制台，把软件收干净，减少维护面。
- **P0-B（T06 · 最小本地 MCP + 两套 Skill + 3 秒确认收稿流）**：打通「外部强 Agent 检索本地多模态原件 → 收工一句话推送待确认作品包（含 15–30 字客观画面短描述）→ 主窗 3 秒白盒确认落 V7 快照 → 下次换任意对话框直接续接」的核心生产闭环。

---

## 二、P0-A 规格：T05 系统减负清理与设置瘦身

### 2.1 精确删减与保留边界

| 模块 | 处置 | 具体边界与安全约束 |
|---|---|---|
| **检查器 AI 三动作**（总结 / 翻译 / 提炼要点） | **删除** | 移除 `AIActionPanel.vue`、`aiActions.ts` 及检查器/文档工作台接入点；清理 `facade` 与 `core` 对应动作接口及专属测试 |
| **自定义 AI 规则与三段式试跑** | **删除** | 移除设置页「自定义 AI 规则」「试跑」区与检查器「AI 规则产出」；移除 `PrepareAIRuleTrial` / `RunAIRuleTrial` / `ApplyAIRuleTrial` 及规则字段校验逻辑 |
| **分诊（Triage）与每日重温（Rediscover）** | **删除** | 移除 `RediscoverStrip.vue`、`GetRediscover` / `DismissRediscover` IPC 与 `core` 分诊/重温业务接口；**硬红线**：SQLite V6 `item_triage` 冻结建表 DDL 严禁修改，仅停止业务读写 |
| **模型设置与多模型参数池** | **瘦身保留极简版** | 保留收藏夹「自动标题与概要」队列及可选外接 Embedding；设置页移除易覆盖输入的预设按钮，收拢为极简 `BaseURL + API Key`（带显示切换）+「测试连通」自动识别 OpenAI 兼容 / Anthropic 原生 / 本机 Ollama 裸地址并展开「默认模型」抽屉点选 + 收藏自动标题开关；冻结并移除多模型搜索池与单模型 6 参数微调 UI；兼容读取历史 `ai-config.json` v2，绝不丢失已有密钥 |
| **私有插件生态（`internal/plugin/`）** | **冻结维持现状** | 保留内置「日记」与「快捷便签」正常运行；不再扩展插件协议/SDK/第三方适配，设置页不新增外部生态引导 |

### 2.2 P0-A 验收条件

1. 设置页「模型」区仅保留极简 `BaseURL + API Key + 默认模型`、连通测试与收藏自动标题/概要开关；无自定义规则、试跑与重型模型池。
2. 检查器无总结/翻译/提炼面板，侧栏与全部视图无每日重温/分诊入口；收藏夹自动标题与概要功能经单测与隔离库验证完好。
3. 历史 `ai-config.json` v2 与 V6 SQLite 库无损打开，不触发数据库迁移；`./scripts/verify.sh` 11 步与 `-race` 全绿。

---

## 三、P0-B 规格：T06 最小本地 MCP + 两套 Skill + 3 秒确认收稿流

### 3.1 进程边界与安全模型（沿用架构 8.3）

- **薄代理进程**：提供 `assetry --mcp-stdio`（或同仓库极薄 `stdio` 代理入口），通过 JSON-RPC 2.0 `stdio` 对接 T3 Code / Claude Code / Codex / Antigravity 等外部宿主；代理进程经本机 `127.0.0.1` 回环调用运行中的 AsseTry（复用 `internal/core/bridge` 动态端口发现、`auth_proof` 校验与独立客户端配对令牌）。
- **零直写 SQLite & 非阻塞读取**：`stdio` 代理不得直接打开 SQLite；App 进程内 MCP 只读查询走独立只读 SQLite 连接，不与 UI 争用主线程；写入提案统一投递主线程执行。App 未运行时返回明确中文提示。
- **隔离红线**：MCP 默认严格隔离收藏夹绑定项与截屏挂载（显式指定 `scope="screenshots"` 或 `"collections"` 才按权限返回）；严禁硬删除、严禁静默写正式资产树、严禁写入只读/离线挂载。

### 3.2 最小原子工具集（6 个工具，支持外部 Agent 做 Agentic Search）

| 分级 | 工具名 | 核心入参 | 返回与语义 |
|---|---|---|---|
| **L0 只读** | `search_assets` | `query`（支持关键词/OCR/属性语法如 `9:16 绿色 上周`）、`tags`/`tags_any`/`tags_not`、`scope`（默认 `library`）、`mode`（`keyword`/`hybrid`）、`limit` | 返回精简命中列表：`uid`、标题、类型、真实路径、`ocr_excerpt`、`visual_caption`、标签、所属作品 ID、匹配原因；供外部 Agent 多轮换词精准筛选 |
| **L0 只读** | `find_similar_images` | `uid` 或 `image_path`、`limit` | 复用 `VNFeaturePrint` 视觉特征向量返回相似图片列表，补齐纯文本搜不到的视觉召回 |
| **L0 只读** | `get_asset_detail` | `uid`、`include_ocr` | 返回完整元数据、OCR 全文、备注、`visual_caption`、真实文件路径与展示版快照路径（遵从架构 8.3：图片直读本地原件/快照，网页链接仅作指路） |
| **L0 只读** | `list_works` | `query`（可选）、`limit` | 列出所有作品：`work_id`、名称、当前展示版本号、主成果 `uid`/路径、最近更新时间、判断条数 |
| **L0 只读** | `get_work_context` | `work_id` 或 `work_name`、`version`（可选，默认展示版） | 返回作品的权威展示版**校验后原件/快照路径**、过程稿列表（含 `visual_caption`）、已确认判断与未解问题，一步支撑跨会话精准续接 |
| **Staging 提案** | `propose_work_intake` | `work_target`（新建名或已有 `work_id`）、`primary_file`（可选，`uid` 或本机路径）、`draft_files`（含 `path`/`uid` 与 `visual_caption`）、`judgments`（2–5 条带可选原话出处）、`open_questions`、`idempotency_key` | 写入库内「待确认收稿箱」（零修改 `tree_placements`/`asset_versions`），返回 `intake_id` 与待确认摘要；相同 `idempotency_key` 幂等返回不建重卡，并向桌面主窗发送非阻塞提示 |

### 3.3 零成本补齐“无字文搜图”短板（`visual_caption`）

- 外部 Agent 调用 `propose_work_intake` 时，为每个图片/视觉稿件附带 **15–30 字客观画面短描述**（`visual_caption`，仅描述视觉事实，不臆测风格偏好）。
- 用户在主窗点击「确认入库」后，将 `visual_caption` 落入条目 `external_meta.visual_caption`（**零 SQLite V8 迁移**），同步纳入 `BuildItemFTSBody` 与文本嵌入输入。
- 效果：零本地大模型体积、零额外依赖，所有经 MCP 收稿的作品图与参考图立即支持自然语言精准检索。

### 3.4 主窗「3 秒白盒确认」收稿流

- **待确认存储**：落盘于主库 `.assetry/intake/` 或 SQLite `meta` 命名空间（绝不写入外部挂载目录，重启保留）。
- **轻量入口**：存在待确认收稿时，顶栏/侧栏显示非阻塞角标「待确认收稿（N）」，不弹窗打断正在进行的操作。
- **紧凑单屏确认卡（零画布、零手工拉线）**：打开后同屏只核对 **3 件事**：
  1. **作品归属**：新建作品 / 续接已有作品为下一版（可下拉切换）；
  2. **主稿选择**：大图展示建议主稿，下方横排过程稿缩略图，点任意过程图即可 1 秒切换主稿（也允许留空仅保存过程）；
  3. **判断与短描述**：展示 2–5 条判断（带来源标注）与画面短描述，支持一键删某条或微调文字。
- **提交与回滚**：
  - 点击「确认入库」：原子执行外部文件收容（复用三段式安全落盘）、创建/更新作品记录、若指定主稿则写入 V7 不可变快照并更新展示版、同步写 `visual_caption` 进 FTS5；任一步失败全回滚且保留待确认草稿不丢数据。
  - 点击「放弃」：直接删除待确认记录，零文件残留、零资产树污染。

### 3.5 两套标准 Skill

在仓库提供可直接供 T3 Code / Claude Code / Codex / Antigravity 安装复用的两套标准 Skill：

1. **`assetry-save-work`（「保存这次工作」）**：指引外部 Agent 梳理本轮真实产生/引用的本地文件路径、明确区分已采用主稿与过程草稿、为每张图生成 15–30 字客观画面短描述、提炼 2–5 条带原话依据的判断与未解问题，生成稳定 `idempotency_key` 调用 `propose_work_intake`，最后提示用户在 AsseTry 中花 3 秒确认；严禁编造未确认的主稿或假路径。
2. **`assetry-resume-work`（「继续上次工作」）**：指引外部 Agent 先调 `list_works` + `get_work_context` 直接取回权威展示版原图与已确认判断；若未建作品，则组合 `search_assets`（多轮换词 + 属性过滤）与 `find_similar_images` 执行 Agentic Search 并读取本地原图核验，直接开工。

---

## 四、明确不做（防本轮膨胀）

- 不做 L1 直接改库 / L2 批量写库与复杂细粒度权限矩阵（先跑通最刚需的 L0 读取 + `propose_work_intake` 白盒确认）；
- 不做远程 MCP；
- 不做车厢连线画布、关系图谱与镭射闪卡（留待过 P0 闸门后在 T07 基于真实作品数据自动渲染）；
- 不做全机后台会话爬虫、不做内置 ACP 聊天面板。

## 五、验收清单与 P0 闸门

1. **自动化验证**：
   - `./scripts/verify.sh` 11 步 + `-race` 全绿；
   - Go 单测覆盖：MCP `stdio` 协议与 `auth_proof` 配对鉴权、App 未运行清晰报错、收藏/截屏隔离、只读挂载拒写、`propose_work_intake` 幂等与**严禁静默修改 `tree_placements`/`asset_versions`**、确认入库原子事务与失败回滚、`visual_caption` 写入 FTS5 自然语言可搜；
   - 前端单测覆盖：待确认收稿角标、确认卡切换主稿/删除判断/确认与放弃状态流。
2. **隔离真机 + 真实生产闸门**：
   - 隔离库实机走通：模拟外部 MCP 客户端推入作品包 → 主窗 3 秒确认落 V7 快照 → `get_work_context` 逐字节取回展示版原件 → 自然语言搜 `visual_caption` 命中无字图片；
   - **进入 T07 前的真实使用闸门**：将本地 MCP 与两套 Skill 接入日常外部宿主，在秋老师真实库中跑通至少 **3~5 次真实作品保存与跨会话接续**，确认真实顺手且无流程卡点后再启动 T07 车厢视图雕刻。
