package facade

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

func collectMarkdownNodes(node MarkdownNodeDTO, out *[]MarkdownNodeDTO) {
	*out = append(*out, node)
	for _, child := range node.Children {
		collectMarkdownNodes(child, out)
	}
}

func findMarkdownNodes(root MarkdownNodeDTO, typ string) []MarkdownNodeDTO {
	var all []MarkdownNodeDTO
	collectMarkdownNodes(root, &all)
	var found []MarkdownNodeDTO
	for _, n := range all {
		if n.Type == typ {
			found = append(found, n)
		}
	}
	return found
}

func markdownAllText(root MarkdownNodeDTO) string {
	var all []MarkdownNodeDTO
	collectMarkdownNodes(root, &all)
	var builder strings.Builder
	for _, n := range all {
		builder.WriteString(n.Text)
		builder.WriteString(" ")
	}
	return builder.String()
}

// TestRenderMarkdownWhitelistAndSafety 验证 GFM 结构、XSS 降级与相对资源映射（017 M1-B2）。
func TestRenderMarkdownWhitelistAndSafety(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	note := f.itemByRel(f.shelfUID, "note.md")
	cover := f.itemByRel(f.shelfUID, "cover.png")
	targetMD := f.itemByRel(f.shelfUID, "prompt-shot.md")

	content := "# 标题一\n\n" +
		"正文 **加粗** *斜体* `行内代码` ~~删除线~~ [正常链接](https://example.com/a) [危险链接](javascript:alert(1)) 以及行内原始 HTML <script>alert(1)</script> 收尾。\n\n" +
		"- [ ] 未办任务\n- [x] 已办任务\n\n" +
		"```go\nfmt.Println(\"hi\")\n```\n\n" +
		"| 甲 | 乙 |\n| :--- | ---: |\n| 一 | 二 |\n\n" +
		"![库内图](cover.png)\n\n" +
		"![远程图](https://cdn.example.com/x.png)\n\n" +
		"![缺失图](不存在的图.png)\n\n" +
		"[查看同目录文档](prompt-shot.md)\n\n" +
		"> [!NOTE]\n> 这是提示正文\n\n" +
		"---\n"
	ast, err := f.svc.RenderMarkdown(ctx, RenderMarkdownRequest{ItemID: note.ID, Content: &content})
	if err != nil {
		t.Fatalf("RenderMarkdown 失败: %v", err)
	}
	if ast.ItemID != note.ID || ast.Root.Type != "root" {
		t.Fatalf("AST 根不符: %+v", ast)
	}
	raw, _ := json.Marshal(ast)
	if strings.Contains(string(raw), `"type":"html"`) || strings.Contains(string(raw), "javascript:") {
		t.Fatalf("AST 不得透传 html 节点或 javascript 协议：%s", raw)
	}

	headings := findMarkdownNodes(ast.Root, "heading")
	if len(headings) != 1 || headings[0].Level != 1 || !strings.Contains(markdownAllText(headings[0]), "标题一") {
		t.Fatalf("标题节点不符: %+v", headings)
	}
	for _, typ := range []string{"strong", "em", "code", "del", "code_block", "table", "table_row", "table_cell", "alert", "thematic_break"} {
		if len(findMarkdownNodes(ast.Root, typ)) == 0 {
			t.Fatalf("缺少 %s 节点，全部文本=%q", typ, markdownAllText(ast.Root))
		}
	}
	codeBlocks := findMarkdownNodes(ast.Root, "code_block")
	foundGo := false
	for _, cb := range codeBlocks {
		if cb.Language == "go" && strings.Contains(cb.Text, "fmt.Println") {
			foundGo = true
		}
	}
	if !foundGo {
		t.Fatalf("代码块语言/内容不符: %+v", codeBlocks)
	}
	items := findMarkdownNodes(ast.Root, "list_item")
	tasks := map[string]bool{}
	for _, it := range items {
		tasks[it.Task] = true
	}
	if !tasks["unchecked"] || !tasks["checked"] {
		t.Fatalf("任务列表状态不符: %+v", items)
	}
	alerts := findMarkdownNodes(ast.Root, "alert")
	if len(alerts) != 1 || alerts[0].Alert != "note" {
		t.Fatalf("alert 节点不符: %+v", alerts)
	}
	tables := findMarkdownNodes(ast.Root, "table")
	if len(tables[0].Align) != 2 || tables[0].Align[0] != "left" || tables[0].Align[1] != "right" {
		t.Fatalf("表格对齐不符: %+v", tables[0].Align)
	}
	rows := findMarkdownNodes(ast.Root, "table_row")
	if len(rows) == 0 || !rows[0].Header {
		t.Fatalf("首行应为表头行: %+v", rows)
	}

	// 链接安全：正常 https 放行、javascript 降级纯文本（文本保留、链接消失）、相对 .md 附 targetItemId。
	links := findMarkdownNodes(ast.Root, "link")
	var httpsOK, mdJump bool
	for _, l := range links {
		if l.Dest == "https://example.com/a" {
			httpsOK = true
		}
		if l.TargetItemID == targetMD.ID {
			mdJump = true
		}
		if strings.Contains(l.Dest, "javascript") || strings.Contains(l.Dest, "data:") {
			t.Fatalf("危险链接被放行: %+v", l)
		}
	}
	if !httpsOK {
		t.Fatalf("https 链接应放行: %+v", links)
	}
	if !mdJump {
		t.Fatalf("相对 .md 链接应附 targetItemId=%s: %+v", targetMD.ID, links)
	}
	allText := markdownAllText(ast.Root)
	if !strings.Contains(allText, "危险链接") {
		t.Fatalf("降级链接的文本应保留: %q", allText)
	}
	if !strings.Contains(allText, "<script>") {
		t.Fatalf("原始 HTML 应降级为纯文本保留在 text 节点：%q", allText)
	}

	// 图片：库内映射 assetry-media、远程拦截、缺失标 unresolved。
	images := findMarkdownNodes(ast.Root, "image")
	var libImg, extImg, missImg *MarkdownNodeDTO
	for i := range images {
		img := &images[i]
		switch {
		case strings.HasPrefix(img.Dest, "assetry-media://item/"):
			libImg = img
		case img.BlockedExternal:
			extImg = img
		case img.Unresolved:
			missImg = img
		}
	}
	if libImg == nil || !strings.HasPrefix(libImg.Dest, "assetry-media://item/"+cover.UID+"?v=") {
		t.Fatalf("库内相对图片应映射为 assetry-media：%+v", images)
	}
	if extImg == nil || extImg.Dest != "https://cdn.example.com/x.png" {
		t.Fatalf("远程图片应标 blockedExternal 且不映射：%+v", images)
	}
	if missImg == nil {
		t.Fatalf("缺失图片应标 unresolved：%+v", images)
	}

	// Content 为空时按 ItemID 读取磁盘正文渲染。
	fromDisk, err := f.svc.RenderMarkdown(ctx, RenderMarkdownRequest{ItemID: note.ID})
	if err != nil {
		t.Fatalf("按条目渲染失败: %v", err)
	}
	if !strings.Contains(markdownAllText(fromDisk.Root), "笔记") {
		t.Fatalf("磁盘正文未渲染进 AST：%q", markdownAllText(fromDisk.Root))
	}
}

