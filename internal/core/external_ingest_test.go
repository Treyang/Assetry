package core

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// externalRowValues 读取一条条目的 external_* 三列，用于断言契约要求的落库位置。
func externalRowValues(t *testing.T, store *LibraryStore, itemID string) (source, externalID, meta string, ok bool) {
	t.Helper()
	dbID := itemDBID(model.AssetItem{ID: itemID})
	if dbID <= 0 {
		t.Fatalf("条目 ID 无法解析: %s", itemID)
	}
	rows, err := store.db.Query(context.Background(),
		`SELECT COALESCE(external_source,''), COALESCE(external_id,''), COALESCE(external_meta,'') FROM items WHERE id = ?`, dbID)
	if err != nil {
		t.Fatalf("读取 external 列失败: %v", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) < 3 {
		return "", "", "", false
	}
	row := rows.Values[0]
	source, _ = row[0].(string)
	externalID, _ = row[1].(string)
	meta, _ = row[2].(string)
	return source, externalID, meta, true
}

func countAllRows(t *testing.T, store *LibraryStore) int {
	t.Helper()
	rows, err := store.db.Query(context.Background(), `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`)
	if err != nil {
		t.Fatalf("统计条目失败: %v", err)
	}
	if len(rows.Values) == 0 {
		return 0
	}
	count, _ := rows.Values[0][0].(int64)
	return int(count)
}

// smallPNG 返回带 PNG 文件头的测试图片字节（入库按文件头嗅探，逐字节一致性校验仍成立）。
func smallPNG(t *testing.T) []byte {
	t.Helper()
	return append([]byte(nil), s4PNGBytes()...)
}

func TestBrowserClipWithoutMountEditDeleteUndo(t *testing.T) {
	store := m5OpenHubStore(t)
	for _, kind := range []string{"link", "note"} {
		t.Run(kind, func(t *testing.T) {
			item, err := store.IngestExternalClip(model.ExternalClipInput{
				Kind: kind, URL: "https://example.org/pin/42", SourceURL: "https://example.org/",
				Title: "网页作品", Body: "选中的正文",
			})
			if err != nil {
				t.Fatal(err)
			}
			if item.MountID != 0 || item.MountUID != "" || item.RelativePath != "" || item.Space != model.ItemSpaceMount {
				t.Fatal("用例必须为无文件、无挂载的普通网页条目")
			}
			store.UpdateTitle(item.ID, "修订标题")
			store.UpdateNote(item.ID, "补充说明")
			if store.DeleteItem(item.ID) != DeletePerformed {
				t.Fatalf("删除失败：%s", banner(t, store))
			}
			if _, ok := store.ItemByID(item.ID); ok {
				t.Fatal("删除后条目仍可见")
			}
			restored := store.UndoLastDelete()
			if restored == nil || restored.ID != item.ID || restored.Title != "修订标题" || restored.Note != "补充说明" {
				t.Fatalf("撤销未能恢复编辑后的条目：%+v", restored)
			}
		})
	}
}

// TestExternalClipLinkAndNote 验证链接 / 笔记片段真实入库：字段落位、external 列、FTS 可搜。
func TestExternalClipLinkAndNote(t *testing.T) {
	store := newTestLibraryStore(t)

	link, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind:      "link",
		URL:       "https://example.com/article?id=42",
		Title:     "离线优先的本地资产库",
		Note:      "灵感：单文件夹自包含",
		SourceURL: "https://example.com/page",
	})
	if err != nil {
		t.Fatalf("链接收容失败: %v", err)
	}
	if link.Kind != model.AssetKindLink {
		t.Fatalf("链接条目类型错误: %s", link.Kind)
	}
	if link.Title != "离线优先的本地资产库" {
		t.Fatalf("链接标题未按 title 落库: %q", link.Title)
	}
	if link.SourceURL != "https://example.com/page" {
		t.Fatalf("url 列应为来源网页: %q", link.SourceURL)
	}
	source, externalID, meta, ok := externalRowValues(t, store, link.ID)
	if !ok || source != model.ExternalSourceBrowserClip || externalID != "" {
		t.Fatalf("链接条目 external 列不符: source=%q id=%q", source, externalID)
	}
	if !strings.Contains(meta, `"url":"https://example.com/article?id=42"`) {
		t.Fatalf("图片/链接地址应进 external_meta: %s", meta)
	}
	q := newTestQuery()
	q.text = "自包含"
	if hits := q.items(store); len(hits) != 1 || hits[0].ID != link.ID {
		t.Fatalf("链接备注未进入 FTS 检索: %+v", hits)
	}

	note, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind:      "note",
		Title:     "摘录 · 桥接设计",
		Body:      "浏览器扩展只做采集与转发，去重交给桌面端统一判断。",
		Note:      "待补：扩展侧限流提示",
		URL:       "https://example.com/bridge",
		SourceURL: "https://example.com/bridge",
	})
	if err != nil {
		t.Fatalf("笔记片段收容失败: %v", err)
	}
	if note.Kind != model.AssetKindNote {
		t.Fatalf("笔记条目类型错误: %s", note.Kind)
	}
	if note.Note != "待补：扩展侧限流提示" {
		t.Fatalf("note 列未按 note 落库: %q", note.Note)
	}
	body := readBodyColumn(t, store, note.ID)
	if body != "浏览器扩展只做采集与转发，去重交给桌面端统一判断。" {
		t.Fatalf("note 条目 body 列不符: %q", body)
	}
	q.text = "去重"
	if hits := q.items(store); len(hits) != 1 || hits[0].ID != note.ID {
		t.Fatalf("笔记正文未进入 FTS 检索: %+v", hits)
	}
}

