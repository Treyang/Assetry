package bridge

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	DefaultFetchMaxBytes  int64 = 50 << 20
	DefaultFetchTimeout         = 30 * time.Second
	maxImageURLLength           = 8 * 1024
	maxImageRedirects           = 5
	imageFetchConcurrency       = 2
	twimgImagePrefix            = "https://pbs.twimg.com/"
	imageFetchAccept            = "image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8"
	imageFetchUserAgent         = "Mozilla/5.0 (Macintosh) assetry/0.2"
)

var (
	errDeniedImageAddress = errors.New("目标地址位于内网或本机网段，已拒绝")
	imageFetchSlots       = make(chan struct{}, imageFetchConcurrency)
	deniedImageNetworksV4 = mustParseCIDRs("0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "255.255.255.255/32")
	deniedImageNetworksV6 = mustParseCIDRs("::/128", "::1/128", "fc00::/7", "fe80::/10")
	imageExtByMIME        = map[string]string{
		"image/png": ".png", "image/jpeg": ".jpg", "image/jpg": ".jpg", "image/gif": ".gif",
		"image/tiff": ".tiff", "image/webp": ".webp", "image/bmp": ".bmp", "image/heic": ".heic", "image/heif": ".heif",
	}
)

type ImageFetcherOptions struct {
	MaxBytes                              int64
	Timeout, ScutilTimeout, ProxyCacheTTL time.Duration
	ScutilPath                            string
	Now                                   func() time.Time
	RunScutil                             func(ctx context.Context) (string, error)
}
type FetchedImage struct {
	Bytes         []byte
	Ext, FileName string
	FinalURL      *url.URL
}
type ImageFetcher struct {
	opts                                              ImageFetcherOptions
	proxyMu                                           sync.Mutex
	proxyLoadedAt                                     time.Time
	proxyCache                                        systemProxy
	proxyCacheOK, allowLoopback, skipDialAddressCheck bool
	dialOverride                                      func(addr string) string
	tlsConfig                                         *tls.Config
	envProxyOverride                                  func(target *url.URL) *url.URL
}

func NewImageFetcher(opts ImageFetcherOptions) *ImageFetcher {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultFetchMaxBytes
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultFetchTimeout
	}
	if opts.ScutilPath == "" {
		opts.ScutilPath = defaultScutilPath
	}
	if opts.ScutilTimeout <= 0 {
		opts.ScutilTimeout = defaultScutilTimeout
	}
	if opts.ProxyCacheTTL <= 0 {
		opts.ProxyCacheTTL = defaultProxyCacheTTL
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RunScutil == nil {
		p, t := opts.ScutilPath, opts.ScutilTimeout
		opts.RunScutil = func(ctx context.Context) (string, error) { return runScutilProxy(ctx, p, t) }
	}
	return &ImageFetcher{opts: opts}
}

func (f *ImageFetcher) Fetch(parent context.Context, rawURL, title, referer string) (*FetchedImage, error) {
	ctx, cancel := context.WithTimeout(parent, f.opts.Timeout)
	defer cancel()
	select {
	case imageFetchSlots <- struct{}{}:
		defer func() { <-imageFetchSlots }()
	case <-ctx.Done():
		return nil, imageFetchError(http.StatusBadGateway, "image_download_failed", "下载排队超时（同一时间最多同时下载 2 张图片）")
	}
	current, redirects, pacOnly := strings.TrimSpace(rawURL), 0, false
	for {
		target, err := f.validateURL(current)
		if err != nil {
			return nil, err
		}
		proxy, pac := f.proxyForRequest(ctx, target)
		pacOnly = pacOnly || pac
		if proxy != nil {
			if err := f.checkResolvedHost(ctx, target.Hostname()); err != nil {
				return nil, err
			}
		}
		resp, err := f.doRequest(ctx, target, proxy, referer)
		if err != nil {
			if errors.Is(err, errDeniedImageAddress) {
				return nil, imageURLRejected("图片地址指向内网或本机网段：%s", target.Hostname())
			}
			if ctx.Err() != nil || isTimeoutError(err) {
				return nil, f.downloadFailed(pacOnly, "下载超时（单张上限 %s）", f.opts.Timeout)
			}
			return nil, f.downloadFailed(pacOnly, "网络请求失败：%v", err)
		}
		if loc := resp.Header.Get("Location"); isRedirectStatus(resp.StatusCode) {
			_ = resp.Body.Close()
			if strings.TrimSpace(loc) == "" {
				return nil, f.downloadFailed(pacOnly, "对方返回 %d 重定向但没有 Location", resp.StatusCode)
			}
			if redirects >= maxImageRedirects {
				return nil, imageURLRejected("重定向超过 %d 次，已拒绝", maxImageRedirects)
			}
			next, err := target.Parse(strings.TrimSpace(loc))
			if err != nil {
				return nil, imageURLRejected("重定向目标地址不合法")
			}
			redirects, current = redirects+1, next.String()
			continue
		}
		return f.readImageResponse(ctx, resp, target, title, pacOnly)
	}
}

func (f *ImageFetcher) FetchFirst(ctx context.Context, rawURLs []string, title, referer string) (*FetchedImage, error) {
	var lastErr error
	for _, raw := range rawURLs {
		img, err := f.Fetch(ctx, raw, title, referer)
		if err == nil {
			return img, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		return nil, imageURLRejected("缺少图片地址")
	}
	return nil, lastErr
}

func twimgImageCandidates(image *SyncImage) []string {
	if image == nil {
		return nil
	}
	var out []string
	for _, raw := range []string{image.URL, image.FallbackURL} {
		if t := strings.TrimSpace(raw); strings.HasPrefix(t, twimgImagePrefix) {
			out = append(out, t)
		}
	}
	return out
}

func (f *ImageFetcher) readImageResponse(ctx context.Context, resp *http.Response, finalURL *url.URL, title string, pacOnly bool) (*FetchedImage, error) {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, f.downloadFailed(pacOnly, "对方返回 HTTP %d，不是 2xx", resp.StatusCode)
	}
	if resp.ContentLength > f.opts.MaxBytes {
		return nil, f.tooLarge()
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, f.opts.MaxBytes+1))
	if err != nil {
		if ctx.Err() != nil || isTimeoutError(err) {
			return nil, f.downloadFailed(pacOnly, "读取图片正文超时（单张上限 %s）", f.opts.Timeout)
		}
		return nil, f.downloadFailed(pacOnly, "读取图片正文失败：%v", err)
	}
	if int64(len(data)) > f.opts.MaxBytes {
		return nil, f.tooLarge()
	}
	if len(data) == 0 {
		return nil, f.downloadFailed(pacOnly, "对方返回了空正文")
	}
	ext := sniffImageExt(data)
	if ext == "" {
		if looksLikeTextOrHTML(data) {
			return nil, imageFetchError(http.StatusUnprocessableEntity, "image_not_supported", "下载到的内容是网页或文本，不是有效图片")
		}
		if mt, _, err := mime.ParseMediaType(strings.TrimSpace(resp.Header.Get("Content-Type"))); err == nil {
			ext = imageExtByMIME[strings.ToLower(mt)]
		}
	}
	if ext == "" {
		return nil, imageFetchError(http.StatusUnprocessableEntity, "image_not_supported", "下载到的内容不是可识别的图片格式（PNG / JPEG / GIF / TIFF / WebP，不支持 AVIF）")
	}
	return &FetchedImage{Bytes: data, Ext: ext, FileName: imageFileName(finalURL, title, ext), FinalURL: finalURL}, nil
}

