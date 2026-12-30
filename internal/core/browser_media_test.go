package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"assetry/internal/core/ingest"
	"assetry/internal/core/model"
)

func TestBrowserClipMediaLandsInLibraryInboxWithSources(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "assetry-hub")
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(hubDir); err != nil {
		t.Fatalf("OpenHub 失败: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok {
		t.Fatal("应有内置收件箱")
	}
	collection, ok := store.CollectionsMount()
	if !ok {
		t.Fatal("应有收藏夹媒体目录")
	}
	media := []struct {
		name, ext string
		kind      model.AssetKind
		bytes     []byte
	}{
		{name: "设计封面.png", ext: ".png", kind: model.AssetKindImage, bytes: m2TestPNGBytes()},
		{name: "交互动效.mp4", ext: ".mp4", kind: model.AssetKindVideo, bytes: append([]byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, make([]byte, 64)...)},
	}
	for _, tt := range media {
		t.Run(tt.name, func(t *testing.T) {
			saved, err := store.IngestExternalClipContext(context.Background(), model.ExternalClipInput{
				Kind: string(tt.kind), URL: "https://cdn.example.com/assets/demo" + tt.ext,
				SourceURL: "https://www.behance.net/gallery/123/demo", Title: strings.TrimSuffix(tt.name, tt.ext),
				FileName: tt.name, ImageBytes: tt.bytes, ExternalID: "web:https://cdn.example.com/assets/demo" + tt.ext,
			})
			if err != nil {
				t.Fatalf("收容媒体失败: %v", err)
			}
			if saved.Kind != tt.kind || saved.Space != model.ItemSpaceMount || saved.MountID != inbox.ID {
				t.Fatalf("媒体应进入主库收件箱: %+v", saved)
			}
			if saved.AssetTier != model.AssetTierSource {
				t.Fatalf("网页媒体默认应为原始资料，不自动精选: %q", saved.AssetTier)
			}
			if saved.MountID == collection.ID || strings.HasPrefix(saved.RelativePath, collection.RootPath) {
				t.Fatal("普通网页媒体不得落入收藏夹")
			}
			if tt.kind == model.AssetKindVideo && (saved.OCR.Kind != model.OCRStatusNotApplicable || saved.ThumbStatus != model.OCRStatusPending) {
				t.Fatalf("视频应保持缩略图待生成且不排队 OCR: ocr=%q thumb=%q", saved.OCR.Kind, saved.ThumbStatus)
			}
			if saved.SourceURL != "https://www.behance.net/gallery/123/demo" {
				t.Fatalf("来源网页丢失: %q", saved.SourceURL)
			}
			if info, err := os.Stat(store.ItemAbsPath(saved)); err != nil || info.Size() != int64(len(tt.bytes)) {
				t.Fatalf("真实媒体文件未落盘: info=%v err=%v", info, err)
			}
			meta := queryText(t, store, `SELECT external_meta FROM items WHERE id = ?`, parseDBID(saved.ID))
			if !strings.Contains(meta, `"url":"https://cdn.example.com/assets/demo`+tt.ext+`"`) || !strings.Contains(meta, `"source_url":"https://www.behance.net/gallery/123/demo"`) {
				t.Fatalf("媒体原始地址与来源网页未完整保留: %s", meta)
			}
			if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}}); len(got) != 0 {
				t.Fatalf("普通网页媒体不得进入收藏夹: %d", len(got))
			}
		})
	}
}

func TestBrowserClipLinkAndNoteStayInMainLibrary(t *testing.T) {
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(filepath.Join(t.TempDir(), "hub")); err != nil {
		t.Fatal(err)
	}
	for _, in := range []model.ExternalClipInput{
		{Kind: "link", URL: "https://dribbble.com/shots/123", SourceURL: "https://dribbble.com/shots/123", Title: "设计作品页"},
		{Kind: "note", SourceURL: "https://example.com/post", Title: "网页摘录", Body: "一段需要长期保存的设计说明"},
	} {
		saved, err := store.IngestExternalClipContext(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Space != model.ItemSpaceMount {
			t.Fatalf("普通网页 %s 应进入主库: %+v", in.Kind, saved)
		}
		if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterCollections}}); len(got) != 0 {
			t.Fatalf("普通网页 %s 不应进入收藏夹: %d", in.Kind, len(got))
		}
	}
}

