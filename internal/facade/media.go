package facade

import (
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"bytes"
	"cmp"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	mediaCacheMaxFileBytes, mediaCacheMaxTotalBytes, mediaCacheMaxEntries = 256 << 10, 24 << 20, 2048
	thumbFallbackMaxOrigBytes, mediaPathCacheMaxEntries                   = 256 << 10, 4096
)

var (
	hdrNosniff, hdrCCShort, hdrCCNoStore, hdrCCImmutable = []string{"nosniff"}, []string{"private, max-age=60"}, []string{"no-store"}, []string{"private, max-age=31536000, immutable"}
	hdrCTWeb, hdrCTSVG, hdrCTPlain                       = []string{"text/html; charset=utf-8"}, []string{"image/svg+xml; charset=utf-8"}, []string{"text/plain; charset=utf-8"}
	hdrCSPWeb                                            = []string{"default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; img-src data: blob: assetry-media:; media-src data: blob: assetry-media:; font-src data: assetry-media:; connect-src 'none'; sandbox allow-scripts"}
	hdrCSPSVG                                            = []string{"default-src 'none'; sandbox"}
)

type (
	mediaCacheEntry struct {
		key                                  string
		dev, ino                             uint64
		size, mtimeNs, version               int64
		modTime                              time.Time
		contentType, allowedRoot             string
		dangerous, isSVG                     bool
		data                                 []byte
		lastModHdr, contentLen, contentTyHdr []string
		prev, next                           *mediaCacheEntry
	}
	pathValidationKey   struct{ resolvedRoot, target string }
	pathValidationEntry struct {
		dev, ino uint64
		within   bool
	}
	mediaFileCache struct {
		mu                                      sync.Mutex
		maxEntries, pathMaxEntries              int
		maxTotalBytes, maxFileBytes, totalBytes int64
		entries                                 map[string]*mediaCacheEntry
		head, tail                              *mediaCacheEntry
		pathMu                                  sync.RWMutex
		pathEntries                             map[pathValidationKey]pathValidationEntry
	}
	resolvedMedia struct {
		target, allowedRoot string
		version             int64
		thumbFallback       bool
		cached              *mediaCacheEntry
	}
)

