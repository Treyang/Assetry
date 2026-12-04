package bridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"assetry/internal/core"
	"assetry/internal/core/model"
)

// testPNGBytes 生成一张真实 PNG（下载与落盘逐字节比对用）。
func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 13, G: 147, B: 132, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

// directOnly 让下载器忽略系统代理（测试里用 dialOverride 把域名指到本机，避免真实代理介入）。
func directOnly(fetcher *ImageFetcher) *ImageFetcher {
	fetcher.opts.RunScutil = func(context.Context) (string, error) {
		return "", errors.New("测试禁用系统代理")
	}
	return fetcher
}

// newTestImageFetcher 返回允许访问回环测试服务器、不访问外网的下载器。
func newTestImageFetcher(t *testing.T) *ImageFetcher {
	t.Helper()
	fetcher := directOnly(NewImageFetcher(ImageFetcherOptions{MaxBytes: 1 << 20, Timeout: 2 * time.Second}))
	fetcher.allowLoopback = true
	return fetcher
}

// fetchErrorCode 断言错误是带指定错误码的桥接错误。
func fetchErrorCode(t *testing.T, err error, wantCode string, wantStatus int) {
	t.Helper()
	var bridgeErr *Error
	if !errors.As(err, &bridgeErr) {
		t.Fatalf("应返回 *bridge.Error，实际 %v", err)
	}
	if bridgeErr.Code != wantCode {
		t.Fatalf("错误码不符: want %q got %q (%s)", wantCode, bridgeErr.Code, bridgeErr.Message)
	}
	if bridgeErr.Status != wantStatus {
		t.Fatalf("状态码不符: want %d got %d", wantStatus, bridgeErr.Status)
	}
	if !strings.HasSuffix(bridgeErr.Message, "可以把图片直接拖到刘海收集。") {
		t.Fatalf("错误 message 必须带兜底建议: %q", bridgeErr.Message)
	}
}

// TestImageFetchAddressChecks 直接测地址检查函数（不联网）。
func TestImageFetchAddressChecks(t *testing.T) {
	fetcher := NewImageFetcher(ImageFetcherOptions{})
	rejected := []string{
		"http://10.0.0.1/a.png",
		"http://192.168.1.1/a.png",
		"http://169.254.169.254/a.png",
		"http://0.0.0.0/a.png",
		"http://0.1.2.3/a.png",
		"http://100.64.0.1/a.png",
		"http://127.0.0.1/a.png",
		"http://[::1]/a.png",
		"http://[fd00::1]/a.png",
		"http://[::ffff:127.0.0.1]/a.png",
		// 带 IPv6 区域标识：net.ParseIP 解析不了，必须在进入网段判断前就拒绝（审查 B1）
		"http://[::1%25lo0]/a.png",
		"http://[fe80::1%25en0]/a.png",
		"http://[::1%2525lo0]/a.png",
		"http://[::ffff:127.0.0.1%25lo0]/a.png",
		"https://[fe80::1%25en0]:8443/a.png",
		"http://localhost/a.png",
		"http://foo.local/a.png",
		"http://2130706433/a.png",
		"http://0x7f.1/a.png",
		"http://0177.0.0.1/a.png",
		"file:///etc/passwd",
		"ftp://example.com/a.png",
		"http://user:pass@example.com/a.png",
	}
	for _, raw := range rejected {
		if _, err := fetcher.validateURL(raw); err == nil {
			t.Fatalf("%s 必须被拒绝", raw)
		} else {
			fetchErrorCode(t, err, "image_url_rejected", http.StatusUnprocessableEntity)
		}
	}

	allowed := []string{
		"http://198.18.0.1/a.png", // 代理软件 fake-ip 网段，不得拦截
		"https://198.18.0.1:443/a.png",
		"http://1.1.1.1/a.png",
		"https://pbs.twimg.com/media/abc.png",
		"http://example.com/a.png",
		"http://0x7f.example.com/a.png", // 普通域名，不是 IP 写法
	}
	for _, raw := range allowed {
		if _, err := fetcher.validateURL(raw); err != nil {
			t.Fatalf("%s 应允许下载，实际被拒绝: %v", raw, err)
		}
	}

	// 默认构造的下载器必须拒绝真实的 127.0.0.1 请求（不只是解析阶段）
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("never"))
	}))
	defer ts.Close()
	if _, err := fetcher.Fetch(context.Background(), ts.URL+"/a.png", "", ""); err == nil {
		t.Fatal("默认下载器绝不能访问 127.0.0.1")
	} else {
		fetchErrorCode(t, err, "image_url_rejected", http.StatusUnprocessableEntity)
	}
}

// TestImageFetchDialControlFailsClosed 直连拨号前的最后一道检查：
// 拆不出主机、带区域标识、不是合法 IP 都必须拒绝，不能放行（审查 B1）。
func TestImageFetchDialControlFailsClosed(t *testing.T) {
	fetcher := NewImageFetcher(ImageFetcherOptions{})
	denied := []string{
		"[::1%lo0]:80",
		"[fe80::1%en0]:443",
		"[::ffff:127.0.0.1%lo0]:80",
		"127.0.0.1:80",
		"[::1]:80",
		"10.0.0.1:443",
		"not-a-host-port",
		"example.com:80",
	}
	for _, address := range denied {
		err := fetcher.controlAddress(context.Background(), "tcp", address, nil)
		if err == nil {
			t.Fatalf("拨号地址 %s 必须被拒绝", address)
		}
		if !errors.Is(err, errDeniedImageAddress) {
			t.Fatalf("拨号地址 %s 的拒绝原因应是 errDeniedImageAddress，实际 %v", address, err)
		}
	}
	for _, address := range []string{"1.1.1.1:443", "198.18.0.1:80", "[2606:4700:4700::1111]:443"} {
		if err := fetcher.controlAddress(context.Background(), "tcp", address, nil); err != nil {
			t.Fatalf("公网拨号地址 %s 应放行，实际被拒绝: %v", address, err)
		}
	}
}

