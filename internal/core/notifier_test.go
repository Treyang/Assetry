package core

import (
	"assetry/internal/core/model"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNotifierNotInjectedDoesNotPanic 验证未注入 Notifier 时 core 照常工作，空实现不 panic。
func TestNotifierNotInjectedDoesNotPanic(t *testing.T) {
	root := t.TempDir()
	store := NewLibraryStore()
	store.SetTrashService(newTempTrashService(t))
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载测试库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(store.Close)

	if _, ok := store.notifier.(model.NoopNotifier); !ok {
		t.Fatalf("默认通知接收者应为空实现: %T", store.notifier)
	}
	item := store.IngestTextOrURL("空通知接收者", false)
	if item == nil {
		t.Fatal("未注入通知接收者时收容不应失败")
	}
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("未注入通知接收者时删除不应失败: %v", outcome)
	}
	if restored := store.UndoLastDelete(); restored == nil {
		t.Fatal("未注入通知接收者时撤回不应失败")
	}
	store.SetNotifier(nil)
	store.IngestTextOrURL("恢复空实现", false)
}

// TestNotifierDeleteAndUndoNotices 验证删除与撤回的通知通道、语义与文案逐字一致。
func TestNotifierDeleteAndUndoNotices(t *testing.T) {
	store := newTestLibraryStore(t)
	rec := recorderOf(t, store)
	rec.reset()

	src := filepath.Join(t.TempDir(), "通知逐字.txt")
	if err := os.WriteFile(src, []byte("通知内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	rec.reset()

	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除失败: %v", outcome)
	}
	notices := rec.all()
	if len(notices) != 1 {
		t.Fatalf("删除应只发一条通知: %+v", notices)
	}
	want := "已移除「通知逐字」，文件已进系统废纸篓"
	if notices[0].Channel != model.NoticeChannelMain || notices[0].Kind != model.NoticeDeleteSucceeded || notices[0].Text != want {
		t.Fatalf("删除成功通知不符: %+v want text=%q", notices[0], want)
	}

	rec.reset()
	restored := store.UndoLastDelete()
	if restored == nil {
		t.Fatalf("撤回失败: %s", banner(t, store))
	}
	notices = rec.all()
	if len(notices) != 1 {
		t.Fatalf("撤回应只发一条通知: %+v", notices)
	}
	wantUndo := "已恢复「通知逐字」"
	if notices[0].Channel != model.NoticeChannelMain || notices[0].Kind != model.NoticeUndoDone || notices[0].Text != wantUndo {
		t.Fatalf("撤回成功通知不符: %+v want text=%q", notices[0], wantUndo)
	}
}

// TestNotifierNotchChannelOnIngest 验证顶部收容走刘海通道并清空提示，主窗收容走主窗通道。
func TestNotifierNotchChannelOnIngest(t *testing.T) {
	store := newTestLibraryStore(t)
	rec := recorderOf(t, store)

	rec.reset()
	if item := store.IngestTextOrURL("顶部收容", true); item == nil {
		t.Fatal("顶部收容失败")
	}
	notices := rec.all()
	if len(notices) != 1 || notices[0].Channel != model.NoticeChannelNotch || notices[0].Kind != model.NoticeClear || notices[0].Text != "" {
		t.Fatalf("顶部收容通知不符: %+v", notices)
	}

	rec.reset()
	if item := store.IngestTextOrURL("主窗收容", false); item == nil {
		t.Fatal("主窗收容失败")
	}
	notices = rec.all()
	if len(notices) != 1 || notices[0].Channel != model.NoticeChannelMain || notices[0].Kind != model.NoticeInfo || notices[0].Text != "已收容：主窗收容" {
		t.Fatalf("主窗收容通知不符: %+v", notices)
	}
}

// TestNotifierInPlaceConfirmClearsUndoBinding 验证 in_place 待确认提示解除撤回绑定、确认后绑定删除成功。
func TestNotifierInPlaceConfirmClearsUndoBinding(t *testing.T) {
	store := newTestLibraryStore(t)
	rec := recorderOf(t, store)

	inPlace := filepath.Join(store.CurrentLocation.RootPath, "原文件通知.txt")
	if err := os.WriteFile(inPlace, []byte("用户文件"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{inPlace}, false)[0]
	rec.reset()

	if outcome := store.DeleteItem(item.ID); outcome != DeleteNeedsInPlaceConfirm {
		t.Fatalf("应要求确认: %v", outcome)
	}
	notices := rec.all()
	if len(notices) != 1 || notices[0].Kind != model.NoticeInfoClearingUndo {
		t.Fatalf("待确认提示应解除撤回绑定: %+v", notices)
	}
	want := "「原文件通知」是库内原文件：确认后会把该文件移入系统废纸篓（稍后可撤回）"
	if notices[0].Text != want {
		t.Fatalf("待确认文案不符: got %q want %q", notices[0].Text, want)
	}

	rec.reset()
	if outcome := store.ConfirmPendingInPlaceDelete(); outcome != DeletePerformed {
		t.Fatalf("确认删除失败: %v", outcome)
	}
	notices = rec.all()
	if len(notices) != 1 || notices[0].Kind != model.NoticeDeleteSucceeded {
		t.Fatalf("确认删除应发删除成功通知: %+v", notices)
	}
	if !strings.Contains(notices[0].Text, "已移除「原文件通知」，文件已进系统废纸篓") {
		t.Fatalf("确认删除文案不符: %q", notices[0].Text)
	}
}

// TestFilterItemsExplicitQueryAndItemByID 验证显式查询参数与按 ID 查询。
func TestFilterItemsExplicitQueryAndItemByID(t *testing.T) {
	store := newTestLibraryStore(t)
	note := store.IngestTextOrURL("显式查询 笔记", false)
	if note == nil {
		t.Fatal("收容失败")
	}
	image := store.IngestImageBytes([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, ".png", false)
	if image == nil {
		t.Fatal("收容失败")
	}
	store.AddTag(image.ID, "显式")

	if got := store.FilterItems(model.ItemQuery{Text: "显式查询"}); len(got) != 1 || got[0].ID != note.ID {
		t.Fatalf("文本查询不符: %+v", got)
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterByKind, AssetKind: model.AssetKindImage}}); len(got) != 1 || got[0].ID != image.ID {
		t.Fatalf("类型筛选不符: %+v", got)
	}
	if got := store.FilterItems(model.ItemQuery{Filter: model.SidebarFilter{Kind: model.FilterByTag, Tag: "显式"}}); len(got) != 1 || got[0].ID != image.ID {
		t.Fatalf("标签筛选不符: %+v", got)
	}
	if got := store.FilterItems(model.ItemQuery{UntaggedOnly: true}); len(got) != 1 || got[0].ID != note.ID {
		t.Fatalf("未打标筛选不符: %+v", got)
	}

	got, ok := store.ItemByID(note.ID)
	if !ok || got.ID != note.ID {
		t.Fatalf("按 ID 查询失败: %+v ok=%v", got, ok)
	}
	if _, ok := store.ItemByID("a-999999"); ok {
		t.Fatal("不存在的 ID 应返回 false")
	}
	if _, ok := store.ItemByID(""); ok {
		t.Fatal("空 ID 应返回 false")
	}
}

// TestAssetItemCarriesFacts 验证落库条目带齐界面所需的原始事实字段。
func TestAssetItemCarriesFacts(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "事实字段.go")
	content := []byte("package facts\n")
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	item := store.IngestFiles([]string{src}, false)[0]
	if item.SizeBytes != int64(len(content)) {
		t.Fatalf("SizeBytes 不符: got %d want %d", item.SizeBytes, len(content))
	}
	if item.Ext != ".go" {
		t.Fatalf("Ext 不符: %q", item.Ext)
	}
	if item.LocalFilePath == "" || item.RelativePath != "files/事实字段.go" {
		t.Fatalf("路径事实不符: %+v", item)
	}
	if item.ExternalSource != "" {
		t.Fatalf("本地条目不应有外部来源: %q", item.ExternalSource)
	}

	note := store.IngestTextOrURL("正文字数事实", false)
	if note == nil {
		t.Fatal("收容失败")
	}
	if note.BodyRuneCount != len([]rune("正文字数事实")) || note.BodyBytes != len("正文字数事实") {
		t.Fatalf("正文字数/字节数不符: %+v", note)
	}

	saved, err := store.IngestExternalClip(model.ExternalClipInput{
		Kind: "link", URL: "https://example.com/fact", Title: "外部事实",
	})
	if err != nil {
		t.Fatalf("外部收容失败: %v", err)
	}
	if saved.ExternalSource != model.ExternalSourceBrowserClip {
		t.Fatalf("外部来源未回填: %q", saved.ExternalSource)
	}
	reloaded, ok := store.ItemByID(saved.ID)
	if !ok || reloaded.ExternalSource != model.ExternalSourceBrowserClip {
		t.Fatalf("外部来源未随条目返回: %+v", reloaded)
	}
}