// readBodyColumn 直接读 items.body，确认「正文进 body」。
func readBodyColumn(t *testing.T, store *LibraryStore, itemID string) string {
	t.Helper()
	rows, err := store.db.Query(context.Background(), `SELECT COALESCE(body,'') FROM items WHERE id = ?`, itemDBID(model.AssetItem{ID: itemID}))
	if err != nil {
		t.Fatalf("读取 body 列失败: %v", err)
	}
	if len(rows.Values) == 0 || len(rows.Values[0]) == 0 {
		return ""
	}
	body, _ := rows.Values[0][0].(string)
	return body
}

// TestExternalClipImageRealBytes 验证图片按字节独占落位到 files/、走既有 OCR/缩略图队列。
func TestExternalClipImageRealBytes(t *testing.T) {
	store := newTestLibraryStore(t)
	bytes := smallPNG(t)
	item, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://example.com/pic.png",
		SourceURL:  "https://example.com/gallery",
		Title:      "网页图片",
		FileName:   "../../etc/截图 1.png",
		ImageBytes: bytes,
	})
	if err != nil {
		t.Fatalf("图片收容失败: %v", err)
	}
	if item.Kind != model.AssetKindImage {
		t.Fatalf("图片条目类型错误: %s", item.Kind)
	}
	if item.Storage != "managed" || item.RelativePath == "" {
		t.Fatalf("图片应为 managed 落库: storage=%q rel=%q", item.Storage, item.RelativePath)
	}
	onDisk, err := os.ReadFile(item.LocalFilePath)
	if err != nil {
		t.Fatalf("读取入库图片失败: %v", err)
	}
	if len(onDisk) != len(bytes) || sha256.Sum256(onDisk) != sha256.Sum256(bytes) {
		t.Fatalf("入库图片与提交字节不一致: disk=%d bytes=%d", len(onDisk), len(bytes))
	}
	if base := filepath.Base(item.LocalFilePath); strings.ContainsAny(base, "/\\") || !strings.HasSuffix(base, ".png") {
		t.Fatalf("图片文件名未消毒成单层安全名: %q", base)
	}
	if item.OCR.Kind != model.OCRStatusPending || item.ThumbStatus != model.OCRStatusPending {
		t.Fatalf("新入库图片应排队 OCR 与缩略图: ocr=%s thumb=%s", item.OCR.Kind, item.ThumbStatus)
	}
	if item.SourceURL != "https://example.com/gallery" {
		t.Fatalf("url 列应为来源网页: %q", item.SourceURL)
	}
	_, externalID, meta, ok := externalRowValues(t, store, item.ID)
	if !ok || externalID != "" {
		t.Fatalf("browser_clip 图片不应有 external_id: %q", externalID)
	}
	if !strings.Contains(meta, `"url":"https://example.com/pic.png"`) || !strings.Contains(meta, `"filename":"`) {
		t.Fatalf("图片地址与落位文件名应进 external_meta: %s", meta)
	}

	// 既有队列能领取到这张图（不只是内存字段好看）
	job, found, err := store.NextOCRJob()
	if err != nil {
		t.Fatalf("领取 OCR 任务失败: %v", err)
	}
	if !found || job.ItemID != item.ID {
		t.Fatalf("新图片未进入 OCR 队列: found=%v job=%+v", found, job)
	}
	if err := store.CompleteOCR(job, ocrhelper.OCRHelperResult{Status: "ready", Text: "图片里的文字"}, nil); err != nil {
		t.Fatalf("回写 OCR 失败: %v", err)
	}
	if hits := store.FilterItems(model.ItemQuery{Text: "图片里"}); len(hits) != 1 || hits[0].ID != item.ID {
		t.Fatalf("OCR 结果未进入 FTS 检索: %+v", hits)
	}
}

// TestExternalClipJSONImageWithoutBytes 验证只给图片地址时明确 422 语义且不建空卡。
func TestExternalClipJSONImageWithoutBytes(t *testing.T) {
	store := newTestLibraryStore(t)
	before := countAllRows(t, store)
	_, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind: "image",
		URL:  "https://example.com/pic.png",
	})
	var externalErr *model.ExternalError
	if !asExternalError(err, &externalErr) {
		t.Fatalf("应返回 ExternalError: %v", err)
	}
	if externalErr.Kind != model.ExternalErrorImageBytesRequired {
		t.Fatalf("错误类型应为 image_bytes_required: %v", externalErr.Kind)
	}
	if after := countAllRows(t, store); after != before {
		t.Fatalf("无字节图片绝不能建空卡: before=%d after=%d", before, after)
	}
}