// scutilProxyFixture 是本机 scutil --proxy 的真实输出。
const scutilProxyFixture = `<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 192.168.0.0/16
    2 : 10.0.0.0/8
    3 : 172.16.0.0/12
    4 : localhost
    5 : *.local
    6 : *.crashlytics.com
    7 : <local>
    8 : ::1
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7897
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7897
  SOCKSProxy : 127.0.0.1
}`

// clearProxyEnv 清空可能影响代理判定的环境变量。
func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(key, "")
	}
}

// TestSystemProxyParsing 用本机真实输出验证 scutil 解析与代理选择。
func TestSystemProxyParsing(t *testing.T) {
	config := parseScutilProxy(scutilProxyFixture)
	if !config.httpEnabled || !config.httpsEnabled || !config.socksEnabled {
		t.Fatalf("三种代理都应被识别为开启: %+v", config)
	}
	if config.pacEnabled {
		t.Fatal("夹具里 PAC 是关闭的")
	}
	if got := config.proxyForURL(mustURL(t, "https://example.com/a.png")); got == nil || got.String() != "http://127.0.0.1:7897" {
		t.Fatalf("https 目标应走 HTTPS 代理，实际 %v", got)
	}
	if got := config.proxyForURL(mustURL(t, "http://example.com/a.png")); got == nil || got.String() != "http://127.0.0.1:7897" {
		t.Fatalf("http 目标应走 HTTP 代理，实际 %v", got)
	}
	// 例外列表：CIDR（只对 IP 字面量）、localhost、*.local、*.suffix、精确 IP
	for _, host := range []string{"192.168.5.5", "10.1.2.3", "172.20.0.9", "127.0.0.1", "localhost", "foo.local", "a.crashlytics.com"} {
		if !config.matchesException(host) {
			t.Fatalf("例外列表应命中 %s", host)
		}
	}
	for _, host := range []string{"example.com", "198.18.0.1", "10x.example.com"} {
		if config.matchesException(host) {
			t.Fatalf("例外列表不应命中 %s", host)
		}
	}

	// 只开 SOCKS：https 目标回落到 socks5
	socksOnly := systemProxy{socksEnabled: true, socksHost: "127.0.0.1", socksPort: 7897}
	if got := socksOnly.proxyForURL(mustURL(t, "https://example.com/a.png")); got == nil || got.String() != "socks5://127.0.0.1:7897" {
		t.Fatalf("没开 HTTPS 代理时应回落到 SOCKS，实际 %v", got)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("解析测试 URL 失败: %v", err)
	}
	return parsed
}

