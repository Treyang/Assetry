package core

import (
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// waitForCondition 轮询等待条件成立；超时直接让用例失败。
func waitForCondition(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

// itemRowCount 返回 items 表总行数（含软删除行，用来看是否会多写）。
func itemRowCount(t *testing.T, store *LibraryStore) int64 {
	t.Helper()
	return queryInt(t, store, `SELECT COUNT(*) FROM items`)
}

// writeLargeTempFile 造一个多分块的大文件，确保分块复制路径真的会被走满。
func writeLargeTempFile(t *testing.T, name, filler string, repeat int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, bytes.Repeat([]byte(filler), repeat), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestP1SlowDiskChunkCancelLeavesNoResidue 验证慢盘每块取消：取消后迅速停下，
// .assetry/tmp/、files/ 与数据库零残留。
func TestP1SlowDiskChunkCancelLeavesNoResidue(t *testing.T) {
	store := newTestLibraryStore(t)
	store.ingestGate = newIngestGate(2, 4)
	src := writeLargeTempFile(t, "slow-disk.bin", "慢盘分块取消测试", 200000)

	chunkSeen := make(chan struct{}, 1)
	store.ingestHooks = &ingestIOHooks{
		CloneFails: true,
		ChunkDelay: 10 * time.Millisecond,
		OnChunk: func() {
			select {
			case chunkSeen <- struct{}{}:
			default:
			}
		},
	}

	batch, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("阶段 0 取票失败: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("应创建 1 条任务，实际 %d", len(jobs))
	}
	if got := store.InFlightIngestCount(); got != 1 {
		t.Fatalf("取票后在途任务应为 1，实际 %d", got)
	}

	resultCh := make(chan error, 1)
	go func() {
		_, runErr := RunIngestJob(jobs[0])
		resultCh <- runErr
	}()

	select {
	case <-chunkSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("慢盘写盘一直没有开始")
	}
	batch.Cancel()

	start := time.Now()
	var runErr error
	select {
	case runErr = <-resultCh:
	case <-time.After(3 * time.Second):
		t.Fatal("慢盘取消后没有在时限内停下")
	}
	if runErr == nil {
		t.Fatal("取消后的收容不能返回成功")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("慢盘取消耗时过长：%s", elapsed)
	}
	if got := countDirEntries(t, store.CurrentLocation.FilesDirPath()); got != 0 {
		t.Fatalf("取消后 files/ 仍有残留：%d", got)
	}
	assertTmpDirEmpty(t, store)
	if got := itemRowCount(t, store); got != 0 {
		t.Fatalf("取消后不应写库，实际 %d 行", got)
	}
	waitForCondition(t, 2*time.Second, "在途任务计数归零", func() bool {
		return store.InFlightIngestCount() == 0
	})
}

// TestP1StuckDiskCountsAndWorkerCleansUp 验证不可中断的卡死：外层立即返回取消并让卡死计数 +1，
// 放行后工作协程清掉 tmp 残留并把卡死计数 -1，数据库零写入。
func TestP1StuckDiskCountsAndWorkerCleansUp(t *testing.T) {
	store := newTestLibraryStore(t)
	gate := newIngestGate(2, 4)
	store.ingestGate = gate
	src := writeLargeTempFile(t, "stuck-disk.bin", "卡死盘测试", 200000)

	stall := make(chan struct{})
	entered := make(chan struct{}, 1)
	store.ingestHooks = &ingestIOHooks{CloneFails: true, Stall: stall, StallEntered: entered}

	batch, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("阶段 0 取票失败: %v", err)
	}
	resultCh := make(chan error, 1)
	go func() {
		_, runErr := RunIngestJob(jobs[0])
		resultCh <- runErr
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("写盘协程没有进入卡死模拟点")
	}

	batch.Cancel()
	start := time.Now()
	var runErr error
	select {
	case runErr = <-resultCh:
	case <-time.After(3 * time.Second):
		t.Fatal("卡死任务的外层等待没有立即返回")
	}
	if !errors.Is(runErr, ErrIngestCanceled) {
		t.Fatalf("卡死取消应返回收容已取消，实际 %v", runErr)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("卡死裁决耗时过长：%s", elapsed)
	}
	if got := gate.stuck.Load(); got != 1 {
		t.Fatalf("卡死计数应为 1，实际 %d", got)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("卡死任务应已注销在途计数，实际 %d", got)
	}
	if got := countDirEntries(t, store.CurrentLocation.FilesDirPath()); got != 0 {
		t.Fatalf("卡死期间 files/ 不应有落位文件：%d", got)
	}

	close(stall)
	waitForCondition(t, 5*time.Second, "卡死计数回落", func() bool { return gate.stuck.Load() == 0 })
	waitForCondition(t, 5*time.Second, "后台清理完成", func() bool {
		return store.WaitIngestCleanup(20*time.Millisecond) == 0
	})
	assertTmpDirEmpty(t, store)
	if got := itemRowCount(t, store); got != 0 {
		t.Fatalf("卡死任务绝不能提交，实际 %d 行", got)
	}
}

// TestP1StuckLimitRejectsNewIngest 验证卡死计数超过 4 时新收容立即快速失败。
func TestP1StuckLimitRejectsNewIngest(t *testing.T) {
	store := newTestLibraryStore(t)
	gate := newIngestGate(2, 4)
	store.ingestGate = gate
	src := writeLargeTempFile(t, "stuck-limit.bin", "卡死上限测试", 200000)

	stalls := make([]chan struct{}, 0, 5)
	for i := 0; i < 5; i++ {
		stall := make(chan struct{})
		entered := make(chan struct{}, 1)
		store.ingestHooks = &ingestIOHooks{CloneFails: true, Stall: stall, StallEntered: entered}
		batch, jobs, err := store.BeginFileIngest([]string{src}, false)
		if err != nil {
			t.Fatalf("第 %d 次取票失败: %v", i, err)
		}
		done := make(chan error, 1)
		go func(job *IngestJob) {
			_, runErr := RunIngestJob(job)
			done <- runErr
		}(jobs[0])
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatalf("第 %d 次写盘没有进入卡死模拟点", i)
		}
		batch.Cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("第 %d 次卡死裁决没有返回", i)
		}
		if got := gate.stuck.Load(); got != int32(i+1) {
			t.Fatalf("第 %d 次卡死后计数应为 %d，实际 %d", i, i+1, got)
		}
		stalls = append(stalls, stall)
	}

	_, _, err := store.BeginFileIngest([]string{src}, false)
	if !errors.Is(err, ErrIngestStuck) {
		t.Fatalf("卡死超限应快速失败，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "磁盘写入卡住了，请检查外接盘") {
		t.Fatalf("卡死提示文案不符: %v", err)
	}

	for _, stall := range stalls {
		close(stall)
	}
	waitForCondition(t, 5*time.Second, "卡死计数全部回落", func() bool { return gate.stuck.Load() == 0 })
	waitForCondition(t, 5*time.Second, "后台清理完成", func() bool {
		return store.WaitIngestCleanup(20*time.Millisecond) == 0
	})
	assertTmpDirEmpty(t, store)
}

// TestP1ConcurrentSameNamePlacementOnNoHardLinkVolume 验证不支持硬链接的卷上并发同名落位：
// 两个任务都被 placeMu 串行化，靠冲突后缀各自保留，绝不互相覆盖。
func TestP1ConcurrentSameNamePlacementOnNoHardLinkVolume(t *testing.T) {
	store := newTestLibraryStore(t)
	store.ingestGate = newIngestGate(2, 4)
	restore := libfs.SetLinkFileHook(func(src, dst string) error {
		return &os.LinkError{Op: "link", Old: src, New: dst, Err: syscall.ENOTSUP}
	})
	t.Cleanup(restore)

	dirA := t.TempDir()
	dirB := t.TempDir()
	srcA := filepath.Join(dirA, "并发同名.bin")
	srcB := filepath.Join(dirB, "并发同名.bin")
	if err := os.WriteFile(srcA, []byte("第一份内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcB, []byte("第二份内容更长一些"), 0o644); err != nil {
		t.Fatal(err)
	}

	batchA, jobsA, err := store.BeginFileIngest([]string{srcA}, false)
	if err != nil {
		t.Fatalf("A 取票失败: %v", err)
	}
	batchB, jobsB, err := store.BeginFileIngest([]string{srcB}, false)
	if err != nil {
		t.Fatalf("B 取票失败: %v", err)
	}
	_ = batchA
	_ = batchB

	prepared := make([]*PreparedIngest, 2)
	runErrs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		prepared[0], runErrs[0] = RunIngestJob(jobsA[0])
	}()
	go func() {
		defer wg.Done()
		prepared[1], runErrs[1] = RunIngestJob(jobsB[0])
	}()
	wg.Wait()
	for i, runErr := range runErrs {
		if runErr != nil {
			t.Fatalf("第 %d 个准备失败: %v", i, runErr)
		}
	}

	itemA, outcomeA, err := store.CommitIngest(context.Background(), prepared[0])
	if err != nil || outcomeA != CommitInserted {
		t.Fatalf("A 提交失败: outcome=%v err=%v", outcomeA, err)
	}
	itemB, outcomeB, err := store.CommitIngest(context.Background(), prepared[1])
	if err != nil || outcomeB != CommitInserted {
		t.Fatalf("B 提交失败: outcome=%v err=%v", outcomeB, err)
	}
	if itemA.RelativePath == itemB.RelativePath {
		t.Fatalf("并发同名落位不应复用同一路径: %q", itemA.RelativePath)
	}
	// 谁先拿到原名取决于并发调度，但两条路径必须正好是「原名 + 下一个冲突后缀」
	paths := map[string]bool{itemA.RelativePath: true, itemB.RelativePath: true}
	for _, want := range []string{"files/并发同名.bin", "files/并发同名 (2).bin"} {
		if !paths[want] {
			t.Fatalf("并发落位路径缺少 %q，实际 %v", want, paths)
		}
	}
	for _, pair := range []struct {
		rel  string
		want string
	}{
		{itemA.RelativePath, "第一份内容"},
		{itemB.RelativePath, "第二份内容更长一些"},
	} {
		abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(pair.rel))
		got, readErr := os.ReadFile(abs)
		if readErr != nil || string(got) != pair.want {
			t.Fatalf("落位文件内容不符 %s: got %q err=%v", pair.rel, got, readErr)
		}
	}
	if got := itemRowCount(t, store); got != 2 {
		t.Fatalf("两条并发收容都应落库，实际 %d 行", got)
	}
}

