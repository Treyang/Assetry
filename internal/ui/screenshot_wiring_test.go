package appui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"assetry/internal/core/capture"
	"assetry/internal/facade"
	"github.com/egoist/mygo"
)

func writeTestPNGFile(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 90, G: 140, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// captureFakeBackend 隔离测试后端（仅内存，绝不触碰宿主机真实 com.apple.screencapture）。
type captureFakeBackend struct {
	domain map[string]capture.KeySnapshot
}

func newCaptureFakeBackend(initial map[string]string) *captureFakeBackend {
	f := &captureFakeBackend{domain: map[string]capture.KeySnapshot{}}
	for k, v := range initial {
		f.domain[k] = capture.KeySnapshot{Present: true, Type: "string", Value: v}
	}
	return f
}

func (f *captureFakeBackend) ReadDomain() (map[string]capture.KeySnapshot, error) {
	out := make(map[string]capture.KeySnapshot, len(f.domain))
	for k, v := range f.domain {
		out[k] = v
	}
	return out, nil
}

func (f *captureFakeBackend) WriteString(key, val string) error {
	f.domain[key] = capture.KeySnapshot{Present: true, Type: "string", Value: val}
	return nil
}

func (f *captureFakeBackend) WriteBool(key string, val bool) error {
	v := "false"
	if val {
		v = "true"
	}
	f.domain[key] = capture.KeySnapshot{Present: true, Type: "bool", Value: v}
	return nil
}

func (f *captureFakeBackend) DeleteKey(key string) error {
	delete(f.domain, key)
	return nil
}

func (f *captureFakeBackend) RefreshSystemCapture() error { return nil }

func (f *captureFakeBackend) value(key string) string {
	if snap, ok := f.domain[key]; ok && snap.Present {
		return snap.Value
	}
	return ""
}

type captureFakeChecker struct{ running bool }

func (c *captureFakeChecker) IsTendederoRunning() (bool, error) { return c.running, nil }

// newCaptureTestController 在 newUITestController 基础上注入假偏好后端与假探测，
// 并禁用真实 mygo 文件监听（测试只验证 watcher 启动失败可降级，文件处理走直调入口）。
func newCaptureTestController(t *testing.T, backend *captureFakeBackend, checker *captureFakeChecker) (*AppController, string) {
	t.Helper()
	ctrl, libDir := newUITestController(t)
	ctrl.captureWiringEnabled = true
	ctrl.capturePrefsBackend = backend
	ctrl.captureChecker = checker
	ctrl.captureLockPath = filepath.Join(libDir, "..", "screencapture-takeover.json")
	ctrl.captureDispatch = func(fn func()) { fn() }
	ctrl.watchFilesFn = func(ctx context.Context, path string, opts mygo.FileWatchOptions) (*mygo.FileWatcher, error) {
		return nil, errors.New("测试环境不启动真实监听")
	}
	return ctrl, libDir
}

func screenshotsRoot(t *testing.T, ctrl *AppController) string {
	t.Helper()
	mount, ok := ctrl.store.ScreenshotsMount()
	if !ok {
		t.Fatalf("内置截屏挂载应存在，实际挂载: %+v", ctrl.store.Mounts())
	}
	return mount.RootPath
}

func TestCaptureTakeoverOnLibraryBoundAndQuitRestores(t *testing.T) {
	desktop := capture.DefaultDesktopPath()
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: desktop})
	ctrl, _ := newCaptureTestController(t, backend, &captureFakeChecker{false})
	root := screenshotsRoot(t, ctrl)

	ctrl.initCaptureOnLibraryBound()
	if got := backend.value(capture.KeyLocation); got != root {
		t.Fatalf("绑库自动接管后系统位置应为截屏目录，actual=%q want=%q", got, root)
	}
	status := ctrl.captureStatusDTO()
	if !status.Active || !status.Enabled || status.TargetDir != root || status.ConflictKind != "" {
		t.Fatalf("接管状态不符: %+v", status)
	}
	if !status.HasBackupLock {
		t.Fatalf("接管后应有备份锁: %+v", status)
	}

	ctrl.restoreCaptureOnQuit()
	if got := backend.value(capture.KeyLocation); got != desktop {
		t.Fatalf("退出还原后应回到桌面，actual=%q", got)
	}
	if st := ctrl.captureStatusDTO(); st.Active || st.HasBackupLock {
		t.Fatalf("还原后应无激活与锁: %+v", st)
	}
}

