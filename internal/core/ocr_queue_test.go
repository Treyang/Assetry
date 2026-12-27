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

// s4PNGBytes 返回带 PNG 文件头的最小测试图（入库只做文件头嗅探，不需要真实像素）。
func s4PNGBytes() []byte {
	return []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
}

// stubOCRClient 是 OCRClient 的测试替身：记录每次请求，并按注入函数返回结果。
// 默认返回一条真实的 ready 正文；测试绝不需要真的起 Swift 子进程。
type stubOCRClient struct {
	mu    sync.Mutex
	calls []ocrhelper.OCRRequest
	runFn func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error)
}

func (c *stubOCRClient) Run(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
	c.mu.Lock()
	c.calls = append(c.calls, req)
	c.mu.Unlock()
	if c.runFn != nil {
		return c.runFn(ctx, req)
	}
	return ocrhelper.OCRHelperResult{Status: "ready", Text: "图中识别正文"}, nil
}

func (c *stubOCRClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *stubOCRClient) lastCall(t *testing.T) ocrhelper.OCRRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		t.Fatalf("替身 client 一次都没被调用")
	}
	return c.calls[len(c.calls)-1]
}

// setRunFn 替换替身返回值（手动重试后再成功的场景用）。
func (c *stubOCRClient) setRunFn(fn func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error)) {
	c.mu.Lock()
	c.runFn = fn
	c.mu.Unlock()
}

// runS4OCRWorkerOnce 模拟一个 worker 回合：领取任务 → 在 OCRContext 超时下跑 client → 回主线程落库。
func runS4OCRWorkerOnce(t *testing.T, store *LibraryStore) (OCRJob, bool) {
	t.Helper()
	job, ok, err := store.NextOCRJob()
	if err != nil {
		t.Fatalf("领取 OCR 任务失败: %v", err)
	}
	if !ok {
		return OCRJob{}, false
	}
	ctx, cancel := store.OCRContext()
	defer cancel()
	res, runErr := store.RunOCRJob(ctx, job)
	if err := store.CompleteOCR(job, res, runErr); err != nil {
		t.Fatalf("回写 OCR 结果失败: %v", err)
	}
	return job, true
}

// s4FindItem 按 id 从内存列表取条目（不存在时直接失败）。
func s4FindItem(t *testing.T, store *LibraryStore, id string) model.AssetItem {
	t.Helper()
	if item, ok := store.ItemByID(id); ok {
		return item
	}
	t.Fatalf("内存列表里找不到条目 %s", id)
	return model.AssetItem{}
}

