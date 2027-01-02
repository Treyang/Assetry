package bridge

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	DefaultPortStart          = 41627
	DefaultPortEnd            = 41646
	DefaultPort               = DefaultPortStart
	PortEnvVar                = "ASSETRY_BRIDGE_PORT"
	ProtocolVersion           = "v1"
	AppName                   = "assetry"
	DefaultMaxJSONBytes       = int64(4 << 20)
	DefaultMaxImageBytes      = int64(50 << 20)
	DefaultMaxVideoBytes      = int64(200 << 20)
	DefaultVideoFetchTimeout  = 90 * time.Second
	DefaultMultipartSlack     = int64(1 << 20)
	MaxCheckTweetIDs          = 500
	MaxSyncItems              = 200
	MaxPairings               = 8
	MaxClientNameRunes        = 64
	MaxExternalIDRunes        = 100
	DefaultPairTimeout        = 60 * time.Second
	DefaultCallTimeout        = 30 * time.Second
	DefaultStorageDeadline    = 30 * time.Second
	DefaultRateLimitWindow    = time.Minute
	DefaultRateLimitFailures  = 10
	DefaultSyncDownloadBudget = 20 * time.Second
	DefaultSyncDeadline       = 50 * time.Second
	SyncDownloadReserve       = 8 * time.Second
	syncDownloadBudgetMessage = "原图较大，桌面端下载超时，下次同步会重试"
	syncDeadlineMessage       = "桌面端处理超时，本次未写入，下次同步会重试"
)

var (
	ErrPairingLimit    = errors.New("已达到浏览器扩展配对数量上限")
	extensionIDPattern = regexp.MustCompile(`^[a-p]{32}$`)
	httpStatusTexts    = map[int]string{http.StatusBadRequest: "参数错误", http.StatusUnauthorized: "未授权", http.StatusForbidden: "请求被拒绝", http.StatusConflict: "资源状态冲突", http.StatusUnprocessableEntity: "校验失败", http.StatusLocked: "资源只读", http.StatusTooManyRequests: "请求过于频繁", http.StatusServiceUnavailable: "服务不可用"}
	unwritableStatus   = map[string]struct {
		status    int
		code, msg string
	}{
		"unmounted":    {http.StatusConflict, "library_unmounted", "尚未挂载资产库：请先在 AsseTry 桌面端选择或打开库文件夹"},
		"read_only":    {http.StatusLocked, "library_read_only", "资产库处于只读保护状态，无法写入新条目"},
		"disconnected": {http.StatusServiceUnavailable, "library_disconnected", "资产库当前离线或不可用：请检查外接磁盘或库目录状态"},
	}
)

