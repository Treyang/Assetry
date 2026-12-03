package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// s5PosterJPEGBytes 是视频帖封面图替身返回的伪 JPEG 内容（核心层只校验非空，不解码）。
func s5PosterJPEGBytes() []byte {
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 'P', 'O', 'S', 'T', 'E', 'R'}
}

// posterFetchRecorder 是 PosterFetchFunc 的测试替身：记录每次请求，并按注入函数返回结果。
type posterFetchRecorder struct {
	mu    sync.Mutex
	calls []posterFetchCall
	runFn func(ctx context.Context, posterURL, referer string) ([]byte, error)
}

// posterFetchCall 是一次封面图下载请求的入参快照。
type posterFetchCall struct {
	posterURL string
	referer   string
}

func (r *posterFetchRecorder) fetch(ctx context.Context, posterURL, referer string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, posterFetchCall{posterURL: posterURL, referer: referer})
	fn := r.runFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, posterURL, referer)
	}
	return s5PosterJPEGBytes(), nil
}

func (r *posterFetchRecorder) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *posterFetchRecorder) lastCall(t *testing.T) posterFetchCall {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		t.Fatalf("封面图下载器一次都没被调用")
	}
	return r.calls[len(r.calls)-1]
}

// syncVideoTweetForTest 真实同步一条视频帖（kind=link，带 poster_url），返回刚落库的条目。
func syncVideoTweetForTest(t *testing.T, store *LibraryStore, tweetID, posterURL string) AssetItem {
	t.Helper()
	report, err := store.SyncExternalXBookmarks(ExternalSyncBatch{
		Source: ExternalSourceXBookmark,
		Items: []ExternalSyncItem{{
			ExternalID: tweetID + "#0",
			TweetID:    tweetID,
			Kind:       "link",
			Name:       "X-video-" + tweetID,
			Note:       "视频推文备注",
			Text:       "视频推文正文",
			URL:        "https://x.com/foo/status/" + tweetID,
			MediaType:  "video",
			PosterURL:  posterURL,
			VideoURL:   "https://video.twimg.com/a.mp4",
			MediaItems: []ExternalMediaItem{{Type: "video", PosterURL: posterURL, VideoURL: "https://video.twimg.com/a.mp4"}},
		}},
	})
	if err != nil {
		t.Fatalf("同步视频帖失败: %v", err)
	}
	if report.Inserted != 1 || report.Failed != 0 {
		t.Fatalf("同步结果不符: %+v", report)
	}
	for _, item := range store.Items() {
		if item.ExternalID == tweetID+"#0" {
			return item
		}
	}
	t.Fatalf("同步后找不到视频帖条目 %s", tweetID)
	return AssetItem{}
}

// countDirEntries 统计目录下的条目数（目录不存在视为 0）。
func countDirEntries(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("读取目录 %s 失败: %v", dir, err)
	}
	return len(entries)
}

