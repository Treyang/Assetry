# 浏览器扩展本地桥接与 X 书签同步（v0.2）
- 创建：2026-11-28 ｜ 最近更新：2026-11-29
- 状态：已合入 `main`（2026-11-29）。独立审查报出 8 个阻塞项，修复 6 个；B7、B8（单条写入中途不能取消）经秋老师确认记为已知边界，由 `005-ingest-off-main-thread.md` 彻底修复。`verify.sh` 全绿，桌面端 GUI 验收通过；待秋老师在真实 Chrome 登录 X 联调

## 要做什么

v0.1 本地库闭环已跑顺（S0–S5 落地，真机验收中）。v0.2 补齐 PRD 里挂起的 P2 项：浏览器一键收集 + X（Twitter）书签/收藏被动同步，复用 Refto 已验证的技术路线（见 `docs/references/refto-spec.md` 第 4.2 节：`127.0.0.1:41617` 零配置配对 + `x-tap.js` 被动拦截），不接官方付费 API、不新增 Go 第三方依赖。

两块能力：
1. **浏览器扩展通用收集**：在任意网页右键/快捷键把当前页链接、选中内容或图片发给 assetry，本地落成 `link`/`note`/managed 图片条目。
2. **X 书签/收藏被动同步**：被动拦截 X 页面自身请求的书签/收藏接口响应，增量把推文全文、作者、原图/视频链接写入库，不用 X 官方 API Key。

## 参考项目检索与借鉴清单

总控与 `agy`/`gemini-4-neon` 分别独立检索 GitHub（后者未接触前者草稿，纯盲写），合并去重后按子问题整理。没有一个项目和 Refto 的架构（扩展 + 本机常驻应用 + 被动拦截 X GraphQL）完全重合，但拆成 5 个子问题都有成熟开源实现可借鉴：

