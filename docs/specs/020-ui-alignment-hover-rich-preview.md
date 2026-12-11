# 020 界面对齐审查、悬停实时预览与富卡面

**状态**：已实现（2026-12-11），`feat/ui-alignment-audit` 分支，待合入拍板
**关联**：`docs/architecture.md` 4.x/9.1/9.2、`docs/specs/019-thumbnail-selfheal-visible-priority.md`

## 背景（秋老师 8 项要求，逐项对标达标）

1. 所有按钮文字竖向居中、图标与文字水平居中对齐。
2. 图标去重影：内部线条错位、重叠、半像素发虚一并修正。
3. 卡片内容区与非内容区留间隔，不贴边。
4. 侧栏数字严格竖向对齐（截图反馈：逐行漂移）。
5. 前端文案简洁明了：删长注释腔与自创术语，改用成熟说法。
6. 横向缩放窗口时瀑布流同行卡片大小不一致；详情页拖拽上限太低。
7. HTML 文件卡面只能静态呈现，悬停需播放动画。
8. 其他格式在卡面缺少可视化呈现，借鉴 Pond 的分发逻辑补齐。

## 达标判据（loop 验证口径）

- 按钮：全局裸 `button` 默认 `inline-flex` 居中 + 行高 1（Modern Web Guidance 精确文本对齐：flex 居中为基，`text-box` 修剪为渐进增强）；数字槽全侧栏同规格。
- 图标：逐个审查 `IconSvg` 全部路径，消除自相交、叠线、同框混画三类问题（见下）。
- 瀑布流：任意窗口宽下同行卡宽为同一整数（像素取整锁定），列数变化需越过 24px 迟滞带；等高行非末行精确铺满。
- 详情拖拽：检查器上限 360 → 560（指针与键盘同源钳位）。
- HTML：悬停后动画帧间变化（实测小球位置 + JS 计数器变化）；检查器打开即实时渲染。
- 其余格式：音频真实波形、字体真实字样、EPUB 书名封面、压缩包专用图标面；PDF/Office 继续用 Quick Look 缩略图（真内容面）。
- 文案：界面长注释句（≥35 字说明段）全部缩短，自创词（未打标、双向血缘、挂线、截屏接管（零 TCC）、重扫、KEEP/SNOOZE 英文戳）替换为成熟说法。

## 实现要点

### 对齐与图标（前端 CSS/组件）

- `ds/components.css`：`button` 全局 `inline-flex` 居中、行高 1、`text-box: trim-both ideographic alphabetic`；数字类元素用 `cap alphabetic`。
- `SidebarNav`：数字槽统一 20px 高居中（`row-count` / 分区头计数 / 待整理徽标同规格），分区头行高与导航行同为 28px —— 数字中心与同行文字中心同线，侧栏竖切一条线。
- `IconSvg` 修正：settings 齿轮自相交多边形 + transform 缩放 → 8 齿单多边形重算坐标（无 transform）；triage 双框叠线 → 单框 + 对勾；video/play 同框混画 → 拆分（摄像机 / 独立三角）；tree/model/archive/save/download/move/finder/calendar/refresh/undo/folder-open/music 逐个去叠线或拆分双义；新增 doc/sheet/slides/pdf/book 分类图标（对标 Pond file-icon 的分型线稿）；`.icon-svg` 补 `display:block` 防基线漂移。
- 卡面间距：`.card-body` 内边距 8px/4px → 10px/8px，媒体区与标题区拉开。

### 瀑布流与拖拽（gridLayout/App）

- `layoutColumns`：卡宽向下取整锁定整数像素（分数卡宽在不同 x 偏移被浏览器取整成 ±1px，即同行宽窄不一与边框发虚的根因）；高度随之取整。
- 列数迟滞 `columnCountForWidthStable`（±24px）：拖拽临界宽度不再反复跳列；GalleryView 回写上一帧列数。
- `layoutJustified`：行高取整 + 累计取整分配卡宽，非末行精确铺满、高度同行一致。
- 检查器拖拽：右栏钳位 180–360 → 180–560（指针 `startEdgeDrag` 与键盘方向键同改）；左栏保持 180–360。

### HTML 悬停实时预览（后端通道 + 前端沙箱）

