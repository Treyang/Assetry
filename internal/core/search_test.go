package core

import (
	"assetry/internal/core/ocrhelper"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"github.com/egoist/mygo/plugins/sqlite"
)

// searchTestPNG 是测试用的最小字节序列（图片卡片只走收容与索引，不解码原图）。
var searchTestPNG = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01, 0x02, 0x03}

// searchFixture 是覆盖「文件名、备注、标签、URL、正文、OCR」六类可搜字段的真实测试库夹具。
type searchFixture struct {
	store   *LibraryStore
	codeID  string // .go 文件：正文含「入库池」，备注含「曲率校准」
	webID   string // .html 文件：正文含「渲染管线」
	textID  string // .txt 文件：文件名含「招商计划」
	imageID string // 图片：OCR 正文含「光谱仪」，标签「交互细节」
	noteID  string // 文本片段（note）：正文含「净值曲线」
	linkID  string // 网页链接：URL 含 arxiv
}

// newSearchFixture 建一个只含夹具条目的真实 SQLite 测试库。
func newSearchFixture(t *testing.T) *searchFixture {
	t.Helper()
	store := newTestLibraryStore(t)
	srcDir := t.TempDir()

	writeSource := func(name, content string) string {
		p := filepath.Join(srcDir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("写入源文件 %s 失败: %v", name, err)
		}
		return p
	}
	ingestOne := func(name, content string) model.AssetItem {
		created := store.IngestFiles([]string{writeSource(name, content)}, false)
		if len(created) != 1 {
			t.Fatalf("入库 %s 失败: %+v", name, created)
		}
		return created[0]
	}
	ingestText := func(text string) model.AssetItem {
		item := store.IngestTextOrURL(text, false)
		if item == nil {
			t.Fatalf("收容文本片段失败: %q", text)
		}
		return *item
	}

	code := ingestOne("wal_pool.go", "package pool\n\n// 资产入库池预热\nfunc Warm() {}\n")
	store.UpdateNote(code.ID, "曲率校准要点")

	web := ingestOne("dashboard.html", "<html><body><h1>季度渲染管线</h1></body></html>")
	textFile := ingestOne("招商计划.txt", "占位内容")

	image := store.IngestImageBytes(searchTestPNG, ".png", false)
	if image == nil {
		t.Fatal("图片字节收容失败")
	}
	if err := store.SetItemOCR(image.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "光谱仪读数 42.5", Attempts: 1}); err != nil {
		t.Fatalf("写入 OCR 正文失败: %v", err)
	}
	store.AddTag(image.ID, "交互细节")

	note := ingestText("净值曲线复盘笔记")
	link := ingestText("https://arxiv.org/abs/2501.00001")

	return &searchFixture{
		store:   store,
		codeID:  code.ID,
		webID:   web.ID,
		textID:  textFile.ID,
		imageID: image.ID,
		noteID:  note.ID,
		linkID:  link.ID,
	}
}

// searchIDs 用「全部」筛选跑一次显式查询，返回命中的条目 ID 列表（保持结果顺序）。
func searchIDs(store *LibraryStore, query string) []string {
	return idsOf(store.FilterItems(model.ItemQuery{Text: query, Filter: model.SidebarFilter{Kind: model.FilterAll}}))
}

