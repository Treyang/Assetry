package bridge

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchVideoAcceptsRealFileAndRejectsPlaylist(t *testing.T) {
	video := append([]byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, bytes.Repeat([]byte{7}, 128)...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/real.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(video)
		case "/playlist.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n"))
		}
	}))
	defer server.Close()
	fetcher := newTestImageFetcher(t)
	fetched, err := fetcher.FetchVideo(context.Background(), server.URL+"/real.mp4", "设计动效", "https://dribbble.com/shots/demo")
	if err != nil {
		t.Fatalf("真实 MP4 下载失败: %v", err)
	}
	if fetched.Ext != ".mp4" || !bytes.Equal(fetched.Bytes, video) || fetched.FileName != "real.mp4" {
		t.Fatalf("MP4 内容或名称不正确: %+v", fetched)
	}
	if _, err := fetcher.FetchVideo(context.Background(), server.URL+"/playlist.m3u8", "", ""); err == nil {
		t.Fatal("HLS 播放列表不得作为视频文件入库")
	}
}

func TestClipVideoMultipartForwardsRealBytesSourceAndID(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	video := append([]byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, bytes.Repeat([]byte{9}, 128)...)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("kind", "video")
	_ = writer.WriteField("url", "https://cdn.example.com/motion.mp4")
	_ = writer.WriteField("source_url", "https://dribbble.com/shots/123")
	_ = writer.WriteField("title", "交互动效")
	_ = writer.WriteField("external_id", "web:https://cdn.example.com/motion.mp4")
	part, err := writer.CreateFormFile("file", "motion.mp4")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(video)
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41627/v1/items/clip", &body)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:41627"
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+pairForToken(t, server, testExtensionID))
	req.Header.Set("Origin", testOrigin)
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("视频收容失败: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(backend.clipCalls) != 1 {
		t.Fatalf("应有一次真实提交: %d", len(backend.clipCalls))
	}
	clip := backend.clipCalls[0]
	if clip.Kind != "video" || clip.FileName != "motion.mp4" || !bytes.Equal(clip.ImageBytes, video) || clip.SourceURL != "https://dribbble.com/shots/123" || clip.ExternalID != "web:https://cdn.example.com/motion.mp4" {
		t.Fatalf("视频字段未完整传递: %+v", clip)
	}
}

func TestClipJSONVideoRejectsHTMLMedia(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	body := `{"kind":"video","url":"http://127.0.0.1/media.mp4","source_url":"https://example.com/post","external_id":"web:http://127.0.0.1/media.mp4"}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41627/v1/items/clip", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:41627"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+pairForToken(t, server, testExtensionID))
	req.Header.Set("Origin", testOrigin)
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("内网媒体地址必须拒绝: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(backend.clipCalls) != 0 {
		t.Fatal("拒绝下载后不得写入媒体")
	}
}

func TestClipCollectionVideoConvertsToCoverLinkWithoutDownload(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)
	body := `{"kind":"video","destination":"collection","url":"http://127.0.0.1/blocked.mp4","source_url":"https://www.bilibili.com/video/BV1demo","poster_url":"https://i0.hdslb.com/bfs/archive/demo.jpg","title":"示例视频","tags":["动效"]}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41627/v1/items/clip", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:41627"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Origin", testOrigin)
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("收藏视频应直接转封面链接卡而非下载视频: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(backend.clipCalls) != 1 {
		t.Fatalf("应提交一次链接收藏: %d", len(backend.clipCalls))
	}
	clip := backend.clipCalls[0]
	if clip.Kind != "link" || clip.Destination != "collection" || clip.SourceURL != "https://www.bilibili.com/video/BV1demo" || clip.PosterURL != "https://i0.hdslb.com/bfs/archive/demo.jpg" || clip.MediaType != "video" || len(clip.ImageBytes) != 0 {
		t.Fatalf("收藏视频转换结果不符: %+v", clip)
	}

	var mp bytes.Buffer
	writer := multipart.NewWriter(&mp)
	_ = writer.WriteField("kind", "video")
	_ = writer.WriteField("destination", "collection")
	_ = writer.WriteField("source_url", "https://www.bilibili.com/video/BV1demo")
	part, err := writer.CreateFormFile("file", "demo.mp4")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})
	_ = writer.Close()
	mpReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41627/v1/items/clip", &mp)
	mpReq.RemoteAddr = "127.0.0.1:12345"
	mpReq.Host = "127.0.0.1:41627"
	mpReq.Header.Set("Content-Type", writer.FormDataContentType())
	mpReq.Header.Set("Authorization", "Bearer "+token)
	mpReq.Header.Set("Origin", testOrigin)
	mpRec := httptest.NewRecorder()
	server.ServeHTTP(mpRec, mpReq)
	if mpRec.Code != http.StatusBadRequest {
		t.Fatalf("收藏夹应拒绝 multipart 视频上传: %d %s", mpRec.Code, mpRec.Body.String())
	}
}
