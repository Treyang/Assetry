package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

var rpcBufPool = sync.Pool{New: func() any { return bytes.NewBuffer(make([]byte, 0, 512)) }}

// PluginScheme 插件同源协议名（assetry-plugin://<id>/...）。
const PluginScheme = "assetry-plugin"

// PluginCSP 插件页严格内容安全策略（静态页与 SDK 响应共用）。
const PluginCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"

// RPC 请求体上限 2 MiB。
const MaxRPCBodyBytes = 2 << 20

// MaxAssetTextBytes assets.readText / createText 文本上限 1 MiB。
const MaxAssetTextBytes = 1 << 20

// PageContext 页面上下文（宿主登记表回填，供 RPC 审计与事件路由）。
type PageContext struct {
	PluginID string `json:"pluginId"`
	EntryID  string `json:"entryId,omitempty"`
	Page     string `json:"page,omitempty"`
	Route    string `json:"route,omitempty"`
}

// PageIdentityFunc 身份绑定校验函数：生产接 mygo.CallerPage 查宿主登记表。
type PageIdentityFunc func(ctx context.Context) (pluginID string, pageCtx PageContext, ok bool)

// DefaultPageIdentityFunc 用 mygo.CallerPage 实现身份解析；
// lookup 由 internal/ui 接线提供（*mygo.Page → 登记的插件身份），
// 未登记页面返回 ok=false。
func DefaultPageIdentityFunc(lookup func(page *mygo.Page) (pluginID string, pageCtx PageContext, ok bool)) PageIdentityFunc {
	return func(ctx context.Context) (string, PageContext, bool) {
		page := mygo.CallerPage(ctx)
		if page == nil || lookup == nil {
			return "", PageContext{}, false
		}
		return lookup(page)
	}
}

// Handler assetry-plugin 同源协议处理器（由 M2-B 注册进 mygo 自定义协议分发）。
type Handler struct {
	manager  *Manager
	identity PageIdentityFunc
	limiter  *rateLimiter
}

// NewHandler 创建协议处理器；identity 为 nil 时 RPC/媒体一律拒绝（静态页仍需启用校验）。
func NewHandler(manager *Manager, identity PageIdentityFunc) *Handler {
	return &Handler{manager: manager, identity: identity, limiter: newRateLimiter()}
}

// Manager 返回管理器。
func (h *Handler) Manager() *Manager { return h.manager }

// BuildPluginContentRulesJSON 生成供 mygo.CompileContentRules 使用的 WebKit Content Blocker JSON，
// 阻断 http/https/ws/wss/assetry-app/assetry-media 外部加载。
func BuildPluginContentRulesJSON() string {
	filters := []string{
		"^http://",
		"^https://",
		"^ws://",
		"^wss://",
		"^assetry-app://",
		"^assetry-media://",
	}
	rules := make([]map[string]any, 0, len(filters))
	for _, f := range filters {
		rules = append(rules, map[string]any{
			"trigger": map[string]any{"url-filter": f},
			"action":  map[string]any{"type": "block"},
		})
	}
	data, err := json.Marshal(rules)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pluginID := strings.ToLower(strings.TrimSpace(r.URL.Host))
	setPluginSecurityHeaders(w)
	if pluginID == "" {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "缺少插件 host")
		return
	}
	urlPath := r.URL.Path
	switch {
	case urlPath == "/__host/sdk.js":
		h.serveSDK(w, r, pluginID)
	case urlPath == "/__host/v1/rpc":
		h.serveRPC(w, r, pluginID)
	case strings.HasPrefix(urlPath, "/__media/"):
		h.serveMedia(w, r, pluginID)
	default:
		h.serveStatic(w, r, pluginID)
	}
}

func setPluginSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", PluginCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
}

func (h *Handler) requireEnabled(w http.ResponseWriter, pluginID string) bool {
	if h.manager == nil || !h.manager.IsEnabled(pluginID) {
		writePluginError(w, http.StatusForbidden, CodeHostUnavailable, "插件未启用或不存在")
		return false
	}
	return true
}

func (h *Handler) serveSDK(w http.ResponseWriter, r *http.Request, pluginID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writePluginError(w, http.StatusMethodNotAllowed, CodeInvalidParams, "SDK 只支持 GET 请求")
		return
	}
	if !h.requireEnabled(w, pluginID) {
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, HostSDKJS)
}

type rpcRequestEnvelope struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcResponseEnvelope struct {
	OK     bool      `json:"ok"`
	Result any       `json:"result,omitempty"`
	Error  *RPCError `json:"error,omitempty"`
}