// TestP1SwitchLibraryCancelsOldIngestAndRejectsCommit 验证切库：旧库在途任务立即取消，
// 已准备但未提交的结果被拒，并且只清理本次落位副本。
func TestP1SwitchLibraryCancelsOldIngestAndRejectsCommit(t *testing.T) {
	store := newTestLibraryStore(t)
	oldFiles := store.CurrentLocation.FilesDirPath()
	src := filepath.Join(t.TempDir(), "切库前准备.bin")
	if err := os.WriteFile(src, []byte("切库前的内容"), 0o644); err != nil {
		t.Fatal(err)
	}

	batch, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	_ = batch
	prepared, err := RunIngestJob(jobs[0])
	if err != nil {
		t.Fatalf("准备失败: %v", err)
	}
	if got := countDirEntries(t, oldFiles); got != 1 {
		t.Fatalf("准备完成后旧库 files/ 应有 1 个副本，实际 %d", got)
	}

	newRoot := t.TempDir()
	if !store.SelectDirectory(newRoot, false) {
		t.Fatalf("切换到新库失败: %s", store.OnboardingErrorMessage)
	}
	if _, outcome, commitErr := store.CommitIngest(context.Background(), prepared); commitErr == nil || outcome != CommitRejected {
		t.Fatalf("切库后提交必须被拒: outcome=%v err=%v", outcome, commitErr)
	}
	if discardErr := DiscardPreparedIngest(prepared); discardErr != nil {
		t.Fatalf("丢弃准备结果失败: %v", discardErr)
	}
	if got := countDirEntries(t, oldFiles); got != 0 {
		t.Fatalf("切库后旧库 files/ 应被清理干净，实际 %d", got)
	}

	secondSrc := filepath.Join(t.TempDir(), "切库时在途.bin")
	if err := os.WriteFile(secondSrc, []byte("还没开始写盘"), 0o644); err != nil {
		t.Fatal(err)
	}
	batch2, jobs2, err := store.BeginFileIngest([]string{secondSrc}, false)
	if err != nil {
		t.Fatalf("第二次取票失败: %v", err)
	}
	_ = batch2
	if !store.SelectDirectory(t.TempDir(), false) {
		t.Fatalf("第二次切库失败: %s", store.OnboardingErrorMessage)
	}
	if _, runErr := RunIngestJob(jobs2[0]); !errors.Is(runErr, ErrIngestCanceled) {
		t.Fatalf("切库后旧任务必须取消，实际 %v", runErr)
	}
	if got := countDirEntries(t, oldFiles); got != 0 {
		t.Fatalf("取消的在途任务不应留下文件，实际 %d", got)
	}
}