// TestThumbPosterFetchesVideoCoverIntoThumbs 覆盖视频帖 poster_url 轻封面图的完整链路：
// 领取任务 → 下载 → 原子写 .tmp → CompleteThumb 改名成 .jpg → 状态与展示路径 → 重开库仍生效。
// 同时确认 files/ 一个文件都没多（封面只进 .assetry/thumbs/），对账不受污染。
func TestThumbPosterFetchesVideoCoverIntoThumbs(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	item := syncVideoTweetForTest(t, store, "222", "https://pbs.twimg.com/poster.jpg")

	if item.Kind != AssetKindLink {
		t.Fatalf("视频帖应为 link 条目: %q", item.Kind)
	}
	if item.ThumbStatus != OCRStatusPending {
		t.Fatalf("带 poster_url 的视频帖应排队缩略图: got %q", item.ThumbStatus)
	}
	if item.ExternalPosterURL != "https://pbs.twimg.com/poster.jpg" {
		t.Fatalf("封面图地址未回填: %q", item.ExternalPosterURL)
	}
	if !thumbApplicable(item) {
		t.Fatalf("带封面图地址的视频帖应在缩略图适用范围内")
	}
	filesBefore := countDirEntries(t, loc.FilesDirPath())

	fetcher := &posterFetchRecorder{}
	store.SetPosterFetcher(fetcher.fetch)

	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("应领取到视频帖封面图任务: ok=%v err=%v", ok, err)
	}
	if job.ItemID != item.ID {
		t.Fatalf("任务条目不符: got %s want %s", job.ItemID, item.ID)
	}
	if job.PosterURL != "https://pbs.twimg.com/poster.jpg" {
		t.Fatalf("任务缺少封面图地址: %+v", job)
	}
	if job.PosterReferer != "https://x.com/foo/status/222" {
		t.Fatalf("任务应带上帖子原始地址作为 Referer: %q", job.PosterReferer)
	}
	if job.AbsolutePath != "" {
		t.Fatalf("封面图任务不应带本地原文件路径: %q", job.AbsolutePath)
	}
	wantStaging := filepath.Join(loc.ThumbsDirPath(), item.ID+".jpg.tmp")
	if job.OutPath != wantStaging {
		t.Fatalf("封面图中转路径不符: got %q want %q", job.OutPath, wantStaging)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusProcessing) {
		t.Fatalf("领取后数据库状态应为 processing: got %q", got)
	}

	ctx, cancel := store.ThumbContext()
	defer cancel()
	res, runErr := store.RunThumbJob(ctx, job)
	if runErr != nil {
		t.Fatalf("下载封面图失败: %v", runErr)
	}
	if strings.TrimSpace(res.Status) != "ready" {
		t.Fatalf("封面图任务结果状态不符: %+v", res)
	}
	call := fetcher.lastCall(t)
	if call.posterURL != "https://pbs.twimg.com/poster.jpg" || call.referer != "https://x.com/foo/status/222" {
		t.Fatalf("下载器入参不符: %+v", call)
	}
	staged, err := os.ReadFile(wantStaging)
	if err != nil {
		t.Fatalf("应写出 .jpg.tmp 中转文件: %v", err)
	}
	if !bytes.Equal(staged, s5PosterJPEGBytes()) {
		t.Fatalf("中转文件内容不符")
	}

	if err := store.CompleteThumb(job, res, runErr); err != nil {
		t.Fatalf("回写封面图结果失败: %v", err)
	}
	finalPath := filepath.Join(loc.ThumbsDirPath(), item.ID+".jpg")
	finalBytes, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("封面图应落位到 thumbs: %v", err)
	}
	if !bytes.Equal(finalBytes, s5PosterJPEGBytes()) {
		t.Fatalf("落位后的封面图内容不符")
	}
	if _, err := os.Stat(wantStaging); !os.IsNotExist(err) {
		t.Fatalf(".jpg.tmp 应已改名为正式文件: %v", err)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusReady) {
		t.Fatalf("完成后数据库状态应为 ready: got %q", got)
	}

	ready := s4FindItem(t, store, item.ID)
	if ready.ThumbStatus != OCRStatusReady || ready.ThumbPath != finalPath {
		t.Fatalf("完成后内存条目应展示缩略图: status=%q path=%q", ready.ThumbStatus, ready.ThumbPath)
	}
	if filesAfter := countDirEntries(t, loc.FilesDirPath()); filesAfter != filesBefore {
		t.Fatalf("封面图绝不能写进 files/：before=%d after=%d", filesBefore, filesAfter)
	}
	if got := store.PendingThumbCount(); got != 0 {
		t.Fatalf("完成后缩略图队列应为空: got %d", got)
	}
	if _, ok, err := store.NextThumbJob(); err != nil || ok {
		t.Fatalf("没有待生成条目时不应再派发任务: ok=%v err=%v", ok, err)
	}

	// 重开库：thumb_status 与展示路径都来自库里的事实，不能只在当前进程内存里生效
	root := loc.RootPath
	store.Close()
	reopened := NewLibraryStore()
	reopened.SetClock(func() time.Time { return time.Now() })
	reopened.SetTrashService(newTempTrashService(t))
	reopened.SetNotifier(newRecordNotifier())
	if !reopened.SelectDirectory(root, false) {
		t.Fatalf("重开测试库失败: %s", reopened.OnboardingErrorMessage)
	}
	t.Cleanup(func() { reopened.Close() })
	reloaded := s4FindItem(t, reopened, item.ID)
	if reloaded.ThumbStatus != OCRStatusReady || reloaded.ThumbPath != finalPath {
		t.Fatalf("重开库后应保留封面图缩略图: status=%q path=%q", reloaded.ThumbStatus, reloaded.ThumbPath)
	}
}

