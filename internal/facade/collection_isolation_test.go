package facade

import (
	"context"
	"testing"

	"assetry/internal/core/model"
)

// seedCollectionPost 写入一条带本地图片的 X 收藏帖子（图片与帖子同属收藏夹空间并绑定同一原帖链接）。
func seedCollectionPost(t *testing.T, f *fixture, tweetID, sourceURL string, tags []string) model.AssetItem {
	t.Helper()
	report, err := f.store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: tweetID + "#0",
			TweetID:    tweetID,
			Kind:       "image",
			Name:       "收藏帖子图片 " + tweetID,
			Text:       "收藏帖子正文 " + tweetID,
			URL:        sourceURL,
			Tags:       tags,
			Image: &model.ExternalImageInput{
				URL:      "https://pbs.twimg.com/media/" + tweetID + ".png",
				FileName: "post-" + tweetID + ".png",
				Bytes:    samplePNG,
			},
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("写入收藏帖子失败: report=%+v err=%v", report, err)
	}
	for _, it := range f.store.Items() {
		if it.ExternalID == tweetID+"#0" {
			if it.Space != model.ItemSpaceCollection {
				t.Fatalf("收藏帖子图片应位于收藏夹空间，实际 %q", it.Space)
			}
			return it
		}
	}
	t.Fatalf("找不到刚写入的收藏帖子 %s", tweetID)
	return model.AssetItem{}
}

func groupContainsID(groups []ItemGroupDTO, id string) bool {
	for _, g := range groups {
		if g.Cover.ID == id {
			return true
		}
	}
	return false
}

func collectionMediaLeaks(t *testing.T, groups []ItemGroupDTO) []string {
	t.Helper()
	var leaked []string
	for _, g := range groups {
		if g.Cover.Space == string(model.ItemSpaceCollection) {
			leaked = append(leaked, g.Cover.Title)
		}
	}
	return leaked
}

func TestOpenCollectionPostSourceOpensOriginalURL(t *testing.T) {
	f := newFixture(t)
	postURL := "https://x.com/someone/status/987654321"
	post := seedCollectionPost(t, f, "987654321", postURL, nil)
	if f.store.ItemAbsPath(post) == "" {
		t.Fatal("测试前提：收藏帖子应绑定本地图片文件")
	}

	var calls []openCall
	f.svc.sys.OpenHandler = func(action, target string) error {
		calls = append(calls, openCall{action: action, target: target})
		return nil
	}
	if err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: post.ID, Action: "source"}); err != nil {
		t.Fatalf("双击收藏帖子打开原帖失败: %v", err)
	}
	if len(calls) != 1 || calls[0].target != postURL {
		t.Fatalf("双击收藏帖子应打开原帖链接 %s，实际调用: %+v", postURL, calls)
	}
	if calls[0].target == f.store.ItemAbsPath(post) {
		t.Fatal("双击收藏帖子不应打开本地图片文件")
	}

	// 详情栏预览双击仍走快速预览本地媒体
	calls = nil
	if err := f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: post.ID, Action: "quicklook"}); err != nil {
		t.Fatalf("快速预览收藏图片失败: %v", err)
	}
	if len(calls) != 1 || calls[0].action != "quicklook" || calls[0].target != f.store.ItemAbsPath(post) {
		t.Fatalf("详情栏快速预览应仍打开本地媒体，实际: %+v", calls)
	}
}

func TestOpenCollectionPostSourceFallsBackWithoutURL(t *testing.T) {
	f := newFixture(t)
	note, err := f.svc.CreateNote(context.Background(), CreateNoteRequest{Title: "纯本地收藏笔记", Body: "没有原帖链接的收藏笔记"})
	if err != nil {
		t.Fatalf("新建收藏笔记失败: %v", err)
	}
	if note.SourceURL != "" {
		t.Fatalf("测试前提：纯本地笔记不应有原帖链接，实际 %q", note.SourceURL)
	}
	var calls []openCall
	f.svc.sys.OpenHandler = func(action, target string) error {
		calls = append(calls, openCall{action: action, target: target})
		return nil
	}
	_ = f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: note.ID, Action: "source"})
	for _, c := range calls {
		if c.action == "external" {
			t.Fatalf("无原帖链接时不应调用浏览器打开，实际: %+v", calls)
		}
	}

	// 非法协议的来源链接不得交给系统浏览器
	bad, err := f.store.IngestExternalClip(model.ExternalClipInput{Kind: "link", URL: "javascript:alert(1)", SourceURL: "javascript:alert(1)", Title: "非法链接"})
	if err == nil {
		calls = nil
		_ = f.svc.OpenItem(context.Background(), OpenItemRequest{ItemID: bad.ID, Action: "source"})
		for _, c := range calls {
			if c.target == "javascript:alert(1)" {
				t.Fatalf("非法协议链接不应被打开: %+v", calls)
			}
		}
	}
}