// TestP1ReconcileSkipsInflightBeforeCommit 验证后台落位完成但尚未提交时触发对账：
// 在途路径被跳过，不生成重复记录；提交后对账也不会再新增。
func TestP1ReconcileSkipsInflightBeforeCommit(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "提交前对账.bin")
	if err := os.WriteFile(src, []byte("对账竞争测试内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	batch, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	_ = batch
	prepared, err := RunIngestJob(jobs[0])
	if err != nil {
		t.Fatalf("准备失败: %v", err)
	}

	result, err := store.Reconcile()
	if err != nil {
		t.Fatalf("落位后对账失败: %v", err)
	}
	if result.Added != 0 {
		t.Fatalf("在途落位不应被对账登记为新增，实际 Added=%d", result.Added)
	}
	if result.SkippedInFlight != 1 {
		t.Fatalf("对账应跳过 1 个在途落位，实际 %d", result.SkippedInFlight)
	}
	if got := itemRowCount(t, store); got != 0 {
		t.Fatalf("对账不应提前写库，实际 %d 行", got)
	}

	item, outcome, err := store.CommitIngest(context.Background(), prepared)
	if err != nil || outcome != CommitInserted {
		t.Fatalf("提交失败: outcome=%v err=%v", outcome, err)
	}
	if item.RelativePath != "files/提交前对账.bin" {
		t.Fatalf("落位路径不符: %q", item.RelativePath)
	}
	again, err := store.Reconcile()
	if err != nil {
		t.Fatalf("提交后对账失败: %v", err)
	}
	if again.Added != 0 || again.SkippedInFlight != 0 {
		t.Fatalf("提交后对账不应再新增或跳过在途: %+v", again)
	}
	if got := itemRowCount(t, store); got != 1 {
		t.Fatalf("全程只应有 1 行记录，实际 %d", got)
	}
}

// TestP1ReconcileUniqueConflictSkipsNotFatal 验证对账新增撞 items.rel_path 唯一索引时按已入库跳过。
func TestP1ReconcileUniqueConflictSkipsNotFatal(t *testing.T) {
	store := newTestLibraryStore(t)
	path := filepath.Join(store.CurrentLocation.RootPath, "重复登记.txt")
	data := []byte("同一份文件只应有一条记录")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	disk := diskFileStat{
		relPath: "重复登记.txt",
		absPath: path,
		size:    info.Size(),
		mtime:   info.ModTime().UnixMilli(),
		inode:   statInode(info),
	}
	if err := store.reconcileInsertItem(disk); err != nil {
		t.Fatalf("首次对账登记失败: %v", err)
	}
	if err := store.reconcileInsertItem(disk); !errors.Is(err, errReconcileAlreadyIndexed) {
		t.Fatalf("重复登记应返回「已入库」跳过标记，实际 %v", err)
	}
	if got := itemRowCount(t, store); got != 1 {
		t.Fatalf("重复登记不应多写行，实际 %d", got)
	}
	result, err := store.Reconcile()
	if err != nil {
		t.Fatalf("全量对账不应因唯一冲突中止: %v", err)
	}
	if result.Added != 0 {
		t.Fatalf("已索引文件不应再次登记，实际 Added=%d", result.Added)
	}
}

// TestP1InPlaceDuplicateCommitKeepsUserFile 验证 in_place 撞唯一索引返回「已在库中」且零删用户文件。
func TestP1InPlaceDuplicateCommitKeepsUserFile(t *testing.T) {
	store := newTestLibraryStore(t)
	dir := filepath.Join(store.CurrentLocation.RootPath, "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "同一份笔记.md")
	data := []byte("# 原地文件\n重复索引不能删用户文件\n")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if created := store.IngestFiles([]string{path}, false); len(created) != 1 {
		t.Fatalf("首次原地索引失败: %+v", created)
	}

	batch, jobs, err := store.BeginFileIngest([]string{path}, false)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	_ = batch
	prepared, err := RunIngestJob(jobs[0])
	if err != nil {
		t.Fatalf("准备失败: %v", err)
	}
	if _, outcome, err := store.CommitIngest(context.Background(), prepared); err != nil || outcome != CommitAlreadyIndexed {
		t.Fatalf("重复 in_place 应返回已入库: outcome=%v err=%v", outcome, err)
	}
	if err := DiscardPreparedIngest(prepared); err != nil {
		t.Fatalf("丢弃准备结果失败: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("用户原文件被删除: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("用户原文件被改动: %q", got)
	}
	if count := itemRowCount(t, store); count != 1 {
		t.Fatalf("重复原地索引不应多写行，实际 %d", count)
	}
}

// TestP1ExternalImagePrepareCommit 验证浏览器收图三段式：取票 → 后台写盘落位 → 主线程提交。
func TestP1ExternalImagePrepareCommit(t *testing.T) {
	store := newTestLibraryStore(t)
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 'D', 'R'}
	ctx := context.Background()
	ticket, err := store.BeginExternalImageTicket(ctx)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("只读取票尚未写盘，在途任务应为 0，实际 %d", got)
	}
	prepared, err := PrepareExternalImage(ctx, ticket, model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://example.com/pic.png",
		SourceURL:  "https://example.com/page",
		Title:      "网页图片",
		FileName:   "网页图片.png",
		ImageBytes: pngBytes,
	})
	if err != nil {
		t.Fatalf("写盘准备失败: %v", err)
	}
	if got := store.InFlightIngestCount(); got != 1 {
		t.Fatalf("写盘准备完成后在途任务应为 1，实际 %d", got)
	}
	item, err := store.CommitExternalImage(ctx, prepared)
	if err != nil {
		t.Fatalf("提交失败: %v", err)
	}
	if item.Kind != model.AssetKindImage || item.Storage != "managed" {
		t.Fatalf("外部图片条目字段不符: %+v", item)
	}
	if got := queryText(t, store, `SELECT external_source FROM items WHERE id = ?`, parseDBID(item.ID)); got != model.ExternalSourceBrowserClip {
		t.Fatalf("外部来源未落库: %q", got)
	}
	abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
	gotBytes, err := os.ReadFile(abs)
	if err != nil || !bytes.Equal(gotBytes, pngBytes) {
		t.Fatalf("落位图片内容不符: err=%v", err)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("提交后不应有在途任务，实际 %d", got)
	}
	assertTmpDirEmpty(t, store)
}

