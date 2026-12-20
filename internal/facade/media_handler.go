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
	mediaCacheMaxFileBytes  = 256 << 10
	mediaCacheMaxTotalBytes = 16 << 20
	mediaCacheMaxEntries    = 256
)

type (
	mediaCacheEntry struct {
		dev, ino      uint64
		size, mtimeNs int64
		modTime       time.Time
		contentType   string
		dangerous     bool
		data          []byte
	}
	mediaFileCache struct {
		mu         sync.RWMutex
		entries    map[string]*mediaCacheEntry
		totalBytes int64
	}
)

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
	dev, ino, ok := statDevIno(info)
	if c == nil || !ok {
		return nil, false
	}
	c.mu.RLock()
	e := c.entries[path]
	c.mu.RUnlock()
	return e, e != nil && e.dev == dev && e.ino == ino && e.size == info.Size() && e.mtimeNs == info.ModTime().UnixNano()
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
		c.entries, c.totalBytes = make(map[string]*mediaCacheEntry, 64), 0
	}
	c.entries[path] = e
	c.totalBytes += int64(len(e.data))
}

func NewMediaHandler(s *Service) http.Handler { return http.HandlerFunc(s.serveMedia) }

func serveMediaBytes(w http.ResponseWriter, r *http.Request, route, target string, e *mediaCacheEntry) {
	setMediaSecurityHeaders(w, route, target, e.dangerous, e.contentType)
	if r.Header.Get("Range") == "" && r.Header.Get("If-Modified-Since") == "" && r.Header.Get("If-None-Match") == "" {
		w.Header().Set("Last-Modified", e.modTime.UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Length", strconv.Itoa(len(e.data)))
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
	target, thumbFallback, cached, err := s.resolveMediaLockFree(route, uid)
	if err != nil {
		if errors.Is(err, errMediaNotFound) {
			writeMediaNotFound(w)
		} else {
			http.Error(w, "媒体读取失败", http.StatusInternalServerError)
		}
		return
	}
	cc := "private, max-age=60"
	if thumbFallback {
		cc = "no-store"
	} else if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
		cc = "private, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cc)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if cached != nil {
		serveMediaBytes(w, r, route, target, cached)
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
				e := &mediaCacheEntry{dev: dev, ino: ino, size: info.Size(), mtimeNs: info.ModTime().UnixNano(), modTime: info.ModTime(), contentType: detectMediaContentType(target, data), dangerous: isDangerousWebBytes(target, data), data: data}
				s.mediaCache.put(target, e)
				serveMediaBytes(w, r, route, target, e)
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
	return http.DetectContentType(data[:min(len(data), 512)])
}

func isDangerousWebBytes(target string, data []byte) bool {
	switch strings.ToLower(filepath.Ext(target)) {
	case ".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml":
		return true
	case "":
		if n := min(len(data), 512); n > 0 {
			ct, trim := strings.ToLower(http.DetectContentType(data[:n])), strings.ToLower(strings.TrimSpace(string(data[:n])))
			return strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") ||
				strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html")
		}
	}
	return false
}

func isDangerousWebAsset(target string, f *os.File) bool {
	if filepath.Ext(target) != "" {
		return isDangerousWebBytes(target, nil)
	}
	var head [512]byte
	n, _ := f.Read(head[:])
	_, _ = f.Seek(0, io.SeekStart)
	return isDangerousWebBytes("", head[:n])
}

func parseMediaPath(r *http.Request) (route, uid string, ok bool) {
	if r.URL == nil {
		return "", "", false
	}
	host, p := strings.TrimSpace(r.URL.Host), strings.Trim(r.URL.Path, "/")
	if host != "" {
		if strings.IndexByte(p, '/') >= 0 {
			return "", "", false
		}
		route, uid = host, p
	} else {
		sep := strings.IndexByte(p, '/')
		if sep <= 0 || sep >= len(p)-1 || strings.IndexByte(p[sep+1:], '/') >= 0 {
			return "", "", false
		}
		route, uid = p[:sep], p[sep+1:]
	}
	route = strings.ToLower(route)
	if (route != "item" && route != "thumb" && route != "web") || uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		return "", "", false
	}
	return route, uid, true
}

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
		t, c, err := s.verifyMediaEntryFileCached(snap, entry)
		return t, false, c, err
	case "web":
		switch strings.ToLower(filepath.Ext(entry.LocalFilePath)) {
		case ".html", ".htm", ".xhtml":
			t, c, err := s.verifyMediaEntryFileCached(snap, entry)
			return t, false, c, err
		}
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
		if entry.Kind == model.AssetKindImage {
			t, c, err := s.verifyMediaEntryFileCached(snap, entry)
			return t, err == nil, c, err
		}
	}
	return "", false, nil, errMediaNotFound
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
	if (entry.MountRealRoot != "" && targetWithinResolvedRoot(entry.MountRealRoot, absPath)) || (entry.Storage == "managed" && snap.HubRealDir != "" && targetWithinResolvedRoot(snap.HubRealDir, absPath)) {
		return absPath, nil, nil
	}
	return "", nil, errMediaNotFound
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
	http.Error(w, "媒体资源不存在", http.StatusNotFound)
}