// idsOf 提取条目 ID 列表，保持原顺序。
func idsOf(items []model.AssetItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

// assertSearchIDs 断言查询结果的 ID 集合与期望完全一致（数量与成员都要对上）。
func assertSearchIDs(t *testing.T, store *LibraryStore, query string, wantIDs ...string) {
	t.Helper()
	got := searchIDs(store, query)
	if len(got) != len(wantIDs) {
		t.Fatalf("查询 %q 命中数量不符: got %v want %v", query, got, wantIDs)
	}
	want := make(map[string]bool, len(wantIDs))
	for _, id := range wantIDs {
		want[id] = true
	}
	for _, id := range got {
		if !want[id] {
			t.Fatalf("查询 %q 命中了不该出现的条目: got %v want %v", query, got, wantIDs)
		}
	}
}

// TestS3SearchHitsFileNameNoteTagURLBodyAndOCR 覆盖契约里六类可搜字段与两字/单字查询。
func TestS3SearchHitsFileNameNoteTagURLBodyAndOCR(t *testing.T) {
	f := newSearchFixture(t)

	cases := []struct {
		name  string
		query string
		want  string
	}{
		{"两字命中文件名", "计划", f.textID},
		{"两字命中备注", "曲率校准", f.codeID},
		{"两字命中标签", "交互细节", f.imageID},
		{"网址命中 URL", "arxiv", f.linkID},
		{"两字命中 .go 正文", "入库池", f.codeID},
		{"两字命中 .html 正文", "渲染管线", f.webID},
		{"两字命中 OCR 正文", "光谱仪", f.imageID},
		{"两字命中文本片段", "净值曲线", f.noteID},
		{"单字命中 OCR 正文", "谱", f.imageID},
		{"单字命中标签", "交", f.imageID},
		{"单字命中文件名", "招", f.textID},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSearchIDs(t, f.store, c.query, c.want)
		})
	}
}

// TestS3SearchMixedChineseEnglish 验证中英混排：中文单字短语 + 英文前缀 + 混排整词。
func TestS3SearchMixedChineseEnglish(t *testing.T) {
	store := newTestLibraryStore(t)
	mixed := store.IngestTextOrURL("资产2026 年度净值复盘", false)
	if mixed == nil {
		t.Fatal("收容混排文本失败")
	}
	lib := store.IngestTextOrURL("assetry-library 本地资产库", false)
	if lib == nil {
		t.Fatal("收容英文文本失败")
	}

	// 「资产2026」必须按 资 产 2026 的连续短语命中
	assertSearchIDs(t, store, "资产2026", mixed.ID)
	// 显式分开写也要命中（多关键词 AND）
	assertSearchIDs(t, store, "资产 2026", mixed.ID)
	// 英文前缀：asset 命中 assetry-library
	assertSearchIDs(t, store, "asset", lib.ID)
	// 混排词尾带部分数字：资产202 走末词前缀
	assertSearchIDs(t, store, "资产202", mixed.ID)
	// 不存在的混排词不命中
	assertSearchIDs(t, store, "资产2025")
}

// TestS3SearchEscapesFTSSyntax 验证特殊字符只当普通文字处理：不报语法错、不把全库捞出、不改变命中。
func TestS3SearchEscapesFTSSyntax(t *testing.T) {
	store := newTestLibraryStore(t)
	hit := store.IngestTextOrURL("资产台账 唯一命中条目", false)
	if hit == nil {
		t.Fatal("收容文本失败")
	}
	other := store.IngestTextOrURL("完全无关的占位内容", false)
	if other == nil {
		t.Fatal("收容文本失败")
	}

	// 带引号/星号/括号/冒号/减号的注入尝试：只允许命中或零命中，绝不能抛出 FTS 语法错误或返回无关条目
	for _, query := range []string{
		`资产" OR body:*`,
		`资产" AND "台账`,
		`"*`,
		`***`,
		`NEAR(资产 台账)`,
		`资产*`,
		`-资产`,
		`a:b`,
		`^资产`,
		`资产{台账}`,
	} {
		resetNotices(t, store)
		got := searchIDs(store, query)
		if strings.Contains(banner(t, store), "全文索引检索失败") {
			t.Fatalf("查询 %q 触发了 FTS 语法错误: %s", query, banner(t, store))
		}
		for _, id := range got {
			if id == other.ID {
				t.Fatalf("查询 %q 把无关条目捞了出来: %v", query, got)
			}
		}
	}

	// 纯符号查询没有任何可检索 token：按「不命中」处理，绝不退化成返回全部
	for _, query := range []string{`"*`, `***`, `()`, `---`} {
		if got := searchIDs(store, query); len(got) != 0 {
			t.Fatalf("纯符号查询 %q 不应命中任何条目: %v", query, got)
		}
	}
}