// TestP1SyncXBookmarksStuckSecondImage 验证 3 图第 2 张卡死时按截止时间返回 inserted 1 / failed 2，
// 放行后库内行数与文件数都不再增加。
func TestP1SyncXBookmarksStuckSecondImage(t *testing.T) {
	store := newTestLibraryStore(t)
	store.ingestGate = newIngestGate(2, 4)
	stall := make(chan struct{})
	entered := make(chan struct{}, 1)
	var chunkCalls atomic.Int32
	store.ingestHooks = &ingestIOHooks{
		Stall:        stall,
		StallEntered: entered,
		StallMatch:   func() bool { return chunkCalls.Add(1) == 2 },
	}

	ticket, err := store.BeginExternalImageTicket(context.Background())
	if err != nil {
		t.Fatalf("书签取票失败: %v", err)
	}
	batchCtx, cancelBatch := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelBatch()
	batch := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark, Ctx: batchCtx}

	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x01, 0x02, 0x03}
	itemAt := func(id string) model.ExternalSyncItem {
		return model.ExternalSyncItem{
			ExternalID: id,
			TweetID:    strings.TrimPrefix(id, "t"),
			Kind:       "image",
			Name:       "书签图片 " + id,
			URL:        "https://x.com/someone/status/1",
			Image: &model.ExternalImageInput{
				URL:      "https://pbs.twimg.com/media/" + id + ".png",
				FileName: id + ".png",
				Bytes:    pngBytes,
			},
		}
	}

	inserted, failed := 0, 0
	for _, id := range []string{"t1", "t2", "t3"} {
		item := itemAt(id)
		if batchCtx.Err() != nil {
			failed++
			continue
		}
		prepared, prepErr := PrepareExternalSyncImage(batchCtx, ticket, item)
		if prepErr != nil {
			failed++
			continue
		}
		outcome, syncErr := store.SyncOneExternalXBookmark(batchCtx, batch, item, prepared)
		if syncErr != nil || outcome == "failed" {
			failed++
			continue
		}
		if outcome == "inserted" {
			inserted++
		}
	}
	if inserted != 1 || failed != 2 {
		t.Fatalf("应得到 inserted 1 / failed 2，实际 inserted=%d failed=%d", inserted, failed)
	}
	if got := itemRowCount(t, store); got != 1 {
		t.Fatalf("卡死期间库内应只有 1 行，实际 %d", got)
	}

	select {
	case <-entered:
	default:
		t.Fatal("第 2 张图应已进入卡死模拟点")
	}
	close(stall)
	waitForCondition(t, 5*time.Second, "后台清理完成", func() bool {
		return store.WaitIngestCleanup(20*time.Millisecond) == 0
	})
	// 放行后留一点余量，确认晚到的清理不会二次写库
	time.Sleep(100 * time.Millisecond)
	if got := itemRowCount(t, store); got != 1 {
		t.Fatalf("放行后库内行数不应增加，实际 %d", got)
	}
	if got := countDirEntries(t, store.CurrentLocation.FilesDirPath()); got != 1 {
		t.Fatalf("放行后 files/ 应只剩 1 个已提交文件，实际 %d", got)
	}
	assertTmpDirEmpty(t, store)
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("整批结束后不应有在途任务，实际 %d", got)
	}
}