- 根因：媒体协议对 HTML 强制 `text/plain`（防直接打开执行），卡面只能看 Quick Look 静帧。
- 新增 `assetry-media://web/<uid>` 路由：仅 `.html/.htm/.xhtml`，`text/html` + CSP `default-src 'none'`（禁网、仅内联脚本样式与自带媒体）+ `sandbox allow-scripts`；前端以无 `allow-same-origin` 的沙箱 iframe 渲染，页面无法触达主窗口。item 路由对 HTML 维持纯文本不变。DTO 新增 `hoverHtmlUrl`（仅本地 HTML 条目）。
- 画廊悬停同尺寸 iframe（960px 虚拟宽缩放实测被 WebKit 暂停 CSS 动画，故不缩放；桌面排版页面会裁切，动画可见优先）；检查器打开即渲染。尊重减少动态与 `hover:none`。

### 其余格式富卡面（借鉴 Pond 分发）

- 音频：悬停/选中时 WebAudio 解码真实音频生成峰值波形（`utils/waveform.ts`，按地址缓存，失败回落占位，不伪造）；检查器加波形 + 原生播放控件。
- 字体（ttf/otf/woff/woff2）：FontFace 实载绘制字样（ABCDEFG/abcdefg/0123456），照 Pond FontCardPreview；卸载删字体。
- EPUB：不伪造封面，走书名封面（书名排印 + EPUB 纸片，与 Pond 无封面时的排印口径一致）。
- 压缩包：弃系统文件图标，专用「页 + 拉链齿」图标面；PDF/文档/表格/幻灯片按扩展名给分类图标（无缩略图时），有 Quick Look 真内容缩略图时优先真图。
- SVG：媒体协议改按 `image/svg+xml` + CSP sandbox 服务（图片与直开均不执行脚本），无缩略图时可直接显示。
- 顺修前置缺陷：检查器预览图恒空白——预览栈靠网格 `height:100%` 在 WKWebView 下高度塌陷为 0（同为绝对定位的 iframe 故正常）；改绝对定位填满 + 原生加载直出。此缺陷为既有问题，非本次引入。

### 文案收口

- 长说明段（设置页截图接管、插件沙箱、语义索引、模型池、迁移、横幅冲突提示等）缩至一句；术语替换：未打标 → 无标签/暂无标签、双向血缘 → 关联、挂线（用户面）→ 顶部小窗、截屏接管（零 TCC）→ 自动保存截图、重扫 → 重新扫描、移除挂载 → 移除、扩展工具 → 扩展、KEEP/SNOOZE 英文戳 → 纯中文、Pond Inter + 系统中文 → 默认字体等。功能性长提示（冲突/校验）保留必要信息但压缩表述。

## 验证（自动化 + GUI loop）

- 新增 `test/frontend/ui-alignment.test.ts`：卡宽整数唯一性全宽扫描、等高铺满、列数迟滞边界、波形峰值纯函数、图标/按钮/数字槽静态守卫、检查器 560 钳位、禁用文案清单；Go 侧 `media_web_test.go` 覆盖 web 路由类型/CSP/放行范围与 SVG 服务。
- `./scripts/verify.sh` 全量绿（含前端单测 47 项、竞态测试）。
- 隔离 HOME 副本库（真实库只读复制 + 样本文件仅入副本：anim.html/tone.wav/字体/EPUB/zip/pptx/pdf）真机截图 loop：侧栏数字特写一条线、900/1500 窗宽同行卡宽齐整、HTML 悬停两帧动画位移 + 计数变化、音频波形条、字体字样、检查器 PDF 预览恢复。指针悬停经 cua-driver 桌面真实指针触发。
- 诚实缺口：检查器指针拖拽的自动化合成拖拽送不进 WKWebView（真实鼠标路径为秋老师亲测可拖，上限钳位已改同源常量 560 并有静态守卫）；3D 模型（glb/obj 等）卡面仍为图标面，实时 3D 预览需引入 three.js 新依赖，未经同意不引入；`.mhtml` 不在网页预览放行范围（仅 .html/.htm）。

## 不做

- 不引入新前端依赖（运行时仍仅 vue）；不改数据结构与 SQLite 迁移；不缩放 iframe 虚拟宽（动画可见优先于排版完整）。
