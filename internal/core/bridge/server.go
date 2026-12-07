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

type Options struct {
	Port               int
	RuntimePortPath    string
	PortRangeStart     int
	PortRangeEnd       int
	PairingPath        string
	Backend            Backend
	Approver           PairApprover
	PairTimeout        time.Duration
	CallTimeout        time.Duration
	MaxJSONBytes       int64
	MaxImageBytes      int64
	MaxMultipartBytes  int64
	RateLimitFailures  int
	RateLimitWindow    time.Duration
	SyncDownloadBudget time.Duration
	SyncDeadline       time.Duration
	Fetcher            *ImageFetcher
	Now                func() time.Time
}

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

func New(opts Options) (*Server, error) {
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
		opts: opts, backend: opts.Backend, approver: opts.Approver, pairs: pairs,
		limiter: newRateLimiter(opts.RateLimitFailures, opts.RateLimitWindow),
		fetcher: fetcher, now: opts.Now, stopCh: make(chan struct{}), dynamicPort: dynamicPort,
	}
	server.stopCtx, server.stopCancel = context.WithCancel(context.Background())
	if opts.Port > 0 {
		server.port = opts.Port
	} else if dynamicPort {
		server.port = DefaultPort
	}
	return server, nil
}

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
	port, dynamicPort, rangeStart, rangeEnd := s.opts.Port, s.dynamicPort, s.opts.PortRangeStart, s.opts.PortRangeEnd
	s.mu.Unlock()

	clearStarting := func() { s.mu.Lock(); s.starting = false; s.mu.Unlock() }

	var listener net.Listener
	var actualPort int
	var err error
	switch {
	case dynamicPort:
		listener, actualPort, err = listenDynamicPort(rangeStart, rangeEnd)
	case port > 0:
		listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			err = fmt.Errorf("本地桥接端口 %d 被占用或无法监听: %w", port, err)
		}
		actualPort = port
	default:
		listener, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			err = fmt.Errorf("本地桥接端口分配失败: %w", err)
		} else if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
			actualPort = tcpAddr.Port
		}
	}
	if err != nil {
		clearStarting()
		return err
	}

	httpServer := &http.Server{
		Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 75 * time.Second, WriteTimeout: 90 * time.Second,
	}
	s.mu.Lock()
	s.starting = false
	if s.stopped {
		s.mu.Unlock()
		_ = listener.Close()
		return errors.New("本地桥接服务在启动期间已停止")
	}
	s.listener, s.httpServer, s.port = listener, httpServer, actualPort
	s.mu.Unlock()

	if s.opts.RuntimePortPath != "" {
		_ = writeRuntimePort(s.opts.RuntimePortPath, actualPort, s.now())
	}
	go func() { _ = httpServer.Serve(listener) }()
	return nil
}

func listenDynamicPort(rangeStart, rangeEnd int) (net.Listener, int, error) {
	for p := rangeStart; p <= rangeEnd; p++ {
		if listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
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
	s.httpServer, s.listener = nil, nil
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

func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("127.0.0.1:%d", s.port)
}

func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.port
}

func (s *Server) RevokeAll() (int, error) { return s.pairs.RevokeAll() }
func (s *Server) PairingCount() int       { return s.pairs.Count() }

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
	if r.Method == http.MethodOptions {
		s.handlePreflight(w, r.URL.Path, origin, extensionID, originPresent)
		return
	}
	authed := func(method string, fn func(http.ResponseWriter, *http.Request)) {
		if requireMethod(w, r, method) {
			if _, ok := s.authorize(w, r, origin, extensionID, originPresent); ok {
				fn(w, r)
			}
		}
	}
	switch r.URL.Path {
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
		if requireMethod(w, r, http.MethodPost) {
			s.handlePair(w, r, origin, extensionID, originPresent)
		}
	case "/v1/status":
		authed(http.MethodGet, s.handleStatus)
	case "/v1/items/clip":
		authed(http.MethodPost, s.handleClip)
	case "/v1/x/bookmarks/check":
		authed(http.MethodPost, s.handleXBookmarksCheck)
	case "/v1/x/bookmarks/sync":
		authed(http.MethodPost, s.handleXBookmarksSync)
	default:
		writeError(w, http.StatusNotFound, "not_found", "未知的桥接接口")
	}
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", fmt.Sprintf("该接口只接受 %s 请求", method))
	return false
}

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