func TestCollectionsIsolatedFromAssetLibrary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	before, err := f.svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("读取初始 Bootstrap 失败: %v", err)
	}
	post := seedCollectionPost(t, f, "555000111", "https://x.com/u/status/555000111", []string{"收藏专属标签"})
	note, err := f.svc.CreateNote(ctx, CreateNoteRequest{Title: "收藏夹纯文字", Body: "隔离检索关键词收藏正文"})
	if err != nil {
		t.Fatalf("新建收藏笔记失败: %v", err)
	}

	for _, req := range []SearchRequest{
		{Scope: "all"},
		{Scope: "assets"},
		{Scope: "untagged"},
		{Scope: "all", Tags: []string{"收藏专属标签"}},
		{Scope: "mount", MountUID: f.shelfUID, Query: "收藏帖子"},
		{Scope: "all", Query: "隔离检索关键词收藏正文"},
		{Scope: "all", Query: "收藏帖子"},
	} {
		req.Limit = 200
		resp, err := f.svc.Search(ctx, req)
		if err != nil {
			t.Fatalf("检索 %+v 失败: %v", req, err)
		}
		if leaked := collectionMediaLeaks(t, resp.Groups); len(leaked) > 0 || groupContainsID(resp.Groups, post.ID) || groupContainsID(resp.Groups, note.ID) {
			t.Fatalf("资产库检索 %+v 不应出现收藏夹内容，泄漏: %v", req, leaked)
		}
		for _, tag := range resp.TopTags {
			if tag.Tag == "收藏专属标签" {
				t.Fatalf("资产库检索 %+v 的标签候选不应包含收藏夹标签", req)
			}
		}
	}

	hybrid, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Query: "收藏帖子", SearchMode: "hybrid", Limit: 200})
	if err != nil {
		t.Fatalf("混合检索失败: %v", err)
	}
	if groupContainsID(hybrid.Groups, post.ID) || len(collectionMediaLeaks(t, hybrid.Groups)) > 0 {
		t.Fatal("混合检索不应返回收藏夹内容")
	}

	// 收藏夹范围仍正常展示帖子
	for _, req := range []SearchRequest{{Scope: "collections", ScopePinned: true}, {Scope: "collections", Query: "收藏帖子"}} {
		req.Limit = 200
		resp, err := f.svc.Search(ctx, req)
		if err != nil {
			t.Fatalf("收藏夹检索 %+v 失败: %v", req, err)
		}
		if !groupContainsID(resp.Groups, post.ID) {
			t.Fatalf("收藏夹检索 %+v 应包含收藏帖子", req)
		}
	}
	platform, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", Platform: model.PlatformX, ScopePinned: true, Limit: 200})
	if err != nil || !groupContainsID(platform.Groups, post.ID) {
		t.Fatalf("按平台查看收藏夹应包含 X 帖子: err=%v", err)
	}

	// 详情栏仍能看到帖子绑定的媒体成员
	detail, err := f.svc.GetItem(ctx, post.ID)
	if err != nil || len(detail.Members) == 0 {
		t.Fatalf("收藏帖子详情应包含绑定媒体: members=%d err=%v", len(detail.Members), err)
	}

	boot, err := f.svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("读取 Bootstrap 失败: %v", err)
	}
	if boot.Counts.All != before.Counts.All {
		t.Fatalf("「全部」计数不应包含收藏夹内容: before=%d after=%d", before.Counts.All, boot.Counts.All)
	}
	if boot.Counts.Collections < 2 {
		t.Fatalf("收藏夹计数应包含新增收藏，实际 %d", boot.Counts.Collections)
	}
	for _, tag := range boot.Tags {
		if tag.Tag == "收藏专属标签" {
			t.Fatal("侧栏标签统计不应包含收藏夹专属标签")
		}
	}

	// 显式「转存为资产」后，复制出的资产应出现在资产库
	if _, err := f.svc.SaveCollectionToAsset(ctx, SaveCollectionRequest{ItemID: post.ID, TargetMountUID: f.shelfUID}); err != nil {
		t.Fatalf("转存为资产失败: %v", err)
	}
	assets, err := f.svc.Search(ctx, SearchRequest{Scope: "all", Limit: 200})
	if err != nil {
		t.Fatalf("转存后检索失败: %v", err)
	}
	promoted := 0
	for _, it := range f.store.Items() {
		if it.MountUID == f.shelfUID && it.Space != model.ItemSpaceCollection && it.SourceURL == "https://x.com/u/status/555000111" {
			promoted++
			if !groupContainsID(assets.Groups, it.ID) {
				t.Fatalf("转存出的资产 %s 应出现在资产库", it.Title)
			}
		}
	}
	if promoted == 0 {
		t.Fatal("转存为资产应在目标文件夹生成资产条目")
	}
	if groupContainsID(assets.Groups, post.ID) {
		t.Fatal("转存后原收藏帖子仍不应出现在资产库")
	}
	colls, err := f.svc.Search(ctx, SearchRequest{Scope: "collections", ScopePinned: true, Limit: 200})
	if err != nil || !groupContainsID(colls.Groups, post.ID) {
		t.Fatalf("转存后收藏夹仍应保留原帖: err=%v", err)
	}
}
