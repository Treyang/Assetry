package facade

import (
	"assetry/internal/core/model"
	"assetry/internal/core/ocrhelper"
	"context"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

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
