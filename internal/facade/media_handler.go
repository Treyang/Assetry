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

// 媒体协议处理器：只服务 assetry-media://item/<uid> 与 assetry-media://thumb/<uid>，
// 100% 通过无锁 atomic.Pointer 读取不可变 MediaSnapshot，彻底脱离主线程 RunOnMain 排队；
// 仍严格拒绝任意绝对路径参数、符号链接与路径穿越。

// NewMediaHandler 返回挂到 mygo.Protocol.Handle("assetry-media", ...) 的处理器。
// 刻意作为包级函数而非 Service 方法，避免 mygo.BindAs 把非 JSON 的 http.Handler 暴露到前端 IPC。
func NewMediaHandler(s *Service) http.Handler {
	return http.HandlerFunc(s.serveMedia)
}

// serveMedia 是媒体协议的唯一入口（零主线程阻塞）。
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
	f, openErr := os.Open(target)
	if openErr != nil {
		writeMediaNotFound(w)
		return
	}
	defer f.Close()
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		writeMediaNotFound(w)
		return
	}
	if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, max-age=60")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 禁止把已索引的 HTML/SVG/JS（含无扩展名嗅探结果）以可执行脚本 MIME 返回给自定义协议源，杜绝存储型 XSS
	if isDangerousWebAsset(target, f) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
}

func isDangerousWebAsset(target string, f *os.File) bool {
	ext := strings.ToLower(filepath.Ext(target))
	switch ext {
	case ".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml":
		return true
	case "":
		var head [512]byte
		n, _ := f.Read(head[:])
		_, _ = f.Seek(0, io.SeekStart)
		if n > 0 {
			ct := strings.ToLower(http.DetectContentType(head[:n]))
			if strings.Contains(ct, "html") || strings.Contains(ct, "xml") || strings.Contains(ct, "javascript") || strings.Contains(ct, "svg") {
				return true
			}
			trim := strings.ToLower(strings.TrimSpace(string(head[:n])))
			if strings.HasPrefix(trim, "<svg") || strings.HasPrefix(trim, "<!doctype") || strings.HasPrefix(trim, "<html") {
				return true
			}
		}
	}
	return false
}

// parseMediaPath 从请求里解析路由与条目 UID：
// assetry-media://item/<uid> 会被 URL 解析成 host="item" + path="/<uid>"，
// 这里把 host 与 path 拼回 "/item/<uid>"，同时兼容直接以 /item/<uid> 请求的单元测试。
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
	route = strings.ToLower(parts[0])
	if route != "item" && route != "thumb" {
		return "", "", false
	}
	uid = parts[1]
	if uid == "" || uid == "." || uid == ".." || strings.ContainsAny(uid, `/\`) {
		return "", "", false
	}
	return route, uid, true
}

// resolveMediaLockFree 直接读取 LibraryStore 原子发布的不可变 MediaSnapshot（0 次 RunOnMain 阻塞）。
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
	info, err := os.Lstat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", errMediaNotFound
	}
	if entry.MountRealRoot != "" && targetWithinResolvedRoot(entry.MountRealRoot, absPath) {
		return absPath, nil
	}
	if entry.Storage == "managed" && snap.HubRealDir != "" && targetWithinResolvedRoot(snap.HubRealDir, absPath) {
		return absPath, nil
	}
	return "", errMediaNotFound
}

func regularFileWithinResolved(resolvedRoot, target string) bool {
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return targetWithinResolvedRoot(resolvedRoot, target)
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
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// regularFileWithin 判断 target 是普通文件且真实路径位于 root 内（拒绝符号链接逃逸）。
func regularFileWithin(root, target string) bool {
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return pathWithinRoot(root, target)
}

// pathWithinRoot 按真实路径（解析符号链接）判断 target 是否位于 root 内。
func pathWithinRoot(root, target string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	within, err := libfs.RealPathWithin(root, target)
	return err == nil && within
}

// writeMediaNotFound 统一返回 404，绝不在响应里泄露真实文件路径。
func writeMediaNotFound(w http.ResponseWriter) {
	http.Error(w, "媒体资源不存在", http.StatusNotFound)
}
