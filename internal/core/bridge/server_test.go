package bridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testExtensionID 是合法的 32 位 a–p 扩展 ID。
const testExtensionID = "abcdefghijklmnopabcdefghijklmnop"

// testOrigin 是对应的扩展来源。
var testOrigin = "chrome-extension://" + testExtensionID

// fakeBackend 是 Backend 的测试替身，记录 handler 传下来的请求。
type fakeBackend struct {
	mu sync.Mutex

	status    StatusPayload
	statusErr error

	clipFn    func(ClipRequest) (string, error)
	clipCalls []ClipRequest

	existing []string
	checkFn  func([]string) ([]string, error)
	checked  [][]string

	existingExternal []string
	externalFn       func(string, []string) ([]string, error)
	externalChecked  [][]string

	syncFn   func(SyncBatch) (SyncResult, error)
	syncCall []SyncBatch
	delay    time.Duration
}

func (b *fakeBackend) LibraryStatus(*Call) (StatusPayload, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status, b.statusErr
}

func (b *fakeBackend) Clip(_ *Call, req ClipRequest) (string, error) {
	b.mu.Lock()
	b.clipCalls = append(b.clipCalls, req)
	delay := b.delay
	b.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if b.clipFn != nil {
		return b.clipFn(req)
	}
	return "a-1", nil
}

func (b *fakeBackend) ExistingTweetIDs(_ *Call, tweetIDs []string) ([]string, error) {
	b.mu.Lock()
	b.checked = append(b.checked, tweetIDs)
	b.mu.Unlock()
	if b.checkFn != nil {
		return b.checkFn(tweetIDs)
	}
	return b.existing, nil
}

func (b *fakeBackend) ExistingExternalIDs(_ *Call, source string, externalIDs []string) ([]string, error) {
	b.mu.Lock()
	b.externalChecked = append(b.externalChecked, externalIDs)
	fn := b.externalFn
	existing := b.existingExternal
	b.mu.Unlock()
	if fn != nil {
		return fn(source, externalIDs)
	}
	return existing, nil
}

func (b *fakeBackend) SyncBookmarks(_ *Call, batch SyncBatch) (SyncResult, error) {
	b.mu.Lock()
	b.syncCall = append(b.syncCall, batch)
	delay := b.delay
	b.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if b.syncFn != nil {
		return b.syncFn(batch)
	}
	return SyncResult{Inserted: len(batch.Items), Errors: []ItemError{}}, nil
}

func (b *fakeBackend) clipCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clipCalls)
}

func (b *fakeBackend) lastSync() (SyncBatch, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.syncCall) == 0 {
		return SyncBatch{}, false
	}
	return b.syncCall[len(b.syncCall)-1], true
}

// offlineImageFetcher 构造一个绝不访问外网的下载器：任何连接都会因地址检查被拒绝。
func offlineImageFetcher() *ImageFetcher {
	fetcher := NewImageFetcher(ImageFetcherOptions{Timeout: 500 * time.Millisecond})
	fetcher.dialOverride = func(string) string { return "127.0.0.1:1" }
	return fetcher
}

// fakeApprover 是 PairApprover 的测试替身。
type fakeApprover struct {
	approve bool
	block   bool
	calls   atomic.Int32

	mu      sync.Mutex
	lastReq PairingRequest
}

func (a *fakeApprover) ApprovePairing(req PairingRequest, timeout time.Duration) bool {
	a.calls.Add(1)
	a.mu.Lock()
	a.lastReq = req
	a.mu.Unlock()
	if a.block {
		select {
		case <-time.After(timeout):
			return false
		case <-time.After(10 * time.Second):
			return false
		}
	}
	return a.approve
}

func (a *fakeApprover) lastRequest() PairingRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastReq
}

// newTestServer 构造一个未监听端口的桥接服务；Host 校验按 127.0.0.1:41627 生效。
func newTestServer(t *testing.T, backend Backend, approver PairApprover, mutate func(*Options)) *Server {
	t.Helper()
	opts := Options{
		Port:        DefaultPort,
		PairingPath: filepath.Join(t.TempDir(), "bridge-pairing.json"),
		Backend:     backend,
		Approver:    approver,
		PairTimeout: 200 * time.Millisecond,
		CallTimeout: 2 * time.Second,
		// 默认断网：任何未显式注入下载器的测试都不会真的访问外网
		Fetcher: offlineImageFetcher(),
	}
	if mutate != nil {
		mutate(&opts)
	}
	server, err := New(opts)
	if err != nil {
		t.Fatalf("构造桥接服务失败: %v", err)
	}
	t.Cleanup(server.Stop)
	return server
}

// requestOptions 控制测试请求的头。
type requestOptions struct {
	origin     string
	omitOrigin bool
	token      string
	host       string
	remoteAddr string
	headers    map[string]string
}

// doRequest 发一个真实的 HTTP 请求（httptest 记录响应），默认带合法 Host 与回环 RemoteAddr。
func doRequest(t *testing.T, server *Server, method, path string, body []byte, opts requestOptions) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Host = fmt.Sprintf("127.0.0.1:%d", DefaultPort)
	if opts.host != "" {
		req.Host = opts.host
	}
	req.RemoteAddr = "127.0.0.1:53100"
	if opts.remoteAddr != "" {
		req.RemoteAddr = opts.remoteAddr
	}
	if !opts.omitOrigin {
		req.Header.Set("Origin", testOrigin)
	}
	if opts.origin != "" {
		req.Header.Set("Origin", opts.origin)
	}
	if opts.token != "" {
		req.Header.Set("Authorization", "Bearer "+opts.token)
	}
	for key, value := range opts.headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

// jsonRequest 发一个 JSON 请求。
func jsonRequest(t *testing.T, server *Server, method, path string, payload any, opts requestOptions) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化请求体失败: %v", err)
	}
	if opts.headers == nil {
		opts.headers = map[string]string{}
	}
	opts.headers["Content-Type"] = "application/json"
	return doRequest(t, server, method, path, body, opts)
}

// pairForToken 完成一次配对并返回令牌。
func pairForToken(t *testing.T, server *Server, extensionID string) string {
	t.Helper()
	origin := "chrome-extension://" + extensionID
	rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
		"client_name":  "assetry 扩展 (Chrome)",
		"extension_id": extensionID,
	}, requestOptions{origin: origin})
	if rec.Code != http.StatusOK {
		t.Fatalf("配对失败: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("配对响应不是 JSON: %v (%s)", err, rec.Body.String())
	}
	if resp.Token == "" {
		t.Fatal("配对响应缺少 token")
	}
	return resp.Token
}

// errorBody 解析错误体。
func errorBody(t *testing.T, rec *httptest.ResponseRecorder) (code, message string) {
	t.Helper()
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("错误响应不是 JSON: %v (%s)", err, rec.Body.String())
	}
	return body.Code, body.Message
}

// assertNoWildcardCORS 断言响应从不返回 Access-Control-Allow-Origin: *。
func assertNoWildcardCORS(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got == "*" {
		t.Fatal("绝不能返回 Access-Control-Allow-Origin: *")
	}
}

// TestHealthEndpoint 验证 GET /v1/health 的字段与免鉴权。
func TestHealthEndpoint(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)

	rec := doRequest(t, server, http.MethodGet, "/v1/health", nil, requestOptions{omitOrigin: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("health 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("health 响应不是 JSON: %v", err)
	}
	if body["app"] != "assetry" || body["protocol"] != "v1" {
		t.Fatalf("health 字段不符: %v", body)
	}
	if len(body) != 2 {
		t.Fatalf("health 不应包含库信息等额外字段: %v", body)
	}
	assertNoWildcardCORS(t, rec)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("未配对来源不应收到 ACAO")
	}
}

