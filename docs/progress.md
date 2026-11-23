# astudio · 进度总览

**更新**：2026-11-23　**整体进度**：约 35% · 待开发 2 / 在开发 3 / 已完成 1

## 一、怎么看（状态约定）

- `[ ]` 待开发 → `[>]` 在开发 → `[x]` 已完成 → `[!]` 挂起/需拍板
- 本文件仅记录模块客观现状；技术架构图与数据契约统一在 `docs/architecture.md`。

## 二、功能模块进度

| 模块（大白话说明） | 阶段 | 对应 spec | 最近改动 |
|---|---|---|---|
| 工程初始化与 Refto 参照定调（建仓、技术栈切换 Go `mygo` + Swift OCR Helper） | `[x]` 已完成 | — | 2026-11-23 完成 `mygo` v0.10.0（`CGO_ENABLED=0`）+ `ocr-helper/` 底座切换与全量验证 |
| 1. 存储路径引导与自包含库模型（首次指定文件夹、切换库、SQLite 建表） | `[>]` 在开发 | `001-v01-ui-prototype.md` | 2026-11-23 完成 `mygo/ui` 路径引导窗、目录校验与非空二次确认（待接真实 SQLite 建表） |
| 2. 顶部刘海药丸与悬停操作盘（无刘海小细条 + 展开拖入/粘贴/搜索/拖出） | `[>]` 在开发 | `001-v01-ui-prototype.md` | 2026-11-23 完成 `mygo` 置顶无边框刘海面板（`60×5 pt` 药丸、`680×252 pt` 展开盘、拖入与整理小条） |
| 3. 三栏极简主窗口（侧栏 + 瀑布流网格 + Quick Look + 轻检查器） | `[>]` 在开发 | `001-v01-ui-prototype.md` | 2026-11-23 完成 `mygo/ui` Metal GPU `1100×720 pt` 三栏主窗、瀑布流、Quick Look 与轻检查器 |
| 4. Apple Vision OCR 与中文 FTS5 搜索（入库自动识图文字与 bigram 秒搜） | `[>]` 在开发 | `001-v01-ui-prototype.md` | 2026-11-23 已完成独立小型 Swift `ocr-helper`（真实 PNG Apple Vision 识图测试通过），待接异步入库队列与 FTS5 |
| 5. v0.2 浏览器扩展本地桥接与 X 书签同步 | `[ ]` 待开发 | — | 排期在 v0.1 跑顺之后 |

## 三、下一步（待办板）

- [ ] 秋老师试玩 `feat/ui-prototype` 分支的 Go (`mygo`) UI 原型，反馈视觉与手感微调项。
- [ ] 进入 `02-design-first.md` 第⑤步：拍板「人话业务例卡与数据模型取舍」，把实体字段、SQLite DDL 与接口契约写入 `docs/architecture.md`。
- [ ] 接入真实磁盘文件托管、SQLite WAL + FTS5 中文 bigram 检索，并把 `internal/core/ocr_bridge.go` 接入 `ocr-helper` 后台队列。
