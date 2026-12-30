# assetry

macOS 优先的原生轻量灵感与本地资产管家——融合「屏幕顶部刘海悬浮操作盘 + 去主库多文件夹挂载（`~/assetry/` 可见数据目录 + 外部文件夹零 `.assetry` 污染）」体验，区分「资产 / 原始资料 / 独立收藏夹」三层空间，专注随手收容、端侧 Apple Vision OCR 识图、防臃肿中文全文检索、文档/日记工作台与轻量复用。

## 技术栈

- **主程序**：Go 1.27+（`CGO_ENABLED=0` 纯 Go）+ **`github.com/egoist/mygo`**（原生 Metal 挂线刘海 + 单轨 Vue 3 主窗 WebView + `purego` 系统桥接）+ SQLite（V1–V6）
- **单轨前端（`frontend/`）**：Vue 3 + TypeScript + Vite（主入口使用 `vue`，模型、PDF 和压缩文档分别按需加载 `three`、`pdfjs-dist` 和 `fflate`，经 `go:embed` 随单二进制打包）
- **端侧 OCR / 缩略图 / 嵌入 Helper**：`ocr-helper/` 小型独立 Swift 6 包，以 `--serve` 常驻池调用 Apple `Vision`、`QuickLookThumbnailing` 与 `NLContextualEmbedding`（零额外模型下载）
- **浏览器扩展（v0.3）**：`browser-extension/` Chrome / Edge 共用的 Manifest V3 扩展（纯原生 JS、零构建、零 npm 依赖），经本机 `127.0.0.1` 动态端口（默认区间 `41627..41646`）与主程序通信

## 常用命令

```bash
# 一键全量构建与自检（Go 格式/构建/单测/-race/迁移自检 + Swift Helper + 架构安全守卫 + 前端 80 项与扩展单测）
./scripts/verify.sh

# 打包本地 macOS .app（产物落位 dist/Assetry.app，内嵌 Swift Helper、libSqlitecore.dylib 与许可/致谢文件）
./scripts/package-app.sh

# 打包并安装到 /Applications/Assetry.app（可配合设置页开启「开机自动启动」）
./scripts/package-app.sh --install

# 单独开发运行（首启自动创建 ~/assetry/ 并直进主页）
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry
./bin/assetry
```

## 日常使用与排障

- **默认全局快捷键**（零辅助功能权限，均可在「设置 → 通用 → 常驻与全局快捷键」改键或开关）：
  - `⌘⇧K`：随时呼出 / 收起「迷你快搜」浮窗
  - `⌘⇧N`：随时呼出 / 收起「快速记录」浮窗
  - `⌘⇧L`：随时展开 / 收起顶部挂线刘海
- **开机静默常驻**：从 `/Applications/Assetry.app` 启动后，在「设置 → 通用」打开「开机自动启动」，系统登录时将仅静默驻留顶部刘海、不弹主窗口。
- **截屏位置急救还原**：若异常退出导致系统截图位置未自动还原，可随时在终端执行 `/Applications/Assetry.app/Contents/MacOS/assetry --restore-screencapture` 按比较后规则无损恢复。
- **排障与日志**：命令行排障可直接前台运行 `/Applications/Assetry.app/Contents/MacOS/assetry` 查看标准错误日志；数据库健康自检可执行 `/Applications/Assetry.app/Contents/MacOS/assetry --check`。

## 目录导览

- `cmd/assetry/`：Go 主程序启动入口与无头健康检查
- `internal/core/`：核心领域聚合（`LibraryStore`）、Hub 多挂载、工作台编排、队列调度、对账与 SQL 读写，下设 9 个单向依赖子包：
  - `appconfig/`（配置文件与目录指针）· `ocrhelper/`（Swift Helper 协议）· `model/`（领域模型）· `libfs/`（安全文件/备份/废纸篓/挂载原语）· `ai/`（OpenAI 兼容客户端、模型池与规则）· `identity/`（ULID 与 `assetry://` URI）· `schema/`（SQLite V1–V4 迁移与 FTS5）· `ingest/`（后台可取消三段式收容）· `bridge/`（浏览器扩展本地桥接服务）
- `internal/ui/`：`mygo` + `mygo/ui` 原生窗口（顶部刘海操作盘、三栏极简主窗、文件夹工作台与编辑器、独立设置窗口）与桥接接线
- `ocr-helper/`：独立小型 Swift Apple Vision OCR / Quick Look Helper
- `browser-extension/`：Chrome / Edge 浏览器扩展源码；`test/extension/`：零依赖 `node --test` 纯逻辑单测
- `docs/prd.md` · `docs/architecture.md` · `docs/progress.md` · `docs/vision-and-architecture.md`：产品边界、唯一架构契约、实时进度与长期蓝图
- `docs/references/refto-spec.md`：前期调研参考规格书

## 浏览器扩展（v0.3）

1. 先启动 assetry（默认直接打开 `~/assetry/` 数据目录并进入主页）。
2. Chrome 打开 `chrome://extensions`，打开右上角「开发者模式」，点「加载已解压的扩展程序」，选本仓库的 `browser-extension/` 目录（Edge 在 `edge://extensions` 操作相同）。
3. 升级旧版时先启动配套桌面端，再在扩展管理页重新加载整个扩展。未配对时点「发起配对」，在桌面主窗允许连接。
4. 点「收集」或按快捷键读取当前页。右键「发送到 assetry」读取目标链接内容，跨站时按需授权。单件保存媒体、说明和出处，多件勾选，纯文保存为笔记。无法提取时请打开目标页重试，不创建链接卡。
5. 普通收集进入资产库。已启用的平台另有「收藏并整理」，可以加标签。X 书签页保留被动、增量和全量同步。

端口默认在 `41627..41646` 区间动态探测并与扩展自动握手（校验 `auth_proof`）；如需锁定固定端口，可用环境变量 `ASSETRY_BRIDGE_PORT` 覆盖并在扩展弹窗填入同一端口。在独立设置窗「通用」分区或应用菜单可重新配对或断开浏览器扩展连接。

## 开源许可

本项目原创代码按 [MIT License](LICENSE) 开源；第三方参考、字体与致谢声明见 [NOTICE](NOTICE)。打包生成的 `.app` 内同时附带 `Contents/Resources/LICENSE.txt` 与 `Contents/Resources/ThirdPartyNotices.txt`。