// TestImageFetchProxySelection 验证代理选择：例外列表直连、只开 PAC 直连、环境变量优先、scutil 失败直连。
func TestImageFetchProxySelection(t *testing.T) {
	clearProxyEnv(t)

	t.Run("夹具默认走 HTTPS 代理", func(t *testing.T) {
		var scutilCalls int32
		fetcher := NewImageFetcher(ImageFetcherOptions{RunScutil: func(context.Context) (string, error) {
			atomic.AddInt32(&scutilCalls, 1)
			return scutilProxyFixture, nil
		}})
		proxy, pac := fetcher.proxyForRequest(context.Background(), mustURL(t, "https://pbs.twimg.com/media/a.png"))
		if proxy == nil || proxy.String() != "http://127.0.0.1:7897" || pac {
			t.Fatalf("应走 HTTPS 代理，实际 proxy=%v pac=%v", proxy, pac)
		}
		if scutilCalls != 1 {
			t.Fatalf("scutil 应只执行一次（30 秒缓存），实际 %d", scutilCalls)
		}
		// 二次调用命中缓存
		_, _ = fetcher.proxyForRequest(context.Background(), mustURL(t, "https://example.com/a.png"))
		if scutilCalls != 1 {
			t.Fatalf("30 秒内应命中缓存，实际执行 %d 次", scutilCalls)
		}
	})

	t.Run("例外列表命中直连", func(t *testing.T) {
		fetcher := NewImageFetcher(ImageFetcherOptions{RunScutil: func(context.Context) (string, error) {
			return scutilProxyFixture, nil
		}})
		proxy, pac := fetcher.proxyForRequest(context.Background(), mustURL(t, "https://192.168.5.5/a.png"))
		if proxy != nil || pac {
			t.Fatalf("例外列表命中时应直连，实际 proxy=%v pac=%v", proxy, pac)
		}
	})

	t.Run("只开 PAC 直连并标记", func(t *testing.T) {
		pacOnly := "  ProxyAutoConfigEnable : 1\n"
		fetcher := NewImageFetcher(ImageFetcherOptions{RunScutil: func(context.Context) (string, error) {
			return pacOnly, nil
		}})
		proxy, pac := fetcher.proxyForRequest(context.Background(), mustURL(t, "https://example.com/a.png"))
		if proxy != nil || !pac {
			t.Fatalf("只开 PAC 应直连并标记 PAC，实际 proxy=%v pac=%v", proxy, pac)
		}
	})

	t.Run("环境变量优先且不读 scutil", func(t *testing.T) {
		var scutilCalls int32
		fetcher := NewImageFetcher(ImageFetcherOptions{RunScutil: func(context.Context) (string, error) {
			atomic.AddInt32(&scutilCalls, 1)
			return "", nil
		}})
		fetcher.envProxyOverride = func(*url.URL) *url.URL { return mustURL(t, "http://127.0.0.1:8888") }
		proxy, pac := fetcher.proxyForRequest(context.Background(), mustURL(t, "https://example.com/a.png"))
		if proxy == nil || proxy.String() != "http://127.0.0.1:8888" || pac {
			t.Fatalf("环境变量应优先，实际 proxy=%v pac=%v", proxy, pac)
		}
		if scutilCalls != 0 {
			t.Fatal("环境变量已配置代理时不应执行 scutil")
		}
	})

	t.Run("scutil 执行失败直连", func(t *testing.T) {
		fetcher := NewImageFetcher(ImageFetcherOptions{RunScutil: func(context.Context) (string, error) {
			return "", errors.New("scutil 不存在")
		}})
		if proxy, pac := fetcher.proxyForRequest(context.Background(), mustURL(t, "https://example.com/a.png")); proxy != nil || pac {
			t.Fatalf("scutil 失败应直连，实际 proxy=%v pac=%v", proxy, pac)
		}
	})

	// 真实 scutil 的输出应当能被解析（不联网，只读系统配置）
	t.Run("真实 scutil 可解析", func(t *testing.T) {
		if _, err := os.Stat(defaultScutilPath); err != nil {
			t.Skip("本机没有 /usr/sbin/scutil")
		}
		output, err := runScutilProxy(context.Background(), defaultScutilPath, 3*time.Second)
		if err != nil {
			t.Skipf("执行 scutil 失败: %v", err)
		}
		config := parseScutilProxy(output)
		t.Logf("本机系统代理: http=%v:%d https=%v:%d socks=%v:%d pac=%v exceptions=%d",
			config.httpHost, config.httpPort, config.httpsHost, config.httpsPort,
			config.socksHost, config.socksPort, config.pacEnabled, len(config.exceptions))
	})
}

// TestImageFetchHTTPServer 覆盖下载成功、重定向、大小、格式、状态码与超时。
func TestImageFetchHTTPServer(t *testing.T) {
	payload := testPNGBytes(t)
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		switch {
		case r.URL.Path == "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(payload)
		case strings.HasPrefix(r.URL.Path, "/chain/"):
			var n int
			_, _ = fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/chain/"), "%d", &n)
			if n <= 0 {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(payload)
				return
			}
			http.Redirect(w, r, fmt.Sprintf("/chain/%d", n-1), http.StatusFound)
		case r.URL.Path == "/big":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", "4096")
			_, _ = w.Write(append(append([]byte{}, payload...), bytes.Repeat([]byte{0}, 4096)...))
		case r.URL.Path == "/big-chunked":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(append(append([]byte{}, payload...), bytes.Repeat([]byte{0}, 4096)...))
		case r.URL.Path == "/not-image":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello, not an image"))
		case r.URL.Path == "/avif":
			w.Header().Set("Content-Type", "image/avif")
			_, _ = w.Write([]byte("\x00\x00\x00\x1cftypavif"))
		case r.URL.Path == "/missing":
			http.NotFound(w, r)
		case r.URL.Path == "/empty":
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/slow":
			time.Sleep(300 * time.Millisecond)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	t.Run("下载 PNG 成功", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		image, err := fetcher.Fetch(context.Background(), server.URL+"/ok.png", "", "https://example.com/page")
		if err != nil {
			t.Fatalf("下载失败: %v", err)
		}
		if !bytes.Equal(image.Bytes, payload) {
			t.Fatal("下载字节与源不一致")
		}
		if image.Ext != ".png" || image.FileName != "ok.png" {
			t.Fatalf("扩展名或文件名不符: %+v", image)
		}
	})

	t.Run("五次重定向成功", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		if _, err := fetcher.Fetch(context.Background(), server.URL+"/chain/5", "", ""); err != nil {
			t.Fatalf("5 次重定向应成功: %v", err)
		}
	})

	t.Run("超过五次重定向被拒", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		_, err := fetcher.Fetch(context.Background(), server.URL+"/chain/6", "", "")
		fetchErrorCode(t, err, "image_url_rejected", http.StatusUnprocessableEntity)
	})

	t.Run("重定向到 127.0.0.1 被拒", func(t *testing.T) {
		clearProxyEnv(t)
		loopbackTarget := server.URL + "/ok.png"
		redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, loopbackTarget, http.StatusFound)
		}))
		defer redirecting.Close()
		port := redirecting.Listener.Addr().(*net.TCPAddr).Port
		fetcher := directOnly(NewImageFetcher(ImageFetcherOptions{Timeout: 2 * time.Second}))
		fetcher.skipDialAddressCheck = true // 只为让第一跳能连到测试服务器
		fetcher.dialOverride = func(addr string) string {
			if strings.HasPrefix(addr, "example.com:") {
				return fmt.Sprintf("127.0.0.1:%d", port)
			}
			return addr
		}
		_, err := fetcher.Fetch(context.Background(), "http://example.com/start", "", "")
		fetchErrorCode(t, err, "image_url_rejected", http.StatusUnprocessableEntity)
	})

	t.Run("超大图片按上限拒绝", func(t *testing.T) {
		fetcher := directOnly(NewImageFetcher(ImageFetcherOptions{MaxBytes: 1024, Timeout: 2 * time.Second}))
		fetcher.allowLoopback = true
		_, err := fetcher.Fetch(context.Background(), server.URL+"/big", "", "")
		fetchErrorCode(t, err, "image_too_large", http.StatusUnprocessableEntity)
		_, err = fetcher.Fetch(context.Background(), server.URL+"/big-chunked", "", "")
		fetchErrorCode(t, err, "image_too_large", http.StatusUnprocessableEntity)
	})

	t.Run("非图片被拒", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		_, err := fetcher.Fetch(context.Background(), server.URL+"/not-image", "", "")
		fetchErrorCode(t, err, "image_not_supported", http.StatusUnprocessableEntity)
	})

	t.Run("AVIF 被拒", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		_, err := fetcher.Fetch(context.Background(), server.URL+"/avif", "", "")
		fetchErrorCode(t, err, "image_not_supported", http.StatusUnprocessableEntity)
	})

	t.Run("非 2xx 返回 502", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		_, err := fetcher.Fetch(context.Background(), server.URL+"/missing", "", "")
		fetchErrorCode(t, err, "image_download_failed", http.StatusBadGateway)
	})

	t.Run("空正文返回 502", func(t *testing.T) {
		fetcher := newTestImageFetcher(t)
		_, err := fetcher.Fetch(context.Background(), server.URL+"/empty", "", "")
		fetchErrorCode(t, err, "image_download_failed", http.StatusBadGateway)
	})

	t.Run("超时返回 502", func(t *testing.T) {
		fetcher := directOnly(NewImageFetcher(ImageFetcherOptions{Timeout: 80 * time.Millisecond}))
		fetcher.allowLoopback = true
		_, err := fetcher.Fetch(context.Background(), server.URL+"/slow", "", "")
		fetchErrorCode(t, err, "image_download_failed", http.StatusBadGateway)
	})

	t.Run("直连拨号到内网 IP 被拒绝（防 DNS 重绑定）", func(t *testing.T) {
		clearProxyEnv(t)
		fetcher := directOnly(NewImageFetcher(ImageFetcherOptions{Timeout: time.Second}))
		port := strings.Split(server.Listener.Addr().String(), ":")[1]
		fetcher.dialOverride = func(addr string) string {
			if strings.HasPrefix(addr, "example.com:") {
				return "127.0.0.1:" + port
			}
			return addr
		}
		_, err := fetcher.Fetch(context.Background(), "http://example.com/ok.png", "", "")
		fetchErrorCode(t, err, "image_url_rejected", http.StatusUnprocessableEntity)
	})
}

