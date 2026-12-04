# assetry · 项目开发规范

## 1. 项目定位

macOS 优先的原生轻量灵感与本地资产管家（供秋老师单人日常使用）：以屏幕顶部刘海悬浮收容为入口，结合单文件夹解耦存储、瀑布流浏览、Apple Vision OCR 与本地中文全文检索，零强迫症负担管理截图、图片、链接与笔记片段。

## 2. 技术栈与常用命令

- **主程序技术栈**：Go 1.27+（`CGO_ENABLED=0` 纯 Go）+ **`github.com/egoist/mygo`**（`mygo/ui` Metal GPU 原生界面 + `purego` 系统桥接）+ SQLite。
- **端侧 OCR Helper**：`ocr-helper/` 独立小型 Swift 6 包，调用 macOS 原生 Apple `Vision`（`VNRecognizeTextRequest`，零额外模型下载），通过标准 JSON 协议供 Go 主进程按需调度。
- **浏览器扩展（v0.2）**：`browser-extension/` 是 Chrome 与 Edge 共用的 Manifest V3 扩展，纯原生 JS、零构建、无 npm 依赖；经主程序内置的本地桥接服务（`127.0.0.1:41627`，`internal/core/bridge/`）收集网页内容与同步 X 书签。
- **工具链边界**：本机使用 Homebrew Go 与 Apple Swift CommandLineTools（无完整 `Xcode.app`，**禁止**使用依赖 Xcode GUI 的 `xcodebuild` 命令或生成 `.xcodeproj`）。
- **统一自检入口**：
  - 全量验证（Go 格式检查/主程序构建/单测/健康检查 + Swift OCR Helper 构建/单测/健康检查 + 测试专用构建守卫 + core 界面状态守卫 + 浏览器扩展 JS 语法、清单权限守卫与零依赖 `node --test` 纯逻辑单测）：`./scripts/verify.sh`
  - 单独构建运行主程序：`CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry && ./bin/assetry`
  - 单独测试核心逻辑：`go test ./internal/core/...`

## 3. 目录结构

- `cmd/assetry/`：Go 主程序命令行与启动入口
- `internal/core/`：领域聚合协调（`LibraryStore`）、队列调度、对账与 SQL 读写接线
- `internal/core/appconfig/`：原子配置文件工具（`configfile.go`）
- `internal/core/ocrhelper/`：Apple Vision / Quick Look Helper 进程协议与客户端
- `internal/core/model/`：纯粹领域模型（`AssetItem` / `Notice` / 平台识别 / 帖子聚合 / 文本辅助 / 外部输入）
- `internal/core/libfs/`：库路径布局校验、安全文件克隆/移动、每日备份/恢复与废纸篓适配器
- `internal/core/ai/`：OpenAI 兼容网络客户端（SSRF 防护）、AI 配置/模型池与内置/自定义规则
- `internal/core/identity/`：ULID 生成与校验、确定性 HMAC 回填与 `assetry://<library_uid>/<uid>` URI 解析
- `internal/core/schema/`：SQLite 建表、V1/V2/V3 增量迁移、pre-migration 备份、FTS5 预分词与结构自检
- `internal/core/ingest/`：005 异步可取消收容三段式准备（阶段 0/1 并发写盘闸门、IO 钩子与取消清理）
- `internal/core/bridge/`：浏览器扩展本地桥接（配对、令牌鉴权、限流、请求校验、桌面端代下载图片），不碰 SQLite 与 `LibraryStore`
- `internal/ui/`：`mygo` + `mygo/ui` 原生窗口（路径引导、顶部刘海悬浮操作盘、三栏极简主窗口），以及桥接与主线程的接线（`bridge_wiring.go`）
- `browser-extension/`：Chrome / Edge 共用的 MV3 扩展源码
- `test/extension/`：浏览器扩展零依赖 `node --test` 纯逻辑单测与脱敏夹具（不随扩展打包）
- `ocr-helper/`：小型独立 Swift Apple Vision OCR Helper（仅负责端侧图片识字）
- `scripts/`：构建与自检脚本（`verify.sh`）
- `docs/`：`prd.md`（产品需求）、`architecture.md`（全仓唯一架构图）、`progress.md`（模块进度唯一权威）、`specs/`（单功能设计）、`references/`（参考资料如 `refto-spec.md`）
- `references/`：外部参考代码仓（已被 `.gitignore` 忽略，**严禁提交进本仓**）
- **演化信号**：单包文件 `> 30` 或功能域 `> 5` 时，按领域拆分为清晰子目录。

## 4. 开发流程（UI 先行）

