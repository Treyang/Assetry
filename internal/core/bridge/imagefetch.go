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

// 图片下载器的默认参数与边界。
const (
	// DefaultFetchMaxBytes 是单张图片的下载上限（50 MB）。
	DefaultFetchMaxBytes int64 = 50 << 20
	// DefaultFetchTimeout 是单张图片的总超时（覆盖连接、TLS、响应头与正文）。
	DefaultFetchTimeout = 30 * time.Second
	// maxImageURLLength 是允许下载的 URL 最大长度。
	maxImageURLLength = 8 * 1024
	// maxImageRedirects 是允许跟随的重定向次数上限。
	maxImageRedirects = 5
	// imageFetchConcurrency 是全局同时下载图片的上限。
	imageFetchConcurrency = 2
	// twimgImagePrefix 是允许桌面端代下载的 X 图片主机前缀。
	twimgImagePrefix = "https://pbs.twimg.com/"
	// imageFetchAccept 显式声明可识别格式，避免按 Accept 协商的 CDN 回 avif。
	imageFetchAccept = "image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8"
	// imageFetchUserAgent 是固定的下载 UA。
	imageFetchUserAgent = "Mozilla/5.0 (Macintosh) assetry/0.2"
)

// errDeniedImageAddress 标记「目标地址落在内网/本机网段」的连接拒绝，便于映射成 422。
var errDeniedImageAddress = errors.New("目标地址位于内网或本机网段，已拒绝")

// imageFetchSlots 是全局下载并发闸门（所有下载共用，最多 2 个）。
var imageFetchSlots = make(chan struct{}, imageFetchConcurrency)

// ImageFetcherOptions 控制图片下载器；零值字段使用默认值。
type ImageFetcherOptions struct {
	// MaxBytes 是单张图片上限，默认 50 MB。
	MaxBytes int64
	// Timeout 是单张图片总超时，默认 30 秒。
	Timeout time.Duration
	// ScutilPath 是读取 macOS 系统代理的可执行文件路径，默认 /usr/sbin/scutil。
	ScutilPath string
	// ScutilTimeout 是执行 scutil 的超时，默认 3 秒。
	ScutilTimeout time.Duration
	// ProxyCacheTTL 是系统代理配置的缓存时间，默认 30 秒。
	ProxyCacheTTL time.Duration
	// Now 可注入时钟（测试用）。
	Now func() time.Time
	// RunScutil 可注入 scutil 执行器（测试用）。
	RunScutil func(ctx context.Context) (string, error)
}

// FetchedImage 是一次成功下载的结果。
type FetchedImage struct {
	// Bytes 是图片原始字节。
	Bytes []byte
	// Ext 是按文件头/Content-Type 判定出的图片扩展名（含点，如 .png）。
	Ext string
	// FileName 是建议文件名（未消毒，落位前由 core 消毒）。
	FileName string
	// FinalURL 是跟随重定向后的最终地址。
	FinalURL *url.URL
}

// ImageFetcher 在 handler 协程里下载图片：不占主线程，全局最多 2 个并发。
type ImageFetcher struct {
	opts ImageFetcherOptions

	proxyMu       sync.Mutex
	proxyLoadedAt time.Time
	proxyCache    systemProxy
	proxyCacheOK  bool

	// 以下字段只在测试里设置，生产恒为零值。
	allowLoopback        bool
	dialOverride         func(addr string) string
	skipDialAddressCheck bool
	tlsConfig            *tls.Config
	envProxyOverride     func(target *url.URL) *url.URL
}

// NewImageFetcher 构造图片下载器。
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
		path, timeout := opts.ScutilPath, opts.ScutilTimeout
		opts.RunScutil = func(ctx context.Context) (string, error) {
			return runScutilProxy(ctx, path, timeout)
		}
	}
	return &ImageFetcher{opts: opts}
}