// realCoreBackend 用真实临时库实现 Backend：验证「HTTP → 下载 → core 入库」全链路。
type realCoreBackend struct {
	store *core.LibraryStore
}

func newRealCoreBackend(t *testing.T) *realCoreBackend {
	t.Helper()
	root := filepath.Join(t.TempDir(), "lib")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	store := core.NewLibraryStore()
	if !store.SelectDirectory(root, false) {
		t.Fatalf("挂载临时库失败: %s", store.OnboardingErrorMessage)
	}
	t.Cleanup(store.Close)
	return &realCoreBackend{store: store}
}

func (b *realCoreBackend) LibraryStatus(*Call) (StatusPayload, error) {
	status, name := b.store.BridgeStatus()
	return StatusPayload{LibraryStatus: string(status), LibraryName: name}, nil
}

func (b *realCoreBackend) Clip(_ *Call, req ClipRequest) (string, error) {
	item, err := b.store.IngestExternalClip(model.ExternalClipInput{
		Kind:       req.Kind,
		URL:        req.URL,
		SourceURL:  req.SourceURL,
		Title:      req.Title,
		Note:       req.Note,
		Body:       req.Body,
		FileName:   req.FileName,
		ImageBytes: req.ImageBytes,
	})
	if err != nil {
		return "", mapCoreBridgeError(err)
	}
	return item.ID, nil
}

func (b *realCoreBackend) ExistingTweetIDs(_ *Call, tweetIDs []string) ([]string, error) {
	existing, err := b.store.ExistingXBookmarkTweetIDs(tweetIDs)
	if err != nil {
		return nil, mapCoreBridgeError(err)
	}
	return existing, nil
}

func (b *realCoreBackend) ExistingExternalIDs(_ *Call, source string, externalIDs []string) ([]string, error) {
	existing, err := b.store.ExistingExternalIDs(source, externalIDs)
	if err != nil {
		return nil, mapCoreBridgeError(err)
	}
	return existing, nil
}

func (b *realCoreBackend) SyncBookmarks(_ *Call, batch SyncBatch) (SyncResult, error) {
	report, err := b.store.SyncExternalXBookmarks(coreBatchForTest(batch))
	if err != nil {
		return SyncResult{}, mapCoreBridgeError(err)
	}
	result := SyncResult{Inserted: report.Inserted, Updated: report.Updated, Skipped: report.Skipped, Failed: report.Failed, Errors: []ItemError{}}
	for _, itemErr := range report.Errors {
		result.Errors = append(result.Errors, ItemError{ExternalID: itemErr.ExternalID, Message: itemErr.Message})
	}
	return result, nil
}