type (
	Error struct {
		Status        int
		Code, Message string
	}
	PairingRequest struct{ ClientName, ExtensionID string }
	ClipRequest    struct {
		Destination                                                                         string
		Tags                                                                                []string
		Kind, URL, SourceURL, Title, Note, Body, FileName, ExternalID, PosterURL, MediaType string
		ImageBytes                                                                          []byte
		Ctx                                                                                 context.Context
	}
	PlatformEntry struct {
		ID          string   `json:"id"`
		Label       string   `json:"label"`
		Hosts       []string `json:"hosts"`
		BookmarkURL string   `json:"bookmark_url,omitempty"`
	}
	StatusPayload struct {
		ContentClip   bool            `json:"content_clip"`
		LibraryStatus string          `json:"library_status"`
		LibraryName   string          `json:"library_name"`
		Platforms     []PlatformEntry `json:"platforms,omitempty"`
	}
	QuotedTweet struct {
		URL          string `json:"url"`
		AuthorHandle string `json:"author_handle"`
		AuthorName   string `json:"author_name"`
		Text         string `json:"text"`
	}
	MediaItem struct {
		Type       string `json:"type"`
		PosterURL  string `json:"poster_url"`
		VideoURL   string `json:"video_url"`
		DurationMs int64  `json:"duration_ms"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
	}
	SyncImage struct {
		URL           string `json:"url"`
		FallbackURL   string `json:"fallback_url"`
		MIMEType      string `json:"mime_type"`
		Filename      string `json:"filename"`
		Size          int64  `json:"size"`
		Width         int    `json:"width"`
		Height        int    `json:"height"`
		AltText       string `json:"alt_text"`
		DataBase64    string `json:"data_base64"`
		InlineOmitted bool   `json:"inline_omitted"`
	}
	SyncItem struct {
		ExternalSource string       `json:"external_source"`
		ExternalID     string       `json:"external_id"`
		TweetID        string       `json:"tweet_id"`
		Kind           string       `json:"kind"`
		Name           string       `json:"name"`
		Text           string       `json:"text"`
		Note           string       `json:"note"`
		URL            string       `json:"url"`
		AuthorHandle   string       `json:"author_handle"`
		AuthorName     string       `json:"author_name"`
		CreatedAt      string       `json:"created_at"`
		CreatedAtMs    int64        `json:"created_at_ms"`
		QuotedTweet    *QuotedTweet `json:"quoted_tweet"`
		FolderName     string       `json:"folder_name"`
		Tags           []string     `json:"tags"`
		MediaIndex     *int         `json:"media_index"`
		MediaTotal     int          `json:"media_total"`
		MediaType      string       `json:"media_type"`
		PosterURL      string       `json:"poster_url"`
		VideoURL       string       `json:"video_url"`
		MediaItems     []MediaItem  `json:"media_items"`
		Image          *SyncImage   `json:"image"`
		ImageBytes     []byte       `json:"-"`
		PrepareError   string       `json:"-"`
	}
	SyncBatch struct {
		Source, FolderName string
		Tags               []string
		Items              []SyncItem
		Ctx                context.Context
	}
	ItemError struct {
		ExternalID string `json:"external_id"`
		Message    string `json:"message"`
	}
	SyncResult struct {
		Inserted int         `json:"inserted"`
		Updated  int         `json:"updated"`
		Skipped  int         `json:"skipped"`
		Failed   int         `json:"failed"`
		Errors   []ItemError `json:"errors"`
	}
	Backend interface {
		LibraryStatus(call *Call) (StatusPayload, error)
		Clip(call *Call, req ClipRequest) (string, error)
		ExistingTweetIDs(call *Call, tweetIDs []string) ([]string, error)
		ExistingExternalIDs(call *Call, source string, externalIDs []string) ([]string, error)
		SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error)
	}
	PairApprover interface {
		ApprovePairing(req PairingRequest, timeout time.Duration) bool
	}
	Options struct {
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
	Server struct {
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
	Pairing struct {
		ExtensionID string `json:"extension_id"`
		ClientName  string `json:"client_name"`
		TokenSHA256 string `json:"token_sha256"`
		PairedAt    string `json:"paired_at"`
	}
	pairingFile struct {
		Version  int       `json:"version"`
		Pairings []Pairing `json:"pairings"`
	}
	PairingStore struct {
		path  string
		now   func() time.Time
		mu    sync.Mutex
		pairs []Pairing
	}
	runtimePortFile struct {
		Port      int    `json:"port"`
		PID       int    `json:"pid"`
		StartedAt string `json:"started_at"`
	}
	rateLimiter struct {
		window time.Duration
		limit  int
		mu     sync.Mutex
		events map[string][]time.Time
	}
	CallPhase int
	Call      struct {
		mu                sync.Mutex
		started, canceled bool
		phase             CallPhase
	}
	outcome[T any] struct {
		value T
		err   error
	}
)

const (
	PhaseMainThread CallPhase = iota
	PhaseStorage
)

func (e *Error) Error() string { return e.Message }
func Errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}
func abort(status int, code, format string, args ...any) {
	panic(Errorf(status, code, format, args...))
}
func abortIf(bad bool, status int, code, format string, args ...any) {
	if bad {
		abort(status, code, format, args...)
	}
}
func abortErr(err error) {
	if err == nil {
		return
	}
	var bErr *Error
	if errors.As(err, &bErr) {
		panic(bErr)
	}
	msg := strings.TrimSpace(err.Error())
	if r := []rune(msg); len(r) > 240 {
		msg = string(r[:240]) + "…"
	}
	abort(http.StatusInternalServerError, "internal_error", "本地处理失败：%s", msg)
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
func PortFromEnv() (int, error) {
	if port, explicit, err := ResolvePortFromEnv(); err != nil || !explicit {
		return DefaultPort, err
	} else {
		return port, nil
	}
}
func ResolvePortFromEnv() (int, bool, error) {
	raw := strings.TrimSpace(os.Getenv(PortEnvVar))
	if raw == "" {
		return 0, false, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1024 || port > 65535 {
		return 0, false, fmt.Errorf("%s=%q 不是 1024~65535 之间的端口号", PortEnvVar, raw)
	}
	return port, true, nil
}
func defaultBridgeConfigPath(fileName string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录失败: %w", err)
	}
	return filepath.Join(dir, "assetry", fileName), nil
}
func DefaultPairingPath() (string, error)     { return defaultBridgeConfigPath("bridge-pairing.json") }
func DefaultRuntimePortPath() (string, error) { return defaultBridgeConfigPath("bridge-runtime.json") }
func writeConfigJSONAtomic(path, label string, payload any) (err error) {
	defer catchErr(&err)
	data, err := json.MarshalIndent(payload, "", "  ")
	checkf(err, "序列化%s失败", label)
	dir := filepath.Dir(path)
	checkf(os.MkdirAll(dir, 0o700), "保存%s失败", label)
	_ = os.Chmod(dir, 0o700)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	checkf(err, "保存%s失败", label)
	tmpPath := tmp.Name()
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(data)
	}
	if ce := tmp.Close(); err == nil {
		err = ce
	}
	if err == nil {
		err = os.Rename(tmpPath, path)
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("保存%s失败: %w", label, err)
	}
	return nil
}
func writeRuntimePort(path string, port int, now time.Time) error {
	if path == "" {
		return nil
	}
	return writeConfigJSONAtomic(path, "运行时端口文件", runtimePortFile{Port: port, PID: os.Getpid(), StartedAt: now.Format(time.RFC3339)})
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
func validExtensionID(id string) bool { return extensionIDPattern.MatchString(id) }
func hashToken(token string) string {
	s := sha256.Sum256([]byte(token))
	return hex.EncodeToString(s[:])
}
func LoadPairingStore(path string, now func() time.Time) (_ *PairingStore, err error) {
	defer catchErr(&err)
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("配对凭证文件路径为空")
	}
	if now == nil {
		now = time.Now
	}
	store := &PairingStore{path: path, now: now}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return store, nil
	}
	checkf(err, "读取浏览器扩展配对凭证失败")
	if len(strings.TrimSpace(string(data))) == 0 {
		return store, nil
	}
	var file pairingFile
	checkf(json.Unmarshal(data, &file), "浏览器扩展配对凭证文件内容损坏")
	for i, p := range file.Pairings {
		if !validExtensionID(p.ExtensionID) {
			return nil, fmt.Errorf("配对凭证第 %d 条的扩展 ID 不合法: %q", i+1, p.ExtensionID)
		}
		if len(p.TokenSHA256) != sha256.Size*2 {
			return nil, fmt.Errorf("配对凭证第 %d 条的令牌摘要不合法", i+1)
		}
		if _, err := hex.DecodeString(p.TokenSHA256); err != nil {
			return nil, fmt.Errorf("配对凭证第 %d 条的令牌摘要不是十六进制: %w", i+1, err)
		}
	}
	store.pairs = file.Pairings
	return store, nil
}
func (s *PairingStore) Path() string { return s.path }
func (s *PairingStore) Count() int   { s.mu.Lock(); defer s.mu.Unlock(); return len(s.pairs) }
func (s *PairingStore) Add(extensionID, clientName string) (string, error) {
	if !validExtensionID(extensionID) {
		return "", fmt.Errorf("扩展 ID 不合法: %q", extensionID)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成配对令牌失败: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	entry := Pairing{ExtensionID: extensionID, ClientName: clientName, TokenSHA256: hashToken(token), PairedAt: s.now().UTC().Format(time.RFC3339)}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(s.pairs), func(p Pairing) bool { return p.ExtensionID == extensionID })
	if len(next) >= MaxPairings {
		return "", ErrPairingLimit
	}
	prev := s.pairs
	s.pairs = append(next, entry)
	if err := s.saveLocked(); err != nil {
		s.pairs = prev
		return "", err
	}
	return token, nil
}
func (s *PairingStore) Lookup(token string) (Pairing, bool) {
	t := strings.TrimSpace(token)
	if t == "" {
		return Pairing{}, false
	}
	digest := hashToken(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	var found Pairing
	hit := false
	for _, p := range s.pairs {
		if subtle.ConstantTimeCompare([]byte(p.TokenSHA256), []byte(digest)) == 1 && !hit {
			found, hit = p, true
		}
	}
	return found, hit
}
func (s *PairingStore) HealthProof(extensionID, nonce string) (string, bool) {
	if len(nonce) < 16 || len(nonce) > 64 || strings.Trim(nonce, "0123456789abcdefABCDEF-_") != "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.pairs, func(p Pairing) bool { return p.ExtensionID == extensionID }); i >= 0 {
		sum := sha256.Sum256([]byte("assetry-health-v1:" + s.pairs[i].TokenSHA256 + ":" + extensionID + ":" + nonce))
		return hex.EncodeToString(sum[:]), true
	}
	return "", false
}
func (s *PairingStore) HasExtension(extensionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.pairs, func(p Pairing) bool { return p.ExtensionID == extensionID })
}
func (s *PairingStore) RevokeAll() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pairs) == 0 {
		return 0, nil
	}
	n, prev := len(s.pairs), s.pairs
	s.pairs = nil
	if err := s.saveLocked(); err != nil {
		s.pairs = prev
		return 0, err
	}
	return n, nil
}
func (s *PairingStore) saveLocked() error {
	pairs := s.pairs
	if pairs == nil {
		pairs = []Pairing{}
	}
	return writeConfigJSONAtomic(s.path, "配对凭证", pairingFile{Version: 1, Pairings: pairs})
}
func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{window: cmp.Or(window, DefaultRateLimitWindow), limit: cmp.Or(limit, DefaultRateLimitFailures), events: make(map[string][]time.Time)}
}
func (l *rateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ev := l.pruneLocked(key, now); len(ev) < l.limit {
		return true, 0
	} else {
		return false, max(time.Second, ev[0].Add(l.window).Sub(now))
	}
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
		ev = slices.Clone(ev[keep:])
		if len(ev) == 0 {
			delete(l.events, key)
		} else {
			l.events[key] = ev
		}
	}
	return ev
}
func New(opts Options) (*Server, error) {
	dynamicPort := opts.Port == 0
	opts.PortRangeStart, opts.PortRangeEnd = cmp.Or(opts.PortRangeStart, DefaultPortStart), cmp.Or(opts.PortRangeEnd, DefaultPortEnd)
	opts.PairTimeout, opts.CallTimeout = cmp.Or(opts.PairTimeout, DefaultPairTimeout), cmp.Or(opts.CallTimeout, DefaultCallTimeout)
	opts.MaxJSONBytes, opts.MaxImageBytes = cmp.Or(opts.MaxJSONBytes, DefaultMaxJSONBytes), cmp.Or(opts.MaxImageBytes, DefaultMaxImageBytes)
	opts.MaxMultipartBytes = cmp.Or(opts.MaxMultipartBytes, DefaultMaxVideoBytes+DefaultMultipartSlack)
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
	s := &Server{opts: opts, backend: opts.Backend, approver: opts.Approver, pairs: pairs, limiter: newRateLimiter(opts.RateLimitFailures, opts.RateLimitWindow), fetcher: fetcher, now: opts.Now, stopCh: make(chan struct{}), dynamicPort: dynamicPort}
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
	if s.stopped || s.httpServer != nil || s.starting {
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return errors.New("本地桥接服务已停止")
		}
		return errors.New("本地桥接服务已在运行")
	}
	s.starting = true
	port, dyn, rStart, rEnd := s.opts.Port, s.dynamicPort, s.opts.PortRangeStart, s.opts.PortRangeEnd
	s.mu.Unlock()
	var ln net.Listener
	var actualPort int
	var err error
	listenAny := func(errMsg string) {
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			err = fmt.Errorf("%s: %w", errMsg, err)
		} else if ta, ok := ln.Addr().(*net.TCPAddr); ok {
			actualPort = ta.Port
		}
	}
	switch {
	case dyn:
		for p := rStart; p <= rEnd; p++ {
			if l, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); e == nil {
				ln, actualPort = l, p
				break
			}
		}
		if ln == nil {
			listenAny(fmt.Sprintf("本地桥接动态端口区间 %d~%d 均被占用，且系统分配端口也失败", rStart, rEnd))
		}
	case port > 0:
		if ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			err = fmt.Errorf("本地桥接端口 %d 被占用或无法监听: %w", port, err)
		}
		actualPort = port
	default:
		listenAny("本地桥接端口分配失败")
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
func (s *Server) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		if s.stopCancel != nil {
			s.stopCancel()
		}
	})
	s.mu.Lock()
	srv := s.httpServer
	s.stopped, s.listener, s.httpServer = true, nil, nil
	s.mu.Unlock()
	if s.opts.RuntimePortPath != "" {
		_ = removeRuntimePortIfOwned(s.opts.RuntimePortPath)
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(ctx) != nil {
			_ = srv.Close()
		}
	}
}
func (s *Server) Addr() string            { return fmt.Sprintf("127.0.0.1:%d", s.Port()) }
func (s *Server) Port() int               { s.mu.Lock(); defer s.mu.Unlock(); return s.port }
func (s *Server) RevokeAll() (int, error) { return s.pairs.RevokeAll() }
func (s *Server) PairingCount() int       { return s.pairs.Count() }
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			if e, ok := rec.(*Error); ok {
				writeError(w, e.Status, e.Code, e.Message)
				return
			}
			panic(rec)
		}
	}()
	abortIf(!isLoopbackAddress(r.RemoteAddr), http.StatusForbidden, "forbidden_client", "只接受来自本机回环地址的请求")
	abortIf(r.Host != s.Addr(), http.StatusForbidden, "forbidden_host", "请求的 Host 头与本地桥接地址不符")
	origin, extID, originPresent, originValid := parseExtensionOrigin(r.Header.Get("Origin"))
	abortIf(!originValid, http.StatusForbidden, "forbidden_origin", "只接受 chrome-extension:// 扩展来源的请求")
	healthOrigin, healthExtID := origin, extID
	if r.URL.Path == "/v1/health" && !originPresent {
		healthOrigin, healthExtID, _, _ = parseExtensionOrigin(extensionSourceFromReferer(r.Referer()))
		if healthExtID == "" {
			healthExtID = strings.TrimSpace(r.URL.Query().Get("extension_id"))
			if validExtensionID(healthExtID) {
				healthOrigin = "chrome-extension://" + healthExtID
			}
		}
	}
	if r.Method == http.MethodOptions {
		s.handlePreflight(w, r.URL.Path, origin, extID, originPresent)
		return
	}
	authed := func(method string, fn func(http.ResponseWriter, *http.Request)) {
		requireMethod(w, r, method)
		s.authorize(w, r, origin, extID, originPresent)
		fn(w, r)
	}
	switch r.URL.Path {
	case "/v1/health":
		requireMethod(w, r, http.MethodGet)
		resp := map[string]string{"app": AppName, "protocol": ProtocolVersion}
		if s.pairs.HasExtension(healthExtID) {
			s.echoCORS(w, healthOrigin)
			if nonce := strings.TrimSpace(r.URL.Query().Get("nonce")); nonce != "" {
				if proof, ok := s.pairs.HealthProof(healthExtID, nonce); ok {
					resp["auth_proof"] = proof
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case "/v1/pair":
		requireMethod(w, r, http.MethodPost)
		s.handlePair(w, r, origin, extID, originPresent)
	case "/v1/status":
		authed(http.MethodGet, s.handleStatus)
	case "/v1/items/clip":
		authed(http.MethodPost, s.handleClip)
	case "/v1/x/bookmarks/check":
		authed(http.MethodPost, s.handleXBookmarksCheck)
	case "/v1/x/bookmarks/sync":
		authed(http.MethodPost, s.handleXBookmarksSync)
	default:
		abort(http.StatusNotFound, "not_found", "未知的桥接接口")
	}
}
func requireMethod(w http.ResponseWriter, r *http.Request, method string) {
	if r.Method != method {
		w.Header().Set("Allow", method)
		abort(http.StatusMethodNotAllowed, "method_not_allowed", "该接口只接受 %s 请求", method)
	}
}
func (s *Server) handlePreflight(w http.ResponseWriter, path, origin, extID string, originPresent bool) {
	abortIf(!originPresent, http.StatusForbidden, "forbidden_origin", "预检请求缺少 Origin")
	abortIf(path != "/v1/pair" && !s.pairs.HasExtension(extID), http.StatusForbidden, "forbidden_origin", "该扩展尚未与 AsseTry 配对")
	s.echoCORS(w, origin)
	h := w.Header()
	h.Set("Access-Control-Allow-Methods", "GET, POST")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Allow-Private-Network", "true")
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) authorize(w http.ResponseWriter, r *http.Request, origin, extID string, originPresent bool) Pairing {
	key, now := rateKey(origin, originPresent), s.now()
	reject := func(msg string) {
		s.requireAttempt(w, key, now)
		s.limiter.record(key, now)
		abort(http.StatusUnauthorized, "unauthorized", "%s", msg)
	}
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		reject("缺少配对令牌：请先在浏览器扩展里连接 AsseTry 桌面端")
	}
	pairing, ok := s.pairs.Lookup(token)
	if !ok {
		reject("配对令牌已失效或被撤销：请在浏览器扩展里重新连接 assetry")
	}
	abortIf(originPresent && extID != pairing.ExtensionID, http.StatusForbidden, "forbidden_origin", "请求来源与已配对的浏览器扩展不一致")
	abortIf(!originPresent && r.Method != http.MethodGet, http.StatusForbidden, "forbidden_origin", "写请求必须来自已配对的浏览器扩展（缺少 Origin）")
	if originPresent {
		s.echoCORS(w, origin)
	}
	return pairing
}
func (s *Server) requireAttempt(w http.ResponseWriter, key string, now time.Time) {
	if ok, retry := s.limiter.allow(key, now); !ok {
		sec := max(1, int((retry+time.Second-1)/time.Second))
		w.Header().Set("Retry-After", strconv.Itoa(sec))
		abort(http.StatusTooManyRequests, "rate_limited", "本地请求失败次数过多，请 %d 秒后再试", sec)
	}
}
func (s *Server) echoCORS(w http.ResponseWriter, origin string) {
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
}
func (s *Server) decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) {
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxJSONBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		abortIf(errors.As(err, &maxErr), http.StatusRequestEntityTooLarge, "payload_too_large", "请求体超过 %d 字节上限", s.opts.MaxJSONBytes)
		abort(http.StatusBadRequest, "invalid_body", "请求体不是合法的 JSON")
	}
}
func callBackend[T any](s *Server, fn func(call *Call) (T, error)) (T, error) {
	return callBackendContext[T](s, nil, s.opts.CallTimeout, fn)
}
func callBackendContext[T any](s *Server, ctx context.Context, timeout time.Duration, fn func(call *Call) (T, error)) (T, error) {
	ctx = cmp.Or(ctx, context.Background())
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
		message = cmp.Or(httpStatusTexts[status], "内部错误")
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
func extensionSourceFromReferer(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "chrome-extension" || u.Host == "" {
		return ""
	}
	return "chrome-extension://" + u.Host
}
func rateKey(origin string, present bool) string {
	if !present {
		return ""
	}
	return origin
}
func bearerToken(header string) string {
	if t := strings.TrimSpace(header); len(t) > 7 && strings.EqualFold(t[:7], "bearer ") {
		return strings.TrimSpace(t[7:])
	}
	return ""
}
func stripControlChars(raw string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
}
func sanitizeClientName(raw string) string {
	name := strings.TrimSpace(stripControlChars(raw))
	if r := []rune(name); len(r) > MaxClientNameRunes {
		name = string(r[:MaxClientNameRunes])
	}
	return cmp.Or(name, "浏览器扩展")
}
func (s *Server) handlePair(w http.ResponseWriter, r *http.Request, origin, extensionID string, originPresent bool) {
	abortIf(!originPresent, http.StatusForbidden, "forbidden_origin", "配对请求必须来自浏览器扩展页面（缺少 Origin）")
	var body struct {
		ClientName  string `json:"client_name"`
		ExtensionID string `json:"extension_id"`
	}
	s.decodeJSONBody(w, r, &body)
	abortIf(!validExtensionID(body.ExtensionID), http.StatusBadRequest, "invalid_extension_id", "extension_id 必须是 32 位 a–p 小写字母")
	abortIf(extensionID != body.ExtensionID, http.StatusForbidden, "forbidden_origin", "请求来源与 extension_id 不一致")
	abortIf(!s.pairs.HasExtension(body.ExtensionID) && s.pairs.Count() >= MaxPairings, http.StatusForbidden, "pairing_limit", "已配对的浏览器扩展达到上限，请先在 AsseTry 菜单里断开扩展连接")
	now, key := s.now(), rateKey(origin, originPresent)
	s.requireAttempt(w, key, now)
	s.limiter.record(key, now)
	clientName := sanitizeClientName(body.ClientName)
	abortIf(!s.pendingPair.CompareAndSwap(0, 1), http.StatusTooManyRequests, "pair_pending", "已有配对请求正在等待确认，请先在 AsseTry 主窗口处理")
	defer s.pendingPair.Store(0)
	approved := make(chan bool, 1)
	go func() {
		approved <- s.approver.ApprovePairing(PairingRequest{ClientName: clientName, ExtensionID: body.ExtensionID}, s.opts.PairTimeout)
	}()
	timer := time.NewTimer(s.opts.PairTimeout + 5*time.Second)
	defer timer.Stop()
	select {
	case ok := <-approved:
		abortIf(!ok, http.StatusForbidden, "pair_rejected", "配对已被拒绝，或未在规定时间内完成确认")
	case <-timer.C:
		abort(http.StatusForbidden, "pair_timeout", "配对等待超时（未在 60 秒内完成确认）")
	case <-s.stopCh:
		abort(http.StatusForbidden, "pair_rejected", "本地桥接服务正在退出，配对已取消")
	}
	token, err := s.pairs.Add(body.ExtensionID, clientName)
	if err != nil {
		abortIf(errors.Is(err, ErrPairingLimit), http.StatusForbidden, "pairing_limit", "已配对的浏览器扩展达到上限，请先在 AsseTry 菜单里断开扩展连接")
		abort(http.StatusInternalServerError, "internal_error", "保存配对凭证失败：%s", err.Error())
	}
	s.echoCORS(w, origin)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	payload, err := callBackend(s, func(call *Call) (StatusPayload, error) { return s.backend.LibraryStatus(call) })
	abortErr(err)
	payload.ContentClip = true
	payload.LibraryStatus = normalizeLibraryStatus(payload.LibraryStatus)
	t := strings.TrimSpace(payload.LibraryName)
	if idx := strings.LastIndexAny(t, `/\`); idx >= 0 {
		t = t[idx+1:]
	}
	payload.LibraryName = strings.TrimSpace(stripControlChars(t))
	writeJSON(w, http.StatusOK, payload)
}
func normalizeLibraryStatus(raw string) string {
	switch s := strings.ToLower(strings.TrimSpace(raw)); s {
	case "unmounted", "read_only", "disconnected":
		return s
	default:
		return "ready"
	}
}
func (s *Server) handleClip(w http.ResponseWriter, r *http.Request) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && strings.HasPrefix(mt, "multipart/") {
		s.handleClipMultipart(w, r)
		return
	}
	s.handleClipJSON(w, r)
}
func (s *Server) submitClip(w http.ResponseWriter, ctx context.Context, req ClipRequest) {
	itemID, err := callBackendContext(s, ctx, s.opts.CallTimeout, func(call *Call) (string, error) { return s.backend.Clip(call, req) })
	abortErr(err)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item_id": itemID})
}
func (s *Server) handleClipJSON(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Destination string   `json:"destination"`
		Tags        []string `json:"tags"`
		Kind        string   `json:"kind"`
		URL         string   `json:"url"`
		SourceURL   string   `json:"source_url"`
		Title       string   `json:"title"`
		Note        string   `json:"note"`
		Body        string   `json:"body"`
		ExternalID  string   `json:"external_id"`
		PosterURL   string   `json:"poster_url"`
		MediaType   string   `json:"media_type"`
	}
	s.decodeJSONBody(w, r, &body)
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	destination := strings.TrimSpace(body.Destination)
	posterURL := strings.TrimSpace(body.PosterURL)
	mediaType := strings.ToLower(strings.TrimSpace(body.MediaType))
	switch kind {
	case "image":
		s.handleClipJSONMedia(w, r, ClipRequest{Kind: kind, URL: body.URL, SourceURL: body.SourceURL, Title: body.Title, Note: body.Note, ExternalID: body.ExternalID, Destination: destination, Tags: body.Tags})
		return
	case "video":
		if strings.EqualFold(destination, "collection") {
			pageURL := cmp.Or(strings.TrimSpace(body.SourceURL), strings.TrimSpace(body.URL))
			requireHTTPURLAbort("source_url", pageURL, true)
			requireHTTPURLAbort("poster_url", posterURL, false)
			s.submitClip(w, r.Context(), ClipRequest{Destination: "collection", Tags: body.Tags, Kind: "link", URL: pageURL, SourceURL: pageURL, Title: body.Title, Note: body.Note, ExternalID: strings.TrimSpace(body.ExternalID), PosterURL: posterURL, MediaType: cmp.Or(mediaType, "video"), Ctx: r.Context()})
			return
		}
		s.handleClipJSONMedia(w, r, ClipRequest{Kind: kind, URL: body.URL, SourceURL: body.SourceURL, Title: body.Title, Note: body.Note, ExternalID: body.ExternalID, Destination: destination, Tags: body.Tags})
		return
	case "link":
		requireHTTPURLAbort("url", body.URL, true)
		requireHTTPURLAbort("poster_url", posterURL, false)
	case "note":
		abortIf(strings.TrimSpace(body.Body) == "", http.StatusBadRequest, "invalid_parameter", "笔记片段缺少正文")
	default:
		abort(http.StatusBadRequest, "invalid_parameter", "不支持的收容类型: %q（只支持 link / note / image / video）", body.Kind)
	}
	requireHTTPURLAbort("source_url", body.SourceURL, false)
	s.submitClip(w, r.Context(), ClipRequest{Destination: destination, Tags: body.Tags, Kind: kind, URL: strings.TrimSpace(body.URL), SourceURL: strings.TrimSpace(body.SourceURL), Title: body.Title, Note: body.Note, Body: body.Body, ExternalID: strings.TrimSpace(body.ExternalID), PosterURL: posterURL, MediaType: mediaType, Ctx: r.Context()})
}
func (s *Server) handleClipJSONMedia(w http.ResponseWriter, r *http.Request, req ClipRequest) {
	kind, rawURL, sourceURL, title := req.Kind, strings.TrimSpace(req.URL), strings.TrimSpace(req.SourceURL), req.Title
	if strings.TrimSpace(rawURL) == "" {
		abortErr(imageURLRejected("媒体条目缺少媒体地址"))
	}
	requireHTTPURLAbort("source_url", sourceURL, false)
	status, err := callBackend(s, func(call *Call) (StatusPayload, error) { return s.backend.LibraryStatus(call) })
	abortErr(err)
	if info, bad := unwritableStatus[normalizeLibraryStatus(status.LibraryStatus)]; bad {
		abort(info.status, info.code, "%s", info.msg)
	}
	timeout := DefaultStorageDeadline
	if kind == "video" {
		timeout = DefaultVideoFetchTimeout
	}
	dlCtx, cancelDL := context.WithTimeout(r.Context(), timeout)
	var image *FetchedImage
	if kind == "video" {
		image, err = s.fetcher.FetchVideo(dlCtx, rawURL, title, sourceURL)
	} else {
		image, err = s.fetcher.Fetch(dlCtx, rawURL, title, sourceURL)
	}
	cancelDL()
	abortErr(err)
	reqCtx, cancelReq := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	defer cancelReq()
	req.URL, req.SourceURL, req.FileName, req.ImageBytes, req.Ctx = rawURL, sourceURL, image.FileName, image.Bytes, reqCtx
	s.submitClip(w, reqCtx, req)
}
func (s *Server) handleClipMultipart(w http.ResponseWriter, r *http.Request) {
	storageCtx, cancel := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxMultipartBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var maxErr *http.MaxBytesError
		abortIf(errors.As(err, &maxErr), http.StatusRequestEntityTooLarge, "payload_too_large", "请求体超过 %d 字节上限", s.opts.MaxMultipartBytes)
		abort(http.StatusBadRequest, "invalid_body", "请求体不是合法的 multipart/form-data")
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	kind := strings.ToLower(strings.TrimSpace(r.FormValue("kind")))
	abortIf(kind != "image" && kind != "video", http.StatusBadRequest, "invalid_parameter", "multipart 收容只接受 kind=image / video")
	abortIf(kind == "video" && strings.EqualFold(strings.TrimSpace(r.FormValue("destination")), "collection"), http.StatusBadRequest, "invalid_parameter", "收藏夹不下载或接收视频文件，请改用封面与网页原链接收藏")
	maxMediaBytes := s.opts.MaxImageBytes
	if kind == "video" {
		maxMediaBytes = DefaultMaxVideoBytes
	}
	file, header, err := r.FormFile("file")
	abortIf(err != nil, http.StatusUnprocessableEntity, "image_bytes_required", "图片条目缺少 file 字段里的图片字节")
	defer file.Close()
	abortIf(header != nil && header.Size > maxMediaBytes, http.StatusRequestEntityTooLarge, "payload_too_large", "媒体超过 %d 字节上限", maxMediaBytes)
	data, err := io.ReadAll(io.LimitReader(file, maxMediaBytes+1))
	abortIf(err != nil, http.StatusBadRequest, "invalid_body", "读取上传媒体失败")
	abortIf(int64(len(data)) > maxMediaBytes, http.StatusRequestEntityTooLarge, "payload_too_large", "媒体超过 %d 字节上限", maxMediaBytes)
	abortIf(len(data) == 0, http.StatusUnprocessableEntity, "image_bytes_required", "上传的图片内容为空")
	fileName := r.FormValue("name")
	if header != nil && strings.TrimSpace(header.Filename) != "" {
		fileName = header.Filename
	}
	requireHTTPURLAbort("url", r.FormValue("url"), false)
	requireHTTPURLAbort("source_url", r.FormValue("source_url"), false)
	s.submitClip(w, storageCtx, ClipRequest{Destination: r.FormValue("destination"), Tags: r.MultipartForm.Value["tags"], Kind: kind, URL: strings.TrimSpace(r.FormValue("url")), SourceURL: strings.TrimSpace(r.FormValue("source_url")), Title: r.FormValue("title"), Note: r.FormValue("note"), FileName: fileName, ImageBytes: data, ExternalID: strings.TrimSpace(r.FormValue("external_id")), Ctx: storageCtx})
}
func (s *Server) handleXBookmarksCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TweetIDs []string `json:"tweet_ids"`
	}
	s.decodeJSONBody(w, r, &body)
	abortIf(len(body.TweetIDs) > MaxCheckTweetIDs, http.StatusBadRequest, "too_many_tweet_ids", "单次最多查询 %d 个推文 ID", MaxCheckTweetIDs)
	ids := make([]string, 0, len(body.TweetIDs))
	for _, raw := range body.TweetIDs {
		id := strings.TrimSpace(raw)
		abortIf(id == "" || len(id) > 32 || strings.Trim(id, "0123456789") != "", http.StatusBadRequest, "invalid_tweet_id", "推文 ID 必须是纯数字字符串: %q", raw)
		ids = append(ids, id)
	}
	existing, err := callBackend(s, func(call *Call) ([]string, error) { return s.backend.ExistingTweetIDs(call, ids) })
	abortErr(err)
	if existing == nil {
		existing = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"existing_ids": existing})
}
func (s *Server) handleXBookmarksSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source     string     `json:"source"`
		FolderName string     `json:"folder_name"`
		Tags       []string   `json:"tags"`
		Items      []SyncItem `json:"items"`
	}
	s.decodeJSONBody(w, r, &body)
	abortIf(strings.TrimSpace(body.Source) != "x_bookmark", http.StatusBadRequest, "invalid_source", "source 只能是 x_bookmark")
	abortIf(len(body.Items) > MaxSyncItems, http.StatusRequestEntityTooLarge, "too_many_items", "单批最多同步 %d 条", MaxSyncItems)
	for i := range body.Items {
		body.Items[i].PrepareError = prepareSyncItem(&body.Items[i], s.opts.MaxImageBytes)
	}
	deadline := s.now().Add(s.opts.SyncDeadline)
	deadlineCtx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	abortErr(s.fillSyncImages(deadlineCtx, deadline, body.Items))
	wait := min(time.Until(deadline), s.opts.CallTimeout)
	if !s.now().Before(deadline) || wait <= 0 {
		res := SyncResult{Errors: make([]ItemError, 0, len(body.Items)), Failed: len(body.Items)}
		for _, it := range body.Items {
			res.Errors = append(res.Errors, ItemError{ExternalID: it.ExternalID, Message: cmp.Or(it.PrepareError, syncDeadlineMessage)})
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	result, err := callBackendContext(s, deadlineCtx, wait, func(call *Call) (SyncResult, error) {
		return s.backend.SyncBookmarks(call, SyncBatch{Source: "x_bookmark", FolderName: body.FolderName, Tags: body.Tags, Items: body.Items, Ctx: deadlineCtx})
	})
	abortErr(err)
	if result.Errors == nil {
		result.Errors = []ItemError{}
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) fillSyncImages(ctx context.Context, deadline time.Time, items []SyncItem) error {
	type target struct {
		index int
		urls  []string
	}
	var todo []target
	var ids []string
	for i := range items {
		it := &items[i]
		if it.PrepareError != "" || !strings.EqualFold(strings.TrimSpace(it.Kind), "image") || (it.Image != nil && it.Image.DataBase64 != "") || len(it.ImageBytes) > 0 {
			continue
		}
		if cands := twimgImageCandidates(it.Image); len(cands) > 0 {
			todo, ids = append(todo, target{i, cands}), append(ids, it.ExternalID)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	markTimeout := func(it *SyncItem) { it.ImageBytes, it.PrepareError = nil, syncDownloadBudgetMessage }
	markAllTimeout := func() {
		for _, one := range todo {
			markTimeout(&items[one.index])
		}
	}
	if time.Until(deadline) <= 0 {
		markAllTimeout()
		return nil
	}
	existing, err := callBackendContext(s, ctx, time.Until(deadline), func(call *Call) ([]string, error) {
		return s.backend.ExistingExternalIDs(call, "x_bookmark", ids)
	})
	if err != nil {
		var bridgeErr *Error
		if errors.As(err, &bridgeErr) && bridgeErr.Code == "main_thread_timeout" {
			markAllTimeout()
			return nil
		}
		return err
	}
	if len(existing) > 0 {
		skip := make(map[string]bool, len(existing))
		for _, id := range existing {
			skip[id] = true
		}
		todo = slices.DeleteFunc(todo, func(one target) bool { return skip[items[one.index].ExternalID] })
	}
	if len(todo) == 0 {
		return nil
	}
	dlDeadline := deadline.Add(-min(SyncDownloadReserve, s.opts.SyncDeadline/5))
	if budget := s.now().Add(s.opts.SyncDownloadBudget); budget.Before(dlDeadline) {
		dlDeadline = budget
	}
	budgetCtx, cancel := context.WithDeadline(ctx, dlDeadline)
	defer cancel()
	slots := make(chan struct{}, imageFetchConcurrency)
	var wg sync.WaitGroup
	for _, one := range todo {
		wg.Add(1)
		go func(one target) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-budgetCtx.Done():
				markTimeout(&items[one.index])
				return
			}
			img, err := s.fetcher.FetchFirst(budgetCtx, one.urls, items[one.index].Name, items[one.index].URL)
			if err != nil {
				if budgetCtx.Err() != nil {
					markTimeout(&items[one.index])
				} else {
					items[one.index].PrepareError = err.Error()
				}
				return
			}
			items[one.index].ImageBytes = img.Bytes
			if items[one.index].Image == nil {
				items[one.index].Image = &SyncImage{URL: one.urls[0]}
			}
			items[one.index].Image.Filename = img.FileName
		}(one)
	}
	wg.Wait()
	for _, one := range todo {
		if it := &items[one.index]; len(it.ImageBytes) == 0 && it.PrepareError == "" {
			markTimeout(it)
		}
	}
	return nil
}
func prepareSyncItem(item *SyncItem, maxImageBytes int64) string {
	id := strings.TrimSpace(item.ExternalID)
	switch {
	case id == "":
		return "条目缺少 external_id，已跳过"
	case len([]rune(id)) > MaxExternalIDRunes:
		return fmt.Sprintf("external_id 超过 %d 字上限，已跳过", MaxExternalIDRunes)
	case strings.IndexFunc(id, func(r rune) bool { return r < 0x20 || r == 0x7f || unicode.IsSpace(r) }) >= 0:
		return "external_id 含空白或控制字符，已跳过"
	}
	item.ExternalID = id
	if !slices.Contains([]string{"image", "link", "note"}, strings.ToLower(strings.TrimSpace(item.Kind))) {
		return fmt.Sprintf("不支持的条目类型: %q，已跳过", item.Kind)
	}
	if item.Image == nil || item.Image.DataBase64 == "" {
		return ""
	}
	t := strings.TrimSpace(item.Image.DataBase64)
	var data []byte
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(t); err == nil {
			data = b
			break
		}
	}
	if data == nil {
		return "图片字节不是合法的 base64，已跳过该条"
	}
	if int64(len(data)) > maxImageBytes {
		return fmt.Sprintf("图片超过 %d 字节上限，已跳过该条", maxImageBytes)
	}
	item.ImageBytes, item.Image.DataBase64 = data, ""
	return ""
}
func requireHTTPURLAbort(field, raw string, required bool) {
	t := strings.TrimSpace(raw)
	if t == "" {
		abortIf(required, http.StatusBadRequest, "invalid_parameter", "缺少 %s", field)
		return
	}
	u, err := url.Parse(t)
	abortIf(err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "", http.StatusBadRequest, "invalid_parameter", "%s 必须是以 http:// 或 https:// 开头的网页地址（不接受本地路径或其他协议）", field)
}

type tryErr struct{ err error }

func catchErr(errp *error) {
	if r := recover(); r != nil {
		if te, ok := r.(tryErr); ok {
			*errp = te.err
			return
		}
		panic(r)
	}
}
func check(err error) {
	if err != nil {
		panic(tryErr{err})
	}
}
func checkf(err error, format string, args ...any) {
	if err != nil {
		panic(tryErr{fmt.Errorf(format+": %w", append(args, err)...)})
	}
}
func must[T any](v T, err error) T { check(err); return v }
