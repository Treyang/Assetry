package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options 是桥接服务的全部可注入参数；零值字段会退化成默认值（端口除外）。
type Options struct {
	// Port 为 0 时走动态端口区间探测；正数表示显式锁定该端口（被占用即报错，不换端口）；
	// 负数表示由系统分配端口（仅测试使用）。
	Port int
	// RuntimePortPath 是 bridge-runtime.json 的绝对路径；为空则不写运行时端口文件。
	RuntimePortPath string
	// PortRangeStart / PortRangeEnd 是动态端口模式下的探测区间（含两端），默认
	// DefaultPortStart..DefaultPortEnd；单测可改成自定义小区间，避免碰本机真实的 41627。
	PortRangeStart int
	PortRangeEnd   int
	// PairingPath 是 bridge-pairing.json 的绝对路径，必填。
	PairingPath string
	// Backend 是 UI 层实现的业务能力，必填。
	Backend Backend
	// Approver 是 UI 层实现的配对确认，必填。
	Approver PairApprover
	// PairTimeout 是等待人工确认的最长时间，默认 60 秒。
	PairTimeout time.Duration
	// CallTimeout 是等待主线程处理业务调用的最长时间，默认 30 秒。
	CallTimeout time.Duration
	// MaxJSONBytes / MaxImageBytes / MaxMultipartBytes 是请求体大小上限。
	MaxJSONBytes      int64
	MaxImageBytes     int64
	MaxMultipartBytes int64
	// RateLimitFailures / RateLimitWindow 是失败尝试限流参数。
	RateLimitFailures int
	RateLimitWindow   time.Duration
	// SyncDownloadBudget 是同一批 X 书签补图下载的总预算，默认 20 秒。
	// 它只是 sync 请求绝对截止时间的一部分：整批必须在 SyncDeadline 内结束（含排队等槽位与下载）。
	SyncDownloadBudget time.Duration
	// SyncDeadline 是 sync 请求从收到起的绝对截止时间，默认 50 秒，必须小于扩展侧 60 秒超时。
	SyncDeadline time.Duration
	// Fetcher 可注入图片下载器（测试用）；nil 时按默认参数构造。
	Fetcher *ImageFetcher
	// Now 可注入时钟（测试用），默认 time.Now。
	Now func() time.Time
}

// Server 是只监听 127.0.0.1 的本地桥接 HTTP 服务。
type Server struct {
	opts     Options
	backend  Backend
	approver PairApprover
	pairs    *PairingStore
	limiter  *rateLimiter
	fetcher  *ImageFetcher
	now      func() time.Time

	mu          sync.Mutex
	listener    net.Listener
	httpServer  *http.Server
	port        int
	dynamicPort bool
	starting    bool
	stopped     bool

	stopCh      chan struct{}
	stopCtx     context.Context
	stopCancel  context.CancelFunc
	stopOnce    sync.Once
	pendingPair atomic.Int32
}

// New 构造桥接服务（不监听端口），并加载已有配对凭证。
func New(opts Options) (*Server, error) {
	// 必须在 applyOptionDefaults 改写 opts 之前记录：显式传 0 表示走动态端口区间，
	// 不能再被默认值悄悄改成固定端口。
	dynamicPort := opts.Port == 0
	applyOptionDefaults(&opts)
	if opts.Backend == nil {
		return nil, errors.New("bridge: 缺少 Backend 实现")
	}
	if opts.Approver == nil {
		return nil, errors.New("bridge: 缺少配对确认实现")
	}
	pairs, err := LoadPairingStore(opts.PairingPath, opts.Now)
	if err != nil {
		return nil, err
	}
	fetcher := opts.Fetcher
	if fetcher == nil {
		fetcher = NewImageFetcher(ImageFetcherOptions{})
	}
	server := &Server{
		opts:        opts,
		backend:     opts.Backend,
		approver:    opts.Approver,
		pairs:       pairs,
		limiter:     newRateLimiter(opts.RateLimitFailures, opts.RateLimitWindow),
		fetcher:     fetcher,
		now:         opts.Now,
		stopCh:      make(chan struct{}),
		dynamicPort: dynamicPort,
	}
	server.stopCtx, server.stopCancel = context.WithCancel(context.Background())
	switch {
	case opts.Port > 0:
		server.port = opts.Port
	case dynamicPort:
		// Start() 前仍默认设为 DefaultPort，兼容 newTestServer 直接调 ServeHTTP 的既有测试。
		server.port = DefaultPort
	}
	// opts.Port < 0（仅测试用的系统分配端口）：server.port 保持 0，直到 Start() 得到真实端口。
	return server, nil
}

