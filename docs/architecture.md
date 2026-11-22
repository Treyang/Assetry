# astudio · 技术架构

**更新**：2026-11-22　**关联**：初始化底座（具体数据表与接口契约将在 UI 先行第⑤步人话例卡确认后补全）

## 一、模块图（Mermaid）

> 依赖只能沿箭头方向流动，UI 层不得绕过 `StorageCore` 直接读写磁盘或 SQLite。

```mermaid
flowchart TD
    Notch["NotchUI · 屏幕顶部药丸与刘海悬浮操作盘"] --> Core["StorageCore · 库路径解耦 / SQLite 索引 / 文件引入"]
    MainUI["MainWindowUI · 侧栏 + 瀑布流 + 轻检查器"] --> Core
    Core --> Disk["用户指定文件夹 (astudio.sqlite + files/ + item.json)"]
    Core -.->|异步识别| OCR["VisionOCR · Apple Vision 图文识别"]
```

## 二、模块说明

| 模块 | 职责（一句话） | 入口文件/目录 | 备注（坑/边界） |
|---|---|---|---|
| `NotchUI` | 管顶部刘海定位、无刘海药丸、悬停展开/收起与拖放接入 | `Sources/AStudio/`（待拆分） | 非刘海屏依 `60×5 pt` 药丸；需处理 `NSPanel` 置顶层与键盘输入焦点的切换 |
| `MainWindowUI` | 三栏主窗、瀑布流展示、`Space` Quick Look 与检查器编辑 | `Sources/AStudio/`（待拆分） | 视觉规范见 `docs/references/refto-spec.md` 第 2.5 节 |
| `StorageCore` | 读写用户指定目录、`astudio.sqlite`（WAL+FTS5）与文件管理 | `Sources/AStudioCore/` | 严禁把数据写死进 `Application Support`；同盘复制优先 clone/safe copy |
| `VisionOCR` | 入库后后台跑 Apple `VNRecognizeTextRequest` 提取文字写入索引 | `Sources/AStudioCore/` | 无网络依赖、零模型下载；需控制并发防批量拖入卡顿 |

## 三、数据模型 / 接口 / 状态与权限

> **待补齐状态**：严格遵照 `/Volumes/Tree/AI-related/rules/02-workflows/02-design-first.md`，将在界面交互原型 + Mock 跑通、并与秋老师确认“人话业务例卡”后，把最终敲定的实体字段、SQLite DDL、内部协议签名与权限边界落盘到本节。

- **当前初始化已确立的核心边界**：
  - **路径解耦**：所有实体文件（`files/`）与数据库（`astudio.sqlite`）严格落在用户指定的单一根文件夹下；应用本身只保存安全书签/最近打开目录列表。
  - **初始占位模型**：`LibraryLocation`（已落盘于 `Sources/AStudioCore/LibraryBootstrap.swift`）。

## 四、数据流（核心路径）

1. **拖入收容（目标路径）**：文件/图片拖向顶部刘海 → `NotchUI` 识别负载 → `StorageCore` 落入用户目录 `files/` 并写主记录与 JSON Sidecar → `VisionOCR` 后台识别文本 → 回写 `items_fts` → `NotchUI` 更新整理小条与最近卡片。
2. **检索复用（目标路径）**：在刘海搜索框或主窗输入关键词 → 拆分为中文 bigram / 关键词查 FTS5 → `MainWindowUI` 渲染瀑布流 → 选中在右侧展示文本备注与复制/拖出操作。