// TestRejectsIllegalHostRemoteAndOrigin 验证 Host / RemoteAddr / Origin 三重边界。
func TestRejectsIllegalHostRemoteAndOrigin(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)

	cases := []struct {
		name string
		opts requestOptions
	}{
		{name: "Host 不符", opts: requestOptions{token: token, host: "example.com"}},
		{name: "Host 端口不符", opts: requestOptions{token: token, host: "127.0.0.1:9999"}},
		{name: "非回环来源", opts: requestOptions{token: token, remoteAddr: "192.168.1.20:50000"}},
		{name: "网页 Origin", opts: requestOptions{token: token, origin: "https://evil.example"}},
		{name: "localhost Origin", opts: requestOptions{token: token, origin: "http://127.0.0.1:8080"}},
		{name: "Origin 为 null", opts: requestOptions{token: token, origin: "null"}},
		{name: "扩展 ID 非法", opts: requestOptions{token: token, origin: "chrome-extension://zzzz"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, tc.opts)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("应 403，实际 %d: %s", rec.Code, rec.Body.String())
			}
			assertNoWildcardCORS(t, rec)
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Fatalf("被拒绝的请求不应回 ACAO: %q", got)
			}
		})
	}
}

// TestPairingFlow 验证配对成功 / 拒绝 / 超时 / 并发待确认 / Origin 不符，
// 并检查凭证文件里没有明文令牌、权限为 0600。
func TestPairingFlow(t *testing.T) {
	t.Run("允许", func(t *testing.T) {
		backend := &fakeBackend{}
		approver := &fakeApprover{approve: true}
		server := newTestServer(t, backend, approver, nil)

		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name":  "assetry 扩展 (Edge)",
			"extension_id": testExtensionID,
		}, requestOptions{})
		if rec.Code != http.StatusOK {
			t.Fatalf("配对应 200，实际 %d: %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
			t.Fatalf("配对成功应对来源回显精确 ACAO，实际 %q", got)
		}
		var resp struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Token == "" {
			t.Fatalf("配对响应缺少 token: %v %s", err, rec.Body.String())
		}
		req := approver.lastRequest()
		if req.ExtensionID != testExtensionID || req.ClientName != "assetry 扩展 (Edge)" {
			t.Fatalf("人工确认收到的请求不符: %+v", req)
		}

		path := server.pairs.Path()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读取配对凭证失败: %v", err)
		}
		if bytes.Contains(data, []byte(resp.Token)) {
			t.Fatal("配对凭证文件里绝不能出现明文令牌")
		}
		if !bytes.Contains(data, []byte(hashToken(resp.Token))) {
			t.Fatal("配对凭证文件里应保存令牌的 SHA-256 摘要")
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("配对凭证文件权限应为 0600，实际 %o", mode)
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if mode := dirInfo.Mode().Perm(); mode != 0o700 {
			t.Fatalf("配对凭证目录权限应为 0700，实际 %o", mode)
		}
	})

	t.Run("拒绝", func(t *testing.T) {
		server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: false}, nil)
		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name":  "assetry 扩展 (Chrome)",
			"extension_id": testExtensionID,
		}, requestOptions{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("拒绝配对应 403，实际 %d: %s", rec.Code, rec.Body.String())
		}
		if server.PairingCount() != 0 {
			t.Fatal("被拒绝的配对不能留下凭证")
		}
	})

	t.Run("超时", func(t *testing.T) {
		approver := &fakeApprover{approve: true, block: true}
		server := newTestServer(t, &fakeBackend{}, approver, func(opts *Options) {
			opts.PairTimeout = 80 * time.Millisecond
		})
		start := time.Now()
		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name":  "assetry 扩展 (Chrome)",
			"extension_id": testExtensionID,
		}, requestOptions{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("超时应 403，实际 %d: %s", rec.Code, rec.Body.String())
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("超时应按注入的短值返回，实际耗时 %s", elapsed)
		}
		if server.PairingCount() != 0 {
			t.Fatal("超时的配对不能留下凭证")
		}
	})

	t.Run("已有待确认请求", func(t *testing.T) {
		approver := &fakeApprover{approve: true, block: true}
		server := newTestServer(t, &fakeBackend{}, approver, func(opts *Options) {
			opts.PairTimeout = 3 * time.Second
		})
		go func() {
			// 后台请求不碰 *testing.T：测试结束前由 Stop 关闭 stopCh 让 handler 返回
			body := []byte(fmt.Sprintf(`{"client_name":"第一个扩展","extension_id":%q}`, testExtensionID))
			req := httptest.NewRequest(http.MethodPost, "/v1/pair", bytes.NewReader(body))
			req.Host = fmt.Sprintf("127.0.0.1:%d", DefaultPort)
			req.RemoteAddr = "127.0.0.1:53100"
			req.Header.Set("Origin", testOrigin)
			req.Header.Set("Content-Type", "application/json")
			server.ServeHTTP(httptest.NewRecorder(), req)
		}()
		deadline := time.Now().Add(2 * time.Second)
		for approver.calls.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if approver.calls.Load() == 0 {
			t.Fatal("第一个配对请求没有进入人工确认")
		}
		otherID := "ponmlkjihgfedcbaponmlkjihgfedcba"
		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name":  "第二个扩展",
			"extension_id": otherID,
		}, requestOptions{origin: "chrome-extension://" + otherID})
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("已有待确认请求时应 429，实际 %d: %s", rec.Code, rec.Body.String())
		}
		if code, _ := errorBody(t, rec); code != "pair_pending" {
			t.Fatalf("错误码应为 pair_pending，实际 %q", code)
		}
	})

	t.Run("Origin 与 extension_id 不符", func(t *testing.T) {
		otherID := "ponmlkjihgfedcbaponmlkjihgfedcba"
		server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name":  "冒名扩展",
			"extension_id": otherID,
		}, requestOptions{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("来源与扩展 ID 不符应 403，实际 %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("缺少 Origin", func(t *testing.T) {
		server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name":  "无来源",
			"extension_id": testExtensionID,
		}, requestOptions{omitOrigin: true})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("缺少 Origin 应 403，实际 %d: %s", rec.Code, rec.Body.String())
		}
	})
}

// TestAuthenticationAndRateLimit 验证 401、失败 10 次后 429 + Retry-After，以及有效令牌不受限流影响。
func TestAuthenticationAndRateLimit(t *testing.T) {
	t.Run("缺少令牌", func(t *testing.T) {
		server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
		rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("缺少令牌应 401，实际 %d: %s", rec.Code, rec.Body.String())
		}
		assertNoWildcardCORS(t, rec)
	})

	t.Run("累计十次失败尝试后限流", func(t *testing.T) {
		backend := &fakeBackend{status: StatusPayload{LibraryStatus: "ready", LibraryName: "灵感库"}}
		server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
		token := pairForToken(t, server, testExtensionID) // 已用掉 1 次「配对请求」配额

		// 契约口径：1 分钟内「无效 Token 或配对请求」累计 10 次后返回 429。
		attempts := 0
		for {
			rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{token: "wrong-token"})
			if rec.Code == http.StatusTooManyRequests {
				if retry := rec.Header().Get("Retry-After"); retry == "" || retry == "0" {
					t.Fatalf("429 必须带有效的 Retry-After，实际 %q", retry)
				}
				if code, _ := errorBody(t, rec); code != "rate_limited" {
					t.Fatalf("限流错误码应为 rate_limited，实际 %q", code)
				}
				break
			}
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("无效令牌应 401，实际 %d: %s", rec.Code, rec.Body.String())
			}
			assertNoWildcardCORS(t, rec)
			attempts++
			if attempts > DefaultRateLimitFailures+1 {
				t.Fatal("累计超过上限仍未触发 429")
			}
		}
		if attempts != DefaultRateLimitFailures-1 {
			t.Fatalf("应允许 %d 次无效令牌（另有 1 次配对请求），实际 %d 次", DefaultRateLimitFailures-1, attempts)
		}

		// 有效令牌不受失败限流影响
		rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{token: token})
		if rec.Code != http.StatusOK {
			t.Fatalf("有效令牌必须照常可用，实际 %d: %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
			t.Fatalf("已配对来源应收到精确 ACAO，实际 %q", got)
		}
	})
}