// TestS3BuildFTSMatchExpr 固化查询表达式：中文单字短语、末词英文前缀、中英混排与转义。
func TestS3BuildFTSMatchExpr(t *testing.T) {
	cases := []struct {
		kw   string
		want string
	}{
		{"资产", `"资 产"`},
		{"资", `"资"`},
		{"assets", `"assets"*`},
		{"资产2026", `"资 产 2026"*`},
		{"2026资产", `"2026 资 产"`},
		{"FTS5中文", `"FTS5 中 文"`},
		{"a-b", `"a b"*`},
		{"C++", `"C"*`},
		{`资产"`, `"资 产"`},
		{"***", ""},
		{"   ", ""},
	}
	for _, c := range cases {
		if got := schema.BuildFTSMatchExpr(c.kw); got != c.want {
			t.Fatalf("schema.BuildFTSMatchExpr(%q) = %q want %q", c.kw, got, c.want)
		}
	}

	// 多关键词 AND 拼接
	expr, ok := schema.BuildFTSMatchQuery([]string{"资产", "2026"})
	if !ok || expr != `"资 产" AND "2026"*` {
		t.Fatalf("多关键词表达式错误: ok=%v expr=%q", ok, expr)
	}
	// 任一关键词无 token 时整句不命中（绝不放宽成剩余关键词）
	if _, ok := schema.BuildFTSMatchQuery([]string{"资产", "***"}); ok {
		t.Fatal("含纯符号关键词的查询不应被拼成有效表达式")
	}
}

// TestS3SearchRequiresAllKeywords 验证多关键词 AND 语义（可跨字段命中同一行）。
func TestS3SearchRequiresAllKeywords(t *testing.T) {
	f := newSearchFixture(t)

	// 图片条目：OCR 正文 + 标签，跨字段 AND 命中
	assertSearchIDs(t, f.store, "光谱仪 交互细节", f.imageID)
	// 两个词分属不同条目：AND 之下都不命中
	assertSearchIDs(t, f.store, "光谱仪 渲染管线")
	assertSearchIDs(t, f.store, "计划 arxiv")
}

// TestS3SearchCombinesSidebarAndUntagged 验证搜索词与侧栏筛选、未打标开关的组合。
func TestS3SearchCombinesSidebarAndUntagged(t *testing.T) {
	store := newTestLibraryStore(t)

	note := store.IngestTextOrURL("组合筛 笔记条目", false)
	link := store.IngestTextOrURL("https://example.com/combination", false)
	if note == nil || link == nil {
		t.Fatal("收容条目失败")
	}
	store.UpdateNote(link.ID, "组合筛 链接条目")

	image := store.IngestImageBytes(searchTestPNG, ".png", false)
	if image == nil {
		t.Fatal("图片收容失败")
	}
	store.UpdateNote(image.ID, "组合筛 图片条目")
	store.AddTag(image.ID, "筛选题")

	q := newTestQuery()
	q.text = "组合筛"
	if got := len(q.items(store)); got != 3 {
		t.Fatalf("无条件搜索应命中 3 条: got %d", got)
	}

	q.filter = model.SidebarFilter{Kind: model.FilterByKind, AssetKind: model.AssetKindImage}
	if got := idsOf(q.items(store)); len(got) != 1 || got[0] != image.ID {
		t.Fatalf("按类型筛选错误: %v", got)
	}

	q.filter = model.SidebarFilter{Kind: model.FilterByTag, Tag: "筛选题"}
	if got := idsOf(q.items(store)); len(got) != 1 || got[0] != image.ID {
		t.Fatalf("按标签筛选错误: %v", got)
	}

	q.filter = model.SidebarFilter{Kind: model.FilterUntagged}
	if got := idsOf(q.items(store)); len(got) != 2 || !containsTag([]string{got[0], got[1]}, note.ID) || !containsTag([]string{got[0], got[1]}, link.ID) {
		t.Fatalf("未打标筛选错误: %v", got)
	}

	// 刘海：搜索词 + 未打标开关
	q.filter = model.SidebarFilter{Kind: model.FilterAll}
	q.notchText = "组合筛"
	q.notchUntagged = true
	notchIDs := make([]string, 0, 2)
	for _, item := range q.notchItems(store) {
		notchIDs = append(notchIDs, item.ID)
	}
	if len(notchIDs) != 2 {
		t.Fatalf("刘海未打标搜索应命中 2 条: %v", notchIDs)
	}
	for _, id := range notchIDs {
		if id == image.ID {
			t.Fatalf("刘海未打标搜索混入了带标签条目: %v", notchIDs)
		}
	}
	q.notchUntagged = false
	if got := len(q.notchItems(store)); got != 3 {
		t.Fatalf("刘海无条件搜索应命中 3 条: got %d", got)
	}
}