// coreBatchForTest 把桥接载荷转换成 core 同步输入（与 UI 适配层同构，仅测试使用）。
func coreBatchForTest(batch SyncBatch) model.ExternalSyncBatch {
	converted := model.ExternalSyncBatch{Source: batch.Source, FolderName: batch.FolderName, Tags: batch.Tags}
	for _, item := range batch.Items {
		one := model.ExternalSyncItem{
			ExternalID: item.ExternalID, TweetID: item.TweetID, Kind: item.Kind, Name: item.Name,
			Text: item.Text, Note: item.Note, URL: item.URL, AuthorHandle: item.AuthorHandle,
			AuthorName: item.AuthorName, CreatedAt: item.CreatedAt, CreatedAtMs: item.CreatedAtMs,
			FolderName: item.FolderName, Tags: item.Tags, MediaTotal: item.MediaTotal,
			MediaType: item.MediaType, PosterURL: item.PosterURL, VideoURL: item.VideoURL,
			PrepareError: item.PrepareError,
		}
		if item.MediaIndex != nil {
			index := *item.MediaIndex
			one.MediaIndex = &index
		}
		if item.QuotedTweet != nil {
			one.QuotedTweet = &model.ExternalQuotedTweet{
				URL: item.QuotedTweet.URL, AuthorHandle: item.QuotedTweet.AuthorHandle, AuthorName: item.QuotedTweet.AuthorName,
			}
		}
		for _, media := range item.MediaItems {
			one.MediaItems = append(one.MediaItems, model.ExternalMediaItem{
				Type: media.Type, PosterURL: media.PosterURL, VideoURL: media.VideoURL,
				DurationMs: media.DurationMs, Width: media.Width, Height: media.Height,
			})
		}
		if item.Image != nil {
			one.Image = &model.ExternalImageInput{
				URL: item.Image.URL, FallbackURL: item.Image.FallbackURL, MIMEType: item.Image.MIMEType,
				FileName: item.Image.Filename, AltText: item.Image.AltText, Size: item.Image.Size,
				Width: item.Image.Width, Height: item.Image.Height, Bytes: item.ImageBytes,
			}
		}
		converted.Items = append(converted.Items, one)
	}
	return converted
}

// mapCoreBridgeError 把 core 业务错误映射成桥接错误（与 UI 适配层同构，仅测试使用）。
func mapCoreBridgeError(err error) error {
	if err == nil {
		return nil
	}
	var externalErr *model.ExternalError
	if errors.As(err, &externalErr) {
		switch externalErr.Kind {
		case model.ExternalErrorUnmounted:
			return Errorf(409, "library_unmounted", "%s", externalErr.Message)
		case model.ExternalErrorReadOnly:
			return Errorf(423, "library_read_only", "%s", externalErr.Message)
		case model.ExternalErrorDisconnected:
			return Errorf(503, "library_disconnected", "%s", externalErr.Message)
		case model.ExternalErrorImageBytesRequired:
			return Errorf(422, "image_bytes_required", "%s", externalErr.Message)
		case model.ExternalErrorInvalidInput:
			return Errorf(400, "invalid_parameter", "%s", externalErr.Message)
		}
	}
	return Errorf(500, "internal_error", "本地库写入失败：%v", err)
}

