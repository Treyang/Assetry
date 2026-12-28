package facade

import (
	"assetry/internal/core"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	mediaCacheMaxFileBytes    = 256 << 10
	mediaCacheMaxTotalBytes   = 24 << 20
	mediaCacheMaxEntries      = 2048
	thumbFallbackMaxOrigBytes = 256 << 10
	mediaPathCacheMaxEntries  = 4096
)

var (
	hdrNosniff     = []string{"nosniff"}
	hdrCCShort     = []string{"private, max-age=60"}
	hdrCCNoStore   = []string{"no-store"}
	hdrCCImmutable = []string{"private, max-age=31536000, immutable"}
	hdrCTWeb       = []string{"text/html; charset=utf-8"}
	hdrCTSVG       = []string{"image/svg+xml; charset=utf-8"}
	hdrCTPlain     = []string{"text/plain; charset=utf-8"}
	hdrCSPWeb      = []string{"default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; img-src data: blob: assetry-media:; media-src data: blob: assetry-media:; font-src data: assetry-media:; connect-src 'none'; sandbox allow-scripts"}
	hdrCSPSVG      = []string{"default-src 'none'; sandbox"}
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
		mu                          sync.Mutex
		maxEntries                  int
		maxTotalBytes, maxFileBytes int64
		entries                     map[string]*mediaCacheEntry
		head, tail                  *mediaCacheEntry
		totalBytes                  int64
		pathMu                      sync.RWMutex
		pathMaxEntries              int
		pathEntries                 map[pathValidationKey]pathValidationEntry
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
	if maxEntries <= 0 {
		maxEntries = mediaCacheMaxEntries
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = mediaCacheMaxTotalBytes
	}
	if maxFileBytes <= 0 {
		maxFileBytes = mediaCacheMaxFileBytes
	}
	if pathMaxEntries <= 0 {
		pathMaxEntries = mediaPathCacheMaxEntries
	}
	return &mediaFileCache{maxEntries: maxEntries, maxTotalBytes: maxTotalBytes, maxFileBytes: maxFileBytes, entries: make(map[string]*mediaCacheEntry, min(maxEntries, 256)), pathMaxEntries: pathMaxEntries, pathEntries: make(map[pathValidationKey]pathValidationEntry, min(pathMaxEntries, 256))}
}
func (e *mediaCacheEntry) prepareHeaders(path string) {
	if !e.modTime.IsZero() {
		e.lastModHdr = []string{e.modTime.UTC().Format(http.TimeFormat)}
	}
	e.contentLen = []string{strconv.Itoa(len(e.data))}
	if e.contentType != "" {
		e.contentTyHdr = []string{e.contentType}
	}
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
func (c *mediaFileCache) touchLocked(e *mediaCacheEntry) {
	if c.head != e {
		c.unlink(e)
		c.linkFront(e)
	}
}
func (c *mediaFileCache) getByVersion(path string, version int64, allowedRoot string) (*mediaCacheEntry, bool) {
	if c == nil || path == "" || version <= 0 || allowedRoot == "" {
		return nil, false
	}
	c.mu.Lock()
	e, ok := c.entries[path]
	if !ok || e.version != version || e.allowedRoot != allowedRoot {
		c.mu.Unlock()
		return nil, false
	}
	c.touchLocked(e)
	c.mu.Unlock()
	return e, true
}
func (c *mediaFileCache) getVerified(path string, info os.FileInfo) (*mediaCacheEntry, bool) {
	dev, ino, ok := statDevIno(info)
	if c == nil || !ok {
		return nil, false
	}
	size, mtimeNs := info.Size(), info.ModTime().UnixNano()
	c.mu.Lock()
	e, exists := c.entries[path]
	if !exists || e.dev != dev || e.ino != ino || e.size != size || e.mtimeNs != mtimeNs {
		c.mu.Unlock()
		return nil, false
	}
	c.touchLocked(e)
	c.mu.Unlock()
	return e, true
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
	c.entries[path] = e
	c.totalBytes += n
	for len(c.entries) > c.maxEntries || c.totalBytes > c.maxTotalBytes {
		back := c.tail
		if back == nil {
			break
		}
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
	if len(c.pathEntries) >= c.pathMaxEntries {
		clear(c.pathEntries)
	}
	c.pathEntries[key] = pathValidationEntry{dev: dev, ino: ino, within: within}
	c.pathMu.Unlock()
	return within
}
func NewMediaHandler(s *Service) http.Handler { return http.HandlerFunc(s.serveMedia) }
func hasNonEmptyQueryParam(rawQuery, key string) bool {
	for rawQuery != "" {
		part := rawQuery
		if i := strings.IndexByte(rawQuery, '&'); i >= 0 {
			part, rawQuery = rawQuery[:i], rawQuery[i+1:]
		} else {
			rawQuery = ""
		}
		if len(part) > len(key) && part[len(key)] == '=' && part[:len(key)] == key {
			return strings.TrimSpace(part[len(key)+1:]) != ""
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
	versioned := route == "snapshot" || hasNonEmptyQueryParam(r.URL.RawQuery, "v")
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
	if res.thumbFallback {
		h["Cache-Control"] = hdrCCNoStore
	} else if versioned {
		h["Cache-Control"] = hdrCCImmutable
	} else {
		h["Cache-Control"] = hdrCCShort
	}
	h["X-Content-Type-Options"] = hdrNosniff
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
			ct := mime.TypeByExtension(filepath.Ext(res.target))
			if ct == "" {
				ct = http.DetectContentType(data[:min(len(data), 512)])
			}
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
	switch strings.ToLower(filepath.Ext(target)) {
	case ".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml":
		return true
	case "":
		if n := min(len(data), 512); n > 0 {
			ct, trim := strings.ToLower(http.DetectContentType(data[:n])), strings.ToLower(strings.TrimSpace(string(data[:n])))
			return strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") || strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html")
		}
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
	} else {
		i := strings.IndexByte(p, '/')
		if i <= 0 || i+1 >= len(p) || strings.IndexByte(p[i+1:], '/') >= 0 {
			return "", "", false
		}
		route, uid = strings.ToLower(p[:i]), p[i+1:]
	}
	return route, uid, (route == "item" || route == "thumb" || route == "web" || route == "snapshot") && uid != "" && uid != "." && uid != ".." && strings.IndexByte(uid, '/') < 0 && strings.IndexByte(uid, 92) < 0
}
func (s *Service) resolveMediaLockFree(route, rawUID string, versioned bool) (resolvedMedia, error) {
	if s.store == nil {
		return resolvedMedia{}, errNoStore
	}
	snap := s.store.MediaSnapshot()
	if route == "snapshot" {
		target, root, ok := s.store.SnapshotPathBySHA(rawUID)
		if !ok {
			return resolvedMedia{}, errMediaNotFound
		}
		info, err := os.Lstat(target)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return resolvedMedia{}, errMediaNotFound
		}
		if cached, hit := s.mediaCache.getVerified(target, info); hit {
			return resolvedMedia{target: target, allowedRoot: root, version: 1, cached: cached}, nil
		}
		if !s.mediaCache.withinRootCached(root, target, info) {
			return resolvedMedia{}, errMediaNotFound
		}
		return resolvedMedia{target: target, allowedRoot: root, version: 1}, nil
	}
	canonical, ok := identity.ParseULID(rawUID)
	if snap == nil || !snap.HubMode || !ok {
		return resolvedMedia{}, errMediaNotFound
	}
	entry, exists := snap.ByUID[canonical]
	if !exists {
		return resolvedMedia{}, errMediaNotFound
	}
	switch route {
	case "item":
		return s.verifyMediaEntryFileCached(snap, entry, versioned, 0)
	case "web":
		if ext := strings.ToLower(filepath.Ext(entry.LocalFilePath)); ext == ".html" || ext == ".htm" || ext == ".xhtml" {
			return s.verifyMediaEntryFileCached(snap, entry, versioned, 0)
		}
	case "thumb":
		if entry.ThumbPath != "" && snap.ThumbsReal != "" {
			if versioned && entry.Version > 0 {
				if cached, hit := s.mediaCache.getByVersion(entry.ThumbPath, entry.Version, snap.ThumbsReal); hit {
					return resolvedMedia{target: entry.ThumbPath, allowedRoot: snap.ThumbsReal, version: entry.Version, cached: cached}, nil
				}
			}
			if info, err := os.Lstat(entry.ThumbPath); err == nil && info.Mode().IsRegular() {
				if cached, hit := s.mediaCache.getVerified(entry.ThumbPath, info); hit {
					return resolvedMedia{target: entry.ThumbPath, allowedRoot: snap.ThumbsReal, version: entry.Version, cached: cached}, nil
				}
				if s.mediaCache.withinRootCached(snap.ThumbsReal, entry.ThumbPath, info) {
					return resolvedMedia{target: entry.ThumbPath, allowedRoot: snap.ThumbsReal, version: entry.Version}, nil
				}
			}
		}
		if entry.Kind == model.AssetKindImage {
			if res, err := s.verifyMediaEntryFileCached(snap, entry, false, thumbFallbackMaxOrigBytes); err == nil {
				res.thumbFallback = true
				return res, nil
			}
		}
	}
	return resolvedMedia{}, errMediaNotFound
}
func allowedRootForEntry(snap *core.MediaSnapshot, entry core.MediaEntry) string {
	if entry.MountRealRoot != "" {
		return entry.MountRealRoot
	}
	if entry.Storage == "managed" && snap.HubRealDir != "" {
		return snap.HubRealDir
	}
	return ""
}
func (s *Service) verifyMediaEntryFileCached(snap *core.MediaSnapshot, entry core.MediaEntry, versioned bool, maxBytes int64) (resolvedMedia, error) {
	absPath := entry.LocalFilePath
	if absPath == "" {
		return resolvedMedia{}, errMediaNotFound
	}
	primaryRoot := allowedRootForEntry(snap, entry)
	if versioned && maxBytes == 0 && entry.Version > 0 && primaryRoot != "" {
		if cached, hit := s.mediaCache.getByVersion(absPath, entry.Version, primaryRoot); hit {
			return resolvedMedia{target: absPath, allowedRoot: primaryRoot, version: entry.Version, cached: cached}, nil
		}
	}
	info, err := os.Lstat(absPath)
	if err != nil || !info.Mode().IsRegular() || (maxBytes > 0 && info.Size() > maxBytes) {
		return resolvedMedia{}, errMediaNotFound
	}
	if cached, hit := s.mediaCache.getVerified(absPath, info); hit {
		return resolvedMedia{target: absPath, allowedRoot: primaryRoot, version: entry.Version, cached: cached}, nil
	}
	if entry.MountRealRoot != "" && s.mediaCache.withinRootCached(entry.MountRealRoot, absPath, info) {
		return resolvedMedia{target: absPath, allowedRoot: entry.MountRealRoot, version: entry.Version}, nil
	}
	if entry.Storage == "managed" && snap.HubRealDir != "" && s.mediaCache.withinRootCached(snap.HubRealDir, absPath, info) {
		return resolvedMedia{target: absPath, allowedRoot: snap.HubRealDir, version: entry.Version}, nil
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