func TestBrowserClipLegacyWithoutExternalIDIsIdempotent(t *testing.T) {
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(filepath.Join(t.TempDir(), "hub")); err != nil {
		t.Fatal(err)
	}
	in := model.ExternalClipInput{Kind: "image", URL: "https://cdn.example.com/legacy.png", SourceURL: "https://example.com/post", Title: "旧版网页图片", FileName: "legacy.png", ImageBytes: m2TestPNGBytes()}
	first, err := store.IngestExternalClipContext(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.IngestExternalClipContext(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("无 external_id 的旧客户端也应按原始地址去重: first=%s second=%s", first.ID, second.ID)
	}
	var count int
	for _, item := range store.Items() {
		if item.ExternalID == "web:https://cdn.example.com/legacy.png" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("重试不应重复建卡: %d", count)
	}
}

func TestBrowserClipIdempotentAcrossURLSpellings(t *testing.T) {
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(filepath.Join(t.TempDir(), "hub")); err != nil {
		t.Fatal(err)
	}
	base := model.ExternalClipInput{Kind: "image", URL: "https://cdn.example.com/assets/shape.png", SourceURL: "https://dribbble.com/shots/1", Title: "封面", FileName: "shape.png", ImageBytes: m2TestPNGBytes()}
	first, err := store.IngestExternalClipContext(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	variant := base
	variant.URL = "HTTPS://cdn.example.com/assets/shape.png"
	second, err := store.IngestExternalClipContext(context.Background(), variant)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("同一媒体换一种地址写法也必须命中同一条目: first=%s second=%s", first.ID, second.ID)
	}
	stored := queryText(t, store, `SELECT external_id FROM items WHERE id = ?`, parseDBID(first.ID))
	if want := ingest.BrowserClipExternalID(variant.URL); stored != want {
		t.Fatalf("查重键与落库键必须同源: stored=%q want=%q", stored, want)
	}
}

func TestPrepareExternalMediaRejectsHTMLAndUnknownVideo(t *testing.T) {
	store := NewLibraryStore()
	t.Cleanup(func() { store.Close() })
	if err := store.OpenHub(filepath.Join(t.TempDir(), "hub")); err != nil {
		t.Fatal(err)
	}
	ticket, err := store.BeginExternalMediaTicket(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []model.ExternalClipInput{
		{Kind: "image", FileName: "fake.png", ImageBytes: []byte("<html>not image</html>")},
		{Kind: "video", FileName: "fake.mp4", ImageBytes: []byte("#EXTM3U playlist")},
		{Kind: "video", FileName: "fake.webm", ImageBytes: []byte("not webm")},
	} {
		if prep, err := ingest.PrepareExternalMedia(context.Background(), ticket, in); err == nil {
			_ = ingest.DiscardPreparedIngest(prep)
			t.Fatalf("不应接收伪媒体: %+v", in)
		}
	}
}

func TestBrowserExplicitDestinations(t *testing.T) {
	s := m5OpenHubStore(t)
	for _, kind := range []string{"image", "note"} {
		in := model.ExternalClipInput{Kind: kind, URL: "https://cdn.example.org/art.png", SourceURL: "https://www.zhihu.com/question/123", Title: "作品", Body: "文章正文", Note: "作品说明", FileName: "art.png", ImageBytes: smallPNG(t), Destination: "asset"}
		asset, err := s.IngestExternalClipContext(context.Background(), in)
		if err != nil || s.IsCollectionBoundItem(asset) || model.IsCollectionItem(asset) || asset.Space != model.ItemSpaceMount {
			t.Fatalf("普通收集误入收藏夹：%+v %v", asset, err)
		}
		in.Destination = "collection"
		in.Tags = []string{"设计", "#设计", "字体"}
		saved, err := s.IngestExternalClipContext(context.Background(), in)
		if err != nil || !s.IsCollectionBoundItem(saved) || saved.ID == asset.ID || strings.Join(saved.Tags, ",") != "设计,字体" {
			t.Fatalf("收藏归属或标签错误：%+v %v", saved, err)
		}
		if kind == "image" {
			m, ok := s.MountForItem(saved)
			if !ok || m.Kind != model.MountKindSystemCollections {
				t.Fatal("收藏图片必须落入收藏挂载")
			}
			in.Tags = []string{"字体", "海报"}
			again, err := s.IngestExternalClipContext(context.Background(), in)
			if err != nil || again.ID != saved.ID || strings.Join(again.Tags, ",") != "设计,字体,海报" {
				t.Fatalf("重复收藏需复用图片并追加标签：%v %v", again.Tags, err)
			}
		}
		in.SourceURL = "https://example.org/not-enabled"
		if _, err := s.IngestExternalClipContext(context.Background(), in); err == nil {
			t.Fatal("没有启用的平台不能显式收藏")
		}
	}
}

func TestBrowserAssetDoesNotMutateMatchingXBookmark(t *testing.T) {
	s := m5OpenHubStore(t)
	const source = "https://x.com/user/status/777"
	report, err := s.SyncExternalXBookmarks(model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, Items: []model.ExternalSyncItem{{ExternalID: "777", TweetID: "777", Kind: "note", URL: source, Text: "原帖", Note: "原帖"}}})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("创建书签失败：%+v %v", report, err)
	}
	bookmark := s.Items()[0]
	asset, err := s.IngestExternalClip(model.ExternalClipInput{Destination: "asset", Kind: "note", SourceURL: source, Body: "摘录"})
	if err != nil {
		t.Fatal(err)
	}
	s.UpdateGroupNote(asset.ID, "编辑摘录")
	s.AddTagToGroup(asset.ID, "摘录标签")
	s.DeleteItemGroup(asset.ID)
	got, found := s.ItemByID(bookmark.ID)
	if !found || got.Note != bookmark.Note || len(got.Tags) != len(bookmark.Tags) {
		t.Fatalf("编辑或删除资产误伤书签：found=%v note=%q tags=%v", found, got.Note, got.Tags)
	}
	if _, found := s.ItemByID(asset.ID); found {
		t.Fatal("摘录未移除")
	}
}