// TestClipJSONImageDownloadsIntoRealLibrary 验证 JSON 图片由桌面端代下载后真实入库：
// 文件逐字节一致、能按 title 搜索、external_meta 记录图片地址。
func TestClipJSONImageDownloadsIntoRealLibrary(t *testing.T) {
	payload := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/assets/bridge-download.png" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Accept"); !strings.Contains(got, "image/png") {
			t.Errorf("下载请求缺少可识别格式的 Accept: %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "Mozilla/5.0 (Macintosh) assetry/0.2" {
			t.Errorf("User-Agent 不符: %q", got)
		}
		if got := r.Header.Get("Referer"); got != "https://example.com/page" {
			t.Errorf("Referer 应来自 source_url: %q", got)
		}
		if got := r.Header.Get("Cookie"); got != "" {
			t.Errorf("下载请求绝不能带 Cookie: %q", got)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	backend := newRealCoreBackend(t)
	fetcher := newTestImageFetcher(t)
	bridgeServer := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.Fetcher = fetcher
	})
	token := pairForToken(t, bridgeServer, testExtensionID)

	rec := jsonRequest(t, bridgeServer, http.MethodPost, "/v1/items/clip", map[string]any{
		"kind":       "image",
		"url":        server.URL + "/assets/bridge-download.png",
		"source_url": "https://example.com/page",
		"title":      "网页下载图",
		"note":       "桌面端代下载",
	}, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("代下载收容应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK     bool   `json:"ok"`
		ItemID string `json:"item_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK || resp.ItemID == "" {
		t.Fatalf("响应不符: %v %s", err, rec.Body.String())
	}

	var saved *model.AssetItem
	for _, item := range backend.store.Items() {
		if item.Title == "网页下载图" {
			copy := item
			saved = &copy
		}
	}
	if saved == nil {
		t.Fatalf("库内找不到代下载的图片条目: %+v", backend.store.Items())
	}
	if saved.Kind != model.AssetKindImage || saved.LocalFilePath == "" {
		t.Fatalf("条目类型或文件路径不符: %+v", saved)
	}
	onDisk, err := os.ReadFile(saved.LocalFilePath)
	if err != nil {
		t.Fatalf("读取入库文件失败: %v", err)
	}
	if !bytes.Equal(onDisk, payload) {
		t.Fatalf("入库文件与下载字节不一致: disk=%d want=%d", len(onDisk), len(payload))
	}
	if filepath.Base(saved.LocalFilePath) != "bridge-download.png" {
		t.Fatalf("文件名应取 URL 末段: %q", filepath.Base(saved.LocalFilePath))
	}
	if saved.SourceURL != "https://example.com/page" {
		t.Fatalf("url 列应为来源网页: %q", saved.SourceURL)
	}
	if hits := backend.store.FilterItems(model.ItemQuery{Text: "网页下载图"}); len(hits) != 1 || hits[0].ID != saved.ID {
		t.Fatalf("代下载图片未能按 title 检索: %+v", hits)
	}
}

// TestClipJSONImageRequiresWritableLibrary 验证库不可写时不下载（409/423/503 原样返回）。
func TestClipJSONImageRequiresWritableLibrary(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*fakeBackend)
		status int
		code   string
	}{
		{name: "未挂载", mutate: func(b *fakeBackend) { b.status = StatusPayload{LibraryStatus: "unmounted"} }, status: 409, code: "library_unmounted"},
		{name: "只读", mutate: func(b *fakeBackend) { b.status = StatusPayload{LibraryStatus: "read_only"} }, status: 423, code: "library_read_only"},
		{name: "离线", mutate: func(b *fakeBackend) { b.status = StatusPayload{LibraryStatus: "disconnected"} }, status: 503, code: "library_disconnected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var downloads atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				downloads.Add(1)
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(testPNGBytes(t))
			}))
			defer upstream.Close()

			backend := &fakeBackend{}
			tc.mutate(backend)
			bridgeServer := newTestServer(t, backend, &fakeApprover{approve: true}, nil)
			token := pairForToken(t, bridgeServer, testExtensionID)
			rec := jsonRequest(t, bridgeServer, http.MethodPost, "/v1/items/clip", map[string]any{
				"kind": "image", "url": upstream.URL + "/a.png",
			}, requestOptions{token: token})
			if rec.Code != tc.status {
				t.Fatalf("应返回 %d，实际 %d: %s", tc.status, rec.Code, rec.Body.String())
			}
			if code, _ := errorBody(t, rec); code != tc.code {
				t.Fatalf("错误码不符: %q", code)
			}
			if downloads.Load() != 0 {
				t.Fatal("库不可写时绝不能发起下载")
			}
			if backend.clipCount() != 0 {
				t.Fatal("库不可写时不能进入业务层")
			}
		})
	}
}

// newTwimgTestServer 启动 TLS 测试服务器，并把 pbs.twimg.com 指向它（仅测试生效）。
func newTwimgTestServer(t *testing.T, handler http.Handler) *ImageFetcher {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	fetcher := directOnly(NewImageFetcher(ImageFetcherOptions{Timeout: 2 * time.Second}))
	fetcher.allowLoopback = true
	fetcher.skipDialAddressCheck = true
	fetcher.tlsConfig = &tls.Config{InsecureSkipVerify: true} // 仅测试：自签证书
	fetcher.dialOverride = func(addr string) string {
		if strings.HasPrefix(addr, "pbs.twimg.com:") {
			return fmt.Sprintf("127.0.0.1:%d", port)
		}
		return addr
	}
	return fetcher
}

// syncItemForTest 组装一条 X 图片同步条目。
func syncItemForTest(externalID, tweetID, name, imageURL string) map[string]any {
	return map[string]any{
		"external_source": "x_bookmark",
		"external_id":     externalID,
		"tweet_id":        tweetID,
		"kind":            "image",
		"name":            name,
		"note":            "作者 (@demo)\n\n带大图的推文",
		"url":             "https://x.com/demo/status/" + tweetID,
		"media_index":     0,
		"media_total":     1,
		"image": map[string]any{
			"url":            imageURL,
			"filename":       name,
			"inline_omitted": true,
		},
	}
}

// TestSyncTwimgLargeImageBackfill 验证 inline_omitted 的 pbs.twimg.com 原图由桌面端补齐入库，
// 非 twimg 主机照旧 failed，已存在的图片不重复下载。
func TestSyncTwimgLargeImageBackfill(t *testing.T) {
	payload := testPNGBytes(t)
	var downloads atomic.Int32
	fetcher := newTwimgTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		if r.URL.Path != "/media/big.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(payload)
	}))

	backend := newRealCoreBackend(t)
	bridgeServer := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.Fetcher = fetcher
		opts.SyncDownloadBudget = 5 * time.Second
	})
	token := pairForToken(t, bridgeServer, testExtensionID)

	payloadBody := map[string]any{
		"source": "x_bookmark",
		"tags":   []string{"x-bookmark"},
		"items": []map[string]any{
			syncItemForTest("111#0", "111", "X-demo-111-1.png", "https://pbs.twimg.com/media/big.png"),
			syncItemForTest("222#0", "222", "X-demo-222-1.png", "https://example.com/media/big.png"),
		},
	}
	rec := jsonRequest(t, bridgeServer, http.MethodPost, "/v1/x/bookmarks/sync", payloadBody, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("sync 应 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var result struct {
		Inserted int `json:"inserted"`
		Failed   int `json:"failed"`
		Errors   []struct {
			ExternalID string `json:"external_id"`
			Message    string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 1 || result.Failed != 1 || len(result.Errors) != 1 || result.Errors[0].ExternalID != "222#0" {
		t.Fatalf("结果不符: %+v", result)
	}
	if downloads.Load() != 1 {
		t.Fatalf("应只下载 1 次（非 twimg 不下载），实际 %d", downloads.Load())
	}

	var saved *model.AssetItem
	for _, item := range backend.store.Items() {
		if item.Kind == model.AssetKindImage {
			copy := item
			saved = &copy
		}
	}
	if saved == nil {
		t.Fatalf("大图没有补齐入库: %+v", backend.store.Items())
	}
	onDisk, err := os.ReadFile(saved.LocalFilePath)
	if err != nil {
		t.Fatalf("读取入库文件失败: %v", err)
	}
	if !bytes.Equal(onDisk, payload) {
		t.Fatal("补齐入库的图片字节与下载内容不一致")
	}
	if ids, err := backend.store.ExistingXBookmarkTweetIDs([]string{"111"}); err != nil || len(ids) != 1 {
		t.Fatalf("补齐后的图片应被 check 认作已存在: ids=%v err=%v", ids, err)
	}

	// 原样重发：已存在，不重复下载
	rec = jsonRequest(t, bridgeServer, http.MethodPost, "/v1/x/bookmarks/sync", payloadBody, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("重发 sync 应 200，实际 %d", rec.Code)
	}
	if downloads.Load() != 1 {
		t.Fatalf("已存在的图片不应重复下载，实际下载 %d 次", downloads.Load())
	}
	var second struct {
		Skipped int `json:"skipped"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &second)
	if second.Skipped != 1 {
		t.Fatalf("重发应 skipped 1，实际 %+v", second)
	}
}

