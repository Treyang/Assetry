package facade

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/identity"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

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
	target, err := s.resolveMediaLockFree(route, uid)
	if err != nil {
		if errors.Is(err, errMediaNotFound) {
			writeMediaNotFound(w)
			return
		}
		http.Error(w, "媒体读取失败", http.StatusInternalServerError)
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
	cc := "private, max-age=60"
	if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
		cc = "private, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cc)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 网页预览路由（020）：只供沙箱 iframe 渲染本地 HTML 动画。内容安全策略禁一切外网与
	// 同源访问（default-src 'none'），仅允许内联脚本/样式与自带图片媒体；配合前端 iframe
	// sandbox 属性（allow-scripts，无 allow-same-origin），页面无法触达主窗口或其他条目。
	if route == "web" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; img-src data: blob: assetry-media:; media-src data: blob: assetry-media:; font-src data: assetry-media:; connect-src 'none'; sandbox allow-scripts")
	} else if strings.EqualFold(filepath.Ext(target), ".svg") {
		// SVG 本身按图片类型服务（<img> 场景安全），CSP 沙箱头保证被直接打开时脚本不执行。
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	} else if isDangerousWebAsset(target, f) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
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
	full := r.URL.Path
	if host := strings.ToLower(strings.TrimSpace(r.URL.Host)); host != "" {
		full = "/" + host + full
	}
	parts := strings.Split(strings.Trim(full, "/"), "/")
	if len(parts) != 2 {
		return "", "", false
	}
	route, uid = strings.ToLower(parts[0]), parts[1]
	if (route != "item" && route != "thumb" && route != "web") || uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		return "", "", false
	}
	return route, uid, true
}

func (s *Service) resolveMediaLockFree(route, rawUID string) (string, error) {
	if s.store == nil {
		return "", errMediaNotFound
	}
	snap := s.store.MediaSnapshot()
	if snap == nil || !snap.HubMode {
		return "", errMediaNotFound
	}
	canonical, ok := identity.ParseULID(rawUID)
	if !ok {
		return "", errMediaNotFound
	}
	entry, exists := snap.ByUID[canonical]
	if !exists {
		return "", errMediaNotFound
	}
	switch route {
	case "item":
		return verifyMediaEntryFile(snap, entry)
	case "web":
		// 网页预览只放行真正的 HTML 文件；其余扩展一律拒绝，防止把任意文件当页面执行。
		switch strings.ToLower(filepath.Ext(entry.LocalFilePath)) {
		case ".html", ".htm", ".xhtml":
		default:
			return "", errMediaNotFound
		}
		return verifyMediaEntryFile(snap, entry)
	case "thumb":
		if entry.ThumbPath != "" && snap.ThumbsReal != "" && regularFileWithinResolved(snap.ThumbsReal, entry.ThumbPath) {
			return entry.ThumbPath, nil
		}
		if entry.Kind != model.AssetKindImage {
			return "", errMediaNotFound
		}
		return verifyMediaEntryFile(snap, entry)
	default:
		return "", errMediaNotFound
	}
}

func verifyMediaEntryFile(snap *core.MediaSnapshot, entry core.MediaEntry) (string, error) {
	absPath := entry.LocalFilePath
	if absPath == "" {
		return "", errMediaNotFound
	}
	if info, err := os.Lstat(absPath); err != nil || !info.Mode().IsRegular() {
		return "", errMediaNotFound
	}
	if (entry.MountRealRoot != "" && targetWithinResolvedRoot(entry.MountRealRoot, absPath)) ||
		(entry.Storage == "managed" && snap.HubRealDir != "" && targetWithinResolvedRoot(snap.HubRealDir, absPath)) {
		return absPath, nil
	}
	return "", errMediaNotFound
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