// TestItemDetailBidirectionalRelations 验证双向血缘正反两栏与缺失目标标记（017 M1-B2）。
func TestItemDetailBidirectionalRelations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	note := f.itemByRel(f.shelfUID, "note.md")
	collection, err := f.svc.CreateNote(ctx, CreateNoteRequest{Title: "血缘来源", Body: "来源正文"})
	if err != nil {
		t.Fatalf("建来源笔记失败: %v", err)
	}
	if err := f.store.AddItemRelation(note.UID, collection.UID, model.RelationSavedFrom); err != nil {
		t.Fatalf("写入血缘失败: %v", err)
	}

	noteDetail, err := f.svc.GetItem(ctx, note.ID)
	if err != nil {
		t.Fatalf("取笔记详情失败: %v", err)
	}
	if len(noteDetail.SourceLinks) != 1 || noteDetail.SourceLinks[0].UID != collection.UID || noteDetail.SourceLinks[0].Missing {
		t.Fatalf("来源栏不符: %+v", noteDetail.SourceLinks)
	}
	if noteDetail.DerivedLinks == nil || len(noteDetail.DerivedLinks) != 0 {
		t.Fatalf("无衍生时 DerivedLinks 应为空非 nil 切片：%+v", noteDetail.DerivedLinks)
	}

	collectionDetail, err := f.svc.GetItem(ctx, collection.ID)
	if err != nil {
		t.Fatalf("取收藏详情失败: %v", err)
	}
	if len(collectionDetail.DerivedLinks) != 1 || collectionDetail.DerivedLinks[0].UID != note.UID || collectionDetail.DerivedLinks[0].Missing {
		t.Fatalf("衍生栏应反向指向笔记：%+v", collectionDetail.DerivedLinks)
	}
	if len(collectionDetail.SourceLinks) != 0 {
		t.Fatalf("收藏条目不应有来源血缘：%+v", collectionDetail.SourceLinks)
	}

	// 目标被删除后血缘仍在，详情须标 Missing 并给出固定提示标题（不悬空可点）。
	if outcome := f.store.DeleteItem(collection.ID); outcome != core.DeletePerformed {
		t.Fatalf("删除来源条目失败: %v", outcome)
	}
	afterDelete, err := f.svc.GetItem(ctx, note.ID)
	if err != nil {
		t.Fatalf("删除后取详情失败: %v", err)
	}
	if len(afterDelete.SourceLinks) != 1 || !afterDelete.SourceLinks[0].Missing || afterDelete.SourceLinks[0].Title != "已移入废纸篓或不可用" {
		t.Fatalf("缺失来源标记不符: %+v", afterDelete.SourceLinks)
	}
}