func (h *Handler) serveRPC(w http.ResponseWriter, r *http.Request, pluginID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writePluginError(w, http.StatusMethodNotAllowed, CodeInvalidParams, "RPC 只支持 POST 请求")
		return
	}
	// 步骤 1：身份绑定校验（防插件 A 跨源伪造插件 B 的写请求）。
	callerID, pageCtx, ok := h.identityOf(r.Context())
	if !ok || callerID != pluginID {
		writePluginError(w, http.StatusForbidden, CodePermissionDenied, "身份绑定校验失败：调用页与 URL host 不一致")
		return
	}
	// 步骤 2：插件存在且已启用。
	if !h.requireEnabled(w, pluginID) {
		return
	}
	buf := rpcBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	_, err := io.Copy(buf, io.LimitReader(r.Body, MaxRPCBodyBytes+1))
	if err != nil {
		rpcBufPool.Put(buf)
		writePluginError(w, http.StatusBadRequest, CodeInvalidParams, "读取 RPC 请求体失败")
		return
	}
	if buf.Len() > MaxRPCBodyBytes {
		rpcBufPool.Put(buf)
		writePluginError(w, http.StatusRequestEntityTooLarge, CodeInvalidParams, "RPC 请求体超过 2 MiB 上限")
		return
	}
	var env rpcRequestEnvelope
	unmarshalErr := json.Unmarshal(buf.Bytes(), &env)
	if buf.Cap() <= 64<<10 {
		rpcBufPool.Put(buf)
	}
	if unmarshalErr != nil || strings.TrimSpace(env.Method) == "" {
		writePluginError(w, http.StatusBadRequest, CodeInvalidParams, "RPC 请求格式不合法（需要 {method, params}）")
		return
	}
	// 步骤 3–6：权限 → 参数 → 限流 → 执行。
	result, rpcErr := h.dispatch(r.Context(), pluginID, pageCtx, env.Method, env.Params)
	if rpcErr != nil {
		writePluginError(w, rpcStatusForCode(rpcErr.Code), rpcErr.Code, rpcErr.Message)
		return
	}
	writePluginJSON(w, http.StatusOK, rpcResponseEnvelope{OK: true, Result: result})
}

func (h *Handler) identityOf(ctx context.Context) (string, PageContext, bool) {
	if h.identity == nil {
		return "", PageContext{}, false
	}
	return h.identity(ctx)
}

func rpcStatusForCode(code string) int {
	switch code {
	case CodePermissionDenied:
		return http.StatusForbidden
	case CodeInvalidParams:
		return http.StatusBadRequest
	case CodeQuotaExceeded, CodeRateLimited:
		return http.StatusTooManyRequests
	case CodeConflict:
		return http.StatusConflict
	case CodeNotFound:
		return http.StatusNotFound
	case CodeHostUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadRequest
	}
}

func writePluginError(w http.ResponseWriter, status int, code, message string) {
	writePluginJSON(w, status, rpcResponseEnvelope{
		OK:    false,
		Error: &RPCError{Code: code, Message: message},
	})
}

func writePluginJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"host_unavailable","message":"响应序列化失败"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (h *Handler) serveMedia(w http.ResponseWriter, r *http.Request, pluginID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writePluginError(w, http.StatusMethodNotAllowed, CodeInvalidParams, "媒体只支持 GET / HEAD 请求")
		return
	}
	callerID, _, ok := h.identityOf(r.Context())
	if !ok || callerID != pluginID {
		writePluginError(w, http.StatusForbidden, CodePermissionDenied, "身份绑定校验失败：调用页与 URL host 不一致")
		return
	}
	if !h.requireEnabled(w, pluginID) {
		return
	}
	if !h.manager.HasGrantedPermission(pluginID, PermAssetsRead) {
		writePluginError(w, http.StatusForbidden, CodePermissionDenied, "插件未获授权权限 assets:read")
		return
	}
	route, uid, ok := parsePluginMediaPath(r.URL.Path)
	if !ok {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "媒体路径不合法")
		return
	}
	backend := h.manager.Backend()
	if backend == nil {
		writePluginError(w, http.StatusServiceUnavailable, CodeHostUnavailable, "宿主尚未接线")
		return
	}
	target, err := backend.ResolveMediaFile(route, uid)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writePluginError(w, http.StatusNotFound, CodeNotFound, "媒体不存在")
			return
		}
		writePluginError(w, http.StatusInternalServerError, CodeHostUnavailable, "媒体读取失败")
		return
	}
	f, err := os.Open(target)
	if err != nil {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "媒体不存在")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "媒体不存在")
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=60")
	if isDangerousWebAsset(target, f) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
}

func parsePluginMediaPath(urlPath string) (route, uid string, ok bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(parts) != 3 || parts[0] != "__media" {
		return "", "", false
	}
	route = strings.ToLower(parts[1])
	uid = parts[2]
	if (route != "item" && route != "thumb") || uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		return "", "", false
	}
	return route, uid, true
}