// TestS3SearchReflectsWritesImmediately 验证入库/编辑/标签/删除/撤回后搜索结果立刻变化。
func TestS3SearchReflectsWritesImmediately(t *testing.T) {
	store := newTestLibraryStore(t)

	item := store.IngestTextOrURL("标题唯一词", false)
	if item == nil {
		t.Fatal("收容失败")
	}
	assertSearchIDs(t, store, "标题唯一词", item.ID)

	// 编辑备注：旧备注立即搜不到，新备注立即可搜（标题不受影响）
	store.UpdateNote(item.ID, "旧词备注")
	assertSearchIDs(t, store, "旧词备注", item.ID)
	store.UpdateNote(item.ID, "新词备注")
	assertSearchIDs(t, store, "旧词备注")
	assertSearchIDs(t, store, "新词备注", item.ID)

	// 加标签 / 移除标签
	store.AddTag(item.ID, "临时标签")
	assertSearchIDs(t, store, "临时标签", item.ID)
	store.RemoveTag(item.ID, "临时标签")
	assertSearchIDs(t, store, "临时标签")

	// 改标题
	store.UpdateTitle(item.ID, "改后的标题字")
	assertSearchIDs(t, store, "标题唯一词")
	assertSearchIDs(t, store, "改后的标题字", item.ID)

	// 新入库条目立即可搜
	fresh := store.IngestImageBytes(searchTestPNG, ".png", false)
	if fresh == nil {
		t.Fatal("图片收容失败")
	}
	if err := store.SetItemOCR(fresh.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "校准图谱", Attempts: 1}); err != nil {
		t.Fatalf("写入 OCR 失败: %v", err)
	}
	assertSearchIDs(t, store, "校准图谱", fresh.ID)

	// 删除后搜不到
	if outcome := store.DeleteItem(fresh.ID); outcome != DeletePerformed {
		t.Fatalf("删除未执行: %v", outcome)
	}
	assertSearchIDs(t, store, "校准图谱")

	// 撤回后原样恢复可搜
	if restored := store.UndoLastDelete(); restored == nil {
		t.Fatal("撤回失败")
	}
	assertSearchIDs(t, store, "校准图谱", fresh.ID)
}