// TestStatusMapping 验证四种库状态映射且响应不含绝对路径。
func TestStatusMapping(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"ready", "ready"},
		{"unmounted", "unmounted"},
		{"read_only", "read_only"},
		{"disconnected", "disconnected"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			backend := &fakeBackend{status: StatusPayload{
				LibraryStatus: tc.raw,
				LibraryName:   "/Users/tree/Documents/灵感库",
			}}
			server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
			token := pairForToken(t, server, testExtensionID)

			rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{token: token, omitOrigin: true})
			if rec.Code != http.StatusOK {
				t.Fatalf("status 应 200（GET 允许不带 Origin），实际 %d: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				LibraryStatus string `json:"library_status"`
				LibraryName   string `json:"library_name"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.LibraryStatus != tc.want {
				t.Fatalf("状态映射不符: %q", body.LibraryStatus)
			}
			if strings.Contains(body.LibraryName, "/") || strings.Contains(body.LibraryName, `\`) {
				t.Fatalf("响应绝不能包含路径: %q", body.LibraryName)
			}
			if body.LibraryName != "灵感库" {
				t.Fatalf("展示名应取末级目录名: %q", body.LibraryName)
			}
		})
	}
}

// TestClipRequiresOriginForWrites 验证写请求必须带已配对的扩展 Origin。
func TestClipRequiresOriginForWrites(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)

	rec := jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]string{
		"kind": "link", "url": "https://example.com",
	}, requestOptions{token: token, omitOrigin: true})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("缺少 Origin 的写请求应 403，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if backend.clipCount() != 0 {
		t.Fatal("被拒绝的请求不能进业务层")
	}

	otherID := "ponmlkjihgfedcbaponmlkjihgfedcba"
	rec = jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]string{
		"kind": "link", "url": "https://example.com",
	}, requestOptions{token: token, origin: "chrome-extension://" + otherID})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("来源与令牌绑定扩展不一致应 403，实际 %d: %s", rec.Code, rec.Body.String())
	}
}

// TestClipMultipartPassesBytes 验证 multipart 图片字节与字段原样交给业务层。
func TestClipMultipartPassesBytes(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)
	imageBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x11, 0x22}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("kind", "image")
	_ = writer.WriteField("name", "网页图片.png")
	_ = writer.WriteField("url", "https://example.com/pic.png")
	_ = writer.WriteField("source_url", "https://example.com/page")
	_ = writer.WriteField("title", "网页图片")
	_ = writer.WriteField("note", "顺手收的")
	part, err := writer.CreateFormFile("file", "网页图片.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(imageBytes); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	rec := doRequest(t, server, http.MethodPost, "/v1/items/clip", buf.Bytes(), requestOptions{
		token:   token,
		headers: map[string]string{"Content-Type": writer.FormDataContentType()},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("multipart 收容应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK     bool   `json:"ok"`
		ItemID string `json:"item_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.ItemID != "a-1" {
		t.Fatalf("响应字段不符: %+v", resp)
	}
	backend.mu.Lock()
	calls := append([]ClipRequest(nil), backend.clipCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("业务层应收到 1 次收容，实际 %d", len(calls))
	}
	got := calls[0]
	if string(got.ImageBytes) != string(imageBytes) {
		t.Fatalf("图片字节在桥接层被改动: %v", got.ImageBytes)
	}
	if got.Kind != "image" || got.URL != "https://example.com/pic.png" || got.SourceURL != "https://example.com/page" || got.Title != "网页图片" || got.Note != "顺手收的" {
		t.Fatalf("multipart 文本字段解析不符: %+v", got)
	}
	if got.FileName != "网页图片.png" {
		t.Fatalf("文件名未传递: %q", got.FileName)
	}
}

// TestClipMultipartMissingFile 验证缺 file 字段返回 422。
func TestClipMultipartMissingFile(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("kind", "image")
	_ = writer.Close()
	rec := doRequest(t, server, http.MethodPost, "/v1/items/clip", buf.Bytes(), requestOptions{
		token:   token,
		headers: map[string]string{"Content-Type": writer.FormDataContentType()},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("缺少 file 应 422，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if backend.clipCount() != 0 {
		t.Fatal("缺文件不能进入业务层")
	}
}

// TestPayloadLimits 验证 JSON 与 multipart 的大小上限返回 413。
func TestPayloadLimits(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.MaxJSONBytes = 512
		opts.MaxImageBytes = 256
		opts.MaxMultipartBytes = 2048
	})
	token := pairForToken(t, server, testExtensionID)

	bigBody := map[string]string{"kind": "link", "url": "https://example.com/" + strings.Repeat("x", 800)}
	rec := jsonRequest(t, server, http.MethodPost, "/v1/items/clip", bigBody, requestOptions{token: token})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大 JSON 应 413，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if backend.clipCount() != 0 {
		t.Fatal("超大请求不能进入业务层")
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("kind", "image")
	part, err := writer.CreateFormFile("file", "big.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(bytes.Repeat([]byte{0xAB}, 300)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, server, http.MethodPost, "/v1/items/clip", buf.Bytes(), requestOptions{
		token:   token,
		headers: map[string]string{"Content-Type": writer.FormDataContentType()},
	})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超过单图上限应 413，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if backend.clipCount() != 0 {
		t.Fatal("超大图片不能进入业务层")
	}
}

