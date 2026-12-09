package core

import (
	"context"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/identity"
	"assetry/internal/core/model"
	"assetry/internal/core/schema"
	"fmt"
	"os"
	"path/filepath"

	"github.com/egoist/mygo/plugins/sqlite"
)

// syncXTweetImages 用真实 X 书签同步链路把一条推文的 count 张图落到测试库，
// 返回 external_id → 条目（用于断言聚合、编辑与删除撤回的真实数据）。
func syncXTweetImages(t *testing.T, store *LibraryStore, tweetID string, count int) map[string]model.AssetItem {
	t.Helper()
	png := smallPNG(t)
	items := make([]model.ExternalSyncItem, 0, count)
	for i := 0; i < count; i++ {
		filename := fmt.Sprintf("X-demo-%s-%d.png", tweetID, i+1)
		items = append(items, model.ExternalSyncItem{
			ExternalID:   fmt.Sprintf("%s#%d", tweetID, i),
			TweetID:      tweetID,
			Kind:         "image",
			Name:         filename,
			Note:         fmt.Sprintf("作者 (@demo)\n\n推文 %s 第 %d 张", tweetID, i+1),
			URL:          fmt.Sprintf("https://x.com/demo/status/%s", tweetID),
			AuthorHandle: "demo",
			AuthorName:   "Demo",
			MediaIndex:   intPtr(i),
			MediaTotal:   count,
			Image: &model.ExternalImageInput{
				URL:      fmt.Sprintf("https://pbs.twimg.com/media/%s-%d.png", tweetID, i),
				FileName: filename,
				Bytes:    png,
			},
		})
	}
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark, FolderName: "设计", Tags: []string{"x-bookmark"}, Items: items,
	})
	if err != nil || report.Inserted != count || report.Failed != 0 {
		t.Fatalf("X 图片同步失败: report=%+v err=%v", report, err)
	}
	out := make(map[string]model.AssetItem, count)
	for _, item := range store.Items() {
		if strings.HasPrefix(item.ExternalID, tweetID+"#") {
			out[item.ExternalID] = item
		}
	}
	if len(out) != count {
		t.Fatalf("同步后条目数不符: got %d want %d", len(out), count)
	}
	return out
}

// reopenTestLibrary 关闭当前 store 并在同一库根重开一个，验证重启后的事实字段与写库结果。
func reopenTestLibrary(t *testing.T, store *LibraryStore) *LibraryStore {
	t.Helper()
	root := store.CurrentLocation.RootPath
	store.Close()
	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	if !reopened.SelectDirectory(root, false) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	t.Cleanup(func() { reopened.Close() })
	return reopened
}

// libraryFilePath 返回条目在库内的绝对路径。
func libraryFilePath(t *testing.T, store *LibraryStore, item model.AssetItem) string {
	t.Helper()
	if store.CurrentLocation == nil || item.RelativePath == "" {
		t.Fatalf("条目缺少库内相对路径: %+v", item)
	}
	return filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
}

// TestGroupItemsCollapsesMultiImageTweet 验证 4 图推文（#0..#3）聚合为 1 组且封面为 #0。
func TestGroupItemsCollapsesMultiImageTweet(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4101", 4)

	for i := 0; i < 4; i++ {
		item := images[fmt.Sprintf("4101#%d", i)]
		if item.ExternalSource != model.ExternalSourceXBookmark {
			t.Fatalf("第 %d 张外部来源未回填: %+v", i, item)
		}
		if item.MediaIndex != i {
			t.Fatalf("第 %d 张媒体序号错误: %d", i, item.MediaIndex)
		}
		if item.HasExternalVideo {
			t.Fatalf("纯图片推文不应带视频信息: %+v", item)
		}
		if key := model.GroupKeyForItem(item); key != "x:4101" {
			t.Fatalf("第 %d 张分组键错误: %q", i, key)
		}
	}

	groups := model.GroupItems(store.Items())
	if len(groups) != 1 {
		t.Fatalf("4 张图应聚合成 1 组，实际 %d", len(groups))
	}
	group := groups[0]
	if group.Key != "x:4101" {
		t.Fatalf("组键错误: %q", group.Key)
	}
	if len(group.Members) != 4 {
		t.Fatalf("组成员数错误: %d", len(group.Members))
	}
	if group.Cover.ExternalID != "4101#0" {
		t.Fatalf("封面应为 #0: %q", group.Cover.ExternalID)
	}
	if group.HasVideo {
		t.Fatal("纯图片组不应亮视频角标")
	}
	for i, member := range group.Members {
		if want := fmt.Sprintf("4101#%d", i); member.ExternalID != want {
			t.Fatalf("组内第 %d 位应为 %s，实际 %s", i, want, member.ExternalID)
		}
	}

	// 组查询：任意成员都能查到整组，成员 ID 有序且封面在前
	memberIDs := store.GroupMemberIDs(images["4101#2"].ID)
	if len(memberIDs) != 4 || memberIDs[0] != images["4101#0"].ID {
		t.Fatalf("组内成员 ID 不符合预期: %v", memberIDs)
	}
	found, ok := store.GroupForItem(images["4101#3"].ID)
	if !ok || found.Key != "x:4101" || len(found.Members) != 4 {
		t.Fatalf("按成员查组失败: %+v ok=%v", found, ok)
	}
}

