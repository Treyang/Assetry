package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"assetry/internal/core/model"
)

func TestPrepareAIActionInputSelectionPriorityAndCompose(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	item, err := store.CreateMountMarkdown(f.research.UID, "", "研究笔记", "# 研究笔记\n正文关键句 ABCDEF\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	store.UpdateNote(item.ID, "我的旧备注")

	got, err := store.PrepareAIActionInput(item.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "ABCDEF") {
		t.Fatalf("应综合文档正文: %q", got.Text)
	}
	if got.CurrentNote != "我的旧备注" {
		t.Fatalf("当前备注基线应为条目 Note: %q", got.CurrentNote)
	}
	// selection 优先。
	got, err = store.PrepareAIActionInput(item.ID, "划选的片段 GHIJKL")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "划选的片段 GHIJKL" {
		t.Fatalf("选区应优先: %q", got.Text)
	}
	if _, err := store.PrepareAIActionInput("a-999999", ""); err == nil {
		t.Fatal("不存在条目应报错")
	}
}

func TestApplyAIActionNoteCAS(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	item, err := store.CreateMountMarkdown(f.research.UID, "", "备注测试", "# 正文\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	store.UpdateNote(item.ID, "基线备注")

	// 基线一致 -> 追加写入。
	if err := store.ApplyAIActionNote(item.ID, "AI 产出一段", "基线备注"); err != nil {
		t.Fatal(err)
	}
	stored, ok := store.ItemByID(item.ID)
	if !ok || stored.Note != "基线备注\n\nAI 产出一段" {
		t.Fatalf("追加后备注不符: ok=%v note=%q", ok, stored.Note)
	}
	// 基线过期 -> CAS 冲突且绝不覆盖。
	err = store.ApplyAIActionNote(item.ID, "不应写入", "基线备注")
	if !errors.Is(err, ErrAIActionNoteConflict) {
		t.Fatalf("应返回 CAS 冲突错误: %v", err)
	}
	stored, _ = store.ItemByID(item.ID)
	if strings.Contains(stored.Note, "不应写入") {
		t.Fatalf("冲突时绝不能覆盖: %q", stored.Note)
	}
	// 用新基线再追加成功。
	if err := store.ApplyAIActionNote(item.ID, "第二段产出", stored.Note); err != nil {
		t.Fatal(err)
	}
	stored, _ = store.ItemByID(item.ID)
	if !strings.Contains(stored.Note, "第二段产出") {
		t.Fatalf("二次追加应成功: %q", stored.Note)
	}
	if err := store.ApplyAIActionNote(item.ID, "  ", stored.Note); err == nil {
		t.Fatal("空产出应拒绝")
	}
}

func TestSaveAIActionMarkdownLineageAndReadOnlyReject(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store
	source, err := store.CreateMountMarkdown(f.research.UID, "", "来源资料", "# 来源\n原文。\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.SaveAIActionMarkdown(source.ID, "AI 总结", "# 总结\n这是 AI 产出。\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == source.ID || !strings.HasSuffix(created.RelativePath, ".md") {
		t.Fatalf("应新建独立 Markdown 条目: %+v", created)
	}
	abs := filepath.Join(f.researchDir, filepath.FromSlash(created.RelativePath))
	data, err := os.ReadFile(abs)
	if err != nil || !strings.Contains(string(data), "AI 产出") {
		t.Fatalf("派生文件应落盘在目标挂载: %v data=%q", err, data)
	}
	if strings.Contains(created.RelativePath, ".assetry") {
		t.Fatal("派生文件绝不能落在 .assetry 下")
	}
	// 双向血缘：新条目 derived_from 来源；来源的派生侧能看到新条目。
	sources, _, err := store.RelationsForUID(created.UID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rel := range sources {
		if rel.ToUID == source.UID && rel.Kind == model.RelationDerivedFrom {
			found = true
		}
	}
	if !found {
		t.Fatalf("应写 derived_from 血缘: %+v", sources)
	}
	_, derived2, err := store.RelationsForUID(source.UID)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, rel := range derived2 {
		if rel.FromUID == created.UID {
			found = true
		}
	}
	if !found {
		t.Fatalf("来源侧应能反查派生条目: %+v", derived2)
	}
	f.assertNoDotAssetry(t)

	// 只读挂载必须拒绝另存。
	roDir := filepath.Join(t.TempDir(), "只读库")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	roMount, err := store.AddMount(roDir, AddMountOptions{
		DisplayName: "只读库", DefaultTier: model.MountDefaultTierAsset, Capability: model.MountCapabilityReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAIActionMarkdown(source.ID, "不应成功", "# 内容\n", roMount.UID); err == nil {
		t.Fatal("只读挂载应拒绝另存 Markdown")
	}
}

// TestApplyAIActionNoteGuardsReadOnlyAndXPost 验证 B8 备注写回守卫：
// 1) 只读挂载条目拒绝追加备注；
// 2) 无配文纯图 X 帖拒绝追加备注（防污染原帖正文）；
// 3) 旧版仅把正文存在 note 的 X 帖先保全原帖到 external_meta 再追加备注。
func TestApplyAIActionNoteGuardsReadOnlyAndXPost(t *testing.T) {
	f := newM4WorkbenchFixture(t)
	store := f.store

	// 1. 只读挂载拒绝追加备注。
	doc, err := store.CreateMountMarkdown(f.research.UID, "", "只读备注测试", "# 正文\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateMountCapability(f.research.UID, model.MountCapabilityReadOnly); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyAIActionNote(doc.ID, "不应写入", doc.Note); err == nil {
		t.Fatal("只读挂载条目应拒绝 ApplyAIActionNote")
	}

	// 2. 无配文纯图 X 帖拒绝追加备注。
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID:   "9901#0",
			TweetID:      "9901",
			Kind:         "image",
			Name:         "X-photo-9901.png",
			Text:         "",
			Note:         "PhotoOnly (@photoonly)",
			URL:          "https://x.com/photoonly/status/9901",
			AuthorName:   "PhotoOnly",
			AuthorHandle: "photoonly",
			MediaIndex:   intPtr(0),
			MediaTotal:   1,
			Image:        &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/9901.png", FileName: "9901.png", Bytes: s4PNGBytes()},
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("同步无配文纯图 X 帖失败: report=%+v err=%v", report, err)
	}
	textless := findItemByExternalID(t, store, "9901#0")
	if err := store.ApplyAIActionNote(textless.ID, "AI 摘要", textless.Note); err == nil || !strings.Contains(err.Error(), "原帖正文") {
		t.Fatalf("无配文纯图 X 帖应拒绝追加备注，实际 err=%v", err)
	}

	// 3. 旧版 X 帖（external_meta 无 text，原帖正文在 note）：保全到 external_meta 后再写 AI 备注。
	report2, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID:   "9902#0",
			TweetID:      "9902",
			Kind:         "image",
			Name:         "X-legacy-9902.png",
			Text:         "这是一条原帖正文用于保全测试",
			Note:         "LegacyAuthor (@legacy)\n\n这是一条原帖正文用于保全测试",
			URL:          "https://x.com/legacy/status/9902",
			AuthorName:   "LegacyAuthor",
			AuthorHandle: "legacy",
			MediaIndex:   intPtr(0),
			MediaTotal:   1,
			Image:        &model.ExternalImageInput{URL: "https://pbs.twimg.com/media/9902.png", FileName: "9902.png", Bytes: s4PNGBytes()},
		}},
	})
	if err != nil || report2.Inserted != 1 {
		t.Fatalf("同步旧版 X 帖夹具失败: report=%+v err=%v", report2, err)
	}
	legacy := findItemByExternalID(t, store, "9902#0")
	// 模拟历史旧库：清空 external_meta 中的 text，仅在 note 留存旧格式原帖。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, `UPDATE items SET external_meta = '{}', note = ? WHERE id = ?`,
		"LegacyAuthor (@legacy)\n\n这是一条原帖正文用于保全测试", itemDBID(legacy)); err != nil {
		t.Fatal(err)
	}
	if err := store.reloadItemsFromDB(); err != nil {
		t.Fatal(err)
	}
	legacy = findItemByExternalID(t, store, "9902#0")
	if legacy.ExternalPostText != "" {
		t.Fatalf("夹具应清空结构化正文以模拟旧库，实际 %q", legacy.ExternalPostText)
	}
	if err := store.ApplyAIActionNote(legacy.ID, "AI 提炼要点", legacy.Note); err != nil {
		t.Fatalf("可恢复旧版 X 帖应允许保全后追加备注: %v", err)
	}
	after, ok := store.ItemByID(legacy.ID)
	if !ok {
		t.Fatal("写入后应查到条目")
	}
	if !strings.Contains(after.ExternalPostText, "这是一条原帖正文用于保全测试") {
		t.Fatalf("旧版 X 帖原帖正文应被保全到 ExternalPostText，实际 %q", after.ExternalPostText)
	}
	if !strings.Contains(after.Note, "AI 提炼要点") {
		t.Fatalf("AI 产出应写入 Note，实际 %q", after.Note)
	}
}
