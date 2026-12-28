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
)

type resolvedMedia struct {
	target        string
	allowedRoot   string
	version       int64
	thumbFallback bool
	cached        *mediaCacheEntry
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
	versioned := strings.TrimSpace(r.URL.Query().Get("v")) != "" || route == "snapshot"
	res, err := s.resolveMediaLockFree(route, uid, versioned)
	if err != nil {
		if errors.Is(err, errMediaNotFound) {
			writeMediaNotFound(w)
		} else {
			http.Error(w, "媒体读取失败", http.StatusInternalServerError)
		}
		return
	}
	cc := "private, max-age=60"
	if res.thumbFallback {
		cc = "no-store"
	} else if versioned {
		cc = "private, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cc)
	w.Header().Set("X-Content-Type-Options", "nosniff")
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
			e := &mediaCacheEntry{
				dev:         dev,
				ino:         ino,
				size:        info.Size(),
				mtimeNs:     info.ModTime().UnixNano(),
				modTime:     info.ModTime(),
				contentType: ct,
				dangerous:   isDangerousWebBytes(res.target, data),
				data:        data,
				version:     res.version,
				allowedRoot: res.allowedRoot,
			}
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
	setMediaSecurityHeaders(w, route, res.target, isDangerousWebBytes(res.target, headSlice), "")
	http.ServeContent(w, r, filepath.Base(res.target), info.ModTime(), f)
}

func setMediaSecurityHeaders(w http.ResponseWriter, route, target string, dangerous bool, contentType string) {
	switch {
	case route == "web":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; img-src data: blob: assetry-media:; media-src data: blob: assetry-media:; font-src data: assetry-media:; connect-src 'none'; sandbox allow-scripts")
	case strings.EqualFold(filepath.Ext(target), ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	case dangerous:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	case contentType != "":
		w.Header().Set("Content-Type", contentType)
	}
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
		route, uid = host, p
	} else if sep := strings.IndexByte(p, '/'); sep > 0 && sep < len(p)-1 && strings.IndexByte(p[sep+1:], '/') < 0 {
		route, uid = p[:sep], p[sep+1:]
	} else {
		return "", "", false
	}
	route = strings.ToLower(route)
	ok = (route == "item" || route == "thumb" || route == "web" || route == "snapshot") && uid != "" && uid != "." && uid != ".." && !strings.ContainsAny(uid, `/\`)
	return route, uid, ok
}

func (s *Service) resolveMediaLockFree(route, rawUID string, versioned bool) (resolvedMedia, error) {
	if s.store == nil {
		return resolvedMedia{}, errMediaNotFound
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
	if snap == nil || !snap.HubMode {
		return resolvedMedia{}, errMediaNotFound
	}
	canonical, ok := identity.ParseULID(rawUID)
	if !ok {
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
					return resolvedMedia{
						target:      entry.ThumbPath,
						allowedRoot: snap.ThumbsReal,
						version:     entry.Version,
						cached:      cached,
					}, nil
				}
			}
			if info, err := os.Lstat(entry.ThumbPath); err == nil && info.Mode().IsRegular() {
				if cached, hit := s.mediaCache.getVerified(entry.ThumbPath, info); hit {
					return resolvedMedia{
						target:      entry.ThumbPath,
						allowedRoot: snap.ThumbsReal,
						version:     entry.Version,
						cached:      cached,
					}, nil
				}
				if s.mediaCache.withinRootCached(snap.ThumbsReal, entry.ThumbPath, info) {
					return resolvedMedia{
						target:      entry.ThumbPath,
						allowedRoot: snap.ThumbsReal,
						version:     entry.Version,
					}, nil
				}
			}
		}
		// 缩略图尚未就绪时，仅对极小原图（<= 256 KiB）回退原图；大原图直接 404，避免 WebView 解码数 MB 原图。
		if entry.Kind == model.AssetKindImage {
			res, err := s.verifyMediaEntryFileCached(snap, entry, false, thumbFallbackMaxOrigBytes)
			if err == nil {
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
			return resolvedMedia{
				target:      absPath,
				allowedRoot: primaryRoot,
				version:     entry.Version,
				cached:      cached,
			}, nil
		}
	}
	info, err := os.Lstat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		return resolvedMedia{}, errMediaNotFound
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return resolvedMedia{}, errMediaNotFound
	}
	if cached, hit := s.mediaCache.getVerified(absPath, info); hit {
		return resolvedMedia{
			target:      absPath,
			allowedRoot: primaryRoot,
			version:     entry.Version,
			cached:      cached,
		}, nil
	}
	if entry.MountRealRoot != "" && s.mediaCache.withinRootCached(entry.MountRealRoot, absPath, info) {
		return resolvedMedia{
			target:      absPath,
			allowedRoot: entry.MountRealRoot,
			version:     entry.Version,
		}, nil
	}
	if entry.Storage == "managed" && snap.HubRealDir != "" && s.mediaCache.withinRootCached(snap.HubRealDir, absPath, info) {
		return resolvedMedia{
			target:      absPath,
			allowedRoot: snap.HubRealDir,
			version:     entry.Version,
		}, nil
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.Error(w, "媒体资源不存在", http.StatusNotFound)
}
