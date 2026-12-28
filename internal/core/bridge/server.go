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
		"unmounted":    {http.StatusConflict, "library_unmounted", "尚未挂载资产库：请先在 assetry 桌面端选择或打开库文件夹"},
		"read_only":    {http.StatusLocked, "library_read_only", "资产库处于只读保护状态，无法写入新条目"},
		"disconnected": {http.StatusServiceUnavailable, "library_disconnected", "资产库当前离线或不可用：请检查外接磁盘或库目录状态"},
	}
)

type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Message }
func Errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

type PairingRequest struct{ ClientName, ExtensionID string }
type ClipRequest struct {
	Kind, URL, SourceURL, Title, Note, Body, FileName string
	ImageBytes                                        []byte
	Ctx                                               context.Context
}
type PlatformEntry struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Hosts       []string `json:"hosts"`
	BookmarkURL string   `json:"bookmark_url,omitempty"`
}
type StatusPayload struct {
	LibraryStatus string          `json:"library_status"`
	LibraryName   string          `json:"library_name"`
	Platforms     []PlatformEntry `json:"platforms,omitempty"`
}
type QuotedTweet struct {
	URL          string `json:"url"`
	AuthorHandle string `json:"author_handle"`
	AuthorName   string `json:"author_name"`
	Text         string `json:"text"`
}
type MediaItem struct {
	Type       string `json:"type"`
	PosterURL  string `json:"poster_url"`
	VideoURL   string `json:"video_url"`
	DurationMs int64  `json:"duration_ms"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}
type SyncImage struct {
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
type SyncItem struct {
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
type SyncBatch struct {
	Source, FolderName string
	Tags               []string
	Items              []SyncItem
	Ctx                context.Context
}
type ItemError struct {
	ExternalID string `json:"external_id"`
	Message    string `json:"message"`
}
type SyncResult struct {
	Inserted int         `json:"inserted"`
	Updated  int         `json:"updated"`
	Skipped  int         `json:"skipped"`
	Failed   int         `json:"failed"`
	Errors   []ItemError `json:"errors"`
}
type Backend interface {
	LibraryStatus(call *Call) (StatusPayload, error)
	Clip(call *Call, req ClipRequest) (string, error)
	ExistingTweetIDs(call *Call, tweetIDs []string) ([]string, error)
	ExistingExternalIDs(call *Call, source string, externalIDs []string) ([]string, error)
	SyncBookmarks(call *Call, batch SyncBatch) (SyncResult, error)
}
type PairApprover interface {
	ApprovePairing(req PairingRequest, timeout time.Duration) bool
}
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
type Pairing struct {
	ExtensionID string `json:"extension_id"`
	ClientName  string `json:"client_name"`
	TokenSHA256 string `json:"token_sha256"`
	PairedAt    string `json:"paired_at"`
}
type pairingFile struct {
	Version  int       `json:"version"`
	Pairings []Pairing `json:"pairings"`
}
type PairingStore struct {
	path  string
	now   func() time.Time
	mu    sync.Mutex
	pairs []Pairing
}
type runtimePortFile struct {
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
}
type rateLimiter struct {
	window time.Duration
	limit  int
	mu     sync.Mutex
	events map[string][]time.Time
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
type outcome[T any] struct {
	value T
	err   error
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
	port, explicit, err := ResolvePortFromEnv()
	if err != nil || !explicit {
		return DefaultPort, err
	}
	return port, nil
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
func writeConfigJSONAtomic(path, label string, payload any) error {
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化%s失败: %w", label, err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("保存%s失败: %w", label, err)
	}
	_ = os.Chmod(dir, 0o700)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("保存%s失败: %w", label, err)
	}
	tmpPath := tmp.Name()
	cleanup := func(e error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("保存%s失败: %w", label, e)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("保存%s失败: %w", label, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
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
func LoadPairingStore(path string, now func() time.Time) (*PairingStore, error) {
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
	if err != nil {
		return nil, fmt.Errorf("读取浏览器扩展配对凭证失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return store, nil
	}
	var file pairingFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("浏览器扩展配对凭证文件内容损坏: %w", err)
	}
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
	next := make([]Pairing, 0, len(s.pairs)+1)
	for _, p := range s.pairs {
		if p.ExtensionID != extensionID {
			next = append(next, p)
		}
	}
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
	for _, p := range s.pairs {
		if p.ExtensionID == extensionID {
			sum := sha256.Sum256([]byte("assetry-health-v1:" + p.TokenSHA256 + ":" + extensionID + ":" + nonce))
			return hex.EncodeToString(sum[:]), true
		}
	}
	return "", false
}
func (s *PairingStore) HasExtension(extensionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.pairs {
		if p.ExtensionID == extensionID {
			return true
		}
	}
	return false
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
		for p := rStart; p <= rEnd; p++ {
			if l, e := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); e == nil {
				ln, actualPort = l, p
				break
			}
		}
		if ln == nil {
			if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				err = fmt.Errorf("本地桥接动态端口区间 %d~%d 均被占用，且系统分配端口也失败: %w", rStart, rEnd, err)
			} else if ta, ok := ln.Addr().(*net.TCPAddr); ok {
				actualPort = ta.Port
			}
		}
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
func (s *Server) Addr() string            { return fmt.Sprintf("127.0.0.1:%d", s.Port()) }
func (s *Server) Port() int               { s.mu.Lock(); defer s.mu.Unlock(); return s.port }
func (s *Server) RevokeAll() (int, error) { return s.pairs.RevokeAll() }
func (s *Server) PairingCount() int       { return s.pairs.Count() }
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAddress(r.RemoteAddr) {
		writeError(w, http.StatusForbidden, "forbidden_client", "只接受来自本机回环地址的请求")
		return
	}
	if r.Host != s.Addr() {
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
	if !originPresent {
		writeError(w, http.StatusForbidden, "forbidden_origin", "配对请求必须来自浏览器扩展页面（缺少 Origin）")
		return
	}
	var body struct {
		ClientName  string `json:"client_name"`
		ExtensionID string `json:"extension_id"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	if !validExtensionID(body.ExtensionID) {
		writeError(w, http.StatusBadRequest, "invalid_extension_id", "extension_id 必须是 32 位 a–p 小写字母")
		return
	}
	if extensionID != body.ExtensionID {
		writeError(w, http.StatusForbidden, "forbidden_origin", "请求来源与 extension_id 不一致")
		return
	}
	if !s.pairs.HasExtension(body.ExtensionID) && s.pairs.Count() >= MaxPairings {
		writeError(w, http.StatusForbidden, "pairing_limit", "已配对的浏览器扩展达到上限，请先在 assetry 菜单里断开扩展连接")
		return
	}
	now, key := s.now(), rateKey(origin, originPresent)
	if !s.allowAttempt(w, key, now) {
		return
	}
	s.limiter.record(key, now)
	clientName := sanitizeClientName(body.ClientName)
	if !s.pendingPair.CompareAndSwap(0, 1) {
		writeError(w, http.StatusTooManyRequests, "pair_pending", "已有配对请求正在等待确认，请先在 assetry 主窗口处理")
		return
	}
	defer s.pendingPair.Store(0)
	approved := make(chan bool, 1)
	go func() {
		approved <- s.approver.ApprovePairing(PairingRequest{ClientName: clientName, ExtensionID: body.ExtensionID}, s.opts.PairTimeout)
	}()
	timer := time.NewTimer(s.opts.PairTimeout + 5*time.Second)
	defer timer.Stop()
	select {
	case ok := <-approved:
		if !ok {
			writeError(w, http.StatusForbidden, "pair_rejected", "配对已被拒绝，或未在规定时间内完成确认")
			return
		}
	case <-timer.C:
		writeError(w, http.StatusForbidden, "pair_timeout", "配对等待超时（未在 60 秒内完成确认）")
		return
	case <-s.stopCh:
		writeError(w, http.StatusForbidden, "pair_rejected", "本地桥接服务正在退出，配对已取消")
		return
	}
	token, err := s.pairs.Add(body.ExtensionID, clientName)
	if err != nil {
		if errors.Is(err, ErrPairingLimit) {
			writeError(w, http.StatusForbidden, "pairing_limit", "已配对的浏览器扩展达到上限，请先在 assetry 菜单里断开扩展连接")
		} else {
			writeError(w, http.StatusInternalServerError, "internal_error", "保存配对凭证失败："+err.Error())
		}
		return
	}
	s.echoCORS(w, origin)
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	payload, err := callBackend(s, func(call *Call) (StatusPayload, error) { return s.backend.LibraryStatus(call) })
	if err != nil {
		writeBackendError(w, err)
		return
	}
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
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "item_id": itemID})
}
func (s *Server) handleClipJSON(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind      string `json:"kind"`
		URL       string `json:"url"`
		SourceURL string `json:"source_url"`
		Title     string `json:"title"`
		Note      string `json:"note"`
		Body      string `json:"body"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(body.Kind))
	switch kind {
	case "image":
		s.handleClipJSONImage(w, r, body.URL, body.SourceURL, body.Title, body.Note)
		return
	case "link":
		if err := requireHTTPURL("url", body.URL, true); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
			return
		}
	case "note":
		if strings.TrimSpace(body.Body) == "" {
			writeError(w, http.StatusBadRequest, "invalid_parameter", "笔记片段缺少正文")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid_parameter", fmt.Sprintf("不支持的收容类型: %q（只支持 link / note / image）", body.Kind))
		return
	}
	if err := requireHTTPURL("source_url", body.SourceURL, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	s.submitClip(w, r.Context(), ClipRequest{Kind: kind, URL: strings.TrimSpace(body.URL), SourceURL: strings.TrimSpace(body.SourceURL), Title: body.Title, Note: body.Note, Body: body.Body, Ctx: r.Context()})
}
func (s *Server) handleClipJSONImage(w http.ResponseWriter, r *http.Request, rawURL, sourceURL, title, note string) {
	if strings.TrimSpace(rawURL) == "" {
		writeBackendError(w, imageURLRejected("图片条目缺少图片地址"))
		return
	}
	if err := requireHTTPURL("source_url", sourceURL, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
		return
	}
	if !s.ensureLibraryWritable(w) {
		return
	}
	dlCtx, cancelDL := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	image, err := s.fetcher.Fetch(dlCtx, rawURL, title, sourceURL)
	cancelDL()
	if err != nil {
		writeBackendError(w, err)
		return
	}
	reqCtx, cancelReq := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	defer cancelReq()
	s.submitClip(w, reqCtx, ClipRequest{Kind: "image", URL: strings.TrimSpace(rawURL), SourceURL: strings.TrimSpace(sourceURL), Title: title, Note: note, FileName: image.FileName, ImageBytes: image.Bytes, Ctx: reqCtx})
}
func (s *Server) ensureLibraryWritable(w http.ResponseWriter) bool {
	status, err := callBackend(s, func(call *Call) (StatusPayload, error) { return s.backend.LibraryStatus(call) })
	if err != nil {
		writeBackendError(w, err)
		return false
	}
	if info, bad := unwritableStatus[normalizeLibraryStatus(status.LibraryStatus)]; bad {
		writeError(w, info.status, info.code, info.msg)
		return false
	}
	return true
}
func (s *Server) handleClipMultipart(w http.ResponseWriter, r *http.Request) {
	storageCtx, cancel := context.WithTimeout(r.Context(), DefaultStorageDeadline)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxMultipartBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("请求体超过 %d 字节上限", s.opts.MaxMultipartBytes))
		} else {
			writeError(w, http.StatusBadRequest, "invalid_body", "请求体不是合法的 multipart/form-data")
		}
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	if strings.ToLower(strings.TrimSpace(r.FormValue("kind"))) != "image" {
		writeError(w, http.StatusBadRequest, "invalid_parameter", "multipart 收容只接受 kind=image")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "image_bytes_required", "图片条目缺少 file 字段里的图片字节")
		return
	}
	defer file.Close()
	if header != nil && header.Size > s.opts.MaxImageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("图片超过 %d 字节上限", s.opts.MaxImageBytes))
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, s.opts.MaxImageBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "读取上传图片失败")
		return
	}
	if int64(len(data)) > s.opts.MaxImageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("图片超过 %d 字节上限", s.opts.MaxImageBytes))
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "image_bytes_required", "上传的图片内容为空")
		return
	}
	fileName := r.FormValue("name")
	if header != nil && strings.TrimSpace(header.Filename) != "" {
		fileName = header.Filename
	}
	for _, field := range []string{"url", "source_url"} {
		if err := requireHTTPURL(field, r.FormValue(field), false); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_parameter", err.Error())
			return
		}
	}
	s.submitClip(w, storageCtx, ClipRequest{Kind: "image", URL: strings.TrimSpace(r.FormValue("url")), SourceURL: strings.TrimSpace(r.FormValue("source_url")), Title: r.FormValue("title"), Note: r.FormValue("note"), FileName: fileName, ImageBytes: data, Ctx: storageCtx})
}
func (s *Server) handleXBookmarksCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TweetIDs []string `json:"tweet_ids"`
	}
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	if len(body.TweetIDs) > MaxCheckTweetIDs {
		writeError(w, http.StatusBadRequest, "too_many_tweet_ids", fmt.Sprintf("单次最多查询 %d 个推文 ID", MaxCheckTweetIDs))
		return
	}
	ids := make([]string, 0, len(body.TweetIDs))
	for _, raw := range body.TweetIDs {
		id := strings.TrimSpace(raw)
		if id == "" || len(id) > 32 || strings.Trim(id, "0123456789") != "" {
			writeError(w, http.StatusBadRequest, "invalid_tweet_id", fmt.Sprintf("推文 ID 必须是纯数字字符串: %q", raw))
			return
		}
		ids = append(ids, id)
	}
	existing, err := callBackend(s, func(call *Call) ([]string, error) { return s.backend.ExistingTweetIDs(call, ids) })
	if err != nil {
		writeBackendError(w, err)
		return
	}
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
	if !s.decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Source) != "x_bookmark" {
		writeError(w, http.StatusBadRequest, "invalid_source", "source 只能是 x_bookmark")
		return
	}
	if len(body.Items) > MaxSyncItems {
		writeError(w, http.StatusRequestEntityTooLarge, "too_many_items", fmt.Sprintf("单批最多同步 %d 条", MaxSyncItems))
		return
	}
	for i := range body.Items {
		body.Items[i].PrepareError = prepareSyncItem(&body.Items[i], s.opts.MaxImageBytes)
	}
	deadline := s.now().Add(s.opts.SyncDeadline)
	deadlineCtx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	if err := s.fillSyncImages(deadlineCtx, deadline, body.Items); err != nil {
		writeBackendError(w, err)
		return
	}
	wait := min(time.Until(deadline), s.opts.CallTimeout)
	if !s.now().Before(deadline) || wait <= 0 {
		res := SyncResult{Errors: []ItemError{}}
		for _, it := range body.Items {
			res.Failed++
			res.Errors = append(res.Errors, ItemError{ExternalID: it.ExternalID, Message: cmp.Or(it.PrepareError, syncDeadlineMessage)})
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	result, err := callBackendContext(s, deadlineCtx, wait, func(call *Call) (SyncResult, error) {
		return s.backend.SyncBookmarks(call, SyncBatch{Source: "x_bookmark", FolderName: body.FolderName, Tags: body.Tags, Items: body.Items, Ctx: deadlineCtx})
	})
	if err != nil {
		writeBackendError(w, err)
		return
	}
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
		skip, kept := make(map[string]bool, len(existing)), todo[:0]
		for _, id := range existing {
			skip[id] = true
		}
		for _, one := range todo {
			if !skip[items[one.index].ExternalID] {
				kept = append(kept, one)
			}
		}
		todo = kept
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
	switch strings.ToLower(strings.TrimSpace(item.Kind)) {
	case "image", "link", "note":
	default:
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
func requireHTTPURL(field, raw string, required bool) error {
	t := strings.TrimSpace(raw)
	if t == "" {
		if required {
			return fmt.Errorf("缺少 %s", field)
		}
		return nil
	}
	if u, err := url.Parse(t); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s 必须是以 http:// 或 https:// 开头的网页地址（不接受本地路径或其他协议）", field)
	}
	return nil
}