// TestThumbPosterFailureFallsBackGracefully 覆盖封面图下载失败：首次回 pending 自动重试，
// 第二次 failed；全程不写 thumbs 与 files/，原标题与帖子内容原样保留。
func TestThumbPosterFailureFallsBackGracefully(t *testing.T) {
	store := newTestLibraryStore(t)
	loc := *store.CurrentLocation
	item := syncVideoTweetForTest(t, store, "333", "https://pbs.twimg.com/missing.jpg")

	fetcher := &posterFetchRecorder{runFn: func(ctx context.Context, posterURL, referer string) ([]byte, error) {
		return nil, errors.New("模拟：对方返回 HTTP 404")
	}}
	store.SetPosterFetcher(fetcher.fetch)

	runOnce := func() {
		t.Helper()
		job, ok, err := store.NextThumbJob()
		if err != nil || !ok {
			t.Fatalf("应领取到封面图任务: ok=%v err=%v", ok, err)
		}
		ctx, cancel := store.ThumbContext()
		defer cancel()
		res, runErr := store.RunThumbJob(ctx, job)
		if runErr == nil {
			t.Fatalf("下载器报错时应返回错误")
		}
		if err := store.CompleteThumb(job, res, runErr); err != nil {
			t.Fatalf("失败回写不应返回错误: %v", err)
		}
	}

	runOnce()
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusPending) {
		t.Fatalf("首次失败应回 pending 自动重试: got %q", got)
	}
	runOnce()
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusFailed) {
		t.Fatalf("第二次失败应进入 failed: got %q", got)
	}
	if _, ok, err := store.NextThumbJob(); err != nil || ok {
		t.Fatalf("failed 条目不应再被领取: ok=%v err=%v", ok, err)
	}
	if got := fetcher.callCount(); got != 2 {
		t.Fatalf("应恰好尝试下载 2 次: got %d", got)
	}
	if _, err := os.Stat(filepath.Join(loc.ThumbsDirPath(), item.ID+".jpg")); !os.IsNotExist(err) {
		t.Fatalf("失败时不应留下正式缩略图: %v", err)
	}
	if _, err := os.Stat(filepath.Join(loc.ThumbsDirPath(), item.ID+".jpg.tmp")); !os.IsNotExist(err) {
		t.Fatalf("失败时应清掉 .jpg.tmp 中转文件: %v", err)
	}
	if filesAfter := countDirEntries(t, loc.FilesDirPath()); filesAfter != 0 {
		t.Fatalf("封面图失败也不得写 files/: got %d", filesAfter)
	}
	failed := s4FindItem(t, store, item.ID)
	if failed.Title == "" || failed.ThumbPath != "" {
		t.Fatalf("失败时应保留原规则标题且不展示缩略图: %+v", failed)
	}
}