// asExternalError 是 errors.As 的替身，避免测试再引入 errors 包名冲突。
func asExternalError(err error, target **model.ExternalError) bool {
	for err != nil {
		if typed, ok := err.(*model.ExternalError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// TestExternalLibraryStatusMapping 验证四种库状态映射与「不含绝对路径」的展示名。
func TestExternalLibraryStatusMapping(t *testing.T) {
	empty := NewLibraryStore()
	if status, name := empty.BridgeStatus(); status != model.BridgeLibraryUnmounted || name != "" {
		t.Fatalf("未挂载库状态错误: %s %q", status, name)
	}
	if _, err := empty.IngestExternalClip(model.ExternalClipInput{Kind: "link", URL: "https://example.com"}); err == nil {
		t.Fatal("未挂载库必须拒绝写入")
	} else if extErr := asExternalErrorKind(err); extErr != model.ExternalErrorUnmounted {
		t.Fatalf("未挂载库错误类型错误: %v", extErr)
	}
	if _, err := empty.ExistingXBookmarkTweetIDs([]string{"1"}); err == nil {
		t.Fatal("未挂载库必须拒绝查询")
	}

	store := newTestLibraryStore(t)
	if status, name := store.BridgeStatus(); status != model.BridgeLibraryReady || name == "" {
		t.Fatalf("可用库状态错误: %s %q", status, name)
	}
	if strings.Contains(store.LibraryDisplayName(), string(filepath.Separator)) {
		t.Fatalf("库展示名不应包含路径: %q", store.LibraryDisplayName())
	}

	store.IsLibraryDisconnected = true
	if status, _ := store.BridgeStatus(); status != model.BridgeLibraryDisconnected {
		t.Fatalf("失联库状态错误: %s", status)
	}
	if _, err := store.IngestExternalClip(model.ExternalClipInput{Kind: "link", URL: "https://example.com"}); asExternalErrorKind(err) != model.ExternalErrorDisconnected {
		t.Fatalf("失联库写入错误类型错误: %v", err)
	}
	store.IsLibraryDisconnected = false

	store.IsLibraryReadOnly = true
	if status, _ := store.BridgeStatus(); status != model.BridgeLibraryReadOnly {
		t.Fatalf("只读库状态错误: %s", status)
	}
	if _, err := store.IngestExternalClip(model.ExternalClipInput{Kind: "link", URL: "https://example.com"}); asExternalErrorKind(err) != model.ExternalErrorReadOnly {
		t.Fatalf("只读库写入错误类型错误: %v", err)
	}
	// 只读库的 check 查询照常回答
	if ids, err := store.ExistingXBookmarkTweetIDs([]string{"1234567890"}); err != nil || len(ids) != 0 {
		t.Fatalf("只读库应能照常回答 check: ids=%v err=%v", ids, err)
	}
}

// asExternalErrorKind 取出 ExternalError 的业务原因。
func asExternalErrorKind(err error) model.ExternalErrorKind {
	var externalErr *model.ExternalError
	if asExternalError(err, &externalErr) {
		return externalErr.Kind
	}
	return model.ExternalErrorInvalidInput
}

// externalCheckFixture 组装「纯文字 / 视频 / 多图」三种推文各一条的同步批次。
func externalCheckFixture(t *testing.T) (store *LibraryStore, noteID, linkID string, imageIDs []string) {
	t.Helper()
	store = newTestLibraryStore(t)
	png := smallPNG(t)
	total := 2
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source:     model.ExternalSourceXBookmark,
		FolderName: "设计灵感",
		Tags:       []string{"x-bookmark"},
		Items: []model.ExternalSyncItem{
			{
				ExternalID: "111", TweetID: "111", Kind: "note", Name: "X-foo-111",
				Text: "纯文字推文正文", Note: "作者 (@foo)\n\n纯文字推文正文", URL: "https://x.com/foo/status/111",
				AuthorHandle: "foo", AuthorName: "Foo", MediaIndex: nil,
			},
			{
				ExternalID: "222#0", TweetID: "222", Kind: "link", Name: "X-foo-222",
				Note: "视频推文备注", URL: "https://x.com/foo/status/222", MediaType: "video",
				PosterURL: "https://pbs.twimg.com/poster.jpg", VideoURL: "https://video.twimg.com/a.mp4",
				MediaItems: []model.ExternalMediaItem{{Type: "video", PosterURL: "https://pbs.twimg.com/poster.jpg", VideoURL: "https://video.twimg.com/a.mp4"}},
			},
			{
				ExternalID: "333#0", TweetID: "333", Kind: "image", Name: "X-bar-333-1.png",
				Note: "多图推文备注", URL: "https://x.com/bar/status/333",
				MediaIndex: intPtr(0), MediaTotal: total,
				Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/1.png", FileName: "X-bar-333-1.png", AltText: "第一张图", Bytes: png},
			},
			{
				ExternalID: "333#1", TweetID: "333", Kind: "image", Name: "X-bar-333-2.png",
				Note: "多图推文备注", URL: "https://x.com/bar/status/333",
				MediaIndex: intPtr(1), MediaTotal: total,
				Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/2.png", FileName: "X-bar-333-2.png", AltText: "第二张图", Bytes: png},
			},
		},
	})
	if err != nil {
		t.Fatalf("同步夹具失败: %v", err)
	}
	if report.Inserted != 4 || report.Failed != 0 {
		t.Fatalf("夹具同步结果不符: %+v", report)
	}
	for _, item := range store.Items() {
		switch {
		case item.Title == "X-foo-111":
			noteID = item.ID
		case item.Title == "X-foo-222":
			linkID = item.ID
		case strings.HasPrefix(item.Title, "X-bar-333"):
			imageIDs = append(imageIDs, item.ID)
		}
	}
	if noteID == "" || linkID == "" || len(imageIDs) != 2 {
		t.Fatalf("夹具条目缺失: note=%q link=%q images=%v", noteID, linkID, imageIDs)
	}
	return store, noteID, linkID, imageIDs
}

func intPtr(v int) *int { return &v }

// TestExistingXBookmarkTweetIDsCriteria 验证 check 的三种推文口径：
// 软删除的行算已存在（审查 B4），真正缺图（行不存在）时不算已存在。
func TestExistingXBookmarkTweetIDsCriteria(t *testing.T) {
	store, noteID, linkID, imageIDs := externalCheckFixture(t)
	ids, err := store.ExistingXBookmarkTweetIDs([]string{"111", "222", "333", "444"})
	if err != nil {
		t.Fatalf("check 查询失败: %v", err)
	}
	if strings.Join(ids, ",") != "111,222,333" {
		t.Fatalf("已存在口径不符: %v", ids)
	}

	// 软删除一张图：行还在，仍算已存在（删过的书签卡不再同步回来）
	if outcome := store.DeleteItem(imageIDs[0]); outcome != DeletePerformed {
		t.Fatalf("删除图片失败: %v", outcome)
	}
	ids, err = store.ExistingXBookmarkTweetIDs([]string{"111", "222", "333"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "111,222,333" {
		t.Fatalf("软删除的图仍应算已存在: %v", ids)
	}

	// 纯文字推文被软删除后也算已存在
	if outcome := store.DeleteItem(noteID); outcome != DeletePerformed {
		t.Fatalf("删除笔记失败: %v", outcome)
	}
	if ids, err = store.ExistingXBookmarkTweetIDs([]string{"111", "222", "333"}); err != nil || strings.Join(ids, ",") != "111,222,333" {
		t.Fatalf("软删除后仍应算已存在: ids=%v err=%v", ids, err)
	}

	// 真正缺一张图（行被硬删除）时不算已存在，让扩展下次重发补齐
	if _, err := store.db.Execute(context.Background(), `DELETE FROM item_tags WHERE item_id = ?`, itemDBID(model.AssetItem{ID: imageIDs[0]})); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Execute(context.Background(), `DELETE FROM items WHERE id = ?`, itemDBID(model.AssetItem{ID: imageIDs[0]})); err != nil {
		t.Fatal(err)
	}
	if ids, err = store.ExistingXBookmarkTweetIDs([]string{"333"}); err != nil || len(ids) != 0 {
		t.Fatalf("缺图时不应算已存在: ids=%v err=%v", ids, err)
	}

	// 视频推文靠 #0 且 kind=link 判定：把 kind 改成 note 后不再算存在
	if _, err := store.db.Execute(context.Background(), `UPDATE items SET kind = 'note' WHERE id = ?`, itemDBID(model.AssetItem{ID: linkID})); err != nil {
		t.Fatal(err)
	}
	if ids, err = store.ExistingXBookmarkTweetIDs([]string{"222"}); err != nil || len(ids) != 0 {
		t.Fatalf("link 口径未生效: ids=%v err=%v", ids, err)
	}
}

// TestSyncXBookmarksIdempotentAndTagTopUp 验证：
// 原样重发 skipped 且无重复 → 带新文件夹标签重发 updated 且用户改过的备注不变 → 无字节图片计 failed。
func TestSyncXBookmarksIdempotentAndTagTopUp(t *testing.T) {
	store := newTestLibraryStore(t)
	png := smallPNG(t)
	item := model.ExternalSyncItem{
		ExternalID: "9001#0", TweetID: "9001", Kind: "image", Name: "X-demo-9001-1.png",
		Note: "作者 (@demo)\n\n原推正文", URL: "https://x.com/demo/status/9001",
		AuthorHandle: "demo", AuthorName: "Demo", CreatedAt: "2026-11-01T10:00:00Z", CreatedAtMs: 1761981600000,
		MediaIndex: intPtr(0), MediaTotal: 1,
		Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/a.png", FileName: "X-demo-9001-1.png", AltText: "示意图", Bytes: png},
	}
	batch := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, FolderName: "读书", Tags: []string{"x-bookmark"}, Items: []model.ExternalSyncItem{item}}
	first, err := store.SyncExternalXBookmarks(batch)
	if err != nil || first.Inserted != 1 {
		t.Fatalf("首次同步应新增 1: %+v err=%v", first, err)
	}
	if got := countAllRows(t, store); got != 1 {
		t.Fatalf("首次同步后条目数应为 1，实际 %d", got)
	}

	second, err := store.SyncExternalXBookmarks(batch)
	if err != nil {
		t.Fatal(err)
	}
	if second.Inserted != 0 || second.Skipped != 1 || second.Updated != 0 || second.Failed != 0 {
		t.Fatalf("原样重发应为 skipped: %+v", second)
	}
	if got := countAllRows(t, store); got != 1 {
		t.Fatalf("重发不得产生重复条目，实际 %d", got)
	}

	// 用户改过备注后，补标签的 updated 绝不能覆盖备注
	var saved model.AssetItem
	for _, candidate := range store.Items() {
		if strings.HasPrefix(candidate.Title, "X-demo-9001") {
			saved = candidate
		}
	}
	if saved.ID == "" {
		t.Fatal("未找到同步生成的图片条目")
	}
	store.UpdateNote(saved.ID, "用户自己写的备注，谁都别动")
	store.UpdateTitle(saved.ID, "用户改过的名字")

	// 扩展每次同步都会按当前文件夹重新算条目标签，所以「带新文件夹标签重发」= 条目标签新增 x/研究
	withFolderItem := item
	withFolderItem.Tags = []string{"x-bookmark", "x/研究"}
	withFolder := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, FolderName: "研究", Tags: []string{"x-bookmark"}, Items: []model.ExternalSyncItem{withFolderItem}}
	third, err := store.SyncExternalXBookmarks(withFolder)
	if err != nil {
		t.Fatal(err)
	}
	if third.Updated != 1 || third.Inserted != 0 || third.Skipped != 0 {
		t.Fatalf("带新文件夹标签重发应为 updated: %+v", third)
	}
	var updated model.AssetItem
	for _, candidate := range store.Items() {
		if candidate.ID == saved.ID {
			updated = candidate
		}
	}
	if updated.Note != "用户自己写的备注，谁都别动" {
		t.Fatalf("补标签覆盖了用户备注: %q", updated.Note)
	}
	if updated.Title != "用户改过的名字" {
		t.Fatalf("补标签覆盖了用户改过的名称: %q", updated.Title)
	}
	tags := strings.Join(updated.Tags, ",")
	if !strings.Contains(tags, "x-bookmark") || !strings.Contains(tags, "x/研究") {
		t.Fatalf("新文件夹标签未补齐: %v", updated.Tags)
	}
	// FTS 里能搜到补齐后的标签
	if hits := store.FilterItems(model.ItemQuery{Text: "x/研究"}); len(hits) != 1 || hits[0].ID != saved.ID {
		t.Fatalf("补齐的标签未进入 FTS: %+v", hits)
	}
	// external_meta 记录了作者、推文、媒体口径与原图信息
	_, _, meta, _ := externalRowValues(t, store, saved.ID)
	for _, want := range []string{`"author_handle":"demo"`, `"tweet_id":"9001"`, `"media_total":1`, `"media_index":0`, `"alt_text":"示意图"`, `"image_url":"https://pbs.twimg.com/media/a.png"`} {
		if !strings.Contains(meta, want) {
			t.Fatalf("external_meta 缺字段 %s: %s", want, meta)
		}
	}

	// 无字节图片：计 failed 并写 errors，不建空卡
	noBytes := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, Items: []model.ExternalSyncItem{
		{
			ExternalID: "9002#0", TweetID: "9002", Kind: "image", Name: "X-demo-9002-1.png",
			URL: "https://x.com/demo/status/9002", MediaIndex: intPtr(0), MediaTotal: 1,
			Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/b.png", FileName: "X-demo-9002-1.png"},
		},
	}}
	fourth, err := store.SyncExternalXBookmarks(noBytes)
	if err != nil {
		t.Fatal(err)
	}
	if fourth.Failed != 1 || fourth.Inserted != 0 || len(fourth.Errors) != 1 || fourth.Errors[0].ExternalID != "9002#0" {
		t.Fatalf("无字节图片应计 failed: %+v", fourth)
	}
	if !strings.Contains(fourth.Errors[0].Message, "图片字节") {
		t.Fatalf("失败原因未说明缺图片字节: %q", fourth.Errors[0].Message)
	}
	if got := countAllRows(t, store); got != 1 {
		t.Fatalf("无字节图片不得建卡，条目数 %d", got)
	}
}

