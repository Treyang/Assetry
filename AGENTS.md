# astudio · 项目开发规范

## 1. 项目定位

macOS 原生轻量灵感与本地资产管家（供秋老师单人日常使用）：以屏幕顶部刘海悬浮收容为入口，结合单文件夹解耦存储、瀑布流浏览、Apple Vision OCR 与本地中文全文检索，零强迫症负担管理截图、图片、链接与笔记片段。

## 2. 技术栈与常用命令

- **技术栈**：Swift 6 + SwiftUI + AppKit + SQLite + Apple Vision（仅 macOS 15+）。
- **工具链边界**：本机使用 Apple Swift `6.3` CommandLineTools（无完整 `Xcode.app`，**禁止**使用依赖 Xcode GUI 的 `xcodebuild` 命令或生成 `.xcodeproj`）。
- **统一自检入口**：
  - 全量验证（自动兼容纯 CommandLineTools `Testing.framework` 路径与完整 Xcode）：`./scripts/verify.sh`
  - 单独构建：`swift build`
  - 单独运行入口：`swift run AStudio`

## 3. 目录结构

- `Sources/AStudioCore/`：领域模型、目录存储、SQLite 检索与 OCR 核心逻辑（可单测层）
- `Sources/AStudio/`：macOS SwiftUI + AppKit 界面与刘海交互壳
- `Tests/AStudioTests/`：单元测试（`Testing` 框架）
- `scripts/`：构建与自检脚本（`verify.sh`）
- `docs/`：`prd.md`（产品需求）、`architecture.md`（全仓唯一架构图）、`progress.md`（模块进度唯一权威）、`specs/`（单功能设计）、`references/`（参考资料如 `refto-spec.md`）
- `references/`：外部参考代码仓（已被 `.gitignore` 忽略，**严禁提交进本仓**）
- **演化信号**：`Sources/` 下单模块文件 `> 30` 或功能域 `> 5` 时，按领域拆分为清晰子目录。

## 4. 开发流程（UI 先行）

本项目为桌面 GUI 应用，严格执行 `/Volumes/Tree/AI-related/rules/02-workflows/02-design-first.md`：
1. 先用人话梳理交互流程与异常边界；
2. 在 `Sources/AStudio/` 用真实 SwiftUI/AppKit 组件 + 本地 Mock 数据搭出可运行界面（设计参数参考 `docs/references/refto-spec.md`）；
3. 给出 1~2 条真实业务例卡与取舍选择题由用户拍板，再将数据结构与接口契约写入 `docs/architecture.md`；
4. 之后再接真实 SQLite 与文件系统。

## 5. 项目工程守则

1. **前提显式说 + 精准改动**：涉及关键前提先说出口确认；只改需求必需代码并匹配周边风格，顺手清干净自己改出来的无用 `import`/变量/函数，原有无关旧代码只提醒不擅删。
2. **步骤闭环 + 测真实行为**：复杂多步任务先列「步骤 → verify 验证条件」再动工；测试必须测真实输入输出与交互行为（不靠 Mock 内部细节凑绿），严禁放宽断言、注释报错或实现受阻偷偷换假数据/假按钮。
3. **运行期与数据底线**：禁止空 `catch` 静默吞错；清理临时调试日志；**严禁脚本就地覆写用户已有资源库目录或生产 SQLite 库，改表/洗数前必先备份副本并拿 ≤5 条样本试跑对比**；带 SQLite 迁移后**严禁修改已落盘的历史迁移脚本**。

## 6. 密钥处理协议

密钥只进 `.env` 且 `.env` 在 `.gitignore`，绝不写进代码/文档/commit/日志；若后续引入云端或可选配置，优先生成 `.env.example` 让用户自填；用户在聊天贴过 key 时，输出只显示前 4 位 + `***` 并提醒建议轮换。

## 7. 禁区与红线

- `git push`、删文件/目录、`reset --hard`、覆盖用户本地资产库、**新增第三方 SwiftPM 依赖（如 `DynamicNotchKit`、`GRDB` 等，按已有 `Package.resolved` 恢复除外）** 必先征求用户明确同意。
- 非主分支（如 `feat/*` / `wip/*`）可按功能节点本地 `commit` 存档；合并回 `main` 或直接在 `main` 提交前，先出大白话摘要由用户确认。
- **Swift / macOS UI 增量约定**：禁手改 `.build/` 与 `Package.resolved`；涉及界面或刘海位置改动后，除 `swift build && swift test` 外，必须实际启动并截图/核查运行态视觉与交互（无刘海屏须同步检查顶部药丸落位）。
- **防过度发挥护栏（v0.1 明确不做）**：不做无限情绪板画布、不做多格式媒体压缩/转码、不做视频剪辑/GIF 合成、不做 Windows 跨端抽象层、不做云端账号与付费授权体系。

## 8. 任务约定

- **开工与收尾**：新对话先读本 `AGENTS.md` → `docs/progress.md` → `docs/architecture.md` 与相关 `spec`；收尾按 `/Volumes/Tree/AI-related/rules/02-workflows/03-session-lifecycle.md` 执行（含 3 步手测剧本与诚实缺口）。
- **大小改动边界**：**小改动**＝只改文案/颜色/局部 bug 且不动数据结构、不改主流程 → 直接做（波及契约顺手更新 `spec`）；**大改动**＝新功能、跨模块、动数据库/核心交互（拿不准一律算大改动）→ 先按 `/Volumes/Tree/AI-related/rules/03-templates/project/spec.md` 出单页 spec 确认再动手。
- **节奏与隔离**：一次对话聚焦一个模块，做完切换新窗；同错改 3 次没好即停下给 2~3 个方案，必要时 `git worktree` 隔离实验。

## 9. 打包、部署与规范演进

- 需要打包 `.app` 分发、签名公证或开源发布时，再按 `/Volumes/Tree/AI-related/rules/03-templates/project/release-and-deploy.md` 现场核对，不提前堆 `publish/` 空壳。
- **架构唯一权威**：技术架构图与数据模型/接口契约统一维护在 `docs/architecture.md`（参考 `/Volumes/Tree/AI-related/rules/03-templates/project/architecture.md`）。
- **演化条款**：当 `astudio` 跨过 v0.2（接入扩展桥接或新增语言模块）或重组目录时，同步修订本文件并补齐对应 `docs/`。
