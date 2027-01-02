// 本次开发会话交互规范集中守卫（对应 AGENTS.md 第 4 节第 6–12 条）：
// 1) 顶栏分级存放与单行自适应、视图调节 Vue Teleport 浮层
// 2) 检查器头部精简、按需展示、复制菜单 2 项与左对齐、预览无提示
// 3) 卡片单击开详情、双击策略区分、卡片无重复操作、收藏卡片去重与防截断
// 4) Toast 顶栏下方居中浅色毛玻璃细条、关闭叉号静止、原生覆盖层一致
// 5) 性能红线：缩放无 rAF 滞后、大原图禁回退、AI 真取消
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { itemIsReadOnly } from '../../frontend/src/utils/format.ts'

const read = (rel: string) => readFileSync(new URL(`../../frontend/src/${rel}`, import.meta.url), 'utf8')
const readRepo = (rel: string) => readFileSync(new URL(`../../${rel}`, import.meta.url), 'utf8')

test('便签小窗原生顶栏跟随主题，打开便签板仅走先保存草稿的入口', () => {
  const native = readRepo('internal/ui/notch.go').split('func (a *AppController) ensureMiniWindow')[1]
  assert.doesNotMatch(native, /#F7F5F0|#EFE9DC|#E4DAC4/i)
  assert.match(native, /slot != miniSlotPlugin \|\| pid != plugin.BuiltinQuickNoteID/)
  assert.match(readRepo('internal/plugin/builtin/quicknote/app.js'), /mini-board-link[\s\S]*?flushDraft\(\)\.then[\s\S]*?openSidebarPage\('board'\)/)
  const app = read('App.vue')
  assert.match(app, /const openPluginPage = [\s\S]*?activePluginPage\.value = [\s\S]*?selectRailSection\('extensions'\)/)
  assert.match(app, /const activeMountView = computed\(\(\) => activePluginPage\.value \? null/)
  assert.match(app, /@open-plugin-page="openPluginPage"/)
})

test('无挂载的网页链接和摘录可编辑、删除，文件与只读库仍受保护', () => {
  const mounts = new Map()
  for (const kind of ['link', 'note']) {
    const item = { kind, space: 'mount', mountUid: '' }
    assert.equal(itemIsReadOnly(item, mounts, false), false)
    assert.equal(itemIsReadOnly(item, mounts, true), true)
    assert.equal(itemIsReadOnly({ ...item, mountUid: '失联' }, mounts, false), true)
    assert.equal(itemIsReadOnly({ ...item, relativePath: 'file.md' }, mounts, false), true)
  }
  assert.equal(itemIsReadOnly({ kind: 'image', space: 'mount', mountUid: '' }, mounts, false), true)
  const mounted = { kind: 'note', space: 'mount', mountUid: '目录' }
  for (const [state, capability, locked] of [['online', 'read_write', false], ['offline', 'read_write', true], ['online', 'read_only', true]]) {
    mounts.set('目录', { state, capability })
    assert.equal(itemIsReadOnly(mounted, mounts, false), locked)
  }
})

test('规范 6：顶栏只放通用功能、强制单行自适应，视图调节用 Vue Teleport 浮层', () => {
  const toolbar = read('components/TopToolbar.vue')
  assert.ok(!toolbar.includes('记一条'), '通用顶栏不得常驻文档/便签专属的「记一条」')
  assert.ok(read('components/DocsWorkbench.vue').includes('记一条'), '「记一条」应归属文档/便签分级视图')
  assert.match(toolbar, /\.topbar \{[^}]*flex-wrap: nowrap;/, '顶栏必须强制单行')
  assert.ok(!/flex-wrap:\s*wrap/.test(toolbar) && !toolbar.includes('flex-basis: 100%'), '顶栏不得在窄窗下把搜索框折到第二行')
  assert.ok(!/@media[^{]*\{[\s\S]*?\.topbar[^}]*flex-wrap:\s*wrap/.test(toolbar), '不得用媒体查询让顶栏换行')
  assert.match(toolbar, /\.search-shell \{[^}]*flex: 1 1 \d+px;/, '搜索框应随窗宽弹性收窄')
  assert.ok(!toolbar.includes('popovertarget') && !/<[^>]*\spopover[\s=>]/.test(toolbar), '视图调节不得依赖原生 popover')
  assert.ok(!/position-area\s*:/.test(toolbar), '视图调节不得使用 position-area 锚点定位')
  assert.match(toolbar, /<Teleport to="body"><div v-if="viewOptionsOpen"/, '视图调节面板应由 Vue Teleport + v-if 控制')
  assert.match(toolbar, /<div v-if="showViewOptions" class="view-options-wrap">/, '视图调节入口仅在支持的视图展示')
  assert.ok(read('App.vue').includes(':show-view-options="galleryStageVisible"'), '视图调节入口仅限资产画廊')
})

test('规范 7/8：检查器头部精简、按需隐藏不支持入口、复制菜单 2 项且左对齐、预览无提示', () => {
  const inspector = read('components/InspectorPanel.vue')
  const header = inspector.match(/<header class="inspector-head">[\s\S]*?<\/header>/)?.[0] ?? ''
  assert.ok(header.length > 0, '应能定位检查器头部')
  assert.ok(!/<h[1-6]\b/.test(header) && !header.includes('inspector-title'), '检查器头部不得重复显示条目名或大标题')
  assert.ok(!header.includes('name="close"') && !header.includes('×') && !/关闭详情|关闭检查器/.test(header), '检查器头部不得放 × 关闭按钮')
  assert.ok(!header.includes('默认 App 打开') && !header.includes('默认工具打开') && !header.includes('name="external"'), '检查器打开动作只保留直达在访达中显示')
  assert.ok(!header.includes('name="eye"'), '检查器头部不应保留快速预览眼睛图标')

  // 按需展示：不支持时直接不渲染，不以灰置展示
  assert.match(inspector, /<button v-if="canRevealInFinder"[^>]*data-tooltip="在访达中显示"/, '无本地文件或缺失文件时不显示访达按钮')
  assert.ok(inspector.includes('const canRevealInFinder = computed(() => Boolean(props.item.localFilePath) && !props.item.missing)'), '访达按钮支持条件应为存在本地文件且未缺失')
  assert.ok(!/:disabled="!item\.localFilePath"/.test(inspector), '访达按钮不得以灰置形式展示')
  assert.match(inspector, /<button v-if="!isReadOnly"[^>]*aria-label="移入废纸篓"/, '只读条目不显示移入废纸篓')
  assert.match(inspector, /<button v-if="item\.space !== 'collection' && !isReadOnly && !screenshot"/, '只读、收藏或截屏条目不显示精选')
  assert.ok(inspector.includes('@dblclick="beginInlineTitleEdit"') && inspector.includes('class="inline-title-form"') && inspector.includes('class="icon-btn inline-title-confirm"'), '标题须支持双击原地变为命名框并配确认按钮')
  assert.ok(!inspector.includes('renameOpen') && !inspector.includes('rename-form') && !inspector.includes('>重命名</button>'), '须彻底移除悬停重命名按钮与下方独立命名框')
  assert.ok(inspector.includes('class="icon-btn tag-add-trigger"') && inspector.includes('class="inline-tag-form"') && inspector.includes('rankTagsForItem'), '标签区须只在标题栏右侧保留单个 +（点击变输入框）并按相关性排序复用全部标签')
  assert.ok(!inspector.includes('add-tag-form') && !inspector.includes('tag-remove'), '标签区不应再保留常驻输入框与小叉号按钮')
  assert.ok(inspector.includes('v-else-if="isReadOnly && item.tags.length"'), '只读条目仅展示已选标签且不显示新增与切换入口')
  assert.match(inspector, /<button v-if="!isReadOnly"[^>]*@click="retryOcr">重新识别/, '只读条目不显示重新识别')
  assert.ok(inspector.includes('<button v-if="item.missing && !isReadOnly" type="button" class="btn btn-subtle relink-btn"'), '只读条目不显示重新关联')
  assert.ok(inspector.includes('<section v-if="canSaveToAsset" class="inspector-section collection-save"'), '不可转存时隐藏转存区')
  assert.ok(inspector.includes("const canSaveToAsset = computed(() => props.item.space === 'collection' && !props.libraryReadOnly && writableMounts.value.length > 0)"), '转存区仅在收藏条目、库可写且有可写文件夹时展示')

  // 复制菜单：恰好 2 项、Teleport 置顶浮层、紧凑无宽空隙、默认向右弹出且抑制触发器气泡
  assert.ok(inspector.includes('<Teleport to="body">') && inspector.includes('class="head-popover"'), '详情栏弹出菜单须 Teleport 到 body 置顶渲染，防被遮挡或裁切')
  const popoverRule = inspector.match(/\.head-popover\s*\{([^}]*)\}/)?.[1] ?? ''
  assert.ok(popoverRule.includes('position: fixed') && popoverRule.includes('z-index: 220'), '详情栏弹出菜单须使用高 z-index fixed 浮层置顶')
  assert.ok(popoverRule.includes('width: max-content') && !popoverRule.includes('min-width: 152px'), '详情栏弹出菜单须紧凑贴合内容，严禁留出宽空隙')
  assert.ok(inspector.includes('window.innerWidth - mw - pad), r.left'), '详情栏弹出菜单须默认向右弹出（左沿对齐触发按钮）')
  assert.ok(read('components/IconTooltipHost.vue').includes("aria-expanded') === 'true'"), '菜单展开时须自动抑制触发器悬停气泡，防遮挡菜单')
  const menu = inspector.match(/<div v-if="copyMenuOpen" class="head-popover"[\s\S]*?<\/div>/)?.[0] ?? ''
  assert.equal((menu.match(/role="menuitem"/g) ?? []).length, 2, '复制菜单应恰好包含 2 项')
  assert.ok(menu.includes('复制资产') && menu.includes('复制路径') && menu.includes('复制链接'), '复制菜单应为复制资产 + 复制路径（仅链接时显示复制链接）')
  assert.ok(!/Markdown/i.test(menu), '复制菜单不得包含 Markdown 链接')
  assert.match(menu, /<button v-if="canCopyPath"[^>]*>/, '既无路径又无链接时不显示复制路径')
  assert.match(inspector, /\.head-popover button \{[^}]*justify-content: flex-start;/, '复制菜单按钮须严格左对齐')
  assert.match(read('components/ContextMenu.vue'), /\.ctx-menu button, \.ctx-submenu button \{[^}]*justify-content: flex-start;/, '右键菜单按钮须严格左对齐')
  const ctxMenuSrc = read('components/ContextMenu.vue')
  assert.ok(ctxMenuSrc.includes("kind: 'asset'") && ctxMenuSrc.includes('复制资产') && ctxMenuSrc.includes("kind: 'path'") && ctxMenuSrc.includes('复制路径') && !/Markdown/i.test(ctxMenuSrc) && !ctxMenuSrc.includes("kind: 'markdown'"), '右键菜单复制项须与详情栏同步为「复制资产 + 复制路径/链接」，禁止残留 Markdown 链接')

  // 预览：双击快速预览，无提示浮层
  const preview = inspector.match(/<button[^>]*class="preview-box"[^>]*>/)?.[0] ?? ''
  assert.ok(preview.includes('@dblclick=') && preview.includes("action: 'quicklook'"), '预览图双击应触发快速预览')
  assert.ok(!preview.includes('data-tooltip=') && !inspector.includes('preview-hint') && !inspector.includes('>双击快速预览<'), '预览框不得显示双击快速预览提示')
})

test('规范 9：单击开详情、双击策略区分、卡片无重复操作、收藏卡片去重且不裁半', () => {
  const app = read('App.vue')
  const gallery = read('components/GalleryView.vue')
  const feed = read('components/CollectionsFeed.vue')

  const sel = app.slice(app.indexOf('function selectItem('), app.indexOf('const navigateItem'))
  assert.ok(sel.includes("if (!pluginStageActive.value && viewMode.value !== 'docs') inspectorEnabled.value = true"), '单击卡片应自动展开右侧详情栏')
  assert.ok(feed.includes('@click="emit(\'select-item\', row.id, $event)"') && gallery.includes('@click="emit(\'select-item\', item.id, $event)"'), '收藏卡与画廊卡单击都应走 selectItem')

  assert.ok(gallery.includes('@dblclick="emit(\'open-item\', item.id)"'), '资产卡片双击应请求打开')
  assert.ok(app.includes('@open-item="openItem({ itemId: $event, action: \'default\' })"'), '资产卡片双击应以默认应用打开')
  assert.ok(feed.includes(`@dblclick="emit('open-item', { itemId: row.id, action: 'source' })"`), '收藏帖子卡片双击应打开原帖链接')
  assert.ok(feed.includes('@contextmenu.prevent=') && gallery.includes('@contextmenu='), '卡片右键菜单应保留')

  for (const s of ['选择可写文件夹', '转存为资产', '更多操作', 'save-target', 'post-actions']) assert.ok(!feed.includes(s), `收藏卡片不应保留与详情栏重复的操作：${s}`)
  assert.ok(!gallery.includes('card-menu-btn') && !gallery.includes('更多操作'), '画廊卡片不应保留悬停更多操作按钮')

  assert.doesNotMatch(feed, /post-primary-tag|<time/)
  assert.match(feed, /class="post-format"/)
  assert.ok(!feed.includes('extractDomain(') && !/post-domain">\s*\{\{[^}]*domain/i.test(feed), '收藏卡片左上角不应展示来源域名')
  assert.ok(!feed.includes('post-foot') && !feed.includes('post-tags'), '收藏卡片底部不应重复展示标签行')
  assert.ok(!feed.includes('媒体</span>') && !/mediaCount|媒体数/.test(feed), '收藏卡片不应展示媒体计数')
  assert.match(feed, /\.post-main > \* \{ flex-shrink: 0; \}/, '收藏卡片正文各行不得被 flex 压缩')
  assert.match(feed, /\.post-excerpt \{[^}]*-webkit-line-clamp: 2;[^}]*max-height: calc\(1\.55em \* 2\);/, '摘要高度应与两行行高精确匹配，避免裁半')
})

test('规范 10：Toast 顶栏下方居中、浅色毛玻璃细条、关闭叉号静止，原生覆盖层一致', () => {
  const app = read('App.vue')
  assert.match(app, /\.toast-stack \{[^}]*top: calc\(var\(--window-bar-height, 48px\) \+ \d+px\);[^}]*left: 50%;[^}]*transform: translateX\(-50%\);/, 'Toast 应位于顶栏正下方居中')
  assert.match(app, /\.toast-bar \{[^}]*min-height: 30px;/, 'Toast 应为约 30px 高的细条')
  assert.match(app, /\.toast-bar \{[^}]*background: color-mix\(in srgb, var\(--ds-background-elevated\) 90%, transparent\);[^}]*backdrop-filter: blur\(/, 'Toast 应采用浅色毛玻璃')
  assert.ok(!app.includes('background: var(--ds-background-inverse)'), 'Toast 不应使用反色大胶囊')
  assert.ok(app.includes('<IconSvg name="close" :size="14" disable-motion />'), 'Toast 关闭叉号应禁用动效')
  const closeCss = app.match(/\.toast-bar \.toast-close:hover \{[^}]*\}/)?.[0] ?? ''
  assert.ok(!/rotate|transform/.test(closeCss), 'Toast 关闭叉号悬停不得旋转')

  const native = readRepo('internal/ui/app.go')
  const overlay = native.slice(native.indexOf('func (a *AppController) renderOverlayToasts'), native.indexOf('func emitVuePayload'))
  assert.ok(overlay.length > 0, '应能定位原生覆盖层 Toast 渲染函数')
  assert.match(overlay, /\.Top\(58\)/, '原生覆盖层 Toast 应位于顶栏（48px）下方')
  assert.match(overlay, /AlignItems\(ui\.Center\)/, '原生覆盖层 Toast 应居中')
  assert.match(overlay, /ui\.RGBA\(255, 255, 255, 0\.92\)/, '原生覆盖层 Toast 浅色模式应为浅色底')
  assert.match(overlay, /Radius\(10\)/, '原生覆盖层 Toast 圆角应与前端 10px 一致')
  assert.ok(!/Rotate/.test(overlay), '原生覆盖层 Toast 关闭叉号不得旋转')
})

