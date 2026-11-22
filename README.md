# astudio

macOS 原生轻量灵感与本地资产管家——参考 Refto 的「屏幕刘海操作盘 + 单文件夹自包含库」体验，去掉重型功能与强迫症负担，专注随手收容、OCR 识图文字、中文全文秒搜与轻量整理。

## 环境要求

- macOS 15+（Apple Silicon / CommandLineTools Swift `6.3+`，无需安装完整 Xcode）

## 常用命令

```bash
# 一键编译 + 运行单测 + 启动最小入口（自动适配 CommandLineTools / Xcode）
./scripts/verify.sh

# 单独编译或运行占位入口
swift build
swift run AStudio
```

## 目录导览

- `Sources/AStudioCore/`：存储路径解耦、SQLite 索引、OCR 与检索核心逻辑
- `Sources/AStudio/`：SwiftUI + AppKit 界面与顶部刘海操作盘
- `Tests/AStudioTests/`：核心单元测试
- `docs/prd.md` · `docs/architecture.md` · `docs/progress.md`：产品边界、唯一架构契约与实时进度
- `docs/references/refto-spec.md`：Refto 深度解析与实测像素规格书
