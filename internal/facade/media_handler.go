package facade

import (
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

	"assetry/internal/core"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

const (
	mediaCacheMaxFileBytes  = 256 << 10 // 单文件上限 256 KiB
	mediaCacheMaxTotalBytes = 16 << 20  // 总缓存上限 16 MiB
	mediaCacheMaxEntries    = 256
)

type mediaCacheEntry struct {
	dev, ino    uint64
	size        int64
	mtimeNs     int64
	modTime     time.Time
	contentType string
	dangerous   bool
	data        []byte
}

type mediaFileCache struct {
	mu         sync.RWMutex
	entries    map[string]*mediaCacheEntry
	totalBytes int64
}

func newMediaFileCache() *mediaFileCache {
	return &mediaFileCache{entries: make(map[string]*mediaCacheEntry, 64)}
}

func statDevIno(info os.FileInfo) (uint64, uint64, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint64(st.Dev), st.Ino, true
	}
	return 0, 0, false
}

func (c *mediaFileCache) getVerified(path string, info os.FileInfo) (*mediaCacheEntry, bool) {
	if c == nil {
		return nil, false
	}
	dev, ino, hasID := statDevIno(info)
	if !hasID {
		return nil, false
	}
	c.mu.RLock()
	e := c.entries[path]
	c.mu.RUnlock()
	if e != nil && e.dev == dev && e.ino == ino && e.size == info.Size() && e.mtimeNs == info.ModTime().UnixNano() {
		return e, true
	}
	return nil, false
}

func (c *mediaFileCache) put(path string, e *mediaCacheEntry) {
	if c == nil || e == nil || int64(len(e.data)) > mediaCacheMaxFileBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[path]; ok {
		c.totalBytes -= int64(len(old.data))
	}
	if len(c.entries) >= mediaCacheMaxEntries || c.totalBytes+int64(len(e.data)) > mediaCacheMaxTotalBytes {
		c.entries = make(map[string]*mediaCacheEntry, 64)
		c.totalBytes = 0
	}
	c.entries[path] = e
	c.totalBytes += int64(len(e.data))
}

// NewMediaHandler 返回挂到 assetry-media:// 的无锁流式媒体协议处理器（零主线程阻塞）。
func NewMediaHandler(s *Service) http.Handler { return http.HandlerFunc(s.serveMedia) }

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
	target, thumbFallback, cached, err := s.resolveMediaLockFree(route, uid)
	if err != nil {
		if errors.Is(err, errMediaNotFound) {
			writeMediaNotFound(w)
			return
		}
		http.Error(w, "媒体读取失败", http.StatusInternalServerError)
		return
	}
	// 021 方案 3A：thumb 路由回落原图时绝不能 immutable——强制 no-store；命中真缩略图/item/web 才可长缓存。
	cc := "private, max-age=60"
	if thumbFallback {
		cc = "no-store"
	} else if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
		cc = "private, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cc)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if cached != nil {
		setMediaSecurityHeaders(w, route, target, cached.dangerous, cached.contentType)
		if r.Header.Get("Range") == "" && r.Header.Get("If-Modified-Since") == "" && r.Header.Get("If-None-Match") == "" {
			w.Header().Set("Last-Modified", cached.modTime.UTC().Format(http.TimeFormat))
			w.Header().Set("Content-Length", strconv.Itoa(len(cached.data)))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(cached.data)
			}
			return
		}
		http.ServeContent(w, r, filepath.Base(target), cached.modTime, bytes.NewReader(cached.data))
		return
	}
	f, err := os.Open(target)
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
	if info.Size() <= mediaCacheMaxFileBytes {
		if dev, ino, hasID := statDevIno(info); hasID {
			if data, rerr := io.ReadAll(f); rerr == nil {
				dangerous := isDangerousWebBytes(target, data)
				ct := detectMediaContentType(target, data)
				entry := &mediaCacheEntry{
					dev: dev, ino: ino, size: info.Size(), mtimeNs: info.ModTime().UnixNano(),
					modTime: info.ModTime(), contentType: ct, dangerous: dangerous, data: data,
				}
				s.mediaCache.put(target, entry)
				setMediaSecurityHeaders(w, route, target, dangerous, ct)
				if r.Header.Get("Range") == "" && r.Header.Get("If-Modified-Since") == "" && r.Header.Get("If-None-Match") == "" {
					w.Header().Set("Last-Modified", entry.modTime.UTC().Format(http.TimeFormat))
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
					w.WriteHeader(http.StatusOK)
					if r.Method != http.MethodHead {
						_, _ = w.Write(data)
					}
					return
				}
				http.ServeContent(w, r, filepath.Base(target), entry.modTime, bytes.NewReader(data))
				return
			}
			_, _ = f.Seek(0, io.SeekStart)
		}
	}
	setMediaSecurityHeaders(w, route, target, isDangerousWebAsset(target, f), "")
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
}

