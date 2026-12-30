package appui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core/ingest"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

func postBridgeMultipartRaw(base, token, contentType string, body []byte) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, base+"/v1/items/clip", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Origin", uiTestOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes(), err
}

func buildMediaMultipartBytes(kind, mediaURL, sourceURL, externalID, title string, data []byte) (string, []byte, error) {
	name := "clip-media"
	if kind == "video" {
		name += ".mp4"
	} else {
		name += ".png"
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("kind", kind)
	_ = writer.WriteField("name", name)
	_ = writer.WriteField("url", mediaURL)
	_ = writer.WriteField("source_url", sourceURL)
	if externalID != "" {
		_ = writer.WriteField("external_id", externalID)
	}
	_ = writer.WriteField("title", title)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		return "", nil, err
	}
	if _, err := part.Write(data); err != nil {
		return "", nil, err
	}
	if err := writer.Close(); err != nil {
		return "", nil, err
	}
	return writer.FormDataContentType(), buf.Bytes(), nil
}

func assertLibraryHasNoItemsOrStagedFiles(t *testing.T, ctrl *AppController, libDir string) {
	t.Helper()
	if items := ctrl.store.Items(); len(items) != 0 {
		t.Fatalf("失败路径不得生成卡片，实际库内有 %d 条: %+v", len(items), items)
	}
	loc := libfs.LibraryLocation{RootPath: libDir}
	for _, dir := range []string{loc.InboxDirPath(), loc.FilesDirPath(), loc.TmpDirPath()} {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Fatalf("失败路径不得残留文件，目录 %s 中存在: %v", dir, names)
		}
	}
}

// 真实扩展发送媒体时总会携带 url / external_id（去重查询命中外部 ID 分支）。
// 验证带 external_id 的普通网页媒体在写盘准备阶段超时，也必须返回 storage_write_timeout，
// 且绝不写入数据库、不残留落位文件或暂存文件。
func TestBridgeClipMediaStorageTimeoutWithExternalIDLeavesNoFileOrCard(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	base, token, gate := newGatedBridgeServer(t, ctrl, 150*time.Millisecond)
	gate.open()

	enteredPrepare := make(chan struct{})
	releasePrepare := make(chan struct{})
	cleanupDone := make(chan struct{})
	ctrl.bridge.ingestHooks = &bridgeIngestHooks{
		prepareMedia: func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
			// 先把真实文件落位，再阻塞在写盘返回前，模拟写盘刚好跨过单次等待上限
			prep, err := ingest.PrepareExternalMedia(ctx, ticket, in)
			if err != nil {
				t.Errorf("预备写盘失败: %v", err)
			}
			close(enteredPrepare)
			<-releasePrepare
			return prep, err
		},
		discardPrepared: func(prep *ingest.PreparedIngest) error {
			err := ingest.DiscardPreparedIngest(prep)
			close(cleanupDone)
			return err
		},
	}

	contentType, body, err := buildMediaMultipartBytes("image", "https://cdn.example.com/offline-slow.png", "https://example.com/post", "web:https://cdn.example.com/offline-slow.png", "慢写盘图片", testPNGBytes())
	if err != nil {
		t.Fatal(err)
	}
	type httpResult struct {
		status int
		body   []byte
		err    error
	}
	httpDone := make(chan httpResult, 1)
	go func() {
		status, respBody, reqErr := postBridgeMultipartRaw(base, token, contentType, body)
		httpDone <- httpResult{status: status, body: respBody, err: reqErr}
	}()

	select {
	case <-enteredPrepare:
	case <-time.After(2 * time.Second):
		close(releasePrepare)
		t.Fatal("未完成写盘准备")
	}

	var res httpResult
	select {
	case res = <-httpDone:
	case <-time.After(1 * time.Second):
		close(releasePrepare)
		t.Fatal("写盘准备超过 CallTimeout 后 handler 未及时返回超时（疑似卡在等待写盘完成）")
	}
	close(releasePrepare)
	select {
	case <-cleanupDone:
	case <-time.After(3 * time.Second):
		t.Fatal("超时取消后未清理已落位的预备文件")
	}

	if res.err != nil {
		t.Fatalf("请求超时测试不应发生传输错误: %v", res.err)
	}
	if res.status != http.StatusInternalServerError {
		t.Fatalf("写盘超时应返回 500，实际 %d: %s", res.status, res.body)
	}
	var errBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(res.body, &errBody); err != nil || errBody.Code != "storage_write_timeout" {
		t.Fatalf("错误码应为 storage_write_timeout，实际: %s (%v)", res.body, err)
	}
	assertLibraryHasNoItemsOrStagedFiles(t, ctrl, libDir)
}

