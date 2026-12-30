package facade

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func isNativeDocPreviewExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".doc", ".docx", ".rtf", ".pages", ".odt":
		return true
	default:
		return false
	}
}

// serveDocPreview 调用 ocr-helper 生成高分 Quick Look 原页面 JPEG，用于在检查器展示 Word/文档真实排版。
func (s *Service) serveDocPreview(w http.ResponseWriter, r *http.Request, source string) {
	if !isNativeDocPreviewExt(filepath.Ext(source)) {
		writeMediaNotFound(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Second)
	defer cancel()
	select {
	case photoWorkers <- struct{}{}:
		defer func() { <-photoWorkers }()
	case <-ctx.Done():
		http.Error(w, "预览超时", http.StatusRequestTimeout)
		return
	}
	helper, err := ocrhelper.ResolveOCRHelperPath()
	if err != nil {
		http.Error(w, "未找到文档预览组件", http.StatusServiceUnavailable)
		return
	}
	tmp, err := os.CreateTemp("", "assetry-doc-preview-*.jpg")
	if err != nil {
		http.Error(w, "无法创建临时预览文件", http.StatusInternalServerError)
		return
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := exec.CommandContext(ctx, helper, "--doc-preview", source, tmpPath).Run(); err != nil {
		http.Error(w, "系统无法渲染该文档预览", http.StatusUnprocessableEntity)
		return
	}
	data, err := os.ReadFile(tmpPath)
	if err != nil || len(data) == 0 {
		http.Error(w, "文档预览为空", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

var photoWorkers = make(chan struct{}, 2)

// 原件走已有的挂载校验。前端只能传库内编号，不能指定磁盘路径。
func (s *Service) servePhoto(w http.ResponseWriter, r *http.Request, source string) {
	ext := strings.ToLower(filepath.Ext(source))
	if model.AssetKindFromFileExt(ext) != model.AssetKindImage && ext != ".psd" && ext != ".psb" {
		writeMediaNotFound(w)
		return
	}
	args := []string{"--photo-preview", source}
	if uid := r.URL.Query().Get("motion"); uid != "" {
		candidate, err := s.resolveMediaLockFree("item", uid, false)
		movie := candidate.target
		if err != nil || !strings.EqualFold(filepath.Ext(movie), ".mov") || strings.TrimSuffix(source, filepath.Ext(source)) != strings.TrimSuffix(movie, filepath.Ext(movie)) {
			writeMediaNotFound(w)
			return
		}
		args = []string{"--photo-pair", source, movie}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	select {
	case photoWorkers <- struct{}{}:
		defer func() { <-photoWorkers }()
	case <-ctx.Done():
		http.Error(w, "预览超时", http.StatusRequestTimeout)
		return
	}
	helper, err := ocrhelper.ResolveOCRHelperPath()
	if err != nil {
		http.Error(w, "未找到照片预览组件", http.StatusServiceUnavailable)
		return
	}
	out, err := exec.CommandContext(ctx, helper, args...).Output()
	if err != nil || len(out) == 0 {
		http.Error(w, "系统不支持此图像或文件损坏", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(out)
}