// TestSyncXBookmarksNoteAndTags 验证纯文字推文落位、标签归一化与批次标签回退、external_meta 体积上限。
func TestSyncXBookmarksNoteAndTags(t *testing.T) {
	store := newTestLibraryStore(t)
	longTag := strings.Repeat("长", 80)
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Tags:   []string{"  #x-bookmark ", "x-bookmark", "  ", longTag, "二", "三", "四", "五", "六", "七", "八", "九", "十", "十一"},
		Items: []model.ExternalSyncItem{{
			ExternalID: "777", TweetID: "777", Kind: "note", Name: "X-quote-777",
			Note: "原作者 (@orig)\n\n引用链里的正文\n\n--- 引用 @quoted ---\n被引用的内容",
			Text: "原作者 (@orig)\n\n引用链里的正文", URL: "https://x.com/orig/status/777",
			AuthorHandle: "orig", AuthorName: "Orig",
			QuotedTweet: &model.ExternalQuotedTweet{URL: "https://x.com/quoted/status/1", AuthorHandle: "quoted", AuthorName: "Quoted"},
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("纯文字推文同步失败: %+v err=%v", report, err)
	}
	item := store.Items()[0]
	if item.Kind != model.AssetKindNote {
		t.Fatalf("纯文字推文类型应为 note: %s", item.Kind)
	}
	if item.Note != "" {
		t.Fatalf("纯文字推文 note 列应留空，实际 %q", item.Note)
	}
	if body := readBodyColumn(t, store, item.ID); !strings.Contains(body, "引用链里的正文") || !strings.Contains(body, "被引用的内容") {
		t.Fatalf("纯文字推文 body 应含正文与引用: %q", body)
	}
	if item.SourceURL != "https://x.com/orig/status/777" {
		t.Fatalf("url 列应为推文链接: %q", item.SourceURL)
	}
	if len(item.Tags) != 10 {
		t.Fatalf("标签应被截到 10 个，实际 %d: %v", len(item.Tags), item.Tags)
	}
	if item.Tags[0] != "x-bookmark" {
		t.Fatalf("标签去空白/去重失败: %v", item.Tags)
	}
	for _, tag := range item.Tags {
		if len([]rune(tag)) > model.ExternalTagMaxRunes {
			t.Fatalf("单个标签超过 %d 字: %q", model.ExternalTagMaxRunes, tag)
		}
	}
	_, _, meta, _ := externalRowValues(t, store, item.ID)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(meta), &decoded); err != nil {
		t.Fatalf("external_meta 不是合法 JSON: %v", err)
	}
	quoted, ok := decoded["quoted_tweet"].(map[string]any)
	if !ok || quoted["url"] != "https://x.com/quoted/status/1" || quoted["author_handle"] != "quoted" {
		t.Fatalf("引用推文元信息不符: %v", decoded["quoted_tweet"])
	}

	// 超长 alt_text 必须在 16 KB 上限内被瘦身，而不是写出超限 JSON
	huge := strings.Repeat("图", 20000)
	report, err = store.SyncExternalXBookmarks(model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, Items: []model.ExternalSyncItem{{
		ExternalID: "888#0", TweetID: "888", Kind: "image", Name: "X-huge-888-1.png",
		URL: "https://x.com/huge/status/888", MediaIndex: intPtr(0), MediaTotal: 1,
		Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/huge.png", FileName: "X-huge-888-1.png", AltText: huge, Bytes: smallPNG(t)},
	}}})
	if err != nil {
		t.Fatalf("超长 alt_text 同步失败: %v", err)
	}
	if report.Inserted != 1 {
		t.Fatalf("超长 alt_text 应被瘦身后入库: %+v", report)
	}
	var hugeItemID string
	for _, candidate := range store.Items() {
		if strings.HasPrefix(candidate.Title, "X-huge-888") {
			hugeItemID = candidate.ID
		}
	}
	_, _, hugeMeta, _ := externalRowValues(t, store, hugeItemID)
	if len(hugeMeta) > model.ExternalMetaMaxBytes {
		t.Fatalf("external_meta 超过 %d 字节: %d", model.ExternalMetaMaxBytes, len(hugeMeta))
	}
}

