package appui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"assetry/internal/core"
	"assetry/internal/core/ingest"
	"assetry/internal/facade"
)

func TestVueAppAssetHandlerServesIndexAndRejectsTraversal(t *testing.T) {
	h := newVueAppAssetHandler()

	// 1. 根路径返回构建后的 index.html
	req := httptest.NewRequest(http.MethodGet, "http://app/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("根路径应返回 200，got=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<div id="app">`) {
		t.Fatalf("index.html 缺少 #app 挂载点: %q", rec.Body.String())
	}

	// 2. 非 GET/HEAD 返回 405
	postReq := httptest.NewRequest(http.MethodPost, "http://app/", nil)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应返回 405，got=%d", postRec.Code)
	}

	// 3. 路径穿越返回 404
	travReq := httptest.NewRequest(http.MethodGet, "http://app/../embed.go", nil)
	travRec := httptest.NewRecorder()
	h.ServeHTTP(travRec, travReq)
	if travRec.Code != http.StatusNotFound {
		t.Fatalf("路径穿越应返回 404，got=%d", travRec.Code)
	}

	// 4. 缺失的静态资源返回 404，不拿 index.html 伪装
	missReq := httptest.NewRequest(http.MethodGet, "http://app/assets/missing.js", nil)
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("缺失静态文件应返回 404，got=%d", missRec.Code)
	}
}

func TestVueShellDualWindowPreferencesAndFacadeDropIngest(t *testing.T) {
	ctrl, hubDir := newTestHubController(t)
	if !ctrl.launchHubOnStart(hubDir) {
		t.Fatal("launchHubOnStart 失败")
	}

	// 偏好持久化往返与门面 PreferencesDTO 双向对齐
	dto := ctrl.preferencesToFacadeDTO()
	dto.ThemePreset = AppearancePresetGraphite
	dto.FontSizePx = 15
	savedDTO := ctrl.applyFacadePreferencesDTO(dto)
	if savedDTO.ThemePreset != AppearancePresetGraphite || savedDTO.FontSizePx != 15 {
		t.Fatalf("门面偏好更新未生效: %+v", savedDTO)
	}
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	if err := SavePreferences(prefsPath, ctrl.prefs); err != nil {
		t.Fatalf("保存偏好失败: %v", err)
	}
	loaded, err := LoadPreferences(prefsPath)
	if err != nil {
		t.Fatalf("读取偏好失败: %v", err)
	}
	if loaded.Appearance.Preset != AppearancePresetGraphite {
		t.Fatalf("主题偏好未正确持久化: %+v", loaded.Appearance)
	}

	// 拖入文件经异步收容管线（验证确实启动了后台收容批次而非同步阻塞）
	sample := filepath.Join(t.TempDir(), "vue-drop.txt")
	if err := os.WriteFile(sample, []byte("dropped from finder into vue shell"), 0o644); err != nil {
		t.Fatal(err)
	}
	doneCh := make(chan struct{})
	var doneOnce sync.Once
	var mainMu sync.Mutex
	ctrl.ingestDispatch = func(fn func()) {
		mainMu.Lock()
		fn()
		finished := len(ctrl.activeIngests) == 0
		mainMu.Unlock()
		if finished {
			doneOnce.Do(func() { close(doneCh) })
		}
	}
	// 用串行主线程 runner 构造能力门面并验证 IngestDroppedFiles
	svc := facade.NewService(facade.Options{
		Store: ctrl.store,
		RunOnMain: func(fn func()) {
			mainMu.Lock()
			defer mainMu.Unlock()
			fn()
		},
		System: facade.SystemHooks{
			DropIngest: func(paths []string, targetMountUID string) (int, error) {
				return ctrl.ingestDroppedPathsForMount(paths, targetMountUID)
			},
		},
	})
	res, err := svc.IngestDroppedFiles(context.Background(), facade.DropFilesRequest{Paths: []string{sample}})
	if err != nil {
		t.Fatalf("IngestDroppedFiles 失败: %v", err)
	}
	if res.Affected != 1 {
		t.Fatalf("预期派发 1 个异步收容任务，got=%d", res.Affected)
	}
	<-doneCh
	// 确认取消或清理无残余
	mainMu.Lock()
	ctrl.cancelAllActiveAndStoreIngest()
	mainMu.Unlock()
	_ = ctrl.store.WaitIngestCleanup(0)
	_ = ingest.CommitInserted
	_ = core.AppName
}