// TestThumbPosterInvalidURLMarkedNotApplicable 覆盖非法 poster_url：直接校正为 not_applicable，绝不联网。
func TestThumbPosterInvalidURLMarkedNotApplicable(t *testing.T) {
	store := newTestLibraryStore(t)
	item := syncVideoTweetForTest(t, store, "444", "not-a-valid-url")

	fetcher := &posterFetchRecorder{}
	store.SetPosterFetcher(fetcher.fetch)

	if _, ok, err := store.NextThumbJob(); err != nil || ok {
		t.Fatalf("非法封面图地址不应派发任务: ok=%v err=%v", ok, err)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusNotApplicable) {
		t.Fatalf("非法封面图地址应校正为 not_applicable: got %q", got)
	}
	if fetcher.callCount() != 0 {
		t.Fatalf("非法地址绝不能发起下载: calls=%d", fetcher.callCount())
	}
	// 状态已校正为不适用：即使地址字段还在，也不会给出缩略图展示路径
	if reloaded := s4FindItem(t, store, item.ID); reloaded.ThumbPath != "" {
		t.Fatalf("非法封面图地址不应生成缩略图展示路径: %q", reloaded.ThumbPath)
	}
}

// TestThumbPosterWithoutFetcherReportsError 覆盖「未注入下载器」：任务明确报错，由 CompleteThumb 走失败兜底。
func TestThumbPosterWithoutFetcherReportsError(t *testing.T) {
	store := newTestLibraryStore(t)
	item := syncVideoTweetForTest(t, store, "555", "https://pbs.twimg.com/poster.jpg")

	job, ok, err := store.NextThumbJob()
	if err != nil || !ok {
		t.Fatalf("应领取到封面图任务: ok=%v err=%v", ok, err)
	}
	ctx, cancel := store.ThumbContext()
	defer cancel()
	if _, runErr := store.RunThumbJob(ctx, job); runErr == nil || !strings.Contains(runErr.Error(), "未配置封面图下载器") {
		t.Fatalf("未注入下载器时应明确报错: %v", runErr)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(item.ID)); got != string(OCRStatusProcessing) {
		t.Fatalf("领取后状态应保持 processing，等 CompleteThumb 兜底: got %q", got)
	}
}

// TestThumbApplicableBoundaries 覆盖缩略图适用范围判定：普通文件、带封面的视频帖、纯文字与普通链接。
func TestThumbApplicableBoundaries(t *testing.T) {
	cases := []struct {
		name string
		item AssetItem
		want bool
	}{
		{"托管图片", AssetItem{Kind: AssetKindImage, RelativePath: "files/a.png"}, true},
		{"原地索引 PDF", AssetItem{Kind: AssetKindPDF, RelativePath: "报告.pdf"}, true},
		{"带封面的视频帖", AssetItem{Kind: AssetKindLink, ExternalPosterURL: "https://pbs.twimg.com/p.jpg"}, true},
		{"普通链接", AssetItem{Kind: AssetKindLink}, false},
		{"纯文字帖", AssetItem{Kind: AssetKindNote}, false},
		{"缺相对路径的文件条目", AssetItem{Kind: AssetKindImage}, false},
	}
	for _, tc := range cases {
		if got := thumbApplicable(tc.item); got != tc.want {
			t.Fatalf("%s：thumbApplicable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestThumbQueueSkipsLocalPlainLinks 覆盖旧库遗留的 pending 普通链接：领取时校正为 not_applicable 并跳过。
func TestThumbQueueSkipsLocalPlainLinks(t *testing.T) {
	store := newTestLibraryStore(t)
	link := store.IngestTextOrURL("https://example.com/read", false)
	if link == nil {
		t.Fatalf("普通链接入库失败: %s", banner(t, store))
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(link.ID)); got != string(OCRStatusPending) {
		t.Fatalf("测试前提不成立：旧版本普通链接会以 pending 落库: got %q", got)
	}
	if _, ok, err := store.NextThumbJob(); err != nil || ok {
		t.Fatalf("普通链接不应派发缩略图任务: ok=%v err=%v", ok, err)
	}
	if got := queryText(t, store, `SELECT thumb_status FROM items WHERE id = ?`, parseDBID(link.ID)); got != string(OCRStatusNotApplicable) {
		t.Fatalf("普通链接应被校正为 not_applicable: got %q", got)
	}
}