func isDangerousWebAsset(target string, f *os.File) bool {
	switch strings.ToLower(filepath.Ext(target)) {
	case ".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml":
		return true
	case "":
		var head [512]byte
		n, _ := f.Read(head[:])
		_, _ = f.Seek(0, io.SeekStart)
		if n > 0 {
			ct := strings.ToLower(http.DetectContentType(head[:n]))
			trim := strings.ToLower(strings.TrimSpace(string(head[:n])))
			return strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") ||
				strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html")
		}
	}
	return false
}

var pluginStaticMIME = map[string]string{
	".html":  "text/html; charset=utf-8",
	".js":    "application/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".webp":  "image/webp",
	".woff2": "font/woff2",
	".json":  "application/json; charset=utf-8",
}

func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request, pluginID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writePluginError(w, http.StatusMethodNotAllowed, CodeInvalidParams, "静态资源只支持 GET / HEAD 请求")
		return
	}
	if !h.requireEnabled(w, pluginID) {
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/")
	if rel == "" || rel == "." {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	// 原始路径含 ".." 段即拒（Clean 会把 ../x 归一成 /x，须先检原始段）。
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
	}
	cleaned := path.Clean("/" + rel)
	if cleaned == "/" || strings.HasPrefix(cleaned, "/..") {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	rel = strings.TrimPrefix(cleaned, "/")
	mime, ok := pluginStaticMIME[strings.ToLower(path.Ext(rel))]
	if !ok {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源类型不在白名单内")
		return
	}
	if base, isBuiltin := builtinBaseFor(pluginID); isBuiltin {
		h.serveBuiltinStatic(w, r, base, rel, mime)
		return
	}
	h.serveExternalStatic(w, r, pluginID, rel, mime)
}

func builtinBaseFor(pluginID string) (string, bool) {
	if pluginID == BuiltinQuickNoteID {
		return "builtin/quicknote", true
	}
	return "", false
}

func (h *Handler) serveBuiltinStatic(w http.ResponseWriter, r *http.Request, base, rel, mime string) {
	target := base + "/" + rel
	info, err := fs.Stat(builtinFS, target)
	if err != nil || info.IsDir() {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	data, err := fs.ReadFile(builtinFS, target)
	if err != nil {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	// 内置 SVG 图标同样过白名单清洗（加载期已检，输出期复检防嵌入产物漂移）。
	if strings.HasSuffix(strings.ToLower(rel), ".svg") {
		if _, err := SanitizeSVG(data); err != nil {
			writePluginError(w, http.StatusForbidden, CodePermissionDenied, err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func (h *Handler) serveExternalStatic(w http.ResponseWriter, r *http.Request, pluginID, rel, mime string) {
	root := h.manager.PluginDir(pluginID)
	if root == "" {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "插件不存在")
		return
	}
	target := filepath.Join(root, filepath.FromSlash(rel))
	// 逐级 Lstat 拒符号链接，EvalSymlinks 必须落在插件根目录内。
	if !pathWithinPluginTree(root, target) {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	f, err := os.Open(target)
	if err != nil {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writePluginError(w, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
}

func pathWithinPluginTree(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	// 逐级检查：根目录自身与每一级子路径都不得是符号链接。
	parts := strings.Split(rel, string(filepath.Separator))
	cur := root
	if st, err := os.Lstat(cur); err != nil || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return false
	}
	relReal, err := filepath.Rel(filepath.Clean(realRoot), filepath.Clean(realTarget))
	return err == nil && relReal != ".." && !strings.HasPrefix(relReal, ".."+string(filepath.Separator))
}

// PageRegistry 宿主页面登记表：*mygo.Page → 插件身份，供 DefaultPageIdentityFunc 查表。
// 由 internal/ui 接线层在插件页创建/销毁时 Register/Unregister。
type PageRegistry struct {
	mu sync.RWMutex
	m  map[*mygo.Page]PageContext
}

// NewPageRegistry 创建空登记表。
func NewPageRegistry() *PageRegistry {
	return &PageRegistry{m: map[*mygo.Page]PageContext{}}
}

// Register 登记页面归属。
func (r *PageRegistry) Register(page *mygo.Page, pc PageContext) {
	if page == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[page] = pc
}

// Unregister 注销页面。
func (r *PageRegistry) Unregister(page *mygo.Page) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, page)
}

// Lookup 供 DefaultPageIdentityFunc 使用的查表函数。
func (r *PageRegistry) Lookup(page *mygo.Page) (string, PageContext, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	pc, ok := r.m[page]
	if !ok {
		return "", PageContext{}, false
	}
	return pc.PluginID, pc, true
}

// IdentityFunc 返回可注入 Handler 的身份函数。
func (r *PageRegistry) IdentityFunc() PageIdentityFunc {
	return DefaultPageIdentityFunc(r.Lookup)
}