// TestGroupKeyCollapsesSameTweetCollects 验证 /photo/N、query、twitter.com 域名与同推文右键收集都并入同一组。
func TestGroupKeyCollapsesSameTweetCollects(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4102", 1)

	clipLink, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind:      "link",
		URL:       "https://pbs.twimg.com/media/clip-link.png",
		SourceURL: "https://twitter.com/demo/status/4102/photo/2?s=20&t=abc",
		Title:     "右键收集的推文链接",
	})
	if err != nil {
		t.Fatalf("右键收集链接失败: %v", err)
	}
	clipImage, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://pbs.twimg.com/media/clip-image.png",
		SourceURL:  "https://x.com/demo/status/4102?ref=bookmark#m",
		Title:      "右键收集的推文图片",
		FileName:   "右键图.png",
		ImageBytes: smallPNG(t),
	})
	if err != nil {
		t.Fatalf("右键收集图片失败: %v", err)
	}

	if key := model.GroupKeyForItem(clipLink); key != "x:4102" {
		t.Fatalf("右键链接应归入同组: %q", key)
	}
	if key := model.GroupKeyForItem(clipImage); key != "x:4102" {
		t.Fatalf("右键图片应归入同组: %q", key)
	}

	groups := model.GroupItems(store.Items())
	if len(groups) != 1 || groups[0].Key != "x:4102" {
		t.Fatalf("同一推文应聚合为 1 组，实际 %+v", groups)
	}
	if len(groups[0].Members) != 3 {
		t.Fatalf("组内应包含书签图与右键收集的链接 / 图片，实际 %d", len(groups[0].Members))
	}
	if groups[0].Cover.ExternalID != "4102#0" {
		t.Fatalf("封面应优先取序号最小的图片: %q", groups[0].Cover.ExternalID)
	}
	// 图片排在链接之前
	if groups[0].Members[len(groups[0].Members)-1].Kind != model.AssetKindLink {
		t.Fatalf("链接应排在图片之后: %+v", groups[0].Members)
	}
	if ids := store.GroupMemberIDs(clipLink.ID); len(ids) != 3 || ids[0] != images["4102#0"].ID {
		t.Fatalf("右键链接的组内成员不符合预期: %v", ids)
	}
}

// TestGroupKeyIgnoresNonStatusURL 验证非 X 帖子地址不分组，且非数字推文 ID 不会被误认。
func TestGroupKeyIgnoresNonStatusURL(t *testing.T) {
	cases := []struct {
		name string
		item model.AssetItem
		want string
	}{
		{name: "普通网页", item: model.AssetItem{ID: "a-1", SourceURL: "https://example.com/articles/1"}, want: ""},
		{name: "非 status 的 X 主页", item: model.AssetItem{ID: "a-2", SourceURL: "https://x.com/demo"}, want: ""},
		{name: "博客 status 路径", item: model.AssetItem{ID: "a-3", SourceURL: "https://example.com/demo/status/123"}, want: ""},
		{name: "书签卡无数字 ID", item: model.AssetItem{ID: "a-4", ExternalSource: model.ExternalSourceXBookmark, ExternalID: "abc#1"}, want: ""},
		{name: "书签卡纯数字 ID", item: model.AssetItem{ID: "a-5", ExternalSource: model.ExternalSourceXBookmark, ExternalID: "77#1"}, want: "x:77"},
		{name: "browser_clip 不按 external_id 分组", item: model.AssetItem{ID: "a-6", ExternalSource: model.ExternalSourceBrowserClip, ExternalID: "88#0"}, want: ""},
		{name: "photo 后缀", item: model.AssetItem{ID: "a-7", SourceURL: "https://x.com/demo/status/99/photo/3"}, want: "x:99"},
		{name: "twitter 域名带参数", item: model.AssetItem{ID: "a-8", SourceURL: "https://twitter.com/demo/status/100?ref=bookmark"}, want: "x:100"},
		{name: "mobile 域名带片段", item: model.AssetItem{ID: "a-9", SourceURL: "https://mobile.x.com/demo/status/101#m"}, want: "x:101"},
		{name: "推文 ID 紧跟字母非有效 status URL", item: model.AssetItem{ID: "a-10", SourceURL: "https://x.com/demo/status/12a"}, want: ""},
	}
	for _, tc := range cases {
		if got := model.GroupKeyForItem(tc.item); got != tc.want {
			t.Fatalf("%s 分组键错误: got %q want %q", tc.name, got, tc.want)
		}
	}

	// 真实库里的普通链接条目：各自独立成 1 成员组，Key 为条目 ID
	store := newTestLibraryStore(t)
	link := store.IngestTextOrURL("https://example.com/articles/42", false)
	if link == nil {
		t.Fatal("链接入库失败")
	}
	groups := model.GroupItems(store.Items())
	if len(groups) != 1 || groups[0].Key != link.ID || len(groups[0].Members) != 1 {
		t.Fatalf("非 X 帖子不应分组: %+v", groups)
	}
	if ids := store.GroupMemberIDs(link.ID); len(ids) != 1 || ids[0] != link.ID {
		t.Fatalf("未分组条目应返回自身: %v", ids)
	}
	if ids := store.GroupMemberIDs("a-99999"); len(ids) != 0 {
		t.Fatalf("不存在的条目不应返回成员: %v", ids)
	}
}

