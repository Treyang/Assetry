# 026 · 次级抽屉不限深度目录树规格

状态：已按秋老师确认的《Assetry-次级抽屉无限递归预案.html》拍板落地（2026-12-29）。

## 目标与范围

次级抽屉「文件夹」目录树不再限制为最多 3 级，按磁盘已索引子目录层级递归展示与筛选；其余抽屉区域（主级 Rail、「资产库」标题栏、「全部」、标签、顶栏字标与前进箭头对齐规则）保持不变。

## 契约与交互

1. **后端（`internal/facade/facade.go`）**：`buildTreeNodes` 移除 `maxTreeDepth = 3` 截断，按条目 `RelativePath` 完整目录段构建任意深度 `TreeNodeDTO` 树；`Children` 恒为非 `nil` 切片（JSON 输出 `[]` 而非 `null`）；每个节点 `FileCount` 为直属文件数、`TotalCount` 为含所有后代目录的汇总文件数，计数排除收藏绑定项。
2. **前端递归（`SidebarTreeBranch.vue` + `SidebarNav.vue`）**：
   - 通过 `SidebarTreeBranch` 自引用递归渲染任意层级，不设置前端层数上限、不用 iframe；`drawerTree.ts` 的 `normalizeTreeNodes` 兜底归一化 `children` 为数组，`App.vue` 的 `expandMount` 统一走该方法。
   - **缩进与引导线**：第 1、2 级目录保持原版 20px 缩进；第 3 级起子目录容器加 `.is-compact`（`--indent: 12px`），轴线与末端弯钩等比收敛，线干落在父级图标中心、末项只画到本行中线；弯线样式由 `SidebarNav` 通过 `:deep` 统一提供，无重复 CSS。
   - **文字明度**：与原版第 2 级规则一致，第 1 级子目录 `--directory-child`（主对比），第 2 级及更深均使用 `is-third` → `--directory-leaf`（弱对比但可读），悬停/选中恢复主文字色，选中加粗。
   - **点击与图标**：点击未选中文件夹即选中并展开；再次点击当前已选中文件夹原位收起/展开；展开的父目录统一显示打开态文件夹图标，叶目录不渲染 `aria-expanded`；行内溢出隐藏且不撑出横向滚动条。
   - **外部跳转同步**：前进/后退历史或外部路由选中深层目录（`activeScope === 'mount'` 且 `activeSubPath` 非空）时，自动展开挂载与全部祖先目录，未加载该挂载目录树时自动发出 `expand-mount` 请求数据。
   - **键盘**：`↑`/`↓` 在可见目录行间移动焦点，`→` 展开或聚焦首个子行，`←` 收起或回到父目录/挂载行；仅改变焦点，不改动选中状态；输入法合成期间（`isComposing`/`keyCode === 229`）及带修饰键时不拦截；焦点行超出抽屉可见区时平滑纵向滚入（遵守减弱动态）。
   - **目录树刷新**：`refreshBootstrap` 在库数据刷新时同步重新拉取已展开的挂载目录树，保证新增/移动文件后深层计数与子目录及时更新。
3. **抽屉默认宽度**：`useLayoutState` 初始 `sidebarWidth` 从 180 调整为 260（原型拍板默认宽度，便于展示 5–8 级目录）；拖拽范围仍严格钳位在 180–360px，顶栏前进箭头尖端继续按实时 `--window-left-track` 对齐抽屉右分隔线。

## 验收判据（代码固化）

- `internal/facade/facade_test.go`：原 3 级断言更新为第 4 级 `proj/a/b/c` 真实节点与 `Children != nil`；新增 12 层目录树测试，逐层核对 `Depth` / `FileCount` / `TotalCount` 与 JSON 无 `"children":null`。
- `test/frontend/drawer-tree.test.ts`：纯函数缩进/祖先链/空值归一化 + 真实 Vue 递归组件挂载测试（逐级展开至第 9 层、叶节点选中与画廊参数、收起/重展、`aria-expanded`、键盘 `←`/`→`、输入法防误触、外部深层路径自动展开祖先并请求加载）。
- `scripts/verify.sh`：11 步自检全绿，前端测试以 `--test-concurrency=1` 串行文件执行，保留全部原断言与时限防止 CPU 并发抢占导致 10k 基准误超时。
- 隔离 `HOME` 实机 GUI 验证：在临时 HOME 与临时挂载目录下创建 8 层真实目录文件，启动重编后的 `bin/assetry` 展开目录树，核查深层目录可见、点击选中后画廊筛选结果正确、前进箭头对齐右分隔线，不触碰秋老师真实 `~/assetry` 数据。
