package core

import (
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
	calls []OCRRequest
	runFn func(ctx context.Context, req OCRRequest) (OCRHelperResult, error)
}

func (c *s5ThumbClient) Run(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
	c.mu.Lock()
	c.calls = append(c.calls, req)
	fn := c.runFn
	c.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	if err := os.WriteFile(req.Out, s5JPEGBytes(), 0o644); err != nil {
		return OCRHelperResult{}, err
	}
	return OCRHelperResult{Status: "ready"}, nil
}

func (c *s5ThumbClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

func (c *s5ThumbClient) lastCall(t *testing.T) OCRRequest {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		t.Fatalf("缩略图替身 client 一次都没被调用")
	}
	return c.calls[len(c.calls)-1]
}

func (c *s5ThumbClient) setRunFn(fn func(ctx context.Context, req OCRRequest) (OCRHelperResult, error)) {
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
		t.Fatalf("in_place 收容失败: %s", store.MainBannerToast)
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
			t.Fatalf("第 %d 张测试图入库失败: %s", i+1, store.MainBannerToast)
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
		t.Fatalf("文字条目入库失败: %s", store.MainBannerToast)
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
		if claimed.ThumbStatus != OCRStatusProcessing {
			t.Fatalf("领取后内存状态应为 processing: got %q", claimed.ThumbStatus)
		}
		if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(wantID)); got != string(OCRStatusProcessing) {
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
		if it.ThumbStatus != OCRStatusNotApplicable || it.ThumbPath != "" {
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
			t.Fatalf("第 %d 张测试图入库失败: %s", i+1, store.MainBannerToast)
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
	if got := queryInt(t, store, `SELECT COUNT(*) FROM items WHERE thumb_status = ?`, string(OCRStatusProcessing)); got != 2 {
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
		t.Fatalf("测试图入库失败: %s", store.MainBannerToast)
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
	if req.Op != OCROpThumb || req.Path != job.AbsolutePath || req.Out != job.OutPath {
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
	if done.ThumbStatus != OCRStatusReady {
		t.Fatalf("成功后内存状态应为 ready: got %q", done.ThumbStatus)
	}
	if done.ThumbPath != finalPath {
		t.Fatalf("成功后应给出缩略图展示路径: got %q want %q", done.ThumbPath, finalPath)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusReady) {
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
		t.Fatalf("测试图入库失败: %s", store.MainBannerToast)
	}
	store.SetThumbClient(&s5ThumbClient{runFn: func(ctx context.Context, req OCRRequest) (OCRHelperResult, error) {
		// Helper 失败时不产出任何文件
		return OCRHelperResult{Status: "error", Code: OCRCodeDecodeFailed, Error: "图片损坏"}, nil
	}})

	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("首次应能领取")
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != OCRStatusPending {
		t.Fatalf("首次失败应自动回 pending 重试: got %q", got)
	}
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("自动重试应能再次领取")
	}
	failed := s4FindItem(t, store, item.ID)
	if failed.ThumbStatus != OCRStatusFailed {
		t.Fatalf("第二次失败应进入 failed: got %q", failed.ThumbStatus)
	}
	if failed.ThumbPath != "" {
		t.Fatalf("failed 条目不应给出缩略图路径: %q", failed.ThumbPath)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusFailed) {
		t.Fatalf("数据库状态应为 failed: got %q", got)
	}
	if !strings.Contains(store.MainBannerToast, "缩略图生成失败") {
		t.Fatalf("最终失败应如实提示原因: %q", store.MainBannerToast)
	}

	// 手动重试：预算清零，下一轮失败仍先回 pending
	if err := store.RetryThumb(item.ID); err != nil {
		t.Fatalf("手动重试缩略图失败: %v", err)
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != OCRStatusPending {
		t.Fatalf("手动重试后应回到 pending: got %q", got)
	}
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("手动重试后应能领取")
	}
	if got := s4FindItem(t, store, item.ID).ThumbStatus; got != OCRStatusPending {
		t.Fatalf("手动重试后的首次失败应回 pending（预算已清零）: got %q", got)
	}

	// Helper 修好后一次成功
	store.SetThumbClient(&s5ThumbClient{})
	if _, ok := runS5ThumbWorkerOnce(t, store); !ok {
		t.Fatalf("恢复后应能领取")
	}
	recovered := s4FindItem(t, store, item.ID)
	if recovered.ThumbStatus != OCRStatusReady {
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
		t.Fatalf("测试图入库失败: %s", store.MainBannerToast)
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

	if got := queryText(t, reopened, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusPending) {
		t.Fatalf("重开后遗留 processing 应复位为 pending: got %q", got)
	}
	if got := s4FindItem(t, reopened, item.ID).ThumbStatus; got != OCRStatusPending {
		t.Fatalf("重开后内存状态应为 pending: got %q", got)
	}
	reopened.SetThumbClient(&s5ThumbClient{})
	if _, ok := runS5ThumbWorkerOnce(t, reopened); !ok {
		t.Fatalf("重开后应能重新领取缩略图任务")
	}
	if got := s4FindItem(t, reopened, item.ID).ThumbStatus; got != OCRStatusReady {
		t.Fatalf("重开后重新生成应 ready: got %q", got)
	}
}

// TestS5CompleteThumbDiscardsDeletedItemResult 覆盖已删除条目：结果丢弃、中转文件清理、软删除行不卡在 processing。
func TestS5CompleteThumbDiscardsDeletedItemResult(t *testing.T) {
	store := newTestLibraryStore(t)
	item := store.IngestImageBytes(s4PNGBytes(), ".png", false)
	if item == nil {
		t.Fatalf("测试图入库失败: %s", store.MainBannerToast)
	}
	store.SetThumbClient(&s5ThumbClient{})
	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("领取任务失败: ok=%v err=%v", ok, err)
	}
	// worker 在飞时用户删除了这条记录
	if outcome := store.DeleteItem(item.ID); outcome != DeletePerformed {
		t.Fatalf("删除测试条目失败: outcome=%d %s", outcome, store.MainBannerToast)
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
	if err := store.CompleteThumb(job, OCRHelperResult{Status: "ready"}, nil); err != nil {
		t.Fatalf("已删除条目的结果应被丢弃而不是报错: %v", err)
	}
	if _, statErr := os.Stat(job.OutPath); !os.IsNotExist(statErr) {
		t.Fatalf("已删除条目的中转文件应被清理: %v", statErr)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusPending) {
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
		t.Fatalf("测试图入库失败: %s", store.MainBannerToast)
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
	if err := store.CompleteThumb(job, OCRHelperResult{Status: "ready"}, nil); err == nil {
		t.Fatalf("只读库回写缩略图结果应报错")
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusProcessing) {
		t.Fatalf("只读库拦截后状态不得变化: got %q", got)
	}
	if err := store.RetryThumb(item.ID); err == nil {
		t.Fatalf("只读库手动重试应报错")
	}
	if err := store.ResetInterruptedThumb(); err == nil {
		t.Fatalf("只读库复位队列应报错")
	}
}