// TestExternalMediaFactsPersistAfterReopen 验证 ExternalID / MediaIndex / HasExternalVideo
// 在重启重开后与刚同步入库时完全一致（零结构迁移）。
func TestExternalMediaFactsPersistAfterReopen(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4200", 3)

	videoReport, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark, Tags: []string{"x-bookmark"},
		Items: []model.ExternalSyncItem{{
			ExternalID: "4201#0", TweetID: "4201", Kind: "link", Name: "X-demo-4201",
			Note: "视频推文备注", URL: "https://x.com/demo/status/4201",
			AuthorHandle: "demo", AuthorName: "Demo",
			MediaType: "video", PosterURL: "https://pbs.twimg.com/poster.jpg", VideoURL: "https://video.twimg.com/a.mp4",
			MediaItems: []model.ExternalMediaItem{{Type: "video", PosterURL: "https://pbs.twimg.com/poster.jpg", VideoURL: "https://video.twimg.com/a.mp4"}},
		}},
	})
	if err != nil || videoReport.Inserted != 1 {
		t.Fatalf("视频推文同步失败: %+v err=%v", videoReport, err)
	}
	var videoItem model.AssetItem
	for _, item := range store.Items() {
		if item.ExternalID == "4201#0" {
			videoItem = item
		}
	}
	if videoItem.ID == "" {
		t.Fatal("未找到视频链接卡片")
	}
	if !videoItem.HasExternalVideo {
		t.Fatalf("刚同步入库的视频卡应带视频信息: %+v", videoItem)
	}
	if videoItem.MediaIndex != 0 {
		t.Fatalf("视频卡媒体序号应为 0: %d", videoItem.MediaIndex)
	}

	reopened := reopenTestLibrary(t, store)
	for id, want := range images {
		got := findItemByID(reopened, want.ID)
		if got == nil {
			t.Fatalf("重开后条目丢失: %s", id)
		}
		if got.ExternalID != id {
			t.Fatalf("重开后 external_id 不一致: got %q want %q", got.ExternalID, id)
		}
		if got.MediaIndex != want.MediaIndex {
			t.Fatalf("重开后媒体序号不一致: got %d want %d", got.MediaIndex, want.MediaIndex)
		}
		if got.HasExternalVideo != want.HasExternalVideo {
			t.Fatalf("重开后视频标记不一致: got %v want %v", got.HasExternalVideo, want.HasExternalVideo)
		}
	}
	gotVideo := findItemByID(reopened, videoItem.ID)
	if gotVideo == nil {
		t.Fatal("重开后视频卡丢失")
	}
	if gotVideo.ExternalID != "4201#0" || gotVideo.MediaIndex != 0 || !gotVideo.HasExternalVideo {
		t.Fatalf("重开后视频卡事实字段不一致: %+v", gotVideo)
	}

	groups := model.GroupItems(reopened.Items())
	if len(groups) != 2 {
		t.Fatalf("重开后应仍是 2 组，实际 %d", len(groups))
	}
	for _, group := range groups {
		switch group.Key {
		case "x:4200":
			if len(group.Members) != 3 || group.Cover.ExternalID != "4200#0" || group.HasVideo {
				t.Fatalf("4 图组重开后不一致: %+v", group)
			}
		case "x:4201":
			if len(group.Members) != 1 || !group.HasVideo {
				t.Fatalf("视频组重开后不一致: %+v", group)
			}
		default:
			t.Fatalf("出现未预期分组: %q", group.Key)
		}
	}
}