// TestExternalIngestRejectsLocalPaths 验证客户端传本地路径时被拒绝，不会落到 url 列或文件系统。
func TestExternalIngestRejectsLocalPaths(t *testing.T) {
	store := newTestLibraryStore(t)
	for _, in := range []model.ExternalClipInput{
		{Kind: "link", URL: "/Users/tree/secret.txt"},
		{Kind: "link", URL: "file:///Users/tree/secret.txt"},
		{Kind: "note", Body: "正文", SourceURL: "/Users/tree/secret.txt"},
	} {
		if _, err := store.IngestExternalClip(in); err == nil {
			t.Fatalf("本地路径必须被拒绝: %+v", in)
		} else if kind := asExternalErrorKind(err); kind != model.ExternalErrorInvalidInput {
			t.Fatalf("本地路径错误类型应为参数错误: %v", err)
		}
	}
	if got := countAllRows(t, store); got != 0 {
		t.Fatalf("被拒绝的请求不得入库，实际 %d 条", got)
	}
}

// TestSyncXBookmarksRejectsUnknownSource 验证同步来源只认 x_bookmark。
func TestSyncXBookmarksRejectsUnknownSource(t *testing.T) {
	store := newTestLibraryStore(t)
	_, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{Source: "evil", Items: []model.ExternalSyncItem{{ExternalID: "1", Kind: "note", Note: "x"}}})
	if kind := asExternalErrorKind(err); kind != model.ExternalErrorInvalidInput {
		t.Fatalf("未知来源应返回参数错误: %v", err)
	}
}