func TestCaptureTendederoConflictRejectsAndRetrySucceeds(t *testing.T) {
	desktop := capture.DefaultDesktopPath()
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: desktop})
	checker := &captureFakeChecker{running: true}
	ctrl, _ := newCaptureTestController(t, backend, checker)
	root := screenshotsRoot(t, ctrl)

	ctrl.initCaptureOnLibraryBound()
	if got := backend.value(capture.KeyLocation); got != desktop {
		t.Fatalf("Tendedero 运行中绝不能强行接管，actual=%q", got)
	}
	status := ctrl.captureStatusDTO()
	if status.Active || status.ConflictKind != capture.ConflictTendederoRunning || status.ConflictMessage == "" {
		t.Fatalf("应展示 Tendedero 冲突状态: %+v", status)
	}
	if ctrl.view.MainBannerToast == "" {
		t.Fatalf("冲突应写入主窗横幅提示")
	}

	// 用户退出 Tendedero 后点「立即接棒」。
	checker.running = false
	status, err := ctrl.facadeSetCaptureTakeover(facade.SetCaptureTakeoverRequest{Enabled: true})
	if err != nil {
		t.Fatalf("重试接棒失败: %v", err)
	}
	if !status.Active || backend.value(capture.KeyLocation) != root {
		t.Fatalf("退出 Tendedero 后应接管成功: status=%+v backend=%q", status, backend.value(capture.KeyLocation))
	}
}

func TestCaptureCustomLocationNeedsConfirmThenRestores(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "custom-shots")
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: custom, capture.KeyLocationScreenshot: custom})
	ctrl, _ := newCaptureTestController(t, backend, &captureFakeChecker{false})

	ctrl.initCaptureOnLibraryBound()
	if got := backend.value(capture.KeyLocation); got != custom {
		t.Fatalf("自定义位置未确认时不应接管，actual=%q", got)
	}
	status := ctrl.captureStatusDTO()
	if status.ConflictKind != capture.ConflictCustomLocation || status.Active {
		t.Fatalf("应展示自定义位置待确认冲突: %+v", status)
	}

	status, err := ctrl.facadeSetCaptureTakeover(facade.SetCaptureTakeoverRequest{Enabled: true, ConfirmCustomOverride: true})
	if err != nil {
		t.Fatalf("确认接管失败: %v", err)
	}
	if !status.Active {
		t.Fatalf("确认后应接管成功: %+v", status)
	}
	if !ctrl.prefs.Capture.AllowOverrideCustom {
		t.Fatalf("确认后应记住允许覆盖自定义位置: %+v", ctrl.prefs.Capture)
	}
	if status.OriginalLocation != custom {
		t.Fatalf("状态应透出接管前自定义原位置: %+v", status)
	}

	ctrl.stopCaptureTakeover(true)
	if got := backend.value(capture.KeyLocation); got != custom {
		t.Fatalf("停用还原时应原样回到自定义路径，actual=%q", got)
	}
}

func TestCaptureExternalOverrideOnFocus(t *testing.T) {
	desktop := capture.DefaultDesktopPath()
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: desktop})
	ctrl, _ := newCaptureTestController(t, backend, &captureFakeChecker{false})
	ctrl.initCaptureOnLibraryBound()
	if !ctrl.captureStatusDTO().Active {
		t.Fatalf("前置条件：应已接管")
	}
	// 用户在运行期把系统截图改到别处，下次主窗聚焦时应感知并放弃接管（不覆写新值）。
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	backend.domain[capture.KeyLocation] = capture.KeySnapshot{Present: true, Type: "string", Value: elsewhere}
	ctrl.checkCaptureExternalOverride()
	if got := backend.value(capture.KeyLocation); got != elsewhere {
		t.Fatalf("外部新位置必须保留，actual=%q", got)
	}
	if st := ctrl.captureStatusDTO(); st.Active || st.HasBackupLock {
		t.Fatalf("外部篡改后应放弃接管并清锁: %+v", st)
	}
}

func TestNewScreenshotRegistersWithScreenshotTagE2E(t *testing.T) {
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: capture.DefaultDesktopPath()})
	ctrl, _ := newCaptureTestController(t, backend, &captureFakeChecker{false})
	root := screenshotsRoot(t, ctrl)
	ctrl.captureWaitFn = func(ctx context.Context, path string) (bool, string, error) {
		return true, "png", nil
	}
	ctrl.captureXattrFn = func(path string) bool { return true }

	name := "截屏 2026-12-10 11.00.00.png"
	absPath := filepath.Join(root, name)
	writeTestPNGFile(t, absPath, 7, 5)

	ctrl.processScreenshotFile(absPath)

	var foundID string
	for _, item := range ctrl.store.Items() {
		if item.RelativePath == name {
			foundID = item.ID
			if item.PixelWidth != 7 || item.PixelHeight != 5 {
				t.Fatalf("像素尺寸应为 7x5，actual=%dx%d", item.PixelWidth, item.PixelHeight)
			}
			hasTag := false
			for _, tag := range item.Tags {
				if tag == "截图" {
					hasTag = true
				}
			}
			if !hasTag {
				t.Fatalf("xattr 命中时应附截图标签，actual tags=%v", item.Tags)
			}
		}
	}
	if foundID == "" {
		t.Fatalf("新截屏应已原地登记入库，现有条目相对路径: %v", relativePaths(ctrl))
	}
	if ctrl.view.SelectedItemID != foundID {
		t.Fatalf("登记后应走 afterIngest 选中新条目（挂线右区可见同源刷新），selected=%s want=%s", ctrl.view.SelectedItemID, foundID)
	}

	// 无 xattr 的手动放入文件照常入库，但不带截图标签。
	ctrl.captureXattrFn = func(path string) bool { return false }
	manual := "手动放入.png"
	writeTestPNGFile(t, filepath.Join(root, manual), 3, 3)
	ctrl.processScreenshotFile(filepath.Join(root, manual))
	foundManual := false
	for _, item := range ctrl.store.Items() {
		if item.RelativePath == manual {
			foundManual = true
			for _, tag := range item.Tags {
				if tag == "截图" {
					t.Fatalf("无 xattr 文件不应附截图标签: %v", item.Tags)
				}
			}
		}
	}
	if !foundManual {
		t.Fatalf("手动放入截屏目录的文件也应原地登记")
	}
}