// TestGroupEditsSyncAllMembersAndPersist 验证标签 / 备注 / 标题整组写入全部成员且重启后保留。
func TestGroupEditsSyncAllMembersAndPersist(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4300", 3)
	coverID := images["4300#0"].ID

	store.AddTagToGroup(coverID, "整组标签")
	store.UpdateGroupNote(coverID, "整组备注：三张图共用")
	store.UpdateGroupTitle(coverID, "整组标题")

	for id, want := range images {
		got := findItemByID(store, want.ID)
		if got == nil {
			t.Fatalf("条目丢失: %s", id)
		}
		if !containsTag(got.Tags, "整组标签") {
			t.Fatalf("%s 未同步标签: %v", id, got.Tags)
		}
		if got.Note != "整组备注：三张图共用" {
			t.Fatalf("%s 未同步备注: %q", id, got.Note)
		}
		if got.Title != "整组标题" {
			t.Fatalf("%s 未同步标题: %q", id, got.Title)
		}
	}
	// FTS 同步：搜索整组标签与备注都能命中全部 3 条
	if hits := store.FilterItems(model.ItemQuery{Text: "整组标签"}); len(hits) != 3 {
		t.Fatalf("整组标签未进入全部成员的 FTS: %d", len(hits))
	}
	if hits := store.FilterItems(model.ItemQuery{Text: "三张图共用"}); len(hits) != 3 {
		t.Fatalf("整组备注未进入全部成员的 FTS: %d", len(hits))
	}

	reopened := reopenTestLibrary(t, store)
	for id, want := range images {
		got := findItemByID(reopened, want.ID)
		if got == nil {
			t.Fatalf("重开后条目丢失: %s", id)
		}
		if !containsTag(got.Tags, "整组标签") || got.Note != "整组备注：三张图共用" || got.Title != "整组标题" {
			t.Fatalf("%s 重开后整组编辑丢失: %+v", id, got)
		}
	}

	// 移除标签同样同步全组
	reopened.RemoveTagFromGroup(coverID, "整组标签")
	for id, want := range images {
		got := findItemByID(reopened, want.ID)
		if got == nil || containsTag(got.Tags, "整组标签") {
			t.Fatalf("%s 移除标签未同步全组: %+v", id, got)
		}
	}
}