// TestS3SearchResultsCarryLocalFilePath 验证搜索结果回填了真实文件路径与展示字段（本轮修复点）。
func TestS3SearchResultsCarryLocalFilePath(t *testing.T) {
	f := newSearchFixture(t)

	q := newTestQuery()
	q.text = "入库池"
	items := q.items(f.store)
	if len(items) != 1 {
		t.Fatalf("应命中 1 条 .go 条目: got %d", len(items))
	}
	item := items[0]
	if item.ID != f.codeID {
		t.Fatalf("命中的条目不符: %s", item.ID)
	}
	wantPath := filepath.Join(f.store.CurrentLocation.FilesDirPath(), "wal_pool.go")
	if item.LocalFilePath != wantPath {
		t.Fatalf("搜索结果未回填本地路径: got %q want %q", item.LocalFilePath, wantPath)
	}
	if item.RelativePath != "files/wal_pool.go" {
		t.Fatalf("搜索结果相对路径错误: %q", item.RelativePath)
	}
	if item.SizeBytes <= 0 || item.Ext == "" {
		t.Fatalf("文件事实字段未回填: %+v", item)
	}
	if _, err := os.Stat(item.LocalFilePath); err != nil {
		t.Fatalf("回填的本地路径不可访问: %v", err)
	}

	// 备注与标签在搜索结果里同样要挂载
	q.text = "交互细节"
	imgItems := q.items(f.store)
	if len(imgItems) != 1 || len(imgItems[0].Tags) != 1 || imgItems[0].Tags[0] != "交互细节" {
		t.Fatalf("搜索结果未挂载标签: %+v", imgItems)
	}
	if imgItems[0].OCR.Text != "光谱仪读数 42.5" {
		t.Fatalf("搜索结果未挂载 OCR 正文: %+v", imgItems[0])
	}
}

// TestS3SearchResultOrderIsNewestFirst 验证结果沿用 created_at DESC, id DESC。
func TestS3SearchResultOrderIsNewestFirst(t *testing.T) {
	store := newTestLibraryStore(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.Local)
	var step int
	store.SetClock(func() time.Time {
		return base.Add(time.Duration(step) * time.Minute)
	})

	ingest := func(text string) string {
		step++
		item := store.IngestTextOrURL(text, false)
		if item == nil {
			t.Fatalf("收容失败: %q", text)
		}
		return item.ID
	}
	first := ingest("排序词 最早")
	second := ingest("排序词 居中")
	third := ingest("排序词 最新")

	got := searchIDs(store, "排序词")
	want := []string{third, second, first}
	if len(got) != len(want) {
		t.Fatalf("排序测试命中数量不符: got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("结果未按 created_at DESC 排列: got %v want %v", got, want)
		}
	}
}

// TestS3FTSDegradesToLikeForSingleChar 验证 FTS 索引异常时只有单字查询退回 LIKE（覆盖标签与 OCR 分支），
// 两字查询在 dbStore 层如实报错，store 层再退回逐条匹配并如实提示。
func TestS3FTSDegradesToLikeForSingleChar(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestTextOrURL("单字兜底验证", false)
	if item == nil {
		t.Fatal("收容失败")
	}
	store.AddTag(item.ID, "镀层")

	image := store.IngestImageBytes(searchTestPNG, ".png", false)
	if image == nil {
		t.Fatal("图片收容失败")
	}
	if err := store.SetItemOCR(image.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "镭射测距 3.2m", Attempts: 1}); err != nil {
		t.Fatalf("写入 OCR 失败: %v", err)
	}

	// 真实破坏 FTS 索引：MATCH 立即报错，用来验证兜底通路
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, `DROP TABLE items_fts`); err != nil {
		t.Fatalf("拆除 FTS 索引失败: %v", err)
	}
	store.invalidateSearchCache()
	ds := &dbStore{db: store.db}
	loc := *store.CurrentLocation

	// 单字查询在 dbStore 层必须退回 LIKE 且真实命中（备注、标签、OCR 正文三个分支）
	for _, c := range []struct {
		name   string
		kw     string
		wantID string
	}{
		{"备注分支", "兜", item.ID},
		{"标签分支", "镀", item.ID},
		{"OCR 分支", "镭", image.ID},
	} {
		items, err := ds.ftsSearchItems(ctx, []string{c.kw}, loc)
		if err != nil {
			t.Fatalf("%s：单字查询应退回 LIKE 而非报错: %v", c.name, err)
		}
		if len(items) != 1 || items[0].ID != c.wantID {
			t.Fatalf("%s：LIKE 兜底命中错误: %+v", c.name, items)
		}
	}

	// 单字通配符必须被转义：% 不能把全库捞出来
	if items, err := ds.ftsSearchItems(ctx, []string{"%"}, loc); err != nil || len(items) != 0 {
		t.Fatalf("LIKE 兜底未转义通配符: items=%d err=%v", len(items), err)
	}

	// 两字查询在 dbStore 层如实返回错误（不静默降级）
	if _, err := ds.ftsSearchItems(ctx, []string{"兜底"}, loc); err == nil {
		t.Fatal("FTS 异常时两字查询应返回错误")
	}

	// store 层：退回逐条匹配保证界面可用，并如实提示本次没走全文索引
	resetNotices(t, store)
	assertSearchIDs(t, store, "兜底", item.ID)
	if !strings.Contains(banner(t, store), "全文索引检索失败") {
		t.Fatalf("FTS 异常未如实提示: %q", banner(t, store))
	}
}