func relativePaths(ctrl *AppController) []string {
	var out []string
	for _, item := range ctrl.store.Items() {
		out = append(out, item.RelativePath)
	}
	return out
}

func TestPasteboardPrivacyGuardSkipsConcealed(t *testing.T) {
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: capture.DefaultDesktopPath()})
	ctrl, _ := newCaptureTestController(t, backend, &captureFakeChecker{false})
	before := len(ctrl.store.Items())

	ctrl.capturePasteTypesFn = func() []string { return []string{"public.utf8-plain-text", capture.PasteboardConcealedType} }
	ctrl.captureSecureInputFn = func() bool { return false }
	if skip, reason := ctrl.shouldSkipPasteboardRead(); !skip || reason != capture.SkipReasonConcealed {
		t.Fatalf("ConcealedType 应拦截: skip=%v reason=%s", skip, reason)
	}
	ctrl.pasteClipboardIntoLibrary(false)
	if got := len(ctrl.store.Items()); got != before {
		t.Fatalf("隐私粘贴应跳过读取不建条目: before=%d after=%d", before, got)
	}

	ctrl.capturePasteTypesFn = func() []string { return []string{"public.png"} }
	ctrl.captureSecureInputFn = func() bool { return true }
	if skip, reason := ctrl.shouldSkipPasteboardRead(); !skip || reason != capture.SkipReasonSecureInput {
		t.Fatalf("安全输入应拦截: skip=%v reason=%s", skip, reason)
	}
	ctrl.pasteClipboardIntoLibrary(true)
	if got := len(ctrl.store.Items()); got != before {
		t.Fatalf("安全输入粘贴应跳过读取不建条目: before=%d after=%d", before, got)
	}
}

func TestCaptureSignalRestoresAndRequestsQuit(t *testing.T) {
	desktop := capture.DefaultDesktopPath()
	backend := newCaptureFakeBackend(map[string]string{capture.KeyLocation: desktop})
	ctrl, _ := newCaptureTestController(t, backend, &captureFakeChecker{false})
	ctrl.initCaptureOnLibraryBound()
	if !ctrl.captureStatusDTO().Active {
		t.Fatalf("前置条件：应已接管")
	}
	quit := make(chan struct{}, 1)
	ctrl.appQuitFn = func() { quit <- struct{}{} }
	ch := make(chan os.Signal, 1)
	ctrl.installCaptureSignalHandler(ch)
	ch <- syscall.SIGTERM

	select {
	case <-quit:
	case <-time.After(3 * time.Second):
		t.Fatalf("信号应触发退出请求")
	}
	// Restore 在信号 goroutine 内先于退出请求完成（同步 dispatch 下串行可见）。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if backend.value(capture.KeyLocation) == desktop {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := backend.value(capture.KeyLocation); got != desktop {
		t.Fatalf("SIGTERM 应比较还原系统位置，actual=%q", got)
	}
}

func TestPreferencesCaptureDTORoundTrip(t *testing.T) {
	ctrl, _ := newUITestController(t)
	dto := ctrl.preferencesToFacadeDTO()
	if dto.Capture == nil || !dto.Capture.AutoTakeover {
		t.Fatalf("默认偏好应携带自动接管开启: %+v", dto.Capture)
	}
	dto.Capture.AutoTakeover = false
	dto.Capture.AllowOverrideCustom = true
	applied := ctrl.applyFacadePreferencesDTO(dto)
	if applied.Capture == nil || applied.Capture.AutoTakeover || !applied.Capture.AllowOverrideCustom {
		t.Fatalf("回写后应生效: %+v", applied.Capture)
	}
	if ctrl.prefs.Capture.AutoTakeover || !ctrl.prefs.Capture.AllowOverrideCustom {
		t.Fatalf("内部偏好应同步: %+v", ctrl.prefs.Capture)
	}
	// 旧客户端 nil 不清空现行设置。
	dto.Capture = nil
	ctrl.applyFacadePreferencesDTO(dto)
	if ctrl.prefs.Capture.AutoTakeover {
		t.Fatalf("nil Capture 不应重置自动接管开关: %+v", ctrl.prefs.Capture)
	}
}