// Fetch 下载一张图片；title 用于 URL 末段缺文件名时的兜底命名，referer 非空时随请求发送。
func (f *ImageFetcher) Fetch(parent context.Context, rawURL, title, referer string) (*FetchedImage, error) {
	ctx, cancel := context.WithTimeout(parent, f.opts.Timeout)
	defer cancel()

	select {
	case imageFetchSlots <- struct{}{}:
		defer func() { <-imageFetchSlots }()
	case <-ctx.Done():
		return nil, imageFetchError(http.StatusBadGateway, "image_download_failed", "下载排队超时（同一时间最多同时下载 2 张图片）")
	}

	current := strings.TrimSpace(rawURL)
	redirects := 0
	pacOnly := false
	for {
		target, err := f.validateURL(current)
		if err != nil {
			return nil, err
		}
		proxy, pac := f.proxyForRequest(ctx, target)
		pacOnly = pacOnly || pac
		if proxy != nil {
			// 走代理时连接发生在代理端：先本地解析，任一结果落在拒绝网段就拒绝，防 DNS 重绑定。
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

		if location := resp.Header.Get("Location"); isRedirectStatus(resp.StatusCode) {
			_ = resp.Body.Close()
			if strings.TrimSpace(location) == "" {
				return nil, f.downloadFailed(pacOnly, "对方返回 %d 重定向但没有 Location", resp.StatusCode)
			}
			if redirects >= maxImageRedirects {
				return nil, imageURLRejected("重定向超过 %d 次，已拒绝", maxImageRedirects)
			}
			next, err := target.Parse(strings.TrimSpace(location))
			if err != nil {
				return nil, imageURLRejected("重定向目标地址不合法")
			}
			redirects++
			current = next.String()
			continue
		}
		return f.readImageResponse(ctx, resp, target, title, pacOnly)
	}
}

// FetchFirst 依次尝试多个候选地址，返回第一个成功的结果（X 书签原图先 url 再 fallback_url）。
func (f *ImageFetcher) FetchFirst(ctx context.Context, rawURLs []string, title, referer string) (*FetchedImage, error) {
	var lastErr error
	for _, raw := range rawURLs {
		image, err := f.Fetch(ctx, raw, title, referer)
		if err == nil {
			return image, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = imageURLRejected("缺少图片地址")
	}
	return nil, lastErr
}

// twimgImageCandidates 返回允许桌面端代下载的 X 图片候选地址（先原图，再 fallback）。
func twimgImageCandidates(image *SyncImage) []string {
	if image == nil {
		return nil
	}
	var candidates []string
	for _, raw := range []string{image.URL, image.FallbackURL} {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, twimgImagePrefix) {
			candidates = append(candidates, trimmed)
		}
	}
	return candidates
}

// readImageResponse 校验状态码、大小与图片格式，并把正文读进内存。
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
		ext = imageExtFromContentType(resp.Header.Get("Content-Type"))
	}
	if ext == "" {
		return nil, imageFetchError(http.StatusUnprocessableEntity, "image_not_supported", "下载到的内容不是可识别的图片格式（PNG / JPEG / GIF / TIFF / WebP，不支持 AVIF）")
	}
	return &FetchedImage{
		Bytes:    data,
		Ext:      ext,
		FileName: imageFileName(finalURL, title, ext),
		FinalURL: finalURL,
	}, nil
}

// validateURL 校验待下载地址：长度、协议、凭据、空主机、内网/本机地址与非标准 IP 写法。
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
	// 带区域标识的 IPv6（如 [::1%25lo0]、[fe80::1%25en0]）net.ParseIP 解析不了，会漏过网段检查，
	// 只有本机和链路本地地址才需要区域标识，一律拒绝；双重编码 %2525 解码后同样带 %，一并拦下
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

// doRequest 发一次 GET；重定向由调用方逐跳处理，以便每跳重新做地址检查。
func (f *ImageFetcher) doRequest(ctx context.Context, target *url.URL, proxy *url.URL, referer string) (*http.Response, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: -1}
	if proxy == nil && !f.skipDialAddressCheck {
		// 直连：在真正拨号时按解析出的 IP 检查，防 DNS 重绑定
		dialer.ControlContext = f.controlAddress
	}
	dialFunc := dialer.DialContext
	if f.dialOverride != nil {
		override := f.dialOverride
		dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, override(addr))
		}
	}
	transport := &http.Transport{
		DialContext:           dialFunc,
		TLSHandshakeTimeout:   10 * time.Second,
		ForceAttemptHTTP2:     true,
		DisableKeepAlives:     true,
		MaxIdleConns:          1,
		IdleConnTimeout:       time.Second,
		TLSClientConfig:       f.tlsConfig,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	if proxy != nil {
		transport.Proxy = http.ProxyURL(proxy)
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, imageURLRejected("图片地址不合法：%v", err)
	}
	req.Header.Set("Accept", imageFetchAccept)
	req.Header.Set("User-Agent", imageFetchUserAgent)
	if strings.TrimSpace(referer) != "" {
		req.Header.Set("Referer", strings.TrimSpace(referer))
	}
	return client.Do(req)
}

