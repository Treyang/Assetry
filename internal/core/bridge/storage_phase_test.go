package bridge

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// storagePhaseBackend 模拟「已经在 handler 协程写盘」的业务实现：把调用阶段标记为 PhaseStorage，
// 然后一直阻塞到测试放行，用来验证超时/断开/服务停止三条路径的错误码与取消语义。
type storagePhaseBackend struct {
	fakeBackend

	mu      sync.Mutex
	calls   []*Call
	entered chan *Call
	release chan struct{}
}

func newStoragePhaseBackend() *storagePhaseBackend {
	return &storagePhaseBackend{
		entered: make(chan *Call, 8),
		release: make(chan struct{}),
	}
}

func (b *storagePhaseBackend) Clip(call *Call, _ ClipRequest) (string, error) {
	call.SetPhase(PhaseStorage)
	b.mu.Lock()
	b.calls = append(b.calls, call)
	b.mu.Unlock()
	select {
	case b.entered <- call:
	default:
	}
	<-b.release
	return "clip-item", nil
}

func (b *storagePhaseBackend) firstCall() *Call {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) == 0 {
		return nil
	}
	return b.calls[0]
}

// buildMultipartClipBody 构造一个合法的 multipart 图片收容请求体。
func buildMultipartClipBody(t *testing.T) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", "image"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("name", "断开测试.png"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("url", "https://example.com/pic.png"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "断开测试.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), writer.FormDataContentType()
}

// TestClipJSONStoragePhaseTimeoutReturnsStorageWriteTimeout 验证写盘阶段超时返回 storage_write_timeout，
// 且尚未开始的主线程闭包被取消（本次一定没有入库）。
func TestClipJSONStoragePhaseTimeoutReturnsStorageWriteTimeout(t *testing.T) {
	backend := newStoragePhaseBackend()
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 80 * time.Millisecond
	})
	t.Cleanup(func() { close(backend.release) })
	token := pairForToken(t, server, testExtensionID)

	type response struct {
		rec *httptest.ResponseRecorder
	}
	done := make(chan response, 1)
	start := time.Now()
	go func() {
		done <- response{rec: jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]any{
			"kind": "note",
			"body": "写盘阶段超时测试",
		}, requestOptions{token: token})}
	}()

	// 先确认业务层真的进入写盘阶段，再等超时裁决，避免计时器抢在标记阶段之前触发。
	select {
	case <-backend.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("业务层没有进入写盘阶段")
	}
	var rec *httptest.ResponseRecorder
	select {
	case result := <-done:
		rec = result.rec
	case <-time.After(2 * time.Second):
		t.Fatal("写盘阶段超时后 handler 没有返回")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("写盘阶段超时应 500，实际 %d: %s", rec.Code, rec.Body.String())
	}
	code, message := errorBody(t, rec)
	if code != "storage_write_timeout" {
		t.Fatalf("错误码应为 storage_write_timeout，实际 %q", code)
	}
	if !strings.Contains(message, "本次未入库，可重试") {
		t.Fatalf("message 必须写明本次未入库可重试: %q", message)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("超时返回耗时过长: %s", elapsed)
	}
	call := backend.firstCall()
	if call == nil {
		t.Fatal("业务调用没有记录到 Call")
	}
	if call.Started() {
		t.Fatal("超时后闭包不应开始执行")
	}
	if !call.Canceled() {
		t.Fatal("超时后应置上取消标记，保证本次没有写库")
	}
}

