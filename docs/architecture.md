# assetry · 技术架构

**更新**：2026-11-23　**关联**：Go (`mygo`) + 小型 Swift OCR Helper 架构基线（具体 SQLite DDL 与接口契约将在 UI 先行第⑤步人话例卡确认后补全）

## 一、模块图（Mermaid）

> 依赖只能沿箭头方向流动，UI 层不得绕过 `StorageCore` 直接读写磁盘或 SQLite。

```mermaid
flowchart TD
    Notch["NotchUI · mygo Panel 顶部药丸与刘海操作盘"] --> Core["StorageCore (internal/core) · 库路径解耦 / 状态机 / SQLite 索引"]
    MainUI["MainWindowUI · mygo/ui 三栏主窗口 + Quick Look"] --> Core
    Core --> Disk["用户指定文件夹 (assetry.sqlite + files/ + item.json)"]
    Core -.->|"子进程 JSON 协议"| OCR["ocr-helper (Swift) · Apple Vision 图文识别"]
```

## 二、模块说明

| 模块 | 职责（一句话） | 入口文件/目录 | 备注（坑/边界） |
|---|---|---|---|
| `NotchUI` | 管顶部刘海定位、无刘海药丸、悬停展开/收起与拖放接入 | `internal/ui/notch.go` | `mygo` `Panel` + `Frameless` + `Transparent`；非刘海屏依 `60×5 pt` 药丸；用 `ui.Path` Metal 绘制顶部耳翼 |
| `MainWindowUI` | 三栏主窗、自适应瀑布流、`Space` Quick Look 与检查器编辑 | `internal/ui/mainwindow.go` | 视觉规范见 `docs/references/refto-spec.md` 第 2.5 节；`TitleBarHiddenInset` 保留原生交通灯 |
| `StorageCore` | 校验用户指定目录、状态管理、后续接 `assetry.sqlite`（WAL+FTS5） | `internal/core/` | 严禁把数据写死进 `Application Support`；保持 `CGO_ENABLED=0` 纯 Go |
| `VisionOCRHelper` | 独立小型 Swift CLI，跑 Apple `VNRecognizeTextRequest` 提取中英文字 | `ocr-helper/` | 无网络依赖、零模型下载；通过 `{"status","text","error"}` JSON 协议与 Go 解耦 |

## 三、数据模型 / 接口 / 状态与权限

> **待补齐状态**：严格遵照 `/Volumes/Tree/AI-related/rules/02-workflows/02-design-first.md`，将在界面交互原型 + Mock 跑通、并与秋老师确认“人话业务例卡”后，把最终敲定的实体字段、SQLite DDL、内部协议签名与权限边界落盘到本节。

- **当前已确立的核心边界**：
  - **路径解耦**：所有实体文件（`files/`）与数据库（`assetry.sqlite`）严格落在用户指定的单一根文件夹下。
  - **跨进程 OCR 协议**：Go 主进程调度 `assetry-ocr-helper <image-path>`，读取单行 stdout JSON：`{"status":"ready"|"no_text"|"error","text":"...","error":"..."}`。

## 四、数据流（核心路径）

1. **拖入收容（目标路径）**：文件/图片拖向顶部刘海 → `NotchUI` 捕获 `transfer.Drop` → `StorageCore` 落入用户目录 `files/` 并写主记录与 JSON Sidecar → 后台调用 `assetry-ocr-helper` 识别文字 → 回写 `items_fts` → `NotchUI` 切出整理小条与刷新货架。
2. **检索复用（目标路径）**：在刘海搜索框或主窗输入关键词 → 匹配标题/备注/标签/URL/OCR（正式版走 FTS5 bigram）→ `MainWindowUI` 渲染瀑布流 → 选中在右侧展示文本备注与复制/向外拖出。