// controlAddress 在直连拨号时按真实目标 IP 检查内网/本机网段。
func (f *ImageFetcher) controlAddress(_ context.Context, _, address string, _ syscall.RawConn) error {
	// 这里是放行前的最后一道检查：拆不出主机、带区域标识或不是合法 IP，都拒绝而不是放行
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

// checkResolvedHost 在走代理前用本地 DNS 解析目标主机名，任一结果落在拒绝网段就拒绝。
// 本地解析失败不拦截：被墙域名在本地常解析失败，交给代理远程解析。
func (f *ImageFetcher) checkResolvedHost(ctx context.Context, host string) error {
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(addrs) == 0 {
		return nil
	}
	for _, addr := range addrs {
		if f.ipDenied(addr.IP) {
			return imageURLRejected("图片地址解析到内网或本机地址：%s", addr.IP)
		}
	}
	return nil
}

// ipDenied 判断 IP 是否在禁止访问的网段；测试开关只额外放行回环地址。
func (f *ImageFetcher) ipDenied(ip net.IP) bool {
	if !isDeniedImageIP(ip) {
		return false
	}
	if f.allowLoopback && ip.IsLoopback() {
		return false
	}
	return true
}

// deniedImageNetworksV4 是禁止访问的 IPv4 网段。
// 注意：刻意不含 198.18.0.0/15——那是本机代理软件 fake-ip 模式使用的网段。
var deniedImageNetworksV4 = mustParseCIDRs(
	"0.0.0.0/8",
	"127.0.0.0/8",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"100.64.0.0/10",
	"255.255.255.255/32",
)

// deniedImageNetworksV6 是禁止访问的 IPv6 网段。
var deniedImageNetworksV6 = mustParseCIDRs(
	"::/128",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
)

// mustParseCIDRs 解析一组 CIDR（编译期常量，解析失败直接 panic）。
func mustParseCIDRs(raw ...string) []*net.IPNet {
	networks := make([]*net.IPNet, 0, len(raw))
	for _, one := range raw {
		_, network, err := net.ParseCIDR(one)
		if err != nil {
			panic("bridge: 非法的拒绝网段 " + one)
		}
		networks = append(networks, network)
	}
	return networks
}

// isDeniedImageIP 判断 IP（含 IPv4 映射的 IPv6 写法）是否属于禁止访问的网段。
func isDeniedImageIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// To4 会把 IPv4 映射的 IPv6 写法（::ffff:127.0.0.1）还原成 IPv4，再按 IPv4 网段判断
		for _, network := range deniedImageNetworksV4 {
			if network.Contains(v4) {
				return true
			}
		}
		return ip.IsMulticast()
	}
	for _, network := range deniedImageNetworksV6 {
		if network.Contains(ip) {
			return true
		}
	}
	return ip.IsMulticast()
}

// isLocalHostname 判断主机名是否为本机专用名（localhost / *.localhost / *.local）。
func isLocalHostname(host string) bool {
	lowered := strings.ToLower(strings.TrimSuffix(host, "."))
	if lowered == "localhost" {
		return true
	}
	return strings.HasSuffix(lowered, ".localhost") || strings.HasSuffix(lowered, ".local")
}