// TestDeleteItemGroupTrashesAllAndSingleUndoRestores 验证整组删除 4 张图后，
// 一次 UndoLastDelete 就恢复 4 个文件与 4 条记录（连同标签 / 备注 / OCR / FTS）。
func TestDeleteItemGroupTrashesAllAndSingleUndoRestores(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4400", 4)
	coverID := images["4400#0"].ID
	store.AddTagToGroup(coverID, "整组")
	store.UpdateGroupNote(coverID, "整组备注")
	for externalID, item := range images {
		if err := store.SetItemOCR(item.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: "图注 " + externalID}); err != nil {
			t.Fatalf("写入 OCR 失败: %v", err)
		}
	}

	paths := make(map[string]string, 4)
	for externalID, item := range images {
		abs := libraryFilePath(t, store, item)
		if _, err := os.Stat(abs); err != nil {
			t.Fatalf("%s 入库副本不存在: %v", externalID, err)
		}
		paths[externalID] = abs
	}

	if outcome := store.DeleteItemGroup(coverID); outcome != DeletePerformed {
		t.Fatalf("整组删除失败: %v（%s）", outcome, banner(t, store))
	}
	if visible := len(store.Items()); visible != 0 {
		t.Fatalf("整组删除后不应有可见条目: %d", visible)
	}
	if got := countAllRows(t, store); got != 0 {
		t.Fatalf("整组删除后库里不应有未删条目: %d", got)
	}
	trashRoot := tempTrashRoot(t, store)
	if entries, err := os.ReadDir(trashRoot); err != nil || len(entries) != 4 {
		t.Fatalf("整组删除后废纸篓应有 4 个文件: %v err=%v", entries, err)
	}
	for externalID, abs := range paths {
		if _, err := os.Stat(abs); !os.IsNotExist(err) {
			t.Fatalf("%s 删除后仍留在库内: %v", externalID, err)
		}
	}
	if !store.HasUndoableDelete() {
		t.Fatal("整组删除后应保留一次可撤回批次")
	}

	// 单次撤回整组恢复
	if restored := store.UndoLastDelete(); restored == nil {
		t.Fatalf("整组撤回失败: %s", banner(t, store))
	}
	if store.HasUndoableDelete() {
		t.Fatal("整组撤回后不应再有可撤回批次")
	}
	visible := store.Items()
	if len(visible) != 4 {
		t.Fatalf("整组撤回后应有 4 条记录，实际 %d", len(visible))
	}
	for _, item := range visible {
		abs := libraryFilePath(t, store, item)
		got, err := os.ReadFile(abs)
		if err != nil || len(got) == 0 {
			t.Fatalf("%s 文件未回到原位: %v", item.ExternalID, err)
		}
		if !containsTag(item.Tags, "整组") {
			t.Fatalf("%s 标签未恢复: %v", item.ExternalID, item.Tags)
		}
		if item.Note != "整组备注" {
			t.Fatalf("%s 备注未恢复: %q", item.ExternalID, item.Note)
		}
		if item.OCR.Kind != model.OCRStatusReady || item.OCR.Text != "图注 "+item.ExternalID {
			t.Fatalf("%s OCR 未恢复: %+v", item.ExternalID, item.OCR)
		}
		dbID := parseDBID(item.ID)
		if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE id = ? AND deleted_at IS NULL AND trash_path IS NULL`, dbID); got != 1 {
			t.Fatalf("%s 软删除字段未清空", item.ExternalID)
		}
		if got := queryInt(t, store, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ? AND text = ?`, dbID, "图注 "+item.ExternalID); got != 1 {
			t.Fatalf("%s OCR 正文行未保留", item.ExternalID)
		}
		if got := queryInt(t, store, `SELECT COUNT(*) FROM items_fts WHERE rowid = ?`, dbID); got != 1 {
			t.Fatalf("%s FTS 行未重建", item.ExternalID)
		}
	}
	if hits := store.FilterItems(model.ItemQuery{Text: "图注"}); len(hits) != 4 {
		t.Fatalf("整组撤回后 OCR 正文未全部进入 FTS: %d", len(hits))
	}
	if entries, err := os.ReadDir(trashRoot); err != nil || len(entries) != 0 {
		t.Fatalf("整组撤回后废纸篓应清空: %v err=%v", entries, err)
	}

	// 整组恢复后仍是一个 4 成员组卡
	groups := model.GroupItems(store.Items())
	if len(groups) != 1 || len(groups[0].Members) != 4 || groups[0].Cover.ExternalID != "4400#0" {
		t.Fatalf("整组撤回后组卡结构不对: %+v", groups)
	}
}

// TestDeleteItemGroupWithInPlaceMemberNeedsConfirmThenUndo 验证含 in_place 成员的组删除
// 先二次确认，确认后整组删除，并且一次撤回把整组（含用户原文件）恢复。
func TestDeleteItemGroupWithInPlaceMemberNeedsConfirmThenUndo(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4500", 1)
	coverID := images["4500#0"].ID

	inPlacePath := filepath.Join(store.CurrentLocation.RootPath, "原稿.png")
	inPlaceBytes := smallPNG(t)
	if err := os.WriteFile(inPlacePath, inPlaceBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	created := store.IngestFiles([]string{inPlacePath}, false)
	if len(created) != 1 || created[0].Storage != "in_place" {
		t.Fatalf("库内文件应为 in_place 存储: %+v", created)
	}
	store.UpdateSourceURL(created[0].ID, "https://x.com/demo/status/4500/photo/2")

	memberIDs := store.GroupMemberIDs(coverID)
	if len(memberIDs) != 2 {
		t.Fatalf("库内原文件应并入同推文组: %v", memberIDs)
	}

	outcome := store.DeleteItemGroup(coverID)
	if outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("含库内原文件的组删除应先确认: %v", outcome)
	}
	if store.PendingInPlaceDelete == nil || len(store.PendingInPlaceDelete.MemberIDs) != 2 {
		t.Fatalf("待确认删除未记录整组成员: %+v", store.PendingInPlaceDelete)
	}
	if !strings.Contains(banner(t, store), "库内原文件") {
		t.Fatalf("缺少二次确认提示: %q", banner(t, store))
	}
	if len(store.Items()) != 2 {
		t.Fatalf("未确认前条目不应消失: %d", len(store.Items()))
	}
	for _, item := range store.Items() {
		if _, err := os.Stat(libraryFilePath(t, store, item)); err != nil {
			t.Fatalf("未确认前文件不得移动: %v", err)
		}
	}

	if confirmed := store.ConfirmPendingInPlaceDelete(); confirmed != DeletePerformed {
		t.Fatalf("确认后整组删除失败: %v（%s）", confirmed, banner(t, store))
	}
	if visible := len(store.Items()); visible != 0 {
		t.Fatalf("确认后条目应全部消失: %d", visible)
	}
	if entries, err := os.ReadDir(tempTrashRoot(t, store)); err != nil || len(entries) != 2 {
		t.Fatalf("确认后废纸篓应有 2 个文件: %v err=%v", entries, err)
	}
	if _, err := os.Stat(inPlacePath); !os.IsNotExist(err) {
		t.Fatalf("确认后用户原文件应移入废纸篓: %v", err)
	}

	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("整组撤回失败: %s", banner(t, store))
	}
	if visible := len(store.Items()); visible != 2 {
		t.Fatalf("整组撤回后应有 2 条记录: %d", visible)
	}
	back, err := os.ReadFile(inPlacePath)
	if err != nil || string(back) != string(inPlaceBytes) {
		t.Fatalf("库内原文件未原样恢复: %q err=%v", back, err)
	}
	if entries, err := os.ReadDir(tempTrashRoot(t, store)); err != nil || len(entries) != 0 {
		t.Fatalf("整组撤回后废纸篓应清空: %v err=%v", entries, err)
	}
	if groups := model.GroupItems(store.Items()); len(groups) != 1 || len(groups[0].Members) != 2 {
		t.Fatalf("整组撤回后组卡结构不对: %+v", groups)
	}
}