| 子问题 | 借鉴项目 | 借的是什么 | 不借的是什么 |
|---|---|---|---|
| X GraphQL 被动拦截与结构解析 | [prinsss/twitter-web-exporter](https://github.com/prinsss/twitter-web-exporter) | 在页面 `MAIN` 世界 Hook `XMLHttpRequest`/`fetch`，正则匹配 `Bookmarks` 等响应；解析 `TimelineAddEntries` 按 `sortIndex` 重排；解包 `note_tweet` 长文/引用帖/不可用推文容错 | 油猴脚本分发形态、浏览器内建 IndexedDB 全量库与导出面板、粉丝/私信/搜索等非书签模块 |
| X 书签被动获取（不用官方 API，零后端对照） | [sytelus/xarchive](https://github.com/sytelus/xarchive)（MIT）、[LucasDitchun/export-bookmarks-x-twitter](https://github.com/LucasDitchun/export-bookmarks-x-twitter)（MIT） | 纯浏览器扩展被动读页面自身网络响应/DOM 拿全量数据，零 API Key、零后端；证实「从已登录会话被动取数据」路线在当前 X 前端下仍可行；`xarchive` 的「全量刷新 / 快速增量早停」双模式与归档策略 | 两者都止步于导出本地文件（TXT/JSON/Dexie 离线库），没有本机常驻应用桥接这一层；`xarchive` 主动构造分页请求的高危权限路线不采用 |
| 扩展 ↔ 本机常驻应用桥接 | [d0dg3r/GitSyncMarks](https://github.com/d0dg3r/GitSyncMarks)（MIT）+ [GitSyncMarks-App](https://github.com/d0dg3r/GitSyncMarks-App) | 「扩展负责抓取/触发，常驻 Companion App 负责落盘」的职责划分思路 | 它面向通用书签走 Git 三向合并同步，跟 assetry 单机 SQLite 场景不同，代码不可直接复用 |
| 本地回环服务鉴权、防爆破与目录红线 | [coddingtonbear/obsidian-local-rest-api](https://github.com/coddingtonbear/obsidian-local-rest-api) | 仅绑 `127.0.0.1` 的本地 REST 设计；高熵 Bearer Token 鉴权；鉴权失败限流（1 分钟内 10 次无效尝试返回 `429`）；严禁读写配置/系统目录 | 自签名本地 CA 与 HTTPS（MV3 Service Worker 可直接调用本地 HTTP，不需要）；通用文件系统 CRUD 与 MCP Server |
| 扩展 ↔ 桌面端健康探测与离线降级 | [zotero/zotero-connectors](https://github.com/zotero/zotero-connectors) | 桌面端固定端口暴露轻量存活探测接口；扩展先查桌面端在线/库可写状态，异常时给出明确提示而非静默丢数据 | 无鉴权裸连；云端账号 OAuth 回退同步 |
| MV3 通用网页剪藏最小权限 | [obsidianmd/obsidian-clipper](https://github.com/obsidianmd/obsidian-clipper) | 最小权限组合（`activeTab`/`contextMenus`/`storage`/`commands`），右键菜单/快捷键一键送当前页链接/选中文本/图片 | `<all_urls>` 全网常驻注入、复杂模板引擎与富文本编辑器 |
| 官方 API 路线作对照 | [hayatky/xstash-cli](https://github.com/hayatky/xstash-cli) | Go + 本地 SQLite + loopback OAuth 回调的工程手感可参考 | 要求申请 X 开发者账号与付费配额，与本方案「零 API Key」路线相反，仅作对照不采用 |

**路线判断**：采用被动拦截 `fetch`/`XHR` 响应（拿结构化 JSON：全文、媒体直链、分页 cursor、`x-rate-limit-remaining` 限流头），不走 DOM 滚动抓取或主动构造 GraphQL 请求——结构化数据更稳定、不随改版碎，也不触发额外接口调用与限流风险。

## 技术方案草案

```mermaid
flowchart LR
    subgraph Browser["Chromium 浏览器（MV3 扩展，零构建原生 JS）"]
        XMain["x-tap.js（x.com MAIN 世界）<br/>Hook XHR+fetch 被动拦截书签 GraphQL 响应"]
        XIso["x-bridge.js（ISOLATED 世界）<br/>解析 TimelineAddEntries / 校验转发"]
        Clip["通用剪藏入口<br/>右键菜单 / 快捷键（activeTab）"]
        SW["background.js（Service Worker）<br/>Token 管理 / 去重 / 拉取原图字节"]
    end
    subgraph Desktop["assetry 主程序（Go 标准库，零新增依赖）"]
        HTTP["本地桥接服务<br/>net/http 仅监听 127.0.0.1:&lt;port&gt;<br/>Host+Origin 校验 + Bearer Token + 限流"]
        Core["StorageCore 既有入库/OCR/缩略图流程<br/>（win.Update 调度到主线程）"]
    end
    XMain -->|"postMessage"| XIso --> SW
    Clip --> SW
    SW -->|"POST /v1/x/bookmarks/check,sync"| HTTP
    SW -->|"POST /v1/items/clip"| HTTP
    SW -.->|"首次 POST /v1/pair 配对"| HTTP
    HTTP --> Core
```

**接口契约（最小闭环）**：

| 接口 | 鉴权 | 职责 |
|---|---|---|
| `GET /v1/health` | 无 | 轻量存活探针，不暴露库状态 |
| `POST /v1/pair` | 配对确认 | 提交扩展 ID，主窗弹出人工确认（60s 超时），通过后生成随机 Token，仅返回这一次 |
| `GET /v1/status` | Bearer | 返回库状态（`ready/unmounted/read_only/disconnected`） |
| `POST /v1/items/clip` | Bearer | 通用收集：`link`/`note`/`image`（Multipart 带图片字节；只带图片地址时由桌面端代下载） |
| `POST /v1/x/bookmarks/check` | Bearer | 提交 `tweet_ids`，返回已存在的 id，供扩展判断增量早停 |
| `POST /v1/x/bookmarks/sync` | Bearer | 幂等批量写入推文（正文、作者、原图/视频直链、来源 URL、发布时间），按来源 ID 去重 |

**SQLite 增量迁移**：严格遵守现有 `v1MigrationStatements` 只读不改的约束（`internal/core/sqlite_repo.go`），走 `PRAGMA user_version` 升级到 2，仅追加字段：

```sql
ALTER TABLE items ADD COLUMN external_source TEXT;  -- 如 x_bookmark / browser_clip
ALTER TABLE items ADD COLUMN external_id     TEXT;  -- tweet_id（多图场景视开放问题拍板结果）
ALTER TABLE items ADD COLUMN external_meta   TEXT;  -- 作者/发布时间/文件夹名等精简 JSON
CREATE UNIQUE INDEX idx_items_external_ref
    ON items(external_source, external_id)
    WHERE external_source IS NOT NULL AND external_id IS NOT NULL AND deleted_at IS NULL;
```
正文仍统一写入既有 `name`/`url`/`body`/`note`/`tags` 字段进入 `items_fts`，不改动现有 FTS5 检索链路。

**关键流程**：
1. **首次配对**：扩展 `GET /v1/health` 确认在线 → `POST /v1/pair` → 主窗人工「允许/拒绝」→ Token 仅服务端存 SHA-256 摘要，明文只返回一次存入 `chrome.storage.local`；可一键撤销。
2. **X 书签同步**：打开书签页 → `x-tap.js`（`document_start` + `MAIN` world）拦截 `Bookmarks`/`BookmarkFolderTimeline` 响应 → 提取正文/媒体/限流头 → `check` 过滤已归档 → 批量 `sync` 写入 → 触发既有 OCR/缩略图队列。遇 `x-rate-limit-remaining` 过低或 `429` 立即暂停并提示冷却时间；整页命中已归档 ID 则早停。
3. **通用收集**：右键/快捷键 → `activeTab` 取当前页数据 → `POST /v1/items/clip` → 库未绑定/离线/只读时明确报错，不伪造成功。
4. **异常处理**：桌面端未启动/端口不可达、库未绑定/离线/只读等状态分别返回明确业务错误码（如 `409 library_unmounted`），扩展据此提示而非静默丢数据。

**本地安全边界**：
- 只监听 `127.0.0.1`，强制 `net.Listen` 拒绝 `0.0.0.0`/`::`，再校验 `RemoteAddr` 为 loopback。
- 防 DNS Rebinding/CSRF：校验 `Host` 头等于 `127.0.0.1:<port>`；校验 `Origin` 头匹配已配对的 `chrome-extension://<id>`，拒绝一切 http(s) 来源；不设 `Access-Control-Allow-Origin: *`。
- 配对需人工确认，同时只允许 1 个待确认请求（60s 超时）；Token 为 `crypto/rand` 256-bit，服务端仅存摘要，比对用 `crypto/subtle.ConstantTimeCompare`；Token 与扩展白名单存应用偏好，绝不写入用户资产库目录。
- 失败鉴权限流：1 分钟内 10 次无效尝试返回 `429 + Retry-After`。
- 路径隔离：客户端不可传入本地路径，落位走既有 `placeStagedFile` 消毒逻辑；请求体大小上限（JSON ≤ 4MB，单图 ≤ 50MB）防止异常大包拖死进程。
- 扩展最小权限：仅 `storage`/`activeTab`/`contextMenus`/`commands` 及 `x.com`/`pbs.twimg.com`/`127.0.0.1` host_permissions，不申请 `cookies`/`webRequest`/`<all_urls>`。

## 边界与规则

- 扩展只做「采集 + 转发」，不在扩展里存状态、不做去重判断——去重交给本地主程序按来源 ID 比对（`check` 接口 + 唯一索引）。
- 被动拦截只读页面自己已发出的请求响应，不代扩展发起任何新请求、不主动构造 GraphQL 调用，规避限流与异常流量判定（`xarchive` 等主动重放路线在 X 改版/收紧反爬时容易 400/404/422，故不采用）。
- 本地服务只监听 `127.0.0.1`，不监听公网地址；配对 Token 每次重装/换设备需重新确认。
- 不接 X 官方付费 API，不要求用户的开发者账号与 OAuth App。
- 不做双向同步：只从 X 读入 assetry，不把 assetry 的改动写回 X；X 侧原帖被删/取消收藏时本地已归档条目完整保留。
- 不新增 Go 第三方依赖：标准库 `net/http`/`crypto/rand`/`crypto/sha256`/`crypto/subtle` 已够用（`go.mod` 当前仅 `purego`+`mygo`）；扩展侧同样零依赖纯 JS。
- 严守 v0.1 单线程写库规则：HTTP handler 不得直接操作 SQLite，必须经 `win.Update` 调度到主线程；历史 V1 建表脚本不动，新增字段走 V2 增量迁移。
- 本阶段只做 Chrome/Edge（Chromium 内核，Manifest V3）；Safari 扩展留到本方案跑顺之后再评估。
- 不做收藏夹/分类的原生同步结构（是否打标签见开放问题）；不做历史存量一次性强行加速抓取，遵守 X 页面自身分页节奏。

## 什么算做完

- [ ] 扩展在 X 书签页打开后，assetry 主窗能看到新同步条目持续增加，内容含正文、作者、来源 URL、原图/视频。（桌面端已用与扩展相同格式的请求验证：3 条书签入库，图片卡、视频链接卡与标签显示正确；真实 Chrome 登录 X 待秋老师联调）
- [x] 断开扩展/关闭 assetry 后重连，不重复入库已同步过的书签（唯一索引 + `check` 接口生效）。（2026-11-29 实测：原样重发 skipped 3；删除一张后再同步也不重建）
- [ ] 右键收集一个普通网页链接，assetry 里出现对应 `link` 条目。（收集接口已实测：链接、笔记、代下载图片都入库并可搜索；真实 Chrome 右键待联调）
- [x] 本地服务仅 `127.0.0.1` 可达，换一台机器的扩展无法未配对直接写入；伪造 `Origin`/`Host` 的请求被拒绝。（2026-11-29 在运行中的应用上实测：伪造 Host、网页 Origin 返回 403，无令牌与伪造令牌返回 401）
- [ ] 触发限流（`x-rate-limit-remaining` 低或 `429`）时扩展自动暂停并提示冷却时间，不继续发请求。（扩展逻辑已实现，尚未在真实 X 上触发）
- [x] `./scripts/verify.sh` 全绿（含本阶段新增的桥接/解析单测）。（2026-11-29：8 步全绿，268 个用例通过）

## 开放问题拍板结果（2026-11-29，秋老师已确认）

1. **多图推文卡片组织方式** → **按图拆卡**：每张原图存独立 `image` 卡片，推文正文/链接共享写入每张卡的 `note`/`url`，`external_id` 记 `<tweet_id>#0/#1`；融入现有单图瀑布流与逐图 OCR，UI 改动最小。
2. **X 书签媒体的本地下载时机与范围** → **自动下载高清原图；视频/GIF 先存封面图 + 原推链接**，避免撑爆磁盘与阻塞同步。
3. **X 书签文件夹与标签映射方式** → **默认打 `#x-bookmark`；若在某文件夹页触发同步，额外自动打 `#x/<文件夹名>`**，沿用 v0.1 扁平标签体系。
4. **历史存量回填与同步触发方式** → **被动捕获为主 + 可选「慢速自动滚动」按钮**：日常浏览静默捕获，补齐历史时可手动触发增量/全量同步，遇限流自动暂停。
5. **扩展形态** → **Chrome/Edge 共用一份 Manifest V3 代码**，不单独区分浏览器优先级。
6. **通用右键收图拿不到图片字节时** → **桌面端代下载**（实现期补充决策）：很多网站把图片放在别的域名，扩展受跨域限制拿不到图片数据，此时扩展只把图片地址交给 assetry，由桌面端下载后入库。只允许 http/https；单张 50 MB 上限、30 秒超时；拒绝本机与内网地址，重定向的每一跳都检查；读取 macOS 系统代理，需要代理才能访问的站点也能下载；不带 Cookie，需要登录才能看的图下载不了。同一个下载器也用来补齐扩展没有内联的 X 大图（超过 2.4 MB 的原图，仅限 `pbs.twimg.com`），落实第 2 项「自动下载高清原图」。

7. **删除过的书签卡再次同步时** → **不重建卡片**（2026-11-29 审查返修后确认）：秋老师删掉的 X 书签卡视为已处理过，再次同步时计 skipped，不新建、不补标签；想重新收进来先撤回删除。

以上七项已拍板，后续实现按此执行，不再是开放问题。

> **2026-12-03 变更（见 `docs/specs/008-masonry-fluid-and-x-single-card.md`）**：第 1 项底层仍保留每张图独立落盘与 `external_id=<tweet_id>#i` 同步/去重契约（无需迁移旧库），但**呈现与交互层改为方案 G 逻辑聚合单卡**——同一 X 推文（含多图拆卡与同推文右键收集）在主窗、刘海与侧栏计数中按 `status/<tweet_id>` 聚合为 1 张帖子卡（支持多图切换、分段图中文字、大图翻页、标签/备注同步全组与整组删除单次撤回）；同时修复图+视频混合推文丢视频，把视频信息附写入 `#0` 的 `media_items`。
