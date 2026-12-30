package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/egoist/mygo"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

const (
	PluginScheme      = "assetry-plugin"
	PluginCSP         = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"
	MaxRPCBodyBytes   = 2 << 20
	MaxAssetTextBytes = 1 << 20
	pluginBlockRules  = `[{"action":{"type":"block"},"trigger":{"url-filter":"^http://"}},{"action":{"type":"block"},"trigger":{"url-filter":"^https://"}},{"action":{"type":"block"},"trigger":{"url-filter":"^ws://"}},{"action":{"type":"block"},"trigger":{"url-filter":"^wss://"}},{"action":{"type":"block"},"trigger":{"url-filter":"^assetry-app://"}},{"action":{"type":"block"},"trigger":{"url-filter":"^assetry-media://"}}]`
)

var (
	rpcBufPool       = sync.Pool{New: func() any { return bytes.NewBuffer(make([]byte, 0, 512)) }}
	rpcStatusByCode  = map[string]int{CodePermissionDenied: http.StatusForbidden, CodeInvalidParams: http.StatusBadRequest, CodeQuotaExceeded: http.StatusTooManyRequests, CodeRateLimited: http.StatusTooManyRequests, CodeConflict: http.StatusConflict, CodeNotFound: http.StatusNotFound, CodeHostUnavailable: http.StatusServiceUnavailable}
	pluginStaticMIME = map[string]string{".html": "text/html; charset=utf-8", ".js": "application/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".woff2": "font/woff2", ".json": "application/json; charset=utf-8"}
	errResNotFound   = &httpErr{http.StatusNotFound, CodeNotFound, "资源不存在"}
)

type (
	PageContext struct {
		PluginID string `json:"pluginId"`
		EntryID  string `json:"entryId,omitempty"`
		Page     string `json:"page,omitempty"`
		Route    string `json:"route,omitempty"`
	}
	PageIdentityFunc func(ctx context.Context) (pluginID string, pageCtx PageContext, ok bool)
	Handler          struct {
		PondFS   fs.FS
		manager  *Manager
		identity PageIdentityFunc
		limiter  *rateLimiter
	}
	rpcRequestEnvelope struct {
		Method string
		Params json.RawMessage
	}
	rpcResponseEnvelope struct {
		OK     bool      `json:"ok"`
		Result any       `json:"result,omitempty"`
		Error  *RPCError `json:"error,omitempty"`
	}
	httpErr struct {
		status    int
		code, msg string
	}
	PageRegistry struct {
		mu sync.RWMutex
		m  map[*mygo.Page]PageContext
	}
)

func NewHandler(manager *Manager, identity PageIdentityFunc) *Handler {
	return &Handler{manager: manager, identity: identity, limiter: newRateLimiter()}
}
func (h *Handler) Manager() *Manager      { return h.manager }
func BuildPluginContentRulesJSON() string { return pluginBlockRules }
func DefaultPageIdentityFunc(lookup func(page *mygo.Page) (string, PageContext, bool)) PageIdentityFunc {
	return func(ctx context.Context) (string, PageContext, bool) {
		if page := mygo.CallerPage(ctx); page != nil && lookup != nil {
			return lookup(page)
		}
		return "", PageContext{}, false
	}
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pluginID := strings.ToLower(strings.TrimSpace(r.URL.Host))
	w.Header().Set("Content-Security-Policy", PluginCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	var herr *httpErr
	switch p := r.URL.Path; {
	case pluginID == "":
		herr = &httpErr{http.StatusNotFound, CodeNotFound, "缺少插件 host"}
	case p == "/__host/sdk.js":
		herr = h.serveSDK(w, r, pluginID)
	case p == "/__host/v1/rpc":
		herr = h.serveRPC(w, r, pluginID)
	case strings.HasPrefix(p, diaryRoutePrefix):
		herr = h.serveDiary(w, r, pluginID)
	case strings.HasPrefix(p, "/__media/"):
		herr = h.serveMedia(w, r, pluginID)
	default:
		herr = h.serveStatic(w, r, pluginID)
	}
	if herr != nil {
		writePluginJSON(w, herr.status, rpcResponseEnvelope{OK: false, Error: &RPCError{Code: herr.code, Message: herr.msg}})
	}
}
func (h *Handler) guardReq(w http.ResponseWriter, r *http.Request, pluginID string, postOnly, needID bool, methodMsg string) (PageContext, *httpErr) {
	if (postOnly && r.Method != http.MethodPost) || (!postOnly && r.Method != http.MethodGet && r.Method != http.MethodHead) {
		w.Header().Set("Allow", pick(postOnly, "POST", "GET, HEAD"))
		return PageContext{}, &httpErr{http.StatusMethodNotAllowed, CodeInvalidParams, methodMsg}
	}
	var pc PageContext
	if needID {
		cid, ok := "", false
		if h.identity != nil {
			cid, pc, ok = h.identity(r.Context())
		}
		if !ok || cid != pluginID {
			return pc, &httpErr{http.StatusForbidden, CodePermissionDenied, "身份绑定校验失败：调用页与 URL host 不一致"}
		}
	}
	if h.manager == nil || !h.manager.IsEnabled(pluginID) {
		return pc, &httpErr{http.StatusForbidden, CodeHostUnavailable, "插件未启用或不存在"}
	}
	return pc, nil
}
func (h *Handler) serveSDK(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
	if _, e := h.guardReq(w, r, pluginID, false, false, "SDK 只支持 GET 请求"); e != nil {
		return e
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, HostSDKJS)
	}
	return nil
}
func (h *Handler) serveRPC(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
	pageCtx, e := h.guardReq(w, r, pluginID, true, true, "RPC 只支持 POST 请求")
	if e != nil {
		return e
	}
	buf := rpcBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	_, err := io.Copy(buf, io.LimitReader(r.Body, MaxRPCBodyBytes+1))
	tooBig := buf.Len() > MaxRPCBodyBytes
	var env rpcRequestEnvelope
	unmarshalErr := err
	if err == nil && !tooBig {
		unmarshalErr = json.Unmarshal(buf.Bytes(), &env)
	}
	if buf.Cap() <= 64<<10 {
		rpcBufPool.Put(buf)
	}
	switch {
	case err != nil:
		return &httpErr{http.StatusBadRequest, CodeInvalidParams, "读取 RPC 请求体失败"}
	case tooBig:
		return &httpErr{http.StatusRequestEntityTooLarge, CodeInvalidParams, "RPC 请求体超过 2 MiB 上限"}
	case unmarshalErr != nil || strings.TrimSpace(env.Method) == "":
		return &httpErr{http.StatusBadRequest, CodeInvalidParams, "RPC 请求格式不合法（需要 {method, params}）"}
	}
	res, rpcErr := h.dispatch(r.Context(), pluginID, pageCtx, env.Method, env.Params)
	if rpcErr != nil {
		return &httpErr{pick(rpcStatusByCode[rpcErr.Code] != 0, rpcStatusByCode[rpcErr.Code], http.StatusBadRequest), rpcErr.Code, rpcErr.Message}
	}
	writePluginJSON(w, http.StatusOK, rpcResponseEnvelope{OK: true, Result: res})
	return nil
}
func writePluginJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	data, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"host_unavailable","message":"响应序列化失败"}}`))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
func serveRegularFile(w http.ResponseWriter, r *http.Request, target, mime, notFoundMsg string, checkDangerous bool) *httpErr {
	f, err := os.Open(target)
	if err != nil {
		return &httpErr{http.StatusNotFound, CodeNotFound, notFoundMsg}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return &httpErr{http.StatusNotFound, CodeNotFound, notFoundMsg}
	}
	w.Header().Set("Cache-Control", "private, max-age=60")
	if mime != "" {
		w.Header().Set("Content-Type", mime)
	} else if checkDangerous && isDangerousWebAsset(target, f) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
	return nil
}
func (h *Handler) serveMedia(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
	if _, e := h.guardReq(w, r, pluginID, false, true, "媒体只支持 GET / HEAD 请求"); e != nil {
		return e
	}
	if !h.manager.HasGrantedPermission(pluginID, PermAssetsRead) {
		return &httpErr{http.StatusForbidden, CodePermissionDenied, "插件未获授权权限 assets:read"}
	}
	head, rest, ok1 := strings.Cut(strings.Trim(r.URL.Path, "/"), "/")
	rSeg, uid, ok2 := strings.Cut(rest, "/")
	route := strings.ToLower(rSeg)
	if !ok1 || !ok2 || head != "__media" || (route != "item" && route != "thumb") || uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		return &httpErr{http.StatusNotFound, CodeNotFound, "媒体路径不合法"}
	}
	backend := h.manager.Backend()
	if backend == nil {
		return &httpErr{http.StatusServiceUnavailable, CodeHostUnavailable, "宿主尚未接线"}
	}
	target, err := backend.ResolveMediaFile(route, uid)
	if err != nil {
		return pick(errors.Is(err, ErrNotFound), &httpErr{http.StatusNotFound, CodeNotFound, "媒体不存在"}, &httpErr{http.StatusInternalServerError, CodeHostUnavailable, "媒体读取失败"})
	}
	return serveRegularFile(w, r, target, "", "媒体不存在", true)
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
			ct, trim := strings.ToLower(http.DetectContentType(head[:n])), strings.ToLower(strings.TrimSpace(string(head[:n])))
			return strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") || strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html")
		}
	}
	return false
}
func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request, pluginID string) *httpErr {
	if _, e := h.guardReq(w, r, pluginID, false, false, "静态资源只支持 GET / HEAD 请求"); e != nil {
		return e
	}
	rel := strings.TrimPrefix(r.URL.Path, "/")
	cleaned := path.Clean("/" + rel)
	if rel == "" || rel == "." || strings.Contains("/"+rel+"/", "/../") || cleaned == "/" || strings.HasPrefix(cleaned, "/..") {
		return errResNotFound
	}
	rel = strings.TrimPrefix(cleaned, "/")
	mime, ok := pluginStaticMIME[strings.ToLower(path.Ext(rel))]
	if !ok {
		return &httpErr{http.StatusNotFound, CodeNotFound, "资源类型不在白名单内"}
	}
	if rel == "pond.js" || (strings.HasPrefix(rel, "src/") && h.PondFS != nil) {
		var assets fs.FS = builtinFS
		target := "builtin/pond.js"
		if rel != "pond.js" {
			assets, target = h.PondFS, rel
		}
		info, err := fs.Stat(assets, target)
		data, err2 := fs.ReadFile(assets, target)
		if err != nil || info.IsDir() || err2 != nil {
			return errResNotFound
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
		return nil
	}
	if pluginID == BuiltinQuickNoteID || pluginID == BuiltinDiaryID {
		builtinBase := pick(pluginID == BuiltinDiaryID, "builtin/diary/", "builtin/quicknote/")
		target := builtinBase + rel
		info, err := fs.Stat(builtinFS, target)
		data, err2 := fs.ReadFile(builtinFS, target)
		if err != nil || info.IsDir() || err2 != nil {
			return errResNotFound
		}
		if strings.HasSuffix(strings.ToLower(rel), ".svg") {
			if _, err := SanitizeSVG(data); err != nil {
				return &httpErr{http.StatusForbidden, CodePermissionDenied, err.Error()}
			}
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=60")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
		return nil
	}
	root := h.manager.PluginDir(pluginID)
	if root == "" {
		return &httpErr{http.StatusNotFound, CodeNotFound, "插件不存在"}
	}
	target := filepath.Join(root, filepath.FromSlash(rel))
	if !pathWithinPluginTree(root, target) {
		return errResNotFound
	}
	return serveRegularFile(w, r, target, mime, "资源不存在", false)
}
func pathWithinPluginTree(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	cur := root
	for i, part := range append([]string{""}, strings.Split(rel, string(filepath.Separator))...) {
		if i > 0 {
			if part == "" || part == "." {
				continue
			}
			cur = filepath.Join(cur, part)
		}
		if st, err := os.Lstat(cur); err != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	rRoot, err1 := filepath.EvalSymlinks(root)
	rTarget, err2 := filepath.EvalSymlinks(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rr, err := filepath.Rel(filepath.Clean(rRoot), filepath.Clean(rTarget))
	return err == nil && rr != ".." && !strings.HasPrefix(rr, ".."+string(filepath.Separator))
}
func NewPageRegistry() *PageRegistry                   { return &PageRegistry{m: map[*mygo.Page]PageContext{}} }
func (r *PageRegistry) IdentityFunc() PageIdentityFunc { return DefaultPageIdentityFunc(r.Lookup) }
func (r *PageRegistry) Unregister(page *mygo.Page)     { r.mu.Lock(); delete(r.m, page); r.mu.Unlock() }
func (r *PageRegistry) Register(page *mygo.Page, pc PageContext) {
	if page != nil {
		r.mu.Lock()
		r.m[page] = pc
		r.mu.Unlock()
	}
}
func (r *PageRegistry) Lookup(page *mygo.Page) (string, PageContext, bool) {
	r.mu.RLock()
	pc, ok := r.m[page]
	r.mu.RUnlock()
	return pick(ok, pc.PluginID, ""), pick(ok, pc, PageContext{}), ok
}