// TestDeleteItemGroupPartialFailureKeepsBatchUndoable 验证整组删除中个别成员失败时：
// 如实报错、失败成员留在库里、已删成员仍打包成一次可撤回批次（不吞错也不丢整批）。
func TestDeleteItemGroupPartialFailureKeepsBatchUndoable(t *testing.T) {
	store := newTestLibraryStore(t)
	images := syncXTweetImages(t, store, "4600", 3)
	coverID := images["4600#0"].ID

	trashSvc, ok := store.trash.(*tempTrashService)
	if !ok {
		t.Fatalf("测试库未注入临时废纸篓实现: %T", store.trash)
	}
	// 只让第一次移动失败：封面那张图留在库里，其余两张正常删除
	trashSvc.failMoveCount = 1

	if outcome := store.DeleteItemGroup(coverID); outcome != DeletePerformed {
		t.Fatalf("部分失败时整组删除仍应返回已执行: %v（%s）", outcome, banner(t, store))
	}
	visible := store.Items()
	if len(visible) != 1 || visible[0].ID != images["4600#0"].ID {
		t.Fatalf("失败成员应留在库内、其余已删: %+v", visible)
	}
	if !strings.Contains(banner(t, store), "未删除") || !strings.Contains(banner(t, store), "可撤回") {
		t.Fatalf("部分失败应如实汇总并保留撤回: %q", banner(t, store))
	}
	if !store.HasUndoableDelete() {
		t.Fatal("已删成员应仍可撤回")
	}

	if restored := store.UndoLastDelete(); restored == nil {
		t.Fatalf("部分失败的整组撤回应恢复已删成员: %s", banner(t, store))
	}
	if visible := store.Items(); len(visible) != 3 {
		t.Fatalf("撤回应把已删的两张图恢复回来: %d", len(visible))
	}
	if store.HasUndoableDelete() {
		t.Fatal("撤回后不应再有可撤回批次")
	}
}

// --- 017 M1-A2：200 步随机操作属性测试（组索引缓存与暴力 GroupItems 逐帧对拍） ---

