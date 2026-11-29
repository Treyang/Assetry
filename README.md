# assetry

macOS 优先的原生轻量灵感与本地资产管家——融合「屏幕顶部刘海悬浮操作盘 + 单文件夹自包含解耦存储」体验，去掉重型功能与强迫症负担，专注随手收容、端侧 Apple Vision OCR 识图、中文全文检索与轻量复用。

## 技术栈

- **主程序**：Go 1.27+（`CGO_ENABLED=0` 纯 Go）+ **`github.com/egoist/mygo`**（`mygo/ui` Metal GPU 原生界面 + `purego` 系统桥接）+ SQLite
- **端侧 OCR Helper**：`ocr-helper/` 小型独立 Swift 6 包，调用 macOS 原生 Apple `Vision`（`VNRecognizeTextRequest`，零额外模型下载）
- **浏览器扩展（v0.2）**：`browser-extension/` Chrome / Edge 共用的 Manifest V3 扩展（纯原生 JS、零构建），经本机 `127.0.0.1:41627` 与主程序通信

## 常用命令

```bash
# 一键全量构建与自检（Go 格式检查/主程序构建/单测/健康检查 + Swift OCR Helper 构建/识图单测/健康检查 + 浏览器扩展静态检查）
./scripts/verify.sh

# 单独构建并启动主程序
CGO_ENABLED=0 go build -o bin/assetry ./cmd/assetry
./bin/assetry
```

## 目录导览

- `cmd/assetry/`：Go 主程序启动入口
- `internal/core/`：自包含目录校验、领域模型、状态机、OCR Helper 调度桥接与单元测试
- `internal/core/bridge/`：浏览器扩展本地桥接服务（配对、鉴权、限流、桌面端代下载图片）
- `internal/ui/`：`mygo` + `mygo/ui` 原生窗口（路径引导、顶部刘海悬浮操作盘、三栏极简主窗口）
- `ocr-helper/`：独立小型 Swift Apple Vision OCR Helper（仅负责端侧图片识字）
- `browser-extension/`：Chrome / Edge 浏览器扩展源码
- `docs/prd.md` · `docs/architecture.md` · `docs/progress.md`：产品边界、唯一架构契约与实时进度
- `docs/references/refto-spec.md`：前期调研参考规格书

## 浏览器扩展（v0.2）

1. 先启动 assetry 并选好资产库。
2. Chrome 打开 `chrome://extensions`，打开右上角「开发者模式」，点「加载已解压的扩展程序」，选本仓库的 `browser-extension/` 目录（Edge 在 `edge://extensions` 操作相同）。
3. 点扩展图标里的「连接 assetry」，assetry 主窗会弹出确认卡，点「允许连接」。之后网页右键「发送到 assetry」可以收集链接、文字和图片；打开 X 书签页会自动同步。

端口默认 `41627`，被占用时可用环境变量 `ASSETRY_BRIDGE_PORT` 改，并在扩展弹窗里填同一个端口。点 assetry 菜单「断开浏览器扩展连接」可以撤销全部配对。