func TestExplicitBrowserClipRejectsEmptyMediaURL(t *testing.T) {
	s := m5OpenHubStore(t)
	in := model.ExternalClipInput{Destination: "asset", Kind: "image", URL: "https://cdn.example.org/art.png", FileName: "art.png", ImageBytes: smallPNG(t)}
	asset, err := s.IngestExternalClip(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Destination, in.SourceURL, in.URL, in.ExternalID, in.Tags = "collection", "https://zhihu.com/question/1", "", asset.ExternalID, []string{"海报"}
	if _, err := s.IngestExternalClip(in); err == nil {
		t.Fatal("必须拒绝空地址借用另一归属的媒体标识")
	}
}

func TestCollectionVideoSavesCoverLinkWithoutMediaFileAndDedups(t *testing.T) {
	s := m5OpenHubStore(t)
	poster := "https://i0.hdslb.com/bfs/archive/demo-cover.jpg"
	source := "https://www.bilibili.com/video/BV1demo"
	first, err := s.IngestExternalClipContext(context.Background(), model.ExternalClipInput{
		Destination: "collection",
		Kind:        "video",
		URL:         "https://upos.example.com/blocked.m4s",
		SourceURL:   source,
		PosterURL:   poster,
		Title:       "示例视频",
		Note:        "视频简介",
		Tags:        []string{"动效"},
	})
	if err != nil {
		t.Fatalf("收藏视频应落为封面链接卡: %v", err)
	}
	if first.Kind != model.AssetKindLink || first.Space != model.ItemSpaceCollection || !s.IsCollectionBoundItem(first) {
		t.Fatalf("归属或类型错误: %+v", first)
	}
	if first.SourceURL != source || first.ExternalPosterURL != poster || !first.HasExternalVideo || first.ThumbStatus != model.OCRStatusPending {
		t.Fatalf("封面/视频标记/缩略图排队错误: %+v", first)
	}
	if first.RelativePath != "" {
		t.Fatalf("收藏视频不得写入本地媒体文件: %q", first.RelativePath)
	}
	second, err := s.IngestExternalClipContext(context.Background(), model.ExternalClipInput{
		Destination: "collection",
		Kind:        "link",
		URL:         source,
		SourceURL:   source,
		PosterURL:   poster,
		MediaType:   "video",
		Title:       "示例视频",
		Tags:        []string{"动效", "参考"},
	})
	if err != nil {
		t.Fatalf("重复收藏视频链接应幂等复用: %v", err)
	}
	if second.ID != first.ID || strings.Join(second.Tags, ",") != "动效,参考" {
		t.Fatalf("重复收藏应复用原卡并追加缺失标签: first=%s second=%+v", first.ID, second)
	}
}