// 写盘准备完成后主线程持续被占导致提交超时：先落盘的文件必须在闭包放行后清理，绝不入库。
func TestBridgeClipMediaCommitMainThreadTimeoutLeavesNoFileOrCard(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	base, token, gate := newGatedBridgeServer(t, ctrl, 150*time.Millisecond)
	gate.open()

	cleanupDone := make(chan struct{})
	var committedCount atomic.Int32
	ctrl.bridge.ingestHooks = &bridgeIngestHooks{
		prepareMedia: func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
			prep, err := ingest.PrepareExternalMedia(ctx, ticket, in)
			if err != nil {
				t.Errorf("预备写盘失败: %v", err)
			}
			// 写盘完成、真实文件已落位后关闸，模拟主线程随即被长任务占满
			gate.close()
			return prep, err
		},
		commitImage: func(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error) {
			committedCount.Add(1)
			return ctrl.store.CommitExternalImage(ctx, prep)
		},
		discardPrepared: func(prep *ingest.PreparedIngest) error {
			err := ingest.DiscardPreparedIngest(prep)
			close(cleanupDone)
			return err
		},
	}

	contentType, body, err := buildMediaMultipartBytes("image", "https://cdn.example.com/commit-timeout.png", "https://example.com/post", "web:https://cdn.example.com/commit-timeout.png", "提交超时图片", testPNGBytes())
	if err != nil {
		t.Fatal(err)
	}
	type httpResult struct {
		status int
		body   []byte
	}
	httpDone := make(chan httpResult, 1)
	go func() {
		status, respBody, _ := postBridgeMultipartRaw(base, token, contentType, body)
		httpDone <- httpResult{status: status, body: respBody}
	}()

	var res httpResult
	select {
	case res = <-httpDone:
	case <-time.After(2 * time.Second):
		gate.open()
		t.Fatal("提交排队超时后 handler 未及时返回 main_thread_timeout")
	}
	gate.open()
	select {
	case <-cleanupDone:
	case <-time.After(3 * time.Second):
		t.Fatal("提交超时放行后未完成预备文件清理")
	}

	if res.status != http.StatusInternalServerError {
		t.Fatalf("提交超时应返回 500，实际 %d: %s", res.status, res.body)
	}
	var errBody struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(res.body, &errBody); err != nil || errBody.Code != "main_thread_timeout" {
		t.Fatalf("错误码应为 main_thread_timeout，实际: %s (%v)", res.body, err)
	}
	if committedCount.Load() != 0 {
		t.Fatalf("超时取消后提交闭包不得执行，实际执行 %d 次", committedCount.Load())
	}
	assertLibraryHasNoItemsOrStagedFiles(t, ctrl, libDir)
}

// 扩展在写盘准备中途超时断开连接（reqCtx 取消）：本次不得提交卡片或残留文件。
func TestBridgeClipMediaClientDisconnectDuringStorageLeavesNoFileOrCard(t *testing.T) {
	ctrl, libDir := newUITestController(t)
	base, token, gate := newGatedBridgeServer(t, ctrl, 5*time.Second)
	gate.open()
	finished := make(chan struct{})

	enteredPrepare := make(chan struct{})
	var committedCount atomic.Int32
	ctrl.bridge.ingestHooks = &bridgeIngestHooks{
		prepareMedia: func(ctx context.Context, ticket *ingest.IngestTicket, in model.ExternalClipInput) (*ingest.PreparedIngest, error) {
			close(enteredPrepare)
			<-ctx.Done()
			defer close(finished)
			return ingest.PrepareExternalMedia(ctx, ticket, in)
		},
		commitImage: func(ctx context.Context, prep *ingest.PreparedIngest) (model.AssetItem, error) {
			committedCount.Add(1)
			return ctrl.store.CommitExternalImage(ctx, prep)
		},
	}

	contentType, body, err := buildMediaMultipartBytes("image", "https://cdn.example.com/client-abort.png", "https://example.com/post", "web:https://cdn.example.com/client-abort.png", "中途断开图片", testPNGBytes())
	if err != nil {
		t.Fatal(err)
	}
	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/v1/items/clip", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", uiTestOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)

	requestDone := make(chan error, 1)
	go func() {
		client := &http.Client{Timeout: 5 * time.Second}
		resp, reqErr := client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		requestDone <- reqErr
	}()

	select {
	case <-enteredPrepare:
	case <-time.After(2 * time.Second):
		t.Fatal("未进入写盘准备阶段")
	}
	cancelReq()

	select {
	case <-requestDone:
	case <-time.After(2 * time.Second):
		t.Fatal("客户端断开后请求未结束")
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("客户端断开后未取消写盘")
	}

	if committedCount.Load() != 0 {
		t.Fatalf("客户端断开后不得提交媒体卡片，实际提交 %d 次", committedCount.Load())
	}
	assertLibraryHasNoItemsOrStagedFiles(t, ctrl, libDir)
}