// TestSyncAfterDeleteSkipsAndUndoWorks 验证审查 B4：
// 同步一条 → 删除 → 再同步，计 skipped、不建新行、check 仍返回该 id；随后撤回删除成功，
// 库里只有一张可见卡（不会出现「删了再同步冒出重复卡、撤回又撞唯一索引」）。
func TestSyncAfterDeleteSkipsAndUndoWorks(t *testing.T) {
	store := newTestLibraryStore(t)
	png := smallPNG(t)
	item := model.ExternalSyncItem{
		ExternalID: "5001#0", TweetID: "5001", Kind: "image", Name: "X-demo-5001-1.png",
		Note: "作者 (@demo)\n\n删了再同步的推文", URL: "https://x.com/demo/status/5001",
		AuthorHandle: "demo", AuthorName: "Demo",
		MediaIndex: intPtr(0), MediaTotal: 1,
		Image: &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/d.png", FileName: "X-demo-5001-1.png", Bytes: png},
	}
	batch := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, FolderName: "设计", Tags: []string{"x-bookmark"}, Items: []model.ExternalSyncItem{item}}
	first, err := store.SyncExternalXBookmarks(batch)
	if err != nil || first.Inserted != 1 {
		t.Fatalf("首次同步应新增 1: %+v err=%v", first, err)
	}
	if got := countAllRows(t, store); got != 1 {
		t.Fatalf("首次同步后应有 1 行，实际 %d", got)
	}
	var saved model.AssetItem
	for _, candidate := range store.Items() {
		if strings.HasPrefix(candidate.Title, "X-demo-5001") {
			saved = candidate
		}
	}
	if saved.ID == "" {
		t.Fatal("未找到同步生成的条目")
	}

	// 删除（managed 图片直接进废纸篓并软删除）
	if outcome := store.DeleteItem(saved.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	if visible := len(store.Items()); visible != 0 {
		t.Fatalf("删除后不应有可见卡片，实际 %d", visible)
	}

	// 再同步：软删除的行算已存在 → skipped，不建新行、不补标签
	second, err := store.SyncExternalXBookmarks(batch)
	if err != nil {
		t.Fatalf("删除后重新同步失败: %v", err)
	}
	if second.Inserted != 0 || second.Skipped != 1 || second.Updated != 0 || second.Failed != 0 {
		t.Fatalf("删除后重新同步应计 skipped: %+v", second)
	}
	rows, err := store.db.Query(context.Background(),
		`SELECT COUNT(*) FROM items WHERE external_source = 'x_bookmark' AND external_id = '5001#0'`)
	if err != nil {
		t.Fatal(err)
	}
	if total, _ := rows.Values[0][0].(int64); total != 1 {
		t.Fatalf("删除后重新同步不得新建行，实际 %d 行", total)
	}
	if visible := len(store.Items()); visible != 0 {
		t.Fatalf("重新同步不得把删掉的卡变回可见，实际 %d 张", visible)
	}

	// check 仍返回这个 id（扩展据此跳过，不会反复重发）
	if ids, err := store.ExistingXBookmarkTweetIDs([]string{"5001"}); err != nil || strings.Join(ids, ",") != "5001" {
		t.Fatalf("软删除的推文应算已存在: ids=%v err=%v", ids, err)
	}
	// 补图前去重也应算已存在，不再重复下载
	if ids, err := store.ExistingExternalIDs(model.ExternalSourceXBookmark, []string{"5001#0"}); err != nil || strings.Join(ids, ",") != "5001#0" {
		t.Fatalf("软删除的 external_id 应算已存在: ids=%v err=%v", ids, err)
	}

	// 撤回删除：必须成功（没有重复行撞唯一索引），库里只有一张可见卡
	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("撤回删除失败: %s", banner(t, store))
	}
	if restored.ID != saved.ID {
		t.Fatalf("撤回应恢复同一条目: want %s got %s", saved.ID, restored.ID)
	}
	visible := store.Items()
	if len(visible) != 1 || visible[0].ID != saved.ID {
		t.Fatalf("撤回后应只有一张可见卡: %+v", visible)
	}
}