// applyOptionDefaults 填充零值默认项。注意：不再把 opts.Port == 0 强改成 DefaultPort——
// opts.Port == 0 是「走动态端口区间」的显式信号，由 New() 在调用本函数前记录到 dynamicPort。
func applyOptionDefaults(opts *Options) {
	if opts.PortRangeStart <= 0 {
		opts.PortRangeStart = DefaultPortStart
	}
	if opts.PortRangeEnd <= 0 {
		opts.PortRangeEnd = DefaultPortEnd
	}
	if opts.PairTimeout <= 0 {
		opts.PairTimeout = DefaultPairTimeout
	}
	if opts.CallTimeout <= 0 {
		opts.CallTimeout = DefaultCallTimeout
	}
	if opts.MaxJSONBytes <= 0 {
		opts.MaxJSONBytes = DefaultMaxJSONBytes
	}
	if opts.MaxImageBytes <= 0 {
		opts.MaxImageBytes = DefaultMaxImageBytes
	}
	if opts.MaxMultipartBytes <= 0 {
		opts.MaxMultipartBytes = opts.MaxImageBytes + DefaultMultipartSlack
	}
	if opts.RateLimitFailures <= 0 {
		opts.RateLimitFailures = DefaultRateLimitFailures
	}
	if opts.RateLimitWindow <= 0 {
		opts.RateLimitWindow = DefaultRateLimitWindow
	}
	if opts.SyncDeadline <= 0 {
		opts.SyncDeadline = DefaultSyncDeadline
	}
	if opts.SyncDownloadBudget <= 0 || opts.SyncDownloadBudget > opts.SyncDeadline {
		opts.SyncDownloadBudget = min(DefaultSyncDownloadBudget, opts.SyncDeadline)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
}

// Start 在 127.0.0.1 上监听并开始服务。
// 动态模式（dynamicPort）：依次尝试区间内每个端口，被占用自动试下一个，区间全满回退系统分配。
// 显式模式（Options.Port > 0）：严格只绑定该端口，被占返回明确错误（不换端口）。
// 测试模式（Options.Port < 0）：由系统分配端口。
func (s *Server) Start() error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errors.New("本地桥接服务已停止")
	}
	if s.httpServer != nil || s.starting {
		s.mu.Unlock()
		return errors.New("本地桥接服务已在运行")
	}
	s.starting = true
	port := s.opts.Port
	dynamicPort := s.dynamicPort
	rangeStart := s.opts.PortRangeStart
	rangeEnd := s.opts.PortRangeEnd
	s.mu.Unlock()

	clearStarting := func() {
		s.mu.Lock()
		s.starting = false
		s.mu.Unlock()
	}

	var listener net.Listener
	var actualPort int
	var err error

	switch {
	case dynamicPort:
		listener, actualPort, err = listenDynamicPort(rangeStart, rangeEnd)
		if err != nil {
			clearStarting()
			return err
		}
	case port > 0:
		bind := fmt.Sprintf("127.0.0.1:%d", port)
		listener, err = net.Listen("tcp", bind)
		if err != nil {
			clearStarting()
			return fmt.Errorf("本地桥接端口 %d 被占用或无法监听: %w", port, err)
		}
		actualPort = port
	default:
		// port < 0：仅测试使用，由系统分配端口。
		listener, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			clearStarting()
			return fmt.Errorf("本地桥接端口分配失败: %w", err)
		}
		if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
			actualPort = tcpAddr.Port
		}
	}

	httpServer := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       75 * time.Second,
		// WriteTimeout 必须大于 60 秒配对等待，否则人工确认期间写响应会被掐断
		WriteTimeout: 90 * time.Second,
	}

	s.mu.Lock()
	s.starting = false
	if s.stopped {
		s.mu.Unlock()
		_ = listener.Close()
		return errors.New("本地桥接服务在启动期间已停止")
	}
	s.listener = listener
	s.httpServer = httpServer
	s.port = actualPort
	s.mu.Unlock()

	if s.opts.RuntimePortPath != "" {
		_ = writeRuntimePort(s.opts.RuntimePortPath, actualPort, s.now())
	}

	go func() {
		if serveErr := httpServer.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// Serve 返回非关闭错误时不再有可用监听，交由 Stop/重启处理
			_ = serveErr
		}
	}()
	return nil
}