// TestP1InFlightCountAndCancelAll 验证在途计数、等待清理与「取消全部在途收容」真实生效。
func TestP1InFlightCountAndCancelAll(t *testing.T) {
	store := newTestLibraryStore(t)
	srcA := filepath.Join(t.TempDir(), "a.bin")
	srcB := filepath.Join(t.TempDir(), "b.bin")
	for _, path := range []string{srcA, srcB} {
		if err := os.WriteFile(path, []byte("在途计数测试"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	batch, jobs, err := store.BeginFileIngest([]string{srcA, srcB}, false)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	if got := store.InFlightIngestCount(); got != 2 {
		t.Fatalf("两条任务都应在途，实际 %d", got)
	}
	if got := store.WaitIngestCleanup(20 * time.Millisecond); got != 2 {
		t.Fatalf("未取消时应还有 2 条在途，实际 %d", got)
	}
	batch.Cancel()
	for _, job := range jobs {
		if _, runErr := RunIngestJob(job); !errors.Is(runErr, ErrIngestCanceled) {
			t.Fatalf("批次取消后任务应返回取消，实际 %v", runErr)
		}
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("取消后不应有在途任务，实际 %d", got)
	}
	if got := store.WaitIngestCleanup(200 * time.Millisecond); got != 0 {
		t.Fatalf("无卡死任务时等待清理应立即归零，实际 %d", got)
	}

	batch2, jobs2, err := store.BeginFileIngest([]string{srcA}, false)
	if err != nil {
		t.Fatalf("第二次取票失败: %v", err)
	}
	_ = batch2
	store.CancelAllIngest()
	if _, runErr := RunIngestJob(jobs2[0]); !errors.Is(runErr, ErrIngestCanceled) {
		t.Fatalf("取消全部后任务应返回取消，实际 %v", runErr)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("取消全部后当前库不应有在途任务，实际 %d", got)
	}
}

// TestP1LookupExternalRecordsIncludesSoftDeleted 验证阶段 0 去重查询覆盖软删除行。
func TestP1LookupExternalRecordsIncludesSoftDeleted(t *testing.T) {
	store := newTestLibraryStore(t)
	report, err := store.SyncExternalXBookmarks(model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{{
			ExternalID: "t-soft-delete",
			TweetID:    "1",
			Kind:       "note",
			Text:       "这条书签稍后会被删除",
			URL:        "https://x.com/someone/status/1",
		}},
	})
	if err != nil || report.Inserted != 1 {
		t.Fatalf("预置书签失败: report=%+v err=%v", report, err)
	}
	item := findItemByTitle(store, "x.com")
	if item == nil {
		for _, candidate := range store.Items() {
			if candidate.ExternalID == "t-soft-delete" {
				cp := candidate
				item = &cp
				break
			}
		}
	}
	if item == nil {
		t.Fatal("找不到刚写入的书签条目")
	}
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除书签失败: outcome=%v", outcome)
	}

	records, err := store.LookupExternalRecords(context.Background(), model.ExternalSourceXBookmark, []string{"t-soft-delete", "t-missing"})
	if err != nil {
		t.Fatalf("批量查询失败: %v", err)
	}
	state, ok := records["t-soft-delete"]
	if !ok || !state.Exists || !state.SoftDeleted {
		t.Fatalf("软删除行应被查询到并标记 SoftDeleted: %+v", state)
	}
	if _, ok := records["t-missing"]; ok {
		t.Fatal("不存在的 external_id 不应出现在查询结果里")
	}
}

// TestP1IngestExternalClipContextImage 验证带请求上下文的外部剪藏入口对图片同样走三段式并清理干净。
func TestP1IngestExternalClipContextImage(t *testing.T) {
	store := newTestLibraryStore(t)
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x10, 0x20, 0x30}
	item, err := store.IngestExternalClipContext(context.Background(), model.ExternalClipInput{
		Kind:       "image",
		URL:        "https://example.com/ctx.png",
		SourceURL:  "https://example.com/ctx-page",
		Title:      "上下文收图",
		FileName:   "上下文收图.png",
		ImageBytes: pngBytes,
	})
	if err != nil {
		t.Fatalf("带上下文收图失败: %v", err)
	}
	if item.Kind != model.AssetKindImage || item.ExternalSource != model.ExternalSourceBrowserClip {
		t.Fatalf("收图条目字段不符: %+v", item)
	}
	abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(item.RelativePath))
	got, err := os.ReadFile(abs)
	if err != nil || !bytes.Equal(got, pngBytes) {
		t.Fatalf("落位图片内容不符: err=%v", err)
	}
	if count := itemRowCount(t, store); count != 1 {
		t.Fatalf("应只写入 1 行，实际 %d", count)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("收图结束后不应有在途任务，实际 %d", got)
	}
	assertTmpDirEmpty(t, store)
}