// TestS3EscapeLikePattern 验证 LIKE 兜底通配符转义（% 与 _ 只当普通字符）。
func TestS3EscapeLikePattern(t *testing.T) {
	if got := schema.EscapeLikePattern(`100%_x\`); got != `100\%\_x\\` {
		t.Fatalf("LIKE 模式转义错误: %q", got)
	}
	if got := schema.EscapeLikePattern("资产"); got != "资产" {
		t.Fatalf("普通中文不应被改动: %q", got)
	}
}

// TestS3EmptyKeywordsLoadAllItemsWithRealLocation 验证空关键词全量读取时带上真实库位置（本轮修复点）。
func TestS3EmptyKeywordsLoadAllItemsWithRealLocation(t *testing.T) {
	f := newSearchFixture(t)
	ds := &dbStore{db: f.store.db}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	items, err := ds.ftsSearchItems(ctx, nil, *f.store.CurrentLocation)
	if err != nil {
		t.Fatalf("空关键词全量读取失败: %v", err)
	}
	if len(items) != len(f.store.Items()) {
		t.Fatalf("空关键词应返回全部条目: got %d want %d", len(items), len(f.store.Items()))
	}
	byID := make(map[string]model.AssetItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	if got := byID[f.codeID].LocalFilePath; got != filepath.Join(f.store.CurrentLocation.FilesDirPath(), "wal_pool.go") {
		t.Fatalf("空关键词结果未回填本地路径: %q", got)
	}
	if got := byID[f.linkID].LocalFilePath; got != "" {
		t.Fatalf("链接条目不应有本地路径: %q", got)
	}
}

// TestS3SearchCacheInvalidatedByWrites 验证写库后缓存确实失效（否则编辑后搜索结果会滞后）。
func TestS3SearchCacheInvalidatedByWrites(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestTextOrURL("缓存命中验证", false)
	if item == nil {
		t.Fatal("收容失败")
	}

	assertSearchIDs(t, store, "缓存命中验证", item.ID)
	revisionBefore := store.searchRevision
	if len(store.searchCache) == 0 {
		t.Fatal("首次查询后应有搜索缓存")
	}

	store.AddTag(item.ID, "缓存标签")
	if store.searchRevision <= revisionBefore {
		t.Fatalf("写库后 searchRevision 未前进: %d", store.searchRevision)
	}
	if len(store.searchCache) != 0 {
		t.Fatalf("写库后搜索缓存未失效: %v", store.searchCache)
	}
	assertSearchIDs(t, store, "缓存标签", item.ID)
}

// seedSearchBenchItems 用生产落库列一次性灌入 n 条合成条目（每 100 条含「资产」样本），
// 仅用于基准测试造数据，避免 1 万次单条事务把基准启动时间拖到不可用。
func seedSearchBenchItems(tb testing.TB, store *LibraryStore, n int) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	const chunk = 250
	for start := 0; start < n; start += chunk {
		end := min(start+chunk, n)
		stmts := make([]sqlite.Statement, 0, (end-start)*2)
		for i := start; i < end; i++ {
			title := fmt.Sprintf("普通记录 第%d号", i)
			if i%100 == 0 {
				title = fmt.Sprintf("资产样本 第%d号", i)
			}
			note := fmt.Sprintf("合成检索语料 编号 %d 用于两字查询基准", i)
			item := model.AssetItem{
				Kind:      model.AssetKindNote,
				Title:     title,
				Note:      note,
				CreatedAt: base.Add(time.Duration(i) * time.Second),
				UpdatedAt: base.Add(time.Duration(i) * time.Second),
				OCR:       model.OCRStatus{Kind: model.OCRStatusNotApplicable},
			}
			stmt := sqlite.Statement{
				SQL: "INSERT INTO items (kind, name, note, body, created_at, updated_at, ocr_status, thumb_status, uid) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
				Args: []any{
					string(item.Kind), title, note, note,
					item.CreatedAt.UnixMilli(), item.UpdatedAt.UnixMilli(),
					string(item.OCR.Kind), "pending", identity.NewULID(item.CreatedAt),
				},
			}
			fts := sqlite.Statement{
				SQL:  "INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)",
				Args: []any{schema.BuildItemFTSBody(item, note)},
			}
			stmts = append(stmts, stmt, fts)
		}
		if _, err := store.db.Transaction(ctx, stmts); err != nil {
			tb.Fatalf("灌入基准数据失败: %v", err)
		}
	}
	store.invalidateSearchCache()
}

// BenchmarkS3TwoChar10k 测量 1 万条真实库上两字中文查询的耗时（目标 < 50 ms，单独跑，不进默认门禁）。
func BenchmarkS3TwoChar10k(b *testing.B) {
	store := newTestLibraryStore(b)
	seedSearchBenchItems(b, store, 10000)

	// 造数据真实性自检：必须真的有 1 万条条目，否则基准没有意义
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := store.db.Query(ctx, `SELECT COUNT(*) FROM items`)
	if err != nil {
		b.Fatalf("统计基准条目数失败: %v", err)
	}
	if got, _ := rows.Values[0][0].(int64); got != 10000 {
		b.Fatalf("基准数据条目数不符: got %d want 10000", got)
	}

	q := newTestQuery()
	q.text = "资产"
	store.invalidateSearchCache()
	if got := len(q.items(store)); got != 100 {
		b.Fatalf("基准数据里应有 100 条「资产」命中: got %d", got)
	}

	b.Run("两字查询-资产", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			// 每轮都让缓存失效，测的是真实 FTS 查询而不是缓存命中
			store.invalidateSearchCache()
			if got := len(q.items(store)); got != 100 {
				b.Fatalf("命中数量异常: got %d want 100", got)
			}
		}
	})
}

// TestS3FailedOCRDiagnosticNotSearchable 是审查 B2 的回归：
// failed 的 ocr_error 是诊断信息（含「超时」「timeout」等），不是用户内容，进 FTS 会误命中。
func TestS3FailedOCRDiagnosticNotSearchable(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	// 让图片两次失败进入 failed，错误信息含「timeout」「超时」
	store.SetOCRClient(&stubOCRClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeTimeout, Error: "识别超时 timeout"}, nil
	}})
	for i := 0; i < 2; i++ {
		if _, ok := runS4OCRWorkerOnce(t, store); !ok {
			t.Fatalf("第 %d 次领取失败", i+1)
		}
	}
	if got := s4FindItem(t, store, item.ID); got.OCR.Kind != model.OCRStatusFailed {
		t.Fatalf("两次失败应进入 failed: got %s", got.OCR.Kind)
	}
	// 搜诊断词不应命中这张图（文件名/备注里都没有）
	assertSearchIDs(t, store, "timeout")
	assertSearchIDs(t, store, "超时")
}

// TestS3LargeTextBodyFirst256KBSearchable 是审查 B3 的回归：
// 超过 256 KB 的文本文件，前段关键词可命中、256 KB 之后的关键词不命中；不再整体放弃或只留 4000 字。
func TestS3LargeTextBodyFirst256KBSearchable(t *testing.T) {
	store := newTestLibraryStore(t)
	root := store.CurrentLocation.RootPath

	// 构造 >256 KB 文本：开头放 earlyword，第 20000 字附近放 midword（超过旧 4000 字上限），末尾放 lateword
	var b strings.Builder
	b.WriteString("earlyword ")
	for b.Len() < 200*1024 {
		b.WriteString("填充内容 padding text 普通词句 ")
	}
	b.WriteString(" midword ")
	for b.Len() < 300*1024 {
		b.WriteString("更多填充 more padding text 内容 ")
	}
	b.WriteString(" lateword")
	path := root + "/files/big.md"
	if err := os.MkdirAll(root+"/files", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := len(b.String()); got <= 256*1024 {
		t.Fatalf("测试文件应超过 256 KB: got %d", got)
	}

	created := store.IngestFiles([]string{path}, false)
	if len(created) != 1 {
		t.Fatalf("大文本入库失败: %s", banner(t, store))
	}
	id := created[0].ID
	assertSearchIDs(t, store, "earlyword", id) // 开头命中
	assertSearchIDs(t, store, "midword", id)   // 200KB 处（超过旧 4000 字上限）命中
	assertSearchIDs(t, store, "lateword")      // 256KB 之后不命中
}

// TestS3LargeHTMLStrippedBeforeTruncation 是审查 B3 的回归：
// HTML 必须先从完整原文去标签，再按可见正文截断；不能先截断原始 HTML。
func TestS3LargeHTMLStrippedBeforeTruncation(t *testing.T) {
	const maxBodyBytes = 256 * 1024
	ingest := func(t *testing.T, name, html string) (*LibraryStore, string) {
		t.Helper()
		store := newTestLibraryStore(t)
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(html), 0o644); err != nil {
			t.Fatalf("写入 HTML 失败: %v", err)
		}
		created := store.IngestFiles([]string{path}, false)
		if len(created) != 1 {
			t.Fatalf("HTML 入库失败: %s", banner(t, store))
		}
		return store, created[0].ID
	}

	t.Run("正文位于原始256KB之后", func(t *testing.T) {
		var raw strings.Builder
		for raw.Len() <= maxBodyBytes {
			raw.WriteString(`<div data-padding="0123456789"></div>`)
		}
		raw.WriteString(`<p>afterrawlimit</p>`)

		store, id := ingest(t, "after-raw-limit.html", raw.String())
		assertSearchIDs(t, store, "afterrawlimit", id)
	})

	t.Run("原始截断点位于标签内部且正文仍按256KB截断", func(t *testing.T) {
		var raw strings.Builder
		raw.WriteString(`<div data-padding="`)
		for raw.Len() <= maxBodyBytes {
			raw.WriteString("0123456789abcdef")
		}
		raw.WriteString(`"></div><p>`)

		var visible strings.Builder
		visible.WriteString("earlyhtmlword ")
		for visible.Len() < 200*1024 {
			visible.WriteString("填充内容 padding text 普通词句 ")
		}
		visible.WriteString(" midhtmlword ")
		for visible.Len() < 300*1024 {
			visible.WriteString("更多填充 more padding text 内容 ")
		}
		visible.WriteString(" latehtmlword")
		raw.WriteString(visible.String())
		raw.WriteString(`</p>`)

		store, id := ingest(t, "cut-inside-tag.html", raw.String())
		assertSearchIDs(t, store, "earlyhtmlword", id)
		assertSearchIDs(t, store, "midhtmlword", id)
		assertSearchIDs(t, store, "latehtmlword")
	})
}