func setMediaSecurityHeaders(w http.ResponseWriter, route, target string, dangerous bool, contentType string) {
	if route == "web" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; img-src data: blob: assetry-media:; media-src data: blob: assetry-media:; font-src data: assetry-media:; connect-src 'none'; sandbox allow-scripts")
	} else if strings.EqualFold(filepath.Ext(target), ".svg") {
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	} else if dangerous {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
}

func detectMediaContentType(target string, data []byte) string {
	if ext := filepath.Ext(target); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	if len(data) > 512 {
		return http.DetectContentType(data[:512])
	}
	return http.DetectContentType(data)
}

func isDangerousWebBytes(target string, data []byte) bool {
	switch strings.ToLower(filepath.Ext(target)) {
	case ".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml":
		return true
	case "":
		n := min(len(data), 512)
		if n > 0 {
			ct := strings.ToLower(http.DetectContentType(data[:n]))
			trim := strings.ToLower(strings.TrimSpace(string(data[:n])))
			return strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") ||
				strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html")
		}
	}
	return false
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

func parseMediaPath(r *http.Request) (route, uid string, ok bool) {
	if r.URL == nil {
		return "", "", false
	}
	host := strings.TrimSpace(r.URL.Host)
	path := strings.Trim(r.URL.Path, "/")
	if host != "" {
		route, uid = host, path
		if strings.IndexByte(uid, '/') >= 0 {
			return "", "", false
		}
	} else {
		sep := strings.IndexByte(path, '/')
		if sep <= 0 || sep >= len(path)-1 || strings.IndexByte(path[sep+1:], '/') >= 0 {
			return "", "", false
		}
		route, uid = path[:sep], path[sep+1:]
	}
	route = strings.ToLower(route)
	if (route != "item" && route != "thumb" && route != "web") || uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		return "", "", false
	}
	return route, uid, true
}

// resolveMediaLockFree 解析媒体目标文件；thumbFallback=true 表示 thumb 路由未就绪、已回落到原始图片。
func (s *Service) resolveMediaLockFree(route, rawUID string) (string, bool, *mediaCacheEntry, error) {
	if s.store == nil {
		return "", false, nil, errMediaNotFound
	}
	snap := s.store.MediaSnapshot()
	if snap == nil || !snap.HubMode {
		return "", false, nil, errMediaNotFound
	}
	canonical, ok := identity.ParseULID(rawUID)
	if !ok {
		return "", false, nil, errMediaNotFound
	}
	entry, exists := snap.ByUID[canonical]
	if !exists {
		return "", false, nil, errMediaNotFound
	}
	switch route {
	case "item":
		target, cached, err := s.verifyMediaEntryFileCached(snap, entry)
		return target, false, cached, err
	case "web":
		switch strings.ToLower(filepath.Ext(entry.LocalFilePath)) {
		case ".html", ".htm", ".xhtml":
		default:
			return "", false, nil, errMediaNotFound
		}
		target, cached, err := s.verifyMediaEntryFileCached(snap, entry)
		return target, false, cached, err
	case "thumb":
		if entry.ThumbPath != "" && snap.ThumbsReal != "" {
			if info, err := os.Lstat(entry.ThumbPath); err == nil && info.Mode().IsRegular() {
				if cached, hit := s.mediaCache.getVerified(entry.ThumbPath, info); hit {
					return entry.ThumbPath, false, cached, nil
				}
				if targetWithinResolvedRoot(snap.ThumbsReal, entry.ThumbPath) {
					return entry.ThumbPath, false, nil, nil
				}
			}
		}
		if entry.Kind != model.AssetKindImage {
			return "", false, nil, errMediaNotFound
		}
		target, cached, err := s.verifyMediaEntryFileCached(snap, entry)
		return target, err == nil, cached, err
	default:
		return "", false, nil, errMediaNotFound
	}
}

func (s *Service) verifyMediaEntryFileCached(snap *core.MediaSnapshot, entry core.MediaEntry) (string, *mediaCacheEntry, error) {
	absPath := entry.LocalFilePath
	if absPath == "" {
		return "", nil, errMediaNotFound
	}
	info, err := os.Lstat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, errMediaNotFound
	}
	if cached, hit := s.mediaCache.getVerified(absPath, info); hit {
		return absPath, cached, nil
	}
	if (entry.MountRealRoot != "" && targetWithinResolvedRoot(entry.MountRealRoot, absPath)) ||
		(entry.Storage == "managed" && snap.HubRealDir != "" && targetWithinResolvedRoot(snap.HubRealDir, absPath)) {
		return absPath, nil, nil
	}
	return "", nil, errMediaNotFound
}

func regularFileWithinResolved(resolvedRoot, target string) bool {
	info, err := os.Lstat(target)
	return err == nil && info.Mode().IsRegular() && targetWithinResolvedRoot(resolvedRoot, target)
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
	if strings.TrimSpace(root) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	within, err := libfs.RealPathWithin(root, target)
	return err == nil && within
}

func writeMediaNotFound(w http.ResponseWriter) {
	http.Error(w, "媒体资源不存在", http.StatusNotFound)
}