func assertGroupIndexMatchesBruteForce(t *testing.T, store *LibraryStore, step int, probeIDs []string) {
	t.Helper()
	wantGroups := model.GroupItems(store.Items())
	gotGroups := store.ReadGroupsView()
	if len(gotGroups) != len(wantGroups) {
		t.Fatalf("步骤 %d：组数不一致 got=%d want=%d", step, len(gotGroups), len(wantGroups))
	}
	for gi := range wantGroups {
		got, want := gotGroups[gi], wantGroups[gi]
		if got.Key != want.Key || got.Cover.ID != want.Cover.ID || got.HasVideo != want.HasVideo || got.HasOCR != want.HasOCR {
			t.Fatalf("步骤 %d 第 %d 组元数据不一致 got=%+v want key=%s cover=%s", step, gi, got, want.Key, want.Cover.ID)
		}
		if !reflect.DeepEqual(got.Members, want.Members) {
			t.Fatalf("步骤 %d 第 %d 组（key=%s）成员不一致：\ngot=%+v\nwant=%+v", step, gi, want.Key, got.Members, want.Members)
		}
	}
	// 每个现存条目 + 探针 ID：GroupForItem / GroupMemberIDs 与暴力结果严格一致。
	bruteByID := map[string]model.ItemGroup{}
	for _, g := range wantGroups {
		for _, m := range g.Members {
			bruteByID[m.ID] = g
		}
	}
	probe := append([]string{}, probeIDs...)
	for _, item := range store.Items() {
		probe = append(probe, item.ID)
	}
	for _, id := range probe {
		want, wantOK := bruteByID[id]
		got, gotOK := store.GroupForItem(id)
		if gotOK != wantOK {
			t.Fatalf("步骤 %d：GroupForItem(%q) 存在性 got=%v want=%v", step, id, gotOK, wantOK)
		}
		gotIDs := store.GroupMemberIDs(id)
		if !wantOK {
			if len(gotIDs) != 0 {
				t.Fatalf("步骤 %d：不存在条目 %q 的 GroupMemberIDs 应为空，实际 %v", step, id, gotIDs)
			}
			continue
		}
		if got.Key != want.Key {
			t.Fatalf("步骤 %d：条目 %q 组键 got=%q want=%q", step, id, got.Key, want.Key)
		}
		wantIDs := make([]string, 0, len(want.Members))
		for _, m := range want.Members {
			wantIDs = append(wantIDs, m.ID)
		}
		if !reflect.DeepEqual(gotIDs, wantIDs) {
			t.Fatalf("步骤 %d：条目 %q 成员 got=%v want=%v", step, id, gotIDs, wantIDs)
		}
	}
}

func TestGroupIndexRandomOpsProperty200Steps(t *testing.T) {
	store := newTestLibraryStore(t)
	syncXTweetImages(t, store, "5001", 3)
	syncXTweetImages(t, store, "5002", 2)
	if link := store.IngestTextOrURL("https://example.com/articles/1", false); link == nil {
		t.Fatal("种子链接入库失败")
	}
	if note := store.IngestTextOrURL("种子笔记正文", false); note == nil {
		t.Fatal("种子笔记入库失败")
	}

	rng := rand.New(rand.NewSource(42))
	urls := []string{"", "https://x.com/demo/status/5001", "https://x.com/demo/status/5002/photo/1", "https://example.com/x", "https://twitter.com/a/status/5003"}
	tags := []string{"甲", "乙", "丙", "标签-x"}
	var retiredIDs []string

	assertGroupIndexMatchesBruteForce(t, store, -1, retiredIDs)
	for step := 0; step < 200; step++ {
		items := store.Items()
		if len(items) == 0 {
			store.IngestTextOrURL("https://example.com/refill", false)
			assertGroupIndexMatchesBruteForce(t, store, step, retiredIDs)
			continue
		}
		target := items[rng.Intn(len(items))]
		switch rng.Intn(12) {
		case 0:
			store.UpdateTitle(target.ID, fmt.Sprintf("随机标题-%d", step))
		case 1:
			store.UpdateNote(target.ID, fmt.Sprintf("随机备注-%d", step))
		case 2:
			store.UpdateSourceURL(target.ID, urls[rng.Intn(len(urls))])
		case 3:
			store.AddTag(target.ID, tags[rng.Intn(len(tags))])
		case 4:
			store.RemoveTag(target.ID, tags[rng.Intn(len(tags))])
		case 5:
			store.AddTagToGroup(target.ID, tags[rng.Intn(len(tags))])
		case 6:
			store.RemoveTagFromGroup(target.ID, tags[rng.Intn(len(tags))])
		case 7:
			store.UpdateGroupNote(target.ID, fmt.Sprintf("整组备注-%d", step))
		case 8:
			if err := store.SetItemOCR(target.ID, model.OCRStatus{Kind: model.OCRStatusReady, Text: fmt.Sprintf("随机OCR-%d", step)}); err != nil {
				t.Fatalf("步骤 %d 写 OCR 失败: %v", step, err)
			}
		case 9:
			// 删除/整组删除；命中库内原文件需二次确认则顺势确认。
			if rng.Intn(2) == 0 {
				outcome := store.DeleteItem(target.ID)
				if outcome == DeleteNeedsInPlaceConfirm {
					outcome = store.ConfirmPendingInPlaceDelete()
				}
				if outcome == DeletePerformed {
					retiredIDs = append(retiredIDs, target.ID)
				}
			} else {
				members := store.GroupMemberIDs(target.ID)
				outcome := store.DeleteItemGroup(target.ID)
				if outcome == DeleteNeedsInPlaceConfirm {
					outcome = store.ConfirmPendingInPlaceDelete()
				}
				if outcome == DeletePerformed {
					retiredIDs = append(retiredIDs, members...)
				}
			}
		case 10:
			if store.HasUndoableDelete() {
				store.UndoLastDelete()
			}
		default:
			// 新增条目：普通链接 / 并入 X 组的新链接 / 纯文本。
			switch rng.Intn(3) {
			case 0:
				store.IngestTextOrURL(fmt.Sprintf("https://example.com/rand-%d", step), false)
			case 1:
				store.IngestTextOrURL("https://x.com/demo/status/5001/photo/2", false)
			default:
				store.IngestTextOrURL(fmt.Sprintf("随机文本-%d", step), false)
			}
		}
		assertGroupIndexMatchesBruteForce(t, store, step, retiredIDs)
	}
}