// listenDynamicPort 依次尝试 127.0.0.1:<p>（p 从 rangeStart 到 rangeEnd），
// 全部被占用时回退 127.0.0.1:0 由系统分配端口。
func listenDynamicPort(rangeStart, rangeEnd int) (net.Listener, int, error) {
	for p := rangeStart; p <= rangeEnd; p++ {
		bind := fmt.Sprintf("127.0.0.1:%d", p)
		listener, err := net.Listen("tcp", bind)
		if err == nil {
			return listener, p, nil
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, 0, fmt.Errorf("本地桥接动态端口区间 %d~%d 均被占用，且系统分配端口也失败: %w", rangeStart, rangeEnd, err)
	}
	actualPort := 0
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}
	return listener, actualPort, nil
}

// Stop 关闭服务：先拒绝所有等待中的配对，再优雅关闭 HTTP 连接，最后清理运行时端口文件（仅当归属本进程）。
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		if s.stopCancel != nil {
			s.stopCancel()
		}
	})
	s.mu.Lock()
	s.stopped = true
	server := s.httpServer
	s.httpServer = nil
	s.listener = nil
	s.mu.Unlock()
	if s.opts.RuntimePortPath != "" {
		_ = removeRuntimePortIfOwned(s.opts.RuntimePortPath)
	}
	if server == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
	}
}

// Addr 返回当前监听地址（测试与诊断用）。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("127.0.0.1:%d", s.port)
}

// Port 返回当前监听端口；未开始时返回配置端口。
func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

// RevokeAll 撤销全部浏览器扩展配对（应用菜单「断开浏览器扩展连接」）。
func (s *Server) RevokeAll() (int, error) {
	return s.pairs.RevokeAll()
}

// PairingCount 返回当前已配对的扩展数量。
func (s *Server) PairingCount() int {
	return s.pairs.Count()
}