func newMediaFileCache() *mediaFileCache {
	return newMediaFileCacheWithLimits(mediaCacheMaxEntries, mediaCacheMaxTotalBytes, mediaCacheMaxFileBytes, mediaPathCacheMaxEntries)
}
func newMediaFileCacheWithLimits(maxEntries int, maxTotalBytes, maxFileBytes int64, pathMaxEntries int) *mediaFileCache {
	me, mt, mf, pm := pick(maxEntries > 0, maxEntries, mediaCacheMaxEntries), pick(maxTotalBytes > 0, maxTotalBytes, int64(mediaCacheMaxTotalBytes)), pick(maxFileBytes > 0, maxFileBytes, int64(mediaCacheMaxFileBytes)), pick(pathMaxEntries > 0, pathMaxEntries, mediaPathCacheMaxEntries)
	return &mediaFileCache{maxEntries: me, maxTotalBytes: mt, maxFileBytes: mf, entries: make(map[string]*mediaCacheEntry, min(me, 256)), pathMaxEntries: pm, pathEntries: make(map[pathValidationKey]pathValidationEntry, min(pm, 256))}
}
func (e *mediaCacheEntry) prepareHeaders(path string) {
	when(!e.modTime.IsZero(), func() { e.lastModHdr = []string{e.modTime.UTC().Format(http.TimeFormat)} })
	e.contentLen = []string{strconv.Itoa(len(e.data))}
	when(e.contentType != "", func() { e.contentTyHdr = []string{e.contentType} })
	e.isSVG = strings.EqualFold(filepath.Ext(path), ".svg")
}
func statDevIno(info os.FileInfo) (uint64, uint64, bool) {
	if info != nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
			return uint64(st.Dev), st.Ino, true
		}
	}
	return 0, 0, false
}
func (c *mediaFileCache) linkFront(e *mediaCacheEntry) {
	e.prev, e.next = nil, c.head
	if c.head != nil {
		c.head.prev = e
	} else {
		c.tail = e
	}
	c.head = e
}
func (c *mediaFileCache) unlink(e *mediaCacheEntry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		c.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		c.tail = e.prev
	}
	e.prev, e.next = nil, nil
}
func (c *mediaFileCache) lookup(path string, match func(*mediaCacheEntry) bool) (*mediaCacheEntry, bool) {
	if c == nil || path == "" {
		return nil, false
	}
	c.mu.Lock()
	e, ok := c.entries[path]
	if !ok || !match(e) {
		c.mu.Unlock()
		return nil, false
	}
	if c.head != e {
		c.unlink(e)
		c.linkFront(e)
	}
	c.mu.Unlock()
	return e, true
}
func (c *mediaFileCache) getByVersion(path string, version int64, allowedRoot string) (*mediaCacheEntry, bool) {
	if version <= 0 || allowedRoot == "" {
		return nil, false
	}
	return c.lookup(path, func(e *mediaCacheEntry) bool { return e.version == version && e.allowedRoot == allowedRoot })
}
func (c *mediaFileCache) getVerified(path string, info os.FileInfo) (*mediaCacheEntry, bool) {
	dev, ino, ok := statDevIno(info)
	if !ok {
		return nil, false
	}
	size, mtimeNs := info.Size(), info.ModTime().UnixNano()
	return c.lookup(path, func(e *mediaCacheEntry) bool {
		return e.dev == dev && e.ino == ino && e.size == size && e.mtimeNs == mtimeNs
	})
}
func (c *mediaFileCache) put(path string, e *mediaCacheEntry) {
	if c == nil || e == nil || path == "" {
		return
	}
	n := int64(len(e.data))
	if n > c.maxFileBytes || n > c.maxTotalBytes {
		return
	}
	e.key = path
	c.mu.Lock()
	if old, ok := c.entries[path]; ok {
		c.totalBytes -= int64(len(old.data))
		c.unlink(old)
	}
	c.linkFront(e)
	c.entries[path], c.totalBytes = e, c.totalBytes+n
	for (len(c.entries) > c.maxEntries || c.totalBytes > c.maxTotalBytes) && c.tail != nil {
		back := c.tail
		c.unlink(back)
		delete(c.entries, back.key)
		c.totalBytes -= int64(len(back.data))
	}
	c.mu.Unlock()
}
func (c *mediaFileCache) stats() (entries int, totalBytes int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	entries, totalBytes = len(c.entries), c.totalBytes
	c.mu.Unlock()
	return entries, totalBytes
}
func (c *mediaFileCache) withinRootCached(resolvedRoot, target string, info os.FileInfo) bool {
	if resolvedRoot == "" || target == "" {
		return false
	}
	dev, ino, hasID := statDevIno(info)
	if c == nil || !hasID {
		return targetWithinResolvedRoot(resolvedRoot, target)
	}
	key := pathValidationKey{resolvedRoot, target}
	c.pathMu.RLock()
	pe, ok := c.pathEntries[key]
	c.pathMu.RUnlock()
	if ok && pe.dev == dev && pe.ino == ino {
		return pe.within
	}
	within := targetWithinResolvedRoot(resolvedRoot, target)
	c.pathMu.Lock()
	when(len(c.pathEntries) >= c.pathMaxEntries, func() { clear(c.pathEntries) })
	c.pathEntries[key] = pathValidationEntry{dev: dev, ino: ino, within: within}
	c.pathMu.Unlock()
	return within
}
func NewMediaHandler(s *Service) http.Handler { return http.HandlerFunc(s.serveMedia) }
func hasNonEmptyQueryParam(rawQuery, key string) bool {
	for rawQuery != "" {
		part, rest, _ := strings.Cut(rawQuery, "&")
		rawQuery = rest
		if k, v, ok := strings.Cut(part, "="); ok && k == key {
			return strings.TrimSpace(v) != ""
		}
	}
	return false
}
func applyMediaSecurityHeaders(h http.Header, route string, isSVG, dangerous bool, ctHdr []string, contentType string) {
	switch {
	case route == "web":
		h["Content-Type"], h["Content-Security-Policy"] = hdrCTWeb, hdrCSPWeb
	case isSVG:
		h["Content-Type"], h["Content-Security-Policy"] = hdrCTSVG, hdrCSPSVG
	case dangerous:
		h["Content-Type"] = hdrCTPlain
	case len(ctHdr) > 0:
		h["Content-Type"] = ctHdr
	case contentType != "":
		h["Content-Type"] = []string{contentType}
	}
}
func serveMediaBytes(w http.ResponseWriter, r *http.Request, route, target string, e *mediaCacheEntry) {
	h := w.Header()
	applyMediaSecurityHeaders(h, route, e.isSVG, e.dangerous, e.contentTyHdr, e.contentType)
	if len(r.Header) == 0 || (r.Header.Get("Range") == "" && r.Header.Get("If-Modified-Since") == "" && r.Header.Get("If-None-Match") == "") {
		if len(e.lastModHdr) > 0 {
			h["Last-Modified"] = e.lastModHdr
		} else {
			h["Last-Modified"] = []string{e.modTime.UTC().Format(http.TimeFormat)}
		}
		if len(e.contentLen) > 0 {
			h["Content-Length"] = e.contentLen
		} else {
			h["Content-Length"] = []string{strconv.Itoa(len(e.data))}
		}
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(e.data)
		}
		return
	}
	http.ServeContent(w, r, filepath.Base(target), e.modTime, bytes.NewReader(e.data))
}
func (s *Service) serveMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "媒体协议只支持 GET / HEAD 请求", http.StatusMethodNotAllowed)
		return
	}
	route, uid, ok := parseMediaPath(r)
	if !ok {
		writeMediaNotFound(w)
		return
	}
	if route == "snapshot" {
		if s.store == nil {
			writeMediaNotFound(w)
			return
		}
		snap := s.store.MediaSnapshot()
		if snap == nil || !snap.HubMode || snap.HubDataDir == "" {
			writeMediaNotFound(w)
			return
		}
		data, err := libfs.ReadSnapshotBytes(libfs.LibraryLocation{RootPath: snap.HubDataDir}, uid)
		if err != nil {
			writeMediaNotFound(w)
			return
		}
		h := w.Header()
		h["Cache-Control"], h["X-Content-Type-Options"] = hdrCCImmutable, hdrNosniff
		applyMediaSecurityHeaders(h, route, false, isDangerousWebBytes(uid, data), nil, http.DetectContentType(data))
		http.ServeContent(w, r, uid, time.Time{}, bytes.NewReader(data))
		return
	}
	versioned := hasNonEmptyQueryParam(r.URL.RawQuery, "v")
	res, err := s.resolveMediaLockFree(route, uid, versioned)
	if err != nil {
		if errors.Is(err, errMediaNotFound) {
			writeMediaNotFound(w)
		} else {
			http.Error(w, "媒体读取失败", http.StatusInternalServerError)
		}
		return
	}
	h := w.Header()
	if route == "item" {
		h.Set("Access-Control-Allow-Origin", "assetry-app://app")
		if r.URL.Query().Get("preview") == "blend" {
			serveBlend(w, r, res.target)
			return
		}
		if r.URL.Query().Get("preview") == "photo" {
			s.servePhoto(w, r, res.target)
			return
		}
		if r.URL.Query().Get("preview") == "doc" {
			s.serveDocPreview(w, r, res.target)
			return
		}
	}
	h["Cache-Control"], h["X-Content-Type-Options"] = pick(res.thumbFallback, hdrCCNoStore, pick(versioned, hdrCCImmutable, hdrCCShort)), hdrNosniff
	if res.cached != nil {
		serveMediaBytes(w, r, route, res.target, res.cached)
		return
	}
	f, err := os.Open(res.target)
	if err != nil {
		writeMediaNotFound(w)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeMediaNotFound(w)
		return
	}
	if dev, ino, hasID := statDevIno(info); hasID && info.Size() <= mediaCacheMaxFileBytes {
		if data, rerr := io.ReadAll(f); rerr == nil {
			ct := cmp.Or(mime.TypeByExtension(filepath.Ext(res.target)), http.DetectContentType(data[:min(len(data), 512)]))
			e := &mediaCacheEntry{dev: dev, ino: ino, size: info.Size(), mtimeNs: info.ModTime().UnixNano(), modTime: info.ModTime(), contentType: ct, dangerous: isDangerousWebBytes(res.target, data), data: data, version: res.version, allowedRoot: res.allowedRoot}
			e.prepareHeaders(res.target)
			s.mediaCache.put(res.target, e)
			serveMediaBytes(w, r, route, res.target, e)
			return
		}
		_, _ = f.Seek(0, io.SeekStart)
	}
	var head [512]byte
	var headSlice []byte
	if filepath.Ext(res.target) == "" {
		n, _ := f.Read(head[:])
		_, _ = f.Seek(0, io.SeekStart)
		headSlice = head[:n]
	}
	applyMediaSecurityHeaders(h, route, strings.EqualFold(filepath.Ext(res.target), ".svg"), isDangerousWebBytes(res.target, headSlice), nil, "")
	http.ServeContent(w, r, filepath.Base(res.target), info.ModTime(), f)
}
func isDangerousWebBytes(target string, data []byte) bool {
	ext := strings.ToLower(filepath.Ext(target))
	if slices.Contains([]string{".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml"}, ext) {
		return true
	}
	if ext == "" && len(data) > 0 {
		sample := data[:min(len(data), 512)]
		ct, trim := strings.ToLower(http.DetectContentType(sample)), strings.ToLower(strings.TrimSpace(string(sample)))
		return strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") || strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html")
	}
	return false
}
func parseMediaPath(r *http.Request) (route, uid string, ok bool) {
	if r.URL == nil {
		return "", "", false
	}
	if host, p := strings.TrimSpace(r.URL.Host), strings.Trim(r.URL.Path, "/"); host != "" {
		if strings.IndexByte(p, '/') >= 0 {
			return "", "", false
		}
		route, uid = strings.ToLower(host), p
	} else if a, b, found := strings.Cut(p, "/"); found && a != "" && b != "" && strings.IndexByte(b, '/') < 0 {
		route, uid = strings.ToLower(a), b
	} else {
		return "", "", false
	}
	return route, uid, (route == "item" || route == "thumb" || route == "web" || route == "snapshot") && uid != "" && uid != "." && uid != ".." && !strings.ContainsAny(uid, "/\\")
}
func (s *Service) resolveFileInRoots(target, r1, r2 string, version int64, versioned, rejectSymlink bool, maxBytes int64) (resolvedMedia, error) {
	if target == "" {
		return resolvedMedia{}, errMediaNotFound
	}
	primary := cmp.Or(r1, r2)
	if versioned && maxBytes == 0 && version > 0 && primary != "" {
		if cached, hit := s.mediaCache.getByVersion(target, version, primary); hit {
			return resolvedMedia{target: target, allowedRoot: primary, version: version, cached: cached}, nil
		}
	}
	info, err := os.Lstat(target)
	if err != nil || (rejectSymlink && info.Mode()&os.ModeSymlink != 0) || !info.Mode().IsRegular() || (maxBytes > 0 && info.Size() > maxBytes) {
		return resolvedMedia{}, errMediaNotFound
	}
	if cached, hit := s.mediaCache.getVerified(target, info); hit {
		return resolvedMedia{target: target, allowedRoot: primary, version: version, cached: cached}, nil
	}
	if r1 != "" && s.mediaCache.withinRootCached(r1, target, info) {
		return resolvedMedia{target: target, allowedRoot: r1, version: version}, nil
	}
	if r2 != "" && s.mediaCache.withinRootCached(r2, target, info) {
		return resolvedMedia{target: target, allowedRoot: r2, version: version}, nil
	}
	return resolvedMedia{}, errMediaNotFound
}
func (s *Service) resolveMediaLockFree(route, rawUID string, versioned bool) (resolvedMedia, error) {
	if s.store == nil {
		return resolvedMedia{}, errNoStore
	}
	snap := s.store.MediaSnapshot()
	canonical, ok := identity.ParseULID(rawUID)
	if snap == nil || !snap.HubMode || !ok {
		return resolvedMedia{}, errMediaNotFound
	}
	entry, exists := snap.ByUID[canonical]
	if !exists {
		return resolvedMedia{}, errMediaNotFound
	}
	r1, r2 := entry.MountRealRoot, pick(entry.Storage == "managed", snap.HubRealDir, "")
	switch route {
	case "item":
		return s.resolveFileInRoots(entry.LocalFilePath, r1, r2, entry.Version, versioned, false, 0)
	case "web":
		if ext := strings.ToLower(filepath.Ext(entry.LocalFilePath)); ext == ".html" || ext == ".htm" || ext == ".xhtml" {
			return s.resolveFileInRoots(entry.LocalFilePath, r1, r2, entry.Version, versioned, false, 0)
		}
	case "thumb":
		if res, err := s.resolveFileInRoots(entry.ThumbPath, snap.ThumbsReal, "", entry.Version, versioned, false, 0); err == nil {
			return res, nil
		}
		if entry.Kind == model.AssetKindImage {
			if res, err := s.resolveFileInRoots(entry.LocalFilePath, r1, r2, entry.Version, false, false, thumbFallbackMaxOrigBytes); err == nil {
				res.thumbFallback = true
				return res, nil
			}
		}
	}
	return resolvedMedia{}, errMediaNotFound
}
func targetWithinResolvedRoot(resolvedRoot, target string) bool {
	if resolvedRoot == "" || strings.TrimSpace(target) == "" {
		return false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedRoot, filepath.Clean(realTarget))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func regularFileWithin(root, target string) bool {
	info, err := os.Lstat(target)
	return err == nil && info.Mode().IsRegular() && pathWithinRoot(root, target)
}
func pathWithinRoot(root, target string) bool {
	within, err := libfs.RealPathWithin(root, target)
	return strings.TrimSpace(root) != "" && strings.TrimSpace(target) != "" && err == nil && within
}
func writeMediaNotFound(w http.ResponseWriter) {
	h := w.Header()
	h["Cache-Control"], h["X-Content-Type-Options"] = hdrCCNoStore, hdrNosniff
	http.Error(w, "媒体资源不存在", http.StatusNotFound)
}