// TestS4NextOCRJobClaimsOldestPendingImage 覆盖领取顺序、attempts 自增、绝对路径与 processing 落库。
func TestS4NextOCRJobClaimsOldestPendingImage(t *testing.T) {
	store := newTestLibraryStore(t)
	clock := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })

	var ingested []string
	for i := 0; i < 3; i++ {
		item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
		if item == nil {
			t.Fatalf("第 %d 张测试图入库失败: %s", i+1, banner(t, store))
		}
		if item.OCR.Kind != model.OCRStatusPending {
			t.Fatalf("新入库图片应为 pending: got %s", item.OCR.Kind)
		}
		ingested = append(ingested, item.ID)
		clock = clock.Add(time.Second)
	}
	// 非图片不入队
	note := store.IngestTextOrURL("这是一条纯文字笔记，不应进入 OCR 队列", false)
	if note == nil {
		t.Fatalf("文字条目入库失败: %s", banner(t, store))
	}
	if note.OCR.Kind != model.OCRStatusNotApplicable {
		t.Fatalf("非图片应为 not_applicable: got %s", note.OCR.Kind)
	}

	for _, wantID := range ingested {
		job, ok, err := store.NextOCRJob()
		if err != nil {
			t.Fatalf("领取任务失败: %v", err)
		}
		if !ok {
			t.Fatalf("仍有 pending 图片，却领不到任务（want %s）", wantID)
		}
		if job.ItemID != wantID {
			t.Fatalf("领取顺序应为 created_at 升序：got %s want %s", job.ItemID, wantID)
		}
		if job.Revision <= 0 {
			t.Fatalf("任务缺少条目版本: %+v", job)
		}
		if !filepath.IsAbs(job.AbsolutePath) {
			t.Fatalf("任务路径应为绝对路径: %q", job.AbsolutePath)
		}
		if _, statErr := os.Stat(job.AbsolutePath); statErr != nil {
			t.Fatalf("任务路径对应的图片不存在: %v", statErr)
		}
		wantPath := filepath.Join(store.CurrentLocation.FilesDirPath(), filepath.Base(job.AbsolutePath))
		if job.AbsolutePath != wantPath {
			t.Fatalf("任务路径应指向库内 files/: got %q want %q", job.AbsolutePath, wantPath)
		}

		dbID := parseDBID(job.ItemID)
		if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, dbID); got != string(model.OCRStatusProcessing) {
			t.Fatalf("领取后数据库状态应为 processing: got %q", got)
		}
		if got := queryInt(t, store, `SELECT ocr_attempts FROM items WHERE id = ?`, dbID); got != 1 {
			t.Fatalf("领取时应把 attempts 加 1: got %d want 1", got)
		}
	}

	// 全部 processing 后没有可领取任务，但待办计数仍包含 processing
	if _, ok, err := store.NextOCRJob(); err != nil || ok {
		t.Fatalf("没有 pending 后不应再派发任务: ok=%v err=%v", ok, err)
	}
	if got := store.PendingOCRCount(); got != 3 {
		t.Fatalf("PendingOCRCount 应统计 pending+processing: got %d want 3", got)
	}
}

// TestS4OCRQueueDoesNotHandOutProcessingJobs 覆盖队列侧的并发语义：
// 已派发的任务不会重复派发，在飞上限由 worker 池按 OCRMaxConcurrency 控制（processing 行数即真实在飞数）。
func TestS4OCRQueueDoesNotHandOutProcessingJobs(t *testing.T) {
	if OCRMaxConcurrency != 2 {
		t.Fatalf("契约锁定固定并发 2: got %d", OCRMaxConcurrency)
	}
	if OCRMaxAttempts != 2 {
		t.Fatalf("契约锁定首次 + 自动重试 1 次 = 2: got %d", OCRMaxAttempts)
	}

	store := newTestLibraryStore(t)
	clock := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })
	for i := 0; i < 3; i++ {
		if item := store.IngestImageBytes(s4PNGBytes(), ".png", false); item == nil {
			t.Fatalf("测试图入库失败: %s", banner(t, store))
		}
		clock = clock.Add(time.Second)
	}

	first, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("第一个任务领取失败: ok=%v err=%v", ok, err)
	}
	second, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("第二个任务领取失败: ok=%v err=%v", ok, err)
	}
	if first.ItemID == second.ItemID {
		t.Fatalf("同一任务被重复派发: %s", first.ItemID)
	}
	if got := store.PendingOCRCount(); got != 3 {
		t.Fatalf("两个在飞 + 一个 pending 应为 3: got %d", got)
	}

	// 完成第一个（ready），队列里仍有第二个在飞与第三个 pending
	if err := store.CompleteOCR(first, ocrhelper.OCRHelperResult{Status: "ready", Text: "第一张图的正文"}, nil); err != nil {
		t.Fatalf("回写第一个任务失败: %v", err)
	}
	if got := store.PendingOCRCount(); got != 2 {
		t.Fatalf("完成后待办应减少到 2（一个 processing + 一个 pending）: got %d", got)
	}
	third, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("完成后应能继续领取剩余 pending: ok=%v err=%v", ok, err)
	}
	if third.ItemID == first.ItemID || third.ItemID == second.ItemID {
		t.Fatalf("派发了已完成/在飞的任务: %s", third.ItemID)
	}
	// processing 的任务不能被再次领走
	if _, ok, err := store.NextOCRJob(); err != nil || ok {
		t.Fatalf("全部任务已在飞或完成时不应再派发: ok=%v err=%v", ok, err)
	}
}