// ServeHTTP 实现全部中间件校验：回环来源、Host、Origin、令牌与限流。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAddress(r.RemoteAddr) {
		writeError(w, http.StatusForbidden, "forbidden_client", "只接受来自本机回环地址的请求")
		return
	}
	if !s.hostAllowed(r.Host) {
		writeError(w, http.StatusForbidden, "forbidden_host", "请求的 Host 头与本地桥接地址不符")
		return
	}
	origin, extensionID, originPresent, originValid := parseExtensionOrigin(r.Header.Get("Origin"))
	if !originValid {
		writeError(w, http.StatusForbidden, "forbidden_origin", "只接受 chrome-extension:// 扩展来源的请求")
		return
	}
	path := r.URL.Path
	if r.Method == http.MethodOptions {
		s.handlePreflight(w, path, origin, extensionID, originPresent)
		return
	}

	switch path {
	case "/v1/health":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		resp := map[string]string{"app": AppName, "protocol": ProtocolVersion}
		if originPresent && s.pairs.HasExtension(extensionID) {
			s.echoCORS(w, origin)
			if nonce := strings.TrimSpace(r.URL.Query().Get("nonce")); nonce != "" {
				if proof, ok := s.pairs.HealthProof(extensionID, nonce); ok {
					resp["auth_proof"] = proof
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case "/v1/pair":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		s.handlePair(w, r, origin, extensionID, originPresent)
	case "/v1/status":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		if _, ok := s.authorize(w, r, origin, extensionID, originPresent); ok {
			s.handleStatus(w, r)
		}
	case "/v1/items/clip":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		if _, ok := s.authorize(w, r, origin, extensionID, originPresent); ok {
			s.handleClip(w, r)
		}
	case "/v1/x/bookmarks/check":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		if _, ok := s.authorize(w, r, origin, extensionID, originPresent); ok {
			s.handleXBookmarksCheck(w, r)
		}
	case "/v1/x/bookmarks/sync":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		if _, ok := s.authorize(w, r, origin, extensionID, originPresent); ok {
			s.handleXBookmarksSync(w, r)
		}
	default:
		writeError(w, http.StatusNotFound, "not_found", "未知的桥接接口")
	}
}

// requireMethod 校验 HTTP 方法并写 405 响应。
func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", fmt.Sprintf("该接口只接受 %s 请求", method))
	return false
}

// handlePreflight 处理 CORS 预检：只对已配对扩展（或即将配对的 /v1/pair）回显精确来源。
func (s *Server) handlePreflight(w http.ResponseWriter, path, origin, extensionID string, originPresent bool) {
	if !originPresent {
		writeError(w, http.StatusForbidden, "forbidden_origin", "预检请求缺少 Origin")
		return
	}
	if path != "/v1/pair" && !s.pairs.HasExtension(extensionID) {
		writeError(w, http.StatusForbidden, "forbidden_origin", "该扩展尚未与 assetry 配对")
		return
	}
	s.echoCORS(w, origin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Allow-Private-Network", "true")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// authorize 校验 Bearer 令牌与来源；有效令牌不受失败限流影响。
func (s *Server) authorize(w http.ResponseWriter, r *http.Request, origin, extensionID string, originPresent bool) (Pairing, bool) {
	key := rateKey(origin, originPresent)
	now := s.now()
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		if !s.allowAttempt(w, key, now) {
			return Pairing{}, false
		}
		s.limiter.record(key, now)
		writeError(w, http.StatusUnauthorized, "unauthorized", "缺少配对令牌：请先在浏览器扩展里连接 assetry 桌面端")
		return Pairing{}, false
	}
	pairing, ok := s.pairs.Lookup(token)
	if !ok {
		if !s.allowAttempt(w, key, now) {
			return Pairing{}, false
		}
		s.limiter.record(key, now)
		writeError(w, http.StatusUnauthorized, "unauthorized", "配对令牌已失效或被撤销：请在浏览器扩展里重新连接 assetry")
		return Pairing{}, false
	}
	if originPresent && extensionID != pairing.ExtensionID {
		writeError(w, http.StatusForbidden, "forbidden_origin", "请求来源与已配对的浏览器扩展不一致")
		return Pairing{}, false
	}
	if !originPresent && r.Method != http.MethodGet {
		writeError(w, http.StatusForbidden, "forbidden_origin", "写请求必须来自已配对的浏览器扩展（缺少 Origin）")
		return Pairing{}, false
	}
	if originPresent {
		s.echoCORS(w, origin)
	}
	return pairing, true
}

// allowAttempt 检查失败尝试限流；被限流时直接写 429 + Retry-After。
func (s *Server) allowAttempt(w http.ResponseWriter, key string, now time.Time) bool {
	ok, retry := s.limiter.allow(key, now)
	if ok {
		return true
	}
	seconds := int(retry.Seconds())
	if retry%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, "rate_limited", fmt.Sprintf("本地请求失败次数过多，请 %d 秒后再试", seconds))
	return false
}

// echoCORS 回显精确的扩展来源，绝不使用通配符。
func (s *Server) echoCORS(w http.ResponseWriter, origin string) {
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
}

// hostAllowed 校验 Host 头等于 127.0.0.1:<port>（防 DNS Rebinding）。
func (s *Server) hostAllowed(host string) bool {
	s.mu.Lock()
	port := s.port
	s.mu.Unlock()
	return host == fmt.Sprintf("127.0.0.1:%d", port)
}

// decodeJSONBody 解码 JSON 请求体并守住大小上限。
func (s *Server) decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxJSONBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("请求体超过 %d 字节上限", s.opts.MaxJSONBytes))
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_body", "请求体不是合法的 JSON")
		return false
	}
	return true
}

// outcome 是一次业务调用的结果。
type outcome[T any] struct {
	value T
	err   error
}

// callBackend 把业务调用投递到主线程并等待结果，超时语义见 callBackendContext。
func callBackend[T any](s *Server, fn func(call *Call) (T, error)) (T, error) {
	return callBackendContext[T](s, nil, s.opts.CallTimeout, fn)
}