// TestP1WaitIngestCleanupSeesStuckAfterCancelAll 验证退出流程：取消全部后等待清理能如实看到
// 仍卡在系统调用里的后台协程，放行后归零；随后再次收容会自动换新代号并可用。
func TestP1WaitIngestCleanupSeesStuckAfterCancelAll(t *testing.T) {
	store := newTestLibraryStore(t)
	gate := newIngestGate(2, 4)
	store.ingestGate = gate
	src := writeLargeTempFile(t, "退出等待.bin", "退出清理测试", 200000)
	stall := make(chan struct{})
	entered := make(chan struct{}, 1)
	store.ingestHooks = &ingestIOHooks{CloneFails: true, Stall: stall, StallEntered: entered}

	_, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, runErr := RunIngestJob(jobs[0])
		done <- runErr
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("写盘没有进入卡死模拟点")
	}
	store.CancelAllIngest()
	select {
	case runErr := <-done:
		if !errors.Is(runErr, ErrIngestCanceled) {
			t.Fatalf("取消全部后任务应返回取消，实际 %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消全部后外层没有立即返回")
	}
	if got := store.WaitIngestCleanup(100 * time.Millisecond); got != 1 {
		t.Fatalf("后台仍卡在系统调用时应报告 1 个未退出任务，实际 %d", got)
	}
	close(stall)
	waitForCondition(t, 5*time.Second, "放行后清理完成", func() bool {
		return store.WaitIngestCleanup(20*time.Millisecond) == 0
	})
	if got := gate.stuck.Load(); got != 0 {
		t.Fatalf("放行后卡死计数应归零，实际 %d", got)
	}
	// 取消后再次取票：应自动推进库代号并恢复正常
	batch, jobs2, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("取消后再次取票失败: %v", err)
	}
	_ = batch
	prepared, err := RunIngestJob(jobs2[0])
	if err != nil {
		t.Fatalf("取消后再次准备失败: %v", err)
	}
	if _, outcome, err := store.CommitIngest(context.Background(), prepared); err != nil || outcome != CommitInserted {
		t.Fatalf("取消后再次提交失败: outcome=%v err=%v", outcome, err)
	}
}

// TestP1CanceledBatchRejectsCommitAndCleansUp 验证批次在准备完成、提交之前被取消时：
// 提交被拒，且调用方按约定 Discard 后本次落位副本被清掉、数据库零写入。
func TestP1CanceledBatchRejectsCommitAndCleansUp(t *testing.T) {
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "提交前取消.bin")
	if err := os.WriteFile(src, []byte("准备完成后再取消"), 0o644); err != nil {
		t.Fatal(err)
	}
	batch, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	prepared, err := RunIngestJob(jobs[0])
	if err != nil {
		t.Fatalf("准备失败: %v", err)
	}
	batch.Cancel()
	if _, outcome, commitErr := store.CommitIngest(context.Background(), prepared); commitErr == nil || outcome != CommitRejected {
		t.Fatalf("批次取消后提交必须被拒: outcome=%v err=%v", outcome, commitErr)
	}
	if err := DiscardPreparedIngest(prepared); err != nil {
		t.Fatalf("丢弃准备结果失败: %v", err)
	}
	if got := countDirEntries(t, store.CurrentLocation.FilesDirPath()); got != 0 {
		t.Fatalf("被拒的落位副本应被清理，实际 %d", got)
	}
	if got := itemRowCount(t, store); got != 0 {
		t.Fatalf("被拒的提交不应写库，实际 %d 行", got)
	}
	assertTmpDirEmpty(t, store)
}

