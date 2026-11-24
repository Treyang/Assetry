# assetry · 进度总览

**更新**：2026-11-24　**整体进度**：约 35% · 在开发 4 / 已完成 2 / 待拍板 1 / 待开发 1

## 一、怎么看（状态约定）

- `[ ]` 待开发 → `[>]` 在开发 → `[x]` 已完成 → `[!]` 挂起/需拍板
- 本文件仅记录模块客观现状；技术架构图与数据契约统一在 `docs/architecture.md`。

## 二、功能模块进度

| 模块（大白话说明） | 阶段 | 对应 spec | 最近改动 |
|---|---|---|---|
| 工程初始化与 Refto 参照定调（建仓、技术栈切换 Go `mygo` + Swift OCR Helper） | `[x]` 已完成 | — | 2026-11-23 完成 `mygo` v0.10.0（`CGO_ENABLED=0`）+ `ocr-helper/` 底座切换与全量验证 |
| 工程清理与自检加固（gofmt 纳入 verify、Swift 构建缓存随目录搬迁自愈） | `[x]` 已完成 | — | 2026-11-24 清理完成，`./scripts/verify.sh` 6 步全绿 |
| 1. 存储路径引导与自包含库模型（首次指定文件夹、切换库、SQLite 建表） | `[>]` 在开发 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（草稿） | 2026-11-23 完成 `mygo/ui` 路径引导窗、目录校验与非空二次确认（待接真实 SQLite 建表） |
| 2. 顶部刘海药丸与悬停操作盘（无刘海小细条 + 展开拖入/粘贴/搜索/拖出） | `[>]` 在开发 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（草稿） | 2026-11-23 完成 `mygo` 置顶无边框刘海面板（`60×5 pt` 药丸、`680×252 pt` 展开盘、拖入与整理小条） |
| 3. 三栏极简主窗口（侧栏 + 瀑布流网格 + Quick Look + 轻检查器） | `[>]` 在开发 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（草稿） | 2026-11-23 完成 `mygo/ui` Metal GPU `1100×720 pt` 三栏主窗、瀑布流、Quick Look 与轻检查器 |
| 4. Apple Vision OCR 与中文 FTS5 搜索（入库自动识图文字与 bigram 秒搜） | `[>]` 在开发 | `001-v01-ui-prototype.md`（原型）· `002-real-library.md`（草稿） | 2026-11-23 已完成独立小型 Swift `ocr-helper`（真实 PNG Apple Vision 识图测试通过），待接异步入库队列与 FTS5 |
| 5. 真实本地库闭环（文件托管 + SQLite 索引 + OCR 队列 + FTS5 检索） | `[!]` 待拍板 | `002-real-library.md`（草稿） | 2026-11-24 草稿已写，文件入库模式/SQLite 方案/删除语义等待确认 |
| 6. v0.2 浏览器扩展本地桥接与 X 书签同步 | `[ ]` 待开发 | — | 排期在 v0.1 跑顺之后 |

## 三、下一步（待办板）

- [x] 清理收尾：gofmt 纳入 `verify.sh`，Swift 构建缓存按绝对路径自愈；全量验证 6 步全绿。
- [ ] 秋老师试玩 Go (`mygo`) UI 原型，反馈视觉与手感微调项。
- [ ] 确认 `docs/specs/002-real-library.md` 草稿的「待用户确认」项（文件入库模式、SQLite 方案、删除语义等），再把实体字段、SQLite DDL 与接口契约写入 `docs/architecture.md` 后开工。
- [ ] 按确认结果接入真实磁盘文件托管、SQLite WAL + FTS5 中文 bigram 检索，并把 `internal/core/ocr_bridge.go` 接入 `ocr-helper` 后台队列。
