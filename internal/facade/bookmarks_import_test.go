package facade

import (
	"context"
	"strings"
	"testing"

	"assetry/internal/core/model"
)

func TestImportBookmarksAndCollectionPreview(t *testing.T) {
	f := newFixture(t)
	t.Cleanup(model.ResetActivePlatforms)

	model.SetActivePlatforms([]model.PlatformSpec{
		{ID: "x", DisplayName: "X", Hosts: []string{"x.com", "twitter.com"}, BookmarkURL: "https://x.com/i/bookmarks"},
		{ID: "zhihu", DisplayName: "知乎", Hosts: []string{"zhihu.com", "zhuanlan.zhihu.com"}, BookmarkURL: "https://www.zhihu.com/collections"},
		{ID: "custom_v2ex", DisplayName: "V2EX", Hosts: []string{"v2ex.com"}, BookmarkURL: "https://www.v2ex.com/my/topics"},
	})

	ctx := context.Background()
	htmlBookmarks := `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<DL><p>
  <DT><H3>前端灵感</H3>
  <DL><p>
    <DT><A HREF="https://x.com/alice/status/101" TAGS="设计">Gemini 生成官网</A>
    <DD>今天分享的高审美官网案例总结
    <DT><A HREF="https://www.v2ex.com/t/999">V2EX 收藏讨论</A>
    <DT><A HREF="https://x.com/alice/status/101#top">重复片段链接</A>
    <DT><A HREF="https://example.org/unrelated">非启用平台链接</A>
  </DL><p>
</DL><p>`

	resHTML, err := f.svc.ImportBookmarksContent(ctx, ImportBookmarksContentRequest{
		Content:    htmlBookmarks,
		FormatHint: "html",
		ExtraTags:  []string{"书签导入"},
	})
	if err != nil {
		t.Fatalf("导入 HTML 书签失败: %v", err)
	}
	if resHTML.Total != 4 || resHTML.Imported != 2 || resHTML.Skipped != 2 || resHTML.Failed != 0 {
		t.Fatalf("HTML 导入统计不符: %+v", resHTML)
	}

	jsonBookmarks := `[{"url":"https://zhuanlan.zhihu.com/p/42","title":"知乎专栏深度文","note":"核心架构与方法论摘要","tags":["长文"]}]`
	resJSON, err := f.svc.ImportBookmarksContent(ctx, ImportBookmarksContentRequest{
		Content:    jsonBookmarks,
		FormatHint: "json",
		PlatformID: "zhihu",
		ExtraTags:  []string{"书签导入"},
	})
	if err != nil {
		t.Fatalf("导入 JSON 书签失败: %v", err)
	}
	if resJSON.Imported != 1 || resJSON.Skipped != 0 || resJSON.Failed != 0 {
		t.Fatalf("JSON 导入统计不符: %+v", resJSON)
	}

	page, err := f.svc.Search(ctx, SearchRequest{
		Scope:       "collections",
		ScopePinned: true,
		Limit:       20,
	})
	if err != nil {
		t.Fatalf("检索收藏夹失败: %v", err)
	}
	if page.Total != 3 || len(page.Groups) != 3 {
		t.Fatalf("收藏夹条目数量应为 3，实际 total=%d len=%d", page.Total, len(page.Groups))
	}

	byURL := make(map[string]ItemGroupDTO, len(page.Groups))
	for _, g := range page.Groups {
		byURL[g.Cover.SourceURL] = g
	}
	xGroup, ok := byURL["https://x.com/alice/status/101"]
	if !ok {
		t.Fatalf("未找到导入的 X 收藏条目")
	}
	if !strings.Contains(xGroup.Cover.PreviewText, "今天分享的高审美官网案例总结") {
		t.Fatalf("收藏卡应回填 previewText 摘要防空洞，实际=%q", xGroup.Cover.PreviewText)
	}
	tagSet := make(map[string]bool)
	for _, tg := range xGroup.Tags {
		tagSet[tg] = true
	}
	for _, wantTag := range []string{"x", "前端灵感", "设计", "书签导入"} {
		if !tagSet[wantTag] {
			t.Fatalf("X 收藏条目缺少标签 %q，实际=%v", wantTag, xGroup.Tags)
		}
	}

	if _, ok := byURL["https://www.v2ex.com/t/999"]; !ok {
		t.Fatalf("未找到自定义域名平台 V2EX 收藏条目")
	}
	zhGroup, ok := byURL["https://zhuanlan.zhihu.com/p/42"]
	if !ok || !strings.Contains(zhGroup.Cover.PreviewText, "核心架构与方法论摘要") {
		t.Fatalf("知乎收藏条目或 previewText 不符: %+v", zhGroup)
	}

	if err := f.svc.OpenExternalURL(ctx, "javascript:alert(1)"); err == nil {
		t.Fatalf("OpenExternalURL 必须拦截非 http/https 协议")
	}
	if err := f.svc.OpenExternalURL(ctx, "https://x.com/i/bookmarks"); err != nil {
		t.Fatalf("OpenExternalURL 打开合法书签页失败: %v", err)
	}
	if len(f.opened) == 0 || f.opened[len(f.opened)-1].action != "external" || f.opened[len(f.opened)-1].target != "https://x.com/i/bookmarks" {
		t.Fatalf("OpenExternalURL 未触发 external 打开回调: %+v", f.opened)
	}

	lineBookmarks := "- [V2EX 子域帖子](https://sub.v2ex.com/t/1001)\nhttps://www.v2ex.com/t/999/\n"
	resLines, err := f.svc.ImportBookmarksContent(ctx, ImportBookmarksContentRequest{Content: lineBookmarks})
	if err != nil {
		t.Fatalf("导入多行 Markdown/URL 失败: %v", err)
	}
	if resLines.Total != 2 || resLines.Imported != 1 || resLines.Skipped != 1 {
		t.Fatalf("多行导入去重与子域名匹配不符: %+v", resLines)
	}
}
