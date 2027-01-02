# AsseTry

macOS 优先的本地多模态资产底座与外部 Agent 共享记忆层——融合「顶部悬浮挂线 + 零 TCC 截屏接管 + 多文件夹原地挂载（`~/assetry/` 可见数据目录 + 外部目录零 `.assetry` 污染）」，区分「个人资产树 / 原始资料 / 独立收藏夹 / 截屏独立区」，专注零摩擦收容、Apple Vision OCR、混合检索、作品版本复用与面向外部 Agent 的本地 MCP 记忆出口。

## 技术栈

- **主程序**：Go 1.27+（`CGO_ENABLED=0` 纯 Go）+ **`github.com/egoist/mygo`**（原生 Metal 悬浮挂线 + Content 型唯一 Vue 3 主窗 WebView + `purego` 系统桥接）+ SQLite（V1–V7，V1–V6 冻结）
- **单轨前端（`frontend/`）**：Vue 3 + TypeScript + Vite（主入口仅静态加载 `vue`，模型、PDF 与压缩文档按格式懒加载 `three`、`pdfjs-dist` 与 `fflate`，产物经 `go:embed` 随单二进制打包）
- **端侧 OCR / 缩略图 / 嵌入 Helper**：`ocr-helper/` 独立 Swift 6 包（零第三方依赖），以 `--serve` 常驻池调用 Apple `Vision`、`QuickLookThumbnailing` 与 `NLContextualEmbedding`（零额外模型下载）
- **浏览器扩展（v0.3.1）**：`browser-extension/` Chrome / Edge 共用 Manifest V3 扩展（纯原生 JS、零构建、零 npm 依赖），经本机 `127.0.0.1` 动态端口（默认 `41627..41646`）与主程序通信

## 常用命令

```bash
# 一键全量构建与自检（Go 格式/构建/单测/-race/迁移自检 + Swift Helper + 架构/依赖/权限守卫 + 前端组件/规范守卫与扩展单测）
./scripts/verify.sh

# 打包本地 macOS .app（产物落位 dist/AsseTry.app，内嵌 Swift Helper、libSqlitecore.dylib 与许可/致谢文件）
./scripts/package-app.sh

# 打包并安装到 /Applications/AsseTry.app（可配合设置页开启「开机自动启动」）
./scripts/package-app.sh --install

# 单独开发运行（改前端后须先 pnpm --dir frontend build 再重编主程序）
pnpm --dir frontend build && CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry
./bin/assetry
```

## 日常使用与排障

- **默认全局快捷键**（零辅助功能权限，均可在「设置 → 通用 → 常驻与全局快捷键」改键或开关）：
  - `⌘⇧K`：随时呼出 / 收起「迷你快搜」浮窗
  - `⌘⇧N`：随时呼出 / 收起「快速记录」浮窗
  - `⌘⇧L`：随时展开 / 收起顶部挂线
- **开机静默常驻**：从 `/Applications/AsseTry.app` 启动后，在「设置 → 通用」打开「开机自动启动」，系统登录时静默驻留顶部挂线、不弹主窗口。
- **截屏位置急救还原**：若异常退出导致系统截图位置未自动还原，可随时执行 `/Applications/AsseTry.app/Contents/MacOS/assetry --restore-screencapture` 按比较后规则无损恢复。
- **排障与日志**：命令行排障可前台运行 `/Applications/AsseTry.app/Contents/MacOS/assetry` 查看标准错误日志；数据库健康自检可执行 `/Applications/AsseTry.app/Contents/MacOS/assetry --check`。

## 目录导览

- `cmd/assetry/`：Go 主程序启动入口与无头健康检查
- `internal/core/`：核心领域聚合（`LibraryStore`）、Hub 多挂载、资产树与作品版本、精确/视觉去重、队列调度、对账与 SQL 读写，下设 11 个单向依赖子包：
  - `appconfig/`（配置与目录指针）· `ocrhelper/`（Swift 常驻池协议）· `model/`（领域与平台模型）· `libfs/`（安全文件/快照/备份/废纸篓/挂载原语）· `ai/`（OpenAI 兼容客户端与收藏自动标题概要；规则试跑与多模型池待 036 瘦身清理）· `identity/`（ULID 与 `assetry://` URI）· `schema/`（SQLite V1–V7 迁移与 FTS5）· `ingest/`（后台可取消三段式收容）· `bridge/`（浏览器扩展本地桥接服务）· `capture/`（零 TCC 截屏接管）· `pace/`（系统负载节流）
- `internal/facade/`：面向 Vue 主窗的主线程串行能力门面（含书签导入、去重、标签发现与作品导出）与无锁 `assetry-media://` 只读流式媒体服务
- `internal/plugin/`：受控 `assetry-plugin://` 与内置扩展（`quicknote` / `diary`；第三方插件生态已冻结）
- `internal/ui/`：应用总控、后台队列调度、挂载监听、原生 Metal 悬浮挂线与双槽迷你浮窗、Vue 3 主窗与 Untrusted 插件槽接线、偏好持久化
- `frontend/`：Vue 3 + TS 单轨前端（Pond 设计系统与 `go:embed`）；`test/frontend/`：零新增依赖 `node --test` 单测与界面规范守卫
- `ocr-helper/`：独立 Swift 6 Apple Vision OCR / Quick Look / 端侧嵌入 Helper
- `browser-extension/`：Chrome / Edge 浏览器扩展源码；`test/extension/`：零依赖 `node --test` 纯逻辑单测
- `docs/prd.md` · `docs/architecture.md` · `docs/progress.md` · `docs/vision-and-architecture.md` · `DESIGN.md`：产品边界、唯一架构契约、实时进度、长期路线图与界面规范

## 浏览器扩展（v0.3.1）

1. 先启动 AsseTry（默认打开 `~/assetry/` 数据目录并直进主页）。
2. Chrome 打开 `chrome://extensions`，开启「开发者模式」并「加载已解压的扩展程序」，选择本仓库的 `browser-extension/` 目录（Edge 在 `edge://extensions` 操作相同）。
3. 升级旧版时先启动配套桌面端，再在扩展管理页重新加载整个扩展。未配对时点「发起配对」，在桌面主窗允许连接。
4. 点「收集」或按快捷键读取当前页；右键「发送到 AsseTry」读取目标链接内容，跨站时按需授权。单件保存媒体、说明和出处，多件勾选，纯文保存为笔记；无法提取时不创建链接卡。
5. 普通收集进入资产库，已启用平台另有「收藏并整理」支持加标签，X 书签页支持被动、增量和全量同步。

端口默认在 `41627..41646` 区间动态探测并与扩展自动握手（校验 `auth_proof`）；如需锁定固定端口，可用环境变量 `ASSETRY_BRIDGE_PORT` 覆盖并在扩展弹窗填入同一端口。在主窗设置页「通用」分区或应用菜单可重新配对或断开浏览器扩展连接。

## 开源许可

本项目原创代码按 [MIT License](LICENSE) 开源；第三方参考、字体与致谢声明见 [NOTICE](NOTICE)。打包生成的 `.app` 内同时附带 `Contents/Resources/LICENSE.txt` 与 `Contents/Resources/ThirdPartyNotices.txt`。
