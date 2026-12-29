package bridge

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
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
	defaultScutilPath           = "/usr/sbin/scutil"
	defaultScutilTimeout        = 3 * time.Second
	defaultProxyCacheTTL        = 30 * time.Second
)

var (
	errDeniedImageAddress = errors.New("目标地址位于内网或本机网段，已拒绝")
	imageFetchSlots       = make(chan struct{}, imageFetchConcurrency)
	deniedImagePrefixes   = func() []netip.Prefix {
		raw := []string{"0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "255.255.255.255/32", "::/128", "::1/128", "fc00::/7", "fe80::/10"}
		out := make([]netip.Prefix, len(raw))
		for i, s := range raw {
			out[i] = netip.MustParsePrefix(s)
		}
		return out
	}()
	imageExtByMIME = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/jpg": ".jpg", "image/gif": ".gif", "image/tiff": ".tiff", "image/webp": ".webp", "image/bmp": ".bmp", "image/heic": ".heic", "image/heif": ".heif"}
)

type (
	proxyRule struct {
		host, suffix string
		cidr         *net.IPNet
	}
	systemProxy struct {
		httpEnabled, httpsEnabled, socksEnabled, pacEnabled bool
		httpHost, httpsHost, socksHost                      string
		httpPort, httpsPort, socksPort                      int
		exceptions                                          []proxyRule
	}
	ImageFetcherOptions struct {
		MaxBytes                              int64
		Timeout, ScutilTimeout, ProxyCacheTTL time.Duration
		ScutilPath                            string
		Now                                   func() time.Time
		RunScutil                             func(ctx context.Context) (string, error)
		AllowVideo                            bool
	}
	FetchedImage struct {
		Bytes         []byte
		Ext, FileName string
		FinalURL      *url.URL
	}
	ImageFetcher struct {
		opts                                              ImageFetcherOptions
		proxyMu                                           sync.Mutex
		proxyLoadedAt                                     time.Time
		proxyCache                                        systemProxy
		proxyCacheOK, allowLoopback, skipDialAddressCheck bool
		dialOverride                                      func(addr string) string
		tlsConfig                                         *tls.Config
		envProxyOverride                                  func(target *url.URL) *url.URL
	}
)

func (p systemProxy) matchesException(host string) bool {
	l := strings.ToLower(strings.Trim(host, "[]"))
	ip := net.ParseIP(l)
	return slices.ContainsFunc(p.exceptions, func(r proxyRule) bool {
		return (r.cidr != nil && ip != nil && r.cidr.Contains(ip)) || (r.host != "" && l == r.host) || (r.suffix != "" && (l == r.suffix || strings.HasSuffix(l, "."+r.suffix)))
	})
}
func (p systemProxy) proxyForURL(target *url.URL) *url.URL {
	build := func(scheme, host string, port int) *url.URL {
		if host = strings.TrimSpace(host); host == "" || port < 1 || port > 65535 {
			return nil
		}
		return &url.URL{Scheme: scheme, Host: net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))}
	}
	if target.Scheme == "https" && p.httpsEnabled && p.httpsHost != "" {
		return build("http", p.httpsHost, p.httpsPort)
	}
	if target.Scheme == "http" && p.httpEnabled && p.httpHost != "" {
		return build("http", p.httpHost, p.httpPort)
	}
	if p.socksEnabled {
		return build("socks5", p.socksHost, p.socksPort)
	}
	return nil
}
func parseScutilProxy(output string) systemProxy {
	var cfg systemProxy
	inEx := false
	for _, line := range strings.Split(output, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || t == "<dictionary> {" {
			continue
		}
		if strings.Contains(t, "<array>") {
			inEx = strings.TrimSpace(strings.SplitN(t, ":", 2)[0]) == "ExceptionsList"
			continue
		}
		if t == "}" || t == "}," {
			inEx = false
			continue
		}
		k, v, ok := strings.Cut(t, " : ")
		if !ok {
			if k, v, ok = strings.Cut(t, ":"); !ok {
				continue
			}
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if inEx {
			if v = strings.TrimSpace(strings.TrimSuffix(v, ",")); v == "" || strings.ContainsAny(v, "<>") {
				continue
			}
			if _, netw, err := net.ParseCIDR(v); strings.Contains(v, "/") && err == nil {
				cfg.exceptions = append(cfg.exceptions, proxyRule{cidr: netw})
			} else if sfx, ok := strings.CutPrefix(v, "*."); ok && sfx != "" {
				cfg.exceptions = append(cfg.exceptions, proxyRule{suffix: strings.ToLower(sfx)})
			} else if !strings.Contains(v, "/") {
				cfg.exceptions = append(cfg.exceptions, proxyRule{host: strings.ToLower(strings.Trim(v, "[]"))})
			}
			continue
		}
		switch k {
		case "HTTPEnable":
			cfg.httpEnabled = v == "1"
		case "HTTPProxy":
			cfg.httpHost = v
		case "HTTPPort":
			cfg.httpPort, _ = strconv.Atoi(v)
		case "HTTPSEnable":
			cfg.httpsEnabled = v == "1"
		case "HTTPSProxy":
			cfg.httpsHost = v
		case "HTTPSPort":
			cfg.httpsPort, _ = strconv.Atoi(v)
		case "SOCKSEnable":
			cfg.socksEnabled = v == "1"
		case "SOCKSProxy":
			cfg.socksHost = v
		case "SOCKSPort":
			cfg.socksPort, _ = strconv.Atoi(v)
		case "ProxyAutoConfigEnable":
			cfg.pacEnabled = v == "1"
		}
	}
	return cfg
}
func runScutilProxy(ctx context.Context, path string, timeout time.Duration) (string, error) {
	path, timeout = cmp.Or(path, defaultScutilPath), cmp.Or(timeout, defaultScutilTimeout)
	rCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(rCtx, path, "--proxy").Output()
	if err != nil {
		return "", fmt.Errorf("执行 %s --proxy 失败: %w", path, err)
	}
	return string(out), nil
}
func (f *ImageFetcher) proxyForRequest(ctx context.Context, target *url.URL) (*url.URL, bool) {
	if f.envProxyOverride != nil {
		return f.envProxyOverride(target), false
	}
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			p, _ := http.ProxyFromEnvironment(&http.Request{URL: target})
			return p, false
		}
	}
	f.proxyMu.Lock()
	if now := f.opts.Now(); f.proxyLoadedAt.IsZero() || now.Sub(f.proxyLoadedAt) >= f.opts.ProxyCacheTTL {
		f.proxyLoadedAt, f.proxyCacheOK, f.proxyCache = now, false, systemProxy{}
		if out, err := f.opts.RunScutil(ctx); err == nil {
			f.proxyCache, f.proxyCacheOK = parseScutilProxy(out), true
		}
	}
	cfg, ok := f.proxyCache, f.proxyCacheOK
	f.proxyMu.Unlock()
	if !ok || cfg.matchesException(target.Hostname()) {
		return nil, false
	}
	if cfg.httpEnabled || cfg.httpsEnabled || cfg.socksEnabled {
		return cfg.proxyForURL(target), false
	}
	return nil, cfg.pacEnabled
}
func NewImageFetcher(opts ImageFetcherOptions) *ImageFetcher {
	opts.MaxBytes, opts.Timeout = cmp.Or(opts.MaxBytes, DefaultFetchMaxBytes), cmp.Or(opts.Timeout, DefaultFetchTimeout)
	opts.ScutilPath, opts.ScutilTimeout, opts.ProxyCacheTTL = cmp.Or(opts.ScutilPath, defaultScutilPath), cmp.Or(opts.ScutilTimeout, defaultScutilTimeout), cmp.Or(opts.ProxyCacheTTL, defaultProxyCacheTTL)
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
		if loc := resp.Header.Get("Location"); slices.Contains([]int{301, 302, 303, 307, 308}, resp.StatusCode) {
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
func (f *ImageFetcher) FetchVideo(parent context.Context, rawURL, title, referer string) (*FetchedImage, error) {
	opts := f.opts
	opts.AllowVideo = true
	return (&ImageFetcher{opts: opts, proxyCache: f.proxyCache, proxyLoadedAt: f.proxyLoadedAt, proxyCacheOK: f.proxyCacheOK, allowLoopback: f.allowLoopback, skipDialAddressCheck: f.skipDialAddressCheck, dialOverride: f.dialOverride, tlsConfig: f.tlsConfig, envProxyOverride: f.envProxyOverride}).Fetch(parent, rawURL, title, referer)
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
	if f.opts.AllowVideo {
		if videoExt := sniffVideoExt(data, resp.Header.Get("Content-Type")); videoExt != "" {
			return &FetchedImage{Bytes: data, Ext: videoExt, FileName: imageFileName(finalURL, title, videoExt), FinalURL: finalURL}, nil
		}
	}
	if ext == "" {
		if looksLikeTextOrHTML(data) {
			return nil, imageFetchError(http.StatusUnprocessableEntity, "image_not_supported", "下载到的内容是网页或文本，不是有效媒体")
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
	switch {
	case len(raw) > maxImageURLLength:
		return nil, imageURLRejected("图片地址超过 %d 字节，已拒绝", maxImageURLLength)
	case raw == "":
		return nil, imageURLRejected("缺少图片地址")
	}
	parsed, err := url.Parse(raw)
	switch {
	case err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https"):
		return nil, imageURLRejected("图片地址必须以 http:// 或 https:// 开头")
	case parsed.Host == "" || parsed.Hostname() == "":
		return nil, imageURLRejected("图片地址缺少主机名")
	case parsed.User != nil:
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
	if l := strings.TrimSuffix(host, "."); l == "localhost" || strings.HasSuffix(l, ".localhost") || strings.HasSuffix(l, ".local") {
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
	transport := &http.Transport{DialContext: dialFunc, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true, DisableKeepAlives: true, MaxIdleConns: 1, IdleConnTimeout: time.Second, TLSClientConfig: f.tlsConfig, ResponseHeaderTimeout: 15 * time.Second}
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
	if ip := net.ParseIP(host); ip == nil {
		return fmt.Errorf("%w: 拨号地址不是合法 IP %s", errDeniedImageAddress, host)
	} else if f.ipDenied(ip) {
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
	if addrs, err := net.DefaultResolver.LookupIPAddr(lCtx, host); err == nil {
		for _, a := range addrs {
			if f.ipDenied(a.IP) {
				return imageURLRejected("图片地址解析到内网或本机地址：%s", a.IP)
			}
		}
	}
	return nil
}
func (f *ImageFetcher) ipDenied(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if f.allowLoopback && addr.IsLoopback() {
		return false
	}
	return addr.IsMulticast() || slices.ContainsFunc(deniedImagePrefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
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
func sniffVideoExt(data []byte, contentType string) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		brand := string(data[8:12])
		if slices.Contains([]string{"isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "dash", "MSNV", "mmp4"}, brand) {
			return ".mp4"
		}
		if brand == "qt  " {
			return ".mov"
		}
	}
	if len(data) >= 4 && string(data[:4]) == "\x1a\x45\xdf\xa3" {
		mt, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
		if err == nil && strings.EqualFold(mt, "video/webm") {
			return ".webm"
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
	if stem := strings.TrimSpace(strings.TrimSuffix(cmp.Or(strings.TrimSpace(name), strings.TrimSpace(title)), path.Ext(cmp.Or(strings.TrimSpace(name), strings.TrimSpace(title))))); stem != "" {
		return stem + ext
	}
	return "web-image" + ext
}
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
	sz, label := f.opts.MaxBytes, fmt.Sprintf("%d 字节", f.opts.MaxBytes)
	if sz >= 1<<20 {
		label = fmt.Sprintf("%d MB", sz/(1<<20))
	} else if sz >= 1<<10 {
		label = fmt.Sprintf("%d KB", sz/(1<<10))
	}
	kind := "图片"
	if f.opts.AllowVideo {
		kind = "视频"
	}
	return imageFetchError(http.StatusUnprocessableEntity, "image_too_large", "%s超过 %s 上限", kind, label)
}
func (f *ImageFetcher) downloadFailed(pacOnly bool, format string, args ...any) *Error {
	msg := fmt.Sprintf(format, args...)
	if pacOnly {
		msg += "（系统使用 PAC 自动代理，桌面端暂不支持）"
	}
	return imageFetchError(http.StatusBadGateway, "image_download_failed", "%s", msg)
}