// looksLikeNonStandardIP 判断主机名是否是「纯数字 / 0x 十六进制 / 0 开头八进制」这类非标准 IP 写法。
// 标准点分十进制已在此之前被 net.ParseIP 成功解析，不会走到这里；只要有一段既不是纯数字、
// 也不是 0x 十六进制，就按普通域名处理（避免把 0x7f.example.com 这类域名误判成 IP 写法）。
func looksLikeNonStandardIP(host string) bool {
	if host == "" {
		return false
	}
	for _, part := range strings.Split(host, ".") {
		if part == "" {
			return true
		}
		lowered := strings.ToLower(part)
		if strings.HasPrefix(lowered, "0x") {
			rest := lowered[2:]
			if rest == "" {
				return false
			}
			isHex := true
			for _, r := range rest {
				if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') {
					isHex = false
					break
				}
			}
			if !isHex {
				return false
			}
			continue
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// sniffImageExt 按文件头魔数嗅探图片扩展名（PNG / JPEG / GIF / TIFF / WebP / BMP / HEIC）。
func sniffImageExt(data []byte) string {
	switch {
	case len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		return ".png"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return ".jpg"
	case len(data) >= 4 && string(data[0:4]) == "GIF8":
		return ".gif"
	case len(data) >= 4 && (string(data[0:4]) == "II\x2a\x00" || string(data[0:4]) == "MM\x00\x2a"):
		return ".tiff"
	case len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return ".webp"
	case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
		return ".bmp"
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		brand := string(data[8:12])
		if brand == "heic" || brand == "heix" || brand == "hevc" || brand == "hevx" {
			return ".heic"
		}
		if brand == "mif1" || brand == "msf1" || brand == "heif" {
			return ".heif"
		}
	}
	return ""
}

// looksLikeTextOrHTML 拦截返回错误页/JSON/SVG 文本却伪造 image/* Content-Type 的无效响应。
func looksLikeTextOrHTML(data []byte) bool {
	trimmed := strings.TrimSpace(string(data[:min(len(data), 128)]))
	if trimmed == "" {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "<") || strings.HasPrefix(lower, "{") || strings.HasPrefix(lower, "[")
}

// imageExtFromContentType 把 Content-Type 映射成 core 认得的图片扩展名；AVIF 等一律返回空。
func imageExtFromContentType(raw string) string {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	switch strings.ToLower(mediaType) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/tiff":
		return ".tiff"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	case "image/heic":
		return ".heic"
	case "image/heif":
		return ".heif"
	default:
		return ""
	}
}

// imageFileName 生成建议文件名：URL 路径最后一段，没有就用 title；扩展名以内容判定结果为准。
func imageFileName(finalURL *url.URL, title, ext string) string {
	name := ""
	if finalURL != nil {
		base := path.Base(finalURL.Path)
		if base != "" && base != "." && base != "/" {
			name = base
		}
	}
	if strings.TrimSpace(name) == "" {
		name = strings.TrimSpace(title)
	}
	if name == "" {
		name = "web-image"
	}
	stem := strings.TrimSuffix(name, path.Ext(name))
	if strings.TrimSpace(stem) == "" {
		stem = "web-image"
	}
	return stem + ext
}

// isRedirectStatus 判断是否是需要跟随的重定向状态码。
func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

// isTimeoutError 判断错误是否属于超时。
func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// imageFetchError 生成带中文说明的下载错误（message 统一追加兜底建议）。
func imageFetchError(status int, code, format string, args ...any) *Error {
	return Errorf(status, code, "%s 可以把图片直接拖到刘海收集。", fmt.Sprintf(format, args...))
}

// imageURLRejected 表示地址检查未通过（422）。
func imageURLRejected(format string, args ...any) *Error {
	return imageFetchError(http.StatusUnprocessableEntity, "image_url_rejected", format, args...)
}

// tooLarge 表示图片超过大小上限（422）。
func (f *ImageFetcher) tooLarge() *Error {
	return imageFetchError(http.StatusUnprocessableEntity, "image_too_large", "图片超过 %s 上限", humanBytes(f.opts.MaxBytes))
}

// humanBytes 把字节数格式化成可读大小（错误信息用）。
func humanBytes(size int64) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%d MB", size/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%d KB", size/(1<<10))
	default:
		return fmt.Sprintf("%d 字节", size)
	}
}

// downloadFailed 表示网络错误、超时、非 2xx 或空正文（502），PAC 直连时补一句说明。
func (f *ImageFetcher) downloadFailed(pacOnly bool, format string, args ...any) *Error {
	message := fmt.Sprintf(format, args...)
	if pacOnly {
		message += "（系统使用 PAC 自动代理，桌面端暂不支持）"
	}
	return imageFetchError(http.StatusBadGateway, "image_download_failed", "%s", message)
}
