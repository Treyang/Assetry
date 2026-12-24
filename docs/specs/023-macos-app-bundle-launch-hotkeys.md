# 023 · 本地 macOS `.app` 打包、开机静默常驻与全局快捷键唤醒
- 创建：2026-12-19 ｜ 最近更新：2026-12-19
- 状态：已完成

## 要做什么

把 `assetry` 从「命令行敲 `./bin/assetry` 运行」推进为「能直接装进 `/Applications/Assetry.app`、开机静默驻留顶部刘海、在任意应用里按全局快捷键随手呼出」的真 macOS 日常桌面应用：

1. **一键本地 `.app` 打包脚本（`scripts/package-app.sh`）**：编译前端、纯 Go 主程序（默认标签，零自测入口）与 Swift release 版 `assetry-ocr-helper`，用系统原生工具生成应用图标（`AppIcon.icns`），组装标准 `dist/Assetry.app`（`Contents/Info.plist` + 内嵌 `MacOS/assetry-ocr-helper` + `Resources/LICENSE.txt` + `Resources/ThirdPartyNotices.txt`）并做本地 ad-hoc 签名；提供 `--install` 参数将成品安全装入 `/Applications/Assetry.app`。
2. **单实例护栏 + 开机静默自启**：通过 `mygo` 原生单实例锁防重复双开（重复点击图标自动唤起已有窗口），并在设置页「通用」分区提供「开机自动启动」开关（底层走 macOS 13+ 原生登录项 `SMAppService`，无需辅助功能权限）；系统登录自动启动时**仅静默驻留顶部刘海，不弹主窗口**。
3. **3 项可配置全局快捷键**：基于 `mygo.GlobalShortcut`（零辅助功能 TCC 权限）默认注册：
   - `⌘⇧K`（`CmdOrCtrl+Shift+K`）：随时呼出/收起「迷你快搜」浮窗
   - `⌘⇧N`（`CmdOrCtrl+Shift+N`）：随时呼出/收起「快速记录」浮窗
   - `⌘⇧L`（`CmdOrCtrl+Shift+L`）：随时展开/收起顶部挂线刘海
   设置页「通用」分区支持逐项开关、录入改键、一键恢复默认，并如实展示每项快捷键的注册状态（已生效 / 未启用 / 键位冲突）。

## 边界与规则

- **零新增依赖 / 零 SQLite 迁移 / 零核心污染**：全程复用已有 `mygo` 与 macOS 原生工具链（`sips`/`iconutil`/`codesign`/`plutil`），严禁新增 Go/Swift/npm 依赖；快捷键配置只落 `preferences.json`，不进入 SQLite 或 `internal/core/`。
- **诚实降级**：从非 `.app` 裸二进制（如 `./bin/assetry`）启动时，如实提示「需从 Assetry.app 启动后才能注册为 macOS 登录项」，绝不伪装开启成功；某快捷键已被其他应用占用时，单条如实显示冲突提示，不影响其余快捷键与主应用运行。
- **配置校验与向后兼容**：快捷键必须含至少一个修饰键 + 非修饰主键，且 3 项之间不得重复；旧版 `preferences.json` 缺失 `hotkeys` 字段时自动回填默认 3 键，用户手动关闭后持久化保留关闭态，重启不覆写。
- **隔离测试零碰撞**：单实例锁支持 `ASSETRY_ALLOW_MULTI_INSTANCE=1` 跳过（`scripts/smoke-test.sh` 默认注入），确保自动化冒烟永不与本机运行中的 `/Applications/Assetry.app` 抢锁或相互干扰；所有单测通过可注入假注册器验证，不触碰宿主机全局热键或登录项。
- **退出清理**：`finalizeQuit` 退出链路统一注销全部全局快捷键（`UnregisterAll`），不留孤儿热键或残留进程。

## 不做什么

- 本次不做 Apple Developer ID 公证、DMG 拖拽安装器、自动在线更新（Sparkle/更新源）或开源发布流程；
- 本次不新增菜单栏状态图标（保留已有顶部刘海 + Dock 图标形态）；
- 本次不动 SQLite 表结构，也不做本地 MCP。

## 什么算做完

- [x] Go 单测（快捷键校验/去重/冲突/静默登录启动/单实例参数/偏好持久化）与前端纯逻辑单测（快捷键格式化、键盘录入、冲突校验）全部通过，`-race` 无竞态；
- [x] `./scripts/verify.sh` 11 步 + 全量架构安全守卫 + `-race` 全部通过；
- [x] `./scripts/package-app.sh` 产出完整 `dist/Assetry.app`（含 `Contents/Frameworks/libSqlitecore.dylib`、`Contents/MacOS/assetry-ocr-helper`、`Contents/Resources/AppIcon.icns`、`Contents/Resources/LICENSE.txt`、`Contents/Resources/ThirdPartyNotices.txt`），通过 `plutil -lint`、`codesign --verify --deep --strict`、内嵌 `assetry-ocr-helper --serve` 握手与隔离 `HOME` 实机 GUI 验收（含截图核查设置页「常驻与全局快捷键」区），零残留进程且宿主机 `com.apple.screencapture` 零污染；
- [x] 按秋老师拍板将验收通过的成品安装至 `/Applications/Assetry.app` 并核验签名、内嵌 Helper 与设置页实机呈现；
- [x] 更新 `docs/architecture.md`、`docs/progress.md`、`README.md` 与 AOCI 索引。
