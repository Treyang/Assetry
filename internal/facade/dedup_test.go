package facade

import (
	"context"
	"testing"
)

// TestScanDuplicatesAndMergeViaFacade 端到端验证 031 门面接线：两阶段扫描、预览、
// 原文件二次确认、合并落库与 ⌘Z 撤回可用，以及一键去重跳过需确认组。
func TestScanDuplicatesAndMergeViaFacade(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// 夹具里 cover.png 与 prompt-shot.png 写入同一份 PNG 字节，是天然的真实精确重复。
	scan, err := f.svc.ScanDuplicates(ctx)
	if err != nil {
		t.Fatalf("ScanDuplicates 失败: %v", err)
	}
	if scan.GroupCount < 1 || scan.RemovableCount < 1 {
		t.Fatalf("夹具里同数据的 PNG 应被扫成可清理重复组: %+v", scan)
	}
	var group DuplicateGroupDTO
	for _, g := range scan.Groups {
		if len(g.Items) == 2 && g.Items[0].InPlace && g.Items[1].InPlace {
			group = g
			break
		}
	}
	if group.SHA256 == "" {
		t.Fatalf("应找到一组同为库内原文件的重复组: %+v", scan.Groups)
	}
	if group.RecommendedKeepUID == "" || group.ProtectedOnly {
		t.Fatalf("重复组应给出推荐保留项且可清理: %+v", group)
	}
	if group.SafeToBulkMerge {
		t.Fatal("含库内原文件的组不得标记为可一键去重")
	}
	if badge, err := f.svc.DuplicatesBadge(ctx); err != nil || badge.Groups < 1 {
		t.Fatalf("扫描后已知重复组数角标应 >= 1: %+v err=%v", badge, err)
	}

	keepUID, removeUID := group.RecommendedKeepUID, ""
	for _, item := range group.Items {
		if item.UID != keepUID {
			removeUID = item.UID
		}
	}
	preview, err := f.svc.PreviewDuplicateMerge(ctx, DuplicateMergePreviewRequest{KeepID: keepUID, RemoveIDs: []string{removeUID}})
	if err != nil {
		t.Fatalf("PreviewDuplicateMerge 失败: %v", err)
	}
	if !preview.CanMerge || !preview.RequiresInPlaceConfirm || preview.RemoveCount != 1 {
		t.Fatalf("预览应可合并但需原文件二次确认: %+v", preview)
	}

	needs, err := f.svc.MergeDuplicateGroup(ctx, DuplicateMergeRequest{KeepID: keepUID, RemoveIDs: []string{removeUID}})
	if err != nil || needs.Status != "needs_confirm" {
		t.Fatalf("未确认时应返回 needs_confirm: %+v err=%v", needs, err)
	}
	merged, err := f.svc.MergeDuplicateGroup(ctx, DuplicateMergeRequest{KeepID: keepUID, RemoveIDs: []string{removeUID}, ConfirmInPlace: true})
	if err != nil || merged.Status != "performed" || merged.Removed != 1 || !merged.CanUndo {
		t.Fatalf("确认后合并应完成并留下可撤回记录: %+v err=%v", merged, err)
	}
	if again, err := f.svc.ScanDuplicates(ctx); err != nil {
		t.Fatalf("合并后重扫失败: %v", err)
	} else if again.GroupCount >= scan.GroupCount {
		// 夹具里其他文件各只有一份（note.md 与 proj/readme.md 内容不同），该组应已消失。
		t.Fatalf("合并后该重复组应消失: before=%d after=%d", scan.GroupCount, again.GroupCount)
	}

	// 撤回走既有撤销栈（Cmd+Z 由 UI 调 UndoDelete）：副本恢复回库。
	if undone, err := f.svc.UndoDelete(ctx); err != nil || !undone.Restored {
		t.Fatalf("合并后应可用既有 UndoDelete 撤回: %+v err=%v", undone, err)
	}

	// 一键去重（安全项）：剩下的组全是库内原文件重复，应被全部跳过。
	batch, err := f.svc.BatchMergeSafeDuplicates(ctx)
	if err != nil {
		t.Fatalf("BatchMergeSafeDuplicates 失败: %v", err)
	}
	if batch.Groups != 0 || batch.Removed != 0 || batch.Skipped < 1 {
		t.Fatalf("一键去重必须跳过含库内原文件的组: %+v", batch)
	}

	// 未配置 AI 模型时，AI 整理必须被显式拒绝而不是发网络请求。
	if _, err := f.svc.AIMergeDuplicateNotes(ctx, DuplicateAINoteRequest{KeepID: keepUID, RemoveIDs: []string{removeUID}}); err == nil {
		t.Fatal("未配置 AI 模型时 AI 整理重复备注应被拒绝")
	}
}