func (f *ImageFetcher) validateURL(raw string) (*url.URL, error) {
	if len(raw) > maxImageURLLength {
		return nil, imageURLRejected("图片地址超过 %d 字节，已拒绝", maxImageURLLength)
	}
	if raw == "" {
		return nil, imageURLRejected("缺少图片地址")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, imageURLRejected("图片地址必须以 http:// 或 https:// 开头")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, imageURLRejected("图片地址缺少主机名")
	}
	if parsed.User != nil {
		return nil, imageURLRejected("图片地址不允许带账号密码")
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.Contains(host, "%") {
		return nil, imageURLRejected("图片地址带 IPv6 区域标识，只有本机或局域网地址才会这样写：%s", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if f.ipDenied(ip) {
			return nil, imageURLRejected("图片地址指向内网或本机地址：%s", host)
		}
		return parsed, nil
	}
	if isLocalHostname(host) {
		return nil, imageURLRejected("图片地址指向本机域名：%s", host)
	}
	if looksLikeNonStandardIP(host) {
		return nil, imageURLRejected("图片地址使用了非标准 IP 写法：%s", host)
	}
	return parsed, nil
}

func (f *ImageFetcher) doRequest(ctx context.Context, target, proxy *url.URL, referer string) (*http.Response, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: -1}
	if proxy == nil && !f.skipDialAddressCheck {
		dialer.ControlContext = f.controlAddress
	}
	dialFunc := dialer.DialContext
	if f.dialOverride != nil {
		ov := f.dialOverride
		dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, ov(addr))
		}
	}
	transport := &http.Transport{
		DialContext: dialFunc, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true,
		DisableKeepAlives: true, MaxIdleConns: 1, IdleConnTimeout: time.Second,
		TLSClientConfig: f.tlsConfig, ResponseHeaderTimeout: 15 * time.Second,
	}
	if proxy != nil {
		transport.Proxy = http.ProxyURL(proxy)
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, imageURLRejected("图片地址不合法：%v", err)
	}
	req.Header.Set("Accept", imageFetchAccept)
	req.Header.Set("User-Agent", imageFetchUserAgent)
	if ref := strings.TrimSpace(referer); ref != "" {
		req.Header.Set("Referer", ref)
	}
	return client.Do(req)
}