// TestSyncTwimgDownloadBudgetExhausted 验证同一批补图下载超出预算时计 failed 且不建空卡。
func TestSyncTwimgDownloadBudgetExhausted(t *testing.T) {
	fetcher := newTwimgTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNGBytes(t))
	}))

	backend := newRealCoreBackend(t)
	bridgeServer := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.Fetcher = fetcher
		opts.SyncDownloadBudget = 80 * time.Millisecond
	})
	token := pairForToken(t, bridgeServer, testExtensionID)

	rec := jsonRequest(t, bridgeServer, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark",
		"items": []map[string]any{
			syncItemForTest("333#0", "333", "X-demo-333-1.png", "https://pbs.twimg.com/media/slow.png"),
		},
	}, requestOptions{token: token})
	if rec.Code != http.StatusOK {
		t.Fatalf("预算耗尽不应让整批失败: %d %s", rec.Code, rec.Body.String())
	}
	var result struct {
		Failed int `json:"failed"`
		Errors []struct {
			ExternalID string `json:"external_id"`
			Message    string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Failed != 1 || len(result.Errors) != 1 {
		t.Fatalf("预算耗尽应计 failed: %+v", result)
	}
	if result.Errors[0].Message != "原图较大，桌面端下载超时，下次同步会重试" {
		t.Fatalf("预算耗尽文案不符: %q", result.Errors[0].Message)
	}
	if got := len(backend.store.Items()); got != 0 {
		t.Fatalf("预算耗尽不得建空卡，实际 %d 条", got)
	}
}

// TestImageFetchIntegrationThroughSystemProxy 是联网冒烟测试：只有 ASSETRY_FETCH_INTEGRATION=1 才运行。
func TestImageFetchIntegrationThroughSystemProxy(t *testing.T) {
	if os.Getenv("ASSETRY_FETCH_INTEGRATION") != "1" {
		t.Skip("设置 ASSETRY_FETCH_INTEGRATION=1 才运行联网冒烟测试")
	}
	fetcher := NewImageFetcher(ImageFetcherOptions{Timeout: 30 * time.Second, MaxBytes: DefaultFetchMaxBytes})
	const target = "https://www.google.com/images/branding/googlelogo/2x/googlelogo_color_272x92dp.png"
	image, err := fetcher.Fetch(context.Background(), target, "googlelogo", "")
	if err != nil {
		t.Fatalf("经系统代理下载失败: %v", err)
	}
	if image.Ext != ".png" {
		t.Fatalf("应为 PNG，实际 %q", image.Ext)
	}
	if len(image.Bytes) <= 1024 {
		t.Fatalf("下载内容过小: %d 字节", len(image.Bytes))
	}
	t.Logf("联网冒烟通过：%d 字节，扩展名 %s", len(image.Bytes), image.Ext)
}

// occupyFetchSlots 占满全局下载槽位（2 个），并返回释放函数。
// 用来复现审查 B2：另一个收图请求正占着槽位时，补图下载的排队时间必须计入批次截止时间。
func occupyFetchSlots(t *testing.T) func() {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for i := 0; i < imageFetchConcurrency; i++ {
		select {
		case imageFetchSlots <- struct{}{}:
		case <-time.After(time.Until(deadline)):
			t.Fatalf("占满全局下载槽位超时（第 %d 个）", i+1)
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for i := 0; i < imageFetchConcurrency; i++ {
				<-imageFetchSlots
			}
		})
	}
}