func (s *Server) authorize(w http.ResponseWriter, r *http.Request, origin, extensionID string, originPresent bool) (Pairing, bool) {
	key, now := rateKey(origin, originPresent), s.now()
	rejectAuth := func(msg string) (Pairing, bool) {
		if s.allowAttempt(w, key, now) {
			s.limiter.record(key, now)
			writeError(w, http.StatusUnauthorized, "unauthorized", msg)
		}
		return Pairing{}, false
	}
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return rejectAuth("缺少配对令牌：请先在浏览器扩展里连接 assetry 桌面端")
	}
	pairing, ok := s.pairs.Lookup(token)
	if !ok {
		return rejectAuth("配对令牌已失效或被撤销：请在浏览器扩展里重新连接 assetry")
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

func (s *Server) allowAttempt(w http.ResponseWriter, key string, now time.Time) bool {
	ok, retry := s.limiter.allow(key, now)
	if ok {
		return true
	}
	seconds := max(1, int((retry+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, "rate_limited", fmt.Sprintf("本地请求失败次数过多，请 %d 秒后再试", seconds))
	return false
}

func (s *Server) echoCORS(w http.ResponseWriter, origin string) {
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
}

func (s *Server) hostAllowed(host string) bool {
	s.mu.Lock()
	port := s.port
	s.mu.Unlock()
	return host == fmt.Sprintf("127.0.0.1:%d", port)
}

func (s *Server) decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxJSONBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("请求体超过 %d 字节上限", s.opts.MaxJSONBytes))
		} else {
			writeError(w, http.StatusBadRequest, "invalid_body", "请求体不是合法的 JSON")
		}
		return false
	}
	return true
}

type outcome[T any] struct {
	value T
	err   error
}

func callBackend[T any](s *Server, fn func(call *Call) (T, error)) (T, error) {
	return callBackendContext[T](s, nil, s.opts.CallTimeout, fn)
}

func callBackendContext[T any](s *Server, ctx context.Context, timeout time.Duration, fn func(call *Call) (T, error)) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var zero T
	if ctx.Err() != nil {
		return zero, Errorf(http.StatusInternalServerError, "request_canceled", "浏览器扩展连接已断开，本次未写入，可重试")
	}
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	if s.stopCtx != nil && s.stopCtx.Err() != nil {
		return zero, Errorf(http.StatusInternalServerError, "bridge_stopped", "本地桥接服务正在退出，本次未写入，可重试")
	}
	if timeout <= 0 {
		return zero, Errorf(http.StatusInternalServerError, "main_thread_timeout", "主线程处理超时（%s），本次未写入，可重试", timeout)
	}
	call, ch := NewCall(), make(chan outcome[T], 1)
	go func() { v, err := fn(call); ch <- outcome[T]{v, err} }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.value, res.err
	case <-timer.C:
		if !call.Cancel() {
			res := <-ch
			return res.value, res.err
		}
		if call.Phase() == PhaseStorage {
			return zero, Errorf(http.StatusInternalServerError, "storage_write_timeout", "写入磁盘超时，本次未入库，可重试")
		}
		return zero, Errorf(http.StatusInternalServerError, "main_thread_timeout", "主线程处理超时（%s），本次未写入，可重试", timeout)
	case <-s.stopCh:
		if !call.Cancel() {
			res := <-ch
			return res.value, res.err
		}
		return zero, Errorf(http.StatusInternalServerError, "bridge_stopped", "本地桥接服务正在退出，本次未写入，可重试")
	case <-ctx.Done():
		if call.Cancel() {
			return zero, Errorf(http.StatusInternalServerError, "request_canceled", "浏览器扩展连接已断开，本次未写入，可重试")
		}
		return zero, ctx.Err()
	}
}

func writeBackendError(w http.ResponseWriter, err error) {
	var bridgeErr *Error
	if errors.As(err, &bridgeErr) {
		writeError(w, bridgeErr.Status, bridgeErr.Code, bridgeErr.Message)
		return
	}
	msg := strings.TrimSpace(err.Error())
	if runes := []rune(msg); len(runes) > 240 {
		msg = string(runes[:240]) + "…"
	}
	writeError(w, http.StatusInternalServerError, "internal_error", "本地处理失败："+msg)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if payload != nil {
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	if strings.TrimSpace(message) == "" {
		message = statusText(status)
	}
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

func isLoopbackAddress(remoteAddr string) bool {
	host := remoteAddr
	if parsedHost, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = parsedHost
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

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

func rateKey(origin string, present bool) string {
	if !present {
		return ""
	}
	return origin
}

func bearerToken(header string) string {
	trimmed := strings.TrimSpace(header)
	const prefix = "bearer "
	if len(trimmed) <= len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(trimmed[len(prefix):])
}

func stripControlChars(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sanitizeClientName(raw string) string {
	name := strings.TrimSpace(stripControlChars(raw))
	if runes := []rune(name); len(runes) > MaxClientNameRunes {
		name = string(runes[:MaxClientNameRunes])
	}
	if name == "" {
		return "浏览器扩展"
	}
	return name
}