func (f *ImageFetcher) controlAddress(_ context.Context, _, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: 无法解析拨号地址 %s", errDeniedImageAddress, address)
	}
	host = strings.Trim(host, "[]")
	if strings.Contains(host, "%") {
		return fmt.Errorf("%w: 拨号地址带 IPv6 区域标识 %s", errDeniedImageAddress, host)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("%w: 拨号地址不是合法 IP %s", errDeniedImageAddress, host)
	}
	if f.ipDenied(ip) {
		return fmt.Errorf("%w: %s", errDeniedImageAddress, host)
	}
	return nil
}

func (f *ImageFetcher) checkResolvedHost(ctx context.Context, host string) error {
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return nil
	}
	lCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lCtx, host)
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if f.ipDenied(a.IP) {
			return imageURLRejected("图片地址解析到内网或本机地址：%s", a.IP)
		}
	}
	return nil
}

func (f *ImageFetcher) ipDenied(ip net.IP) bool {
	return isDeniedImageIP(ip) && !(f.allowLoopback && ip.IsLoopback())
}

func mustParseCIDRs(raw ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(raw))
	for _, s := range raw {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			panic("bridge: 非法的拒绝网段 " + s)
		}
		out = append(out, n)
	}
	return out
}

func isDeniedImageIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	nets, target := deniedImageNetworksV6, ip
	if v4 := ip.To4(); v4 != nil {
		nets, target = deniedImageNetworksV4, v4
	}
	for _, n := range nets {
		if n.Contains(target) {
			return true
		}
	}
	return ip.IsMulticast()
}

func isLocalHostname(host string) bool {
	l := strings.ToLower(strings.TrimSuffix(host, "."))
	return l == "localhost" || strings.HasSuffix(l, ".localhost") || strings.HasSuffix(l, ".local")
}

func looksLikeNonStandardIP(host string) bool {
	if host == "" {
		return false
	}
	for _, p := range strings.Split(host, ".") {
		if p == "" {
			return true
		}
		if rest, ok := strings.CutPrefix(strings.ToLower(p), "0x"); ok {
			if rest == "" || strings.Trim(rest, "0123456789abcdef") != "" {
				return false
			}
		} else if strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

func sniffImageExt(data []byte) string {
	s := string(data[:min(len(data), 12)])
	switch {
	case len(data) >= 8 && strings.HasPrefix(s, "\x89PNG"):
		return ".png"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg"
	case len(data) >= 4 && strings.HasPrefix(s, "GIF8"):
		return ".gif"
	case len(data) >= 4 && (strings.HasPrefix(s, "II\x2a\x00") || strings.HasPrefix(s, "MM\x00\x2a")):
		return ".tiff"
	case len(data) >= 12 && s[:4] == "RIFF" && s[8:12] == "WEBP":
		return ".webp"
	case len(data) >= 2 && s[:2] == "BM":
		return ".bmp"
	case len(data) >= 12 && s[4:8] == "ftyp":
		if strings.Contains("heic|heix|hevc|hevx", s[8:12]) {
			return ".heic"
		}
		if strings.Contains("mif1|msf1|heif", s[8:12]) {
			return ".heif"
		}
	}
	return ""
}

func looksLikeTextOrHTML(data []byte) bool {
	t := strings.TrimSpace(string(data[:min(len(data), 128)]))
	return t == "" || t[0] == '<' || t[0] == '{' || t[0] == '['
}

func imageFileName(finalURL *url.URL, title, ext string) string {
	name := ""
	if finalURL != nil {
		if b := path.Base(finalURL.Path); b != "" && b != "." && b != "/" {
			name = b
		}
	}
	if strings.TrimSpace(name) == "" {
		name = strings.TrimSpace(title)
	}
	if stem := strings.TrimSpace(strings.TrimSuffix(name, path.Ext(name))); stem != "" {
		return stem + ext
	}
	return "web-image" + ext
}

func isRedirectStatus(s int) bool { return s == 301 || s == 302 || s == 303 || s == 307 || s == 308 }

func isTimeoutError(err error) bool {
	var netErr net.Error
	return err != nil && (errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()))
}

func imageFetchError(status int, code, format string, args ...any) *Error {
	return Errorf(status, code, "%s 可以把图片直接拖到刘海收集。", fmt.Sprintf(format, args...))
}
func imageURLRejected(format string, args ...any) *Error {
	return imageFetchError(http.StatusUnprocessableEntity, "image_url_rejected", format, args...)
}
func (f *ImageFetcher) tooLarge() *Error {
	return imageFetchError(http.StatusUnprocessableEntity, "image_too_large", "图片超过 %s 上限", humanBytes(f.opts.MaxBytes))
}
func humanBytes(size int64) string {
	if size >= 1<<20 {
		return fmt.Sprintf("%d MB", size/(1<<20))
	}
	if size >= 1<<10 {
		return fmt.Sprintf("%d KB", size/(1<<10))
	}
	return fmt.Sprintf("%d 字节", size)
}
func (f *ImageFetcher) downloadFailed(pacOnly bool, format string, args ...any) *Error {
	msg := fmt.Sprintf(format, args...)
	if pacOnly {
		msg += "（系统使用 PAC 自动代理，桌面端暂不支持）"
	}
	return imageFetchError(http.StatusBadGateway, "image_download_failed", "%s", msg)
}