test('规范 12：缩放无 rAF 滞后、大原图禁作卡片缩略图回退、AI 操作支持真实后端取消', () => {
  for (const rel of ['components/GalleryView.vue', 'components/CollectionsFeed.vue']) {
    assert.ok(!read(rel).includes('resizeFrame = requestAnimationFrame('), `${rel} 缩放不得套 rAF 延迟更新`)
  }
  assert.ok(read('components/GalleryView.vue').includes('cardThumbnailUrl('), '画廊卡片应走缩略图策略')
  const format = read('utils/format.ts')
  assert.match(format, /SMALL_ORIGINAL_FALLBACK_MAX_BYTES = 256 \* 1024/, '仅 <=256 KiB 小图允许回退原图')
  assert.ok(read('api/client.ts').includes("callVoid('CancelAIAction'"), 'AI 操作应支持真实后端取消')
})

test('规范 13：外框去重描边、插件页贴实不遮挡悬浮标签、插件排版与主界面单一真源同步', () => {
  // 1. 窗口与独立栏外边界保留 0.5px 浅边缘线，严禁重描边或系统轮廓重影
  const nativeApp = readRepo('internal/ui/app.go')
  assert.match(nativeApp, /TitleBarStyle: mygo\.TitleBarHiddenInset, Transparent: true, DisableShadow: true/, '透明主窗须关闭系统轮廓阴影避免外框与透明间隙出现重描边')
  const app = read('App.vue')
  const appBefore = app.match(/\.app-shell::before \{([^}]+)\}/)?.[1] ?? ''
  assert.ok(appBefore && appBefore.includes('inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle)'), '主窗外框 .app-shell::before 应保留 0.5px 浅边缘线')
  const rail = read('components/PrimaryRail.vue')
  const railShell = rail.match(/\.primary-rail::before, \.rail-footer \{([^}]+)\}/)?.[1] ?? ''
  assert.ok(railShell && railShell.includes('inset 0 0 0 var(--ds-border-width) var(--ds-border-subtle)') && !/gradient/.test(railShell), '独立栏外框与底组应保留 0.5px 浅边缘线且无渐变重影')

  // 2. 插件主页面贴实主内容区，严禁遮挡主窗悬浮标签（tooltip 覆盖层 ZIndex 必须高于插件槽）
  assert.match(app, /<PluginSlotHost[^>]*flush[^>]*class="plugin-page-host"/, '插件主页面必须 flush 贴实主内容区，禁漂浮框线')
  assert.match(app, /<IconTooltipHost :overlay-active="hasActivePluginSlot" \/>/, '插件槽激活时 IconTooltipHost 必须接入原生顶层覆盖层')
  const tipHost = read('components/IconTooltipHost.vue')
  assert.match(tipHost, /setOverlayTooltip\(/, 'IconTooltipHost 必须同步顶层覆盖层悬浮标签')
  assert.match(tipHost, /'is-open': visible && !overlayActive/, '覆盖层接管时应隐藏底层 DOM 气泡防双影')
  const renderMain = nativeApp.slice(nativeApp.indexOf('func (a *AppController) renderMainWindow'), nativeApp.indexOf('func emitVuePayload'))
  const slotZ = Number(renderMain.match(/ui\.WebView\(c, slotWV\)[^;\n]*\.ZIndex\((\d+)\)/)?.[1] ?? 0)
  const tipZ = Number(renderMain.match(/renderOverlayTooltip[\s\S]*?\.ZIndex\((\d+)\)\.PassThrough\(\)/)?.[1] ?? 0)
  assert.ok(slotZ > 0 && tipZ > slotZ, `原生覆盖层悬浮标签 ZIndex(${tipZ}) 必须严格高于插件槽 ZIndex(${slotZ}) 且 PassThrough`)

  // 3. 插件字体、基准字号、字阶、行高与间距必须与主界面单一真源严格一致
  const tokens = read('styles/ds/tokens.css')
  for (const name of ['--ds-text-micro', '--ds-text-mini', '--ds-text-small', '--ds-text-body', '--ds-text-heading', '--ds-text-title', '--ds-text-display']) {
    assert.match(tokens, new RegExp(`${name}:(?:calc\\()?var\\(--ds-ui-font-size\\)`), `tokens.css 中 ${name} 必须由 --ds-ui-font-size 派生，保证主界面与插件同步缩放`)
  }
  assert.match(tokens, /:lang\(zh\)\{[^}]*text-autospace:normal/, 'tokens.css 须包含共享 CJK 排版规则供主窗与插件共用')
  const pondJs = readRepo('internal/plugin/builtin/pond.js')
  assert.ok(!/fontSizePx[\s\S]{0,60}\*\s*\(?Number\(prefs\.fontScale\)/.test(pondJs), 'pond.js 严禁将已折算的 fontSizePx 二次乘以 fontScale')
  assert.match(pondJs, /host\.on\('theme'/, 'pond.js 必须实时响应主窗外观广播')
  const pluginWiring = readRepo('internal/ui/plugin_wiring.go')
  assert.match(pluginWiring, /for _, cached := range a\.builtinEditors[\s\S]*?emitToPluginWebView\(wv, "theme"/, '偏好变更必须同时广播至后台缓存的内置插件页（日记/便签）')
  for (const id of ['diary', 'quicknote']) {
    const css = readRepo(`internal/plugin/builtin/${id}/style.css`)
    assert.doesNotMatch(css, /font-size:\s*[.\d]+(?:px|rem|em)/, `${id} 严禁硬编码字号`)
    assert.doesNotMatch(css, /font-size:\s*var\(--ds-ui-font-size\)/, `${id} 正文与组件应统一使用 --ds-text-* 语义字阶令牌`)
    assert.doesNotMatch(css, /font-family:\s*["']/, `${id} 严禁硬编码自定义字体族`)
    assert.doesNotMatch(css, /border-radius:\s*(?:16px|999px|9999px)/, `${id} 严禁硬编码圆角，必须使用 --ds-radius-* 令牌`)
    assert.doesNotMatch(css, /line-height:\s*\d+px/, `${id} 严禁硬编码像素行高，必须使用 --ds-leading-* 令牌`)
    assert.doesNotMatch(css, /(?:padding|margin|gap):\s*(?:\d*\.?\d+px\s+)*(?:3px|5px|7px|9px|14px|22px)\b/, `${id} 严禁使用脱离 4px 栅格的硬编码间距`)
  }

  // 4. 全资产检查器双击统一进快速查看大页，3D 画布退出大页不得残留大尺寸裁切
  const inspector = read('components/InspectorPanel.vue')
  assert.match(inspector, /<section class="preview-section"[^\n]*@dblclick\.capture="quickLookPreview"/, '检查器预览区必须统一捕获双击触发快速查看')
  assert.match(read('components/ModelPreview.vue'), /renderer\?\.setSize\(width,height,false\)/, '3D 画布缩放必须使用 updateStyle=false 避免退出大页后裁切')

  // 5. 浏览器扩展剪藏失败零残留：写请求发出后禁跨端口重投，桌面端查重走只读路径
  assert.match(readRepo('browser-extension/background.js'), /if \(path === '\/v1\/items\/clip' && method === 'POST'\) return result/, '剪藏 POST 发出后遇断连/超时不得跨端口重投')
  assert.match(readRepo('internal/ui/bridge_wiring.go'), /runBridgeOnMainReadOnly\(reqCtx, call[\s\S]*?ReuseBrowserClip/, '剪藏去重查重必须走只读主线程路径，避免写盘超时回滚失效')
})

test('固化规则：分隔线 48px 共线、PDF/文档原格式图面与视频零缩放、无已保存提示框、未整理与文件夹竖三点菜单', () => {
  const app = read('App.vue')
  const rail = read('components/PrimaryRail.vue')
  const gallery = read('components/GalleryView.vue')
  const sidebar = read('components/SidebarNav.vue')
  const nativeApp = readRepo('internal/ui/app.go')
  const prefs = readRepo('internal/ui/preferences.go')

  // 独立栏图标下分隔线 (8 + 32 + 2 + 5.5 + 0.5 = 48px) 与主界面横向界线共线
  assert.match(app, /--window-bar-height:\s*48px/, '主界面顶栏高度应为 48px 以对齐独立栏分隔线')
  assert.match(rail, /\.primary-rail \{[^}]*padding:\s*8px 0 0;/, '独立栏顶部内距应为 8px')
  assert.match(rail, /\.rail-divider \{[^}]*margin:\s*5\.5px 0/, '独立栏分隔线中心应精确落在 48px')

  // PDF 初始直接展示原格式文档面；视频与缩略图统一 cover 零缩放；DOCX/文字卡片与检查器展示原格式页面并顶对齐铺满
  assert.match(gallery, /previewFamily\(item\.item\.group\.cover\.ext\)==='pdf'/, 'PDF 卡片应在初始渲染阶段直接挂载文档原格式面')
  assert.ok(!gallery.includes("previewFamily(item.item.group.cover.ext)==='pdf' ||"), 'PDF 不得仅在 hover 后才切换预览造成缩放')
  assert.match(gallery, /objectFit: 'cover', objectPosition: 'top center'/, 'Word/文档/文字类卡片原格式图面应顶对齐铺满图框')
  assert.match(gallery, /const isDocPage = !isEpubExt\(p\.cover\.ext\) && \['doc', 'pdf', 'text', 'code'\]\.includes\(p\.cover\.kind\)/, '仅阅读文档页使用 top center，HTML/图片/视频/动图/EPUB 静态缩略图须统一 center 居中避免 hover 跳变')
  assert.match(gallery, /\.media-html \{[^}]*width: 100%; height: 100%; display: block;/, 'HTML hover iframe 须 100% 精确贴边避免 1px 偏移')
  assert.match(read('components/PhotoPreview.vue'), /\.photo\.compact img, \.photo\.compact video \{[^}]*object-fit: cover; object-position: center;/, 'PhotoPreview compact 模式须居中铺满避免 hover 错位漏底')
  assert.ok(!gallery.includes("previewFamily(item.item.group.cover.ext)==='document'"), 'DOCX/文档类卡片不得用纯文字 ContentFace 覆盖原格式缩略图')
  const inspector = read('components/InspectorPanel.vue')
  assert.ok(inspector.includes('preview=doc') && inspector.includes('preview-doc-native'), '检查器 Word/文档应使用原生 Quick Look 高分原页面预览而非纯文字排版')

  // 详情页开启时增减/删除卡片不关闭详情页，删除当前项自动顺延下一张
  assert.ok(app.includes('const hadInspectorDetail = inspectorEnabled.value && activeDetail.value !== null && cur.size === 1'), 'syncSelection 须记录详情页是否开启')
  assert.ok(app.includes('(viewMode.value === \'docs\' || hadInspectorDetail) && groups.value.length'), '当前详情卡片被删除后应自动顺延选中下一张')
  assert.ok(app.includes("const openContextMenu = (p: { itemId: string; x: number; y: number }) => {") && !app.match(/const openContextMenu[\s\S]*?\n\}/)?.[0]?.includes('selectItem('), '右键仅弹出选项菜单，不得调用 selectItem 打开或抢占详情页')

  // 新加文件挂线不弹「已保存」提示框
  assert.ok(!nativeApp.includes('EnterOrganizeToast('), 'afterIngest 不得再自动弹出已保存提示框')
  assert.match(prefs, /ShowOrganizeHint:\s*false/, '默认偏好中 ShowOrganizeHint 必须为 false')

  // 文件夹竖向三点浮层卡片（紧凑宽度、按钮右侧弹出）+ 解散分组二选一 + 拖入目标 + 未整理 kubai 图标与放宽预览
  assert.ok(sidebar.includes('row-action is-vertical') && sidebar.includes('mount-menu-card'), '文件夹行应使用竖向三点与浮层功能卡片')
  assert.match(sidebar, /\.mount-menu-card \{[^}]*min-width:\s*132px/, '文件夹功能卡片应保持紧凑窄宽度')
  assert.ok(sidebar.includes('r.right + 6'), '文件夹功能卡片应优先从竖向三点按钮右侧弹出')
  assert.ok(sidebar.includes('解散分组') && sidebar.includes('属性编辑') && sidebar.includes('重命名') && sidebar.includes('同步'), '文件夹菜单应包含重命名/属性编辑/同步/解散分组')
  assert.ok(sidebar.includes('data-drop-mount-uid'), '可写在线文件夹行必须声明拖放目标属性')
  assert.ok(sidebar.includes('UnorganizedIcon') && sidebar.includes('unorganized-card') && !sidebar.includes('无标签'), '侧栏应用「未整理」卡片与 kubai 图标取代「无标签」')
  assert.ok(read('components/MountDialogs.vue').includes('仅解散分组，保留内容在「全部」中') && read('components/MountDialogs.vue').includes('解散分组并移除里面的内容'), '解散分组必须提供二选一')
  assert.ok(readRepo('internal/facade/facade.go').includes('string(model.MountTemplateGallery)'), '新建并挂载工作区默认应为画廊模板而非日记模板')
  const hubMounts = readRepo('internal/core/hub_mounts.go')
  assert.match(hubMounts, /func InferMountViewMode\(m model\.Mount, _ \[\]model\.AssetItem\) string \{/, '目录视图应严格以用户手动选择的模板为准，不被文件占比覆盖')
  assert.match(hubMounts, /return kind == model\.MountKindSystemInbox \|\| kind == model\.MountKindSystemCollections \|\| kind == model\.MountKindSystemScreenshots/, '仅保留内置收件箱/截屏/收藏夹不可删，其余目录（含 legacy_library）均可增删')
  assert.ok(readRepo('internal/facade/facade.go').includes('IsSystem: core.IsBuiltinMountKind(m.Kind)'), 'facade IsSystem 须复用 core.IsBuiltinMountKind，避免把 legacy_library 误锁为不可删除')
  assert.ok(!sidebar.includes('.unorganized-card:hover .unorg-thumb { margin-left:'), '未整理缩略图 hover 不得设计成左右伸展')
  assert.match(sidebar, /\.unorganized-card \{[^}]*border: 0;/, '未整理卡片不应使用占宽 border 导致左侧图标相对「全部」偏移')
})

test('规则文档：AGENTS.md 总大小不超 24KB 注入上限、精简且无补丁式历史解释措辞', () => {
  const doc = readRepo('AGENTS.md')
  assert.ok(Buffer.byteLength(doc, 'utf8') <= 24000, `AGENTS.md 超过 24000 字节规则注入上限，当前 ${Buffer.byteLength(doc, 'utf8')}B`)
  const project = doc.slice(0, doc.indexOf('<!-- aoci:begin -->'))
  for (const phrase of ['不再', '以前', '此前', '之前', '原来', '改为', '因为', '已移除', '旧规则']) {
    assert.ok(!project.includes(phrase), 'AGENTS.md 项目规范部分不应出现补丁式历史解释措辞：' + phrase)
  }
  const section = project.slice(project.indexOf('## 4. 界面极简与交互规范'), project.indexOf('## 5. 项目工程守则'))
  const bullets = section.split('\n').filter((l) => /^\d+\. /.test(l))
  assert.equal(bullets.length, 6, '界面规范应合并为 6 条核心原则')
  for (const b of bullets) assert.ok(b.length <= 260, '界面规范每条应保持精简（不超过 260 字）：' + b.slice(0, 20))
  assert.ok(project.includes('更新一律覆盖重写为当前原则与边界'), '工程守则应写明规则覆盖更新原则')
})

test('规范固化：Pond 层叠顺序、正式空树无演示数据、弹窗宽度、收藏/精选底线与核心文档口径对齐', () => {
  // 1. Pond 样式入口层叠顺序（fonts → colors → tokens → motion-tokens → motion → components）
  const dsIndex = read('styles/ds/index.css')
  const imports = [...dsIndex.matchAll(/@import\s+'\.\/([^']+)';/g)].map((m) => m[1])
  assert.deepEqual(imports, ['fonts.css', 'colors.css', 'tokens.css', 'motion-tokens.css', 'motion.css', 'components.css'])

  // 2. 正式资产树主页严禁导入演示数据
  assert.ok(!read('components/AssetTreeHome.vue').includes('treeSamples'), '正式资产树主页不得引入演示样本')

  // 3. 浏览器弹窗保持 360px 宽与离线本地字体
  const popupCss = readRepo('browser-extension/popup.css')
  assert.match(popupCss, /width:\s*360px/, '浏览器弹窗宽度应保持 360px')
  assert.doesNotMatch(popupCss, /https?:\/\/fonts\./, '浏览器弹窗不得请求外部网络字体')

  // 4. 收藏隔离与显式精选核心底线函数签名存在且扫描/新建默认归属原始资料
  assert.match(readRepo('internal/core/collection_actions.go'), /func \(s \*LibraryStore\) IsCollectionBoundItem\(/, '收藏隔离须由 IsCollectionBoundItem 统一界定')
  const mountModel = readRepo('internal/core/model/mount.go')
  assert.match(mountModel, /func \([^)]*MountDefaultTier\) DefaultTierForScannedFile\(\) AssetTier\s*\{\s*return AssetTierSource\s*\}/, '挂载扫描必须恒落为原始资料')
  assert.match(mountModel, /func \([^)]*MountDefaultTier\) DefaultTierForAuthoredFile\(\) AssetTier\s*\{\s*return AssetTierSource\s*\}/, '新建文件必须恒落为原始资料')

  // 5. 核心文档与脚本口径一致性守卫（品牌拼写、数据库主版本与挂线窗名）
  for (const rel of ['AGENTS.md', 'DESIGN.md', 'README.md', 'docs/prd.md', 'docs/architecture.md', 'docs/progress.md', 'docs/vision-and-architecture.md']) {
    const content = readRepo(rel)
    assert.ok(!content.includes('/Applications/Assetry.app'), `${rel} 不应包含旧拼写 /Applications/Assetry.app`)
  }
  for (const rel of ['AGENTS.md', 'README.md']) {
    const content = readRepo(rel)
    assert.ok(content.includes('V1–V7'), `${rel} 应同步标注当前 SQLite V1–V7`)
    assert.ok(!content.includes('SQLite（V1–V6）') && !content.includes('9 个单向依赖子包'), `${rel} 不应残留过时的 SQLite 或子包数量描述`)
  }
  const smoke = readRepo('scripts/smoke-test.sh')
  assert.ok(smoke.includes('assetry-clothesline') && !smoke.includes('assetry-notch'), 'smoke-test.sh 挂线窗口名应对齐 assetry-clothesline')
  assert.ok(!smoke.includes('exact_label="待整理"'), 'smoke-test.sh 不应依赖已移除的待整理入口')
})

test('侧栏去重、标签管理与截屏清理档位守卫（禁止解释性 tooltip 与画蛇添足文案）', () => {
  const sidebar = read('components/SidebarNav.vue')
  assert.ok(!sidebar.includes('按字节精确比对重复文件'), '去重入口禁止保留画蛇添足的解释性 tooltip')
  assert.ok(!sidebar.includes('head-clear-btn') && !sidebar.includes('>清空<'), '标签区不应保留「清空」按钮')
  assert.ok(sidebar.includes('aria-label="新建标签"') && sidebar.includes("emit('open-create-tag')"), '标签区需保留 + 新建标签入口')
  assert.ok(sidebar.includes("emit('rename-tag'") && sidebar.includes("emit('delete-tag'"), '标签行竖三点菜单需支持重命名与删除')
  assert.ok(!sidebar.includes('清理过期截屏'), '截屏抽屉清理标题须精简为「清理」')
  assert.ok(sidebar.includes('aria-label="清理"') && sidebar.includes('rule-dot-btn'), '截屏清理区须使用「清理」标题、左圆点选中与 +/三点菜单')
  assert.ok(sidebar.includes('class="nav-row cleanup-head-row"') && sidebar.includes('<IconSvg name="trash" :size="16" /><span class="row-label">清理</span>'), '「清理」行与垃圾桶图标须与全部截屏/今天/本周同列同尺寸，且点击文字或图标都触发清理')
  assert.ok(sidebar.indexOf('aria-label="清理"') < sidebar.indexOf('aria-label="清理周期"'), '截屏清理行的加号必须放在最右侧')
  assert.ok(!sidebar.includes('新建档位'), '截屏清理加号不得再叫「新建档位」')
})

test('macOS 红绿灯与顶栏图标 24px 圆心严格对齐、顶栏可拖拽与未整理挂线动效守卫', () => {
  const nativeApp = readRepo('internal/ui/app.go')
  const toolbar = read('components/TopToolbar.vue')
  const rail = read('components/PrimaryRail.vue')
  const components = read('styles/ds/components.css')
  const sidebar = read('components/SidebarNav.vue')

  // macOS 交通灯高 14px，Y=17 时圆心 Y=24px，与 --window-bar-height(48px) 顶栏图标中心 24px 严格对齐
  assert.match(nativeApp, /TrafficLightPosition:\s*&mygo\.Point\{X:\s*70,\s*Y:\s*17\}/, '主窗 TrafficLightPosition.Y 应为 17 以对齐 48px 顶栏 24px 中心线')
  // 仅主界面上方灰色顶栏（随 --window-bar-height 伸缩）为可拖区，独立栏与侧栏标题栏不扩大拖拽范围
  assert.match(toolbar, /\.top-wrap \{[^}]*--app-region:\s*drag;/, 'TopToolbar .top-wrap 须声明 --app-region: drag 以适配 mygo 拖拽')
  assert.match(toolbar, /\.topbar \{[^}]*height:\s*var\(--window-bar-height,\s*48px\);[^}]*--app-region:\s*drag;/, 'TopToolbar .topbar 高度须跟随 --window-bar-height 并保持可拖')
  assert.match(toolbar, /\.topbar :is\([^)]*\)\s*\{[^}]*--app-region:\s*no-drag;/, '顶栏交互控件须声明 --app-region: no-drag')
  for (const mq of toolbar.match(/@(?:container|media)[^{]*\{[\s\S]*?\}\s*\}/g) ?? []) {
    assert.ok(!/app-region:\s*no-drag/.test(mq), '窄屏/缩小高度响应规则不得关闭灰色顶栏的拖拽能力')
  }
  assert.ok(!/app-region:\s*drag/.test(rail), '独立栏 PrimaryRail 不得设为窗口拖拽区')
  assert.ok(!/app-region:\s*drag/.test(sidebar), '侧栏 SidebarNav 标题栏不得设为窗口拖拽区')
  assert.match(components, /button, a, input, textarea, select, \[tabindex\] \{[^}]*--app-region:\s*no-drag;/, '基础交互元素须声明 --app-region: no-drag')

  // 未整理卡片采用银灰反光挂线 + 参考色(#cea476)双片木夹 + 中心锚定自适应数量 + 阻尼阵风微晃
  assert.ok(sidebar.includes('class="unorg-cord"') && sidebar.includes('class="unorg-clip"') && sidebar.includes('@keyframes unorg-sway'), '未整理卡片应渲染贯穿左右的挂线、木夹与自然抖动动效')
  assert.ok(sidebar.includes('#cea476') && sidebar.includes('#c09142') && sidebar.includes('cord-sheen'), '未整理挂线夹子应为参考木色 #cea476 配黄铜弹簧，挂线应带银灰反光高光')
  assert.ok(sidebar.includes('layoutClotheslineSlots') && sidebar.includes('ResizeObserver') && sidebar.includes('left: 50%'), '未整理挂线须按宽度自适应铺满并严格中心锚定，避免缩放时图片跳变')
  assert.ok(sidebar.includes('var(--gust'), '未整理卡片微晃动效须复用阵风阻尼衰减而非生硬匀速往返')
  assert.match(sidebar, /@media \(prefers-reduced-motion: reduce\) \{[^}]*\.unorg-hang \{ animation: none; \}/, '未整理挂线动效须尊重 prefers-reduced-motion')
  assert.match(sidebar, /html\[data-motion-paused='true'\] \.unorg-hang \{ animation: none; \}/, '未整理挂线动效须尊重 data-motion-paused')
})

test('独立栏区分固定和选中，深色槽保留内收焦点，图标投影位于遮罩外', () => {
  const rail = read('components/PrimaryRail.vue')
  assert.match(rail, /\.extension-tray\.expanded \{[^}]*var\(--ds-rail-tray\)[^}]*inset 0 1px/)
  assert.match(rail, /\.expanded > \.rail-btn\[aria-pressed=true\] \{[^}]*inset/)
  assert.match(rail, /\.expanded \.extension-list \.rail-btn\[aria-pressed=true\] \{[^}]*linear-gradient\([^}]*var\(--ds-rail-highlight\)/)
  assert.match(rail, /\.expanded \.rail-btn \{[^}]*outline-offset: -2px/)
  assert.match(rail, /\.page-icon \{ filter: var\(--ds-rail-icon\)/)
  assert.match(rail, /\.page-icon > span \{[^}]*mask-size: contain/)
  assert.match(rail, /@media \(prefers-reduced-motion: no-preference\) \{[^@]*html:not\(\[data-motion-paused='true'\]\) \.extension-list \{ transition: max-height/)
})

test('导航选中、类型菜单焦点和媒体角标在明暗外观下保持可辨', () => {
  for (const component of ['SidebarNav', 'SidebarTreeBranch', 'SettingsModal']) {
    assert.match(read('components/' + component + '.vue'), /\.is-active \{[^}]*var\(--ds-nav-selected\)/)
  }
  assert.doesNotMatch(read('components/SidebarNav.vue'), /\.mount-row\.is-offline \{[^}]*opacity:/)
  assert.doesNotMatch(read('components/TopToolbar.vue'), /\.kind-option:focus-visible \{[^}]*outline: none/)
  const common = read('styles/ds/components.css')
  assert.match(common, /\.badge\.is-format, \.post-format, \.media-time:not\(:empty\) \{[^}]*var\(--ds-media-background\)/)
  const opacity = Number(read('styles/ds/colors.css').match(/--ds-media-background:oklch\(0% 0 0\/(\.\d+)\)/)?.[1])
  // 白色缩略图是白字角标的最低对比场景。
  const luminance = ((1 - opacity + 0.055) / 1.055) ** 2.4
  assert.ok(1.05 / (luminance + 0.05) >= 4.5)
})