// callBackendContext 在 timeout 内等待主线程执行 fn（fn 内部负责把闭包投递到主线程并调用 Call.Guard），
// 同时监听请求上下文（浏览器扩展断开）与服务停止：
//   - 到点闭包还没开始执行：置取消标记后返回 500；写盘阶段返回 storage_write_timeout，否则 main_thread_timeout；
//   - 闭包已经开始执行：等它跑完返回真实结果，绝不中途报失败，避免「已写库却报失败」；
//   - 服务停止：返回 500 bridge_stopped；扩展断开：立即取消尚未开始的工作并停止等待。
func callBackendContext[T any](s *Server, ctx context.Context, timeout time.Duration, fn func(call *Call) (T, error)) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, Errorf(http.StatusInternalServerError, "request_canceled", "浏览器扩展连接已断开，本次未写入，可重试")
	}
	// 请求上下文可能带更早的截止时间：等待不能越过扩展侧断开的时刻
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	if s.stopCtx != nil && s.stopCtx.Err() != nil {
		return zero, Errorf(http.StatusInternalServerError, "bridge_stopped", "本地桥接服务正在退出，本次未写入，可重试")
	}
	if timeout <= 0 {
		return zero, Errorf(http.StatusInternalServerError, "main_thread_timeout", "主线程处理超时（%s），本次未写入，可重试", timeout)
	}
	call := NewCall()
	ch := make(chan outcome[T], 1)
	go func() {
		value, err := fn(call)
		ch <- outcome[T]{value: value, err: err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-ch:
		return result.value, result.err
	case <-timer.C:
		if !call.Cancel() {
			// 闭包已开始执行：等它跑完拿真实结果，绝不中途报失败
			result := <-ch
			return result.value, result.err
		}
		if call.Phase() == PhaseStorage {
			return zero, Errorf(http.StatusInternalServerError, "storage_write_timeout", "写入磁盘超时，本次未入库，可重试")
		}
		return zero, Errorf(http.StatusInternalServerError, "main_thread_timeout", "主线程处理超时（%s），本次未写入，可重试", timeout)
	case <-s.stopCh:
		if !call.Cancel() {
			result := <-ch
			return result.value, result.err
		}
		return zero, Errorf(http.StatusInternalServerError, "bridge_stopped", "本地桥接服务正在退出，本次未写入，可重试")
	case <-ctx.Done():
		// 客户端断开：尚未开始的工作立即取消；已开始的闭包无法撤销，但不再占用等待方
		if call.Cancel() {
			return zero, Errorf(http.StatusInternalServerError, "request_canceled", "浏览器扩展连接已断开，本次未写入，可重试")
		}
		return zero, ctx.Err()
	}
}

// writeBackendError 把业务错误映射成契约里的状态码与错误体。
func writeBackendError(w http.ResponseWriter, err error) {
	var bridgeErr *Error
	if errors.As(err, &bridgeErr) {
		writeError(w, bridgeErr.Status, bridgeErr.Code, bridgeErr.Message)
		return
	}
	message := strings.TrimSpace(err.Error())
	if runes := []rune(message); len(runes) > 240 {
		message = string(runes[:240]) + "…"
	}
	writeError(w, http.StatusInternalServerError, "internal_error", "本地处理失败："+message)
}

// writeJSON 写一条 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if payload == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// writeError 写一条契约错误体 {"code":"...","message":"中文说明"}。
func writeError(w http.ResponseWriter, status int, code, message string) {
	if strings.TrimSpace(message) == "" {
		message = statusText(status)
	}
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

// isLoopbackAddress 判断发起请求的远端地址是否为回环地址。
func isLoopbackAddress(remoteAddr string) bool {
	host := remoteAddr
	if parsedHost, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = parsedHost
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

// parseExtensionOrigin 解析 Origin：必须是 chrome-extension://<32 位 a–p>，其余一律视为不合规。
func parseExtensionOrigin(raw string) (origin, extensionID string, present, valid bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false, true
	}
	const prefix = "chrome-extension://"
	if !strings.HasPrefix(trimmed, prefix) {
		return "", "", true, false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(trimmed, prefix), "/")
	if !validExtensionID(id) {
		return "", "", true, false
	}
	return prefix + id, id, true, true
}

// rateKey 返回限流键：无 Origin 时统一记同一个键。
func rateKey(origin string, present bool) string {
	if !present {
		return ""
	}
	return origin
}

// bearerToken 从 Authorization 头取出 Bearer 令牌。
func bearerToken(header string) string {
	trimmed := strings.TrimSpace(header)
	const prefix = "bearer "
	if len(trimmed) <= len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(trimmed[len(prefix):])
}

// sanitizeClientName 把扩展自报的客户端名压成单行短文本。
func sanitizeClientName(raw string) string {
	cleaned := strings.Builder{}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		cleaned.WriteRune(r)
	}
	name := strings.TrimSpace(cleaned.String())
	if runes := []rune(name); len(runes) > MaxClientNameRunes {
		name = string(runes[:MaxClientNameRunes])
	}
	if name == "" {
		return "浏览器扩展"
	}
	return name
}