// countingDeadlineCtx 前 allow 次 Err() 返回 nil，之后返回 DeadlineExceeded，
// 用来确定性地模拟「处理到第 N 条时整批截止时间到了」。只在同步循环的单个协程里调用。
type countingDeadlineCtx struct {
	context.Context
	allow int
}

func (c *countingDeadlineCtx) Err() error {
	if c.allow > 0 {
		c.allow--
		return nil
	}
	return context.DeadlineExceeded
}

// TestSyncStopsStartingItemsAtDeadline 验证审查 B6：整批截止时间到了，业务层不再开始新条目，
// 已写入的照实计数，剩下的计 failed 且不写库；之后不限时重发能补齐，且不产生重复行。
func TestSyncStopsStartingItemsAtDeadline(t *testing.T) {
	store := newTestLibraryStore(t)
	note := func(id string) model.ExternalSyncItem {
		return model.ExternalSyncItem{
			ExternalID: id, TweetID: id, Kind: "note", Name: "X-demo-" + id,
			Note: "Demo (@demo)\n\n截止时间测试 " + id, URL: "https://x.com/demo/status/" + id,
		}
	}
	items := []model.ExternalSyncItem{note("7001"), note("7002"), note("7003")}
	const downloadFailed = "原图较大，桌面端下载超时，下次同步会重试"
	items[2].PrepareError = downloadFailed
	batch := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, Tags: []string{"x-bookmark"}, Items: items}

	// 1. 进入同步时截止时间已经过了：一条都不写
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	batch.Ctx = expired
	report, err := store.SyncExternalXBookmarks(batch)
	if err != nil {
		t.Fatalf("截止后同步不应返回错误: %v", err)
	}
	if report.Inserted != 0 || report.Updated != 0 || report.Skipped != 0 || report.Failed != 3 {
		t.Fatalf("截止时间已过时应 3 条全部 failed: %+v", report)
	}
	if got := countAllRows(t, store); got != 0 {
		t.Fatalf("截止时间已过时库里不应有新行，实际 %d", got)
	}

	// 2. 第 1 条开始前还没到点，第 2 条开始前到点：只写入第 1 条
	batch.Ctx = &countingDeadlineCtx{Context: context.Background(), allow: 1}
	report, err = store.SyncExternalXBookmarks(batch)
	if err != nil {
		t.Fatalf("同步失败: %v", err)
	}
	if report.Inserted != 1 || report.Updated != 0 || report.Skipped != 0 || report.Failed != 2 {
		t.Fatalf("到点后应只写入第 1 条，其余 failed: %+v", report)
	}
	if got := countAllRows(t, store); got != 1 {
		t.Fatalf("库里应只有 1 行，实际 %d", got)
	}
	wantMessages := map[string]string{"7002": model.ExternalSyncDeadlineMessage, "7003": downloadFailed}
	if len(report.Errors) != len(wantMessages) {
		t.Fatalf("应有 %d 条失败原因: %+v", len(wantMessages), report.Errors)
	}
	for _, itemErr := range report.Errors {
		if want, ok := wantMessages[itemErr.ExternalID]; !ok || itemErr.Message != want {
			t.Fatalf("条目 %s 的失败原因不对: got %q want %q", itemErr.ExternalID, itemErr.Message, want)
		}
	}

	// 3. 不限时重发：第 1 条 skipped，第 2 条补写入，第 3 条仍按自己的原因失败，没有重复行
	batch.Ctx = nil
	again, err := store.SyncExternalXBookmarks(batch)
	if err != nil {
		t.Fatalf("重发失败: %v", err)
	}
	if again.Skipped != 1 || again.Inserted != 1 || again.Failed != 1 || again.Updated != 0 {
		t.Fatalf("重发应 skipped 1、inserted 1、failed 1: %+v", again)
	}
	if got := countAllRows(t, store); got != 2 {
		t.Fatalf("重发后库里应有 2 行，实际 %d", got)
	}
}