// TestCheckValidationAndResponse 验证 check 的参数校验与响应形状。
func TestCheckValidationAndResponse(t *testing.T) {
	backend := &fakeBackend{existing: []string{"111"}}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)

	rec := jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/check", map[string]any{
		"tweet_ids": []string{"111", "abc"},
	}, requestOptions{token: token})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非纯数字推文 ID 应 400，实际 %d: %s", rec.Code, rec.Body.String())
	}

	rec = jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/check", map[string]any{
		"tweet_ids": []string{"111", "222"},
	}, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("check 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Existing []string `json:"existing_ids"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if strings.Join(body.Existing, ",") != "111" {
		t.Fatalf("existing_ids 不符: %v", body.Existing)
	}
	backend.mu.Lock()
	checked := backend.checked[len(backend.checked)-1]
	backend.mu.Unlock()
	if strings.Join(checked, ",") != "111,222" {
		t.Fatalf("业务层收到的 ID 不符: %v", checked)
	}

	// 空列表也必须返回 JSON 数组而不是 null
	backend.existing = nil
	rec = jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/check", map[string]any{
		"tweet_ids": []string{},
	}, requestOptions{token: token})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"existing_ids":[]`) {
		t.Fatalf("空结果应为空数组: %d %s", rec.Code, rec.Body.String())
	}

	// 超过 500 个 → 400
	tooMany := make([]string, 0, MaxCheckTweetIDs+1)
	for i := 0; i <= MaxCheckTweetIDs; i++ {
		tooMany = append(tooMany, fmt.Sprintf("%d", 1000000+i))
	}
	rec = jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/check", map[string]any{
		"tweet_ids": tooMany,
	}, requestOptions{token: token})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超过 %d 个 ID 应 400，实际 %d", MaxCheckTweetIDs, rec.Code)
	}
}

// TestSyncPreparation 验证 base64 解码在 handler 完成、非法条目只影响自己、条目数上限。
func TestSyncPreparation(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)

	imageBytes := []byte("PNGDATA-1234")
	payload := map[string]any{
		"source":      "x_bookmark",
		"folder_name": "设计",
		"tags":        []string{"x-bookmark"},
		"items": []map[string]any{
			{
				"external_source": "x_bookmark",
				"external_id":     "111#0",
				"tweet_id":        "111",
				"kind":            "image",
				"name":            "X-a-111-1.png",
				"url":             "https://x.com/a/status/111",
				"media_index":     0,
				"media_total":     1,
				"image": map[string]any{
					"url":         "https://pbs.twimg.com/media/1.png",
					"filename":    "X-a-111-1.png",
					"data_base64": base64.StdEncoding.EncodeToString(imageBytes),
				},
			},
			{
				"external_source": "x_bookmark",
				"external_id":     "222#0",
				"tweet_id":        "222",
				"kind":            "image",
				"name":            "X-a-222-1.png",
				"url":             "https://x.com/a/status/222",
				"image": map[string]any{
					"url":            "https://example.com/media/2.png",
					"filename":       "X-a-222-1.png",
					"inline_omitted": true,
				},
			},
			{
				"external_id": "333#0",
				"kind":        "sticker",
				"url":         "https://x.com/a/status/333",
			},
			{
				"external_id": "",
				"kind":        "note",
			},
		},
	}
	rec := jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", payload, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("sync 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	batch, ok := backend.lastSync()
	if !ok {
		t.Fatal("业务层没有收到同步批次")
	}
	if len(batch.Items) != 4 {
		t.Fatalf("条目数不符: %d", len(batch.Items))
	}
	if string(batch.Items[0].ImageBytes) != string(imageBytes) {
		t.Fatalf("图片字节解码不符: %v", batch.Items[0].ImageBytes)
	}
	if batch.Items[0].Image != nil && batch.Items[0].Image.DataBase64 != "" {
		t.Fatal("base64 明文不应继续传给主线程")
	}
	if batch.Items[0].PrepareError != "" {
		t.Fatalf("合法图片条目不应有 PrepareError: %q", batch.Items[0].PrepareError)
	}
	if batch.Items[1].PrepareError != "" {
		t.Fatalf("inline_omitted 图片应交给业务层判定 failed: %q", batch.Items[1].PrepareError)
	}
	if len(batch.Items[1].ImageBytes) != 0 {
		t.Fatal("inline_omitted 条目不应有字节")
	}
	if batch.Items[2].PrepareError == "" || !strings.Contains(batch.Items[2].PrepareError, "不支持的条目类型") {
		t.Fatalf("未知类型应标记 PrepareError: %q", batch.Items[2].PrepareError)
	}
	if batch.Items[3].PrepareError == "" {
		t.Fatal("缺少 external_id 应标记 PrepareError")
	}

	// 非法 base64 只影响该条
	payload["items"] = []map[string]any{{
		"external_id": "444#0",
		"kind":        "image",
		"url":         "https://x.com/a/status/444",
		"image":       map[string]any{"url": "https://pbs.twimg.com/media/3.png", "data_base64": "not-base64!!"},
	}}
	rec = jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", payload, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("非法 base64 不应整批失败: %d %s", rec.Code, rec.Body.String())
	}
	batch, _ = backend.lastSync()
	if batch.Items[0].PrepareError == "" || !strings.Contains(batch.Items[0].PrepareError, "base64") {
		t.Fatalf("非法 base64 应标记 PrepareError: %q", batch.Items[0].PrepareError)
	}

	// 条目数上限
	items := make([]map[string]any, 0, MaxSyncItems+1)
	for i := 0; i <= MaxSyncItems; i++ {
		items = append(items, map[string]any{"external_id": fmt.Sprintf("%d", i), "kind": "note"})
	}
	rec = jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark",
		"items":  items,
	}, requestOptions{token: token})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超过 %d 条应 413，实际 %d", MaxSyncItems, rec.Code)
	}

	// 来源不符
	rec = jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "other",
		"items":  []map[string]any{},
	}, requestOptions{token: token})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("未知来源应 400，实际 %d", rec.Code)
	}
}

// TestSyncResponseShape 验证业务层结果原样回给扩展，errors 至少是空数组。
func TestSyncResponseShape(t *testing.T) {
	backend := &fakeBackend{syncFn: func(batch SyncBatch) (SyncResult, error) {
		return SyncResult{Inserted: 2, Updated: 1, Skipped: 3, Failed: 1, Errors: []ItemError{{ExternalID: "9#0", Message: "没图片字节"}}}, nil
	}}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)

	rec := jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark", "items": []map[string]any{},
	}, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("sync 应 200，实际 %d", rec.Code)
	}
	var body struct {
		Inserted int `json:"inserted"`
		Updated  int `json:"updated"`
		Skipped  int `json:"skipped"`
		Failed   int `json:"failed"`
		Errors   []struct {
			ExternalID string `json:"external_id"`
			Message    string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Inserted != 2 || body.Updated != 1 || body.Skipped != 3 || body.Failed != 1 {
		t.Fatalf("计数不符: %+v", body)
	}
	if len(body.Errors) != 1 || body.Errors[0].ExternalID != "9#0" {
		t.Fatalf("errors 不符: %+v", body.Errors)
	}
}

// TestBackendErrorMapping 验证业务错误的状态码与错误码原样返回。
func TestBackendErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "未挂载库", err: Errorf(409, "library_unmounted", "尚未挂载资产库"), status: 409, code: "library_unmounted"},
		{name: "只读库", err: Errorf(423, "library_read_only", "库只读"), status: 423, code: "library_read_only"},
		{name: "离线库", err: Errorf(503, "library_disconnected", "库离线"), status: 503, code: "library_disconnected"},
		{name: "内部错误", err: fmt.Errorf("sqlite 写入失败"), status: 500, code: "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := &fakeBackend{clipFn: func(ClipRequest) (string, error) { return "", tc.err }}
			server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
			token := pairForToken(t, server, testExtensionID)
			rec := jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]any{
				"kind": "link", "url": "https://example.com",
			}, requestOptions{token: token})
			if rec.Code != tc.status {
				t.Fatalf("状态码不符: want %d got %d (%s)", tc.status, rec.Code, rec.Body.String())
			}
			if code, _ := errorBody(t, rec); code != tc.code {
				t.Fatalf("错误码不符: want %q got %q", tc.code, code)
			}
		})
	}
}

// TestCallTimeoutReturns500 验证闭包始终没开始执行时（主线程一直忙）返回 500 而不是 503。
func TestCallTimeoutReturns500(t *testing.T) {
	backend := &fakeBackend{delay: 400 * time.Millisecond}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 80 * time.Millisecond
	})
	token := pairForToken(t, server, testExtensionID)
	rec := jsonRequest(t, server, http.MethodPost, "/v1/items/clip", map[string]any{
		"kind": "link", "url": "https://example.com",
	}, requestOptions{token: token})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("主线程超时应 500，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if code, _ := errorBody(t, rec); code != "main_thread_timeout" {
		t.Fatalf("超时错误码不符: %q", code)
	}
}

// TestPreflight 验证 CORS 预检：已配对来源放行并带私有网络头，未配对/网页来源拒绝。
func TestPreflight(t *testing.T) {
	backend := &fakeBackend{}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)

	// 配对前 /v1/pair 的预检必须放行（PNA 预检先于配对请求）
	rec := doRequest(t, server, http.MethodOptions, "/v1/pair", nil, requestOptions{
		headers: map[string]string{"Access-Control-Request-Method": "POST", "Access-Control-Request-Private-Network": "true"},
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("/v1/pair 预检应 204，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != testOrigin {
		t.Fatalf("预检 ACAO 应为精确来源，实际 %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	if rec.Header().Get("Access-Control-Allow-Methods") != "GET, POST" {
		t.Fatalf("预检 Allow-Methods 不符: %q", rec.Header().Get("Access-Control-Allow-Methods"))
	}
	if rec.Header().Get("Access-Control-Allow-Headers") != "Authorization, Content-Type" {
		t.Fatalf("预检 Allow-Headers 不符: %q", rec.Header().Get("Access-Control-Allow-Headers"))
	}
	if rec.Header().Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatal("预检必须允许私有网络访问")
	}

	// 未配对来源对数据接口的预检应拒绝
	rec = doRequest(t, server, http.MethodOptions, "/v1/status", nil, requestOptions{})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("未配对来源预检应 403，实际 %d", rec.Code)
	}
	// 网页来源预检一律拒绝
	rec = doRequest(t, server, http.MethodOptions, "/v1/pair", nil, requestOptions{origin: "https://evil.example"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("网页来源预检应 403，实际 %d", rec.Code)
	}
	assertNoWildcardCORS(t, rec)
}

// TestPairingLimit 验证同时最多保留 8 个扩展配对。
func TestPairingLimit(t *testing.T) {
	server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
	ids := make([]string, 0, MaxPairings+1)
	for i := 0; i <= MaxPairings; i++ {
		// 32 位 a–p：每轮换一个字母，保证 9 个 ID 互不相同
		ids = append(ids, strings.Repeat(string(rune('a'+i)), 32))
	}
	for i, id := range ids {
		origin := "chrome-extension://" + id
		rec := jsonRequest(t, server, http.MethodPost, "/v1/pair", map[string]string{
			"client_name": fmt.Sprintf("扩展 %d", i+1), "extension_id": id,
		}, requestOptions{origin: origin})
		if i < MaxPairings {
			if rec.Code != http.StatusOK {
				t.Fatalf("第 %d 个扩展配对失败: %d %s", i+1, rec.Code, rec.Body.String())
			}
			continue
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("超过 %d 个扩展应拒绝配对，实际 %d: %s", MaxPairings, rec.Code, rec.Body.String())
		}
		if code, _ := errorBody(t, rec); code != "pairing_limit" {
			t.Fatalf("错误码应为 pairing_limit，实际 %q", code)
		}
	}
	if count := server.PairingCount(); count != MaxPairings {
		t.Fatalf("配对数量应为 %d，实际 %d", MaxPairings, count)
	}
}

// TestRepairReplacesToken 验证同一扩展重新配对时旧令牌作废、新令牌可用。
func TestRepairReplacesToken(t *testing.T) {
	backend := &fakeBackend{status: StatusPayload{LibraryStatus: "ready", LibraryName: "库"}}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	oldToken := pairForToken(t, server, testExtensionID)
	newToken := pairForToken(t, server, testExtensionID)

	rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{token: oldToken})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("重新配对后旧令牌应失效，实际 %d", rec.Code)
	}
	rec = doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{token: newToken})
	if rec.Code != http.StatusOK {
		t.Fatalf("重新配对后的新令牌应可用，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if count := server.PairingCount(); count != 1 {
		t.Fatalf("同一扩展只应保留一条配对记录，实际 %d", count)
	}
}

// TestRevokeAll 验证「断开浏览器扩展连接」后全部令牌失效且凭证文件清空。
func TestRevokeAll(t *testing.T) {
	backend := &fakeBackend{status: StatusPayload{LibraryStatus: "ready", LibraryName: "库"}}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
	otherID := "ponmlkjihgfedcbaponmlkjihgfedcba"
	tokenA := pairForToken(t, server, testExtensionID)
	tokenB := pairForToken(t, server, otherID)

	removed, err := server.RevokeAll()
	if err != nil {
		t.Fatalf("撤销全部失败: %v", err)
	}
	if removed != 2 {
		t.Fatalf("撤销数量不符: %d", removed)
	}
	for _, pair := range []struct{ token, origin string }{
		{tokenA, testOrigin},
		{tokenB, "chrome-extension://" + otherID},
	} {
		rec := doRequest(t, server, http.MethodGet, "/v1/status", nil, requestOptions{token: pair.token, origin: pair.origin})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("撤销后令牌必须失效，实际 %d: %s", rec.Code, rec.Body.String())
		}
	}
	data, err := os.ReadFile(server.pairs.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"pairings": []`) {
		t.Fatalf("撤销后凭证文件应清空配对列表: %s", data)
	}
}

