package bridge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Options struct {
	Port, PortRangeStart, PortRangeEnd, RateLimitFailures int
	RuntimePortPath, PairingPath                          string
	Backend                                               Backend
	Approver                                              PairApprover
	PairTimeout, CallTimeout, RateLimitWindow             time.Duration
	SyncDownloadBudget, SyncDeadline                      time.Duration
	MaxJSONBytes, MaxImageBytes, MaxMultipartBytes        int64
	Fetcher                                               *ImageFetcher
	Now                                                   func() time.Time
}
type Server struct {
	opts                           Options
	backend                        Backend
	approver                       PairApprover
	pairs                          *PairingStore
	limiter                        *rateLimiter
	fetcher                        *ImageFetcher
	now                            func() time.Time
	mu                             sync.Mutex
	listener                       net.Listener
	httpServer                     *http.Server
	port                           int
	dynamicPort, starting, stopped bool
	stopCh                         chan struct{}
	stopCtx                        context.Context
	stopCancel                     context.CancelFunc
	stopOnce                       sync.Once
	pendingPair                    atomic.Int32
}

func New(opts Options) (*Server, error) {
	dynamicPort := opts.Port == 0
	opts.PortRangeStart, opts.PortRangeEnd = cmp.Or(opts.PortRangeStart, DefaultPortStart), cmp.Or(opts.PortRangeEnd, DefaultPortEnd)
	opts.PairTimeout, opts.CallTimeout = cmp.Or(opts.PairTimeout, DefaultPairTimeout), cmp.Or(opts.CallTimeout, DefaultCallTimeout)
	opts.MaxJSONBytes, opts.MaxImageBytes = cmp.Or(opts.MaxJSONBytes, DefaultMaxJSONBytes), cmp.Or(opts.MaxImageBytes, DefaultMaxImageBytes)
	if opts.MaxMultipartBytes <= 0 {
		opts.MaxMultipartBytes = opts.MaxImageBytes + DefaultMultipartSlack
	}
	opts.RateLimitFailures, opts.RateLimitWindow = cmp.Or(opts.RateLimitFailures, DefaultRateLimitFailures), cmp.Or(opts.RateLimitWindow, DefaultRateLimitWindow)
	opts.SyncDeadline = cmp.Or(opts.SyncDeadline, DefaultSyncDeadline)
	if opts.SyncDownloadBudget <= 0 || opts.SyncDownloadBudget > opts.SyncDeadline {
		opts.SyncDownloadBudget = min(DefaultSyncDownloadBudget, opts.SyncDeadline)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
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
	s := &Server{
		opts: opts, backend: opts.Backend, approver: opts.Approver, pairs: pairs,
		limiter: newRateLimiter(opts.RateLimitFailures, opts.RateLimitWindow),
		fetcher: fetcher, now: opts.Now, stopCh: make(chan struct{}), dynamicPort: dynamicPort,
	}
	s.stopCtx, s.stopCancel = context.WithCancel(context.Background())
	if opts.Port > 0 {
		s.port = opts.Port
	} else if dynamicPort {
		s.port = DefaultPort
	}
	return s, nil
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
	port, dyn, rStart, rEnd := s.opts.Port, s.dynamicPort, s.opts.PortRangeStart, s.opts.PortRangeEnd
	s.mu.Unlock()
	var ln net.Listener
	var actualPort int
	var err error
	switch {
	case dyn:
		ln, actualPort, err = listenDynamicPort(rStart, rEnd)
	case port > 0:
		if ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			err = fmt.Errorf("本地桥接端口 %d 被占用或无法监听: %w", port, err)
		}
		actualPort = port
	default:
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			err = fmt.Errorf("本地桥接端口分配失败: %w", err)
		} else if ta, ok := ln.Addr().(*net.TCPAddr); ok {
			actualPort = ta.Port
		}
	}
	if err != nil {
		s.mu.Lock()
		s.starting = false
		s.mu.Unlock()
		return err
	}
	httpSrv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 75 * time.Second, WriteTimeout: 90 * time.Second}
	s.mu.Lock()
	s.starting = false
	if s.stopped {
		s.mu.Unlock()
		_ = ln.Close()
		return errors.New("本地桥接服务在启动期间已停止")
	}
	s.listener, s.httpServer, s.port = ln, httpSrv, actualPort
	s.mu.Unlock()
	if s.opts.RuntimePortPath != "" {
		_ = writeRuntimePort(s.opts.RuntimePortPath, actualPort, s.now())
	}
	go func() { _ = httpSrv.Serve(ln) }()
	return nil
}
func listenDynamicPort(rStart, rEnd int) (net.Listener, int, error) {
	for p := rStart; p <= rEnd; p++ {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
			return ln, p, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, 0, fmt.Errorf("本地桥接动态端口区间 %d~%d 均被占用，且系统分配端口也失败: %w", rStart, rEnd, err)
	}
	actual := 0
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		actual = ta.Port
	}
	return ln, actual, nil
}
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		if s.stopCancel != nil {
			s.stopCancel()
		}
	})
	s.mu.Lock()
	s.stopped, s.listener = true, nil
	srv := s.httpServer
	s.httpServer = nil
	s.mu.Unlock()
	if s.opts.RuntimePortPath != "" {
		_ = removeRuntimePortIfOwned(s.opts.RuntimePortPath)
	}
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if srv.Shutdown(ctx) != nil {
		_ = srv.Close()
	}
}
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("127.0.0.1:%d", s.port)
}
func (s *Server) Port() int               { s.mu.Lock(); defer s.mu.Unlock(); return s.port }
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
	origin, extID, originPresent, originValid := parseExtensionOrigin(r.Header.Get("Origin"))
	if !originValid {
		writeError(w, http.StatusForbidden, "forbidden_origin", "只接受 chrome-extension:// 扩展来源的请求")
		return
	}
	if r.Method == http.MethodOptions {
		s.handlePreflight(w, r.URL.Path, origin, extID, originPresent)
		return
	}
	authed := func(method string, fn func(http.ResponseWriter, *http.Request)) {
		if requireMethod(w, r, method) {
			if _, ok := s.authorize(w, r, origin, extID, originPresent); ok {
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
		if originPresent && s.pairs.HasExtension(extID) {
			s.echoCORS(w, origin)
			if nonce := strings.TrimSpace(r.URL.Query().Get("nonce")); nonce != "" {
				if proof, ok := s.pairs.HealthProof(extID, nonce); ok {
					resp["auth_proof"] = proof
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case "/v1/pair":
		if requireMethod(w, r, http.MethodPost) {
			s.handlePair(w, r, origin, extID, originPresent)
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
func (s *Server) handlePreflight(w http.ResponseWriter, path, origin, extID string, originPresent bool) {
	if !originPresent {
		writeError(w, http.StatusForbidden, "forbidden_origin", "预检请求缺少 Origin")
		return
	}
	if path != "/v1/pair" && !s.pairs.HasExtension(extID) {
		writeError(w, http.StatusForbidden, "forbidden_origin", "该扩展尚未与 assetry 配对")
		return
	}
	s.echoCORS(w, origin)
	h := w.Header()
	h.Set("Access-Control-Allow-Methods", "GET, POST")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Allow-Private-Network", "true")
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) authorize(w http.ResponseWriter, r *http.Request, origin, extID string, originPresent bool) (Pairing, bool) {
	key, now := rateKey(origin, originPresent), s.now()
	reject := func(msg string) (Pairing, bool) {
		if s.allowAttempt(w, key, now) {
			s.limiter.record(key, now)
			writeError(w, http.StatusUnauthorized, "unauthorized", msg)
		}
		return Pairing{}, false
	}
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return reject("缺少配对令牌：请先在浏览器扩展里连接 assetry 桌面端")
	}
	pairing, ok := s.pairs.Lookup(token)
	if !ok {
		return reject("配对令牌已失效或被撤销：请在浏览器扩展里重新连接 assetry")
	}
	if originPresent && extID != pairing.ExtensionID {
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
	sec := max(1, int((retry+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(sec))
	writeError(w, http.StatusTooManyRequests, "rate_limited", fmt.Sprintf("本地请求失败次数过多，请 %d 秒后再试", sec))
	return false
}
func (s *Server) echoCORS(w http.ResponseWriter, origin string) {
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
}
func (s *Server) hostAllowed(host string) bool {
	s.mu.Lock()
	p := s.port
	s.mu.Unlock()
	return host == fmt.Sprintf("127.0.0.1:%d", p)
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
	if d, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(d))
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
	var bErr *Error
	if errors.As(err, &bErr) {
		writeError(w, bErr.Status, bErr.Code, bErr.Message)
		return
	}
	msg := strings.TrimSpace(err.Error())
	if r := []rune(msg); len(r) > 240 {
		msg = string(r[:240]) + "…"
	}
	writeError(w, http.StatusInternalServerError, "internal_error", "本地处理失败："+msg)
}
func writeJSON(w http.ResponseWriter, status int, payload any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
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
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
func parseExtensionOrigin(raw string) (origin, extensionID string, present, valid bool) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", "", false, true
	}
	const pfx = "chrome-extension://"
	id, ok := strings.CutPrefix(t, pfx)
	if id = strings.TrimSuffix(id, "/"); !ok || !validExtensionID(id) {
		return "", "", true, false
	}
	return pfx + id, id, true, true
}
func rateKey(origin string, present bool) string {
	if !present {
		return ""
	}
	return origin
}
func bearerToken(header string) string {
	t := strings.TrimSpace(header)
	if len(t) <= 7 || !strings.EqualFold(t[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(t[7:])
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
	if r := []rune(name); len(r) > MaxClientNameRunes {
		name = string(r[:MaxClientNameRunes])
	}
	return cmp.Or(name, "浏览器扩展")
}

type CallPhase int

const (
	PhaseMainThread CallPhase = iota
	PhaseStorage
)

type Call struct {
	mu                sync.Mutex
	started, canceled bool
	phase             CallPhase
}

func NewCall() *Call                 { return &Call{} }
func (c *Call) SetPhase(p CallPhase) { c.mu.Lock(); c.phase = p; c.mu.Unlock() }
func (c *Call) Phase() CallPhase     { c.mu.Lock(); defer c.mu.Unlock(); return c.phase }
func (c *Call) Canceled() bool       { c.mu.Lock(); defer c.mu.Unlock(); return c.canceled }
func (c *Call) Started() bool        { c.mu.Lock(); defer c.mu.Unlock(); return c.started }
func (c *Call) Guard(fn func()) {
	if c.MarkStarted() {
		fn()
	}
}
func (c *Call) MarkStarted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return false
	}
	c.started = true
	return true
}
func (c *Call) Cancel() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return false
	}
	c.canceled = true
	return true
}

type runtimePortFile struct {
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}

func DefaultRuntimePortPath() (string, error) { return defaultBridgeConfigPath("bridge-runtime.json") }
func writeRuntimePort(path string, port int, now time.Time) error {
	if path == "" {
		return nil
	}
	return writeConfigJSONAtomic(path, ".bridge-runtime-*.tmp", "运行时端口文件", runtimePortFile{Port: port, PID: os.Getpid(), StartedAt: now.Format(time.RFC3339)})
}
func removeRuntimePortIfOwned(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取运行时端口文件失败: %w", err)
	}
	var file runtimePortFile
	if json.Unmarshal(data, &file) != nil || file.PID != os.Getpid() {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除运行时端口文件失败: %w", err)
	}
	return nil
}

type rateLimiter struct {
	window time.Duration
	limit  int
	mu     sync.Mutex
	events map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	if limit <= 0 {
		limit = DefaultRateLimitFailures
	}
	if window <= 0 {
		window = DefaultRateLimitWindow
	}
	return &rateLimiter{window: window, limit: limit, events: make(map[string][]time.Time)}
}
func (l *rateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ev := l.pruneLocked(key, now)
	if len(ev) < l.limit {
		return true, 0
	}
	return false, max(time.Second, ev[0].Add(l.window).Sub(now))
}
func (l *rateLimiter) record(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events[key] = append(l.pruneLocked(key, now), now)
}
func (l *rateLimiter) pruneLocked(key string, now time.Time) []time.Time {
	ev, cut, keep := l.events[key], now.Add(-l.window), 0
	for keep < len(ev) && !ev[keep].After(cut) {
		keep++
	}
	if keep > 0 {
		ev = append([]time.Time(nil), ev[keep:]...)
		if len(ev) == 0 {
			delete(l.events, key)
		} else {
			l.events[key] = ev
		}
	}
	return ev
}