// TestBuildItemMetaUpdatesRejectsCorruptExternalMeta 覆盖 B2：数据库里 external_meta 损坏或不是 JSON 对象时，
// 任何会改写它的编辑（备注 / 标签 / URL）都必须明确报错中止写库，绝不能重置成空对象后整块重写。
func TestBuildItemMetaUpdatesRejectsCorruptExternalMeta(t *testing.T) {
	brokenValues := []string{
		"{bad",        // 非法 JSON
		"[]",          // 合法 JSON 但不是对象
		"null",        // 合法 JSON 但解析成 nil
		`"just text"`, // 合法 JSON 但是字符串
	}
	for _, broken := range brokenValues {
		t.Run(broken, func(t *testing.T) {
			store := newTestLibraryStore(t)
			item := syncNoteTweetForTest(t, store, "1818", "external_meta 损坏时的帖子正文")
			dbID := parseDBID(item.ID)

			// 直接写坏 external_meta，模拟历史脏数据
			s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, broken, dbID)

			edits := []struct {
				name string
				run  func()
			}{
				{name: "改备注", run: func() { store.UpdateNote(item.ID, "写备注不该抹掉已有元信息") }},
				{name: "改标题", run: func() { store.UpdateTitle(item.ID, "写标题不该抹掉已有元信息") }},
				{name: "加标签", run: func() { store.AddTag(item.ID, "标签") }},
				{name: "改地址", run: func() { store.UpdateSourceURL(item.ID, "https://x.com/foo/status/1818") }},
			}
			for _, edit := range edits {
				edit.run()
				if got := queryText(t, store, `SELECT COALESCE(external_meta, '') FROM items WHERE id = ?`, dbID); got != broken {
					t.Fatalf("%s 后 external_meta 必须原样保留: got %q want %q", edit.name, got, broken)
				}
			}
			if !strings.Contains(banner(t, store), "外部元信息") {
				t.Fatalf("应明确报错说明外部元信息无法合并: %q", banner(t, store))
			}
		})
	}
}

// TestBuildItemMetaUpdatesKeepsTitleLockedOnLegacyTextBackfill 覆盖 B2：
// external_meta 含 title_locked 但缺 text 时，旧帖正文回填不得抹掉 title_locked。
func TestBuildItemMetaUpdatesKeepsTitleLockedOnLegacyTextBackfill(t *testing.T) {
	store := newTestLibraryStore(t)
	item := syncNoteTweetForTest(t, store, "1919", "旧库帖子原帖正文只存在旧 Note 里")
	dbID := parseDBID(item.ID)

	// 模拟旧库：external_meta 只有手改标题锁，没有 text 字段
	s5ExecSQL(t, store, `UPDATE items SET external_meta = ? WHERE id = ?`, `{"title_locked":true}`, dbID)

	// 触发旧帖正文回填路径：写新备注前先把旧 Note 里解析出的正文保全到 External*
	store.UpdateNote(item.ID, "用户新写的个人备注")

	meta := readItemMetaMap(t, store, item.ID)
	if meta["title_locked"] != true {
		t.Fatalf("旧帖正文回填绝不能抹掉 title_locked: %+v", meta)
	}
	if text, _ := meta["text"].(string); strings.TrimSpace(text) == "" {
		t.Fatalf("应把旧 Note 里的原帖正文回填进 external_meta.text: %+v", meta)
	}
	if got := s4FindItem(t, store, item.ID).Note; got != "用户新写的个人备注" {
		t.Fatalf("个人备注应写入: %q", got)
	}
}
