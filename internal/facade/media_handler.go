package facade

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"assetry/internal/core"
	"assetry/internal/core/libfs"
	"assetry/internal/core/model"
)

// 媒体协议处理器：只服务 assetry-media://item/<uid> 与 assetry-media://thumb/<uid>，
// 绝不接受任意绝对路径参数，杜绝路径穿越与「任何本地文件都能被页面读取」的越权。

// NewMediaHandler 返回挂到 mygo.Protocol.Handle("assetry-media", ...) 的处理器。
// 刻意作为包级函数而非 Service 方法，避免 mygo.BindAs 把非 JSON 的 http.Handler 暴露到前端 IPC。
func NewMediaHandler(s *Service) http.Handler {
	return http.HandlerFunc(s.serveMedia)
}

// serveMedia 是媒体协议的唯一入口。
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
	var (
		target string
		err    error
	)
	switch route {
	case "item":
		target, err = s.resolveItemFile(r.Context(), uid)
	case "thumb":
		target, err = s.resolveThumbFile(r.Context(), uid)
	default:
		writeMediaNotFound(w)
		return
	}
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
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 禁止把已索引的 HTML/SVG/JS 文件以可执行脚本 MIME 返回给自定义协议源，杜绝存储型 XSS
	ext := strings.ToLower(filepath.Ext(target))
	switch ext {
	case ".html", ".htm", ".xhtml", ".svg", ".js", ".mjs", ".xml":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	http.ServeContent(w, r, filepath.Base(target), info.ModTime(), f)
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

// resolveItemFile 在主线程查条目并校验原文件位于其挂载根（或数据目录）内；
// 符号链接、越界路径与任意绝对路径一律按 404 处理。
func (s *Service) resolveItemFile(ctx context.Context, uid string) (string, error) {
	var target string
	err := s.dispatchMain(ctx, func() error {
		if s.store == nil || !s.store.IsHubMode() {
			return errMediaNotFound
		}
		item, ok := s.store.ItemByUID(uid)
		if !ok {
			return errMediaNotFound
		}
		absPath, err := itemFilePathWithinStore(s.store, item)
		if err != nil {
			return err
		}
		target = absPath
		return nil
	})
	if err != nil {
		return "", err
	}
	return target, nil
}

// resolveThumbFile 在主线程解析缩略图：
//   - 优先使用已生成的缩略图（必须位于数据目录 thumbs/ 内）；
//   - 图片没有缩略图时回落原图（/item 同一条校验链）；
//   - 其它类型没有缩略图一律 404。
func (s *Service) resolveThumbFile(ctx context.Context, uid string) (string, error) {
	var target string
	err := s.dispatchMain(ctx, func() error {
		if s.store == nil || !s.store.IsHubMode() {
			return errMediaNotFound
		}
		item, ok := s.store.ItemByUID(uid)
		if !ok {
			return errMediaNotFound
		}
		if thumbPath := strings.TrimSpace(item.ThumbPath); thumbPath != "" {
			thumbsDir := filepath.Join(s.store.HubDataDir(), libfs.MetaDirName, "thumbs")
			if regularFileWithin(thumbsDir, thumbPath) {
				target = thumbPath
				return nil
			}
		}
		if item.Kind != model.AssetKindImage {
			return errMediaNotFound
		}
		absPath, err := itemFilePathWithinStore(s.store, item)
		if err != nil {
			return err
		}
		target = absPath
		return nil
	})
	if err != nil {
		return "", err
	}
	return target, nil
}

// itemFilePathWithinStore 校验条目原文件是普通文件且位于其挂载根（或数据目录）内。
func itemFilePathWithinStore(st *core.LibraryStore, item model.AssetItem) (string, error) {
	absPath := itemAbsPath(st, item)
	if absPath == "" {
		return "", errMediaNotFound
	}
	info, err := os.Lstat(absPath)
	if err != nil || !info.Mode().IsRegular() {
		// Lstat 命中的符号链接、目录与不存在的文件都不允许通过媒体协议读取
		return "", errMediaNotFound
	}
	if root, ok := st.MountRootForItem(item); ok && pathWithinRoot(root, absPath) {
		return absPath, nil
	}
	// 仅历史「托管副本」（storage=managed，落在数据目录内）才允许用数据目录兜底，
	// 避免任何相对路径把库内其它文件（如 hub.sqlite）当媒体读出去。
	if item.Storage == "managed" {
		if hubDir := strings.TrimSpace(st.HubDataDir()); hubDir != "" && pathWithinRoot(hubDir, absPath) {
			return absPath, nil
		}
	}
	return "", errMediaNotFound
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