// TestS4ReopenRequeuesInterruptedProcessing 覆盖重启：进程被杀后重开同一可写库，processing 回到 pending。
func TestS4ReopenRequeuesInterruptedProcessing(t *testing.T) {
	store := newTestLibraryStore(t)
	root := store.CurrentLocation.RootPath
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	// 领取后不写结果，模拟 worker 正在跑时进程被杀
	job, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(job.ItemID)); got != string(model.OCRStatusProcessing) {
		t.Fatalf("领取后应为 processing: got %q", got)
	}
	store.Close()

	reopened := NewLibraryStore()
	reopened.SetTrashService(newTempTrashService(t))
	t.Cleanup(func() { reopened.Close() })
	if !reopened.SelectDirectory(root, true) {
		t.Fatalf("重开同一库失败: %s", reopened.OnboardingErrorMessage)
	}

	if got := queryText(t, reopened, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(job.ItemID)); got != string(model.OCRStatusPending) {
		t.Fatalf("重开后应把 processing 复位为 pending: got %q", got)
	}
	// 中断的领取不算真实尝试：attempts 从 1 回退到 0，避免中断烧掉重试预算
	if got := queryInt(t, reopened, `SELECT ocr_attempts FROM items WHERE id = ?`, parseDBID(job.ItemID)); got != 0 {
		t.Fatalf("中断的领取应回退 attempts（1→0）: got %d want 0", got)
	}
	if reloaded := s4FindItem(t, reopened, job.ItemID); reloaded.OCR.Kind != model.OCRStatusPending {
		t.Fatalf("重开后内存条目也应为 pending: got %s", reloaded.OCR.Kind)
	}

	// 复位后能继续领取，attempts 从 0 累加到 1（首次真实尝试）
	next, ok, err := reopened.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("复位后领取失败: ok=%v err=%v", ok, err)
	}
	if next.ItemID != job.ItemID {
		t.Fatalf("复位后应领到同一条任务: got %s want %s", next.ItemID, job.ItemID)
	}
	if got := queryInt(t, reopened, `SELECT ocr_attempts FROM items WHERE id = ?`, parseDBID(job.ItemID)); got != 1 {
		t.Fatalf("重新领取后 attempts 应为 1（首次真实尝试）: got %d", got)
	}
}