func markdownTreeDepth(node MarkdownNodeDTO) int {
	max := 0
	for _, child := range node.Children {
		if d := markdownTreeDepth(child) + 1; d > max {
			max = d
		}
	}
	return max
}

func TestRenderMarkdownRejectsOversizedFileBeforeRead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	note := f.itemByRel(f.shelfUID, "note.md")
	// 稀疏撑大磁盘文件（不真写 8 MiB 数据）：Stat 超限应先拒读。
	if err := os.Truncate(note.LocalFilePath, maxRenderMarkdownBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RenderMarkdown(ctx, RenderMarkdownRequest{ItemID: note.ID}); err == nil {
		t.Fatal("超限文件必须拒读")
	} else if !strings.Contains(err.Error(), "上限") {
		t.Fatalf("错误应说明上限: %v", err)
	}
	// 直接 content 超限同样拒（不解析）。
	big := strings.Repeat("a", maxRenderMarkdownBytes+1)
	if _, err := f.svc.RenderMarkdown(ctx, RenderMarkdownRequest{ItemID: note.ID, Content: &big}); err == nil {
		t.Fatal("超限 content 必须拒读")
	}
}

func TestRenderMarkdownDeepNestingIsTruncated(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	note := f.itemByRel(f.shelfUID, "note.md")
	deep := strings.Repeat("> ", 120) + "深层引用文本\n\n" +
		strings.Repeat("**", 80) + "深层强调" + strings.Repeat("**", 80) + "\n"
	ast, err := f.svc.RenderMarkdown(ctx, RenderMarkdownRequest{ItemID: note.ID, Content: &deep})
	if err != nil {
		t.Fatalf("深嵌套渲染不应失败: %v", err)
	}
	if depth := markdownTreeDepth(ast.Root); depth > maxMarkdownDepth+8 {
		t.Fatalf("AST 深度应被截断在上限附近，实际 %d", depth)
	}
	if !strings.Contains(markdownAllText(ast.Root), "深层引用文本") &&
		!strings.Contains(markdownAllText(ast.Root), "深层强调") {
		t.Fatalf("截断后应保留可见文本: %q", markdownAllText(ast.Root)[:min(200, len(markdownAllText(ast.Root)))])
	}
}