// TestP1ExternalImageValidationFailureZeroInFlight 验证外部图片格式/URL 校验失败或提前返回绝不泄漏在途计数。
func TestP1ExternalImageValidationFailureZeroInFlight(t *testing.T) {
	store := newTestLibraryStore(t)
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	ticket, err := store.BeginExternalImageTicket(context.Background())
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	if store.InFlightIngestCount() != 0 {
		t.Fatalf("取票后尚未开始写盘，在途计数应为 0，实际 %d", store.InFlightIngestCount())
	}

	// 空字节、无法识别格式、非法 URL
	if _, err := PrepareExternalImage(context.Background(), ticket, model.ExternalClipInput{Kind: "image"}); err == nil {
		t.Fatal("空字节图片必须失败")
	}
	if _, err := PrepareExternalImage(context.Background(), ticket, model.ExternalClipInput{
		Kind: "image", FileName: "bad.xyz", ImageBytes: []byte("not-an-image"),
	}); err == nil {
		t.Fatal("坏格式图片必须失败")
	}
	if _, err := PrepareExternalImage(context.Background(), ticket, model.ExternalClipInput{
		Kind: "image", FileName: "ok.png", ImageBytes: pngBytes, URL: "file:///etc/passwd",
	}); err == nil {
		t.Fatal("非 http/https URL 必须失败")
	}
	if _, err := PrepareExternalSyncImage(context.Background(), ticket, model.ExternalSyncItem{
		ExternalID: "tid#0", Kind: "image", URL: "https://x.com/a/status/1",
	}); err == nil {
		t.Fatal("缺字节同步图片必须失败")
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("全部外部校验失败后在途计数应保持 0，实际 %d", got)
	}
}

// TestP1ExternalSyncMultiImageTicketLifecycleZeroLeak 验证多图 X 书签共用一张票据时每张图精确加减在途计数、零泄漏。
func TestP1ExternalSyncMultiImageTicketLifecycleZeroLeak(t *testing.T) {
	store := newTestLibraryStore(t)
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	ticket, err := store.BeginExternalImageTicket(context.Background())
	if err != nil {
		t.Fatalf("取票失败: %v", err)
	}
	batch := model.ExternalSyncBatch{
		Source: model.ExternalSourceXBookmark,
		Items: []model.ExternalSyncItem{
			{
				ExternalID: "9001#0",
				TweetID:    "9001",
				Kind:       "image",
				URL:        "https://x.com/demo/status/9001",
				Image:      &model.ExternalImageInput{FileName: "a.png", URL: "https://pbs.twimg.com/a.png", Bytes: pngBytes},
			},
			{
				ExternalID: "9001#1",
				TweetID:    "9001",
				Kind:       "image",
				URL:        "https://x.com/demo/status/9001",
				Image:      &model.ExternalImageInput{FileName: "b.png", URL: "https://pbs.twimg.com/b.png", Bytes: pngBytes},
			},
		},
	}

	p0, err := PrepareExternalSyncImage(context.Background(), ticket, batch.Items[0])
	if err != nil {
		t.Fatalf("第 1 张准备失败: %v", err)
	}
	p1, err := PrepareExternalSyncImage(context.Background(), ticket, batch.Items[1])
	if err != nil {
		t.Fatalf("第 2 张准备失败: %v", err)
	}
	if got := store.InFlightIngestCount(); got != 2 {
		t.Fatalf("两张图片均已落盘待提交，在途计数应为 2，实际 %d", got)
	}
	if out, err := store.SyncOneExternalXBookmark(context.Background(), batch, batch.Items[0], p0); err != nil || out != "inserted" {
		t.Fatalf("第 1 张提交失败: out=%s err=%v", out, err)
	}
	if got := store.InFlightIngestCount(); got != 1 {
		t.Fatalf("第 1 张提交后在途计数应降为 1，实际 %d", got)
	}
	if err := DiscardPreparedIngest(p1); err != nil {
		t.Fatalf("丢弃第 2 张失败: %v", err)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("丢弃第 2 张后在途计数应归 0，实际 %d", got)
	}
}

