package core

import (
	"assetry/internal/core/model"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// drainThumbWorkers 反复跑 worker 回合直到队列领空（测试替身恒成功时全员 ready）。
func drainThumbWorkers(t *testing.T, store *LibraryStore) {
	t.Helper()
	for i := 0; i < 16; i++ {
		_, ok := runS5ThumbWorkerOnce(t, store)
		if !ok {
			return
		}
	}
	t.Fatal("缩略图队列在 16 次回合内未排空")
}

func thumbFinalFile(t *testing.T, store *LibraryStore, id string) string {
	t.Helper()
	return filepath.Join(store.CurrentLocation.ThumbsDirPath(), id+".jpg")
}

// TestRepairMissingThumbsRequeuesMissingReadyFiles 覆盖 019 幽灵 ready 自愈：
// ready 但文件缺失 → 回退 pending → 既有队列重生成后文件与状态齐备。
func TestRepairMissingThumbsRequeuesMissingReadyFiles(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetThumbClient(&s5ThumbClient{})

	img := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if img == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	mdID := s5IngestInPlaceFile(t, store, "网页存档.html", []byte("<html><body>占位</body></html>"))
	drainThumbWorkers(t, store)

	for _, id := range []string{img.ID, mdID} {
		if got := s4FindItem(t, store, id).ThumbStatus; got != model.OCRStatusReady {
			t.Fatalf("前置条件：条目 %s 应 ready，got %q", id, got)
		}
		if _, err := os.Stat(thumbFinalFile(t, store, id)); err != nil {
			t.Fatalf("前置条件：条目 %s 缩略图文件应存在: %v", id, err)
		}
	}

	// 模拟幽灵状态：文件被移除（旧库导入未搬 thumbs 即此形态），DB 仍 ready。
	for _, id := range []string{img.ID, mdID} {
		if err := os.Remove(thumbFinalFile(t, store, id)); err != nil {
			t.Fatalf("删除条目 %s 缩略图文件失败: %v", id, err)
		}
	}

	repaired, err := store.RepairMissingThumbs()
	if err != nil {
		t.Fatalf("RepairMissingThumbs 失败: %v", err)
	}
	if repaired != 2 {
		t.Fatalf("应回退 2 条幽灵 ready，got %d", repaired)
	}
	for _, id := range []string{img.ID, mdID} {
		if got := s4FindItem(t, store, id).ThumbStatus; got != model.OCRStatusPending {
			t.Fatalf("修复后条目 %s 应为 pending，got %q", id, got)
		}
	}
	if got := store.PendingThumbCount(); got != 2 {
		t.Fatalf("修复后 PendingThumbCount 应为 2，got %d", got)
	}

	drainThumbWorkers(t, store)
	for _, id := range []string{img.ID, mdID} {
		if got := s4FindItem(t, store, id).ThumbStatus; got != model.OCRStatusReady {
			t.Fatalf("重生成后条目 %s 应 ready，got %q", id, got)
		}
		if info, err := os.Stat(thumbFinalFile(t, store, id)); err != nil || info.Size() == 0 {
			t.Fatalf("重生成后条目 %s 文件应存在且非空: err=%v", id, err)
		}
	}
}

// TestNextThumbJobRespectsVisiblePriority 覆盖 019 可见优先：上报顺序内的条目先领，
// 其余仍按 created_at；非法/重复 id 不影响排序。
func TestNextThumbJobRespectsVisiblePriority(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetThumbClient(&s5ThumbClient{})
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })
	var ids []string
	for i := 0; i < 3; i++ {
		item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
		if item == nil {
			t.Fatalf("第 %d 张测试图入库失败: %s", i+1, banner(t, store))
		}
		ids = append(ids, item.ID)
		clock = clock.Add(time.Second)
	}
	first, second, third := ids[0], ids[1], ids[2]
	store.SetThumbPriority([]string{third, "a-999999", third, "", first})

	for _, want := range []string{third, first, second} {
		job, ok, err := store.NextThumbJob()
		if err != nil || !ok {
			t.Fatalf("领取缩略图任务失败: ok=%v err=%v", ok, err)
		}
		if job.ItemID != want {
			t.Fatalf("领取顺序错误：want %s got %s", want, job.ItemID)
		}
		ctx, cancel := store.ThumbContext()
		res, runErr := store.RunThumbJob(ctx, job)
		cancel()
		if err := store.CompleteThumb(job, res, runErr); err != nil {
			t.Fatalf("回写缩略图结果失败: %v", err)
		}
	}
}

// TestRepairMissingThumbsKeepsExistingFiles 文件齐备时自愈不误伤。
func TestRepairMissingThumbsKeepsExistingFiles(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetThumbClient(&s5ThumbClient{})

	img := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if img == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	drainThumbWorkers(t, store)
	if got := s4FindItem(t, store, img.ID).ThumbStatus; got != model.OCRStatusReady {
		t.Fatalf("前置条件应 ready，got %q", got)
	}

	repaired, err := store.RepairMissingThumbs()
	if err != nil {
		t.Fatalf("RepairMissingThumbs 失败: %v", err)
	}
	if repaired != 0 {
		t.Fatalf("文件齐备时不应回退任何条目，got %d", repaired)
	}
	if got := s4FindItem(t, store, img.ID).ThumbStatus; got != model.OCRStatusReady {
		t.Fatalf("文件齐备时状态应保持 ready，got %q", got)
	}
}

// TestRepairMissingThumbsSkipsReadOnly 只读库绝不写库修复（红线：只读保护）。
func TestRepairMissingThumbsSkipsReadOnly(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetThumbClient(&s5ThumbClient{})

	img := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if img == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	drainThumbWorkers(t, store)
	if err := os.Remove(thumbFinalFile(t, store, img.ID)); err != nil {
		t.Fatalf("删除缩略图文件失败: %v", err)
	}

	store.IsLibraryReadOnly = true
	repaired, err := store.RepairMissingThumbs()
	if err != nil {
		t.Fatalf("只读时应静默跳过而不是报错，got %v", err)
	}
	if repaired != 0 {
		t.Fatalf("只读时不应回退任何条目，got %d", repaired)
	}
	if got := s4FindItem(t, store, img.ID).ThumbStatus; got != model.OCRStatusReady {
		t.Fatalf("只读时内存状态应保持 ready 不变，got %q", got)
	}
}