// TestClipMultipartClientDisconnectCancelsStoragePhase 验证扩展断开（请求上下文结束）时：
// handler 立即返回，尚未开始的主线程闭包被取消，后台写盘可依据 req.Ctx 感知取消。
func TestClipMultipartClientDisconnectCancelsStoragePhase(t *testing.T) {
	backend := newStoragePhaseBackend()
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 10 * time.Second
	})
	t.Cleanup(func() { close(backend.release) })
	token := pairForToken(t, server, testExtensionID)

	body, contentType := buildMultipartClipBody(t)
	reqCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	req := httptest.NewRequest(http.MethodPost, "/v1/items/clip", bytes.NewReader(body))
	req = req.WithContext(reqCtx)
	req.Host = "127.0.0.1:41627"
	req.RemoteAddr = "127.0.0.1:53100"
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		server.ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-backend.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("业务层没有进入写盘阶段")
	}
	cancelRequest()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("扩展断开后 handler 没有立即返回")
	}
	call := backend.firstCall()
	if call == nil {
		t.Fatal("业务调用没有记录到 Call")
	}
	if !call.Canceled() {
		t.Fatal("扩展断开后尚未开始的闭包必须被取消")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("断开时应返回 500，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if code, _ := errorBody(t, rec); code != "request_canceled" {
		t.Fatalf("断开时错误码应为 request_canceled，实际 %q", code)
	}
}

// TestClipStoragePhaseStopReturnsBridgeStopped 验证服务退出时写盘阶段的等待立即返回 bridge_stopped。
func TestClipStoragePhaseStopReturnsBridgeStopped(t *testing.T) {
	backend := newStoragePhaseBackend()
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 10 * time.Second
	})
	t.Cleanup(func() { close(backend.release) })
	token := pairForToken(t, server, testExtensionID)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]any{
			"kind": "note",
			"body": "服务退出测试",
		}, requestOptions{token: token})
	}()
	select {
	case <-backend.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("业务层没有进入写盘阶段")
	}
	server.Stop()

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("服务退出后 handler 没有立即返回")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("服务退出时应 500，实际 %d: %s", rec.Code, rec.Body.String())
	}
	code, message := errorBody(t, rec)
	if code != "bridge_stopped" {
		t.Fatalf("错误码应为 bridge_stopped，实际 %q", code)
	}
	if !strings.Contains(message, "本次未写入") {
		t.Fatalf("message 必须写明本次未写入: %q", message)
	}
	call := backend.firstCall()
	if call == nil || call.Started() {
		t.Fatal("服务退出后闭包不应开始执行")
	}
}

// syncCtxBackend 模拟已经在主线程跑起来的书签同步：一旦批次上下文取消就立刻收尾。
type syncCtxBackend struct {
	fakeBackend
	entered  chan SyncBatch
	observed chan struct{}
}

func (b *syncCtxBackend) SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error) {
	if !call.MarkStarted() {
		return SyncResult{}, Errorf(http.StatusInternalServerError, "canceled", "已被取消")
	}
	select {
	case b.entered <- batch:
	default:
	}
	select {
	case <-batch.Ctx.Done():
		close(b.observed)
		return SyncResult{Errors: []ItemError{}}, nil
	case <-time.After(3 * time.Second):
		return SyncResult{Errors: []ItemError{}}, nil
	}
}

// TestXBookmarksSyncClientDisconnectCancelsBatchCtx 验证 B7：扩展断开时批次 batch.Ctx 立即取消，
// 业务层不会继续处理剩余条目。
func TestXBookmarksSyncClientDisconnectCancelsBatchCtx(t *testing.T) {
	backend := &syncCtxBackend{
		entered:  make(chan SyncBatch, 1),
		observed: make(chan struct{}),
	}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 10 * time.Second
	})
	token := pairForToken(t, server, testExtensionID)

	reqCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	payload := `{"source":"x_bookmark","items":[{"external_id":"1","kind":"note","text":"书签正文"}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/x/bookmarks/sync", strings.NewReader(payload))
	req = req.WithContext(reqCtx)
	req.Host = "127.0.0.1:41627"
	req.RemoteAddr = "127.0.0.1:53100"
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		server.ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-backend.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("书签同步没有进入业务层")
	}
	cancelRequest()
	select {
	case <-backend.observed:
	case <-time.After(2 * time.Second):
		t.Fatal("扩展断开后批次上下文没有立即取消")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("扩展断开后 handler 没有返回")
	}
}