// TestS4CompleteOCRSuccessAndNoText 覆盖 ready/no_text 两种成功结果与 ocr_text 落库。
func TestS4CompleteOCRSuccessAndNoText(t *testing.T) {
	store := newTestLibraryStore(t)
	clock := time.Date(2026, 11, 28, 11, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })

	withText := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	clock = clock.Add(time.Second)
	blank := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if withText == nil || blank == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}

	const ocrText = "图中识别正文：资产清单与版本号"
	stub := &stubOCRClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		if req.Path == withText.LocalFilePath {
			return ocrhelper.OCRHelperResult{Status: "ready", Text: ocrText}, nil
		}
		return ocrhelper.OCRHelperResult{Status: "no_text"}, nil
	}}
	store.SetOCRClient(stub)

	job, ok := runS4OCRWorkerOnce(t, store)
	if !ok {
		t.Fatalf("第一张图应可领取")
	}
	if job.ItemID != withText.ID {
		t.Fatalf("应按 created_at 升序先领第一张: got %s want %s", job.ItemID, withText.ID)
	}
	call := stub.lastCall(t)
	if call.Op != ocrhelper.OCROpOCR || call.Path != job.AbsolutePath {
		t.Fatalf("替身收到的请求不符合约定: %+v", call)
	}

	first := s4FindItem(t, store, withText.ID)
	if first.OCR.Kind != model.OCRStatusReady || first.OCR.Text != ocrText {
		t.Fatalf("ready 结果未写入: %+v", first.OCR)
	}
	if first.OCR.Error != "" || first.OCR.Attempts != 1 {
		t.Fatalf("ready 结果不应带错误，且 attempts=1: %+v", first.OCR)
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(withText.ID)); got != string(model.OCRStatusReady) {
		t.Fatalf("数据库状态应为 ready: got %q", got)
	}
	if got := queryText(t, store, `SELECT text FROM ocr_text WHERE item_id = ?`, parseDBID(withText.ID)); got != ocrText {
		t.Fatalf("ocr_text 未落真实正文: got %q", got)
	}

	job2, ok := runS4OCRWorkerOnce(t, store)
	if !ok {
		t.Fatalf("第二张图应可领取")
	}
	if job2.ItemID != blank.ID {
		t.Fatalf("第二张图顺序不符: got %s want %s", job2.ItemID, blank.ID)
	}
	second := s4FindItem(t, store, blank.ID)
	if second.OCR.Kind != model.OCRStatusNoText || second.OCR.Text != "" || second.OCR.Error != "" {
		t.Fatalf("no_text 结果不符合约定: %+v", second.OCR)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ?`, parseDBID(blank.ID)); n != 0 {
		t.Fatalf("无字条目不应写 ocr_text: got %d 行", n)
	}
}

// TestS4OCRFailureRetriesOnceThenFailedAndManualRetryResets 覆盖自动重试 1 次、第二次 failed、手动重试清零。
func TestS4OCRFailureRetriesOnceThenFailedAndManualRetryResets(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}

	stub := &stubOCRClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeDecodeFailed, Error: "无法解码图片内容"}, nil
	}}
	store.SetOCRClient(stub)

	// 第一次失败：自动回到 pending，错误留痕，attempts 保留
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("第一次应可领取")
	}
	afterFirst := s4FindItem(t, store, item.ID)
	if afterFirst.OCR.Kind != model.OCRStatusPending {
		t.Fatalf("首次失败应自动回到 pending 再试一次: got %s", afterFirst.OCR.Kind)
	}
	if afterFirst.OCR.Attempts != 1 {
		t.Fatalf("首次失败应保留真实尝试次数 1: got %d", afterFirst.OCR.Attempts)
	}
	if !strings.Contains(afterFirst.OCR.Error, ocrhelper.OCRCodeDecodeFailed) || !strings.Contains(afterFirst.OCR.Error, "无法解码图片内容") {
		t.Fatalf("首次失败应记录错误码与原因: %q", afterFirst.OCR.Error)
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("数据库里首次失败也应是 pending: got %q", got)
	}

	// 第二次失败：进入 failed
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("自动重试应能再次领取")
	}
	afterSecond := s4FindItem(t, store, item.ID)
	if afterSecond.OCR.Kind != model.OCRStatusFailed {
		t.Fatalf("第二次失败应进入 failed: got %s", afterSecond.OCR.Kind)
	}
	if afterSecond.OCR.Attempts != 2 {
		t.Fatalf("第二次失败 attempts 应为 2: got %d", afterSecond.OCR.Attempts)
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusFailed) {
		t.Fatalf("数据库里第二次失败应为 failed: got %q", got)
	}

	// 手动重试：attempts 清零并置 pending，错误清空
	if err := store.RetryOCR(item.ID); err != nil {
		t.Fatalf("手动重试失败: %v", err)
	}
	retried := s4FindItem(t, store, item.ID)
	if retried.OCR.Kind != model.OCRStatusPending || retried.OCR.Attempts != 0 || retried.OCR.Error != "" || retried.OCR.Text != "" {
		t.Fatalf("手动重试应清零 attempts、清空错误并置 pending: %+v", retried.OCR)
	}
	if got := queryInt(t, store, `SELECT ocr_attempts FROM items WHERE id = ?`, parseDBID(item.ID)); got != 0 {
		t.Fatalf("数据库 attempts 应清零: got %d", got)
	}

	// 修好 Helper 后重试成功：只算新一轮的 1 次尝试
	stub.setRunFn(func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		return ocrhelper.OCRHelperResult{Status: "ready", Text: "重试后识别到的正文"}, nil
	})
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("手动重试后应能领取")
	}
	recovered := s4FindItem(t, store, item.ID)
	if recovered.OCR.Kind != model.OCRStatusReady || recovered.OCR.Text != "重试后识别到的正文" {
		t.Fatalf("重试成功后应为 ready 且带真实正文: %+v", recovered.OCR)
	}
	if recovered.OCR.Attempts != 1 || recovered.OCR.Error != "" {
		t.Fatalf("新一轮尝试次数应为 1 且无错误: %+v", recovered.OCR)
	}
}

// TestS4OCRTimeoutIsReportedAndRetried 覆盖注入 10ms 超时：超时算失败并自动重试 1 次，第二次 failed(timeout)。
func TestS4OCRTimeoutIsReportedAndRetried(t *testing.T) {
	store := newTestLibraryStore(t)
	store.SetOCRTimeout(10 * time.Millisecond)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}

	var mu sync.Mutex
	var deadlines []bool
	store.SetOCRClient(&stubOCRClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		_, hasDeadline := ctx.Deadline()
		mu.Lock()
		deadlines = append(deadlines, hasDeadline)
		mu.Unlock()
		<-ctx.Done()
		return ocrhelper.OCRHelperResult{}, ctx.Err()
	}})

	start := time.Now()
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("第一次应可领取")
	}
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("自动重试应能再次领取")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("注入的 10ms 超时未生效，两轮耗时 %s", elapsed)
	}

	got := s4FindItem(t, store, item.ID)
	if got.OCR.Kind != model.OCRStatusFailed {
		t.Fatalf("两次超时后应 failed: got %s", got.OCR.Kind)
	}
	if got.OCR.Attempts != 2 {
		t.Fatalf("两次超时 attempts 应为 2: got %d", got.OCR.Attempts)
	}
	if !strings.Contains(got.OCR.Error, ocrhelper.OCRCodeTimeout) || !strings.Contains(got.OCR.Error, "超时") {
		t.Fatalf("失败信息应写明超时与错误码: %q", got.OCR.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(deadlines) != 2 || !deadlines[0] || !deadlines[1] {
		t.Fatalf("worker 的 context 必须带超时 deadline: %v", deadlines)
	}
}

// TestS4OCRHelperMissingMarksFailedIO 覆盖 Helper 缺失：解析失败 → failed(io)，修好后可重试成功。
func TestS4OCRHelperMissingMarksFailedIO(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	// 环境变量指向不存在的文件：走真实解析与真实 SwiftOCRHelperClient 的失败路径
	t.Setenv(ocrhelper.OCRHelperEnvVar, filepath.Join(t.TempDir(), "missing-ocr-helper"))
	store.SetOCRClient(ocrhelper.SwiftOCRHelperClient{})

	for round := 1; round <= 2; round++ {
		if _, ok := runS4OCRWorkerOnce(t, store); !ok {
			t.Fatalf("第 %d 轮应可领取", round)
		}
	}
	got := s4FindItem(t, store, item.ID)
	if got.OCR.Kind != model.OCRStatusFailed {
		t.Fatalf("Helper 缺失应 failed: got %s", got.OCR.Kind)
	}
	if !strings.Contains(got.OCR.Error, ocrhelper.OCRCodeIO) {
		t.Fatalf("Helper 缺失应记录 io 错误码: %q", got.OCR.Error)
	}
	if !strings.Contains(got.OCR.Error, ocrhelper.OCRHelperEnvVar) || !strings.Contains(got.OCR.Error, "未找到 OCR Helper") {
		t.Fatalf("失败信息应指向 Helper 路径解析问题: %q", got.OCR.Error)
	}

	// Helper 修好（这里用替身代表可用 Helper）后手动重试即可恢复，绝不写假 ready
	if err := store.RetryOCR(item.ID); err != nil {
		t.Fatalf("Helper 修好后手动重试失败: %v", err)
	}
	store.SetOCRClient(&stubOCRClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		return ocrhelper.OCRHelperResult{Status: "ready", Text: "Helper 恢复后识别到的正文"}, nil
	}})
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("重试应能领取")
	}
	recovered := s4FindItem(t, store, item.ID)
	if recovered.OCR.Kind != model.OCRStatusReady || recovered.OCR.Text != "Helper 恢复后识别到的正文" {
		t.Fatalf("恢复后应写入真实正文: %+v", recovered.OCR)
	}
}

// TestS4CompleteOCRDiscardsResultForDeletedItem 覆盖已删除条目的结果丢弃，且软删除行不永久卡在 processing。
func TestS4CompleteOCRDiscardsResultForDeletedItem(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	store.SetOCRClient(&stubOCRClient{})
	job, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	// worker 在飞时用户删除了这条记录
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除测试条目失败: outcome=%d %s", outcome, banner(t, store))
	}

	// 结果回来：静默丢弃，不写正文、不把状态写回 ready
	if err := store.CompleteOCR(job, ocrhelper.OCRHelperResult{Status: "ready", Text: "已删除条目的过期正文"}, nil); err != nil {
		t.Fatalf("已删除条目的结果应被丢弃而不是报错: %v", err)
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusPending) {
		t.Fatalf("软删除行应把遗留 processing 复位为 pending: got %q", got)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ?`, parseDBID(item.ID)); n != 0 {
		t.Fatalf("已删除条目不应写入 OCR 正文: got %d 行", n)
	}
	if got := queryText(t, store, `SELECT ocr_error FROM items WHERE id = ?`, parseDBID(item.ID)); got != "" {
		t.Fatalf("复位 pending 时应清空错误信息: got %q", got)
	}

	// 撤回后条目可重新识别并拿到真实正文（不会永久卡在识别中）
	if restored := store.UndoLastDelete(); restored == nil {
		t.Fatalf("撤回已删除条目失败: %s", banner(t, store))
	}
	if _, ok := runS4OCRWorkerOnce(t, store); !ok {
		t.Fatalf("撤回后应能重新领取 OCR 任务")
	}
	restoredItem := s4FindItem(t, store, item.ID)
	if restoredItem.OCR.Kind != model.OCRStatusReady || restoredItem.OCR.Text != "图中识别正文" {
		t.Fatalf("撤回后重新识别应写入真实正文: %+v", restoredItem.OCR)
	}
}