// TestServerStartPortConflict 验证端口被占用时 Start 返回明确错误。
func TestServerStartPortConflict(t *testing.T) {
	dir := t.TempDir()
	first, err := New(Options{
		Port:        -1,
		PairingPath: filepath.Join(dir, "one.json"),
		Backend:     &fakeBackend{},
		Approver:    &fakeApprover{approve: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(); err != nil {
		t.Fatalf("第一个服务启动失败: %v", err)
	}
	t.Cleanup(first.Stop)

	second, err := New(Options{
		Port:        first.Port(),
		PairingPath: filepath.Join(dir, "two.json"),
		Backend:     &fakeBackend{},
		Approver:    &fakeApprover{approve: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = second.Start()
	if err == nil {
		second.Stop()
		t.Fatal("端口被占用时必须返回错误")
	}
	if !strings.Contains(err.Error(), "被占用") {
		t.Fatalf("错误信息应说明端口被占用: %v", err)
	}
}

// TestServerStartDynamicPortFallsForward 验证动态区间首端口被占用时自动顺延到下一个端口。
func TestServerStartDynamicPortFallsForward(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { busy.Close() })
	occupiedPort := busy.Addr().(*net.TCPAddr).Port
	nextPort := occupiedPort + 1

	// 先确认区间内下一个端口当前空闲（小概率竞争，测试环境可接受），否则跳过避免假失败。
	probe, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", nextPort))
	if err != nil {
		t.Skip("下一个端口当前不可用，跳过本次顺延测试")
	}
	probe.Close()

	dir := t.TempDir()
	server, err := New(Options{
		Port:           0,
		PortRangeStart: occupiedPort,
		PortRangeEnd:   nextPort,
		PairingPath:    filepath.Join(dir, "bridge-pairing.json"),
		Backend:        &fakeBackend{},
		Approver:       &fakeApprover{approve: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("动态端口启动失败: %v", err)
	}
	t.Cleanup(server.Stop)
	if got := server.Port(); got != nextPort {
		t.Fatalf("应顺延绑定到区间内下一个端口: got=%d want=%d", got, nextPort)
	}
}

// TestServerStartDynamicPortRangeFullFallsBackToOS 验证动态区间全部被占用时回退系统分配端口。
func TestServerStartDynamicPortRangeFullFallsBackToOS(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { busy.Close() })
	occupiedPort := busy.Addr().(*net.TCPAddr).Port

	dir := t.TempDir()
	// 区间只有这一个端口，且已被占满。
	server, err := New(Options{
		Port:           0,
		PortRangeStart: occupiedPort,
		PortRangeEnd:   occupiedPort,
		PairingPath:    filepath.Join(dir, "bridge-pairing.json"),
		Backend:        &fakeBackend{},
		Approver:       &fakeApprover{approve: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("区间全满时应回退系统分配端口而不是报错: %v", err)
	}
	t.Cleanup(server.Stop)
	if got := server.Port(); got == occupiedPort || got == 0 {
		t.Fatalf("回退端口应是系统分配的另一个有效端口: got=%d", got)
	}
}

// TestServerRuntimePortFileLifecycle 验证 Start 写入运行时端口文件、Stop 后按 PID 归属清理。
func TestServerRuntimePortFileLifecycle(t *testing.T) {
	dir := t.TempDir()
	// 放进尚不存在的子目录，才能真实验证 writeRuntimePort 自己新建目录时的 0700 权限；
	// 若直接用 t.TempDir() 根目录，MkdirAll 对已存在目录不会改权限，断言会失真。
	rPath := filepath.Join(dir, "assetry", "bridge-runtime.json")
	server, err := New(Options{
		Port:            -1, // 测试用：由系统分配，不碰本机真实的 41627
		RuntimePortPath: rPath,
		PairingPath:     filepath.Join(dir, "bridge-pairing.json"),
		Backend:         &fakeBackend{},
		Approver:        &fakeApprover{approve: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	data, err := os.ReadFile(rPath)
	if err != nil {
		t.Fatalf("应已写入运行时端口文件: %v", err)
	}
	var payload runtimePortFile
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("运行时端口文件不是合法 JSON: %v", err)
	}
	if payload.Port != server.Port() {
		t.Fatalf("运行时端口文件记录端口不符: got=%d want=%d", payload.Port, server.Port())
	}
	if payload.PID != os.Getpid() {
		t.Fatalf("运行时端口文件应记录当前进程 PID: got=%d want=%d", payload.PID, os.Getpid())
	}
	if _, err := time.Parse(time.RFC3339, payload.StartedAt); err != nil {
		t.Fatalf("started_at 应是 RFC3339: %v", err)
	}
	if info, err := os.Stat(filepath.Dir(rPath)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("运行时端口文件目录权限应为 0700: %v / %v", err, info)
	}
	if info, err := os.Stat(rPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("运行时端口文件权限应为 0600: %v / %v", err, info)
	}

	server.Stop()
	if _, err := os.Stat(rPath); !os.IsNotExist(err) {
		t.Fatalf("Stop 后应清理归属本进程的运行时端口文件: err=%v", err)
	}
}

// TestRuntimePortFileNotRemovedWhenPIDMismatch 验证 PID 不匹配时绝不误删其他实例的运行时端口文件。
func TestRuntimePortFileNotRemovedWhenPIDMismatch(t *testing.T) {
	dir := t.TempDir()
	rPath := filepath.Join(dir, "bridge-runtime.json")
	foreign := runtimePortFile{
		Port:      41630,
		PID:       os.Getpid() + 999, // 伪造的另一进程 PID
		StartedAt: time.Now().Format(time.RFC3339),
	}
	data, err := json.Marshal(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := removeRuntimePortIfOwned(rPath); err != nil {
		t.Fatalf("PID 不匹配时不应报错: %v", err)
	}
	if _, err := os.Stat(rPath); err != nil {
		t.Fatalf("PID 不匹配的运行时端口文件不应被删除: %v", err)
	}
}

// TestResolvePortFromEnvAndLegacyCompat 验证 ResolvePortFromEnv 的三种返回形态，以及 PortFromEnv 的向后兼容。
func TestResolvePortFromEnvAndLegacyCompat(t *testing.T) {
	t.Setenv(PortEnvVar, "")
	port, explicit, err := ResolvePortFromEnv()
	if err != nil || explicit || port != 0 {
		t.Fatalf("未设置环境变量时应返回 (0, false, nil): port=%d explicit=%v err=%v", port, explicit, err)
	}
	legacy, err := PortFromEnv()
	if err != nil || legacy != DefaultPort {
		t.Fatalf("PortFromEnv 未设置时应兼容返回默认端口: legacy=%d err=%v", legacy, err)
	}

	t.Setenv(PortEnvVar, "50000")
	port, explicit, err = ResolvePortFromEnv()
	if err != nil || !explicit || port != 50000 {
		t.Fatalf("设置合法端口时应返回 (port, true, nil): port=%d explicit=%v err=%v", port, explicit, err)
	}
	legacy, err = PortFromEnv()
	if err != nil || legacy != 50000 {
		t.Fatalf("PortFromEnv 应原样返回合法端口: legacy=%d err=%v", legacy, err)
	}

	t.Setenv(PortEnvVar, "80")
	if _, _, err := ResolvePortFromEnv(); err == nil {
		t.Fatal("非法端口应返回错误")
	}
}

// TestMethodNotAllowed 验证错误方法返回 405 且带 Allow 头。
func TestMethodNotAllowed(t *testing.T) {
	server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
	rec := doRequest(t, server, http.MethodGet, "/v1/pair", nil, requestOptions{})
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /v1/pair 应 405，实际 %d", rec.Code)
	}
	if rec.Header().Get("Allow") != "POST" {
		t.Fatalf("405 应带 Allow: POST，实际 %q", rec.Header().Get("Allow"))
	}
}

// TestUnknownPath 验证未知路径 404。
func TestUnknownPath(t *testing.T) {
	server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
	rec := doRequest(t, server, http.MethodGet, "/v1/nope", nil, requestOptions{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知路径应 404，实际 %d", rec.Code)
	}
}

// TestPairingCredentialReload 验证重新构造服务时能复用已落盘的令牌，且文件损坏时明确报错。
func TestPairingCredentialReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge-pairing.json")
	approver := &fakeApprover{approve: true}
	server, err := New(Options{Port: DefaultPort, PairingPath: path, Backend: &fakeBackend{}, Approver: approver})
	if err != nil {
		t.Fatal(err)
	}
	token := pairForToken(t, server, testExtensionID)

	reloaded, err := New(Options{Port: DefaultPort, PairingPath: path, Backend: &fakeBackend{status: StatusPayload{LibraryStatus: "ready", LibraryName: "库"}}, Approver: approver})
	if err != nil {
		t.Fatalf("重新加载配对凭证失败: %v", err)
	}
	t.Cleanup(reloaded.Stop)
	rec := doRequest(t, reloaded, http.MethodGet, "/v1/status", nil, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("重启后旧令牌应继续可用，实际 %d: %s", rec.Code, rec.Body.String())
	}

	brokenPath := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(brokenPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Port: DefaultPort, PairingPath: brokenPath, Backend: &fakeBackend{}, Approver: approver}); err == nil {
		t.Fatal("配对凭证文件损坏时必须明确报错，不能静默当成未配对")
	}
}

// startedBackend 模拟「闭包已经开始执行」的后端：先标记开始，再故意拖过 CallTimeout 才返回。
type startedBackend struct {
	fakeBackend
	delay time.Duration
}

func (b *startedBackend) SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error) {
	if !call.MarkStarted() {
		return SyncResult{}, Errorf(http.StatusInternalServerError, "canceled", "已被取消")
	}
	time.Sleep(b.delay)
	return SyncResult{Inserted: len(batch.Items), Errors: []ItemError{}}, nil
}

// queuedBackend 模拟「闭包还没开始执行」的后端：把闭包塞进队列里一直不跑。
type queuedBackend struct {
	fakeBackend
	mu      sync.Mutex
	queued  []*Call
	release chan struct{}
	// finished 在闭包被放出来、做完取消判断后收到通知，测试据此再检查结果
	finished chan struct{}
}

func (b *queuedBackend) SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error) {
	b.mu.Lock()
	b.queued = append(b.queued, call)
	b.mu.Unlock()
	<-b.release
	// 闭包终于被主线程执行：已被取消就什么都不做
	started := call.MarkStarted()
	if b.finished != nil {
		b.finished <- struct{}{}
	}
	if !started {
		return SyncResult{}, Errorf(http.StatusInternalServerError, "canceled", "已被取消")
	}
	return SyncResult{Inserted: len(batch.Items), Errors: []ItemError{}}, nil
}

// TestCallGuardSemantics 验证 Call 的取消语义：取消前可拦下闭包，开始执行后无法取消。
func TestCallGuardSemantics(t *testing.T) {
	call := NewCall()
	executed := false
	if !call.Cancel() {
		t.Fatal("还没开始执行时应能取消")
	}
	call.Guard(func() { executed = true })
	if executed {
		t.Fatal("被取消的闭包绝不能执行")
	}
	if call.MarkStarted() {
		t.Fatal("取消后 MarkStarted 必须返回 false")
	}

	started := NewCall()
	if !started.MarkStarted() {
		t.Fatal("首次 MarkStarted 应成功")
	}
	if started.Cancel() {
		t.Fatal("已开始执行的调用无法取消")
	}
	ran := false
	started.Guard(func() { ran = true })
	if !ran {
		t.Fatal("已开始执行的闭包应继续跑完")
	}
}

// TestCallTimeoutWhenStartedReturnsRealResult 验证审查 B5 第 3 条：
// 闭包已开始执行时，handler 等它跑完返回真实结果，而不是中途报 500。
func TestCallTimeoutWhenStartedReturnsRealResult(t *testing.T) {
	backend := &startedBackend{delay: 200 * time.Millisecond}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 50 * time.Millisecond
	})
	token := pairForToken(t, server, testExtensionID)

	start := time.Now()
	rec := jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark",
		"items":  []map[string]any{{"external_id": "1", "kind": "note"}},
	}, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("闭包已开始执行时必须返回真实结果，实际 %d: %s", rec.Code, rec.Body.String())
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("应等闭包跑完再返回，实际只等了 %s", elapsed)
	}
	var result struct {
		Inserted int `json:"inserted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 1 {
		t.Fatalf("应返回闭包的真实结果: %+v", result)
	}
}

// TestCallTimeoutBeforeStartReturns500AndCancels 验证审查 B5 第 4 条：
// 到点闭包还没开始执行时返回 500 main_thread_timeout，并置上取消标记（之后闭包绝不执行）。
func TestCallTimeoutBeforeStartReturns500AndCancels(t *testing.T) {
	backend := &queuedBackend{release: make(chan struct{}), finished: make(chan struct{}, 4)}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 60 * time.Millisecond
	})
	token := pairForToken(t, server, testExtensionID)

	rec := jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark",
		"items":  []map[string]any{{"external_id": "1", "kind": "note"}},
	}, requestOptions{token: token})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("闭包没开始执行时应 500，实际 %d: %s", rec.Code, rec.Body.String())
	}
	code, message := errorBody(t, rec)
	if code != "main_thread_timeout" {
		t.Fatalf("错误码应为 main_thread_timeout，实际 %q", code)
	}
	if !strings.Contains(message, "本次未写入，可重试") {
		t.Fatalf("message 必须写明本次未写入可重试: %q", message)
	}

	// 放开队列：闭包已经被取消，必须什么都不做
	backend.mu.Lock()
	queued := append([]*Call(nil), backend.queued...)
	backend.mu.Unlock()
	if len(queued) != 1 {
		t.Fatalf("应只投递了 1 次业务调用，实际 %d", len(queued))
	}
	close(backend.release)
	waitQueuedFinished(t, backend)
	if queued[0].Started() {
		t.Fatal("超时后闭包不应开始执行")
	}
}

// waitQueuedFinished 等排队的闭包被放出来并做完取消判断（审查 A6）。
// 不能靠固定睡眠：实现有错时闭包可能还没来得及运行，测试会误判通过。
func waitQueuedFinished(t *testing.T, backend *queuedBackend) {
	t.Helper()
	select {
	case <-backend.finished:
	case <-time.After(2 * time.Second):
		t.Fatal("放开队列后闭包没有运行")
	}
}

// TestCallStopBeforeStartReturns500AndCancels 验证审查 A3：服务退出时闭包还没开始执行，
// handler 返回 500 bridge_stopped（写明本次未写入），闭包之后被放出来也什么都不做。
func TestCallStopBeforeStartReturns500AndCancels(t *testing.T) {
	backend := &queuedBackend{release: make(chan struct{}), finished: make(chan struct{}, 4)}
	server := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.CallTimeout = 10 * time.Second // 足够长：返回只能来自退出路径，不能来自超时
	})
	token := pairForToken(t, server, testExtensionID)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- jsonRequest(t, server, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
			"source": "x_bookmark",
			"items":  []map[string]any{{"external_id": "1", "kind": "note"}},
		}, requestOptions{token: token})
	}()

	// 等业务调用排进队列，再退出服务
	waitUntil := time.Now().Add(2 * time.Second)
	for {
		backend.mu.Lock()
		queuedCount := len(backend.queued)
		backend.mu.Unlock()
		if queuedCount == 1 {
			break
		}
		if time.Now().After(waitUntil) {
			t.Fatalf("业务调用没有进入队列，实际 %d 次", queuedCount)
		}
		time.Sleep(5 * time.Millisecond)
	}
	server.Stop()

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("服务退出后 handler 应立即返回")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("退出时闭包没开始执行应 500，实际 %d: %s", rec.Code, rec.Body.String())
	}
	code, message := errorBody(t, rec)
	if code != "bridge_stopped" {
		t.Fatalf("错误码应为 bridge_stopped，实际 %q", code)
	}
	if !strings.Contains(message, "本次未写入") {
		t.Fatalf("message 必须写明本次未写入: %q", message)
	}

	// 放开队列：闭包已经被取消，必须什么都不做
	backend.mu.Lock()
	queued := append([]*Call(nil), backend.queued...)
	backend.mu.Unlock()
	close(backend.release)
	waitQueuedFinished(t, backend)
	if queued[0].Started() {
		t.Fatal("服务退出后闭包不应开始执行")
	}
}

// TestHealthChallengeProofVerifiesPairedExtensionWithoutToken 验证 /v1/health?nonce 仅对已配对扩展返回
// 基于 TokenSHA256 的身份证明，未配对扩展与无 nonce 请求不泄露任何证明信息。
func TestHealthChallengeProofVerifiesPairedExtensionWithoutToken(t *testing.T) {
	server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
	token, err := server.pairs.Add(testExtensionID, "assetry 扩展 (Chrome)")
	if err != nil {
		t.Fatalf("配对失败: %v", err)
	}
	nonce := "0123456789abcdef0123456789abcdef"

	// 1. 已配对扩展带 nonce：返回正确 auth_proof
	rec := doRequest(t, server, http.MethodGet, "/v1/health?nonce="+nonce, nil, requestOptions{})
	if rec.Code != http.StatusOK {
		t.Fatalf("health 应返回 200，实际 %d", rec.Code)
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析 health 响应失败: %v", err)
	}
	wantProof, ok := server.pairs.HealthProof(testExtensionID, nonce)
	if !ok || payload["auth_proof"] == "" || payload["auth_proof"] != wantProof {
		t.Fatalf("auth_proof 不匹配: got=%q want=%q", payload["auth_proof"], wantProof)
	}
	// 核实公式与扩展侧完全一致：SHA256("assetry-health-v1:" + SHA256(token) + ":" + extID + ":" + nonce)
	expectedFormula := hashToken("assetry-health-v1:" + hashToken(token) + ":" + testExtensionID + ":" + nonce)
	if payload["auth_proof"] != expectedFormula {
		t.Fatalf("auth_proof 与跨端约定公式不一致: got=%q want=%q", payload["auth_proof"], expectedFormula)
	}

	// 2. 未配对扩展带 nonce：不返回 auth_proof
	unpairedOrigin := "chrome-extension://" + strings.Repeat("b", 32)
	rec2 := doRequest(t, server, http.MethodGet, "/v1/health?nonce="+nonce, nil, requestOptions{origin: unpairedOrigin})
	var payload2 map[string]string
	_ = json.Unmarshal(rec2.Body.Bytes(), &payload2)
	if payload2["auth_proof"] != "" {
		t.Fatalf("未配对扩展不应收到 auth_proof: %+v", payload2)
	}

	// 3. 过短/非法 nonce：忽略，不返回 auth_proof
	rec3 := doRequest(t, server, http.MethodGet, "/v1/health?nonce=short", nil, requestOptions{})
	var payload3 map[string]string
	_ = json.Unmarshal(rec3.Body.Bytes(), &payload3)
	if payload3["auth_proof"] != "" {
		t.Fatalf("非法 nonce 不应返回 auth_proof: %+v", payload3)
	}
}

func TestHealthChallengeAcceptsPairedRefererWithoutOrigin(t *testing.T) {
	server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
	if _, err := server.pairs.Add(testExtensionID, "assetry 扩展 (Chrome)"); err != nil {
		t.Fatal(err)
	}
	nonce := "0123456789abcdef0123456789abcdef"
	rec := doRequest(t, server, http.MethodGet, "/v1/health?nonce="+nonce, nil, requestOptions{omitOrigin: true, headers: map[string]string{"Referer": testOrigin + "/background.js"}})
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	want, _ := server.pairs.HealthProof(testExtensionID, nonce)
	if rec.Code != http.StatusOK || payload["auth_proof"] != want {
		t.Fatalf("MV3 无 Origin 的 Referer 应能证明已配对扩展: %d %+v", rec.Code, payload)
	}
	byID := doRequest(t, server, http.MethodGet, "/v1/health?nonce="+nonce+"&extension_id="+testExtensionID, nil, requestOptions{omitOrigin: true})
	var byIDPayload map[string]string
	if err := json.Unmarshal(byID.Body.Bytes(), &byIDPayload); err != nil {
		t.Fatal(err)
	}
	if byID.Code != http.StatusOK || byIDPayload["auth_proof"] != want {
		t.Fatalf("无 Origin/Referer 的 MV3 请求应能按扩展 ID 证明身份: %d %+v", byID.Code, byIDPayload)
	}
	for _, referer := range []string{"https://evil.example/page", "chrome-extension://" + strings.Repeat("b", 32) + "/background.js", "chrome-extension://invalid/"} {
		bad := doRequest(t, server, http.MethodGet, "/v1/health?nonce="+nonce, nil, requestOptions{omitOrigin: true, headers: map[string]string{"Referer": referer}})
		var other map[string]string
		_ = json.Unmarshal(bad.Body.Bytes(), &other)
		if other["auth_proof"] != "" {
			t.Fatalf("伪造或未配对 Referer 不得获得证明: %s %+v", referer, other)
		}
	}
	write := doRequest(t, server, http.MethodPost, "/v1/items/clip", []byte(`{"kind":"link","url":"https://example.com"}`), requestOptions{omitOrigin: true, headers: map[string]string{"Referer": testOrigin + "/background.js"}})
	if write.Code != http.StatusUnauthorized {
		t.Fatalf("Referer 不得替代写请求的 Origin 与令牌: %d", write.Code)
	}
}

// TestBridgeSecurityPolicyGuards 固化 AGENTS.md 本地桥接安全底线：
// 1) 只监听 127.0.0.1，禁 Access-Control-Allow-Origin: *；
// 2) 配对文件仅存 token_sha256（权限 0600，绝不落明文 token）；
// 3) 默认凭证与运行端口文件落盘于 UserConfigDir/assetry/（绝不进资产库目录）。
func TestBridgeSecurityPolicyGuards(t *testing.T) {
	srcBytes, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatalf("读取 server.go 失败: %v", err)
	}
	src := string(srcBytes)
	if strings.Contains(src, `"Access-Control-Allow-Origin", "*"`) || strings.Contains(src, `Access-Control-Allow-Origin: *`) {
		t.Fatal("桥接服务严禁返回 Access-Control-Allow-Origin: *")
	}
	for _, line := range strings.Split(src, "\n") {
		if strings.Contains(line, "net.Listen(") && !strings.Contains(line, "127.0.0.1") {
			t.Fatalf("桥接服务监听地址必须限定 127.0.0.1，发现违例行: %s", strings.TrimSpace(line))
		}
	}

	// 运行时验证非法 Origin 与预检均绝不返回通配 CORS
	server := newTestServer(t, &fakeBackend{}, &fakeApprover{approve: true}, nil)
	token := pairForToken(t, server, testExtensionID)
	for _, badOrigin := range []string{"https://evil.example", "chrome-extension://" + strings.Repeat("z", 32), "null"} {
		rec := doRequest(t, server, http.MethodOptions, "/v1/items/clip", nil, requestOptions{origin: badOrigin})
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got == "*" || got == badOrigin {
			t.Fatalf("非法 Origin %q 不得获得 CORS 放行: %q", badOrigin, got)
		}
	}

	// 配对凭证文件：权限 0600，仅含 token_sha256，绝不含明文 token
	raw, err := os.ReadFile(server.pairs.Path())
	if err != nil {
		t.Fatalf("读取配对凭证文件失败: %v", err)
	}
	if strings.Contains(string(raw), token) {
		t.Fatal("配对凭证文件绝不能写入明文 token")
	}
	if !strings.Contains(string(raw), `"token_sha256"`) {
		t.Fatalf("配对凭证文件应记录 token_sha256 摘要: %s", raw)
	}
	info, err := os.Stat(server.pairs.Path())
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("配对凭证文件权限应为 0600，实际 %04o", perm)
	}

	// 默认凭证路径归属 UserConfigDir/assetry/
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(cfgDir, "assetry")
	for _, fn := range []func() (string, error){DefaultPairingPath, DefaultRuntimePortPath} {
		p, err := fn()
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(p) != wantDir {
			t.Fatalf("默认桥接凭证路径应位于 %s，实际 %s", wantDir, p)
		}
	}
}
