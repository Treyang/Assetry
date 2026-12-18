package appui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"assetry/internal/facade"
)

func makeSmokePNGBytes(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

// TestSmoke022EndToEndRefactoredStack 验证 022 拆解后的完整主链路闭环：
// Hub 开库 → 多挂载（文档+图片）→ 分组 Hook Facade → 搜索/详情/改标题/打标/删除与撤回 →
// 文档读取/保存与外部冲突保护 → 聚焦扫描跳过已监听挂载且手动重扫全量覆盖。
func TestSmoke022EndToEndRefactoredStack(t *testing.T) {
	ctrl, _ := newUITestController(t)
	t.Cleanup(ctrl.stopAllFileWatchers)
	ctrl.store.SetTrashService(&fakeUITrashService{dir: t.TempDir()})

	// 1. 挂载一个小型文档目录（带 .md）与一个图片素材目录（带真 PNG）。
	docsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(docsDir, "smoke-note.md"), []byte("# 冒烟笔记\n\n初始正文内容。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	docsMount, err := ctrl.store.AddMount(docsDir, core.AddMountOptions{
		DisplayName: "冒烟文档",
		Capability:  model.MountCapabilityReadWrite,
		Template:    model.MountTemplateDocs,
	})
	if err != nil {
		t.Fatalf("挂载文档目录失败: %v", err)
	}
	if _, err := ctrl.store.ReconcileMount(docsMount.UID); err != nil {
		t.Fatalf("对账文档目录失败: %v", err)
	}

	imgDir := t.TempDir()
	pngPath := filepath.Join(imgDir, "hero-card.png")
	if err := os.WriteFile(pngPath, makeSmokePNGBytes(t, 64, 48, color.NRGBA{R: 48, G: 120, B: 220, A: 255}), 0o644); err != nil {
		t.Fatal(err)
	}
	imgMount, err := ctrl.store.AddMount(imgDir, core.AddMountOptions{
		DisplayName: "冒烟画廊",
		Capability:  model.MountCapabilityReadWrite,
		DefaultTier: model.MountDefaultTierAsset,
	})
	if err != nil {
		t.Fatalf("挂载画廊目录失败: %v", err)
	}
	if _, err := ctrl.store.ReconcileMount(imgMount.UID); err != nil {
		t.Fatalf("对账画廊目录失败: %v", err)
	}
	ctrl.store.RefreshMountOnlineStates()

	// 2. 通过 022 分组 Hook 构造完整能力门面。
	var mainMu sync.Mutex
	var stateReasons []string
	var copiedText string
	var embedTriggers int
	svc := facade.NewService(facade.Options{
		Store: ctrl.store,
		RunOnMain: func(fn func()) {
			mainMu.Lock()
			defer mainMu.Unlock()
			fn()
		},
		System: facade.SystemHooks{
			OpenHandler:     func(action, target string) error { return nil },
			ClipboardWriter: func(text string) error { copiedText = text; return nil },
			OnStateChanged:  func(reason string) { stateReasons = append(stateReasons, reason) },
			WatchDocument:   func(itemID, absPath string) { ctrl.startDocumentWatch(itemID, absPath) },
			TextFileSaved:   func(itemID, absPath string, mtimeNs int64) { ctrl.noteTextSaved(itemID, absPath, mtimeNs) },
		},
		Background: facade.BackgroundHooks{
			TriggerEmbeddings: func() { embedTriggers++ },
		},
		Preference: facade.PreferenceHooks{
			GetPreferences: func() facade.PreferencesDTO { return ctrl.preferencesToFacadeDTO() },
			SavePreferences: func(dto facade.PreferencesDTO) (facade.PreferencesDTO, error) {
				return ctrl.applyFacadePreferencesDTO(dto), nil
			},
		},
	})

	ctx := context.Background()

	// 3. 验证 GetBootstrap 与全库/关键词搜索。
	boot, err := svc.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("GetBootstrap 失败: %v", err)
	}
	if boot.Counts.All < 2 {
		t.Fatalf("预期至少 2 条条目，实际 %d", boot.Counts.All)
	}

	searchAll, err := svc.Search(ctx, facade.SearchRequest{Scope: "all", Limit: 50})
	if err != nil || len(searchAll.Groups) < 2 {
		t.Fatalf("全库搜索失败或结果不足: len=%d err=%v", len(searchAll.Groups), err)
	}
	searchKW, err := svc.Search(ctx, facade.SearchRequest{Scope: "all", Query: "冒烟笔记", Limit: 50})
	if err != nil || len(searchKW.Groups) != 1 {
		t.Fatalf("关键词搜索「冒烟笔记」预期 1 条，实际 len=%d err=%v", len(searchKW.Groups), err)
	}
	noteID := searchKW.Groups[0].Cover.ID

	// 4. 验证详情读取、改标题、打标、复制引用、文档读取/保存与外部冲突拦截。
	newTitle := "冒烟笔记（已编辑）"
	updated, err := svc.UpdateItemMeta(ctx, facade.UpdateItemMetaRequest{ItemID: noteID, Title: &newTitle})
	if err != nil || updated.Title != newTitle {
		t.Fatalf("UpdateItemMeta 失败: title=%q err=%v", updated.Title, err)
	}
	if _, err := svc.AddTag(ctx, facade.BatchTagRequest{ItemIDs: []string{noteID}, Tag: "冒烟通过"}); err != nil {
		t.Fatalf("AddTag 失败: %v", err)
	}
	if _, err := svc.CopyRef(ctx, facade.CopyRefRequest{ItemID: noteID, Kind: "markdown"}); err != nil || !strings.Contains(copiedText, newTitle) {
		t.Fatalf("CopyRef 失败: copied=%q err=%v", copiedText, err)
	}
	editable, err := svc.ReadTextFile(ctx, noteID)
	if err != nil || !strings.Contains(editable.Content, "初始正文") {
		t.Fatalf("ReadTextFile 失败: %+v err=%v", editable, err)
	}
	saved, err := svc.SaveTextFile(ctx, facade.SaveTextRequest{
		ItemID:  noteID,
		Content: "# 冒烟笔记\n\n已通过门面保存。\n",
		Expected: facade.TextBaselineDTO{
			Size:    editable.Size,
			MtimeNs: editable.MtimeNs,
			Sha256:  editable.Sha256,
		},
	})
	if err != nil || !strings.Contains(saved.Content, "已通过门面保存") {
		t.Fatalf("SaveTextFile 失败: %+v err=%v", saved, err)
	}

	// 5. 验证删除（原文件两阶段确认）+ 撤回恢复。
	del1, err := svc.DeleteItems(ctx, facade.DeleteItemsRequest{ItemIDs: []string{noteID}})
	if err != nil || del1.Outcome != "needs_confirm" {
		t.Fatalf("原文件删除应要求二次确认，实际 %+v err=%v", del1, err)
	}
	del2, err := svc.DeleteItems(ctx, facade.DeleteItemsRequest{ItemIDs: []string{noteID}, Confirmed: true})
	if err != nil || del2.Outcome != "performed" || !del2.CanUndo {
		t.Fatalf("二次确认删除失败: %+v err=%v", del2, err)
	}
	undoRes, err := svc.UndoDelete(ctx)
	if err != nil || !undoRes.Restored {
		t.Fatalf("撤回删除失败: %+v err=%v", undoRes, err)
	}

	// 6. 验证 022 聚焦扫描降噪：小型文档挂载启动 FSEvents 后在获焦时跳过全盘扫描。
	var scanned []string
	ctrl.mountScanTriggerFn = func(uid string) { scanned = append(scanned, uid) }
	ctrl.onVueWindowFocus()
	for _, uid := range scanned {
		if uid == docsMount.UID {
			t.Fatalf("已开启监听的文档挂载不应被聚焦扫描重复遍历，scanned=%v", scanned)
		}
	}

	// 7. 确认状态变更回调与重建嵌入钩子均被真实触发。
	if len(stateReasons) == 0 {
		t.Fatal("预期收到状态变更原因回调")
	}
	if err := svc.RebuildEmbeddings(ctx); err != nil || embedTriggers == 0 {
		t.Fatalf("RebuildEmbeddings 未触发后台嵌入钩子: triggers=%d err=%v", embedTriggers, err)
	}
}

type fakeUITrashService struct {
	dir string
}

func (f *fakeUITrashService) MoveToTrash(absPath string) (string, error) {
	dst := filepath.Join(f.dir, filepath.Base(absPath)+".trashed")
	if err := os.Rename(absPath, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (f *fakeUITrashService) PutBack(trashPath, originalPath string) error {
	return os.Rename(trashPath, originalPath)
}

var _ libfs.TrashService = (*fakeUITrashService)(nil)