// TestS4CompleteOCRDropsStaleRevisionResult 覆盖条目在识别期间被编辑：结果丢弃并重新排队，不永久卡在 processing。
func TestS4CompleteOCRDropsStaleRevisionResult(t *testing.T) {
	store := newTestLibraryStore(t)
	clock := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return clock })
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	job, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}

	// 识字过程中用户改了备注（条目版本变化）
	clock = clock.Add(2 * time.Second)
	store.UpdateNote(item.ID, "识别期间补的备注")
	if afterEdit := s4FindItem(t, store, item.ID); afterEdit.UpdatedAt.UnixMilli() == job.Revision {
		t.Fatalf("测试前提不成立：编辑后条目版本未变化")
	}

	// 过期结果丢弃：不写正文，条目回到 pending 等下一轮
	if err := store.CompleteOCR(job, ocrhelper.OCRHelperResult{Status: "ready", Text: "旧版本的过期正文"}, nil); err != nil {
		t.Fatalf("版本已变的过期结果应被丢弃而不是报错: %v", err)
	}
	stale := s4FindItem(t, store, item.ID)
	if stale.OCR.Kind != model.OCRStatusPending {
		t.Fatalf("丢弃过期结果后应回到 pending: got %s", stale.OCR.Kind)
	}
	if stale.OCR.Text != "" {
		t.Fatalf("过期正文不能被写入: %q", stale.OCR.Text)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ?`, parseDBID(item.ID)); n != 0 {
		t.Fatalf("过期正文不应写进 ocr_text: got %d 行", n)
	}

	// 重新领取后拿到新版本任务，正常完成
	clock = clock.Add(2 * time.Second)
	next, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("重新领取失败: ok=%v err=%v", ok, err)
	}
	if next.Revision == job.Revision {
		t.Fatalf("重新领取后的条目版本应已更新: %d", next.Revision)
	}
	if err := store.CompleteOCR(next, ocrhelper.OCRHelperResult{Status: "ready", Text: "新版本正文"}, nil); err != nil {
		t.Fatalf("新版本结果写入失败: %v", err)
	}
	final := s4FindItem(t, store, item.ID)
	if final.OCR.Kind != model.OCRStatusReady || final.OCR.Text != "新版本正文" {
		t.Fatalf("新版本结果应正常写入: %+v", final.OCR)
	}
}

// TestS4OCRQueueBlocksReadOnlyLibrary 覆盖只读库拦截：领取、重试、回写与复位都不得写库。
func TestS4OCRQueueBlocksReadOnlyLibrary(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	job, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}

	store.IsLibraryReadOnly = true
	defer func() { store.IsLibraryReadOnly = false }()

	if _, _, err := store.NextOCRJob(); err == nil {
		t.Fatalf("只读库不应派发新任务")
	}
	if err := store.CompleteOCR(job, ocrhelper.OCRHelperResult{Status: "ready", Text: "只读库不该写入的正文"}, nil); err == nil {
		t.Fatalf("只读库回写 OCR 结果应报错")
	}
	if got := queryText(t, store, `SELECT ocr_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(model.OCRStatusProcessing) {
		t.Fatalf("只读库拦截后状态不得变化: got %q", got)
	}
	if n := queryInt(t, store, `SELECT COUNT(*) FROM ocr_text WHERE item_id = ?`, parseDBID(item.ID)); n != 0 {
		t.Fatalf("只读库不得写入 OCR 正文: got %d 行", n)
	}
	if err := store.RetryOCR(item.ID); err == nil {
		t.Fatalf("只读库手动重试应报错")
	}
	if err := store.ResetInterruptedOCR(); err == nil {
		t.Fatalf("只读库复位队列应报错")
	}
}

