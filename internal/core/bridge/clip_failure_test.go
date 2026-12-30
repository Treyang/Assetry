package bridge

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// countingCoreBackend 在真实临时库后端外记录 Clip 是否被调用，用于断言失败时根本没进入写入阶段。
type countingCoreBackend struct {
	*realCoreBackend
	clipCalls int
}

func (b *countingCoreBackend) Clip(call *Call, req ClipRequest) (string, error) {
	b.clipCalls++
	return b.realCoreBackend.Clip(call, req)
}

// assertLibraryHasNoCardsOrFiles 验证真实临时库中既没有卡片记录，也没有落位文件或暂存文件。
func assertLibraryHasNoCardsOrFiles(t *testing.T, backend *countingCoreBackend) {
	t.Helper()
	if backend.clipCalls != 0 {
		t.Fatalf("下载失败不得进入写入阶段，实际 Clip 调用 %d 次", backend.clipCalls)
	}
	if items := backend.store.Items(); len(items) != 0 {
		t.Fatalf("失败路径不得生成卡片，实际库内 %d 条: %+v", len(items), items)
	}
	loc := *backend.store.CurrentLocation
	for _, dir := range []string{loc.FilesDirPath(), loc.TmpDirPath()} {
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

// TestClipJSONMediaNetworkFailuresLeaveNoCardOrFile 覆盖普通浏览器收集媒体时外网断网、超时、
// 中途断流以及认证门户返回 HTML 等真实失败场景：必须返回明确错误，绝不写入卡片或任何文件。
func TestClipJSONMediaNetworkFailuresLeaveNoCardOrFile(t *testing.T) {
	closedServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedServer.URL + "/offline.png"
	closedServer.Close()

	cases := []struct {
		name          string
		kind          string
		url           string
		handler       http.HandlerFunc
		fetcherOpts   func(*ImageFetcher)
		wantStatus    int
		wantCode      string
		wantMsgSubstr string
	}{
		{
			name:          "图片-连接被拒（断网）",
			kind:          "image",
			url:           closedURL,
			wantStatus:    http.StatusBadGateway,
			wantCode:      "image_download_failed",
			wantMsgSubstr: "网络请求失败",
		},
		{
			name: "图片-下载超时",
			kind: "image",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "image/png")
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				<-r.Context().Done()
			},
			fetcherOpts:   func(f *ImageFetcher) { f.opts.Timeout = 120 * time.Millisecond },
			wantStatus:    http.StatusBadGateway,
			wantCode:      "image_download_failed",
			wantMsgSubstr: "超时",
		},
		{
			name: "图片-下载中途断开",
			kind: "image",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "image/png")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A})
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
			},
			wantStatus:    http.StatusBadGateway,
			wantCode:      "image_download_failed",
			wantMsgSubstr: "读取图片正文失败",
		},
		{
			name: "图片-断网认证门户返回 200 HTML",
			kind: "image",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<html><body>Sign in to Wi-Fi</body></html>"))
			},
			wantStatus:    http.StatusUnprocessableEntity,
			wantCode:      "image_not_supported",
			wantMsgSubstr: "不是有效媒体",
		},
		{
			name:          "视频-连接被拒（断网）",
			kind:          "video",
			url:           closedURL,
			wantStatus:    http.StatusBadGateway,
			wantCode:      "image_download_failed",
			wantMsgSubstr: "网络请求失败",
		},
		{
			name: "视频-下载超时",
			kind: "video",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "video/mp4")
				w.WriteHeader(http.StatusOK)
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				<-r.Context().Done()
			},
			fetcherOpts:   func(f *ImageFetcher) { f.opts.Timeout = 120 * time.Millisecond },
			wantStatus:    http.StatusBadGateway,
			wantCode:      "image_download_failed",
			wantMsgSubstr: "超时",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.url
			if tc.handler != nil {
				upstream := httptest.NewServer(tc.handler)
				t.Cleanup(upstream.Close)
				target = upstream.URL + "/media"
			}
			backend := &countingCoreBackend{realCoreBackend: newRealCoreBackend(t)}
			fetcher := newTestImageFetcher(t)
			if tc.fetcherOpts != nil {
				tc.fetcherOpts(fetcher)
			}
			server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
				opts.Fetcher = fetcher
			})
			token := pairForToken(t, server, testExtensionID)

			rec := jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]any{
				"kind":        tc.kind,
				"url":         target,
				"source_url":  "https://example.com/post",
				"title":       "断网失败测试",
				"external_id": "web:" + target,
			}, requestOptions{token: token})

			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码应为 %d，实际 %d: %s", tc.wantStatus, rec.Code, rec.Body.String())
			}
			code, message := errorBody(t, rec)
			if code != tc.wantCode {
				t.Fatalf("错误码应为 %q，实际 %q (%s)", tc.wantCode, code, message)
			}
			if !strings.Contains(message, tc.wantMsgSubstr) {
				t.Fatalf("错误信息应包含 %q，实际 %q", tc.wantMsgSubstr, message)
			}
			assertLibraryHasNoCardsOrFiles(t, backend)
		})
	}
}