// TestSyncRespectsAbsoluteDeadlineWhileSlotsBusy 验证审查 B2：
// 全局下载槽位被别的请求占满时，一批需要补图的 sync 仍然在整批截止时间内返回；
// 补图没下到的条目计 failed、不建空卡，而同一批里本来能立刻入库的条目照常写入
// （说明下载阶段给写库留了时间，不会把整批的截止时间全耗在排队上）。
func TestSyncRespectsAbsoluteDeadlineWhileSlotsBusy(t *testing.T) {
	var downloads atomic.Int32
	fetcher := newTwimgTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNGBytes(t))
	}))

	backend := newRealCoreBackend(t)
	bridgeServer := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.Fetcher = fetcher
		// 截止时间缩到几百毫秒，测试不需要真等 50 秒；
		// 下载预算故意留得比截止时间长：只有「排队等槽位服从整批截止时间、并给写库留出时间」
		// 才能按时返回，且同批的纯文字条目仍被写入
		opts.SyncDeadline = 500 * time.Millisecond
		opts.SyncDownloadBudget = 5 * time.Second
	})
	token := pairForToken(t, bridgeServer, testExtensionID)

	release := occupyFetchSlots(t)
	defer release()

	start := time.Now()
	rec := jsonRequest(t, bridgeServer, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark",
		"items": []map[string]any{
			{
				"external_id": "777", "tweet_id": "777", "kind": "note",
				"name": "X-demo-777", "note": "作者 (@demo)\n\n纯文字推文",
				"url": "https://x.com/demo/status/777",
			},
			syncItemForTest("778#0", "778", "X-demo-778-1.png", "https://pbs.twimg.com/media/busy.png"),
		},
	}, requestOptions{token: token})
	elapsed := time.Since(start)

	if rec.Code != http.StatusOK {
		t.Fatalf("槽位占满不应让整批失败: %d %s", rec.Code, rec.Body.String())
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("必须在整批截止时间内返回，实际耗时 %s", elapsed)
	}
	if downloads.Load() != 0 {
		t.Fatalf("槽位一直占满时不该发起任何下载，实际 %d 次", downloads.Load())
	}
	var result struct {
		Inserted int `json:"inserted"`
		Failed   int `json:"failed"`
		Errors   []struct {
			ExternalID string `json:"external_id"`
			Message    string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Failed != 1 || result.Inserted != 1 || len(result.Errors) != 1 {
		t.Fatalf("应写入纯文字条目、补图条目计 failed: %+v", result)
	}
	if result.Errors[0].ExternalID != "778#0" {
		t.Fatalf("失败条目 external_id 不符: %+v", result.Errors[0])
	}
	if result.Errors[0].Message != "原图较大，桌面端下载超时，下次同步会重试" {
		t.Fatalf("排队超时文案不符: %q", result.Errors[0].Message)
	}
	visible := backend.store.Items()
	if len(visible) != 1 {
		t.Fatalf("应只写入纯文字条目（补图条目不得建空卡），实际 %d 条", len(visible))
	}
	if visible[0].Title != "X-demo-777" || visible[0].Kind != model.AssetKindNote {
		t.Fatalf("写入的条目不符: %+v", visible[0])
	}
}

// TestSyncDeadlineExceededSkipsWrite 验证整批截止时间已到、还没进入写库阶段时不写库：
// 业务层根本不会被调用，返回结果里一条都不报 inserted（扩展重发是幂等的，不会产生重复卡）。
func TestSyncDeadlineExceededSkipsWrite(t *testing.T) {
	backend := &fakeBackend{}
	// 去重查询卡住到超过整批截止时间，模拟主线程繁忙
	backend.externalFn = func(string, []string) ([]string, error) {
		time.Sleep(300 * time.Millisecond)
		return nil, nil
	}
	bridgeServer := newTestServer(t, backend, &fakeApprover{approve: true}, func(opts *Options) {
		opts.SyncDeadline = 100 * time.Millisecond
		opts.SyncDownloadBudget = 100 * time.Millisecond
	})
	token := pairForToken(t, bridgeServer, testExtensionID)

	start := time.Now()
	rec := jsonRequest(t, bridgeServer, http.MethodPost, "/v1/x/bookmarks/sync", map[string]any{
		"source": "x_bookmark",
		"items": []map[string]any{
			{
				"external_id": "888", "tweet_id": "888", "kind": "note",
				"name": "X-demo-888", "note": "作者 (@demo)\n\n纯文字推文",
				"url": "https://x.com/demo/status/888",
			},
			syncItemForTest("999#0", "999", "X-demo-999-1.png", "https://pbs.twimg.com/media/slow.png"),
		},
	}, requestOptions{token: token})
	elapsed := time.Since(start)

	if rec.Code != http.StatusOK {
		t.Fatalf("截止时间到时应返回结果而不是失败: %d %s", rec.Code, rec.Body.String())
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("必须在整批截止时间内返回，实际耗时 %s", elapsed)
	}
	if _, called := backend.lastSync(); called {
		t.Fatal("截止时间已到、还没进入写库阶段时绝不能调用业务层写库")
	}
	var result struct {
		Inserted int `json:"inserted"`
		Failed   int `json:"failed"`
		Errors   []struct {
			ExternalID string `json:"external_id"`
			Message    string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 0 {
		t.Fatalf("没进入写库阶段绝不能报 inserted: %+v", result)
	}
	if result.Failed != 2 || len(result.Errors) != 2 {
		t.Fatalf("两条都应计 failed: %+v", result)
	}
	for _, itemErr := range result.Errors {
		if itemErr.Message == "" {
			t.Fatalf("失败条目必须带原因: %+v", itemErr)
		}
	}
}
