# 022 工程还债：四大巨石拆解、调度痛点治理与零依赖前端组件回归测试

- 创建：2026-12-18 ｜ 最近更新：2026-12-18
- 状态：已完成并合入 `main`（特性分支 `refactor/022-engineering-debt` 已清理）

## 要做什么

在不改动用户可见交互、不引入新第三方依赖、不修改 SQLite 表结构的前提下，系统性清理 017–021 快速迭代累积的四类工程债，为后续接入 MCP 与资产蒸馏留出干净骨架：

1. **拆解 `internal/core/store.go`（2,012 行）**：按职责拆分为 `store.go`、`store_search.go`、`store_open.go`、`store_delete.go`、`store_mutate.go` 五个高内聚同包文件，对外导出 API 与行为保持 100% 等价。
2. **Swift 常驻池增加高优抢占车道**：在 `internal/core/ocrhelper/pool.go` 为交互式高频请求（实时混合搜索 `EmbedQuery`、前端可见视口缩略图）提供高优通道（`RunHighPriority` / `Priority` 调度），避免大批量后台 OCR / 向量回填把交互请求堵死在 FIFO 队尾。
3. **拆解 `internal/facade/facade.go` + `extended.go`（2,578 行）与 `Options` 分组收口**：将 38 个平铺回调字段按领域整理为清晰的分组结构（`SystemHooks` / `PreferenceHooks` / `PluginHooks` / `CaptureHooks` / `BackgroundHooks`，保留顶层核心依赖直填简洁性），并将门面按业务域拆分为 `facade.go`、`search.go`、`items.go`、`mounts.go`、`ai_triage.go`、`integrations.go`。
4. **拆解 `internal/ui/app.go`（1,162 行）、统一 5 条后台队列调度与聚焦扫描降噪**：
   - 将 OCR / 缩略图 / 视觉 / 嵌入 / AI 摘要 5 条后台队列泵送收口到 `internal/ui/queues.go` 统一泛型泵送逻辑（集中管理 `pace` 节流、延后重泵、退出守卫与并发上限）；
   - 将挂载异步扫描与聚焦刷新抽至 `internal/ui/mount_scan.go`；窗口获焦扫描自动跳过当前已由健康 `FSEvents` 递归监听覆盖的小型文本挂载（手动重扫与首次启动仍全量扫），降低高频切窗带来的无谓扫盘。
5. **拆解 `frontend/src/App.vue`（878 行）**：抽出 `useSearchState.ts`、`useLayoutState.ts`、`useDesktopEvents.ts` 三个高内聚、可独立单测的 Vue Composable，使根组件回归清晰的布局组装与事件粘合。
6. **补齐零依赖前端组件与 Composable 回归测试**：零新增 npm 依赖（`dependencies` 仍仅保留 `vue`），复用已安装的 `vue` / `vue/server-renderer` / `@vue/compiler-sfc` 与原生 `node --test`，在 `test/frontend/` 新增 3 个 Composable 响应式闭环单测及核心 `.vue` 组件（`GalleryView`、`SettingsModal`、`TriageDeckView`、`SimilarItemsSection`、`RediscoverStrip` 等）模板编译、渲染输出与关键事件绑定回归测试，并纳入 `./scripts/verify.sh`。
7. **校准规范与文档事实源**：同步刷新 `AGENTS.md`（补齐 `frontend/`、`internal/facade/`、`internal/plugin/`、`pace/`、`capture/` 与当前单轨 Vue 3 + Metal 刘海架构）、`docs/vision-and-architecture.md` 工程基线、`docs/architecture.md` 与 `docs/progress.md`。

## 边界与规则

- **架构红线不变**：全仓 `CGO_ENABLED=0`，SQLite V1–V6 历史迁移冻结零改动，写入与内存状态变更严守主线程，R1–R7 + `pace` 叶子包 + `iframe` 禁令 + 扩展权限守卫 + `dependencies` 仅 `vue` 全部保持严格通过。
- **Swift 池高优车道边界**：高优通道只在池内槽位争抢时优先于普通队列获取空闲槽，**不**突破总槽位上限（防 CoreML / Vision 内存暴涨），且取消 `ctx` 后立即退出等待不泄漏信号量。
- **聚焦扫描降噪边界**：仅当挂载满足「已建立活跃 `mountWatchers` 且本次为窗口获焦触发（非手动点击重扫 / 非首次绑库 / 非监听降级态）」时跳过全盘 `WalkDir`；监听创建失败或超限降级时自动恢复聚焦扫描兜底。
- **前端组件测试边界**：零新增任何 `dependencies` 或 `devDependencies`；所有测试通过 `node --test test/frontend/` 直接运行并覆盖真实代码路径，禁止注释断言或靠空 mock 凑绿。

## 不做什么

- 本次**不做**任何新业务功能（不新增界面按钮/设置项、不改动用户可见视觉布局或快捷键语义）；
- 本次**不做** SQLite 表结构迁移或只读连接改造；
- 本次**不做** MCP 协议、`.app` 打包脚本或浏览器扩展改动。

## 什么算做完

- [x] 四大巨石文件全部拆解到位，单文件结构清晰、无无用 `import`/死代码；
- [x] Swift 池高优抢占单测 + 聚焦跳过已监听挂载单测 + `facade` / `ui` 既有全量测试 + `-race` 全部通过；
- [x] 新增零依赖前端 Composable 与核心 `.vue` 组件回归测试全部通过并纳入 `./scripts/verify.sh`（`77/77 pass`）；
- [x] `./scripts/verify.sh` 全量 11 步 + 全部架构安全守卫 + `-race` 全绿并留真实输出；
- [x] 同步更新 `AGENTS.md`、`docs/architecture.md`、`docs/vision-and-architecture.md`、`docs/progress.md` 与 AOCI 认知索引；
- [x] 给出清晰的大白话变更摘要与 3 步手测剧本（不擅自合并进 `main`）。

## 关键决策备注

- 2026-12-18：前端组件回归测试选用「零新增依赖（`vue` + `vue/server-renderer` + `@vue/compiler-sfc` + `node --test`）」，守住 `frontend/package.json` 极简依赖红线；同时顺手治好 Swift 池高低优争抢与聚焦重复扫盘两处调度债。