// BenchmarkGroupMemberIDs 测 O(1) 组查询：N=3,000 / 10,000 规模下按成员查组耗时。
func BenchmarkGroupMemberIDs(b *testing.B) {
	for _, n := range []int{3000, 10000} {
		store := NewLibraryStore()
		items := make([]model.AssetItem, n)
		now := time.Unix(1700000000, 0)
		for i := 0; i < n; i++ {
			items[i] = model.AssetItem{
				ID:         fmt.Sprintf("bench-%06d", i),
				Kind:       model.AssetKindImage,
				MediaIndex: i % 4,
				SourceURL:  fmt.Sprintf("https://x.com/demo/status/%d", 900000+i/4),
				CreatedAt:  now.Add(time.Duration(i) * time.Second),
				UpdatedAt:  now,
			}
		}
		store.baseItems = items
		target := items[5].ID // 位于 4 成员 X 组中
		_ = store.GroupMemberIDs(target)
		b.Run(fmt.Sprintf("N%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				ids := store.GroupMemberIDs(target)
				if len(ids) != 4 {
					b.Fatalf("成员数异常: %v", ids)
				}
			}
		})
	}
}

// BenchmarkAddTagToItems_100 测万级库上批量打标 100 项的组展开+索引查找开销。
// 预置目标标签使每次迭代只走展开/查找/已存在跳过（落库单测另行覆盖），避免 DB 写延迟掩盖组查询收益。
func BenchmarkAddTagToItems_100(b *testing.B) {
	const total = 10000
	const batch = 100
	hubDir := filepath.Join(b.TempDir(), "hub-bench-addtag")
	store := NewLibraryStore()
	defer store.Close()
	if err := store.OpenHub(hubDir); err != nil {
		b.Fatalf("OpenHub: %v", err)
	}
	inbox, ok := store.InboxMount()
	if !ok {
		b.Fatal("缺少内置收件箱挂载")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	nowMs := time.Now().UnixMilli()
	for start := 0; start < total; start += 500 {
		end := min(start+500, total)
		stmts := make([]sqlite.Statement, 0, (end-start)*2)
		for i := start; i < end; i++ {
			uid := identity.NewULID(time.UnixMilli(nowMs + int64(i)))
			rel := fmt.Sprintf("bench_%05d.txt", i)
			title := fmt.Sprintf("基准条目_%05d", i)
			stmts = append(stmts,
				sqlite.Statement{
					SQL: `INSERT INTO items (kind, storage, rel_path, name, ext, size, created_at, updated_at, missing, ocr_status, thumb_status, uid, mount_id, space, asset_tier, tier_locked)
VALUES (?, 'in_place', ?, ?, ?, 1024, ?, ?, 0, 'not_applicable', 'not_applicable', ?, ?, 'mount', 'asset', 0)`,
					Args: []any{string(model.AssetKindText), rel, title, ".txt", nowMs + int64(i), nowMs + int64(i), uid, inbox.ID},
				},
				sqlite.Statement{
					SQL:  `INSERT INTO items_fts(rowid, body) VALUES ((SELECT MAX(id) FROM items), ?)`,
					Args: []any{schema.BuildItemFTSBody(model.AssetItem{Title: title}, "")},
				},
			)
		}
		if _, err := store.db.Transaction(ctx, stmts); err != nil {
			b.Fatalf("灌入 %d..%d 失败: %v", start, end, err)
		}
	}
	if err := store.reloadItemsFromDB(); err != nil {
		b.Fatalf("重载条目失败: %v", err)
	}
	store.RefreshMountOnlineStates()
	ids := make([]string, 0, batch)
	for i := 0; i < batch; i++ {
		store.baseItems[i].Tags = []string{"基准标签"}
		ids = append(ids, store.baseItems[i].ID)
	}
	if _, err := store.AddTagToItems(ids, "基准标签"); err != nil {
		b.Fatalf("基准预热打标失败: %v", err)
	}
	b.Run("N10000_Batch100", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := store.AddTagToItems(ids, "基准标签"); err != nil {
				b.Fatalf("批量打标失败: %v", err)
			}
		}
	})
}
