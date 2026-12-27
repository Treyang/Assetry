package core

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// s5JPEGBytes 是缩略图替身写出的伪 JPEG 内容（Go 侧只校验非空，不解码）。
func s5JPEGBytes() []byte {
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 'S', '5', 'J', 'P', 'E', 'G'}
}

// s5ThumbClient 是缩略图 Helper 的测试替身：默认把 s5JPEGBytes 写进 req.Out 并返回 ready。
// 测试绝不需要真的起 Swift 子进程，也不 mock core 内部状态。
type s5ThumbClient struct {
	mu    sync.Mutex
	calls []ocrhelper.OCRRequest
	runFn func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error)
}

func (c *s5ThumbClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	c.mu.Lock()
	c.calls = append(c.calls, req)
	fn := c.runFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	if err := os.WriteFile(req.Out, s5JPEGBytes(), 0o644); err != nil {
		return ocrhelper.OCRHelperResult{}, err
	}
	return ocrhelper.OCRHelperResult{Status: "ready"}, nil
}

func (c *s5ThumbClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *s5ThumbClient) lastCall(t *testing.T) ocrhelper.OCRRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		t.Fatalf("缩略图替身 client 一次都没被调用")
	}
	return c.calls[len(c.calls)-1]
}

func (c *s5ThumbClient) setRunFn(fn func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error)) {
	c.mu.Lock()
	c.runFn = fn
	c.mu.Unlock()
}

// runS5ThumbWorkerOnce 模拟一个 worker 回合：领取任务 → 在 ThumbContext 超时下跑 client → 回主线程落库。
func runS5ThumbWorkerOnce(t *testing.T, store *LibraryStore) (ThumbJob, bool) {
	t.Helper()
	job, ok, err := store.NextThumbJob()
	if err != nil {
		t.Fatalf("领取缩略图任务失败: %v", err)
	}
	if !ok {
		return ThumbJob{}, false
	}
	ctx, cancel := store.ThumbContext()
	defer cancel()
	res, runErr := store.RunThumbJob(ctx, job)
	if err := store.CompleteThumb(job, res, runErr); err != nil {
		t.Fatalf("回写缩略图结果失败: %v", err)
	}
	return job, true
}

// s5IngestInPlaceFile 在库根写一个文件并以 in_place 方式收容（返回条目 id 与绝对路径）。
func s5IngestInPlaceFile(t *testing.T, store *LibraryStore, relPath string, data []byte) string {
	t.Helper()
	abs := filepath.Join(store.CurrentLocation.RootPath, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}
	created := store.IngestFiles([]string{abs}, false)
	if len(created) != 1 {
		t.Fatalf("in_place 收容失败: %s", banner(t, store))
	}
	if created[0].Storage != "in_place" {
		t.Fatalf("库内文件应为 in_place: got %q", created[0].Storage)
	}
	return created[0].ID
}

// TestS5NextThumbJobClaimsPendingFiles 覆盖领取顺序、适用范围（managed + in_place，排除 link/note）、
// 中转输出路径与 processing 落库。
func TestS5NextThumbJobClaimsPendingFiles(t *testing.T) {
	store := newTestLibraryStore(t)
	clock := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })
	loc := *store.CurrentLocation

	var wantIDs []string
	for i := 0; i < 2; i++ {
		item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
		if item == nil {
			t.Fatalf("第 %d 张测试图入库失败: %s", i+1, banner(t, store))
		}
		wantIDs = append(wantIDs, item.ID)
		clock = clock.Add(time.Second)
	}
	inPlaceID := s5IngestInPlaceFile(t, store, "原地笔记.md", []byte("占位正文"))
	wantIDs = append(wantIDs, inPlaceID)
	clock = clock.Add(time.Second)

	// link / note 不在缩略图范围内：队列不派发，重读后装饰为 not_applicable
	note := store.IngestTextOrURL("这条纯文字笔记不应进入缩略图队列", false)
	if note == nil {
		t.Fatalf("文字条目入库失败: %s", banner(t, store))
	}
	clock = clock.Add(time.Second)

	for _, wantID := range wantIDs {
		job, ok, err := store.NextThumbJob()
		if err != nil {
			t.Fatalf("领取缩略图任务失败: %v", err)
		}
		if !ok {
			t.Fatalf("仍有待生成缩略图的条目，却领不到任务（want %s）", wantID)
		}
		if job.ItemID != wantID {
			t.Fatalf("领取顺序应为 created_at 升序：got %s want %s", job.ItemID, wantID)
		}
		if job.Revision <= 0 {
			t.Fatalf("任务缺少条目版本: %+v", job)
		}
		wantOut := filepath.Join(loc.ThumbsDirPath(), wantID+".jpg.tmp")
		if job.OutPath != wantOut {
			t.Fatalf("中转输出路径错误: got %q want %q", job.OutPath, wantOut)
		}
		if !strings.HasPrefix(job.AbsolutePath, loc.RootPath) {
			t.Fatalf("原文件路径应落在库内: %q", job.AbsolutePath)
		}
		if _, statErr := os.Stat(job.AbsolutePath); statErr != nil {
			t.Fatalf("任务指向的原文件不存在: %v", statErr)
		}

		claimed := s4FindItem(t, store, wantID)
		if claimed.ThumbStatus != model.OCRStatusProcessing {
			t.Fatalf("领取后内存状态应为 processing: got %q", claimed.ThumbStatus)
		}
		if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(wantID)); got != string(model.OCRStatusProcessing) {
			t.Fatalf("领取后数据库状态应为 processing: got %q", got)
		}
	}

	if _, ok, err := store.NextThumbJob(); err != nil || ok {
		t.Fatalf("没有待生成条目时不应再派发任务: ok=%v err=%v", ok, err)
	}

	// 从库里重读：link/note 这类不落文件的条目装饰为 not_applicable（不贡献缩略图队列）
	reloaded, err := store.loadItems()
	if err != nil {
		t.Fatalf("重读条目失败: %v", err)
	}
	found := false
	for _, it := range reloaded {
		if it.ID != note.ID {
			continue
		}
		found = true
		if it.ThumbStatus != model.OCRStatusNotApplicable || it.ThumbPath != "" {
			t.Fatalf("非文件条目应为 not_applicable 且无缩略图路径: %+v", it)
		}
	}
	if !found {
		t.Fatalf("重读后找不到文字条目 %s", note.ID)
	}
}