本项目为桌面 GUI 应用，严格执行 `/Volumes/Tree/AI-related/rules/02-workflows/02-design-first.md`：
1. 先用人话梳理交互流程与异常边界；
2. 在 `internal/ui/` 用真实 `mygo/ui` 组件 + 本地 Mock 数据搭出可运行界面（设计参数参考 `docs/references/refto-spec.md`）；
3. 给出 1~2 条真实业务例卡与取舍选择题由用户拍板，再将数据结构与接口契约写入 `docs/architecture.md`；
4. 之后再接真实 SQLite、文件系统托管与 `ocr-helper` 后台识图队列。

## 5. 项目工程守则

1. **前提显式说 + 精准改动**：涉及关键前提先说出口确认；只改需求必需代码并匹配周边风格，顺手清干净自己改出来的无用 `import`/变量/函数，原有无关旧代码只提醒不擅删。
2. **步骤闭环 + 测真实行为**：复杂多步任务先列「步骤 → verify 验证条件」再动工；测试必须测真实输入输出与交互行为（不靠 Mock 内部细节凑绿），严禁放宽断言、注释报错或实现受阻偷偷换假数据/假按钮。
3. **运行期与数据底线**：禁止静默吞错；清理临时调试日志；**严禁脚本就地覆写用户已有资源库目录或生产 SQLite 库，改表/洗数前必先备份副本并拿 ≤5 条样本试跑对比**；带 SQLite 迁移后**严禁修改已落盘的历史迁移脚本**。

## 6. 密钥处理协议

密钥只进 `.env` 且 `.env` 在 `.gitignore`，绝不写进代码/文档/commit/日志；若后续引入云端或可选配置，优先生成 `.env.example` 让用户自填；用户在聊天贴过 key 时，输出只显示前 4 位 + `***` 并提醒建议轮换。

## 7. 禁区与红线

- `git push`、删文件/目录、`reset --hard`、覆盖用户本地资产库、**新增第三方 Go / SwiftPM 依赖（按已有 `go.sum` / `Package.resolved` 恢复除外）** 必先征求用户明确同意。
- 非主分支（如 `feat/*` / `wip/*`）可按功能节点本地 `commit` 存档；合并回 `main` 或直接在 `main` 提交前，先出大白话摘要由用户确认。
- **桌面 UI 增量约定**：禁手改 `bin/` 产物与 `ocr-helper/.build/`；涉及界面或刘海位置改动后，除 `./scripts/verify.sh` 外，必须实际启动并截图/核查运行态视觉与交互（无刘海屏须同步检查顶部药丸落位）。
- **本地桥接安全底线（v0.2）**：桥接服务只监听 `127.0.0.1`，不得返回 `Access-Control-Allow-Origin: *`；配对令牌只存摘要，凭证文件只放 `~/Library/Application Support/assetry/`，绝不写进资产库目录；桌面端代下载必须拒绝本机与内网地址；扩展不得申请 `cookies`、`webRequest`、`<all_urls>`（`verify.sh` 第 8 步守卫）。
- **防过度发挥护栏（v0.1 明确不做）**：不做无限情绪板画布、不做多格式媒体压缩/转码、不做视频剪辑/GIF 合成、不做云端账号与付费授权体系。

## 8. 任务约定

- **开工与收尾**：新对话先读本 `AGENTS.md` → `docs/progress.md` → `docs/architecture.md` 与相关 `spec`；收尾按 `/Volumes/Tree/AI-related/rules/02-workflows/03-session-lifecycle.md` 执行（含 3 步手测剧本与诚实缺口）。
- **大小改动边界**：**小改动**＝只改文案/颜色/局部 bug 且不动数据结构、不改主流程 → 直接做（波及契约顺手更新 `spec`）；**大改动**＝新功能、跨模块、动数据库/核心交互（拿不准一律算大改动）→ 先按 `/Volumes/Tree/AI-related/rules/03-templates/project/spec.md` 出单页 spec 确认再动手。
- **节奏与隔离**：一次对话聚焦一个模块，做完切换新窗；同错改 3 次没好即停下给 2~3 个方案，必要时 `git worktree` 隔离实验。

## 9. 打包、部署与规范演进

- 需要打包 `.app` 分发、签名公证或开源发布时，再按 `/Volumes/Tree/AI-related/rules/03-templates/project/release-and-deploy.md` 现场核对，不提前堆 `publish/` 空壳。
- **架构唯一权威**：技术架构图与数据模型/接口契约统一维护在 `docs/architecture.md`。
- **演化条款**：当 `assetry` 跨过 v0.2（接入扩展桥接或新增模块）或重组目录时，同步修订本文件并补齐对应 `docs/`。