// TestS4InterruptedClaimDoesNotBurnRetryBudget 是审查 B1 的回归：
// 领取后被中断（进程被杀/切库）→ 重开复位 → 第一次真实失败必须回 pending（自动重试），
// 不能因为中断时已把 attempts 烧到 2 而直接 failed。
func TestS4InterruptedClaimDoesNotBurnRetryBudget(t *testing.T) {
	store := newTestLibraryStore(t)
	root := store.CurrentLocation.RootPath
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", banner(t, store))
	}
	// 第一次领取后不写结果，模拟识别中途进程被杀
	if _, ok, err := store.NextOCRJob(); err != nil || !ok {
		t.Fatalf("首次领取失败: ok=%v err=%v", ok, err)
	}
	store.Close()

	reopened := NewLibraryStore()
	reopened.SetTrashService(newTempTrashService(t))
	t.Cleanup(func() { reopened.Close() })
	if !reopened.SelectDirectory(root, true) {
		t.Fatalf("重开同一库失败: %s", reopened.OnboardingErrorMessage)
	}

	// 重开后 helper 真实失败一次
	reopened.SetOCRClient(&stubOCRClient{runFn: func(ctx context.Context, req ocrhelper.OCRRequest) (ocrhelper.OCRHelperResult, error) {
		return ocrhelper.OCRHelperResult{Status: "error", Code: ocrhelper.OCRCodeDecodeFailed, Error: "图片损坏"}, nil
	}})
	if _, ok := runS4OCRWorkerOnce(t, reopened); !ok {
		t.Fatalf("重开后应能领取任务")
	}
	got := s4FindItem(t, reopened, item.ID)
	if got.OCR.Kind != model.OCRStatusPending {
		t.Fatalf("中断后第一次真实失败应自动回 pending（享受重试），而不是直接 failed: got %s", got.OCR.Kind)
	}

	// 第二次再失败才进 failed
	if _, ok := runS4OCRWorkerOnce(t, reopened); !ok {
		t.Fatalf("自动重试应能再次领取")
	}
	got = s4FindItem(t, reopened, item.ID)
	if got.OCR.Kind != model.OCRStatusFailed {
		t.Fatalf("第二次失败应进入 failed: got %s", got.OCR.Kind)
	}
}