// TestS5ThumbQueueMarksClaimedItemsProcessing 覆盖并发领取：每条 pending 只被领取一次，processing 计数与内存一致。
func TestS5ThumbQueueMarksClaimedItemsProcessing(t *testing.T) {
	store := newTestLibraryStore(t)
	for i := 0; i < 3; i++ {
		if item := store.IngestImageBytes(s4PNGBytes(), ".png", false); item == nil {
			t.Fatalf("第 %d 张测试图入库失败: %s", i+1, banner(t, store))
		}
	}
	if got := store.PendingThumbCount(); got != 3 {
		t.Fatalf("pending+processing 计数应为 3: got %d", got)
	}

	first, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("首次领取失败: ok=%v err=%v", ok, err)
	}
	second, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("第二次领取失败: ok=%v err=%v", ok, err)
	}
	if first.ItemID == second.ItemID {
		t.Fatalf("同一条目被重复领取: %s", first.ItemID)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE thumb_status = ?`, string(model.OCRStatusProcessing)); got != 2 {
		t.Fatalf("数据库中 processing 条目数应为 2: got %d", got)
	}
	// 并发上限由 UI 调度控制；队列本身不再派发已领取的条目，这里验证第三次领取拿到最后一条
	third, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("第三次领取失败: ok=%v err=%v", ok, err)
	}
	ids := map[string]bool{first.ItemID: true, second.ItemID: true, third.ItemID: true}
	if len(ids) != 3 {
		t.Fatalf("三次领取应拿到三个不同条目: %v", ids)
	}
	if _, ok, err := store.NextThumbJob(); err != nil || ok {
		t.Fatalf("全部领取后不应再派发任务: ok=%v err=%v", ok, err)
	}
}

// TestS5CompleteThumbPromotesTmpToFinal 覆盖成功路径：Helper 写的 .tmp 被原子改名为 <id>.jpg，库与内存都记为 ready。
func TestS5CompleteThumbPromotesTmpToFinal(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	client := &s5ThumbClient{}
	store.SetThumbClient(client)

	job, ok := runS5ThumbWorkerOnce(t, store)
	if !ok {
		t.Fatalf("应能领取缩略图任务")
	}
	if client.callCount() != 1 {
		t.Fatalf("Helper 应被调用 1 次: got %d", client.callCount())
	}
	req := client.lastCall(t)
	if req.Op != ocrhelper.OCROpThumb || req.Path != job.AbsolutePath || req.Out != job.OutPath {
		t.Fatalf("Helper 请求不符合契约: %+v", req)
	}

	finalPath := strings.TrimSuffix(job.OutPath, ".tmp")
	if finalPath != filepath.Join(store.CurrentLocation.ThumbsDirPath(), item.ID+".jpg") {
		t.Fatalf("缩略图正式路径错误: %q", finalPath)
	}
	if _, err := os.Stat(job.OutPath); !os.IsNotExist(err) {
		t.Fatalf("中转 .tmp 文件应已消失: %v", err)
	}
	written, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("正式缩略图未落位: %v", err)
	}
	if string(written) != string(s5JPEGBytes()) {
		t.Fatalf("缩略图内容与 Helper 输出不一致: %q", written)
	}

	done := s4FindItem(t, store, item.ID)
	if done.ThumbStatus != model.OCRStatusReady {
		t.Fatalf("成功后内存状态应为 ready: got %q", done.ThumbStatus)
	}
	if done.ThumbPath != finalPath {
		t.Fatalf("成功后应给出缩略图展示路径: got %q want %q", done.ThumbPath, finalPath)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusReady) {
		t.Fatalf("成功后数据库状态应为 ready: got %q", got)
	}
	if got := store.PendingThumbCount(); got != 0 {
		t.Fatalf("完成后队列应为空: got %d", got)
	}
}

// TestS5ThumbFailureRetriesOnceThenFailed 覆盖失败策略：首次失败自动回 pending，第二次 failed；
// 手动重试清零预算后可再享受一次自动重试。
func TestS5ThumbFailureRetriesOnceThenFailed(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	store.SetThumbClient(&s5ThumbClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		// Helper 失败时不产出任何文件
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeDecodeFailed, Error: "图片损坏"}, nil
	}})

	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("首次应能领取")
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != model.OCRStatusPending {
		t.Fatalf("首次失败应自动回 pending 重试: got %q", got)
	}
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("自动重试应能再次领取")
	}
	failed := s4FindItem(t, store, item.ID)
	if failed.ThumbStatus != model.OCRStatusFailed {
		t.Fatalf("第二次失败应进入 failed: got %q", failed.ThumbStatus)
	}
	if failed.ThumbPath != "" {
		t.Fatalf("failed 条目不应给出缩略图路径: %q", failed.ThumbPath)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusFailed) {
		t.Fatalf("数据库状态应为 failed: got %q", got)
	}
	if !strings.Contains(banner(t, store), "缩略图生成失败") {
		t.Fatalf("最终失败应如实提示原因: %q", banner(t, store))
	}

	// 手动重试：预算清零，下一轮失败仍先回 pending
	if err := store.RetryThumb(item.ID); err != nil {
		t.Fatalf("手动重试缩略图失败: %v", err)
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != model.OCRStatusPending {
		t.Fatalf("手动重试后应回到 pending: got %q", got)
	}
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("手动重试后应能领取")
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != model.OCRStatusPending {
		t.Fatalf("手动重试后的首次失败应回 pending（预算已清零）: got %q", got)
	}

	// Helper 修好后一次成功
	store.SetThumbClient(&s5ThumbClient{})
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("恢复后应能领取")
	}
	recovered := s4FindItem(t, store, item.ID)
	if recovered.ThumbStatus != model.OCRStatusReady {
		t.Fatalf("Helper 恢复后应 ready: got %q", recovered.ThumbStatus)
	}
	if _, err := os.Stat(recovered.ThumbPath); err != nil {
		t.Fatalf("ready 条目的缩略图文件必须真实存在: %v", err)
	}
}

// TestS5InterruptedThumbClaimResetsToPending 覆盖进程被杀：重开库后遗留 processing 复位为 pending 并可重新领取。
func TestS5InterruptedThumbClaimResetsToPending(t *testing.T) {
	store := newTestLibraryStore(t)
	root := store.CurrentLocation.RootPath
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	if _, ok, err := store.NextThumbJob(); err != nil || !ok {
		t.Fatalf("首次领取失败: ok=%v err=%v", ok, err)
	}
	store.Close()

	reopened := NewLibraryStore()
	reopened.SetTrashService(newTempTrashService(t))
	t.Cleanup(func() { reopened.Close() })
	if !reopened.SelectDirectory(root, true) {
		t.Fatalf("重开同一库失败: %s", reopened.OnboardingErrorMessage)
	}

	if got := queryText(t, reopened, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("重开后遗留 processing 应复位为 pending: got %q", got)
	}
	if got := s4FindItem(t, reopened, item.ID).ThumbStatus; got != model.OCRStatusPending {
		t.Fatalf("重开后内存状态应为 pending: got %q", got)
	}
	reopened.SetThumbClient(&s5ThumbClient{})
	if _, ok := runS5ThumbWorkerOnce(t, reopened); !ok {
		t.Fatalf("重开后应能重新领取缩略图任务")
	}
	if got := s4FindItem(t, reopened, item.ID).ThumbStatus; got != model.OCRStatusReady {
		t.Fatalf("重开后重新生成应 ready: got %q", got)
	}
}

// TestS5CompleteThumbDiscardsDeletedItemResult 覆盖已删除条目：结果丢弃、中转文件清理、软删除行不卡在 processing。
func TestS5CompleteThumbDiscardsDeletedItemResult(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	store.SetThumbClient(&s5ThumbClient{})
	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	// worker 在飞时用户删除了这条记录
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除测试条目失败: outcome=%d %s", outcome, banner(t, store))
	}
	// 替身按正常路径写出 .tmp，再让结果回来
	ctx, cancel := store.ThumbContext()
	defer cancel()
	if _, err := store.RunThumbJob(ctx, job); err != nil {
		t.Fatalf("替身生成缩略图失败: %v", err)
	}
	if _, statErr := os.Stat(job.OutPath); statErr != nil {
		t.Fatalf("测试前提不成立：替身应已写出中转文件: %v", statErr)
	}
	if err := store.CompleteThumb(job, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
		t.Fatalf("已删除条目的结果应被丢弃而不是报错: %v", err)
	}
	if _, statErr := os.Stat(job.OutPath); !os.IsNotExist(statErr) {
		t.Fatalf("已删除条目的中转文件应被清理: %v", statErr)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("软删除行应把遗留 processing 复位为 pending: got %q", got)
	}
	finalPath := strings.TrimSuffix(job.OutPath, ".tmp")
	if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
		t.Fatalf("已删除条目不应落位缩略图: %v", statErr)
	}
}

// TestS5ThumbQueueBlocksReadOnlyLibrary 覆盖只读库拦截：领取、重试、回写与复位都不得写库。
func TestS5ThumbQueueBlocksReadOnlyLibrary(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}

	store.IsLibraryReadOnly = true
	defer func() { store.IsLibraryReadOnly = false }()

	if _, _, err := store.NextThumbJob(); err == nil {
		t.Fatalf("只读库不应派发新缩略图任务")
	}
	if err := store.CompleteThumb(job, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err == nil {
		t.Fatalf("只读库回写缩略图结果应报错")
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusProcessing) {
		t.Fatalf("只读库拦截后状态不得变化: got %q", got)
	}
	if err := store.RetryThumb(item.ID); err == nil {
		t.Fatalf("只读库手动重试应报错")
	}
	if err := store.ResetInterruptedThumb(); err == nil {
		t.Fatalf("只读库复位队列应报错")
	}
}

// s5ExecSQL 在测试库上直接执行一条 SQL（用于构造真实数据库侧故障与边界状态）。
func s5ExecSQL(t *testing.T, store *LibraryStore, sqlText string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := store.db.Execute(ctx, sqlText, args...); err != nil {
		t.Fatalf("执行测试 SQL 失败: %v（%s）", err, sqlText)
	}
}

// TestS5CompleteThumbFallsBackToPendingWhenReadyWriteFails 覆盖 B2：
// Helper 成功、.tmp 已原子改名为正式文件，但写 thumb_status='ready' 失败时，
// 条目必须回退 pending 而不是永久停在 processing（NextThumbJob 只领 pending，停住就永远救不回来）。
// 故障注入用真实 SQLite 触发器让「写 ready」这一步必然失败，不靠打桩替换 core 逻辑。
func TestS5CompleteThumbFallsBackToPendingWhenReadyWriteFails(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	store.SetThumbClient(&s5ThumbClient{})

	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.ThumbContext()
	if _, err := store.RunThumbJob(ctx, job); err != nil {
		cancel()
		t.Fatalf("替身生成缩略图失败: %v", err)
	}
	cancel()

	s5ExecSQL(t, store, `CREATE TRIGGER s5_block_thumb_ready BEFORE UPDATE OF thumb_status ON items
WHEN NEW.thumb_status = 'ready'
BEGIN SELECT RAISE(ABORT, '测试注入：写 ready 失败'); END`)

	completeErr := store.CompleteThumb(job, ocrhelper.OCRHelperResult{Status: "ready"}, nil)
	if completeErr == nil {
		t.Fatalf("写 ready 失败时必须如实返回错误，不能假装成功")
	}
	if !strings.Contains(completeErr.Error(), "回退 pending") {
		t.Fatalf("错误信息应说明已回退 pending: %v", completeErr)
	}

	// 前提成立：文件确实已改名为正式缩略图（故障发生在写库这一步，不是改名这一步）
	finalPath := strings.TrimSuffix(job.OutPath, ".tmp")
	if _, statErr := os.Stat(finalPath); statErr != nil {
		t.Fatalf("测试前提不成立：缩略图应已落位: %v", statErr)
	}

	// 关键断言：不卡 processing，数据库与内存都回到 pending
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("写 ready 失败后应回退 pending，实际数据库状态 %q", got)
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != model.OCRStatusPending {
		t.Fatalf("写 ready 失败后内存状态应回退 pending: got %q", got)
	}
	if got := s4FindItem(t, store, item.ID).ThumbPath; got != "" {
		t.Fatalf("pending 条目不应展示缩略图: %q", got)
	}

	// 队列能把这条重新捞回来（不卡死的最终判据）
	retryJob, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("回退 pending 的条目必须能被重新领取: ok=%v err=%v", ok, err)
	}
	if retryJob.ItemID != item.ID {
		t.Fatalf("应重新领到同一条目: got %s want %s", retryJob.ItemID, item.ID)
	}

	// 数据库恢复后走完整成功路径：重新领取到的这条任务应当能正常完成
	s5ExecSQL(t, store, `DROP TRIGGER s5_block_thumb_ready`)
	ctx2, cancel2 := store.ThumbContext()
	res, runErr := store.RunThumbJob(ctx2, retryJob)
	cancel2()
	if runErr != nil {
		t.Fatalf("替身第二次生成缩略图失败: %v", runErr)
	}
	if err := store.CompleteThumb(retryJob, res, runErr); err != nil {
		t.Fatalf("数据库恢复后回写缩略图结果应成功: %v", err)
	}
	done := s4FindItem(t, store, item.ID)
	if done.ThumbStatus != model.OCRStatusReady {
		t.Fatalf("数据库恢复后应 ready: got %q", done.ThumbStatus)
	}
	if _, err := os.Stat(done.ThumbPath); err != nil {
		t.Fatalf("ready 条目的缩略图文件必须真实存在: %v", err)
	}
}

// TestS5ResetInterruptedThumbCoversAllProcessingRows 覆盖 B2 兜底网：
// 复位 SQL 不得有任何漏网分支——软删除行、非适用条目（link/note）等任何写着 processing 的行都要收回 pending。
func TestS5ResetInterruptedThumbCoversAllProcessingRows(t *testing.T) {
	store := newTestLibraryStore(t)
	image := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if image == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	note := store.IngestTextOrURL("这条文字条目理论上永远不该进入缩略图队列", false)
	if note == nil {
		t.Fatalf("文字条目入库失败: %s", banner(t, store))
	}
	softDeleted := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if softDeleted == nil {
		t.Fatalf("第二张测试图入库失败: %s", banner(t, store))
	}

	// 用真实领取制造一条正常的 processing
	if _, ok, err := store.NextThumbJob(); err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	// 另外构造两种「万一真的卡住」的边界态：非适用条目的 processing、软删除行的 processing
	s5ExecSQL(t, store, `UPDATE items SET thumb_status = ? WHERE id = ?`, string(model.OCRStatusProcessing), parseDBID(note.ID))
	if outcome := store.DeleteItem(softDeleted.ID); outcome != DeletePerformed {
		t.Fatalf("删除测试条目失败: outcome=%d %s", outcome, banner(t, store))
	}
	s5ExecSQL(t, store, `UPDATE items SET thumb_status = ? WHERE id = ?`, string(model.OCRStatusProcessing), parseDBID(softDeleted.ID))

	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE thumb_status = ?`, string(model.OCRStatusProcessing)); got != 3 {
		t.Fatalf("测试前提不成立：应有 3 条 processing，实际 %d", got)
	}

	if err := store.ResetInterruptedThumb(); err != nil {
		t.Fatalf("重置遗留缩略图任务失败: %v", err)
	}
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE thumb_status = ?`, string(model.OCRStatusProcessing)); got != 0 {
		t.Fatalf("复位后不得残留任何 processing 行: got %d", got)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(softDeleted.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("软删除行也要复位为 pending（撤回后才能重新生成）: got %q", got)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(note.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("非适用条目的残留 processing 也要收回 pending: got %q", got)
	}
	if got := s4FindItem(t, store, image.ID).ThumbStatus; got != model.OCRStatusPending {
		t.Fatalf("内存状态也要同步为 pending: got %q", got)
	}
	// 复位后队列能把图片重新领回来
	if _, ok, err := store.NextThumbJob(); err != nil || !ok {
		t.Fatalf("复位后应能重新领取缩略图任务: ok=%v err=%v", ok, err)
	}
}

// TestS5StaleThumbResultDiscardedAfterSameMillisecondContentChange 覆盖 B3：
// 缩略图在飞期间，同一毫秒内条目内容被识别为多次变化——毫秒时间戳完全一样，
// 旧任务的结果必须按版本号判定为过期而丢弃，绝不把旧内容的缩略图写成新条目的 ready。
func TestS5StaleThumbResultDiscardedAfterSameMillisecondContentChange(t *testing.T) {
	store := newTestLibraryStore(t)
	// 固定时钟：所有写路径拿到的 updated_at 都是同一毫秒，专门复现「毫秒粒度无法区分」的场景
	frozen := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return frozen })
	loc := *store.CurrentLocation
	id := s5IngestInPlaceFile(t, store, "旧内容.png", s4PNGBytes())
	abs := filepath.Join(loc.RootPath, "旧内容.png")
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}

	// 第一轮领取：这次任务基于「旧内容」
	jobOld, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("首轮领取失败: ok=%v err=%v", ok, err)
	}
	if jobOld.Revision <= 0 {
		t.Fatalf("任务版本号必须是真实分配过的正数: %+v", jobOld)
	}
	// 模拟 Helper 基于旧内容写出中转文件
	if err := os.WriteFile(jobOld.OutPath, []byte("OLD-THUMB"), 0o644); err != nil {
		t.Fatalf("写入旧内容中转文件失败: %v", err)
	}

	// 同一毫秒内两次外部改写 + 两次对账（updated_at 毫秒不变）
	for _, extra := range []string{"-v2-content", "-v3-content"} {
		if err := os.WriteFile(abs, append(s4PNGBytes(), []byte(extra)...), 0o644); err != nil {
			t.Fatalf("改写测试文件失败: %v", err)
		}
		if _, err := store.Reconcile(); err != nil {
			t.Fatalf("内容变化对账失败: %v", err)
		}
	}
	if got := queryInt(t, store, `SELECT updated_at FROM items WHERE id = ?`, parseDBID(id)); got != frozen.UnixMilli() {
		t.Fatalf("测试前提不成立：updated_at 应仍是同一毫秒 %d，实际 %d", frozen.UnixMilli(), got)
	}

	// 新内容重新领取：版本号必须严格变大（毫秒时间戳做不到这一点）
	jobNew, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("新内容应能重新领取缩略图任务: ok=%v err=%v", ok, err)
	}
	if jobNew.Revision == jobOld.Revision {
		t.Fatalf("内容变化后必须拿到新版本号: 旧 %d 新 %d", jobOld.Revision, jobNew.Revision)
	}
	if err := os.WriteFile(jobNew.OutPath, []byte("NEW-THUMB"), 0o644); err != nil {
		t.Fatalf("写入新内容中转文件失败: %v", err)
	}

	// 旧任务结果回传：必须被丢弃（不写 ready、不动状态、不覆盖新任务的中转文件）
	if err := store.CompleteThumb(jobOld, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
		t.Fatalf("过期结果应被安静丢弃而不是报错: %v", err)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(id)); got != string(model.OCRStatusProcessing) {
		t.Fatalf("过期结果不得改写状态（新任务仍在飞）: got %q", got)
	}
	finalPath := strings.TrimSuffix(jobNew.OutPath, ".tmp")
	if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
		t.Fatalf("旧任务结果不得落位成正式缩略图: %v", statErr)
	}
	if data, readErr := os.ReadFile(jobNew.OutPath); readErr != nil || string(data) != "NEW-THUMB" {
		t.Fatalf("旧任务不得删掉新任务的中转文件: data=%q err=%v", data, readErr)
	}

	// 新任务结果正常落位：缩略图内容必须是新内容生成的那张
	if err := store.CompleteThumb(jobNew, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
		t.Fatalf("新任务结果回写失败: %v", err)
	}
	done := s4FindItem(t, store, id)
	if done.ThumbStatus != model.OCRStatusReady {
		t.Fatalf("新任务完成后应 ready: got %q", done.ThumbStatus)
	}
	data, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("正式缩略图未落位: %v", err)
	}
	if string(data) != "NEW-THUMB" {
		t.Fatalf("最终缩略图必须来自新内容，实际 %q", data)
	}
}

// TestS5ThumbRevisionAdvancesOnRenameAndRelink 覆盖版本号触发点：
// 改名与重连都会换掉条目指向的文件，缩略图版本号必须前进（旧任务结果作废）。
func TestS5ThumbRevisionAdvancesOnRenameAndRelink(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	id := s5IngestInPlaceFile(t, store, "原名.png", s4PNGBytes())
	if res, err := store.Reconcile(); err != nil || res != (ReconcileResult{}) {
		t.Fatalf("基线对账应无变更: res=%+v err=%v", res, err)
	}
	before := store.itemRevision(id)
	if before <= 0 {
		t.Fatalf("入库后条目必须有正版本号: got %d", before)
	}

	if err := os.Rename(filepath.Join(loc.RootPath, "原名.png"), filepath.Join(loc.RootPath, "新名.png")); err != nil {
		t.Fatalf("改名测试文件失败: %v", err)
	}
	if res, err := store.Reconcile(); err != nil || res.Renamed != 1 {
		t.Fatalf("改名对账应识别 1 条改名: res=%+v err=%v", res, err)
	}
	afterRename := store.itemRevision(id)
	if afterRename <= before {
		t.Fatalf("改名后版本号必须前进: before=%d after=%d", before, afterRename)
	}

	relinkTarget := filepath.Join(loc.RootPath, "重连目标.png")
	if err := os.WriteFile(relinkTarget, s4PNGBytes(), 0o644); err != nil {
		t.Fatalf("写入重连目标文件失败: %v", err)
	}
	if !store.RelinkMissingFile(id, relinkTarget) {
		t.Fatalf("重连失败: %s", banner(t, store))
	}
	if afterRelink := store.itemRevision(id); afterRelink <= afterRename {
		t.Fatalf("重连后版本号必须前进: before=%d after=%d", afterRename, afterRelink)
	}
}

// TestS5ThumbResultFromPreviousClaimDiscarded 覆盖版本号作为「领取令牌」的语义：
// 条目被复位后重新领取，即使内容没变（版本号以外的字段完全一样），上一次领取的结果回传也必须被丢弃。
func TestS5ThumbResultFromPreviousClaimDiscarded(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}

	jobOld, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("首轮领取失败: ok=%v err=%v", ok, err)
	}
	if err := os.WriteFile(jobOld.OutPath, []byte("OLD-CLAIM"), 0o644); err != nil {
		t.Fatalf("写入旧领取的中转文件失败: %v", err)
	}

	// 模拟重开库时的复位 + 重新领取（内容没变，updated_at 也没变）
	if err := store.ResetInterruptedThumb(); err != nil {
		t.Fatalf("复位缩略图队列失败: %v", err)
	}
	jobNew, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("复位后重新领取失败: ok=%v err=%v", ok, err)
	}
	if jobNew.Revision == jobOld.Revision {
		t.Fatalf("重新领取必须拿到新版本号/令牌: 旧 %d 新 %d", jobOld.Revision, jobNew.Revision)
	}
	if err := os.WriteFile(jobNew.OutPath, []byte("NEW-CLAIM"), 0o644); err != nil {
		t.Fatalf("写入新领取的中转文件失败: %v", err)
	}

	if err := store.CompleteThumb(jobOld, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
		t.Fatalf("上一次领取的结果应被安静丢弃: %v", err)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusProcessing) {
		t.Fatalf("上一次领取的结果不得改写当前在飞任务的状态: got %q", got)
	}
	finalPath := strings.TrimSuffix(jobNew.OutPath, ".tmp")
	if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
		t.Fatalf("上一次领取的结果不得落位: %v", statErr)
	}

	if err := store.CompleteThumb(jobNew, ocrhelper.OCRHelperResult{Status: "ready"}, nil); err != nil {
		t.Fatalf("当前领取的结果回写失败: %v", err)
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != model.OCRStatusReady {
		t.Fatalf("当前领取完成后应 ready: got %q", got)
	}
	data, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("正式缩略图未落位: %v", err)
	}
	if string(data) != "NEW-CLAIM" {
		t.Fatalf("最终缩略图必须来自当前领取，实际 %q", data)
	}
}

// s5MediaEntryForUID 在当前媒体快照中按 UID 找条目（大小写不敏感），找不到直接失败。
func s5MediaEntryForUID(t *testing.T, store *LibraryStore, uid string) MediaEntry {
	t.Helper()
	snap := store.MediaSnapshot()
	if snap == nil || !snap.HubMode {
		t.Fatalf("测试前提不成立：需要 Hub 模式媒体快照，实际 %+v", snap)
	}
	for _, entry := range snap.ByUID {
		if strings.EqualFold(entry.UID, uid) {
			return entry
		}
	}
	t.Fatalf("媒体快照中找不到条目 %s", uid)
	return MediaEntry{}
}

// TestS5CompleteThumbBumpsMediaVersionBeforeReady 覆盖 021 方案 3A 的版本号修复：
// claimThumbJob 只升过一次版本（processing），CompleteThumb 写 ready 时必须再升一级，
// 且 setItemThumbStatus 触发的快照发布要带上新版本号——否则前端 ?v= 不变，
// 会继续拿着 processing 阶段那版的回落原图（还会被永久缓存）。
// 本测试用 Hub 模式库真实走 NextThumbJob → RunThumbJob → CompleteThumb 全程。
func TestS5CompleteThumbBumpsMediaVersionBeforeReady(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "021缩略图版本挂载")
	imgName := "版本图.png"
	if err := os.WriteFile(filepath.Join(mount.RootPath, imgName), s4PNGBytes(), 0o644); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}
	if _, err := store.ReconcileMount(mount.UID); err != nil {
		t.Fatalf("扫描挂载失败: %v", err)
	}
	var item model.AssetItem
	for _, it := range store.Items() {
		if it.RelativePath == imgName {
			item = it
			break
		}
	}
	if item.ID == "" {
		t.Fatalf("扫描后应有测试图片条目（%s）", imgName)
	}
	store.SetThumbClient(&s5ThumbClient{})

	// 领取：processing 阶段的版本号就是领取令牌那一级。
	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("领取缩略图任务失败: ok=%v err=%v", ok, err)
	}
	if job.ItemID != item.ID {
		t.Fatalf("应领到测试图片任务: got %s want %s", job.ItemID, item.ID)
	}
	processing := s4FindItem(t, store, item.ID)
	if processing.ThumbStatus != model.OCRStatusProcessing {
		t.Fatalf("领取后应为 processing: got %q", processing.ThumbStatus)
	}
	processingVersion := store.ItemMediaVersion(processing)
	if processingVersion != job.Revision {
		t.Fatalf("测试前提不成立：processing 版本 %d 应等于领取令牌 %d", processingVersion, job.Revision)
	}
	// 注：processing 阶段快照是在 claim 的 bump 之前发布的，Version 可能是
	// UpdatedAt 毫秒兜底值，不拿它当基线；基线用实时的 ItemMediaVersion（领取令牌那一级）。
	if entry := s5MediaEntryForUID(t, store, item.UID); entry.ThumbPath != "" {
		t.Fatalf("processing 阶段快照不应有缩略图路径: %q", entry.ThumbPath)
	}

	// 完整完成：生成 → 落位 → 写 ready。
	ctx, cancel := store.ThumbContext()
	res, runErr := store.RunThumbJob(ctx, job)
	cancel()
	if runErr != nil {
		t.Fatalf("替身生成缩略图失败: %v", runErr)
	}
	if err := store.CompleteThumb(job, res, runErr); err != nil {
		t.Fatalf("回写缩略图结果失败: %v", err)
	}

	// 图已落位、状态与路径正确。
	finalPath := strings.TrimSuffix(job.OutPath, ".tmp")
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("正式缩略图未落位: %v", err)
	}
	ready := s4FindItem(t, store, item.ID)
	if ready.ThumbStatus != model.OCRStatusReady {
		t.Fatalf("完成后应 ready: got %q", ready.ThumbStatus)
	}
	if ready.ThumbPath != finalPath {
		t.Fatalf("完成后 ThumbPath 应指向正式缩略图: got %q want %q", ready.ThumbPath, finalPath)
	}

	// 版本必须严格高于 processing 阶段（修复前这里会与 processingVersion 相等）。
	readyVersion := store.ItemMediaVersion(ready)
	if readyVersion <= processingVersion {
		t.Fatalf("写 ready 后版本号必须再升一级: processing=%d ready=%d", processingVersion, readyVersion)
	}
	entry := s5MediaEntryForUID(t, store, item.UID)
	if entry.Version != readyVersion {
		t.Fatalf("快照版本必须跟上新版本号: snapshot=%d ready=%d", entry.Version, readyVersion)
	}
	if entry.Version <= processingVersion {
		t.Fatalf("快照版本必须高于 processing 阶段: processing=%d snapshot=%d", processingVersion, entry.Version)
	}
	if entry.ThumbPath != finalPath {
		t.Fatalf("快照必须带正式缩略图路径: got %q want %q", entry.ThumbPath, finalPath)
	}
}

func TestThumbStatusTransitionsDoNotInvalidateSearchCacheOrRevision(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "缩略图免雪崩挂载")
	imgName := "no-storm.png"
	if err := os.WriteFile(filepath.Join(mount.RootPath, imgName), s4PNGBytes(), 0o644); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}
	if _, err := store.ReconcileMount(mount.UID); err != nil {
		t.Fatalf("扫描挂载失败: %v", err)
	}
	store.SetThumbClient(&s5ThumbClient{})

	// 预热搜索缓存、组索引与媒体快照
	_ = store.ReadGroupsView()
	_ = store.FilterItemsView(model.ItemQuery{Text: "no-storm"})
	revBefore := store.ReadRevision()
	groupRevBefore := store.groupIndexRev
	idxRevBefore := store.indexBuiltRev
	if len(store.searchCache) == 0 {
		t.Fatal("测试前提不成立：searchCache 应已预热")
	}

	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("NextThumbJob 失败: ok=%v err=%v", ok, err)
	}
	if store.ReadRevision() != revBefore {
		t.Fatalf("NextThumbJob 不应推进 ReadRevision: before=%d after=%d", revBefore, store.ReadRevision())
	}
	if len(store.searchCache) == 0 {
		t.Fatal("NextThumbJob 不应清空 searchCache")
	}

	ctx, cancel := store.ThumbContext()
	res, runErr := store.RunThumbJob(ctx, job)
	cancel()
	if runErr != nil {
		t.Fatalf("RunThumbJob 失败: %v", runErr)
	}
	if err := store.CompleteThumb(job, res, runErr); err != nil {
		t.Fatalf("CompleteThumb 失败: %v", err)
	}

	if store.ReadRevision() != revBefore {
		t.Fatalf("CompleteThumb 不应推进 ReadRevision: before=%d after=%d", revBefore, store.ReadRevision())
	}
	if store.groupIndexRev != groupRevBefore || store.indexBuiltRev != idxRevBefore {
		t.Fatalf("CompleteThumb 不应失效组索引或条目索引: groupRev=%d/%d idxRev=%d/%d", store.groupIndexRev, groupRevBefore, store.indexBuiltRev, idxRevBefore)
	}
	if len(store.searchCache) == 0 {
		t.Fatal("CompleteThumb 不应清空 searchCache")
	}

	// 增量快照必须带出最新的 ThumbPath 与 Version
	item, ok := store.ItemByID(job.ItemID)
	if !ok || item.ThumbStatus != model.OCRStatusReady || item.ThumbPath == "" {
		t.Fatalf("完成后条目状态异常: ok=%v item=%+v", ok, item)
	}
	entry := s5MediaEntryForUID(t, store, item.UID)
	if entry.ThumbPath != item.ThumbPath || entry.Version != store.ItemMediaVersion(item) {
		t.Fatalf("增量快照未更新: entry=%+v wantPath=%q wantVer=%d", entry, item.ThumbPath, store.ItemMediaVersion(item))
	}
	// 组缓存原地同步应生效
	g, gok := store.GroupForItem(item.ID)
	if !gok || g.Cover.ThumbStatus != model.OCRStatusReady || g.Cover.ThumbPath != item.ThumbPath {
		t.Fatalf("组缓存未同步缩略图状态: ok=%v cover=%+v", gok, g.Cover)
	}
}