// TestP1RealCleanupFailurePreservesErrIngestCleanupChain 验证 B2 真实路径：
// removeResidual 与 workWith 过期路径真实清理失败时，ErrIngestCleanup 与 ErrIngestCanceled 错误链均不断开。
func TestP1RealCleanupFailurePreservesErrIngestCleanupChain(t *testing.T) {
	// 1. 真实 removeResidual 路径：只读父目录下的文件无法删除
	roDir := t.TempDir()
	target := filepath.Join(roDir, "locked.tmp")
	if err := os.WriteFile(target, []byte("residual"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })

	cause := fmt.Errorf("%w: 模拟取消", ErrIngestCanceled)
	rmErr := libfs.RemoveResidual(target, cause)
	if !errors.Is(rmErr, libfs.ErrIngestCleanup) || !errors.Is(rmErr, ErrIngestCanceled) {
		t.Fatalf("removeResidual 必须同时保留 ErrIngestCleanup 与原始取消错误链，实际: %v", rmErr)
	}

	// 2. 真实 workWith 过期放弃 + discardFiles 清理失败路径
	store := newTestLibraryStore(t)
	src := filepath.Join(t.TempDir(), "cleanup-fail.bin")
	if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	batch, jobs, err := store.BeginFileIngest([]string{src}, false)
	if err != nil {
		t.Fatal(err)
	}
	job := jobs[0]
	// 先模拟准备完成后落位于 files/，再锁死 files/ 权限，使 workWith 在 transition(Preparing->Ready) 失败后的 discardFiles 真实触发删除报错
	filesDir := store.CurrentLocation.FilesDirPath()
	placedPath := filepath.Join(filesDir, "orphan.bin")
	if err := os.WriteFile(placedPath, []byte("orphan"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filesDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filesDir, 0o755) })

	// 预先将 job 标为 abandoned，确保 workWith 进入过期放弃分支
	job.abandon()
	runner := &ingestRunner{
		job:    job,
		ticket: job.Ticket,
		ctx:    job.ctx,
		gate:   job.Ticket.gate,
		slot:   &ingestSlot{gate: job.Ticket.gate},
		ch:     make(chan ingestResult, 1),
	}
	runner.workWith(func(context.Context) (*PreparedIngest, error) {
		return &PreparedIngest{
			Ticket:       job.Ticket,
			Job:          job,
			Storage:      "managed",
			RelativePath: "files/orphan.bin",
			TargetPath:   placedPath,
			placed:       true,
		}, nil
	})
	_ = batch
	res := <-runner.ch
	if !errors.Is(res.err, libfs.ErrIngestCleanup) || !errors.Is(res.err, ErrIngestCanceled) {
		t.Fatalf("workWith 过期清理失败必须同时保留 ErrIngestCleanup 与 ErrIngestCanceled 错误链，实际: %v", res.err)
	}
}

// expiredAfterGuardCtx 用于精准覆盖「穿过 externalCommitGuard 后在 ingestWriteContext 过期」的第 413 行分支。
type expiredAfterGuardCtx struct {
	context.Context
	deadline time.Time
}

func (c expiredAfterGuardCtx) Deadline() (time.Time, bool) { return c.deadline, true }
func (c expiredAfterGuardCtx) Err() error                  { return nil }

// TestP1RealCommitExternalTimeoutPreservesCanceledChainNotDatabaseFatal 验证 B3 真实路径：
// 覆盖 externalCommitGuard 守卫后在 ingestWriteContext（第 413 行）过期的完整超时路径，确保不转成 ExternalErrorDatabase。
func TestP1RealCommitExternalTimeoutPreservesCanceledChainNotDatabaseFatal(t *testing.T) {
	store := newTestLibraryStore(t)
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	ticket, err := store.BeginExternalImageTicket(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	prep, err := PrepareExternalSyncImage(context.Background(), ticket, model.ExternalSyncItem{
		ExternalID: "timeout-real#0",
		TweetID:    "timeout-real",
		Kind:       "image",
		URL:        "https://x.com/demo/status/1",
		Image:      &model.ExternalImageInput{FileName: "t.png", URL: "https://pbs.twimg.com/t.png", Bytes: pngBytes},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 穿过第 395 行守卫后精准命中第 413 行 ingestWriteContext 超时分支，经完整 SyncOneExternalXBookmark 路径返回。
	afterGuardCtx := expiredAfterGuardCtx{
		Context:  context.Background(),
		deadline: time.Now().Add(-time.Second),
	}
	batch := model.ExternalSyncBatch{Source: model.ExternalSourceXBookmark}
	item := model.ExternalSyncItem{
		ExternalID: "timeout-real#0",
		TweetID:    "timeout-real",
		Kind:       "image",
		URL:        "https://x.com/demo/status/1",
		Image:      &model.ExternalImageInput{FileName: "t.png", URL: "https://pbs.twimg.com/t.png", Bytes: pngBytes},
	}
	outcome, commitErr := store.SyncOneExternalXBookmark(afterGuardCtx, batch, item, prep)
	if outcome != "failed" || commitErr == nil {
		t.Fatalf("已过期上下文必须返回 failed 与超时错误，实际 out=%s err=%v", outcome, commitErr)
	}
	if isFatalExternalDatabaseError(commitErr) {
		t.Fatalf("提交超时绝不可判成 fatal 数据库故障: %v", commitErr)
	}
	if !errors.Is(commitErr, ErrIngestCanceled) || !errors.Is(commitErr, context.DeadlineExceeded) {
		t.Fatalf("超时错误必须保留 ErrIngestCanceled 与 DeadlineExceeded 链，实际: %v", commitErr)
	}
	if got := store.InFlightIngestCount(); got != 0 {
		t.Fatalf("失败清理后在途计数应归 0，实际 %d", got)
	}
	if got := countDirEntries(t, store.CurrentLocation.FilesDirPath()); got != 0 {
		t.Fatalf("失败后 files/ 不应残留图片，实际 %d", got)
	}
}