func TestCompleteOCRNoSnapshotRebuildAndLazyHydration(t *testing.T) {
	store := m5OpenHubStore(t)
	mount := m5AddWritableMount(t, store, "OCR按需加载挂载")
	imgName := "lazy-ocr.png"
	if err := os.WriteFile(filepath.Join(mount.RootPath, imgName), s4PNGBytes(), 0o644); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}
	if _, err := store.ReconcileMount(mount.UID); err != nil {
		t.Fatalf("扫描挂载失败: %v", err)
	}
	snapBefore := store.MediaSnapshot()
	revBefore := store.ReadRevision()

	job, ok, err := store.NextOCRJob()
	if err != nil || !ok {
		t.Fatalf("NextOCRJob 失败: ok=%v err=%v", ok, err)
	}
	const ocrBody = "建筑热工节能负荷预测专项正文 9981"
	if err := store.CompleteOCR(job, ocrhelper.OCRHelperResult{Status: "ready", Text: ocrBody}, nil); err != nil {
		t.Fatalf("CompleteOCR 失败: %v", err)
	}
	if store.ReadRevision() != revBefore {
		t.Fatalf("CompleteOCR 不应推进 ReadRevision: before=%d after=%d", revBefore, store.ReadRevision())
	}
	if store.MediaSnapshot() != snapBefore {
		t.Fatal("CompleteOCR 不应触发 MediaSnapshot 重建")
	}
	// baseItems 中不应常驻原始 OCR 长文本
	view, ok := store.ItemViewByID(job.ItemID)
	if !ok || view.OCR.Kind != model.OCRStatusReady || view.OCR.Text != "" {
		t.Fatalf("baseItems 不应常驻 OCR 正文: ok=%v ocr=%+v", ok, view.OCR)
	}
	// ItemByID 与 FTS 搜索必须准确返回 OCR 正文
	hydrated, ok := store.ItemByID(job.ItemID)
	if !ok || hydrated.OCR.Text != ocrBody {
		t.Fatalf("ItemByID 按需加载 OCR 失败: ok=%v got=%q", ok, hydrated.OCR.Text)
	}
	hits := store.FilterItems(model.ItemQuery{Text: "9981"})
	if len(hits) != 1 || hits[0].ID != job.ItemID || hits[0].OCR.Text != ocrBody {
		t.Fatalf("FTS 检索 OCR 正文失败: %+v", hits)
	}
	// 编辑标题后，FTS 仍必须保留 OCR 正文
	store.UpdateTitle(job.ItemID, "改名后的节能图")
	hitsAfterEdit := store.FilterItemsView(model.ItemQuery{Text: "9981"})
	if len(hitsAfterEdit) != 1 || hitsAfterEdit[0].ID != job.ItemID {
		t.Fatalf("编辑标题后 FTS 丢失了 OCR 正文: %+v", hitsAfterEdit)
	}
}
